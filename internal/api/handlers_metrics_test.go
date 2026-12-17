package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestMetricsClosedByDefaultMethodAndAuthGates(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, _, opCookie, _ := bootstrapAdminAndOperator(t, h)

	// 1. Closed-by-default (404) when MetricsToken is empty or whitespace, even for admin or bearer token.
	for _, blankToken := range []string{"", "   \t\n"} {
		h.server.deps.Config.MetricsToken = blankToken
		h.server.deps.MetricsToken = blankToken

		closedCases := []struct {
			name    string
			method  string
			cookie  *http.Cookie
			headers map[string]string
		}{
			{name: "unauthenticated GET", method: http.MethodGet},
			{name: "bearer token GET", method: http.MethodGet, headers: map[string]string{"Authorization": "Bearer any-token"}},
			{name: "admin cookie GET", method: http.MethodGet, cookie: adminCookie},
			{name: "POST while disabled", method: http.MethodPost, cookie: adminCookie},
		}
		for _, tc := range closedCases {
			t.Run("closed_"+tc.name, func(t *testing.T) {
				rec := h.doJSON(t, tc.method, "/api/v2/metrics", nil, tc.cookie, tc.headers)
				if rec.Code != http.StatusNotFound {
					t.Fatalf("expected 404 closed-by-default, got %d (%s)", rec.Code, rec.Body.String())
				}
				body := decodeMap(t, rec)
				if body["ok"] != false || body["error"] != "Not found" {
					t.Fatalf("unexpected 404 payload: %+v", body)
				}
				if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
					t.Fatalf("expected Cache-Control: no-store, got %q", cc)
				}
			})
		}
	}

	// 2. Enable MetricsToken and verify method guard (405) + auth/RBAC gate (401 vs 200).
	const scrapeSecret = "syn_metrics_scrape_secret_token_9f8e7d6c5b4a"
	h.server.deps.Config.MetricsToken = scrapeSecret

	for _, badMethod := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run("method_"+badMethod, func(t *testing.T) {
			rec := h.doJSON(t, badMethod, "/api/v2/metrics", nil, nil, map[string]string{"Authorization": "Bearer " + scrapeSecret})
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s /api/v2/metrics = %d %s, want 405", badMethod, rec.Code, rec.Body.String())
			}
		})
	}

	unauthorizedCases := []struct {
		name    string
		path    string
		cookie  *http.Cookie
		headers map[string]string
	}{
		{name: "missing all credentials", path: "/api/v2/metrics"},
		{name: "wrong Bearer", path: "/api/v2/metrics", headers: map[string]string{"Authorization": "Bearer wrong-leak-probe"}},
		{name: "wrong X-Synapse-Metrics-Token", path: "/api/v2/metrics", headers: map[string]string{"X-Synapse-Metrics-Token": "wrong-leak-probe"}},
		{name: "wrong query token", path: "/api/v2/metrics?token=wrong-leak-probe"},
		{name: "oversized header token", path: "/api/v2/metrics", headers: map[string]string{"X-Synapse-Metrics-Token": strings.Repeat("x", 5000)}},
		{name: "operator session without metrics token", path: "/api/v2/metrics", cookie: opCookie},
		{name: "admin session passed via Bearer syn_sess_", path: "/api/v2/metrics", headers: map[string]string{"Authorization": "Bearer " + adminCookie.Value}},
		{name: "non-bearer Authorization scheme", path: "/api/v2/metrics", headers: map[string]string{"Authorization": "Basic " + scrapeSecret}},
	}
	for _, tc := range unauthorizedCases {
		t.Run("unauthorized_"+tc.name, func(t *testing.T) {
			rec := h.doJSON(t, http.MethodGet, tc.path, nil, tc.cookie, tc.headers)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d (%s)", rec.Code, rec.Body.String())
			}
			raw := rec.Body.String()
			if strings.Contains(raw, scrapeSecret) || strings.Contains(raw, "leak-probe") || strings.Contains(raw, adminCookie.Value) {
				t.Fatalf("401 response leaked token material: %s", raw)
			}
			body := decodeMap(t, rec)
			if body["ok"] != false || body["error"] != "unauthorized metrics scrape" {
				t.Fatalf("unexpected 401 payload: %+v", body)
			}
		})
	}

	// Even if MetricsToken were misconfigured with syn_sess_ prefix, Bearer syn_sess_* must still be ignored.
	h.server.deps.Config.MetricsToken = ""
	h.server.deps.MetricsToken = "syn_sess_never_accept_as_bearer_token"
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/metrics", nil, nil, map[string]string{
		"Authorization": "Bearer syn_sess_never_accept_as_bearer_token",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected Bearer syn_sess_* to be rejected with 401, got %d", rec.Code)
	}
	h.server.deps.MetricsToken = scrapeSecret

	// Positive authentication matrix (including fallback to deps.MetricsToken, Bearer, header, ?token=, and admin session).
	authorizedCases := []struct {
		name    string
		path    string
		cookie  *http.Cookie
		headers map[string]string
	}{
		{name: "Authorization Bearer", path: "/api/v2/metrics", headers: map[string]string{"Authorization": "Bearer " + scrapeSecret}},
		{name: "lowercase bearer prefix", path: "/api/v2/metrics", headers: map[string]string{"Authorization": "bearer   " + scrapeSecret}},
		{name: "X-Synapse-Metrics-Token header", path: "/api/v2/metrics", headers: map[string]string{"X-Synapse-Metrics-Token": scrapeSecret}},
		{name: "query parameter token", path: "/api/v2/metrics?token=" + scrapeSecret},
		{name: "operator cookie with valid header token", path: "/api/v2/metrics", cookie: opCookie, headers: map[string]string{"X-Synapse-Metrics-Token": scrapeSecret}},
		{
			name:   "syn_sess_ bearer ignored with fallback to X-Synapse-Metrics-Token",
			path:   "/api/v2/metrics",
			cookie: opCookie,
			headers: map[string]string{
				"Authorization":           "Bearer " + opCookie.Value,
				"X-Synapse-Metrics-Token": scrapeSecret,
			},
		},
		{name: "authenticated admin session without scrape token", path: "/api/v2/metrics", cookie: adminCookie},
	}
	for _, tc := range authorizedCases {
		t.Run("authorized_"+tc.name, func(t *testing.T) {
			rec := h.doJSON(t, http.MethodGet, tc.path, nil, tc.cookie, tc.headers)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
				t.Fatalf("unexpected Content-Type %q", ct)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("expected Cache-Control: no-store, got %q", cc)
			}
			if !strings.Contains(rec.Body.String(), `synapse_core_info{version="v2.5.1"} 1`) {
				t.Fatalf("missing synapse_core_info metric line:\n%s", rec.Body.String())
			}
		})
	}
}

func TestMetricsLiveCountsNilSafetyFormatsAndZeroSecretLeakage(t *testing.T) {
	h := newAPITestHarness(t)
	ctx := context.Background()
	const scrapeSecret = "syn_metrics_counts_token_001122334455"
	h.server.deps.Config.MetricsToken = scrapeSecret
	authHeaders := map[string]string{"Authorization": "Bearer " + scrapeSecret}

	// 1. Nil-safe baseline when optional dependencies (Projects, Modules, Jobs, Health) are all nil + empty Version fallback.
	h.server.deps.Version = ""
	nilJSONRec := h.doJSON(t, http.MethodGet, "/api/v2/metrics?format=json", nil, nil, authHeaders)
	if nilJSONRec.Code != http.StatusOK {
		t.Fatalf("nil optional deps ?format=json = %d %s", nilJSONRec.Code, nilJSONRec.Body.String())
	}
	var nilSummary struct {
		OK          bool           `json:"ok"`
		Version     string         `json:"version"`
		GeneratedAt string         `json:"generated_at"`
		Counts      map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(nilJSONRec.Body.Bytes(), &nilSummary); err != nil {
		t.Fatalf("decode nil summary: %v", err)
	}
	if !nilSummary.OK || nilSummary.Version != CoreVersion {
		t.Fatalf("unexpected nil summary header: %+v", nilSummary)
	}
	if _, err := time.Parse(time.RFC3339, nilSummary.GeneratedAt); err != nil {
		t.Fatalf("generated_at %q is not valid RFC3339: %v", nilSummary.GeneratedAt, err)
	}
	h.server.deps.Version = CoreVersion

	// 2. Seed real SQLite state across Projects, Nodes, Modules, Jobs, Health (monitors, incidents, hosts), Vault, and Audit.
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:ops", "API_KEY", []byte("ULTRA_SECRET_VAULT_PAYLOAD_999")); err != nil {
		t.Fatalf("seed vault secret: %v", err)
	}

	projSvc, err := projects.NewService(h.store, h.audit)
	if err != nil {
		t.Fatalf("new projects service: %v", err)
	}
	h.server.deps.Projects = projSvc
	if _, err := projSvc.Create(ctx, "user:admin", projects.CreateInput{ID: "fleet-alpha", Name: "Fleet Alpha"}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	for _, nr := range []store.NodeRecord{
		{NodeID: "node-online-1", Tier: "TIER_2_WORKSPACE_JAIL", Hostname: "edge-01", RemoteAddr: "198.51.100.77:44112", Online: true},
		{NodeID: "node-offline-2", Tier: "TIER_3_SUPERVISED", Hostname: "worker-02", RemoteAddr: "203.0.113.88:55123", Online: false},
	} {
		if err := h.store.UpsertNode(ctx, nr); err != nil {
			t.Fatalf("upsert node %s: %v", nr.NodeID, err)
		}
	}

	for _, ms := range []store.ModuleStateRecord{
		{Name: "echo", Status: modules.StatusHealthy, Enabled: true},
		{Name: "health", Status: modules.StatusDegraded, Enabled: true},
		{Name: "widgets", Status: modules.StatusStopped, Enabled: false},
	} {
		if err := h.store.UpsertModuleState(ctx, ms); err != nil {
			t.Fatalf("upsert module state %s: %v", ms.Name, err)
		}
	}

	jobQ, err := jobs.New(h.store, jobs.Config{})
	if err != nil {
		t.Fatalf("new job queue: %v", err)
	}
	h.server.deps.Jobs = jobQ
	if _, _, err := jobQ.Enqueue(ctx, jobs.EnqueueInput{Queue: "ops", Kind: "fail-once", MaxAttempts: 1}); err != nil {
		t.Fatal(err)
	}
	claimedFail, err := jobQ.ClaimNext(ctx, "ops", "worker-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := jobQ.Fail(ctx, claimedFail.ID, "worker-1", "synthetic failure"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := jobQ.Enqueue(ctx, jobs.EnqueueInput{Queue: "ops", Kind: "lease-active", MaxAttempts: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := jobQ.ClaimNext(ctx, "ops", "worker-2", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := jobQ.Enqueue(ctx, jobs.EnqueueInput{Queue: "ops", Kind: "stay-queued", MaxAttempts: 3}); err != nil {
		t.Fatal(err)
	}

	ob, err := events.New(h.store, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	caller := &healthTestCaller{fakeModuleRuntime: fakeModuleRuntime{available: true}}
	healthSvc, err := healthsvc.New(healthsvc.Config{Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Health = healthSvc

	for _, mon := range []struct{ id, state string }{
		{"mon-up", "up"},
		{"mon-down", "down"},
		{"mon-degraded", "degraded"},
	} {
		created, err := healthSvc.Create(ctx, "user:admin", healthsvc.MonitorInput{
			ID:      mon.id,
			Name:    "Monitor " + mon.id,
			Kind:    "http",
			Target:  "https://private-target-leak.example.invalid/internal-probe-path-777",
			Enabled: true,
		})
		if err != nil {
			t.Fatalf("create monitor %s: %v", mon.id, err)
		}
		var openInc *store.HealthIncident
		if mon.state == "down" {
			openInc = &store.HealthIncident{ID: "inc-open-1", MonitorID: mon.id, StartedAt: "2026-12-17T10:00:00Z", LastErrorClass: "timeout"}
		}
		if err := h.store.CommitHealthResult(ctx, store.HealthResultMutation{
			Monitor:      created.HealthMonitorRecord,
			Previous:     created.Observation,
			Observation:  store.HealthObservation{State: mon.state, CheckedAt: "2026-12-17T10:00:00Z", LastChangeAt: "2026-12-17T10:00:00Z"},
			Sample:       store.HealthSample{MonitorID: mon.id, TS: "2026-12-17T10:00:00Z", State: mon.state, LatencyMS: 12},
			OpenIncident: openInc,
		}, nil); err != nil {
			t.Fatalf("commit health result %s: %v", mon.id, err)
		}
	}
	if _, err := h.store.WriterDB().ExecContext(
		ctx,
		`INSERT INTO health_incidents (id, monitor_id, started_at, resolved_at, last_error_class)
		 VALUES ('inc-resolved-1', 'mon-up', '2026-12-17T08:00:00Z', '2026-12-17T09:00:00Z', 'connect')`,
	); err != nil {
		t.Fatal(err)
	}
	for _, hm := range []store.HostMetric{
		{NodeID: "node-online-1", TS: "2026-12-17T10:05:00Z", Online: true, CPUPercent: 24.5, Hostname: "edge-01"},
		{NodeID: "node-offline-2", TS: "2026-12-17T10:05:00Z", Online: false, CPUPercent: 0, Hostname: "worker-02"},
	} {
		if _, err := h.store.InsertHostMetric(ctx, hm); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := h.audit.Verify(ctx)
	if err != nil || !rep.Valid || rep.TotalEntries == 0 {
		t.Fatalf("audit verify failed: rep=%+v err=%v", rep, err)
	}

	// 3. Verify OpenMetrics / Prometheus text output and deterministic line ordering.
	promRec := h.doJSON(t, http.MethodGet, "/api/v2/metrics", nil, nil, authHeaders)
	if promRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/metrics = %d %s", promRec.Code, promRec.Body.String())
	}
	promBody := promRec.Body.String()
	expectedPromLines := []string{
		`# HELP synapse_core_info`,
		`# TYPE synapse_core_info gauge`,
		`synapse_core_info{version="v2.5.1"} 1`,
		`synapse_projects_total 1`,
		`synapse_nodes_total 2`,
		`synapse_nodes_online 1`,
		`synapse_modules_total 3`,
		`synapse_modules_running 2`,
		`synapse_jobs_queued 1`,
		`synapse_jobs_running 1`,
		`synapse_jobs_failed 1`,
		`synapse_health_monitors_total 3`,
		`synapse_health_monitors_up 1`,
		`synapse_health_monitors_down 1`,
		`synapse_health_monitors_degraded 1`,
		`synapse_health_incidents_open 1`,
		`synapse_health_hosts_total 2`,
		`synapse_health_hosts_online 1`,
		`# TYPE synapse_audit_entries_total counter`,
	}
	lastIdx := -1
	for _, wantLine := range expectedPromLines {
		idx := strings.Index(promBody, wantLine)
		if idx < 0 || idx <= lastIdx {
			t.Fatalf("missing or out-of-order Prometheus line %q in:\n%s", wantLine, promBody)
		}
		lastIdx = idx
	}

	forbiddenLeaks := []string{
		scrapeSecret,
		"ULTRA_SECRET_VAULT_PAYLOAD_999",
		"private-target-leak.example.invalid",
		"internal-probe-path-777",
		"198.51.100.77",
		"203.0.113.88",
	}
	for _, forbidden := range forbiddenLeaks {
		if strings.Contains(promBody, forbidden) {
			t.Fatalf("Prometheus output leaked sensitive value %q:\n%s", forbidden, promBody)
		}
	}

	// 4. Verify JSON output via ?format=json and Accept: application/json.
	for _, tc := range []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{name: "query format=json", path: "/api/v2/metrics?format=json", headers: authHeaders},
		{name: "Accept application/json", path: "/api/v2/metrics", headers: map[string]string{"Authorization": "Bearer " + scrapeSecret, "Accept": "application/json"}},
	} {
		t.Run("json_"+tc.name, func(t *testing.T) {
			rec := h.doJSON(t, http.MethodGet, tc.path, nil, nil, tc.headers)
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("expected 200 application/json, got %d (%q)", rec.Code, rec.Header().Get("Content-Type"))
			}
			for _, forbidden := range forbiddenLeaks {
				if strings.Contains(rec.Body.String(), forbidden) {
					t.Fatalf("JSON output leaked sensitive value %q", forbidden)
				}
			}
			var payload struct {
				OK          bool           `json:"ok"`
				Version     string         `json:"version"`
				GeneratedAt string         `json:"generated_at"`
				Counts      map[string]int `json:"counts"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			wantCounts := map[string]int{
				"projects_total": 1, "nodes_total": 2, "nodes_online": 1,
				"modules_total": 3, "modules_running": 2,
				"jobs_queued": 1, "jobs_running": 1, "jobs_failed": 1,
				"health_monitors_total": 3, "health_monitors_up": 1, "health_monitors_down": 1, "health_monitors_degraded": 1,
				"health_incidents_open": 1, "health_hosts_total": 2, "health_hosts_online": 1,
				"audit_entries_total": rep.TotalEntries,
			}
			for k, want := range wantCounts {
				if payload.Counts[k] != want {
					t.Fatalf("counts[%q] = %d, want %d", k, payload.Counts[k], want)
				}
			}
		})
	}

	// 5. Verify Supervisor branch (deps.Modules != nil) and label quote escaping.
	sup, err := modules.NewSupervisor(modules.Config{DataDir: h.store.DataDir()}, h.store, v, h.audit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
	if err := sup.Register(ctx, modules.ModuleSpec{Name: "echo", Command: "synapse"}); err != nil {
		t.Fatal(err)
	}
	h.server.deps.Modules = sup
	h.server.deps.Version = `v2.5.1-"custom"`
	escRec := h.doJSON(t, http.MethodGet, "/api/v2/metrics", nil, nil, authHeaders)
	if escRec.Code != http.StatusOK || !strings.Contains(escRec.Body.String(), `synapse_core_info{version="v2.5.1-\"custom\""} 1`) || !strings.Contains(escRec.Body.String(), "synapse_modules_total 1") {
		t.Fatalf("unexpected supervisor/escaped metrics output:\n%s", escRec.Body.String())
	}
}
