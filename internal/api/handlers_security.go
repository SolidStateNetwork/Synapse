package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultSecurityListLimit    = 50
	maxSecurityListLimit        = 500
	defaultSecurityNodeID       = "local-node"
	securityMutationTimeout     = 30 * time.Second
	securitySocketDeadlineGrace = 5 * time.Second
	maxSecurityApprovalLen      = 128
)

var (
	errSecurityBodyTooLarge = errors.New("security: request body too large")
	securitySlugRx          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

func (s *Server) beginSecurityMutation(parent context.Context, w http.ResponseWriter) (context.Context, context.CancelFunc) {
	timeout := securityMutationTimeout
	if s != nil && s.securityMutationTimeoutOverride > 0 {
		timeout = s.securityMutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + securitySocketDeadlineGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

func (s *Server) handleSecurityRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if r.Method != http.MethodGet {
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			rw.Header().Set("Allow", http.MethodGet)
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
		return
	}
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
		if s.deps.Security == nil {
			writeSecurityError(rw, securitysvc.ErrModuleUnavailable)
			return
		}
		s.serveSecurityStatus(rw, req, s.deps.Security)
	})
}

func (s *Server) handleSecuritySubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/security/"), "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}
	role := auth.RoleAdmin
	if r.Method == http.MethodGet {
		role = ""
	}
	allow, valid := matchSecurityRoute(parts, r.Method)
	if allow == "" {
		s.notFoundAfterAuth(w, r)
		return
	}
	if !valid {
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			rw.Header().Set("Allow", allow)
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
		return
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Security == nil {
			writeSecurityError(rw, securitysvc.ErrModuleUnavailable)
			return
		}
		s.serveSecuritySubpath(rw, req, sess, parts)
	})
}

func matchSecurityRoute(parts []string, method string) (allow string, valid bool) {
	switch {
	case len(parts) == 1 && parts[0] == "status":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 1 && (parts[0] == "lapi" || parts[0] == "fim" || parts[0] == "blocklist"):
		return "GET, POST", method == http.MethodGet || method == http.MethodPost
	case len(parts) == 2 && parts[0] == "lapi":
		return "GET, PATCH, DELETE", method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "lapi" && parts[2] == "probe":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && (parts[0] == "fim" || parts[0] == "blocklist"):
		return "GET, PUT, DELETE", method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "fim" && parts[2] == "evaluate":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 1 && parts[0] == "findings":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 2 && parts[0] == "findings":
		return http.MethodDelete, method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "findings" && parts[2] == "resolve":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "intrusion" && parts[1] == "evaluate":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 1 && parts[0] == "anomalies":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 1 && parts[0] == "scores":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 2 && parts[0] == "scores" && parts[1] == "evaluate":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "scores":
		return http.MethodDelete, method == http.MethodDelete
	default:
		return "", false
	}
}

func (s *Server) serveSecuritySubpath(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, parts []string) {
	svc, actor := s.deps.Security, "user:"+sess.User.Username
	switch parts[0] {
	case "status":
		s.serveSecurityStatus(w, r, svc)
	case "lapi":
		s.dispatchSecurityLAPI(w, r, svc, actor, parts)
	case "fim":
		s.dispatchSecurityFIM(w, r, svc, actor, parts)
	case "blocklist":
		s.dispatchSecurityBlocklist(w, r, svc, actor, parts)
	case "findings":
		s.dispatchSecurityFindings(w, r, svc, actor, parts)
	case "intrusion":
		s.serveSecurityEvaluateIntrusion(w, r, svc, actor)
	case "anomalies":
		s.serveSecurityPublishAnomaly(w, r, svc, actor)
	case "scores":
		s.dispatchSecurityScores(w, r, svc, actor, parts)
	}
}

func (s *Server) dispatchSecurityLAPI(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveSecurityListLAPI(w, r, svc)
	case len(parts) == 1:
		s.serveSecurityCreateLAPI(w, r, svc, actor)
	case len(parts) == 3:
		s.serveSecurityProbeLAPI(w, r, svc, actor, parts[1])
	case r.Method == http.MethodGet:
		serveSecurityGetItem(w, r, "target", parts[1], svc.GetLAPITarget)
	case r.Method == http.MethodPatch:
		s.serveSecurityPatchLAPI(w, r, svc, actor, parts[1])
	default:
		s.serveSecurityDeleteSimple(w, r, parts[1], actor, svc.DeleteLAPITarget)
	}
}

func (s *Server) dispatchSecurityFIM(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveSecurityListFIM(w, r, svc)
	case len(parts) == 1:
		s.serveSecurityUpsertFIM(w, r, svc, actor, "")
	case len(parts) == 3:
		s.serveSecurityEvaluateFIM(w, r, svc, actor, parts[1])
	case r.Method == http.MethodGet:
		serveSecurityGetItem(w, r, "baseline", parts[1], svc.GetFIMBaseline)
	case r.Method == http.MethodPut:
		s.serveSecurityUpsertFIM(w, r, svc, actor, parts[1])
	default:
		s.serveSecurityDeleteSimple(w, r, parts[1], actor, svc.DeleteFIMBaseline)
	}
}

func (s *Server) dispatchSecurityBlocklist(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveSecurityListBlocklist(w, r, svc)
	case len(parts) == 1:
		s.serveSecurityUpsertBlocklist(w, r, svc, actor, "")
	case r.Method == http.MethodGet:
		serveSecurityGetItem(w, r, "entry", parts[1], svc.GetBlocklistEntry)
	case r.Method == http.MethodPut:
		s.serveSecurityUpsertBlocklist(w, r, svc, actor, parts[1])
	default:
		s.serveSecurityDeleteBlocklist(w, r, svc, actor, parts[1])
	}
}

func (s *Server) dispatchSecurityFindings(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1:
		s.serveSecurityListFindings(w, r, svc)
	case len(parts) == 3:
		s.serveSecurityResolveFinding(w, r, svc, actor, parts[1])
	default:
		s.serveSecurityDeleteSimple(w, r, parts[1], actor, svc.DeleteFinding)
	}
}

func (s *Server) dispatchSecurityScores(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1:
		s.serveSecurityListScores(w, r, svc)
	case len(parts) == 2 && parts[1] == "evaluate":
		s.serveSecurityEvaluateScore(w, r, svc, actor)
	default:
		s.serveSecurityDeleteSimple(w, r, parts[1], actor, svc.DeleteScore)
	}
}

func serveSecurityGetItem[T any](w http.ResponseWriter, r *http.Request, key, id string, get func(context.Context, string) (T, error)) {
	if hasEdgeControl(id) {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	item, err := get(r.Context(), id)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", key: item})
}

func (s *Server) serveSecurityStatus(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service) {
	q, err := parseStrictSecurityQuery(r.URL.RawQuery)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	nodeID, err := parseSecurityOptionalQuery(q.Get("node_id"))
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if nodeID == "" {
		nodeID = defaultSecurityNodeID
	} else if !securitySlugRx.MatchString(nodeID) || strings.Contains(nodeID, "..") {
		writeSecurityError(w, securitysvc.ErrInvalidInput)
		return
	}
	st, err := svc.Status(r.Context(), nodeID)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "node_id": nodeID,
		"module_available": st.ModuleAvailable, "applier_available": st.ApplierAvailable,
		"lapi_target_count": st.LAPITargetCount, "fim_baseline_count": st.FIMBaselineCount,
		"open_finding_count": st.OpenFindingCount, "blocklist_count": st.BlocklistCount,
		"score_count": st.ScoreCount,
	})
}

func (s *Server) serveSecurityListLAPI(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service) {
	vals, limit, err := parseSecurityQueryFields(r, "node_id")
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	items, err := svc.ListLAPITargets(r.Context(), vals[0], limit)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if items == nil {
		items = []securitysvc.LAPITargetView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "targets": items})
}

func (s *Server) serveSecurityListFIM(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service) {
	vals, limit, err := parseSecurityQueryFields(r, "project_id", "node_id")
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	items, err := svc.ListFIMBaselines(r.Context(), vals[0], vals[1], limit)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if items == nil {
		items = []store.SecurityFIMBaselineRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "baselines": items})
}

func (s *Server) serveSecurityListBlocklist(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service) {
	vals, limit, err := parseSecurityQueryFields(r, "project_id", "node_id", "status")
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	items, err := svc.ListBlocklistEntries(r.Context(), vals[0], vals[1], vals[2], limit)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if items == nil {
		items = []store.SecurityBlocklistRecord{}
	}
	nodeID := vals[1]
	if nodeID == "" {
		nodeID = defaultSecurityNodeID
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()),
		"applier_available": svc.ApplierAvailable(r.Context(), nodeID), "entries": items,
	})
}

func (s *Server) serveSecurityListFindings(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service) {
	vals, limit, err := parseSecurityQueryFields(r, "project_id", "node_id", "category", "status")
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	items, err := svc.ListFindings(r.Context(), vals[0], vals[1], vals[2], vals[3], limit)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if items == nil {
		items = []store.SecurityFindingRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "findings": items})
}

func (s *Server) serveSecurityListScores(w http.ResponseWriter, r *http.Request, svc *securitysvc.Service) {
	vals, limit, err := parseSecurityQueryFields(r, "project_id", "node_id")
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	items, err := svc.ListScores(r.Context(), vals[0], vals[1], limit)
	if err != nil {
		writeSecurityError(w, err)
		return
	}
	if items == nil {
		items = []store.SecurityAuditScoreRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "scores": items})
}

func decodeSecurityJSON(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return securitysvc.ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errSecurityBodyTooLarge
		}
		return securitysvc.ErrInvalidInput
	}
	if len(raw) > maxJSONBytes {
		return errSecurityBodyTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return securitysvc.ErrInvalidInput
	}
	if string(trimmed) == "null" || strictUnmarshal(trimmed, dst) != nil {
		return securitysvc.ErrInvalidInput
	}
	return nil
}

func writeSecurityError(w http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "internal server error"
	switch {
	case errors.Is(err, errSecurityBodyTooLarge):
		code, msg = http.StatusRequestEntityTooLarge, "request body too large"
	case errors.Is(err, securitysvc.ErrInvalidInput):
		code, msg = http.StatusBadRequest, "invalid security request input"
	case errors.Is(err, securitysvc.ErrNotFound):
		code, msg = http.StatusNotFound, "security resource not found"
	case errors.Is(err, securitysvc.ErrApprovalRequired):
		code, msg = http.StatusConflict, "approval required for TIER_3_SUPERVISED security operation"
	case errors.Is(err, securitysvc.ErrConflict):
		code, msg = http.StatusConflict, "security resource conflict"
	case errors.Is(err, securitysvc.ErrCapacityExceeded):
		code, msg = http.StatusConflict, "security resource limit reached"
	case errors.Is(err, securitysvc.ErrValidationFailed):
		if strings.Contains(err.Error(), "anti_lockout_") {
			code, msg = http.StatusUnprocessableEntity, "security anti-lockout guard blocked target"
		} else {
			code, msg = http.StatusUnprocessableEntity, "security validation failed"
		}
	case errors.Is(err, securitysvc.ErrModuleUnavailable):
		code, msg = http.StatusServiceUnavailable, "security module unavailable"
	case errors.Is(err, securitysvc.ErrApplierUnavailable):
		code, msg = http.StatusServiceUnavailable, "security applier unavailable"
	case errors.Is(err, securitysvc.ErrCheckpointUnavailable):
		code, msg = http.StatusServiceUnavailable, "pre-flight checkpoint unavailable"
	case errors.Is(err, securitysvc.ErrVaultUnavailable):
		code, msg = http.StatusServiceUnavailable, "security vault credentials unavailable"
	case errors.Is(err, securitysvc.ErrApplierFailed):
		code, msg = http.StatusBadGateway, "security applier operation failed"
	}
	writeError(w, code, msg)
}
