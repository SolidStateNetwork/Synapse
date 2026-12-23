package api

import (
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultDeployListLimit = 50
	maxDeployListLimit     = 500
	defaultDeployNodeID    = "local-node"
)

var deploySlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (s *Server) handleDeployRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
		if s.deps.Deploy == nil {
			writeDeployError(rw, deploysvc.ErrModuleUnavailable)
			return
		}
		s.serveDeployStatus(rw, req, s.deps.Deploy)
	})
}

func (s *Server) handleDeploySubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/deploy/")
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
	case len(parts) == 1 && parts[0] == "status":
		allow = http.MethodGet
		valid = r.Method == http.MethodGet
	case len(parts) == 1 && parts[0] == "pipelines":
		allow = "GET, POST"
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
	case len(parts) == 2 && parts[0] == "pipelines":
		allow = "GET, PATCH, DELETE"
		valid = r.Method == http.MethodGet || r.Method == http.MethodPatch || r.Method == http.MethodDelete
	case len(parts) == 3 && parts[0] == "pipelines" && (parts[2] == "releases" || parts[2] == "canary-checks" || parts[2] == "rollbacks"):
		allow = http.MethodGet
		valid = r.Method == http.MethodGet
	case len(parts) == 4 && parts[0] == "pipelines" && parts[2] == "releases":
		allow = http.MethodGet
		valid = r.Method == http.MethodGet
	case len(parts) == 3 && parts[0] == "pipelines" && (parts[2] == "rollout" || parts[2] == "rollback"):
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	case len(parts) == 2 && parts[0] == "topology" && (parts[1] == "sign" || parts[1] == "verify-drift"):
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
		if s.deps.Deploy == nil {
			writeDeployError(rw, deploysvc.ErrModuleUnavailable)
			return
		}
		s.serveDeploySubpath(rw, req, sess, parts)
	})
}

func (s *Server) serveDeploySubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.Deploy
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "status":
		s.serveDeployStatus(w, r, svc)
	case len(parts) == 1 && parts[0] == "pipelines" && r.Method == http.MethodGet:
		s.serveDeployListPipelines(w, r, svc)
	case len(parts) == 1 && parts[0] == "pipelines" && r.Method == http.MethodPost:
		s.serveDeployCreatePipeline(w, r, svc, actor)
	case len(parts) == 2 && parts[0] == "pipelines" && r.Method == http.MethodGet:
		s.serveDeployGetPipeline(w, r, svc, parts[1])
	case len(parts) == 2 && parts[0] == "pipelines" && r.Method == http.MethodPatch:
		s.serveDeployPatchPipeline(w, r, svc, actor, parts[1])
	case len(parts) == 2 && parts[0] == "pipelines" && r.Method == http.MethodDelete:
		s.serveDeployDeletePipeline(w, r, svc, actor, parts[1])
	case len(parts) == 3 && parts[0] == "pipelines" && parts[2] == "releases":
		s.serveDeployListReleases(w, r, svc, parts[1])
	case len(parts) == 4 && parts[0] == "pipelines" && parts[2] == "releases":
		s.serveDeployGetRelease(w, r, svc, parts[1], parts[3])
	case len(parts) == 3 && parts[0] == "pipelines" && parts[2] == "canary-checks":
		s.serveDeployListCanaryChecks(w, r, svc, parts[1])
	case len(parts) == 3 && parts[0] == "pipelines" && parts[2] == "rollbacks":
		s.serveDeployListRollbacks(w, r, svc, parts[1])
	case len(parts) == 3 && parts[0] == "pipelines" && parts[2] == "rollout":
		s.serveDeployRollout(w, r, svc, actor, parts[1])
	case len(parts) == 3 && parts[0] == "pipelines" && parts[2] == "rollback":
		s.serveDeployRollback(w, r, svc, actor, parts[1])
	case len(parts) == 2 && parts[0] == "topology" && parts[1] == "sign":
		s.serveDeployTopologySign(w, r, svc)
	case len(parts) == 2 && parts[0] == "topology" && parts[1] == "verify-drift":
		s.serveDeployTopologyVerifyDrift(w, r, svc)
	}
}

func (s *Server) serveDeployStatus(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service) {
	nodeID, err := parseOptionalDeploySlug(r.URL.Query().Get("node_id"))
	if err != nil {
		writeDeployError(w, err)
		return
	}
	if nodeID == "" {
		nodeID = defaultDeployNodeID
	}
	all, err := svc.ListPipelines(r.Context(), "", "", maxDeployListLimit)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"mode":              "shadow",
		"node_id":           nodeID,
		"module_available":  svc.ModuleAvailable(r.Context()),
		"targets_available": svc.TargetsAvailable(r.Context(), []string{nodeID}),
		"pipeline_count":    len(all),
	})
}

func (s *Server) serveDeployListPipelines(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service) {
	q := r.URL.Query()
	projID, err := parseOptionalDeploySlug(q.Get("project_id"))
	if err != nil {
		writeDeployError(w, err)
		return
	}
	envRaw := q.Get("environment")
	if hasDeployControl(envRaw) {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	env := strings.TrimSpace(envRaw)
	limit, err := parseDeployQueryLimit(q.Get("limit"))
	if err != nil {
		writeDeployError(w, err)
		return
	}
	items, err := svc.ListPipelines(r.Context(), projID, env, limit)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	if items == nil {
		items = []store.DeployPipelineRecord{}
	}
	for i := range items {
		items[i] = normalizeDeployPipeline(items[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"mode":             "shadow",
		"module_available": svc.ModuleAvailable(r.Context()),
		"pipelines":        items,
	})
}

func (s *Server) serveDeployCreatePipeline(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service, actor string) {
	var in deploysvc.CreatePipelineInput
	if r.Body == nil || deploysvc.DecodeJSON(r.Body, &in) != nil {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	created, err := svc.CreatePipeline(r.Context(), actor, in)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":       true,
		"mode":     "shadow",
		"pipeline": normalizeDeployPipeline(created),
	})
}

func (s *Server) serveDeployGetPipeline(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service, id string) {
	rec, err := svc.GetPipeline(r.Context(), id)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"mode":     "shadow",
		"pipeline": normalizeDeployPipeline(rec),
	})
}

func (s *Server) serveDeployPatchPipeline(
	w http.ResponseWriter,
	r *http.Request,
	svc *deploysvc.Service,
	actor, id string,
) {
	var in deploysvc.UpdatePipelineInput
	if r.Body == nil || deploysvc.DecodeJSON(r.Body, &in) != nil {
		writeDeployError(w, deploysvc.ErrInvalidInput)
		return
	}
	updated, err := svc.UpdatePipeline(r.Context(), actor, id, in)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"mode":     "shadow",
		"pipeline": normalizeDeployPipeline(updated),
	})
}

func (s *Server) serveDeployDeletePipeline(
	w http.ResponseWriter,
	r *http.Request,
	svc *deploysvc.Service,
	actor, id string,
) {
	if err := decodeOptionalEmptyDeployJSON(r); err != nil {
		writeDeployError(w, err)
		return
	}
	if err := svc.DeletePipeline(r.Context(), actor, id); err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mode":    "shadow",
		"deleted": id,
	})
}

func (s *Server) serveDeployListReleases(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service, id string) {
	if _, err := svc.GetPipeline(r.Context(), id); err != nil {
		writeDeployError(w, err)
		return
	}
	limit, err := parseDeployQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeDeployError(w, err)
		return
	}
	items, err := svc.ListReleases(r.Context(), id, limit)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	if items == nil {
		items = []store.DeployReleaseRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"mode":     "shadow",
		"releases": items,
	})
}

func (s *Server) serveDeployGetRelease(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service, id, releaseID string) {
	if _, err := svc.GetPipeline(r.Context(), id); err != nil {
		writeDeployError(w, err)
		return
	}
	rel, err := svc.GetRelease(r.Context(), id, releaseID)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mode":    "shadow",
		"release": rel,
	})
}

func (s *Server) serveDeployListCanaryChecks(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service, id string) {
	if _, err := svc.GetPipeline(r.Context(), id); err != nil {
		writeDeployError(w, err)
		return
	}
	limit, err := parseDeployQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeDeployError(w, err)
		return
	}
	items, err := svc.ListCanaryChecks(r.Context(), id, limit)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	if items == nil {
		items = []store.DeployCanaryCheckRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"mode":          "shadow",
		"canary_checks": items,
	})
}

func (s *Server) serveDeployListRollbacks(w http.ResponseWriter, r *http.Request, svc *deploysvc.Service, id string) {
	if _, err := svc.GetPipeline(r.Context(), id); err != nil {
		writeDeployError(w, err)
		return
	}
	limit, err := parseDeployQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeDeployError(w, err)
		return
	}
	items, err := svc.ListRollbacks(r.Context(), id, limit)
	if err != nil {
		writeDeployError(w, err)
		return
	}
	if items == nil {
		items = []store.DeployRollbackRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"mode":      "shadow",
		"rollbacks": items,
	})
}

func normalizeDeployPipeline(p store.DeployPipelineRecord) store.DeployPipelineRecord {
	if p.TargetNodes == nil {
		p.TargetNodes = []string{}
	}
	if p.CanaryNodes == nil {
		p.CanaryNodes = []string{}
	}
	return p
}

func hasDeployControl(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl)
}

func parseOptionalDeploySlug(raw string) (string, error) {
	if hasDeployControl(raw) {
		return "", deploysvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !deploySlugPattern.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return "", deploysvc.ErrInvalidInput
	}
	return trimmed, nil
}

func parseDeployQueryLimit(raw string) (int, error) {
	if hasDeployControl(raw) {
		return 0, deploysvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultDeployListLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxDeployListLimit {
		return 0, deploysvc.ErrInvalidInput
	}
	return n, nil
}

func decodeOptionalStrictDeployJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return deploysvc.ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if string(trimmed) == "null" {
		return deploysvc.ErrInvalidInput
	}
	if err := strictUnmarshal(trimmed, dst); err != nil {
		return deploysvc.ErrInvalidInput
	}
	return nil
}

func decodeOptionalEmptyDeployJSON(r *http.Request) error {
	var empty struct{}
	return decodeOptionalStrictDeployJSON(r, &empty)
}
