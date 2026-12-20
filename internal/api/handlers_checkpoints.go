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
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Server) handleCheckpointsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		s.requireAuthenticated(w, r, "", s.serveCheckpointsList)
	case http.MethodPost:
		s.requireAuthenticated(w, r, auth.RoleAdmin, s.serveCheckpointsCreate)
	default:
		w.Header().Set("Allow", "GET, POST")
		s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
	}
}

func (s *Server) handleCheckpointsSubpath(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/checkpoints/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}

	switch {
	case len(parts) == 1:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
			return
		}
		s.requireAuthenticated(w, r, "", func(rw http.ResponseWriter, req *http.Request, _ *auth.AuthenticatedSession) {
			s.serveCheckpointGet(rw, req, parts[0])
		})
	case len(parts) == 2 && parts[1] == "rollback":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.requireAuthenticated(w, r, auth.RoleAdmin, methodNotAllowed)
			return
		}
		s.requireAuthenticated(w, r, auth.RoleAdmin, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
			s.serveCheckpointRollback(rw, req, sess, parts[0])
		})
	default:
		s.notFoundAfterAuth(w, r)
	}
}

func (s *Server) serveCheckpointsList(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	if s.deps.OpsGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "checkpoints service unavailable")
		return
	}
	q := r.URL.Query()
	limit := store.DefaultCheckpointsListLimit
	if rawLim := q.Get("limit"); rawLim != "" {
		if !utf8.ValidString(rawLim) || strings.ContainsFunc(rawLim, unicode.IsControl) {
			writeOpsGuardError(w, opsguard.ErrInvalidInput)
			return
		}
		trimmed := strings.TrimSpace(rawLim)
		if trimmed != "" {
			parsed, err := strconv.Atoi(trimmed)
			if err != nil || parsed < 1 || parsed > store.MaxCheckpointsListLimit {
				writeOpsGuardError(w, opsguard.ErrInvalidInput)
				return
			}
			limit = parsed
		}
	}
	projID, cps, err := s.deps.OpsGuard.ListCheckpoints(r.Context(), q.Get("project_id"), q.Get("node_id"), limit)
	if err != nil {
		writeOpsGuardError(w, err)
		return
	}
	if cps == nil {
		cps = []opsguard.CheckpointView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"project_id":  projID,
		"checkpoints": cps,
	})
}

func (s *Server) serveCheckpointGet(w http.ResponseWriter, r *http.Request, id string) {
	if s.deps.OpsGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "checkpoints service unavailable")
		return
	}
	cp, err := s.deps.OpsGuard.GetCheckpoint(r.Context(), id)
	if err != nil {
		writeOpsGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"checkpoint": cp,
	})
}

func (s *Server) serveCheckpointsCreate(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if s.deps.OpsGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "checkpoints service unavailable")
		return
	}
	var body opsguard.CreateCheckpointInput
	if err := decodeStrictJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	cp, err := s.deps.OpsGuard.CreateCheckpoint(r.Context(), "user:"+sess.User.Username, body)
	if err != nil {
		writeOpsGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":         true,
		"checkpoint": cp,
	})
}

func (s *Server) serveCheckpointRollback(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	id string,
) {
	if s.deps.OpsGuard == nil {
		writeError(w, http.StatusServiceUnavailable, "checkpoints service unavailable")
		return
	}
	if err := decodeOptionalEmptyOpsGuardJSON(r); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	cp, fwRestored, err := s.deps.OpsGuard.RollbackCheckpoint(r.Context(), "user:"+sess.User.Username, id)
	if err != nil {
		writeOpsGuardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"checkpoint":        cp,
		"firewall_restored": fwRestored,
	})
}

func decodeOptionalEmptyOpsGuardJSON(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return opsguard.ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var empty struct{}
	return strictUnmarshal(trimmed, &empty)
}

func writeOpsGuardError(w http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "internal server error"
	switch {
	case errors.Is(err, opsguard.ErrSelfLockout):
		code, msg = http.StatusBadRequest, "blocked by anti-lockout guard"
	case errors.Is(err, opsguard.ErrInvalidInput):
		code, msg = http.StatusBadRequest, "invalid request input"
	case errors.Is(err, opsguard.ErrNotFound):
		code, msg = http.StatusNotFound, "resource not found"
	case errors.Is(err, opsguard.ErrExists):
		code, msg = http.StatusConflict, "resource already exists"
	case errors.Is(err, opsguard.ErrCapacity):
		code, msg = http.StatusConflict, "resource limit reached"
	}
	writeError(w, code, msg)
}
