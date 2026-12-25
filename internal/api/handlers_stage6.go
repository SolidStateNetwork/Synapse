package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

const (
	defaultStage6ListLimit    = 200
	maxStage6ListLimit        = 500
	stage6MutationTimeout     = 30 * time.Second
	stage6SocketDeadlineGrace = 5 * time.Second
	stage6WebhookPath         = "/api/v2/playbooks/webhook"
)

var (
	errStage6BodyTooLarge = errors.New("stage6: request body too large")
	stage6SlugRx          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

func (s *Server) beginStage6Mutation(parent context.Context, w http.ResponseWriter) (context.Context, context.CancelFunc) {
	timeout := stage6MutationTimeout
	if s != nil && s.stage6MutationTimeoutOverride > 0 {
		timeout = s.stage6MutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + stage6SocketDeadlineGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

func readStage6Body(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, errStage6BodyTooLarge
		}
		return nil, stage6svc.ErrInvalidInput
	}
	if len(raw) > maxJSONBytes {
		return nil, errStage6BodyTooLarge
	}
	return raw, nil
}

func decodeStage6JSON(r *http.Request, dst any, allowEmpty bool) error {
	raw, err := readStage6Body(r)
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return stage6svc.ErrInvalidInput
	}
	if string(trimmed) == "null" || strictUnmarshal(trimmed, dst) != nil {
		return stage6svc.ErrInvalidInput
	}
	return nil
}

func hasStage6Control(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl)
}

func parseStrictStage6Query(rawQuery string, allowed ...string) (map[string]string, error) {
	out := make(map[string]string, len(allowed))
	if rawQuery == "" {
		return out, nil
	}
	if hasStage6Control(rawQuery) {
		return nil, stage6svc.ErrInvalidInput
	}
	allowSet := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		allowSet[k] = true
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, stage6svc.ErrInvalidInput
	}
	for k, v := range vals {
		if !allowSet[k] || len(v) != 1 || hasStage6Control(v[0]) {
			return nil, stage6svc.ErrInvalidInput
		}
		out[k] = strings.TrimSpace(v[0])
	}
	return out, nil
}

func parseStage6Limit(raw string) (int, error) {
	if raw == "" {
		return defaultStage6ListLimit, nil
	}
	if hasStage6Control(raw) {
		return 0, stage6svc.ErrInvalidInput
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, stage6svc.ErrInvalidInput
	}
	if n > maxStage6ListLimit {
		return maxStage6ListLimit, nil
	}
	return n, nil
}

func writeStage6Error(w http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "internal server error"
	switch {
	case errors.Is(err, errStage6BodyTooLarge):
		code, msg = http.StatusRequestEntityTooLarge, "request body too large"
	case errors.Is(err, stage6svc.ErrInvalidInput):
		code, msg = http.StatusBadRequest, "invalid stage6 request input"
	case errors.Is(err, stage6svc.ErrNotFound):
		code, msg = http.StatusNotFound, "stage6 resource not found"
	case errors.Is(err, stage6svc.ErrApprovalRequired):
		code, msg = http.StatusConflict, "approval required for TIER_3_SUPERVISED operation"
	case errors.Is(err, stage6svc.ErrConflict):
		code, msg = http.StatusConflict, "stage6 resource conflict"
	case errors.Is(err, stage6svc.ErrCapacityExceeded):
		code, msg = http.StatusConflict, "stage6 resource limit reached"
	case errors.Is(err, stage6svc.ErrProtectedCartridge):
		code, msg = http.StatusConflict, "built-in cartridge is read-only"
	case errors.Is(err, stage6svc.ErrCanaryRequired):
		code, msg = http.StatusConflict, "canary verification required before fleet apply"
	case errors.Is(err, stage6svc.ErrWebhookUnauthorized), errors.Is(err, stage6svc.ErrWebhookReplay):
		code, msg = http.StatusUnauthorized, "webhook authentication failed"
	case errors.Is(err, stage6svc.ErrCleanRoomViolation):
		code, msg = http.StatusUnprocessableEntity, "public clean-room policy violation"
	case errors.Is(err, stage6svc.ErrSignatureInvalid):
		code, msg = http.StatusUnprocessableEntity, "signature verification failed"
	case errors.Is(err, stage6svc.ErrCycleDetected):
		code, msg = http.StatusUnprocessableEntity, "cycle detected in playbook DAG"
	case errors.Is(err, stage6svc.ErrApplierUnavailable):
		code, msg = http.StatusServiceUnavailable, "stage6 applier unavailable"
	case errors.Is(err, stage6svc.ErrCheckpointUnavailable):
		code, msg = http.StatusServiceUnavailable, "pre-flight checkpoint unavailable"
	case errors.Is(err, stage6svc.ErrVaultUnavailable):
		code, msg = http.StatusServiceUnavailable, "stage6 vault unavailable"
	}
	writeError(w, code, msg)
}

func (s *Server) serveStage6Session(w http.ResponseWriter, r *http.Request, requiredRole string, fn authedHandlerFunc) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	s.requireAuthenticated(w, r, requiredRole, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Stage6 == nil {
			writeStage6Error(rw, stage6svc.ErrApplierUnavailable)
			return
		}
		fn(rw, req, sess)
	})
}

func (s *Server) rejectStage6Method(w http.ResponseWriter, r *http.Request, allow string) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
		rw.Header().Set("Allow", allow)
		writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
	})
}

func (s *Server) handleBlueprintsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.rejectStage6Method(w, r, http.MethodGet)
		return
	}
	s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
		q, err := parseStrictStage6Query(req.URL.RawQuery, "project_id", "node_id", "limit")
		if err != nil {
			writeStage6Error(rw, err)
			return
		}
		limit, err := parseStage6Limit(q["limit"])
		if err != nil {
			writeStage6Error(rw, err)
			return
		}
		status, err := s.deps.Stage6.Status(req.Context(), q["project_id"], q["node_id"])
		if err != nil {
			writeStage6Error(rw, err)
			return
		}
		if status.ActiveCartridges == nil {
			status.ActiveCartridges = []string{}
		}
		catalog := s.deps.Stage6.ListBlueprintCatalog()
		if catalog == nil {
			catalog = []stage6svc.BlueprintCatalogEntry{}
		}
		deps, err := s.deps.Stage6.ListBlueprintDeployments(req.Context(), q["project_id"], q["node_id"], limit)
		if err != nil {
			writeStage6Error(rw, err)
			return
		}
		if deps == nil {
			deps = []stage6svc.BlueprintDeploymentView{}
		}
		writeJSON(rw, http.StatusOK, map[string]any{
			"ok": true, "mode": "stage6", "status": status, "catalog": catalog, "deployments": deps,
		})
	})
}

func (s *Server) handleBlueprintsSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/blueprints/"), "/")
	if len(parts) != 2 || parts[0] == "" || (parts[1] != "deploy" && parts[1] != "undeploy") {
		s.notFoundAfterAuth(w, r)
		return
	}
	if r.Method != http.MethodPost {
		s.rejectStage6Method(w, r, http.MethodPost)
		return
	}
	s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
		defer cancel()
		actor := "user:" + sess.User.Username
		if parts[1] == "deploy" {
			var body struct {
				ProjectID   string `json:"project_id,omitempty"`
				NodeID      string `json:"node_id,omitempty"`
				Port        int    `json:"port,omitempty"`
				BindAddress string `json:"bind_address,omitempty"`
				CORSPolicy  string `json:"cors_policy,omitempty"`
				ApprovalID  string `json:"approval_id,omitempty"`
			}
			if err := decodeStage6JSON(req, &body, true); err != nil {
				writeStage6Error(rw, err)
				return
			}
			dep, err := s.deps.Stage6.DeployBlueprint(ctx, actor, stage6svc.BlueprintDeployInput{
				ProjectID: body.ProjectID, NodeID: body.NodeID, BlueprintID: parts[0],
				Port: body.Port, BindAddress: body.BindAddress, CORSPolicy: body.CORSPolicy, ApprovalID: body.ApprovalID,
			})
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "deployment": dep})
			return
		}
		var body struct {
			ProjectID  string `json:"project_id,omitempty"`
			NodeID     string `json:"node_id,omitempty"`
			ApprovalID string `json:"approval_id,omitempty"`
		}
		if err := decodeStage6JSON(req, &body, true); err != nil {
			writeStage6Error(rw, err)
			return
		}
		dep, err := s.deps.Stage6.UndeployBlueprint(ctx, actor, body.ProjectID, body.NodeID, parts[0], body.ApprovalID)
		if err != nil {
			writeStage6Error(rw, err)
			return
		}
		writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "deployment": dep})
	})
}
