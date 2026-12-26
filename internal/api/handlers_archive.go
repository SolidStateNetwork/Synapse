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

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultArchiveListLimit    = 50
	maxArchiveListLimit        = 500
	archiveMutationTimeout     = 30 * time.Second
	archiveSocketDeadlineGrace = 5 * time.Second
)

var (
	errArchiveBodyTooLarge = errors.New("archive: request body too large")
	archiveSlugRx          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

func (s *Server) beginArchiveMutation(parent context.Context, w http.ResponseWriter) (context.Context, context.CancelFunc) {
	timeout := archiveMutationTimeout
	if s != nil && s.archiveMutationTimeoutOverride > 0 {
		timeout = s.archiveMutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + archiveSocketDeadlineGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

func isValidArchiveSlug(id string) bool {
	if hasEdgeControl(id) {
		return false
	}
	return archiveSlugRx.MatchString(id) && !strings.Contains(id, "..")
}

func (s *Server) handleArchiveRoute(w http.ResponseWriter, r *http.Request) {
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
		if s.deps.Archive == nil {
			writeArchiveError(rw, archivesvc.ErrModuleUnavailable)
			return
		}
		s.serveArchiveStatus(rw, req, s.deps.Archive)
	})
}

func (s *Server) handleArchiveSubpath(rawW http.ResponseWriter, r *http.Request) {
	rawW.Header().Set("Cache-Control", "no-store")
	w := healthResponseWriter{rawW}
	if hasMCPOrBearerAuthHeader(r) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/archive/"), "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}
	// Reserved policy segment "prune": PATCH and DELETE return 400 after admin auth/CSRF.
	if len(parts) == 2 && parts[0] == "policies" && parts[1] == "prune" &&
		(r.Method == http.MethodPatch || r.Method == http.MethodDelete) {
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			if s.deps.Archive == nil {
				writeArchiveError(rw, archivesvc.ErrModuleUnavailable)
				return
			}
			writeArchiveError(rw, archivesvc.ErrInvalidInput)
		})
		return
	}
	allow, valid := matchArchiveRoute(parts, r.Method)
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
	role := auth.RoleAdmin
	if r.Method == http.MethodGet && !(len(parts) == 3 && parts[0] == "snapshots" && parts[2] == "export") {
		role = ""
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Archive == nil {
			writeArchiveError(rw, archivesvc.ErrModuleUnavailable)
			return
		}
		s.serveArchiveSubpath(rawW, rw, req, sess, parts)
	})
}

func matchArchiveRoute(parts []string, method string) (allow string, valid bool) {
	switch {
	case len(parts) == 1 && parts[0] == "status":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 1 && parts[0] == "policies":
		return "GET, POST", method == http.MethodGet || method == http.MethodPost
	case len(parts) == 2 && parts[0] == "policies" && parts[1] == "prune":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "policies":
		return "GET, PATCH, DELETE", method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
	case len(parts) == 1 && parts[0] == "rollups":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 2 && parts[0] == "rollups" && parts[1] == "compact":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "rollups":
		return http.MethodDelete, method == http.MethodDelete
	case len(parts) == 1 && parts[0] == "snapshots":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 2 && parts[0] == "snapshots" && parts[1] == "seal":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "snapshots":
		return http.MethodDelete, method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "snapshots" && parts[2] == "verify":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 3 && parts[0] == "snapshots" && parts[2] == "export":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 1 && parts[0] == "reports":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 2 && parts[0] == "reports" && parts[1] == "generate":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "reports":
		return "GET, DELETE", method == http.MethodGet || method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "reports" && parts[2] == "export":
		return http.MethodGet, method == http.MethodGet
	default:
		return "", false
	}
}

func (s *Server) serveArchiveSubpath(rawW, w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, parts []string) {
	svc, actor := s.deps.Archive, "user:"+sess.User.Username
	switch parts[0] {
	case "status":
		s.serveArchiveStatus(w, r, svc)
	case "policies":
		s.dispatchArchivePolicies(w, r, svc, actor, parts)
	case "rollups":
		s.dispatchArchiveRollups(w, r, svc, actor, parts)
	case "snapshots":
		s.dispatchArchiveSnapshots(rawW, w, r, svc, actor, parts)
	case "reports":
		s.dispatchArchiveReports(rawW, w, r, svc, actor, parts)
	}
}

func (s *Server) dispatchArchivePolicies(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveArchiveListPolicies(w, r, svc)
	case len(parts) == 1:
		s.serveArchiveCreatePolicy(w, r, svc, actor)
	case parts[1] == "prune":
		s.serveArchivePrune(w, r, svc, actor)
	case r.Method == http.MethodGet:
		serveArchiveGetItem(w, r, "policy", parts[1], svc.GetPolicy)
	case r.Method == http.MethodPatch:
		s.serveArchivePatchPolicy(w, r, svc, actor, parts[1])
	default:
		s.serveArchiveDeleteSimple(w, r, parts[1], actor, svc.DeletePolicy)
	}
}

func (s *Server) dispatchArchiveRollups(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1:
		s.serveArchiveListRollups(w, r, svc)
	case parts[1] == "compact":
		s.serveArchiveCompactRollup(w, r, svc, actor)
	default:
		s.serveArchiveDeleteSimple(w, r, parts[1], actor, svc.DeleteRollup)
	}
}

func (s *Server) dispatchArchiveSnapshots(rawW, w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1:
		s.serveArchiveListSnapshots(w, r, svc)
	case len(parts) == 2 && parts[1] == "seal":
		s.serveArchiveSealSnapshot(w, r, svc, actor)
	case len(parts) == 2:
		s.serveArchiveDeleteSimple(w, r, parts[1], actor, svc.DeleteSnapshot)
	case parts[2] == "verify":
		s.serveArchiveVerifySnapshot(w, r, svc, actor, parts[1])
	default:
		s.serveArchiveExportSnapshot(rawW, w, r, svc, parts[1])
	}
}

func (s *Server) dispatchArchiveReports(rawW, w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1:
		s.serveArchiveListReports(w, r, svc)
	case len(parts) == 2 && parts[1] == "generate":
		s.serveArchiveGenerateReport(w, r, svc, actor)
	case len(parts) == 2 && r.Method == http.MethodGet:
		serveArchiveGetItem(w, r, "report", parts[1], svc.GetReport)
	case len(parts) == 2:
		s.serveArchiveDeleteSimple(w, r, parts[1], actor, svc.DeleteReport)
	default:
		s.serveArchiveExportReport(rawW, w, r, svc, parts[1])
	}
}

func serveArchiveGetItem[T any](w http.ResponseWriter, r *http.Request, key, id string, get func(context.Context, string) (T, error)) {
	if !isValidArchiveSlug(id) || rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	item, err := get(r.Context(), id)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", key: item})
}

func (s *Server) serveArchiveStatus(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service) {
	if rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	st, err := svc.Status(r.Context())
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"mode":             "shadow",
		"module_available": st.ModuleAvailable,
		"policy_count":     st.PolicyCount,
		"rollup_count":     st.RollupCount,
		"digest_count":     st.DigestCount,
		"report_count":     st.ReportCount,
	})
}

func (s *Server) serveArchiveListPolicies(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service) {
	vals, limit, err := parseArchiveQueryFields(r, "tenant_id", "project_id")
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	items, err := svc.ListPolicies(r.Context(), vals[0], vals[1], limit)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	if items == nil {
		items = []store.ArchivePolicyRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "policies": items,
	})
}

func (s *Server) serveArchiveListRollups(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service) {
	vals, limit, err := parseArchiveQueryFields(r, "tenant_id", "project_id", "node_id", "metric_kind", "window_kind")
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	items, err := svc.ListRollups(r.Context(), vals[0], vals[1], vals[2], vals[3], vals[4], limit)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	if items == nil {
		items = []store.ArchiveRollupRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "rollups": items,
	})
}

func (s *Server) serveArchiveListSnapshots(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service) {
	vals, limit, err := parseArchiveQueryFields(r, "tenant_id", "project_id")
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	items, err := svc.ListSnapshots(r.Context(), vals[0], vals[1], limit)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	if items == nil {
		items = []store.ArchiveSignedDigestRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "snapshots": items,
	})
}

func (s *Server) serveArchiveListReports(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service) {
	vals, limit, err := parseArchiveQueryFields(r, "tenant_id", "project_id", "status")
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	items, err := svc.ListReports(r.Context(), vals[0], vals[1], vals[2], limit)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	if items == nil {
		items = []store.ArchiveComplianceReportRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "reports": items,
	})
}

func decodeArchiveJSON(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return archivesvc.ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errArchiveBodyTooLarge
		}
		return archivesvc.ErrInvalidInput
	}
	if len(raw) > maxJSONBytes {
		return errArchiveBodyTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return archivesvc.ErrInvalidInput
	}
	if string(trimmed) == "null" || strictUnmarshal(trimmed, dst) != nil {
		return archivesvc.ErrInvalidInput
	}
	return nil
}

func archiveErrorCodeAndMsg(err error) (int, string) {
	switch {
	case errors.Is(err, errArchiveBodyTooLarge), errors.Is(err, archivesvc.ErrPayloadTooLarge):
		return http.StatusRequestEntityTooLarge, "request body too large"
	case errors.Is(err, archivesvc.ErrSignatureInvalid):
		return http.StatusUnprocessableEntity, "archive audit snapshot signature verification failed"
	case errors.Is(err, archivesvc.ErrChainBroken):
		return http.StatusUnprocessableEntity, "archive audit snapshot chain integrity failed"
	case errors.Is(err, archivesvc.ErrCleanRoomViolation):
		return http.StatusUnprocessableEntity, "archive clean-room policy violation"
	case errors.Is(err, archivesvc.ErrPathViolation):
		return http.StatusUnprocessableEntity, "archive path policy violation"
	case errors.Is(err, archivesvc.ErrValidationFailed):
		return http.StatusUnprocessableEntity, "archive validation failed"
	case errors.Is(err, archivesvc.ErrInvalidInput):
		return http.StatusBadRequest, "invalid archive request input"
	case errors.Is(err, archivesvc.ErrNotFound):
		return http.StatusNotFound, "archive resource not found"
	case errors.Is(err, archivesvc.ErrConflict):
		return http.StatusConflict, "archive resource conflict"
	case errors.Is(err, archivesvc.ErrCapacityExceeded):
		return http.StatusConflict, "archive resource limit reached"
	case errors.Is(err, archivesvc.ErrModuleUnavailable):
		return http.StatusServiceUnavailable, "archive module unavailable"
	case errors.Is(err, archivesvc.ErrSecretsUnavailable), errors.Is(err, archivesvc.ErrSubkeyUnavailable):
		return http.StatusServiceUnavailable, "archive vault unavailable"
	default:
		return http.StatusInternalServerError, "internal server error"
	}
}

func writeArchiveError(w http.ResponseWriter, err error) {
	code, msg := archiveErrorCodeAndMsg(err)
	writeError(w, code, msg)
}
