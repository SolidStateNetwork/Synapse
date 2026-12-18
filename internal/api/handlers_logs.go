package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
)

type savedQueryPatchPayload struct {
	ID         *string `json:"id"`
	Name       *string `json:"name"`
	Source     *string `json:"source"`
	Target     *string `json:"target"`
	Level      *string `json:"level"`
	Contains   *string `json:"contains"`
	LimitLines *int    `json:"limit_lines"`
}

// logsQueryHTTPRequest omits redact_secrets so DisallowUnknownFields deterministically
// rejects any external attempt to pass secret candidates over the public HTTP API.
type logsQueryHTTPRequest struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	Limit    int    `json:"limit,omitempty"`
	Since    string `json:"since,omitempty"`
	Until    string `json:"until,omitempty"`
	Level    string `json:"level,omitempty"`
	Contains string `json:"contains,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
}

// logsDetectBurstHTTPRequest omits redact_secrets so DisallowUnknownFields deterministically
// rejects any external attempt to pass secret candidates over the public HTTP API.
type logsDetectBurstHTTPRequest struct {
	Source        string                   `json:"source"`
	Target        string                   `json:"target"`
	Now           string                   `json:"now,omitempty"`
	WindowSeconds int                      `json:"window_seconds,omitempty"`
	Threshold     int                      `json:"threshold,omitempty"`
	Entries       []logsvc.BurstInputEntry `json:"entries,omitempty"`
}

func (s *Server) handleLogsSubpath(w http.ResponseWriter, r *http.Request) {
	w = healthResponseWriter{w}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/logs/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			s.notFoundAfterAuth(w, r)
			return
		}
	}

	role := ""
	valid := false
	switch {
	case len(parts) == 1 && parts[0] == "queries":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && parts[0] == "queries":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPatch || r.Method == http.MethodDelete
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 1 && parts[0] == "bookmarks":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && parts[0] == "bookmarks":
		valid = r.Method == http.MethodDelete
		role = auth.RoleAdmin
	case len(parts) == 1 && (parts[0] == "query" || parts[0] == "detect-burst"):
		valid = r.Method == http.MethodPost
	default:
		s.notFoundAfterAuth(w, r)
		return
	}

	if !valid {
		s.requireAuthenticated(w, r, role, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Logs == nil {
			writeLogsError(rw, logsvc.ErrModuleUnavailable)
			return
		}
		s.serveLogsSubpath(rw, req, sess, parts)
	})
}

func (s *Server) serveLogsSubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.Logs
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "queries" && r.Method == http.MethodGet:
		queries, err := svc.ListSavedQueries(r.Context())
		if err != nil {
			writeLogsError(w, err)
			return
		}
		if queries == nil {
			queries = []logsvc.SavedQuery{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"module_available": svc.ModuleAvailable(r.Context()),
			"queries":          queries,
		})

	case len(parts) == 1 && parts[0] == "queries":
		var in logsvc.SavedQueryInput
		if r.Body == nil || logsvc.DecodeJSON(r.Body, &in) != nil {
			writeLogsError(w, logsvc.ErrInvalidInput)
			return
		}
		created, err := svc.CreateSavedQuery(r.Context(), actor, in)
		if err != nil {
			writeLogsError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "query": created})

	case len(parts) == 2 && parts[0] == "queries":
		s.serveLogsQueryByID(w, r, svc, actor, parts[1])

	case len(parts) == 1 && parts[0] == "bookmarks" && r.Method == http.MethodGet:
		bookmarks, err := svc.ListBookmarks(r.Context())
		if err != nil {
			writeLogsError(w, err)
			return
		}
		if bookmarks == nil {
			bookmarks = []logsvc.Bookmark{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"module_available": svc.ModuleAvailable(r.Context()),
			"bookmarks":        bookmarks,
		})

	case len(parts) == 1 && parts[0] == "bookmarks":
		var in logsvc.BookmarkInput
		if r.Body == nil || logsvc.DecodeJSON(r.Body, &in) != nil {
			writeLogsError(w, logsvc.ErrInvalidInput)
			return
		}
		created, err := svc.CreateBookmark(r.Context(), actor, in)
		if err != nil {
			writeLogsError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "bookmark": created})

	case len(parts) == 2 && parts[0] == "bookmarks":
		if err := svc.DeleteBookmark(r.Context(), actor, parts[1]); err != nil {
			writeLogsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": parts[1]})

	case len(parts) == 1 && parts[0] == "query":
		s.serveLogsLiveQuery(w, r, svc)

	case len(parts) == 1 && parts[0] == "detect-burst":
		s.serveLogsDetectBurst(w, r, svc, actor)
	}
}

func (s *Server) serveLogsQueryByID(
	w http.ResponseWriter,
	r *http.Request,
	svc *logsvc.Service,
	actor, id string,
) {
	if r.Method == http.MethodDelete {
		if err := svc.DeleteSavedQuery(r.Context(), actor, id); err != nil {
			writeLogsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
		return
	}

	existing, err := svc.GetSavedQuery(r.Context(), id)
	if err != nil {
		writeLogsError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "query": existing})
		return
	}

	var patch savedQueryPatchPayload
	if r.Body == nil || logsvc.DecodeJSON(r.Body, &patch) != nil {
		writeLogsError(w, logsvc.ErrInvalidInput)
		return
	}
	merged, err := mergeSavedQueryPatch(existing, id, patch)
	if err != nil {
		writeLogsError(w, err)
		return
	}
	updated, err := svc.UpdateSavedQuery(r.Context(), actor, id, merged)
	if err != nil {
		writeLogsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "query": updated})
}

func mergeSavedQueryPatch(existing logsvc.SavedQuery, id string, patch savedQueryPatchPayload) (logsvc.SavedQueryInput, error) {
	if patch.ID != nil && *patch.ID != id {
		return logsvc.SavedQueryInput{}, logsvc.ErrInvalidInput
	}
	merged := logsvc.SavedQueryInput{
		ID:         existing.ID,
		Name:       existing.Name,
		Source:     existing.Source,
		Target:     existing.Target,
		Level:      existing.Level,
		Contains:   existing.Contains,
		LimitLines: existing.LimitLines,
	}
	if patch.Name != nil {
		merged.Name = *patch.Name
	}
	if patch.Source != nil {
		merged.Source = *patch.Source
	}
	if patch.Target != nil {
		merged.Target = *patch.Target
	}
	if patch.Level != nil {
		merged.Level = *patch.Level
	}
	if patch.Contains != nil {
		merged.Contains = *patch.Contains
	}
	if patch.LimitLines != nil {
		merged.LimitLines = *patch.LimitLines
	}
	return merged, nil
}

func (s *Server) serveLogsLiveQuery(w http.ResponseWriter, r *http.Request, svc *logsvc.Service) {
	var body logsQueryHTTPRequest
	if r.Body == nil || logsvc.DecodeJSON(r.Body, &body) != nil {
		writeLogsError(w, logsvc.ErrInvalidInput)
		return
	}
	res, err := svc.Query(r.Context(), logsvc.QueryInput{
		Source:   body.Source,
		Target:   body.Target,
		Limit:    body.Limit,
		Since:    body.Since,
		Until:    body.Until,
		Level:    body.Level,
		Contains: body.Contains,
		Cursor:   body.Cursor,
	})
	if err != nil {
		writeLogsError(w, err)
		return
	}
	entries := res.Entries
	if entries == nil {
		entries = []logsvc.QueryEntry{}
	}
	resp := map[string]any{
		"ok":               res.OK,
		"module_available": true,
		"source":           res.Source,
		"target":           res.Target,
		"entries":          entries,
		"truncated":        res.Truncated,
		"redacted_total":   res.RedactedTotal,
		"next_cursor":      res.NextCursor,
	}
	if res.ErrorClass != "" {
		resp["error_class"] = res.ErrorClass
	}
	if res.Error != "" {
		resp["error"] = res.Error
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) serveLogsDetectBurst(w http.ResponseWriter, r *http.Request, svc *logsvc.Service, actor string) {
	var body logsDetectBurstHTTPRequest
	if r.Body == nil || logsvc.DecodeJSON(r.Body, &body) != nil {
		writeLogsError(w, logsvc.ErrInvalidInput)
		return
	}
	res, err := svc.DetectBurst(r.Context(), actor, logsvc.DetectBurstInput{
		Source:        body.Source,
		Target:        body.Target,
		Now:           body.Now,
		WindowSeconds: body.WindowSeconds,
		Threshold:     body.Threshold,
		Entries:       body.Entries,
	})
	if err != nil {
		writeLogsError(w, err)
		return
	}
	resp := map[string]any{
		"ok":               res.OK,
		"module_available": true,
		"burst_detected":   res.BurstDetected,
		"error_count":      res.ErrorCount,
		"threshold":        res.Threshold,
		"window_seconds":   res.WindowSeconds,
	}
	if res.Event != nil {
		resp["event"] = res.Event
	}
	if res.OutboxEventID > 0 {
		resp["outbox_event_id"] = res.OutboxEventID
	}
	if res.OutboxDeduplicated {
		resp["outbox_deduplicated"] = true
	}
	if res.ErrorClass != "" {
		resp["error_class"] = res.ErrorClass
	}
	if res.Error != "" {
		resp["error"] = res.Error
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeLogsError(w http.ResponseWriter, err error) {
	code, message := http.StatusInternalServerError, "logs request failed"
	switch {
	case errors.Is(err, logsvc.ErrInvalidInput):
		code, message = http.StatusBadRequest, "invalid logs input"
	case errors.Is(err, logsvc.ErrNotFound):
		code, message = http.StatusNotFound, "log resource not found"
	case errors.Is(err, logsvc.ErrCapacity):
		code, message = http.StatusConflict, "log resource limit reached"
	case errors.Is(err, logsvc.ErrExists), errors.Is(err, logsvc.ErrConflict):
		code, message = http.StatusConflict, "log resource conflict"
	case errors.Is(err, logsvc.ErrModuleUnavailable):
		code, message = http.StatusServiceUnavailable, "logs module unavailable"
	case errors.Is(err, logsvc.ErrSecretsUnavailable):
		code, message = http.StatusServiceUnavailable, "log secret store unavailable"
	case errors.Is(err, logsvc.ErrInvalidResult):
		code, message = http.StatusBadGateway, "invalid logs module response"
	}
	writeError(w, code, message)
}
