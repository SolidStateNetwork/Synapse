package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	setupReq, err := s.deps.Auth.IsSetupRequired(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "auth status check failed")
		return
	}
	if sess, authErr := s.authenticateRequest(r); authErr == nil && sess != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"setup_required": setupReq,
			"authenticated":  true,
			"user":           sess.User,
			"csrf_token":     sess.CSRFToken,
			"expires_at":     sess.Session.ExpiresAt.UTC().Format(time.RFC3339),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"setup_required": setupReq,
		"authenticated":  false,
	})
}

func (s *Server) handleModulesRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.handleModulesList)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.handleModulesAction(rw, req, sess, "", "")
		})
	default:
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
	}
}

func (s *Server) handleModulesSubpath(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/v2/modules/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		if _, err := s.authenticateRequest(r); err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	modName, action := parts[0], parts[1]
	if r.Method != http.MethodPost {
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, _ *http.Request, _ *auth.AuthenticatedSession) {
			writeError(rw, http.StatusMethodNotAllowed, "method not allowed")
		})
		return
	}
	s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		s.handleModulesAction(rw, req, sess, modName, action)
	})
}

func (s *Server) handleModulesList(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if s.deps.Modules != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"modules": s.deps.Modules.ListModules(r.Context()),
		})
		return
	}
	persisted, err := s.deps.Store.ListModuleStates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to query module states")
		return
	}
	if persisted == nil {
		persisted = []store.ModuleStateRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"modules": persisted,
	})
}

func (s *Server) handleModulesAction(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	pathModule string,
	pathAction string,
) {
	if s.deps.Modules == nil {
		writeError(w, http.StatusServiceUnavailable, "module supervisor is not configured")
		return
	}
	modName := strings.TrimSpace(pathModule)
	action := strings.ToLower(strings.TrimSpace(pathAction))

	if modName == "" || action == "" {
		var body struct {
			Name   string `json:"name"`
			Action string `json:"action"`
		}
		if err := decodeJSONBody(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if modName == "" {
			modName = strings.TrimSpace(body.Name)
		}
		if action == "" {
			action = strings.ToLower(strings.TrimSpace(body.Action))
		}
	}
	if modName == "" {
		writeError(w, http.StatusBadRequest, "module name is required")
		return
	}

	actor := "user:" + sess.User.Username
	var opErr error
	switch action {
	case "start":
		opErr = s.deps.Modules.StartModule(r.Context(), actor, modName)
	case "stop":
		opErr = s.deps.Modules.StopModule(r.Context(), actor, modName)
	case "restart":
		opErr = s.deps.Modules.RestartModule(r.Context(), actor, modName)
	default:
		writeError(w, http.StatusBadRequest, "unsupported module action (expected start, stop, or restart)")
		return
	}

	if opErr != nil {
		if errors.Is(opErr, modules.ErrModuleNotFound) {
			writeError(w, http.StatusNotFound, opErr.Error())
			return
		}
		writeError(w, http.StatusBadGateway, opErr.Error())
		return
	}

	snap, err := s.deps.Modules.GetModule(r.Context(), modName)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load module state")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"action": action,
		"module": snap,
	})
}

func (s *Server) handleJobsReadOnly(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.deps.Jobs == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"jobs":  []jobs.Job{},
			"stats": jobs.Stats{},
		})
		return
	}

	limit := 100
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		if parsed, err := strconv.Atoi(rawLim); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	filter := jobs.ListFilter{
		Queue:  strings.TrimSpace(r.URL.Query().Get("queue")),
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		Limit:  limit,
	}
	list, err := s.deps.Jobs.List(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list jobs")
		return
	}
	stats, err := s.deps.Jobs.Stats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to query job stats")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"jobs":  list,
		"stats": stats,
	})
}
