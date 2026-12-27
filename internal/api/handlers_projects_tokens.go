package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

func (s *Server) handleProjectsRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.handleProjectsList)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleProjectsCreate)
	default:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
	}
}

func (s *Server) handleProjectsSubpath(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v2/projects/")
	if id == "" {
		if _, err := s.authenticateRequest(r); err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if strings.Contains(id, "/") {
		s.handleStage6ProjectSubpath(w, r, id)
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.handleProjectsGet(rw, req, sess, id)
		})
	case http.MethodPatch:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.handleProjectsUpdate(rw, req, sess, id)
		})
	default:
		// Explicit Stage 1 rule: no DELETE endpoint; unsupported methods return 405 for authenticated admins (403 for operators, 401 unauthenticated).
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
	}
}

func (s *Server) handleProjectsList(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if s.deps.Projects == nil {
		writeError(w, http.StatusServiceUnavailable, "project registry is not configured")
		return
	}
	list, err := s.deps.Projects.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list projects")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"projects": list,
	})
}

func (s *Server) handleProjectsGet(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession, id string) {
	if s.deps.Projects == nil {
		writeError(w, http.StatusServiceUnavailable, "project registry is not configured")
		return
	}
	proj, err := s.deps.Projects.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, projects.ErrProjectNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"project": proj,
	})
}

func (s *Server) handleProjectsCreate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Projects == nil {
		writeError(w, http.StatusServiceUnavailable, "project registry is not configured")
		return
	}
	var body projects.CreateInput
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	created, err := s.deps.Projects.Create(r.Context(), "user:"+sess.User.Username, body)
	if err != nil {
		switch {
		case errors.Is(err, projects.ErrProjectExists):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, projects.ErrInvalidProjectID),
			errors.Is(err, projects.ErrInvalidProjectName),
			errors.Is(err, projects.ErrInvalidProjectDescription):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "failed to create project")
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":      true,
		"project": created,
	})
}

func (s *Server) handleProjectsUpdate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, id string) {
	if s.deps.Projects == nil {
		writeError(w, http.StatusServiceUnavailable, "project registry is not configured")
		return
	}
	var body projects.UpdateInput
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	updated, err := s.deps.Projects.Update(r.Context(), "user:"+sess.User.Username, id, body)
	if err != nil {
		switch {
		case errors.Is(err, projects.ErrProjectNotFound):
			writeError(w, http.StatusNotFound, "project not found")
		case errors.Is(err, projects.ErrInvalidProjectName),
			errors.Is(err, projects.ErrInvalidProjectDescription):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "failed to update project")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"project": updated,
	})
}

func (s *Server) handleTokensRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
		return
	}
	s.requireAuthenticated(w, r, auth.RoleAdmin, s.handleTokensIssue)
}

func (s *Server) handleTokensIssue(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.Tokens == nil {
		writeError(w, http.StatusServiceUnavailable, "join-token issuer is not configured")
		return
	}
	var body projects.IssueTokenRequest
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	issued, err := s.deps.Tokens.Issue(r.Context(), "user:"+sess.User.Username, body)
	if err != nil {
		switch {
		case errors.Is(err, projects.ErrInvalidTokenTier),
			errors.Is(err, projects.ErrInvalidTokenTTL),
			errors.Is(err, projects.ErrInvalidTokenProjectID):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			// Never synthesize a fallback preview token when core-gateway is unavailable.
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":                true,
		"token":             issued.Token,
		"project_id":        issued.ProjectID,
		"tier":              issued.Tier,
		"expires_at":        issued.ExpiresAt,
		"enrollment_notice": issued.EnrollmentNotice,
	})
}
