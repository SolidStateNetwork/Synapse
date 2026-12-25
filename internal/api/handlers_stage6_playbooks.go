package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

var stage6Hex64LowerRx = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Server) handlePlaybooksRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			q, err := parseStrictStage6Query(req.URL.RawQuery, "project_id", "limit")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			limit, err := parseStage6Limit(q["limit"])
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			pbs, err := s.deps.Stage6.ListPlaybooks(req.Context(), q["project_id"], limit)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if pbs == nil {
				pbs = []stage6svc.PlaybookView{}
			}
			for i := range pbs {
				if pbs[i].Steps == nil {
					pbs[i].Steps = []stage6svc.PlaybookStep{}
				}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "playbooks": pbs})
		})
	case http.MethodPost:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			var body stage6svc.PlaybookInput
			if err := decodeStage6JSON(req, &body, false); err != nil {
				writeStage6Error(rw, err)
				return
			}
			if strings.EqualFold(strings.TrimSpace(body.ID), "webhook") {
				writeError(rw, http.StatusBadRequest, "reserved playbook id")
				return
			}
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			pb, err := s.deps.Stage6.SavePlaybook(ctx, "user:"+sess.User.Username, body)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if pb.Steps == nil {
				pb.Steps = []stage6svc.PlaybookStep{}
			}
			writeJSON(rw, http.StatusCreated, map[string]any{"ok": true, "mode": "stage6", "playbook": pb})
		})
	default:
		s.rejectStage6Method(w, r, "GET, POST")
	}
}

func (s *Server) handlePlaybooksSubpath(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == stage6WebhookPath {
		s.handlePlaybookWebhook(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/playbooks/"), "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}
	switch {
	case len(parts) == 1:
		s.dispatchPlaybookItem(w, r, parts[0])
	case len(parts) == 2 && parts[1] == "run":
		s.dispatchPlaybookAction(w, r, parts[0], "run")
	case len(parts) == 3 && parts[1] == "webhook" && parts[2] == "rotate":
		s.dispatchPlaybookAction(w, r, parts[0], "rotate")
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) dispatchPlaybookItem(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			q, err := parseStrictStage6Query(req.URL.RawQuery, "limit")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			limit, err := parseStage6Limit(q["limit"])
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			pb, err := s.deps.Stage6.GetPlaybook(req.Context(), id)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if pb.Steps == nil {
				pb.Steps = []stage6svc.PlaybookStep{}
			}
			runs, err := s.deps.Stage6.ListPlaybookRuns(req.Context(), id, limit)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if runs == nil {
				runs = []stage6svc.PlaybookRunView{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "playbook": pb, "runs": runs})
		})
	case http.MethodPut, http.MethodPatch:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			var body stage6svc.PlaybookInput
			if err := decodeStage6JSON(req, &body, false); err != nil {
				writeStage6Error(rw, err)
				return
			}
			if body.ID != "" && body.ID != id {
				writeStage6Error(rw, stage6svc.ErrInvalidInput)
				return
			}
			body.ID = id
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			pb, err := s.deps.Stage6.SavePlaybook(ctx, "user:"+sess.User.Username, body)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			if pb.Steps == nil {
				pb.Steps = []stage6svc.PlaybookStep{}
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "playbook": pb})
		})
	case http.MethodDelete:
		s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			if err := s.deps.Stage6.DeletePlaybook(ctx, "user:"+sess.User.Username, id); err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "deleted": id})
		})
	default:
		s.rejectStage6Method(w, r, "GET, PUT, PATCH, DELETE")
	}
}

func (s *Server) dispatchPlaybookAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		s.rejectStage6Method(w, r, http.MethodPost)
		return
	}
	s.serveStage6Session(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		var empty struct{}
		if err := decodeStage6JSON(req, &empty, true); err != nil {
			writeStage6Error(rw, err)
			return
		}
		ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
		defer cancel()
		actor := "user:" + sess.User.Username
		if action == "run" {
			run, err := s.deps.Stage6.RunPlaybook(ctx, actor, id, "manual")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "run": run})
			return
		}
		res, err := s.deps.Stage6.RotatePlaybookWebhook(ctx, actor, id)
		if err != nil {
			writeStage6Error(rw, err)
			return
		}
		writeJSON(rw, http.StatusOK, map[string]any{
			"ok": true, "mode": "stage6", "playbook_id": res.PlaybookID, "secret": res.Secret, "updated_at": res.UpdatedAt,
		})
	})
}

func (s *Server) handlePlaybookWebhook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		s.serveStage6Session(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			if _, err := parseStrictStage6Query(req.URL.RawQuery); err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{
				"ok":                true,
				"mode":              "stage6",
				"algorithm":         "HMAC-SHA256",
				"signature_headers": []string{"X-Synapse-Signature", "X-Hub-Signature-256"},
				"timestamp_header":  "X-Synapse-Timestamp",
				"max_skew_seconds":  stage6svc.WebhookMaxSkewSeconds,
				"endpoint":          stage6WebhookPath,
			})
		})
	case http.MethodPost:
		sigVals, hubVals, tsVals := r.Header.Values("X-Synapse-Signature"), r.Header.Values("X-Hub-Signature-256"), r.Header.Values("X-Synapse-Timestamp")
		hasSig := len(sigVals) > 0 || len(hubVals) > 0
		if len(sigVals) > 1 || len(hubVals) > 1 || len(tsVals) > 1 {
			if hasSig {
				writeStage6Error(w, stage6svc.ErrWebhookUnauthorized)
			} else {
				writeStage6Error(w, stage6svc.ErrInvalidInput)
			}
			return
		}
		if hasSig {
			if r.URL.RawQuery != "" || r.URL.ForceQuery {
				writeStage6Error(w, stage6svc.ErrInvalidInput)
				return
			}
			raw, err := readStage6Body(r)
			if err != nil {
				writeStage6Error(w, err)
				return
			}
			s.serveWebhookHMAC(w, r, raw)
			return
		}
		if hasMCPOrBearerAuthHeader(r) {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			if req.URL.RawQuery != "" || req.URL.ForceQuery {
				writeStage6Error(rw, stage6svc.ErrInvalidInput)
				return
			}
			if s.deps.Stage6 == nil {
				writeStage6Error(rw, stage6svc.ErrApplierUnavailable)
				return
			}
			raw, err := readStage6Body(req)
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			trimmed := bytes.TrimSpace(raw)
			var body struct {
				PlaybookID string          `json:"playbook_id"`
				Event      string          `json:"event,omitempty"`
				Payload    json.RawMessage `json:"payload,omitempty"`
			}
			if len(trimmed) == 0 || string(trimmed) == "null" || strictUnmarshal(trimmed, &body) != nil || strings.TrimSpace(body.PlaybookID) == "" {
				writeStage6Error(rw, stage6svc.ErrInvalidInput)
				return
			}
			if hasSecret, serr := jsonContainsKeyTokenStream(body.Payload, "webhook_secret"); serr != nil || hasSecret {
				writeStage6Error(rw, stage6svc.ErrInvalidInput)
				return
			}
			ctx, cancel := s.beginStage6Mutation(req.Context(), rw)
			defer cancel()
			run, err := s.deps.Stage6.RunPlaybook(ctx, "user:"+sess.User.Username, body.PlaybookID, "webhook")
			if err != nil {
				writeStage6Error(rw, err)
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "run": run})
		})
	default:
		s.rejectStage6Method(w, r, "GET, POST")
	}
}

func validateWebhookSigHeaderFormat(primary, hub string) bool {
	p, h := strings.TrimSpace(primary), strings.TrimSpace(hub)
	pHex, hHex := strings.TrimPrefix(p, "sha256="), strings.TrimPrefix(h, "sha256=")
	if p != "" && h != "" && (pHex != hHex || pHex == "") {
		return false
	}
	chosen := pHex
	if chosen == "" {
		chosen = hHex
	}
	return stage6Hex64LowerRx.MatchString(chosen)
}

func (s *Server) serveWebhookHMAC(w http.ResponseWriter, r *http.Request, raw []byte) {
	if s.deps.Stage6 == nil {
		writeStage6Error(w, stage6svc.ErrApplierUnavailable)
		return
	}
	tsStr := strings.TrimSpace(r.Header.Get("X-Synapse-Timestamp"))
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || tsStr == "" {
		writeStage6Error(w, stage6svc.ErrWebhookUnauthorized)
		return
	}
	skew := time.Now().UTC().Unix() - tsUnix
	if skew < -stage6svc.WebhookMaxSkewSeconds || skew > stage6svc.WebhookMaxSkewSeconds {
		writeStage6Error(w, stage6svc.ErrWebhookUnauthorized)
		return
	}
	primary, hub := r.Header.Get("X-Synapse-Signature"), r.Header.Get("X-Hub-Signature-256")
	if !validateWebhookSigHeaderFormat(primary, hub) {
		writeStage6Error(w, stage6svc.ErrWebhookUnauthorized)
		return
	}
	var meta struct {
		PlaybookID string `json:"playbook_id"`
	}
	if json.Unmarshal(raw, &meta) != nil || !stage6SlugRx.MatchString(meta.PlaybookID) || strings.Contains(meta.PlaybookID, "..") {
		writeStage6Error(w, stage6svc.ErrWebhookUnauthorized)
		return
	}
	ctx, cancel := s.beginStage6Mutation(r.Context(), w)
	defer cancel()
	run, err := s.deps.Stage6.TriggerPlaybookWebhook(ctx, stage6svc.WebhookTriggerInput{
		PlaybookID: meta.PlaybookID, Timestamp: tsStr, Signature: primary, HubSignature: hub, RawBody: raw,
	})
	if err != nil {
		writeStage6Error(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "stage6", "run": run})
}

func jsonContainsKeyTokenStream(raw []byte, forbidden string) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, nil
	}
	type frame struct{ isObj, expectKey bool }
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var stack []frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if len(stack) != 0 {
				return false, errors.New("unclosed JSON container")
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				stack = append(stack, frame{isObj: true, expectKey: true})
			case '[':
				stack = append(stack, frame{isObj: false, expectKey: false})
			case '}', ']':
				if len(stack) == 0 {
					return false, errors.New("unexpected closing delimiter")
				}
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectKey = true
				}
			}
			continue
		}
		if len(stack) > 0 && stack[len(stack)-1].isObj {
			top := &stack[len(stack)-1]
			if top.expectKey {
				key, ok := tok.(string)
				if !ok {
					return false, errors.New("expected object key")
				}
				if strings.EqualFold(key, forbidden) {
					return true, nil
				}
				top.expectKey = false
			} else {
				top.expectKey = true
			}
		}
	}
}
