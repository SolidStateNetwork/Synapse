package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultEdgeListLimit    = 50
	maxEdgeListLimit        = 500
	defaultEdgeNodeID       = "local-node"
	edgeMutationTimeout     = 30 * time.Second
	edgeSocketDeadlineGrace = 5 * time.Second
	maxEdgeApprovalLen      = 128
)

var errEdgeBodyTooLarge = errors.New("edge: request body too large")

func (s *Server) beginEdgeMutation(parent context.Context, w http.ResponseWriter) (context.Context, context.CancelFunc) {
	timeout := edgeMutationTimeout
	if s != nil && s.edgeMutationTimeoutOverride > 0 {
		timeout = s.edgeMutationTimeoutOverride
	}
	rc := http.NewResponseController(w)
	dl := time.Now().Add(timeout + edgeSocketDeadlineGrace)
	_ = rc.SetReadDeadline(dl)
	_ = rc.SetWriteDeadline(dl)
	return context.WithTimeout(parent, timeout)
}

func (s *Server) handleEdgeRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
		if s.deps.Edge == nil {
			writeEdgeError(rw, edgesvc.ErrModuleUnavailable)
			return
		}
		s.serveEdgeStatus(rw, req, s.deps.Edge)
	})
}

func (s *Server) handleEdgeSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/edge/"), "/")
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
	allow, valid := matchEdgeRoute(parts, r.Method)
	if allow == "" {
		s.notFoundAfterAuth(w, r)
		return
	}
	if !valid {
		w.Header().Set("Allow", allow)
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Edge == nil {
			writeEdgeError(rw, edgesvc.ErrModuleUnavailable)
			return
		}
		s.serveEdgeSubpath(rw, req, sess, parts)
	})
}

func matchEdgeRoute(parts []string, method string) (allow string, valid bool) {
	switch {
	case len(parts) == 1 && parts[0] == "status":
		return http.MethodGet, method == http.MethodGet
	case len(parts) == 1 && (parts[0] == "adapters" || parts[0] == "routes" || parts[0] == "dns" || parts[0] == "certificates"):
		return "GET, POST", method == http.MethodGet || method == http.MethodPost
	case len(parts) == 2 && parts[0] == "adapters":
		return "GET, PATCH, DELETE", method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "adapters" && parts[2] == "probe":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && parts[0] == "certificates" && parts[1] == "evaluate":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 2 && (parts[0] == "routes" || parts[0] == "dns" || parts[0] == "certificates"):
		return "GET, PUT, DELETE", method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "certificates" && parts[2] == "renew":
		return http.MethodPost, method == http.MethodPost
	case len(parts) == 1 && parts[0] == "import-legacy":
		return http.MethodPost, method == http.MethodPost
	default:
		return "", false
	}
}

func (s *Server) serveEdgeSubpath(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, parts []string) {
	svc, actor := s.deps.Edge, "user:"+sess.User.Username
	switch parts[0] {
	case "status":
		s.serveEdgeStatus(w, r, svc)
	case "import-legacy":
		s.serveEdgeImportLegacy(w, r, svc, actor)
	case "adapters":
		s.dispatchEdgeAdapters(w, r, svc, actor, parts)
	case "routes":
		s.dispatchEdgeRoutes(w, r, svc, actor, parts)
	case "dns":
		s.dispatchEdgeDNS(w, r, svc, actor, parts)
	case "certificates":
		s.dispatchEdgeCerts(w, r, svc, actor, parts)
	}
}

func (s *Server) dispatchEdgeAdapters(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveEdgeListAdapters(w, r, svc)
	case len(parts) == 1:
		s.serveEdgeCreateAdapter(w, r, svc, actor)
	case len(parts) == 3:
		s.serveEdgeProbeAdapter(w, r, svc, actor, parts[1])
	case r.Method == http.MethodGet:
		serveEdgeGetItem(w, r, "adapter", parts[1], svc.GetAdapterTarget)
	case r.Method == http.MethodPatch:
		s.serveEdgePatchAdapter(w, r, svc, actor, parts[1])
	default:
		s.serveEdgeDeleteAdapter(w, r, svc, actor, parts[1])
	}
}

func (s *Server) dispatchEdgeRoutes(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveEdgeListRoutes(w, r, svc)
	case len(parts) == 1:
		s.serveEdgeUpsertRoute(w, r, svc, actor, "")
	case r.Method == http.MethodGet:
		serveEdgeGetItem(w, r, "route", parts[1], svc.GetRoute)
	case r.Method == http.MethodPut:
		s.serveEdgeUpsertRoute(w, r, svc, actor, parts[1])
	default:
		s.serveEdgeDeleteRoute(w, r, svc, actor, parts[1])
	}
}

func (s *Server) dispatchEdgeDNS(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveEdgeListDNS(w, r, svc)
	case len(parts) == 1:
		s.serveEdgeUpsertDNS(w, r, svc, actor, "")
	case r.Method == http.MethodGet:
		serveEdgeGetItem(w, r, "record", parts[1], svc.GetDNSRecord)
	case r.Method == http.MethodPut:
		s.serveEdgeUpsertDNS(w, r, svc, actor, parts[1])
	default:
		s.serveEdgeDeleteDNS(w, r, svc, actor, parts[1])
	}
}

func (s *Server) dispatchEdgeCerts(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service, actor string, parts []string) {
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveEdgeListCerts(w, r, svc)
	case len(parts) == 1:
		s.serveEdgeUpsertCert(w, r, svc, actor, "")
	case len(parts) == 2 && parts[1] == "evaluate":
		s.serveEdgeEvaluateCerts(w, r, svc, actor)
	case len(parts) == 3:
		s.serveEdgeRenewCert(w, r, svc, actor, parts[1])
	case r.Method == http.MethodGet:
		serveEdgeGetItem(w, r, "certificate", parts[1], svc.GetCertificate)
	case r.Method == http.MethodPut:
		s.serveEdgeUpsertCert(w, r, svc, actor, parts[1])
	default:
		s.serveEdgeDeleteCert(w, r, svc, actor, parts[1])
	}
}

func serveEdgeGetItem[T any](w http.ResponseWriter, r *http.Request, key, id string, get func(context.Context, string) (T, error)) {
	if hasEdgeControl(id) {
		writeEdgeError(w, edgesvc.ErrInvalidInput)
		return
	}
	item, err := get(r.Context(), id)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", key: item})
}

func (s *Server) serveEdgeStatus(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service) {
	nodeID, err := parseEdgeOptionalQueryText(r.URL.Query().Get("node_id"))
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	if nodeID == "" {
		nodeID = defaultEdgeNodeID
	}
	st, err := svc.Status(r.Context(), nodeID)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "node_id": nodeID,
		"module_available": st.ModuleAvailable, "applier_available": st.ApplierAvailable,
		"adapter_count": st.AdapterCount, "route_count": st.RouteCount,
		"dns_record_count": st.DNSRecordCount, "certificate_count": st.CertificateCount,
	})
}

func parseEdgeListQuery(r *http.Request, k1, k2 string) (v1, v2 string, limit int, err error) {
	q := r.URL.Query()
	if k1 != "" {
		if v1, err = parseEdgeOptionalQueryText(q.Get(k1)); err != nil {
			return "", "", 0, err
		}
	}
	if k2 != "" {
		if v2, err = parseEdgeOptionalQueryText(q.Get(k2)); err != nil {
			return "", "", 0, err
		}
	}
	limit, err = parseEdgeQueryLimit(q.Get("limit"))
	return v1, v2, limit, err
}

func (s *Server) serveEdgeListAdapters(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service) {
	kind, _, limit, err := parseEdgeListQuery(r, "kind", "")
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	items, err := svc.ListAdapterTargets(r.Context(), kind, limit)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	if items == nil {
		items = []edgesvc.AdapterTargetView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "adapters": items})
}

func (s *Server) serveEdgeListRoutes(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service) {
	projID, _, limit, err := parseEdgeListQuery(r, "project_id", "")
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	items, err := svc.ListRoutes(r.Context(), projID, limit)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	if items == nil {
		items = []store.EdgeRouteRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()),
		"applier_available": svc.ApplierAvailable(r.Context(), defaultEdgeNodeID), "routes": items,
	})
}

func (s *Server) serveEdgeListDNS(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service) {
	projID, zone, limit, err := parseEdgeListQuery(r, "project_id", "zone")
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	items, err := svc.ListDNSRecords(r.Context(), projID, zone, limit)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	if items == nil {
		items = []store.EdgeDNSRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()),
		"applier_available": svc.ApplierAvailable(r.Context(), defaultEdgeNodeID), "records": items,
	})
}

func (s *Server) serveEdgeListCerts(w http.ResponseWriter, r *http.Request, svc *edgesvc.Service) {
	projID, state, limit, err := parseEdgeListQuery(r, "project_id", "state")
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	items, err := svc.ListCertificates(r.Context(), projID, state, limit)
	if err != nil {
		writeEdgeError(w, err)
		return
	}
	if items == nil {
		items = []store.EdgeCertificateRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "module_available": svc.ModuleAvailable(r.Context()), "certificates": items})
}

func hasEdgeControl(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl)
}

func parseEdgeOptionalQueryText(raw string) (string, error) {
	if hasEdgeControl(raw) {
		return "", edgesvc.ErrInvalidInput
	}
	return strings.TrimSpace(raw), nil
}

func parseEdgeQueryLimit(raw string) (int, error) {
	if hasEdgeControl(raw) {
		return 0, edgesvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultEdgeListLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxEdgeListLimit {
		return 0, edgesvc.ErrInvalidInput
	}
	return n, nil
}

func decodeEdgeJSON(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return edgesvc.ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errEdgeBodyTooLarge
		}
		return edgesvc.ErrInvalidInput
	}
	if len(raw) > maxJSONBytes {
		return errEdgeBodyTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return edgesvc.ErrInvalidInput
	}
	if string(trimmed) == "null" || strictUnmarshal(trimmed, dst) != nil {
		return edgesvc.ErrInvalidInput
	}
	return nil
}

func writeEdgeError(w http.ResponseWriter, err error) {
	code, msg := http.StatusBadGateway, "edge applier operation failed"
	switch {
	case errors.Is(err, errEdgeBodyTooLarge):
		code, msg = http.StatusRequestEntityTooLarge, "request body too large"
	case errors.Is(err, edgesvc.ErrInvalidInput):
		code, msg = http.StatusBadRequest, "invalid edge request input"
	case errors.Is(err, edgesvc.ErrNotFound):
		code, msg = http.StatusNotFound, "edge resource not found"
	case errors.Is(err, edgesvc.ErrApprovalRequired):
		code, msg = http.StatusConflict, "approval required for TIER_3_SUPERVISED edge operation"
	case errors.Is(err, edgesvc.ErrConflict):
		code, msg = http.StatusConflict, "edge resource conflict"
	case errors.Is(err, edgesvc.ErrCapacityExceeded):
		code, msg = http.StatusConflict, "edge resource limit reached"
	case errors.Is(err, edgesvc.ErrValidationFailed):
		code, msg = http.StatusUnprocessableEntity, "edge validation failed"
	case errors.Is(err, edgesvc.ErrModuleUnavailable):
		code, msg = http.StatusServiceUnavailable, "edge module unavailable"
	case errors.Is(err, edgesvc.ErrApplierUnavailable):
		code, msg = http.StatusServiceUnavailable, "edge applier unavailable"
	case errors.Is(err, edgesvc.ErrCheckpointUnavailable):
		code, msg = http.StatusServiceUnavailable, "pre-flight checkpoint unavailable"
	case errors.Is(err, edgesvc.ErrVaultUnavailable):
		code, msg = http.StatusServiceUnavailable, "edge vault credentials unavailable"
	case errors.Is(err, edgesvc.ErrApplierFailed):
		code, msg = http.StatusBadGateway, "edge applier operation failed"
	}
	writeError(w, code, msg)
}
