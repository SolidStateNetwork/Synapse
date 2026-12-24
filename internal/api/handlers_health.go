package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
)

// healthResponseWriter adds the rollout marker even to authentication/method errors.
// Authentication, role and CSRF decisions remain exclusively in requireAuthenticated.
type healthResponseWriter struct{ http.ResponseWriter }

func (w healthResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w healthResponseWriter) Write(p []byte) (int, error) {
	if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		var body map[string]json.RawMessage
		if json.Unmarshal(p, &body) == nil && body != nil {
			body["mode"] = json.RawMessage(`"shadow"`)
			p, _ = json.Marshal(body)
		}
	}
	return w.ResponseWriter.Write(p)
}

func (s *Server) handleHealthRoute(w http.ResponseWriter, r *http.Request) {
	w = healthResponseWriter{w}
	path := strings.TrimPrefix(r.URL.Path, "/api/v2/health/")
	parts := strings.Split(path, "/")
	role := ""
	valid := false
	switch {
	case path == "monitors":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPost
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 2 && parts[0] == "monitors" && parts[1] != "":
		valid = r.Method == http.MethodGet || r.Method == http.MethodPatch || r.Method == http.MethodDelete
		if r.Method != http.MethodGet {
			role = auth.RoleAdmin
		}
	case len(parts) == 3 && parts[0] == "monitors" && parts[1] != "" && parts[2] == "samples":
		valid = r.Method == http.MethodGet
	case path == "hosts":
		valid = r.Method == http.MethodGet
	case len(parts) == 3 && parts[0] == "hosts" && parts[1] != "" && parts[2] == "metrics":
		valid = r.Method == http.MethodGet
	case path == "incidents" || path == "export":
		valid = r.Method == http.MethodGet
	case path == "refresh":
		valid = r.Method == http.MethodPost
	default:
		s.notFoundAfterAuth(w, r)
		return
	}
	if !valid {
		s.requireAuthenticated(w, r, role, methodNotAllowed)
		return
	}
	s.requireAuthenticated(w, r, role, func(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
		if s.deps.Health == nil {
			writeHealthError(w, healthsvc.ErrModuleUnavailable)
			return
		}
		s.serveHealth(w, r, sess, path, parts)
	})
}

// healthMonitorView deliberately omits Target and TenantID for both roles.
func healthMonitorView(m healthsvc.Monitor) map[string]any {
	return map[string]any{
		"id": m.ID, "name": m.Name, "kind": m.Kind, "expected_status": m.ExpectedStatus,
		"timeout_ms": m.TimeoutMS, "interval_s": m.IntervalS, "failure_threshold": m.FailureThreshold,
		"recovery_threshold": m.RecoveryThreshold, "cert_warn_days": m.CertWarnDays, "enabled": m.Enabled,
		"created_at": m.CreatedAt, "updated_at": m.UpdatedAt, "state": m.State, "observation": m.Observation,
		"last_sample": m.LastSample, "availability_24h": m.Availability24H,
	}
}
func healthInput(m healthsvc.Monitor) healthsvc.MonitorInput {
	return healthsvc.MonitorInput{ID: m.ID, Name: m.Name, Kind: m.Kind, Target: m.Target,
		ExpectedStatus: m.ExpectedStatus, TimeoutMS: m.TimeoutMS, IntervalS: m.IntervalS,
		FailureThreshold: m.FailureThreshold, RecoveryThreshold: m.RecoveryThreshold, CertWarnDays: m.CertWarnDays, Enabled: m.Enabled}
}
func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession, path string, parts []string) {
	svc := s.deps.Health
	actor := "user:" + sess.User.Username
	switch {
	case path == "monitors" && r.Method == http.MethodGet:
		items, err := svc.List(r.Context())
		if err != nil {
			writeHealthError(w, err)
			return
		}
		views := []map[string]any{}
		for _, m := range items {
			views = append(views, healthMonitorView(m))
		}
		writeJSON(w, 200, map[string]any{"ok": true, "monitors": views, "module_available": svc.ModuleAvailable(r.Context())})
	case path == "monitors":
		var in healthsvc.MonitorInput
		if r.Body == nil || healthsvc.DecodeInput(r.Body, &in) != nil {
			writeHealthError(w, healthsvc.ErrInvalidInput)
			return
		}
		m, err := svc.Create(r.Context(), actor, in)
		if err != nil {
			writeHealthError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"ok": true, "monitor": healthMonitorView(m)})
	case path == "incidents":
		items, err := svc.Incidents(r.Context())
		if err != nil {
			writeHealthError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "incidents": items})
	case path == "refresh":
		result, err := svc.Refresh(r.Context())
		if err != nil {
			writeHealthError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "probed": result.Probed, "coalesced": result.Coalesced})
	case path == "export":
		s.handleHealthExport(w, r)
	case path == "hosts":
		s.handleHealthHosts(w, r)
	case len(parts) == 3 && parts[0] == "hosts":
		s.handleHealthHostMetrics(w, r, parts[1])
	case len(parts) == 3 && parts[0] == "monitors":
		limit := 500
		if raw := r.URL.Query().Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 500 {
				writeHealthError(w, healthsvc.ErrInvalidInput)
				return
			}
			limit = n
		}
		items, err := svc.Samples(r.Context(), parts[1], limit)
		if err != nil {
			writeHealthError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "samples": items})
	default:
		id := parts[1]
		if r.Method == http.MethodDelete {
			if err := svc.Delete(r.Context(), actor, id); err != nil {
				writeHealthError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "deleted": id})
			return
		}
		m, err := svc.Get(r.Context(), id)
		if err != nil {
			writeHealthError(w, err)
			return
		}
		if r.Method == http.MethodPatch {
			// Decode onto prior configuration, then validate the merged kind/target pair.
			in := healthInput(m)
			if r.Body == nil || healthsvc.DecodeInput(r.Body, &in) != nil || in.ID != id {
				writeHealthError(w, healthsvc.ErrInvalidInput)
				return
			}
			m, err = svc.Update(r.Context(), actor, id, in)
			if err != nil {
				writeHealthError(w, err)
				return
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "monitor": healthMonitorView(m)})
	}
}
func writeHealthError(w http.ResponseWriter, err error) {
	code, message := 500, "health request failed"
	switch {
	case errors.Is(err, healthsvc.ErrInvalidInput):
		code, message = 400, "invalid health input"
	case errors.Is(err, healthsvc.ErrNotFound):
		code, message = 404, "health monitor not found"
	case errors.Is(err, healthsvc.ErrExists):
		code, message = 409, "health monitor already exists"
	case errors.Is(err, healthsvc.ErrCapacity):
		code, message = 409, "health monitor limit reached"
	case errors.Is(err, healthsvc.ErrModuleUnavailable):
		code, message = 503, "health module unavailable"
	}
	writeError(w, code, message)
}

type healthExportTransition struct {
	MonitorID string `json:"monitor_id"`
	TS        string `json:"ts"`
	State     string `json:"state"`
}
type healthExportAvailability struct {
	MonitorID string   `json:"monitor_id"`
	Ratio     *float64 `json:"availability"`
	Samples   int      `json:"samples"`
}

// Export uses sample-weighted availability and raw probe state transitions in [from,to).
// The predecessor outside the window determines whether its first sample is a change.
// Fixed row limits fail explicitly instead of returning a silently truncated comparison.
func (s *Server) handleHealthExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, e1 := time.Parse(time.RFC3339Nano, q.Get("from"))
	to, e2 := time.Parse(time.RFC3339Nano, q.Get("to"))
	format := q.Get("format")
	if format == "" {
		format = "json"
	}
	if e1 != nil || e2 != nil || !from.Before(to) || (format != "json" && format != "csv") {
		writeHealthError(w, healthsvc.ErrInvalidInput)
		return
	}
	f, t := from.UTC().Format(time.RFC3339Nano), to.UTC().Format(time.RFC3339Nano)
	rows, err := s.deps.Store.ReaderDB().QueryContext(r.Context(), `SELECT m.id,avg(CASE WHEN p.state='down' THEN 0.0 WHEN p.state IS NOT NULL THEN 1.0 END),count(p.id) FROM health_monitors m LEFT JOIN health_probe_samples p ON p.monitor_id=m.id AND julianday(p.ts)>=julianday(?) AND julianday(p.ts)<julianday(?) GROUP BY m.id ORDER BY m.id LIMIT 201`, f, t)
	if err != nil {
		writeHealthError(w, err)
		return
	}
	availability := []healthExportAvailability{}
	for rows.Next() {
		var v healthExportAvailability
		if err = rows.Scan(&v.MonitorID, &v.Ratio, &v.Samples); err != nil {
			break
		}
		availability = append(availability, v)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		writeHealthError(w, err)
		return
	}
	rows, err = s.deps.Store.ReaderDB().QueryContext(r.Context(), `WITH changes AS (SELECT monitor_id,ts,state,lag(state) OVER (PARTITION BY monitor_id ORDER BY julianday(ts),id) AS previous FROM health_probe_samples WHERE julianday(ts)<julianday(?)) SELECT monitor_id,ts,state FROM changes WHERE julianday(ts)>=julianday(?) AND (previous IS NULL OR previous<>state) ORDER BY julianday(ts),monitor_id LIMIT 10001`, t, f)
	if err != nil {
		writeHealthError(w, err)
		return
	}
	transitions := []healthExportTransition{}
	for rows.Next() {
		var v healthExportTransition
		if err = rows.Scan(&v.MonitorID, &v.TS, &v.State); err != nil {
			break
		}
		transitions = append(transitions, v)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		writeHealthError(w, err)
		return
	}
	if len(availability) > 200 || len(transitions) > 10000 {
		writeError(w, 413, "health export limit reached; narrow the time range")
		return
	}
	if format == "json" {
		writeJSON(w, 200, map[string]any{"ok": true, "from": f, "to": t, "availability": availability, "transitions": transitions})
		return
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"mode", "record", "monitor_id", "from", "to", "ts", "state", "availability", "samples"})
	for _, v := range availability {
		ratio := ""
		if v.Ratio != nil {
			ratio = strconv.FormatFloat(*v.Ratio, 'f', 6, 64)
		}
		_ = cw.Write([]string{"shadow", "availability", v.MonitorID, f, t, "", "", ratio, strconv.Itoa(v.Samples)})
	}
	for _, v := range transitions {
		_ = cw.Write([]string{"shadow", "transition", v.MonitorID, f, t, v.TS, v.State, "", ""})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="health-export.csv"`)
	w.WriteHeader(200)
	_, _ = w.Write(buf.Bytes())
}
