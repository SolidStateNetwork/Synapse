package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

type rulePatchPayload struct {
	ID           *string                    `json:"id"`
	Name         *string                    `json:"name"`
	Enabled      *bool                      `json:"enabled"`
	EventTypes   *[]string                  `json:"event_types"`
	Severities   *[]string                  `json:"severities"`
	EntityFilter *string                    `json:"entity_filter"`
	Channels     *[]string                  `json:"channels"`
	QuietHours   json.RawMessage            `json:"quiet_hours"`
	Escalation   *[]alertsvc.EscalationStep `json:"escalation"`
}

func (s *Server) handleAlertsSubpath(w http.ResponseWriter, r *http.Request) {
	w = healthResponseWriter{w}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v2/alerts/")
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
	case len(parts) == 1 && parts[0] == "rules":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && parts[0] == "rules":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPatch || r.Method == http.MethodDelete
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 1 && parts[0] == "silences":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && parts[0] == "silences":
		valid = r.Method == http.MethodDelete
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 1 && parts[0] == "channels":
		valid = r.Method == http.MethodGet
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && parts[0] == "channels":
		valid = r.Method == http.MethodPut || r.Method == http.MethodDelete
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 1 && (parts[0] == "incidents" || parts[0] == "deliveries"):
		valid = r.Method == http.MethodGet
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 3 && parts[0] == "incidents" && parts[2] == "ack":
		valid = r.Method == http.MethodPost
	case len(parts) == 1 && parts[0] == "briefings":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	default:
		s.notFoundAfterAuth(w, r)
		return
	}

	if !valid {
		s.requireAuthenticated(w, r, role, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, role, func(rw http.ResponseWriter, req *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Alerts == nil {
			writeAlertsError(rw, alertsvc.ErrModuleUnavailable)
			return
		}
		s.serveAlertsSubpath(rw, req, sess, parts)
	})
}

func (s *Server) serveAlertsSubpath(
	w http.ResponseWriter,
	r *http.Request,
	sess *auth.AuthenticatedSession,
	parts []string,
) {
	svc := s.deps.Alerts
	actor := "user:" + sess.User.Username

	switch {
	case len(parts) == 1 && parts[0] == "rules" && r.Method == http.MethodGet:
		rules, err := svc.ListRules(r.Context())
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		if rules == nil {
			rules = []alertsvc.Rule{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"rules":            rules,
			"module_available": svc.ModuleAvailable(r.Context()),
		})

	case len(parts) == 1 && parts[0] == "rules":
		var in alertsvc.RuleInput
		if r.Body == nil || alertsvc.DecodeJSON(r.Body, &in) != nil {
			writeAlertsError(w, alertsvc.ErrInvalidInput)
			return
		}
		rule, err := svc.CreateRule(r.Context(), actor, in)
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "rule": rule})

	case len(parts) == 2 && parts[0] == "rules":
		s.serveAlertsRuleByID(w, r, svc, actor, parts[1])

	case len(parts) == 1 && parts[0] == "silences" && r.Method == http.MethodGet:
		s.serveAlertsSilencesList(w, r, svc)

	case len(parts) == 1 && parts[0] == "silences":
		var in alertsvc.SilenceInput
		if r.Body == nil || alertsvc.DecodeJSON(r.Body, &in) != nil {
			writeAlertsError(w, alertsvc.ErrInvalidInput)
			return
		}
		sil, err := svc.CreateSilence(r.Context(), actor, in)
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "silence": sil})

	case len(parts) == 2 && parts[0] == "silences":
		if err := svc.DeleteSilence(r.Context(), actor, parts[1]); err != nil {
			writeAlertsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": parts[1]})

	case len(parts) == 1 && parts[0] == "channels":
		s.serveAlertsChannelsList(w, r, svc)

	case len(parts) == 2 && parts[0] == "channels":
		s.serveAlertsChannelByName(w, r, svc, actor, parts[1])

	case len(parts) == 1 && parts[0] == "incidents":
		s.serveAlertsIncidentsList(w, r, svc)

	case len(parts) == 3 && parts[0] == "incidents" && parts[2] == "ack":
		s.serveAlertsIncidentAck(w, r, svc, actor, parts[1])

	case len(parts) == 1 && parts[0] == "deliveries":
		limit, err := parseAlertsQueryLimit(r.URL.Query().Get("limit"), 100, 500)
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		deliveries, err := svc.ListDeliveries(r.Context(), limit)
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		if deliveries == nil {
			deliveries = []alertsvc.Delivery{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deliveries": deliveries})

	case len(parts) == 1 && parts[0] == "briefings":
		s.serveAlertsBriefings(w, r, svc)
	}
}

func (s *Server) serveAlertsRuleByID(
	w http.ResponseWriter,
	r *http.Request,
	svc *alertsvc.Service,
	actor, id string,
) {
	if r.Method == http.MethodDelete {
		if err := svc.DeleteRule(r.Context(), actor, id); err != nil {
			writeAlertsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": id})
		return
	}

	existing, err := svc.GetRule(r.Context(), id)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": existing})
		return
	}

	var patch rulePatchPayload
	if r.Body == nil || alertsvc.DecodeJSON(r.Body, &patch) != nil {
		writeAlertsError(w, alertsvc.ErrInvalidInput)
		return
	}
	merged, err := mergeRulePatch(existing, id, patch)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	updated, err := svc.UpdateRule(r.Context(), actor, id, merged)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": updated})
}

func mergeRulePatch(existing alertsvc.Rule, id string, patch rulePatchPayload) (alertsvc.RuleInput, error) {
	if patch.ID != nil && *patch.ID != id {
		return alertsvc.RuleInput{}, alertsvc.ErrInvalidInput
	}
	merged := alertsvc.RuleInput{
		ID:           existing.ID,
		Name:         existing.Name,
		Enabled:      existing.Enabled,
		EventTypes:   existing.EventTypes,
		Severities:   existing.Severities,
		EntityFilter: existing.EntityFilter,
		Channels:     existing.Channels,
		QuietHours:   existing.QuietHours,
		Escalation:   existing.Escalation,
	}
	if patch.Name != nil {
		merged.Name = *patch.Name
	}
	if patch.Enabled != nil {
		merged.Enabled = *patch.Enabled
	}
	if patch.EventTypes != nil {
		merged.EventTypes = *patch.EventTypes
	}
	if patch.Severities != nil {
		merged.Severities = *patch.Severities
	}
	if patch.EntityFilter != nil {
		merged.EntityFilter = *patch.EntityFilter
	}
	if patch.Channels != nil {
		merged.Channels = *patch.Channels
	}
	if len(patch.QuietHours) > 0 {
		trimmed := bytes.TrimSpace(patch.QuietHours)
		if string(trimmed) == "null" {
			merged.QuietHours = nil
		} else {
			var qh alertsvc.QuietHours
			if err := alertsvc.DecodeJSON(bytes.NewReader(trimmed), &qh); err != nil {
				return alertsvc.RuleInput{}, alertsvc.ErrInvalidInput
			}
			merged.QuietHours = &qh
		}
	}
	if patch.Escalation != nil {
		merged.Escalation = *patch.Escalation
	}
	return merged, nil
}

func (s *Server) serveAlertsSilencesList(w http.ResponseWriter, r *http.Request, svc *alertsvc.Service) {
	activeOnly := false
	switch rawActive := strings.TrimSpace(r.URL.Query().Get("active")); rawActive {
	case "", "false", "0":
	case "true", "1":
		activeOnly = true
	default:
		writeAlertsError(w, alertsvc.ErrInvalidInput)
		return
	}

	var (
		silences []alertsvc.Silence
		err      error
	)
	if activeOnly {
		silences, err = svc.ListActiveSilences(r.Context())
	} else {
		silences, err = svc.ListSilences(r.Context())
	}
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	if silences == nil {
		silences = []alertsvc.Silence{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "silences": silences})
}

func (s *Server) serveAlertsIncidentsList(w http.ResponseWriter, r *http.Request, svc *alertsvc.Service) {
	stateFilter := strings.TrimSpace(r.URL.Query().Get("state"))
	switch stateFilter {
	case "", "open", "acknowledged", "resolved":
	default:
		writeAlertsError(w, alertsvc.ErrInvalidInput)
		return
	}
	limit, err := parseAlertsQueryLimit(r.URL.Query().Get("limit"), 100, 500)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	incidents, err := svc.ListIncidents(r.Context(), stateFilter, limit)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	if incidents == nil {
		incidents = []alertsvc.Incident{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "incidents": incidents})
}

func (s *Server) serveAlertsIncidentAck(
	w http.ResponseWriter,
	r *http.Request,
	svc *alertsvc.Service,
	actor, rawID string,
) {
	incID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || incID <= 0 {
		writeAlertsError(w, alertsvc.ErrInvalidInput)
		return
	}
	if r.Body != nil {
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
		if readErr != nil || len(raw) > maxJSONBytes {
			writeAlertsError(w, alertsvc.ErrInvalidInput)
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			var empty struct{}
			if alertsvc.DecodeJSON(bytes.NewReader(trimmed), &empty) != nil {
				writeAlertsError(w, alertsvc.ErrInvalidInput)
				return
			}
		}
	}
	inc, err := svc.AcknowledgeIncident(r.Context(), actor, incID)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "incident": inc})
}

func (s *Server) serveAlertsBriefings(w http.ResponseWriter, r *http.Request, svc *alertsvc.Service) {
	if r.Method == http.MethodGet {
		limit, err := parseAlertsQueryLimit(r.URL.Query().Get("limit"), 100, 100)
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		briefings, err := svc.ListBriefings(r.Context(), limit)
		if err != nil {
			writeAlertsError(w, err)
			return
		}
		if briefings == nil {
			briefings = []alertsvc.Briefing{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "briefings": briefings})
		return
	}

	windowHours := 24
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
		if err != nil || len(raw) > maxJSONBytes {
			writeAlertsError(w, alertsvc.ErrInvalidInput)
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			var body struct {
				WindowHours *int `json:"window_hours"`
			}
			if alertsvc.DecodeJSON(bytes.NewReader(trimmed), &body) != nil {
				writeAlertsError(w, alertsvc.ErrInvalidInput)
				return
			}
			if body.WindowHours != nil {
				if *body.WindowHours < 1 || *body.WindowHours > 168 {
					writeAlertsError(w, alertsvc.ErrInvalidInput)
					return
				}
				windowHours = *body.WindowHours
			}
		}
	}

	br, err := svc.GenerateBriefing(r.Context(), windowHours)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "briefing": br})
}

func parseAlertsQueryLimit(raw string, defaultLimit, maxLimit int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultLimit, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > maxLimit {
		return 0, alertsvc.ErrInvalidInput
	}
	return n, nil
}

func writeAlertsError(w http.ResponseWriter, err error) {
	code, message := http.StatusInternalServerError, "alerts request failed"
	switch {
	case errors.Is(err, alertsvc.ErrInvalidInput):
		code, message = http.StatusBadRequest, "invalid alerts input"
	case errors.Is(err, alertsvc.ErrNotFound):
		code, message = http.StatusNotFound, "alert resource not found"
	case errors.Is(err, alertsvc.ErrCapacity):
		code, message = http.StatusConflict, "alert resource limit reached"
	case errors.Is(err, alertsvc.ErrExists), errors.Is(err, alertsvc.ErrConflict):
		code, message = http.StatusConflict, "alert resource conflict"
	case errors.Is(err, alertsvc.ErrModuleUnavailable):
		code, message = http.StatusServiceUnavailable, "alerts module unavailable"
	case errors.Is(err, alertsvc.ErrSecretsUnavailable):
		code, message = http.StatusServiceUnavailable, "alert secret store unavailable"
	case errors.Is(err, alertsvc.ErrInvalidResult):
		code, message = http.StatusBadGateway, "invalid alerts module response"
	}
	writeError(w, code, message)
}
