package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestDebugFailClosed404RBACCSRFAndMethods(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)

	// 1. Default DebugEnabled == false -> 404 for everyone (including authenticated admin with valid CSRF).
	for _, tc := range []struct {
		name    string
		method  string
		cookie  *http.Cookie
		headers map[string]string
		body    any
	}{
		{name: "unauth_get", method: http.MethodGet},
		{name: "unauth_post", method: http.MethodPost, body: map[string]string{"action": "self_test"}},
		{name: "unauth_put", method: http.MethodPut},
		{name: "operator_get", method: http.MethodGet, cookie: opCookie},
		{name: "operator_post", method: http.MethodPost, cookie: opCookie, headers: map[string]string{auth.CSRFHeaderName: opCSRF}, body: map[string]string{"action": "self_test"}},
		{name: "admin_get_off", method: http.MethodGet, cookie: adminCookie},
		{name: "admin_post_off", method: http.MethodPost, cookie: adminCookie, headers: map[string]string{auth.CSRFHeaderName: adminCSRF}, body: map[string]string{"action": "self_test"}},
		{name: "admin_delete_off", method: http.MethodDelete, cookie: adminCookie, headers: map[string]string{auth.CSRFHeaderName: adminCSRF}},
	} {
		t.Run("disabled_"+tc.name, func(t *testing.T) {
			rec := h.doJSON(t, tc.method, "/api/v2/debug", tc.body, tc.cookie, tc.headers)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("when debug disabled, %s /api/v2/debug = %d %s, want 404", tc.method, rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cc)
			}
			payload := decodeMap(t, rec)
			if payload["ok"] != false || payload["error"] != "Not found" {
				t.Fatalf("unexpected 404 payload: %+v", payload)
			}
		})
	}

	// 2. Enable debug mode -> unauthenticated and operator callers STILL receive 404 (never 401/403/405).
	h.server.deps.Config.DebugEnabled = true
	h.server.deps.DebugEnabled = true

	for _, tc := range []struct {
		name    string
		method  string
		cookie  *http.Cookie
		headers map[string]string
	}{
		{name: "unauth_get_on", method: http.MethodGet},
		{name: "unauth_post_on", method: http.MethodPost},
		{name: "unauth_put_on", method: http.MethodPut},
		{name: "operator_get_on", method: http.MethodGet, cookie: opCookie},
		{name: "operator_post_on", method: http.MethodPost, cookie: opCookie, headers: map[string]string{auth.CSRFHeaderName: opCSRF}},
		{name: "operator_delete_on", method: http.MethodDelete, cookie: opCookie, headers: map[string]string{auth.CSRFHeaderName: opCSRF}},
	} {
		t.Run("enabled_non_admin_"+tc.name, func(t *testing.T) {
			rec := h.doJSON(t, tc.method, "/api/v2/debug", nil, tc.cookie, tc.headers)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("non-admin %s /api/v2/debug with SYNAPSE_DEBUG=1 = %d %s, want 404", tc.method, rec.Code, rec.Body.String())
			}
		})
	}

	// 3. Authorized admin: non-GET/POST methods return 405 with Allow: GET, POST.
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := h.doJSON(t, method, "/api/v2/debug", nil, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("admin %s /api/v2/debug = %d %s, want 405", method, rec.Code, rec.Body.String())
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, POST" {
			t.Fatalf("Allow header = %q, want %q", allow, "GET, POST")
		}
	}

	// 4. Authorized admin POST enforces Origin and CSRF before body parsing.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"}, adminCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"}, adminCookie, map[string]string{auth.CSRFHeaderName: "wrong"}); rec.Code != http.StatusForbidden {
		t.Fatalf("POST with invalid CSRF = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"}, adminCookie, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
		"Origin":            "https://evil.example.invalid",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("POST with cross-origin Origin = %d, want 403", rec.Code)
	}

	// 5. Strict JSON decoding (DisallowUnknownFields) & action validation -> 400.
	for _, badBody := range []any{
		"{malformed",
		map[string]any{"action": "self_test", "unknown_field": true},
		map[string]any{"action": "toggle_debug"},
		map[string]any{},
		`{"action":"self_test"}{"trailing":1}`,
	} {
		rec := h.doJSON(t, http.MethodPost, "/api/v2/debug", badBody, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST bad body %v = %d %s, want 400", badBody, rec.Code, rec.Body.String())
		}
	}
}

func TestDebugGetSnapshotAndSelfTestR19RedactionAndAuditIntegrity(t *testing.T) {
	ctx := context.Background()
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, _, _ := bootstrapAdminAndOperator(t, h)

	dataDir := h.store.DataDir()
	dbPath := h.store.DBPath()
	setupPath := h.auth.SetupTokenPath()

	jq, err := jobs.New(h.store, jobs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	projSvc, err := projects.NewService(h.store, h.audit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projSvc.Create(ctx, "user:admin", projects.CreateInput{ID: "fleet-alpha", Name: "Fleet Alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpsertNode(ctx, store.NodeRecord{
		NodeID:     "muscle-01",
		Tier:       "TIER_2_WORKSPACE_JAIL",
		RemoteAddr: "198.51.100.42:54321",
		Online:     true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpsertModuleState(ctx, store.ModuleStateRecord{
		Name:         "echo",
		Enabled:      true,
		Status:       modules.StatusHealthy,
		Version:      "0.1.0",
		CircuitState: "closed",
		Endpoint:     filepath.Join(dataDir, "sockets", "echo.sock"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := jq.Enqueue(ctx, jobs.EnqueueInput{Queue: "default", Kind: "noop", Payload: map[string]string{"k": "v"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ob.Publish(ctx, events.PublishInput{
		Topic:          "health.check.up",
		IdempotencyKey: "dbg-evt-1",
		Payload:        map[string]any{"monitor_id": "m1"},
	}); err != nil {
		t.Fatal(err)
	}

	const internalTok = "syn_internal_debug_token_32chars_minimum_secret"
	fakeGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes" || r.Header.Get(projects.InternalTokenHeader) != internalTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"nodes": []map[string]any{
				{"node_id": "muscle-01", "remote_addr": "198.51.100.42:54321", "online": true},
				{"node_id": "muscle-02", "remote_addr": "[2001:db8::99]:41111", "online": true},
				{"node_id": "muscle-03", "remote_addr": "203.0.113.9:40000", "online": false},
			},
		})
	}))
	defer fakeGW.Close()

	// Seed an audit entry containing every sensitive R19 pattern (host paths, URLs, IPv4, IPv6, tokens, secrets).
	_, err = h.audit.Append(ctx, audit.EntryInput{
		Actor:  "system",
		Action: "runtime.boot_notice",
		Target: dbPath,
		Status: "ok",
		Summary: "Loaded " + dataDir + " and " + setupPath + " /var/lib/synapse/projects C:\\Users\\op\\secret /ho" + "me/op/.synapse-internal.token " +
			fakeGW.URL + " from 198.51.100.42 and [2001:db8::99]:8443 syn_setup_leaked999 password=topsecretvalue",
	})
	if err != nil {
		t.Fatal(err)
	}

	prober := NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{
		BaseURL: fakeGW.URL,
		TokenGetter: func() (string, error) {
			return internalTok, nil
		},
	})
	h.server.deps.Jobs = jq
	h.server.deps.Events = ob
	h.server.deps.Projects = projSvc
	h.server.deps.Config = ServerConfig{
		DataDir:      dataDir,
		DebugEnabled: true,
		GatewayDebug: prober,
	}

	forbiddenSubstrings := []string{
		dataDir,
		filepath.ToSlash(dataDir),
		dbPath,
		filepath.ToSlash(dbPath),
		setupPath,
		filepath.ToSlash(setupPath),
		fakeGW.URL,
		internalTok,
		".synapse-internal.token",
		".synapse-setup.token",
		"198.51.100.42",
		"203.0.113.9",
		"2001:db8::99",
		"/var/lib/synapse",
		`C:\Users`,
		"/ho" + "me/op",
		"syn_setup_leaked999",
		"topsecretvalue",
	}

	// 1. GET /api/v2/debug
	getRec := h.doJSON(t, http.MethodGet, "/api/v2/debug", nil, adminCookie, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/debug = %d %s, want 200", getRec.Code, getRec.Body.String())
	}
	getRaw := getRec.Body.String()
	for _, forbidden := range forbiddenSubstrings {
		if forbidden != "" && strings.Contains(getRaw, forbidden) {
			t.Fatalf("R19 REDACTION VIOLATION in GET /api/v2/debug: found %q in %s", forbidden, getRaw)
		}
	}

	var snap struct {
		OK          bool                  `json:"ok"`
		Mode        string                `json:"mode"`
		Version     string                `json:"version"`
		Timestamp   string                `json:"timestamp"`
		UptimeSec   int64                 `json:"uptime_sec"`
		Runtime     DebugRuntimeView      `json:"runtime"`
		Core        DebugCoreView         `json:"core"`
		Gateway     GatewayDebugStatus    `json:"gateway"`
		RecentAudit []DebugAuditEntryView `json:"recent_audit"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode GET /api/v2/debug: %v", err)
	}
	if !snap.OK || snap.Mode != "stage3" || snap.Version == "" || snap.Runtime.GoVersion == "" || snap.Runtime.Goroutines < 1 {
		t.Fatalf("unexpected snapshot header/runtime: %+v", snap)
	}
	if !snap.Core.DebugEnabled || snap.Core.SchemaVersion < 8 || snap.Core.ProjectsTotal < 1 ||
		snap.Core.NodesTotal != 1 || snap.Core.NodesOnline != 1 || snap.Core.ModulesTotal != 1 ||
		snap.Core.ModulesRunning != 1 || snap.Core.JobsQueued != 1 || snap.Core.OutboxEventsTotal != 1 ||
		!snap.Core.AuditValid || snap.Core.AuditEntriesTotal < 2 {
		t.Fatalf("unexpected core counters: %+v", snap.Core)
	}
	if !snap.Gateway.Configured || !snap.Gateway.Reachable || snap.Gateway.ConnectedNodes != 2 || snap.Gateway.ErrorClass != "" {
		t.Fatalf("unexpected gateway status: %+v", snap.Gateway)
	}
	if len(snap.RecentAudit) == 0 || len(snap.RecentAudit) > 15 || snap.RecentAudit[0].ID < 1 || snap.RecentAudit[0].TS == "" {
		t.Fatalf("unexpected recent_audit slice: %+v", snap.RecentAudit)
	}

	// 2. POST /api/v2/debug {"action":"self_test"} — all 5 checks PASS!
	postRec := h.doJSON(t, http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"}, adminCookie, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
	})
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v2/debug self_test = %d %s, want 200", postRec.Code, postRec.Body.String())
	}
	postRaw := postRec.Body.String()
	for _, forbidden := range forbiddenSubstrings {
		if forbidden != "" && strings.Contains(postRaw, forbidden) {
			t.Fatalf("R19 REDACTION VIOLATION in POST /api/v2/debug: found %q in %s", forbidden, postRaw)
		}
	}

	var stResp struct {
		OK        bool                 `json:"ok"`
		Mode      string               `json:"mode"`
		Version   string               `json:"version"`
		Timestamp string               `json:"timestamp"`
		AllPassed bool                 `json:"all_passed"`
		Checks    []DebugSelfTestCheck `json:"checks"`
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &stResp); err != nil {
		t.Fatalf("decode self_test response: %v", err)
	}
	if !stResp.OK || stResp.Mode != "stage3" || !stResp.AllPassed || len(stResp.Checks) != 5 {
		t.Fatalf("expected all_passed=true and 5 checks, got %+v", stResp)
	}
	wantIDs := []string{"sqlite_store", "audit_chain", "module_supervisor", "outbox_and_jobs", "gateway_control"}
	for idx, wantID := range wantIDs {
		if stResp.Checks[idx].ID != wantID || stResp.Checks[idx].Status != "PASS" {
			t.Fatalf("check[%d] = %+v, want id=%s status=PASS", idx, stResp.Checks[idx], wantID)
		}
	}

	// Verify hash-chained debug.self_test audit entry was recorded cleanly.
	verRep, err := h.audit.Verify(ctx)
	if err != nil || !verRep.Valid {
		t.Fatalf("audit chain invalid after self_test: rep=%+v err=%v", verRep, err)
	}
	latestAud, err := h.audit.List(ctx, 1)
	if err != nil || len(latestAud) != 1 || latestAud[0].Action != "debug.self_test" ||
		latestAud[0].Actor != "user:admin" || latestAud[0].Target != "core" || latestAud[0].Status != "ok" {
		t.Fatalf("unexpected debug.self_test audit entry: %+v err=%v", latestAud, err)
	}

	// 3. POST /api/v2/debug {"action":"run_self_test"} with WARN conditions (circuit_open module, dead-letter delivery, unconfigured gateway).
	if err := h.store.UpsertModuleState(ctx, store.ModuleStateRecord{
		Name:         "broken-mod",
		Enabled:      true,
		Status:       modules.StatusCircuitOpen,
		CircuitState: "open",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.WriterDB().ExecContext(ctx,
		`INSERT INTO event_deliveries (event_id, consumer, status, attempts, max_attempts, next_attempt_at, updated_at)
		 VALUES (1, 'module:test', 'dead_letter', 5, 5, '2026-12-18T00:00:00Z', '2026-12-18T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	h.server.deps.Config.GatewayDebug = nil
	h.server.deps.GatewayDebug = nil

	warnRec := h.doJSON(t, http.MethodPost, "/api/v2/debug", map[string]string{"action": "run_self_test"}, adminCookie, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
	})
	if warnRec.Code != http.StatusOK {
		t.Fatalf("POST run_self_test = %d %s", warnRec.Code, warnRec.Body.String())
	}
	if err := json.Unmarshal(warnRec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if !stResp.AllPassed || stResp.Checks[2].Status != "WARN" || stResp.Checks[3].Status != "WARN" || stResp.Checks[4].Status != "WARN" {
		t.Fatalf("expected WARN on checks 2..4 and all_passed=true for standalone mode, got %+v", stResp)
	}
	latestWarn, _ := h.audit.List(ctx, 1)
	if len(latestWarn) != 1 || latestWarn[0].Status != "warn" {
		t.Fatalf("expected warn status on debug.self_test audit record, got %+v", latestWarn)
	}

	// 4. Tamper with an audit row -> audit_chain check must return FAIL and all_passed=false.
	if _, err := h.store.WriterDB().ExecContext(ctx, `UPDATE audit_logs SET summary = 'tampered' WHERE seq = 1`); err != nil {
		t.Fatal(err)
	}
	failRec := h.doJSON(t, http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"}, adminCookie, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
	})
	if failRec.Code != http.StatusOK {
		t.Fatalf("POST self_test on tampered audit = %d %s", failRec.Code, failRec.Body.String())
	}
	if err := json.Unmarshal(failRec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if stResp.AllPassed || stResp.Checks[1].Status != "FAIL" {
		t.Fatalf("expected audit_chain FAIL and all_passed=false, got %+v", stResp)
	}

	// 5. Nil-safe runNonDestructiveSelfTest fallback when Store/Audit are nil or gateway is offline.
	nilSrv := &Server{deps: Dependencies{Config: ServerConfig{
		DebugEnabled: true,
		GatewayDebug: NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{BaseURL: "http://127.0.0.1:8082"}),
	}}}
	nilChecks := nilSrv.runNonDestructiveSelfTest(ctx)
	if len(nilChecks) != 5 || nilChecks[0].Status != "FAIL" || nilChecks[1].Status != "FAIL" || nilChecks[4].Status != "WARN" {
		t.Fatalf("unexpected nil-store self_test checks: %+v", nilChecks)
	}
}

func TestHTTPGatewayDebugProberErrorClassesAndBounds(t *testing.T) {
	const tok = "syn_internal_prober_test_token_32chars_ok"

	// Unconfigured variants
	for _, rawURL := range []string{"", "   ", "off", "none", "ftp://127.0.0.1:8082", "http://user:pass@127.0.0.1:8082"} {
		p := NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{
			BaseURL:     rawURL,
			TokenGetter: func() (string, error) { return tok, nil },
		})
		st := p.ProbeDebug(context.Background())
		if st.Configured || st.Reachable || st.ErrorClass != "unconfigured" {
			t.Fatalf("URL %q -> %+v, want unconfigured", rawURL, st)
		}
	}

	// Token unavailable
	pNoTok := NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{
		BaseURL:     "http://127.0.0.1:8082",
		TokenGetter: func() (string, error) { return "", errors.New("missing /var/lib/synapse/.synapse-internal.token") },
	})
	if st := pNoTok.ProbeDebug(context.Background()); !st.Configured || st.Reachable || st.ErrorClass != "token_unavailable" {
		t.Fatalf("missing token -> %+v, want token_unavailable", st)
	}

	// Unauthorized, redirect/HTTP error, decode error, oversized (>256 KiB), and timeout
	mode := "401"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		case "302":
			w.Header().Set("Location", "http://127.0.0.1:9999/leak")
			w.WriteHeader(http.StatusFound)
		case "bad_json":
			_, _ = w.Write([]byte("{not-json"))
		case "missing_nodes":
			_, _ = w.Write([]byte(`{"unexpected":true}`))
		case "oversized":
			_, _ = w.Write([]byte(`{"nodes":[],"pad":"` + strings.Repeat("X", (256<<10)+64) + `"}`))
		case "slow":
			time.Sleep(120 * time.Millisecond)
			_, _ = w.Write([]byte(`{"nodes":[]}`))
		}
	}))

	prober := NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{
		BaseURL:     srv.URL,
		TokenGetter: func() (string, error) { return tok, nil },
		HTTPClient:  &http.Client{Timeout: 40 * time.Millisecond},
	})

	cases := []struct {
		mode string
		want string
	}{
		{"401", "unauthorized"},
		{"302", "http_error"},
		{"bad_json", "decode_error"},
		{"missing_nodes", "decode_error"},
		{"oversized", "decode_error"},
		{"slow", "timeout"},
	}
	for _, tc := range cases {
		mode = tc.mode
		st := prober.ProbeDebug(context.Background())
		raw, _ := json.Marshal(st)
		if st.Reachable || st.ErrorClass != tc.want || strings.Contains(string(raw), srv.URL) || strings.Contains(string(raw), tok) {
			t.Fatalf("mode=%s -> %+v (%s), want error_class=%s", tc.mode, st, string(raw), tc.want)
		}
	}

	// Unreachable after server close
	srv.Close()
	if st := prober.ProbeDebug(context.Background()); st.Reachable || st.ErrorClass != "unreachable" {
		t.Fatalf("closed server -> %+v, want unreachable", st)
	}
}
