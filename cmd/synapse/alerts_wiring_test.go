package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestModuleSubcommandDispatchesAlerts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"module", "alerts", "--listen", "127.0.0.1:0"}, &out, &errBuf)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"alerts"`) {
		cancel()
		t.Fatalf("module alerts did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module alerts subcommand returned %v", err)
	}

	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "alerts", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid alerts module flag")
	}

	// Verify closed-store alerts consumer registration branch returns clean error.
	closedSt, err := store.OpenDataDir(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	aud, _ := audit.New(closedSt)
	ob, _ := events.New(closedSt, events.Config{})
	_ = closedSt.Close()
	if _, err := initDomainServices(context.Background(), "alerts", nil, closedSt, aud, ob); err == nil {
		t.Fatal("expected error registering alerts consumer on closed store")
	}
}

func resetAlertsTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{vault.MasterKeyEnvVar, ListenAddrEnvVar, EnabledModulesEnvVar, projects.CoreGatewayURLEnvVar, projects.InternalTokenEnvVar} {
		t.Setenv(k, "")
	}
}

func TestAlertsEchoOnlyDefaultAndOfflineCRUD(t *testing.T) {
	resetAlertsTestEnv(t)
	dataDir := t.TempDir()
	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir})
	defer lc.stop()

	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	lc.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)), "username": "admin", "password": "StrongAdminPassword!2026",
	})

	// 1. Default --modules remains strictly echo; alerts is NOT registered or started.
	code, modBody := lc.call(http.MethodGet, "/api/v2/modules", nil)
	if code != http.StatusOK || strings.Contains(modBody, `"name":"alerts"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}

	// 2. P3c read-only GET /api/v2/alerts and 405 POST /api/v2/alerts remain 100% intact.
	if code, body := lc.call(http.MethodGet, "/api/v2/alerts", nil); code != http.StatusOK || !strings.Contains(body, `"mode":"read-only"`) {
		t.Fatalf("GET /api/v2/alerts broken: %d %s", code, body)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/alerts", map[string]any{"action": "test"}); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v2/alerts expected 405, got %d %s", code, body)
	}

	// 3. GET /api/v2/alerts/rules returns 200 with module_available:false; offline SQLite rule CRUD works, while POST /briefings fails closed with 503.
	code, rulesBody := lc.call(http.MethodGet, "/api/v2/alerts/rules", nil)
	if code != http.StatusOK || !strings.Contains(rulesBody, `"mode":"shadow"`) || !strings.Contains(rulesBody, `"module_available":false`) || !strings.Contains(rulesBody, `"rules":[]`) {
		t.Fatalf("GET /api/v2/alerts/rules default boot = %d %s", code, rulesBody)
	}
	code, createBody := lc.call(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "offline-rule", "name": "Offline Rule", "enabled": true,
		"event_types": []string{"health.check.down"}, "channels": []string{"webhook"},
	})
	if code != http.StatusCreated || !strings.Contains(createBody, `"offline-rule"`) {
		t.Fatalf("offline rule create expected 201, got %d %s", code, createBody)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/alerts/briefings", map[string]any{"window_hours": 24}); code != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/v2/alerts/briefings without alerts module = %d %s, want 503", code, body)
	}
}

func TestAlertsOptInLiveCoreAndBuiltBinaryEndToEndSmoke(t *testing.T) {
	resetAlertsTestEnv(t)
	// Phase 1: In-process liveCore (--modules echo,health,alerts) spawning real child module processes.
	dataDir := t.TempDir()
	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,health,alerts"})
	lcStopped := false
	defer func() {
		if !lcStopped {
			lc.stop()
		}
	}()
	runAlertsLiveSmokeFlow(t, dataDir, lc.baseURL, false)
	lcStopped = true
	lc.stop()

	var audOut, audErr bytes.Buffer
	if err := run(context.Background(), []string{"--verify-audit", "--data-dir", dataDir}, &audOut, &audErr); err != nil {
		t.Fatalf("--verify-audit failed after live smoke: %v (%s)", err, audOut.String())
	}
	if !strings.Contains(audOut.String(), `"valid":true`) {
		t.Fatalf("expected valid:true in --verify-audit output: %s", audOut.String())
	}

	// Phase 2: Built standalone `synapse` binary smoke test as an external OS process.
	binName := "synapse"
	if runtime.GOOS == "windows" {
		binName = "synapse.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/synapse failed: %v\n%s", err, string(out))
	}

	binDataDir := t.TempDir()
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()

	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath,
		"--listen", "127.0.0.1:0",
		"--data-dir", binDataDir,
		"--modules", "echo,health,alerts",
	)
	cmd.Stdout = &binOut
	cmd.Stderr = &binErr
	cmd.WaitDelay = 2 * time.Second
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
	var binBaseURL string
	for i := 0; i < 400; i++ {
		if m := addrRx.FindStringSubmatch(binErr.String()); len(m) == 2 {
			binBaseURL = "http://" + m[1]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if binBaseURL == "" {
		t.Fatalf("built synapse binary did not start in time; stderr=%s", binErr.String())
	}

	runAlertsLiveSmokeFlow(t, binDataDir, binBaseURL, runtime.GOOS == "windows")

	// Signal graceful shutdown (on Windows, child modules were stopped via API before terminating the console parent).
	if runtime.GOOS == "windows" {
		cmdDone = true
		procCancel()
		_ = cmd.Wait()
	} else {
		_ = cmd.Process.Signal(os.Interrupt)
		waitDone := make(chan error, 1)
		go func() { waitDone <- cmd.Wait() }()
		select {
		case err := <-waitDone:
			cmdDone = true
			if err != nil {
				t.Fatalf("built binary clean shutdown failed: %v (stderr=%s)", err, binErr.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("built binary did not exit within 5s after SIGINT")
		}
	}
}

func runAlertsLiveSmokeFlow(t *testing.T, dataDir, baseURL string, stopModulesBeforeReturn bool) {
	t.Helper()

	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	setupRaw, _ := json.Marshal(map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})
	setupResp, err := http.Post(baseURL+"/api/v2/auth/setup", "application/json", bytes.NewReader(setupRaw))
	if err != nil {
		t.Fatalf("POST /api/v2/auth/setup: %v", err)
	}
	var setupBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.NewDecoder(setupResp.Body).Decode(&setupBody)
	_ = setupResp.Body.Close()

	var cookie *http.Cookie
	for _, c := range setupResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			cookie = c
		}
	}
	if setupResp.StatusCode != http.StatusOK || cookie == nil || setupBody.CSRFToken == "" {
		t.Fatalf("setup failed: status=%d", setupResp.StatusCode)
	}

	callAPI := func(method, path string, payload any) (int, string) {
		t.Helper()
		var reader io.Reader
		if payload != nil {
			raw, _ := json.Marshal(payload)
			reader = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, baseURL+path, reader)
		req.AddCookie(cookie)
		if method != http.MethodGet {
			req.Header.Set(auth.CSRFHeaderName, setupBody.CSRFToken)
			req.Header.Set("Content-Type", "application/json")
		}
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("%s %s: %v", method, path, doErr)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Wait until echo, health, and alerts child modules report healthy.
	deadline := time.Now().Add(5 * time.Second)
	modulesHealthy := false
	for time.Now().Before(deadline) {
		code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		if code == http.StatusOK &&
			strings.Contains(modBody, `"name":"echo"`) &&
			strings.Contains(modBody, `"name":"health"`) &&
			strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 3 {
			modulesHealthy = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !modulesHealthy {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, health, and alerts healthy, got %s", modBody)
	}

	// Link-local cloud metadata webhook URL is deterministically blocked by probeguard (400).
	if code, body := callAPI(http.MethodPut, "/api/v2/alerts/channels/webhook", map[string]any{
		"url":            "http://169.254.169.254/latest/meta-data",
		"signing_secret": "metadata-secret",
	}); code != http.StatusBadRequest || strings.Contains(body, "metadata-secret") {
		t.Fatalf("expected 400 on link-local webhook without secret leak, got %d %s", code, body)
	}

	// Start a real loopback webhook receiver verifying HMAC-SHA256 X-Synapse-Signature-256 deliveries from the alerts subprocess.
	const hookSecret = "whsec-smoke-super-secret-2026"
	var (
		hookMu       sync.Mutex
		hookCalls    int
		hookSigValid bool
	)
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(hookSecret))
		_, _ = mac.Write(bodyBytes)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		hookMu.Lock()
		hookCalls++
		if r.Header.Get("X-Synapse-Signature-256") == wantSig {
			hookSigValid = true
		}
		hookMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer webhookSrv.Close()

	hookURL := webhookSrv.URL + "/synapse-smoke"
	code, putBody := callAPI(http.MethodPut, "/api/v2/alerts/channels/webhook", map[string]any{
		"url":            hookURL,
		"signing_secret": hookSecret,
		"timeout_ms":     2000,
	})
	if code != http.StatusOK || !strings.Contains(putBody, `"configured":true`) ||
		strings.Contains(putBody, hookURL) || strings.Contains(putBody, hookSecret) {
		t.Fatalf("PUT channel webhook unexpected or leaked secret: %d %s", code, putBody)
	}
	code, chList := callAPI(http.MethodGet, "/api/v2/alerts/channels", nil)
	if code != http.StatusOK || strings.Contains(chList, hookURL) || strings.Contains(chList, hookSecret) {
		t.Fatalf("GET channels unexpected or leaked secret: %d %s", code, chList)
	}

	// Create + PATCH alert rule, and create + list + delete silence.
	code, ruleBody := callAPI(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id":          "health-down-rule",
		"name":        "Health Down Rule",
		"enabled":     true,
		"event_types": []string{"health.check.down", "health.check.recovered"},
		"severities":  []string{"critical", "info"},
		"channels":    []string{"webhook"},
	})
	if code != http.StatusCreated || !strings.Contains(ruleBody, `"health-down-rule"`) {
		t.Fatalf("POST /api/v2/alerts/rules = %d %s", code, ruleBody)
	}
	code, patchBody := callAPI(http.MethodPatch, "/api/v2/alerts/rules/health-down-rule", map[string]any{
		"name": "Health Down Rule Patched",
	})
	if code != http.StatusOK || !strings.Contains(patchBody, `"Health Down Rule Patched"`) || !strings.Contains(patchBody, `"enabled":true`) {
		t.Fatalf("PATCH /api/v2/alerts/rules/health-down-rule = %d %s", code, patchBody)
	}

	now := time.Now().UTC()
	code, silBody := callAPI(http.MethodPost, "/api/v2/alerts/silences", map[string]any{
		"id":        "maint-window-1",
		"reason":    "Planned maintenance",
		"matcher":   map[string]any{"node_id": "other-node"},
		"starts_at": now.Add(-5 * time.Minute).Format(time.RFC3339),
		"ends_at":   now.Add(30 * time.Minute).Format(time.RFC3339),
	})
	if code != http.StatusCreated || !strings.Contains(silBody, `"maint-window-1"`) {
		t.Fatalf("POST /api/v2/alerts/silences = %d %s", code, silBody)
	}
	if code, body := callAPI(http.MethodGet, "/api/v2/alerts/silences?active=true", nil); code != http.StatusOK || !strings.Contains(body, `"maint-window-1"`) {
		t.Fatalf("GET /api/v2/alerts/silences?active=true = %d %s", code, body)
	}
	if code, body := callAPI(http.MethodDelete, "/api/v2/alerts/silences/maint-window-1", nil); code != http.StatusOK || !strings.Contains(body, `"deleted":"maint-window-1"`) {
		t.Fatalf("DELETE /api/v2/alerts/silences/maint-window-1 = %d %s", code, body)
	}

	// Publish health.check.down into the durable SQLite outbox and wait for module:alerts consumer to open incident + record delivery.
	stLive, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatalf("open live store: %v", err)
	}
	defer stLive.Close()
	obLive, err := events.New(stLive, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := obLive.Publish(context.Background(), events.PublishInput{
		Topic:          "health.check.down",
		IdempotencyKey: "health:mon-core-api:down:1",
		Payload: map[string]any{
			"monitor_id": "mon-core-api",
			"severity":   "critical",
			"summary":    "Core API health check failed",
		},
		Consumers: []string{"module:alerts"},
	}); err != nil {
		t.Fatalf("publish health.check.down: %v", err)
	}

	var openIncID int64
	pollDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(pollDeadline) {
		code, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents?state=open&limit=10", nil)
		if code == http.StatusOK {
			var parsed struct {
				Incidents []struct {
					ID     int64  `json:"id"`
					RuleID string `json:"rule_id"`
					State  string `json:"state"`
				} `json:"incidents"`
			}
			_ = json.Unmarshal([]byte(incBody), &parsed)
			if len(parsed.Incidents) == 1 && parsed.Incidents[0].RuleID == "health-down-rule" {
				openIncID = parsed.Incidents[0].ID
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if openIncID <= 0 {
		_, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil)
		t.Fatalf("expected open incident from outbox health.check.down, got %s", incBody)
	}

	// Generate morning briefing via POST /api/v2/alerts/briefings while incident is open.
	code, brBody := callAPI(http.MethodPost, "/api/v2/alerts/briefings", map[string]any{"window_hours": 24})
	if code != http.StatusCreated || !strings.Contains(brBody, "Core API health check failed") || !strings.Contains(brBody, `"delivered":true`) ||
		strings.Contains(brBody, hookURL) || strings.Contains(brBody, hookSecret) {
		t.Fatalf("POST /api/v2/alerts/briefings = %d %s", code, brBody)
	}
	if code, body := callAPI(http.MethodGet, "/api/v2/alerts/briefings?limit=5", nil); code != http.StatusOK || !strings.Contains(body, "Core API health check failed") {
		t.Fatalf("GET /api/v2/alerts/briefings = %d %s", code, body)
	}

	// Acknowledge incident via POST /api/v2/alerts/incidents/<id>/ack.
	ackPath := "/api/v2/alerts/incidents/" + strconv.FormatInt(openIncID, 10) + "/ack"
	if code, ackBody := callAPI(http.MethodPost, ackPath, nil); code != http.StatusOK || !strings.Contains(ackBody, `"state":"acknowledged"`) {
		t.Fatalf("POST %s = %d %s", ackPath, code, ackBody)
	}

	// Publish health.check.recovered into outbox and wait for incident to resolve.
	if _, _, err := obLive.Publish(context.Background(), events.PublishInput{
		Topic:          "health.check.recovered",
		IdempotencyKey: "health:mon-core-api:recovered:2",
		Payload: map[string]any{
			"monitor_id": "mon-core-api",
			"resolved":   true,
			"summary":    "Core API health check recovered",
		},
		Consumers: []string{"module:alerts"},
	}); err != nil {
		t.Fatalf("publish health.check.recovered: %v", err)
	}

	resolved := false
	pollDeadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(pollDeadline) {
		code, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents?state=resolved&limit=10", nil)
		if code == http.StatusOK && strings.Contains(incBody, `"state":"resolved"`) {
			resolved = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !resolved {
		_, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil)
		t.Fatalf("expected incident resolved after health.check.recovered, got %s", incBody)
	}

	// Verify alert_deliveries recorded delivered webhook without leaking URL or signing_secret, and HMAC-SHA256 webhook actually fired.
	code, delBody := callAPI(http.MethodGet, "/api/v2/alerts/deliveries?limit=20", nil)
	if code != http.StatusOK || !strings.Contains(delBody, `"channel":"webhook"`) || !strings.Contains(delBody, `"status":"delivered"`) ||
		strings.Contains(delBody, hookURL) || strings.Contains(delBody, hookSecret) {
		t.Fatalf("GET /api/v2/alerts/deliveries unexpected or leaked secret: %d %s", code, delBody)
	}
	hookMu.Lock()
	gotCalls, gotValid := hookCalls, hookSigValid
	hookMu.Unlock()
	if gotCalls < 2 || !gotValid {
		t.Fatalf("expected >= 2 HMAC-SHA256 verified loopback webhook deliveries (alert + briefing), got calls=%d sigValid=%v", gotCalls, gotValid)
	}
	code, audBody := callAPI(http.MethodGet, "/api/v2/audit?limit=50", nil)
	if code != http.StatusOK || strings.Contains(audBody, hookURL) || strings.Contains(audBody, hookSecret) {
		t.Fatalf("GET /api/v2/audit unexpected or leaked secret: %d %s", code, audBody)
	}
	if stopModulesBeforeReturn {
		for _, mName := range []string{"alerts", "health", "echo"} {
			_, _ = callAPI(http.MethodPost, "/api/v2/modules/"+mName+"/stop", nil)
		}
	}
}
