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
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultStacksListLimit = 50
	maxStacksListLimit     = 500
	defaultStacksNodeID    = "local-node"
	webhookTokenHeader     = "X-Synapse-Webhook-Token"
	webhookHexBodyLen      = 48
)

var stacksSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (s *Server) handleStacksRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.serveStacksList)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.serveStacksCreate)
	default:
		w.Header().Set("Allow", "GET, POST")
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) handleStacksSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w = healthResponseWriter{w}

	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/stacks/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}

	// Token-authenticated webhook endpoint requires no session cookie or CSRF token.
	if len(parts) == 1 && parts[0] == "webhook" {
		s.handleStacksWebhook(w, r)
		return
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
	case len(parts) == 1 && parts[0] == "import-legacy":
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	case len(parts) == 1:
		allow = "GET, PATCH, DELETE"
		valid = r.Method == http.MethodGet || r.Method == http.MethodPatch || r.Method == http.MethodDelete
	case len(parts) == 2 && (parts[1] == "revisions" || parts[1] == "deployments"):
		allow = http.MethodGet
		valid = r.Method == http.MethodGet
	case len(parts) == 2 && parts[1] == "secrets":
		allow = http.MethodPut
		valid = r.Method == http.MethodPut
	case len(parts) == 3 && parts[1] == "secrets":
		allow = http.MethodDelete
		valid = r.Method == http.MethodDelete
	case len(parts) == 2 && (parts[1] == "deploy" || parts[1] == "redeploy" || parts[1] == "rollback" || parts[1] == "remove" || parts[1] == "refresh-status"):
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	case len(parts) == 3 && parts[1] == "webhook" && parts[2] == "rotate":
		allow = http.MethodPost
		valid = r.Method == http.MethodPost
	case len(parts) == 2 && parts[1] == "webhook":
		allow = http.MethodDelete
		valid = r.Method == http.MethodDelete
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
		if s.deps.Stacks == nil {
			writeStacksError(rw, stackssvc.ErrModuleUnavailable)
			return
		}
		s.serveStacksSubpath(rw, req, sess, parts)
	})
}

func (s *Server) serveStacksSubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.Stacks
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "status":
		s.serveStacksStatus(w, r, svc)
	case len(parts) == 1 && parts[0] == "import-legacy":
		s.serveStacksImportLegacy(w, r, svc)
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.serveStacksGet(w, r, svc, parts[0])
	case len(parts) == 1 && r.Method == http.MethodPatch:
		s.serveStacksPatch(w, r, svc, actor, parts[0])
	case len(parts) == 1 && r.Method == http.MethodDelete:
		s.serveStacksDelete(w, r, svc, actor, parts[0])
	case len(parts) == 2 && parts[1] == "revisions":
		s.serveStacksRevisions(w, r, svc, parts[0])
	case len(parts) == 2 && parts[1] == "deployments":
		s.serveStacksDeployments(w, r, svc, parts[0])
	case len(parts) == 2 && parts[1] == "secrets":
		s.serveStacksSetSecret(w, r, svc, actor, parts[0])
	case len(parts) == 3 && parts[1] == "secrets":
		s.serveStacksDeleteSecret(w, r, svc, actor, parts[0], parts[2])
	case len(parts) == 2 && parts[1] == "deploy":
		s.serveStacksDeploy(w, r, svc, actor, parts[0])
	case len(parts) == 2 && parts[1] == "redeploy":
		s.serveStacksRedeploy(w, r, svc, actor, parts[0])
	case len(parts) == 2 && parts[1] == "rollback":
		s.serveStacksRollback(w, r, svc, actor, parts[0])
	case len(parts) == 2 && parts[1] == "remove":
		s.serveStacksRemove(w, r, svc, actor, parts[0])
	case len(parts) == 2 && parts[1] == "refresh-status":
		s.serveStacksRefreshStatus(w, r, svc, parts[0])
	case len(parts) == 3 && parts[1] == "webhook" && parts[2] == "rotate":
		s.serveStacksWebhookRotate(w, r, svc, actor, parts[0])
	case len(parts) == 2 && parts[1] == "webhook":
		s.serveStacksWebhookDisable(w, r, svc, actor, parts[0])
	}
}

func (s *Server) serveStacksStatus(w http.ResponseWriter, r *http.Request, svc *stackssvc.Service) {
	nodeID, err := parseOptionalStacksSlug(r.URL.Query().Get("node_id"))
	if err != nil {
		writeStacksError(w, err)
		return
	}
	if nodeID == "" {
		nodeID = defaultStacksNodeID
	}
	all, err := svc.ListStacks(r.Context(), "", "", maxStacksListLimit)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"mode":             "shadow",
		"module_available": svc.ModuleAvailable(r.Context()),
		"docker_available": svc.DockerAvailable(r.Context(), nodeID),
		"stack_count":      len(all),
	})
}

func (s *Server) serveStacksList(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if s.deps.Stacks == nil {
		writeStacksError(w, stackssvc.ErrModuleUnavailable)
		return
	}
	svc := s.deps.Stacks
	q := r.URL.Query()
	projID, err := parseOptionalStacksSlug(q.Get("project_id"))
	if err != nil {
		writeStacksError(w, err)
		return
	}
	nodeID, err := parseOptionalStacksSlug(q.Get("node_id"))
	if err != nil {
		writeStacksError(w, err)
		return
	}
	limit, err := parseStacksQueryLimit(q.Get("limit"))
	if err != nil {
		writeStacksError(w, err)
		return
	}
	items, err := svc.ListStacks(r.Context(), projID, nodeID, limit)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	if items == nil {
		items = []store.StackDefinitionRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"mode":             "shadow",
		"module_available": svc.ModuleAvailable(r.Context()),
		"stacks":           items,
	})
}

func (s *Server) serveStacksCreate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Stacks == nil {
		writeStacksError(w, stackssvc.ErrModuleUnavailable)
		return
	}
	var in stackssvc.CreateStackInput
	if r.Body == nil || stackssvc.DecodeJSON(r.Body, &in) != nil {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	created, err := s.deps.Stacks.CreateStack(r.Context(), "user:"+sess.User.Username, in)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"stack": created,
	})
}

func (s *Server) serveStacksGet(w http.ResponseWriter, r *http.Request, svc *stackssvc.Service, id string) {
	rec, err := svc.GetStack(r.Context(), id)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"stack": rec,
	})
}

func (s *Server) serveStacksPatch(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	var in stackssvc.UpdateStackInput
	if r.Body == nil || stackssvc.DecodeJSON(r.Body, &in) != nil {
		writeStacksError(w, stackssvc.ErrInvalidInput)
		return
	}
	updated, err := svc.UpdateStack(r.Context(), actor, id, in)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"mode":  "shadow",
		"stack": updated,
	})
}

func (s *Server) serveStacksDelete(
	w http.ResponseWriter,
	r *http.Request,
	svc *stackssvc.Service,
	actor, id string,
) {
	if err := decodeOptionalEmptyStacksJSON(r); err != nil {
		writeStacksError(w, err)
		return
	}
	if err := svc.DeleteStack(r.Context(), actor, id); err != nil {
		writeStacksError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mode":    "shadow",
		"deleted": id,
	})
}

func (s *Server) serveStacksRevisions(w http.ResponseWriter, r *http.Request, svc *stackssvc.Service, id string) {
	if _, err := svc.GetStack(r.Context(), id); err != nil {
		writeStacksError(w, err)
		return
	}
	limit, err := parseStacksQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeStacksError(w, err)
		return
	}
	revs, err := svc.ListRevisions(r.Context(), id, limit)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	if revs == nil {
		revs = []store.StackRevisionRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"mode":      "shadow",
		"revisions": revs,
	})
}

func (s *Server) serveStacksDeployments(w http.ResponseWriter, r *http.Request, svc *stackssvc.Service, id string) {
	if _, err := svc.GetStack(r.Context(), id); err != nil {
		writeStacksError(w, err)
		return
	}
	limit, err := parseStacksQueryLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeStacksError(w, err)
		return
	}
	deps, err := svc.ListDeployments(r.Context(), id, limit)
	if err != nil {
		writeStacksError(w, err)
		return
	}
	if deps == nil {
		deps = []store.StackDeploymentRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"mode":        "shadow",
		"deployments": deps,
	})
}

func hasStacksControl(raw string) bool {
	return !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl)
}

func parseOptionalStacksSlug(raw string) (string, error) {
	if hasStacksControl(raw) {
		return "", stackssvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !stacksSlugPattern.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return "", stackssvc.ErrInvalidInput
	}
	return trimmed, nil
}

func parseStacksQueryLimit(raw string) (int, error) {
	if hasStacksControl(raw) {
		return 0, stackssvc.ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultStacksListLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxStacksListLimit {
		return 0, stackssvc.ErrInvalidInput
	}
	return n, nil
}

func decodeOptionalStrictStacksJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return stackssvc.ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if string(trimmed) == "null" {
		return stackssvc.ErrInvalidInput
	}
	if err := strictUnmarshal(trimmed, dst); err != nil {
		return stackssvc.ErrInvalidInput
	}
	return nil
}

func decodeOptionalEmptyStacksJSON(r *http.Request) error {
	var empty struct{}
	return decodeOptionalStrictStacksJSON(r, &empty)
}
