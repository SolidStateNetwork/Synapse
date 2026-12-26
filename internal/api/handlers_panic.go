package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) handlePanicSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	// Strict R3 AI/MCP exclusion: never accept MCP API keys or Bearer tokens on panic routes,
	// even if a browser session cookie is also present.
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/panic/")
	parts := strings.Split(rest, "/")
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

	valid := false
	allow := ""
	switch {
	case len(parts) == 1 && (parts[0] == "status" || parts[0] == "actions" || parts[0] == "verifications"):
		allow = http.MethodGet
		valid = r.Method == http.MethodGet
	case len(parts) == 1 && parts[0] == "drills":
		allow = "GET, POST"
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
	case len(parts) == 2 && parts[0] == "totp" && (parts[1] == "enroll" || parts[1] == "activate"):
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	case len(parts) == 1 && parts[0] == "transition":
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	case len(parts) == 2 && parts[0] == "bundle" && parts[1] == "export":
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	default:
		s.notFoundAfterAuth(w, r)
		return
	}

	if !valid {
		w.Header().Set("Allow", allow)
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
		return
	}

	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Panic == nil {
			writePanicError(rw, panicsvc.ErrModuleUnavailable)
			return
		}
		s.servePanicSubpath(rw, req, sess, parts)
	})
}

func hasMCPOrBearerAuthHeader(r *http.Request) bool {
	for _, v := range r.Header.Values("X-Synapse-MCP-Key") {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	for _, v := range r.Header.Values("Authorization") {
		authz := strings.ToLower(strings.TrimSpace(v))
		if authz == "bearer" || strings.HasPrefix(authz, "bearer ") || strings.HasPrefix(authz, "bearer\t") {
			return true
		}
	}
	return false
}

func (s *Server) servePanicSubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.Panic
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "status":
		s.servePanicStatusGet(w, r, svc)
	case len(parts) == 1 && parts[0] == "actions":
		s.servePanicActionsList(w, r, svc)
	case len(parts) == 1 && parts[0] == "verifications":
		s.servePanicVerificationsList(w, r, svc)
	case len(parts) == 1 && parts[0] == "drills" && r.Method == http.MethodGet:
		s.servePanicDrillsList(w, r, svc)
	case len(parts) == 1 && parts[0] == "drills":
		s.servePanicDrillRun(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "totp" && parts[1] == "enroll":
		s.servePanicTOTPEnroll(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "totp" && parts[1] == "activate":
		s.servePanicTOTPActivate(w, r, svc, actor)
	case len(parts) == 1 && parts[0] == "transition":
		s.servePanicTransition(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "bundle" && parts[1] == "export":
		s.servePanicBundleExport(w, r, svc, actor)
	}
}

func (s *Server) servePanicStatusGet(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service) {
	nodeID, err := parseOptionalPanicNodeID(r.URL.Query().Get("node_id"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	state, err := svc.GetState(r.Context(), nodeID)
	if err != nil {
		writePanicError(w, err)
		return
	}
	states, err := svc.ListStates(r.Context())
	if err != nil {
		writePanicError(w, err)
		return
	}
	if states == nil {
		states = []store.PanicStateRecord{}
	}
	chainValid, actionCount, err := svc.VerifyActionChain(r.Context())
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"mode":               "shadow",
		"module_available":   svc.ModuleAvailable(r.Context()),
		"state":              state,
		"states":             states,
		"action_chain_valid": chainValid,
		"action_count":       actionCount,
	})
}

func (s *Server) servePanicActionsList(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service) {
	nodeID, err := parseOptionalPanicNodeID(r.URL.Query().Get("node_id"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	limit, err := parsePanicQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	actions, err := svc.ListActions(r.Context(), nodeID, limit)
	if err != nil {
		writePanicError(w, err)
		return
	}
	if actions == nil {
		actions = []store.PanicActionRecord{}
	}
	chainValid, _, err := svc.VerifyActionChain(r.Context())
	if err != nil {
		writePanicError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"mode":               "shadow",
		"action_chain_valid": chainValid,
		"actions":            actions,
	})
}

func (s *Server) servePanicVerificationsList(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service) {
	nodeID, err := parseOptionalPanicNodeID(r.URL.Query().Get("node_id"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	limit, err := parsePanicQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	verifs, err := svc.ListTOTPVerifications(r.Context(), nodeID, limit)
	if err != nil {
		writePanicError(w, err)
		return
	}
	if verifs == nil {
		verifs = []store.PanicTOTPVerificationRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"mode":          "shadow",
		"verifications": verifs,
	})
}

func (s *Server) servePanicDrillsList(w http.ResponseWriter, r *http.Request, svc *panicsvc.Service) {
	nodeID, err := parseOptionalPanicNodeID(r.URL.Query().Get("node_id"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	limit, err := parsePanicQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writePanicError(w, err)
		return
	}
	drills, err := svc.ListDrills(r.Context(), nodeID, limit)
	if err != nil {
		writePanicError(w, err)
		return
	}
	if drills == nil {
		drills = []store.PanicDrillRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"mode":   "shadow",
		"drills": drills,
	})
}

func parseOptionalPanicNodeID(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", panicsvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	return panicsvc.NormalizeNodeID(trimmed)
}

func parsePanicQueryLimit(raw string) (int, error) {
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return 0, panicsvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return store.DefaultPanicListLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > store.MaxPanicListLimit {
		return 0, panicsvc.ErrInvalidInput
	}
	return n, nil
}

func decodeOptionalStrictPanicJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return panicsvc.ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	return strictUnmarshal(trimmed, dst)
}

func writePanicError(w http.ResponseWriter, err error) {
	code, msg := http.StatusBadGateway, "panic request failed"
	switch {
	case errors.Is(err, panicsvc.ErrProtectedPortViolation):
		code, msg = http.StatusBadRequest, "protected break-glass port cannot be shielded"
	case errors.Is(err, panicsvc.ErrTOTPRequired):
		code, msg = http.StatusBadRequest, "break-glass TOTP code required"
	case errors.Is(err, panicsvc.ErrInvalidInput), errors.Is(err, panicsvc.ErrPathViolation), errors.Is(err, opsguard.ErrInvalidInput):
		code, msg = http.StatusBadRequest, "invalid panic request input"
	case errors.Is(err, opsguard.ErrSelfLockout):
		code, msg = http.StatusBadRequest, "blocked by anti-lockout guard"
	case errors.Is(err, panicsvc.ErrAIActorForbidden):
		code, msg = http.StatusForbidden, "autonomous AI/MCP actor forbidden"
	case errors.Is(err, panicsvc.ErrNotFound):
		code, msg = http.StatusNotFound, "panic resource not found"
	case errors.Is(err, panicsvc.ErrTOTPReplayedCode):
		code, msg = http.StatusConflict, "replayed break-glass TOTP code"
	case errors.Is(err, panicsvc.ErrTOTPPendingNotFound):
		code, msg = http.StatusConflict, "pending break-glass TOTP enrollment not found"
	case errors.Is(err, panicsvc.ErrTOTPNotConfigured):
		code, msg = http.StatusConflict, "break-glass TOTP not configured"
	case errors.Is(err, panicsvc.ErrCapacity), errors.Is(err, opsguard.ErrCapacity):
		code, msg = http.StatusConflict, "panic resource limit reached"
	case errors.Is(err, panicsvc.ErrConflict):
		code, msg = http.StatusConflict, "panic resource conflict"
	case errors.Is(err, panicsvc.ErrBundleTooLarge):
		code, msg = http.StatusRequestEntityTooLarge, "break-glass bundle exceeds size limit"
	case errors.Is(err, panicsvc.ErrTOTPInvalidCode):
		// Intentionally 422 (never 401) so UI never mistakes a mistyped panic code for an expired session.
		code, msg = http.StatusUnprocessableEntity, "invalid break-glass TOTP code"
	case errors.Is(err, panicsvc.ErrTOTPRateLimited):
		code, msg = http.StatusTooManyRequests, "break-glass TOTP rate limit exceeded"
	case errors.Is(err, panicsvc.ErrModuleUnavailable):
		code, msg = http.StatusServiceUnavailable, "panic module unavailable"
	case errors.Is(err, panicsvc.ErrSecretsUnavailable):
		code, msg = http.StatusServiceUnavailable, "panic secret store unavailable"
	}
	writeError(w, code, msg)
}
