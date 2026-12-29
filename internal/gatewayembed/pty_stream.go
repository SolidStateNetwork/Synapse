package gatewayembed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	ptyInputWriteTimeout = 5 * time.Second
	ptySSEWriteTimeout   = 30 * time.Second
	maxPtySessionIDLen   = 128
	maxPtyFrameTypeLen   = 32
)

var ptySessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,128}$`)

type ptySSEPayload struct {
	SessionID string `json:"session_id"`
	Data      string `json:"data"`
}

func parsePtyStreamQuery(rawQuery string) (nodeID, projectID, sessionID string, explicitSession bool, err error) {
	if hasControlChar(rawQuery) {
		return "", "", "", false, errors.New("invalid query string")
	}
	vals, parseErr := url.ParseQuery(rawQuery)
	if parseErr != nil {
		return "", "", "", false, errors.New("invalid query string")
	}
	for _, key := range []string{"node_id", "project_id", "session_id"} {
		if len(vals[key]) > 1 {
			return "", "", "", false, fmt.Errorf("duplicate %s parameter", key)
		}
	}

	rawNode := vals.Get("node_id")
	if hasControlChar(rawNode) {
		return "", "", "", false, errors.New("invalid node_id")
	}
	nodeID = strings.TrimSpace(rawNode)
	if nodeID == "" || !validNodeID(nodeID) {
		return "", "", "", false, errors.New("invalid node_id")
	}

	rawProj := vals.Get("project_id")
	if hasControlChar(rawProj) {
		return "", "", "", false, errors.New("invalid project_id")
	}
	if rawProj != "" {
		projectID = strings.TrimSpace(rawProj)
		if projectID == "" || !validProjectID(projectID) {
			return "", "", "", false, errors.New("invalid project_id")
		}
	}

	rawSess := vals.Get("session_id")
	if hasControlChar(rawSess) {
		return "", "", "", false, errors.New("invalid session_id")
	}
	if rawSess == "" {
		sessionID = "default-" + projectID
	} else {
		sessionID = strings.TrimSpace(rawSess)
		if sessionID == "" || strings.Contains(sessionID, "..") || !ptySessionIDPattern.MatchString(sessionID) {
			return "", "", "", false, errors.New("invalid session_id")
		}
		explicitSession = true
	}
	return nodeID, projectID, sessionID, explicitSession, nil
}

func decodeStrictPtyFrame(w http.ResponseWriter, r *http.Request, dst *tunnelv1.PtyLiveFrame) (int, error) {
	if r.Body == nil {
		return http.StatusBadRequest, errors.New("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return http.StatusRequestEntityTooLarge, errors.New("request body exceeds 64 KiB limit")
		}
		return http.StatusBadRequest, errors.New("failed to read request body")
	}
	defer clear(raw)
	if len(bytes.TrimSpace(raw)) == 0 {
		return http.StatusBadRequest, errors.New("request body must not be empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return http.StatusBadRequest, errors.New("invalid JSON payload")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return http.StatusBadRequest, errors.New("request body must contain a single JSON object")
	}
	return 0, nil
}

func newControlPtyStreamHandler(nodeHub *hub.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeMethodNotAllowed(w, "GET, POST")
			return
		}
		if nodeHub == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok":    false,
				"error": "node hub unavailable",
			})
			return
		}
		nodeID, projectID, sessionID, explicitSession, err := parsePtyStreamQuery(r.URL.RawQuery)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}
		if r.Method == http.MethodPost {
			handleControlPtyInput(w, r, nodeHub, nodeID, projectID, sessionID, explicitSession)
			return
		}
		handleControlPtySSE(w, r, nodeHub, nodeID, projectID, sessionID)
	}
}

func handleControlPtyInput(
	w http.ResponseWriter,
	r *http.Request,
	nodeHub *hub.Hub,
	nodeID, projectID, sessionID string,
	explicitSession bool,
) {
	var frame tunnelv1.PtyLiveFrame
	if status, err := decodeStrictPtyFrame(w, r, &frame); err != nil {
		writeJSON(w, status, map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}
	defer clear(frame.Data)

	if hasControlChar(frame.SessionID) || len(frame.SessionID) > maxPtySessionIDLen ||
		hasControlChar(frame.Type) || len(frame.Type) > maxPtyFrameTypeLen {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": "invalid PTY frame",
		})
		return
	}
	if frame.SessionID != "" {
		trimmedSess := strings.TrimSpace(frame.SessionID)
		if trimmedSess == "" || strings.Contains(trimmedSess, "..") || !ptySessionIDPattern.MatchString(trimmedSess) {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"error": "invalid session_id",
			})
			return
		}
		if explicitSession && trimmedSess != sessionID {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":    false,
				"error": "session_id mismatch",
			})
			return
		}
		if !explicitSession {
			sessionID = trimmedSess
		}
	}
	frame.SessionID = sessionID

	stream, _, err := nodeHub.OpenStream(nodeID, tunnelv1.StreamHeader{
		StreamType: tunnelv1.StreamTypePty,
		ProjectID:  projectID,
		SessionID:  "input:" + sessionID,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":    false,
			"error": "pty stream unavailable",
		})
		return
	}
	defer func() { _ = stream.Close() }()

	_ = stream.SetWriteDeadline(time.Now().Add(ptyInputWriteTimeout))
	if err := tunnelv1.WriteFrame(stream, frame); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":    false,
			"error": "pty stream write failed",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func handleControlPtySSE(
	w http.ResponseWriter,
	r *http.Request,
	nodeHub *hub.Hub,
	nodeID, projectID, sessionID string,
) {
	rc := http.NewResponseController(w)
	// Clear the server WriteTimeout per request so live SSE streams do not truncate at 30s.
	_ = rc.SetWriteDeadline(time.Time{})

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":    false,
			"error": "streaming unsupported",
		})
		return
	}
	stream, _, err := nodeHub.OpenStream(nodeID, tunnelv1.StreamHeader{
		StreamType: tunnelv1.StreamTypePty,
		ProjectID:  projectID,
		SessionID:  "live:" + sessionID,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":    false,
			"error": "pty stream unavailable",
		})
		return
	}
	defer func() { _ = stream.Close() }()

	stopCancel := context.AfterFunc(r.Context(), func() {
		_ = stream.Close()
	})
	defer stopCancel()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	_ = rc.SetWriteDeadline(time.Now().Add(ptySSEWriteTimeout))
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()
	_ = rc.SetWriteDeadline(time.Time{})

	for {
		var frame tunnelv1.PtyLiveFrame
		if err := tunnelv1.ReadFrame(stream, &frame); err != nil {
			return
		}
		encoded, err := json.Marshal(ptySSEPayload{
			SessionID: frame.SessionID,
			Data:      string(frame.Data),
		})
		clear(frame.Data)
		if err != nil {
			continue
		}
		_ = rc.SetWriteDeadline(time.Now().Add(ptySSEWriteTimeout))
		if _, err := fmt.Fprintf(w, "data: %s\n\n", encoded); err != nil {
			return
		}
		flusher.Flush()
		_ = rc.SetWriteDeadline(time.Time{})
	}
}
