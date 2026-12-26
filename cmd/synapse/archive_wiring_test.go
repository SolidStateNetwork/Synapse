package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/archive"
)

func TestModuleSubcommandDispatchesArchive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "archive", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"archive"`) {
		cancel()
		t.Fatalf("module archive did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module archive subcommand returned %v", err)
	}
	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "archive", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid archive module flag")
	}
}

func TestArchiveEchoOnlyDefaultKeepsOffline(t *testing.T) {
	defDir := t.TempDir()
	lcDef := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", defDir})
	defer lcDef.stop()

	setupTok, err := os.ReadFile(filepath.Join(defDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	lcDef.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)), "username": "admin", "password": "StrongAdminPassword!2026",
	})
	if code, modBody := lcDef.call(http.MethodGet, "/api/v2/modules", nil); code != http.StatusOK ||
		strings.Contains(modBody, `"name":"archive"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}
	if code, stBody := lcDef.call(http.MethodGet, "/api/v2/archive", nil); code != http.StatusOK ||
		!strings.Contains(stBody, `"module_available":false`) {
		t.Fatalf("default archive status = %d %s", code, stBody)
	}
	for _, path := range []string{
		"/api/v2/archive/policies", "/api/v2/archive/rollups",
		"/api/v2/archive/snapshots", "/api/v2/archive/reports",
	} {
		if code, body := lcDef.call(http.MethodGet, path, nil); code != http.StatusOK || !strings.Contains(body, ":[]") {
			t.Fatalf("offline GET %s = %d %s, want 200 with []", path, code, body)
		}
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/archive/rollups/compact", map[string]any{
		"project_id": "proj-1", "metric_kind": "cpu_pct", "window_kind": "hourly",
		"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z",
		"samples": []map[string]any{{"value": 42}},
	}); code != http.StatusServiceUnavailable || !strings.Contains(body, "archive module unavailable") {
		t.Fatalf("offline POST compact = %d %s, want 503", code, body)
	}
}

func loginBinaryClient(t *testing.T, baseURL, username, password string) func(method, path string, payload any, headers map[string]string) (*http.Response, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := http.Post(baseURL+"/api/v2/auth/login", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			cookie = c
		}
	}
	if resp.StatusCode != http.StatusOK || cookie == nil || body.CSRFToken == "" {
		t.Fatalf("login %s failed: status=%d", username, resp.StatusCode)
	}
	return func(method, path string, payload any, headers map[string]string) (*http.Response, string) {
		t.Helper()
		var rdr io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, baseURL+path, rdr)
		req.AddCookie(cookie)
		if method != http.MethodGet {
			req.Header.Set(auth.CSRFHeaderName, body.CSRFToken)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		return res, string(b)
	}
}

func TestArchiveCompiledBinaryEndToEndSmoke(t *testing.T) {
	smokeSecret := strings.Join([]string{"syn", "smoke", "archive", "secret", "7a6b5c4d3e"}, "_")
	mcpTok := strings.Join([]string{"syn", "mcp", "smoke", "test", "token"}, "_")

	binName := "synapse"
	if runtime.GOOS == "windows" {
		binName = "synapse.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 go build failed: %v\n%s", err, string(out))
	}

	dataDir := t.TempDir()
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()
	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,archive")
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &binOut, &binErr, 2*time.Second
	if err := cmd.Start(); err != nil {
		t.Fatalf("start built synapse binary: %v", err)
	}
	cmdDone := false
	defer func() {
		if !cmdDone {
			procCancel()
			_ = cmd.Wait()
		}
	}()

	addrRx := regexp.MustCompile(`listening on http://(127\.0\.0\.1:\d+)`)
	var baseURL string
	for i := 0; i < 400; i++ {
		if m := addrRx.FindStringSubmatch(binErr.String()); len(m) == 2 {
			baseURL = "http://" + m[1]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if baseURL == "" {
		t.Fatalf("built synapse binary did not start in time; stderr=%s", binErr.String())
	}

	callAPI := setupBinaryAdminClient(t, dataDir, baseURL)
	var httpBodies []string
	callTracked := func(method, path string, payload any) (int, string) {
		c, b := callAPI(method, path, payload)
		httpBodies = append(httpBodies, b)
		return c, b
	}

	ready := false
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil); code == http.StatusOK &&
			strings.Contains(modBody, `"name":"archive"`) && strings.Contains(modBody, `"name":"echo"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 2 {
			ready = true
			break
		}
	}
	if !ready {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo and archive healthy, got %s", modBody)
	}

	// Create operator user and login.
	if c, b := callTracked(http.MethodPost, "/api/v2/auth/users", map[string]string{
		"username": "ops", "password": "StrongOperatorPassword!2026", "role": auth.RoleOperator,
	}); c != http.StatusCreated && c != http.StatusOK {
		t.Fatalf("create operator user = %d %s", c, b)
	}
	callOp := loginBinaryClient(t, baseURL, "ops", "StrongOperatorPassword!2026")

	// 1. Policy create (201) and hourly/daily rollup compaction (201).
	if c, b := callTracked(http.MethodPost, "/api/v2/archive/policies", map[string]any{
		"id": "pol-smoke", "project_id": "proj-1", "node_id": "local-node",
		"name": "Smoke Policy", "metric_kind": "cpu_pct", "window_kind": "hourly",
		"retention_days": 30, "enabled": true,
	}); c != http.StatusCreated {
		t.Fatalf("create policy = %d %s", c, b)
	}
	for _, tc := range []struct {
		id, win, end string
	}{
		{"rl-hour", "hourly", "2026-12-26T01:00:00Z"},
		{"rl-day", "daily", "2026-12-27T00:00:00Z"},
	} {
		if c, b := callTracked(http.MethodPost, "/api/v2/archive/rollups/compact", map[string]any{
			"id": tc.id, "project_id": "proj-1", "node_id": "local-node", "policy_id": "pol-smoke",
			"metric_kind": "cpu_pct", "window_kind": tc.win,
			"bucket_start": "2026-12-26T00:00:00Z", "bucket_end": tc.end,
			"samples": []map[string]any{{"value": 15.0}, {"value": 45.0}, {"value": 85.0}},
		}); c != http.StatusCreated {
			t.Fatalf("compact rollup %s = %d %s", tc.id, c, b)
		}
	}

	// 2. Seal snapshot from the first clean archive audit entry (after auth.* IP entries), verify 0600 file on disk, raw export without mode:shadow.
	audCode, audBody := callAPI(http.MethodGet, "/api/v2/audit", nil)
	if audCode != http.StatusOK {
		t.Fatalf("GET /api/v2/audit = %d %s", audCode, audBody)
	}
	var audResp struct {
		Entries []struct {
			Seq    int64  `json:"seq"`
			Action string `json:"action"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(audBody), &audResp); err != nil {
		t.Fatalf("decode /api/v2/audit: %v", err)
	}
	var cleanFromSeq int64
	for _, e := range audResp.Entries {
		if e.Action == "archive.policy.created" {
			cleanFromSeq = e.Seq
			break
		}
	}
	if cleanFromSeq == 0 {
		t.Fatalf("missing archive.policy.created audit entry: %s", audBody)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/archive/snapshots/seal", map[string]any{
		"snapshot_id": "snap-smoke-1", "project_id": "proj-1", "policy_id": "pol-smoke", "from_seq": cleanFromSeq,
	}); c != http.StatusCreated {
		t.Fatalf("seal snapshot = %d %s", c, b)
	}
	snapPath := filepath.Join(dataDir, "archive", "default", "snap-smoke-1.AuditSnapshot.json")
	if info, serr := os.Stat(snapPath); serr != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("expected 0600 snapshot at %s, stat=%v err=%v", snapPath, info, serr)
	}
	callAdminResp := loginBinaryClient(t, baseURL, "admin", "StrongAdminPassword!2026")
	expResp, expBody := callAdminResp(http.MethodGet, "/api/v2/archive/snapshots/snap-smoke-1/export", nil, nil)
	httpBodies = append(httpBodies, expBody)
	if expResp.StatusCode != http.StatusOK || expResp.Header.Get("Cache-Control") != "no-store" || strings.Contains(expBody, `"mode":"shadow"`) {
		t.Fatalf("export snapshot = %d cc=%q body=%s", expResp.StatusCode, expResp.Header.Get("Cache-Control"), expBody)
	}
	var exported archivesvc.SealedAuditSnapshot
	if err := json.Unmarshal([]byte(expBody), &exported); err != nil {
		t.Fatalf("decode exported snapshot: %v", err)
	}

	// 3. Verify stored snapshot -> 200 valid:true; tampered signature -> 422 (NEVER 401).
	if c, b := callTracked(http.MethodPost, "/api/v2/archive/snapshots/snap-smoke-1/verify", map[string]any{}); c != http.StatusOK || !strings.Contains(b, `"valid":true`) {
		t.Fatalf("verify stored snapshot = %d %s", c, b)
	}
	tampered := exported
	tampered.SignatureHMACSHA256 = strings.Repeat("0", 64)
	if c, b := callTracked(http.MethodPost, "/api/v2/archive/snapshots/snap-smoke-1/verify", map[string]any{"snapshot": tampered}); c != http.StatusUnprocessableEntity ||
		!strings.Contains(b, `"valid":false`) || !strings.Contains(b, `"signature_valid":false`) {
		t.Fatalf("verify tampered snapshot = %d %s, want 422", c, b)
	}

	// 4. Generate compliance report with synthetic secret -> scrubbed; export JSON and Markdown.
	if c, b := callTracked(http.MethodPost, "/api/v2/archive/reports/generate", map[string]any{
		"report_id": "rep-smoke-1", "project_id": "proj-1", "policy_id": "pol-smoke",
		"period_label": "2026-Q4", "notes": "smoke note " + smokeSecret,
	}); c != http.StatusCreated || !strings.Contains(b, "[REDACTED_SECRET]") {
		t.Fatalf("generate report = %d %s", c, b)
	}
	repJSONResp, repJSONBody := callOp(http.MethodGet, "/api/v2/archive/reports/rep-smoke-1/export", nil, nil)
	httpBodies = append(httpBodies, repJSONBody)
	if repJSONResp.StatusCode != http.StatusOK || repJSONResp.Header.Get("Cache-Control") != "no-store" || strings.Contains(repJSONBody, `"mode":"shadow"`) {
		t.Fatalf("export report json = %d cc=%q %s", repJSONResp.StatusCode, repJSONResp.Header.Get("Cache-Control"), repJSONBody)
	}
	repMDResp, repMDBody := callOp(http.MethodGet, "/api/v2/archive/reports/rep-smoke-1/export?format=markdown", nil, nil)
	httpBodies = append(httpBodies, repMDBody)
	if repMDResp.StatusCode != http.StatusOK || repMDResp.Header.Get("Cache-Control") != "no-store" ||
		repMDResp.Header.Get("Content-Type") != "text/markdown; charset=utf-8" ||
		!strings.HasPrefix(repMDResp.Header.Get("Content-Disposition"), "attachment;") ||
		repMDResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("export report markdown = %d headers=%v body=%s", repMDResp.StatusCode, repMDResp.Header, repMDBody)
	}

	// 5. Operator RBAC (GET 200, POST 403) and MCP Bearer rejection (401).
	if res, b := callOp(http.MethodGet, "/api/v2/archive", nil, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("operator GET /api/v2/archive = %d %s, want 200", res.StatusCode, b)
	}
	if res, b := callOp(http.MethodPost, "/api/v2/archive/policies", map[string]any{
		"id": "pol-op-deny", "project_id": "proj-1", "name": "Denied",
		"metric_kind": "cpu_pct", "window_kind": "hourly", "retention_days": 7, "enabled": true,
	}, nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/archive/policies = %d %s, want 403", res.StatusCode, b)
	}
	if res, b := callOp(http.MethodGet, "/api/v2/archive", nil, map[string]string{"Authorization": "Bearer " + mcpTok}); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bearer GET /api/v2/archive = %d %s, want 401", res.StatusCode, b)
	}

	// 6. Clean SIGINT shutdown (< 5s), --verify-audit valid:true, zero leaks.
	cmdDone = true
	if runtime.GOOS == "windows" {
		procCancel()
		_ = cmd.Wait()
	} else {
		_ = cmd.Process.Signal(os.Interrupt)
		waitDone := make(chan error, 1)
		go func() { waitDone <- cmd.Wait() }()
		select {
		case err := <-waitDone:
			if err != nil {
				t.Fatalf("built binary clean shutdown failed: %v (stderr=%s)", err, binErr.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("built binary did not exit within 5s after SIGINT")
		}
	}
	verOut, err := exec.Command(binPath, "--verify-audit", "--data-dir", dataDir).CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), `"valid":true`) {
		t.Fatalf("--verify-audit failed: err=%v out=%s", err, string(verOut))
	}

	forbidden := []string{smokeSecret}
	for _, hb := range httpBodies {
		for _, s := range forbidden {
			if strings.Contains(hb, s) {
				t.Fatalf("HTTP response leaked synthetic secret (%q)", s)
			}
		}
	}
	for _, s := range forbidden {
		if strings.Contains(string(verOut), s) {
			t.Fatalf("--verify-audit leaked synthetic secret (%q)", s)
		}
	}
	for _, fname := range []string{"synapse.db", "synapse.db-wal"} {
		raw, rerr := os.ReadFile(filepath.Join(dataDir, fname))
		if rerr != nil {
			continue
		}
		for _, s := range forbidden {
			if bytes.Contains(raw, []byte(s)) {
				t.Fatalf("%s leaked synthetic secret (%q)", fname, s)
			}
		}
	}
}

func TestArchiveInitHelpersAndOutboxConsumer(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sup, err := modules.NewSupervisor(modules.Config{DataDir: dataDir, HealthInterval: time.Second}, st, v, aud)
	if err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{archive.ModuleName: true}
	cfg := domainServicesConfig{rawEnabled: "echo,archive", dataDir: dataDir, sup: sup, store: st, vault: v, audit: aud, outbox: ob}
	if _, err := initArchiveService(domainServicesConfig{}, enabled); err == nil {
		t.Fatal("expected initArchiveService error on empty config")
	}
	if _, err := initDomainServicesWithGateway(ctx, domainServicesConfig{rawEnabled: "archive", dataDir: dataDir}); err == nil {
		t.Fatal("expected initDomainServicesWithGateway error on missing deps")
	}
	archSvc, err := initArchiveService(cfg, enabled)
	if err != nil || archSvc == nil {
		t.Fatalf("initArchiveService failed: %v", err)
	}
	if err := registerDomainOutboxConsumers(ctx, cfg, enabled, nil, nil, nil, nil, nil, archSvc); err != nil {
		t.Fatalf("registerDomainOutboxConsumers archive failed: %v", err)
	}
	if err := registerDomainOutboxConsumers(ctx, cfg, enabled, nil, nil, nil, nil, nil, archSvc); err != nil {
		t.Fatalf("idempotent registerDomainOutboxConsumers archive failed: %v", err)
	}
}
