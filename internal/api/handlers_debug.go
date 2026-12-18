package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const maxDebugRecentAudit = 15

// DebugRuntimeView exposes path-free Go runtime telemetry.
type DebugRuntimeView struct {
	GoVersion  string `json:"go_version"`
	OSArch     string `json:"os_arch"`
	Goroutines int    `json:"goroutines"`
}

// DebugCoreView exposes path-free aggregate Go Core state counters.
type DebugCoreView struct {
	DebugEnabled      bool `json:"debug_enabled"`
	SchemaVersion     int  `json:"schema_version"`
	ProjectsTotal     int  `json:"projects_total"`
	NodesTotal        int  `json:"nodes_total"`
	NodesOnline       int  `json:"nodes_online"`
	ModulesTotal      int  `json:"modules_total"`
	ModulesRunning    int  `json:"modules_running"`
	JobsQueued        int  `json:"jobs_queued"`
	JobsRunning       int  `json:"jobs_running"`
	JobsFailed        int  `json:"jobs_failed"`
	OutboxEventsTotal int  `json:"outbox_events_total"`
	OutboxDeadLetters int  `json:"outbox_dead_letters"`
	AuditValid        bool `json:"audit_valid"`
	AuditEntriesTotal int  `json:"audit_entries_total"`
}

// DebugAuditEntryView represents one R19-sanitized audit entry in GET /api/v2/debug.
type DebugAuditEntryView struct {
	ID      int64  `json:"id"`
	TS      string `json:"ts"`
	Actor   string `json:"actor"`
	Action  string `json:"action"`
	Target  string `json:"target"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

// DebugSelfTestCheck represents one non-destructive diagnostic check result.
type DebugSelfTestCheck struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	Detail    string `json:"detail"`
}

func (s *Server) isDebugEnabled() bool {
	return s.deps.Config.DebugEnabled || s.deps.DebugEnabled
}

func (s *Server) probeGatewayDebug(ctx context.Context) GatewayDebugStatus {
	prober := s.deps.Config.GatewayDebug
	if prober == nil {
		prober = s.deps.GatewayDebug
	}
	if prober == nil {
		return GatewayDebugStatus{Configured: false, Reachable: false, ErrorClass: "unconfigured"}
	}
	return prober.ProbeDebug(ctx)
}

func (s *Server) handleDebugRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.isDebugEnabled() || s.deps.Auth == nil {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}
	sess, err := s.authenticateRequest(r)
	if err != nil || sess == nil || auth.RequireRole(sess, auth.RoleAdmin) != nil {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.handleDebugGet(w, r)
	case http.MethodPost:
		if !sameOriginOrAbsent(r) {
			writeError(w, http.StatusForbidden, "cross-origin state mutation blocked")
			return
		}
		if err := s.deps.Auth.VerifyCSRF(sess, r.Header.Get(auth.CSRFHeaderName)); err != nil {
			writeError(w, http.StatusForbidden, "missing or invalid X-CSRF-Token")
			return
		}
		s.handleDebugPost(w, r, sess)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) collectKnownHostPaths() []string {
	var paths []string
	addPath := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" || trimmed == ":memory:" {
			return
		}
		paths = append(paths, trimmed, filepath.ToSlash(trimmed), filepath.FromSlash(trimmed))
	}
	addPath(s.resolveDataDir())
	if s.deps.Store != nil {
		addPath(s.deps.Store.DataDir())
		addPath(s.deps.Store.DBPath())
	}
	if s.deps.Auth != nil {
		addPath(s.deps.Auth.SetupTokenPath())
	}
	paths = append(paths, ".synapse-internal.token", ".synapse-setup.token", ".synapse-master.key")
	return paths
}

func (s *Server) handleDebugGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ver := strings.TrimSpace(s.deps.Version)
	if ver == "" {
		ver = CoreVersion
	}
	uptime := int64(time.Since(s.deps.StartedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	mc := s.collectMetricsCounts(ctx)
	core := DebugCoreView{
		DebugEnabled:      true,
		ProjectsTotal:     mc.ProjectsTotal,
		NodesTotal:        mc.NodesTotal,
		NodesOnline:       mc.NodesOnline,
		ModulesTotal:      mc.ModulesTotal,
		ModulesRunning:    mc.ModulesRunning,
		JobsQueued:        mc.JobsQueued,
		JobsRunning:       mc.JobsRunning,
		JobsFailed:        mc.JobsFailed,
		AuditEntriesTotal: mc.AuditEntriesTotal,
	}
	if s.deps.Store != nil {
		db := s.deps.Store.ReaderDB()
		_ = db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&core.SchemaVersion)
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&core.OutboxEventsTotal)
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM event_deliveries WHERE status = 'dead_letter'`).Scan(&core.OutboxDeadLetters)
	}
	if s.deps.Audit != nil {
		if rep, err := s.deps.Audit.Verify(ctx); err == nil && rep != nil {
			core.AuditValid = rep.Valid
			core.AuditEntriesTotal = rep.TotalEntries
		}
	}

	knownPaths := s.collectKnownHostPaths()
	recent := []DebugAuditEntryView{}
	if s.deps.Audit != nil {
		if list, err := s.deps.Audit.List(ctx, maxDebugRecentAudit); err == nil {
			recent = make([]DebugAuditEntryView, 0, len(list))
			for _, e := range list {
				recent = append(recent, DebugAuditEntryView{
					ID:      e.Seq,
					TS:      e.Timestamp,
					Actor:   scrubDebugText(e.Actor, knownPaths),
					Action:  scrubDebugText(e.Action, knownPaths),
					Target:  scrubDebugText(e.Target, knownPaths),
					Status:  scrubDebugText(e.Status, knownPaths),
					Summary: scrubDebugText(e.Summary, knownPaths),
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "stage3",
		"version":    ver,
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"uptime_sec": uptime,
		"runtime": DebugRuntimeView{
			GoVersion:  runtime.Version(),
			OSArch:     runtime.GOOS + "/" + runtime.GOARCH,
			Goroutines: runtime.NumGoroutine(),
		},
		"core":         core,
		"gateway":      s.probeGatewayDebug(ctx),
		"recent_audit": recent,
	})
}

func (s *Server) handleDebugPost(w http.ResponseWriter, r *http.Request, sess *auth.AuthenticatedSession) {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "request body is required")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "unexpected trailing JSON content")
		return
	}
	action := strings.TrimSpace(req.Action)
	if action != "self_test" && action != "run_self_test" {
		writeError(w, http.StatusBadRequest, "unsupported debug action (expected self_test)")
		return
	}

	ctx := r.Context()
	checks := s.runNonDestructiveSelfTest(ctx)
	failCount, warnCount := 0, 0
	for _, chk := range checks {
		switch chk.Status {
		case "FAIL":
			failCount++
		case "WARN":
			warnCount++
		}
	}

	auditStatus := "ok"
	switch {
	case failCount > 0:
		auditStatus = "error"
	case warnCount > 0:
		auditStatus = "warn"
	}
	if s.deps.Audit != nil {
		_, _ = s.deps.Audit.Append(ctx, audit.EntryInput{
			Actor:   "user:" + sess.User.Username,
			Action:  "debug.self_test",
			Target:  "core",
			Status:  auditStatus,
			Summary: fmt.Sprintf("Executed non-destructive Go Core self_test (checks=%d, warn=%d, fail=%d)", len(checks), warnCount, failCount),
		})
	}

	ver := strings.TrimSpace(s.deps.Version)
	if ver == "" {
		ver = CoreVersion
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mode":       "stage3",
		"version":    ver,
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"all_passed": failCount == 0,
		"checks":     checks,
	})
}

func (s *Server) runNonDestructiveSelfTest(ctx context.Context) []DebugSelfTestCheck {
	checks := make([]DebugSelfTestCheck, 0, 5)

	// 1. sqlite_store
	t0 := time.Now()
	var integrity string
	var schemaVer int
	var err1, err2 error
	if s.deps.Store != nil {
		db := s.deps.Store.ReaderDB()
		err1 = db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&integrity)
		err2 = db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&schemaVer)
	} else {
		err1 = errors.New("store unavailable")
	}
	if err1 == nil && err2 == nil && strings.EqualFold(strings.TrimSpace(integrity), "ok") && schemaVer >= 1 {
		checks = append(checks, DebugSelfTestCheck{
			ID: "sqlite_store", Name: "SQLite WAL Store & Schema Migrations",
			Status: "PASS", LatencyMS: time.Since(t0).Milliseconds(),
			Detail: fmt.Sprintf("quick_check=ok, schema_version=%d", schemaVer),
		})
	} else {
		checks = append(checks, DebugSelfTestCheck{
			ID: "sqlite_store", Name: "SQLite WAL Store & Schema Migrations",
			Status: "FAIL", LatencyMS: time.Since(t0).Milliseconds(),
			Detail: "sqlite integrity or schema migration check failed",
		})
	}

	// 2. audit_chain
	t1 := time.Now()
	if s.deps.Audit != nil {
		if rep, err := s.deps.Audit.Verify(ctx); err == nil && rep != nil && rep.Valid {
			checks = append(checks, DebugSelfTestCheck{
				ID: "audit_chain", Name: "SHA-256 Hash-Chained Audit Log",
				Status: "PASS", LatencyMS: time.Since(t1).Milliseconds(),
				Detail: fmt.Sprintf("chain valid (%d entries verified)", rep.TotalEntries),
			})
		} else {
			detail := "audit chain verification failed"
			if err == nil && rep != nil && rep.BrokenAtSeq > 0 {
				detail = fmt.Sprintf("audit chain broken at seq %d", rep.BrokenAtSeq)
			}
			checks = append(checks, DebugSelfTestCheck{
				ID: "audit_chain", Name: "SHA-256 Hash-Chained Audit Log",
				Status: "FAIL", LatencyMS: time.Since(t1).Milliseconds(), Detail: detail,
			})
		}
	} else {
		checks = append(checks, DebugSelfTestCheck{
			ID: "audit_chain", Name: "SHA-256 Hash-Chained Audit Log",
			Status: "FAIL", LatencyMS: time.Since(t1).Milliseconds(), Detail: "audit logger unavailable",
		})
	}

	// 3. module_supervisor
	t2 := time.Now()
	var modStates []store.ModuleStateRecord
	if s.deps.Modules != nil {
		modStates = s.deps.Modules.ListModules(ctx)
	} else if s.deps.Store != nil {
		modStates, _ = s.deps.Store.ListModuleStates(ctx)
	}
	healthyMods, degradedMods, unhealthyMods := 0, 0, 0
	for _, m := range modStates {
		switch {
		case m.Status == modules.StatusFailed || m.Status == modules.StatusCircuitOpen || m.CircuitState == "open":
			unhealthyMods++
		case m.Status == modules.StatusDegraded:
			degradedMods++
		case m.Status == modules.StatusHealthy:
			healthyMods++
		}
	}
	modStatus := "PASS"
	if unhealthyMods > 0 || degradedMods > 0 {
		modStatus = "WARN"
	}
	checks = append(checks, DebugSelfTestCheck{
		ID: "module_supervisor", Name: "Module Supervisor (module.v1)",
		Status: modStatus, LatencyMS: time.Since(t2).Milliseconds(),
		Detail: fmt.Sprintf("registered=%d, healthy=%d, degraded=%d, failed_or_open=%d", len(modStates), healthyMods, degradedMods, unhealthyMods),
	})

	// 4. outbox_and_jobs
	t3 := time.Now()
	jobsQueued, jobsRunning, jobsFailed, deadLetters := 0, 0, 0, 0
	if s.deps.Jobs != nil {
		if st, err := s.deps.Jobs.Stats(ctx); err == nil {
			jobsQueued = st.Queued
			jobsRunning = st.Leased
			jobsFailed = st.Failed + st.DeadLetter
		}
	}
	if s.deps.Store != nil {
		_ = s.deps.Store.ReaderDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM event_deliveries WHERE status = 'dead_letter'`).Scan(&deadLetters)
	}
	ojStatus := "PASS"
	if jobsFailed+deadLetters > 0 {
		ojStatus = "WARN"
	}
	checks = append(checks, DebugSelfTestCheck{
		ID: "outbox_and_jobs", Name: "Durable Event Outbox & Job Queue",
		Status: ojStatus, LatencyMS: time.Since(t3).Milliseconds(),
		Detail: fmt.Sprintf("jobs(queued=%d, running=%d, failed=%d), outbox_dead_letters=%d", jobsQueued, jobsRunning, jobsFailed, deadLetters),
	})

	// 5. gateway_control
	t4 := time.Now()
	gw := s.probeGatewayDebug(ctx)
	gwStatus := "WARN"
	gwDetail := "gateway control plane unconfigured (standalone mode)"
	if gw.Configured && gw.Reachable {
		gwStatus = "PASS"
		gwDetail = fmt.Sprintf("gateway reachable (%d connected node(s))", gw.ConnectedNodes)
	} else if gw.Configured {
		gwDetail = fmt.Sprintf("gateway control plane offline (error_class=%s)", gw.ErrorClass)
	}
	checks = append(checks, DebugSelfTestCheck{
		ID: "gateway_control", Name: "Gateway Control Plane Probe",
		Status: gwStatus, LatencyMS: time.Since(t4).Milliseconds(), Detail: gwDetail,
	})

	return checks
}
