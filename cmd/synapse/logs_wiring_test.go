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

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/logs"
)

func resetLogsTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		vault.MasterKeyEnvVar,
		ListenAddrEnvVar,
		EnabledModulesEnvVar,
		projects.CoreGatewayURLEnvVar,
		projects.InternalTokenEnvVar,
		logs.WorkspaceRootEnvVar,
	} {
		t.Setenv(k, "")
	}
}

func TestModuleSubcommandDispatchesLogs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"module", "logs", "--listen", "127.0.0.1:0"}, &out, &errBuf)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"logs"`) {
		cancel()
		t.Fatalf("module logs did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module logs subcommand returned %v", err)
	}

	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "logs", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid logs module flag")
	}
}

func TestLogsEchoOnlyDefaultAndOfflineCRUD(t *testing.T) {
	resetLogsTestEnv(t)
	dataDir := t.TempDir()
	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir})
	defer lc.stop()

	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	lc.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})

	// 1. Default --modules remains strictly echo; logs is NOT registered or started.
	code, modBody := lc.call(http.MethodGet, "/api/v2/modules", nil)
	if code != http.StatusOK || strings.Contains(modBody, `"name":"logs"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}

	// 2. SQLite saved queries and bookmarks work offline with module_available:false, while live query & detect-burst return 503.
	code, qListBody := lc.call(http.MethodGet, "/api/v2/logs/queries", nil)
	if code != http.StatusOK || !strings.Contains(qListBody, `"mode":"shadow"`) || !strings.Contains(qListBody, `"module_available":false`) {
		t.Fatalf("GET /api/v2/logs/queries default boot = %d %s", code, qListBody)
	}
	code, createBody := lc.call(http.MethodPost, "/api/v2/logs/queries", map[string]any{
		"id":     "offline-query",
		"name":   "Offline Core Query",
		"source": "journald",
		"target": "synapse.service",
	})
	if code != http.StatusCreated || !strings.Contains(createBody, `"offline-query"`) {
		t.Fatalf("offline saved query create = %d %s, want 201", code, createBody)
	}

	code, bmBody := lc.call(http.MethodPost, "/api/v2/logs/bookmarks", map[string]any{
		"id":        "offline-bm",
		"name":      "Offline Anchor",
		"source":    "docker",
		"target":    "synapse-core",
		"anchor_ts": "2026-12-18T12:00:00Z",
	})
	if code != http.StatusCreated || !strings.Contains(bmBody, `"offline-bm"`) {
		t.Fatalf("offline bookmark create = %d %s, want 201", code, bmBody)
	}

	if code, body := lc.call(http.MethodPost, "/api/v2/logs/query", map[string]any{
		"source": "docker", "target": "synapse-core",
	}); code != http.StatusServiceUnavailable || !strings.Contains(body, `"logs module unavailable"`) {
		t.Fatalf("POST /api/v2/logs/query without logs module = %d %s, want 503", code, body)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/logs/detect-burst", map[string]any{
		"source": "docker", "target": "synapse-core",
	}); code != http.StatusServiceUnavailable || !strings.Contains(body, `"logs module unavailable"`) {
		t.Fatalf("POST /api/v2/logs/detect-burst without logs module = %d %s, want 503", code, body)
	}
}

func seedVaultProjectSecretForSmoke(t *testing.T, dataDir, secretVal string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatalf("open store for Vault seed: %v", err)
	}
	defer st.Close()
	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatalf("open vault for seed: %v", err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:smoke", "PROD_API_SECRET", []byte(secretVal)); err != nil {
		t.Fatalf("seed project secret: %v", err)
	}
}

func TestLogsOptInLiveCoreAndBuiltBinaryEndToEndSmoke(t *testing.T) {
	resetLogsTestEnv(t)
	const smokeSecret = "vlt-smoke-project-secret-2026-xyz"

	// Phase 1: In-process liveCore (--modules echo,logs,alerts) spawning real child processes.
	liveDataDir := t.TempDir()
	seedVaultProjectSecretForSmoke(t, liveDataDir, smokeSecret)
	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", liveDataDir, "--modules", "echo,logs,alerts"})
	lcStopped := false
	defer func() {
		if !lcStopped {
			lc.stop()
		}
	}()
	runLogsLiveSmokeFlow(t, liveDataDir, lc.baseURL, smokeSecret, false)
	lcStopped = true
	lc.stop()

	var audOut, audErr bytes.Buffer
	if err := run(context.Background(), []string{"--verify-audit", "--data-dir", liveDataDir}, &audOut, &audErr); err != nil {
		t.Fatalf("--verify-audit failed after live smoke: %v (%s)", err, audOut.String())
	}
	if !strings.Contains(audOut.String(), `"valid":true`) {
		t.Fatalf("expected valid:true in --verify-audit output: %s", audOut.String())
	}

	// Phase 2: Built standalone `synapse` binary smoke test as an external OS process (--modules echo,logs,alerts + default echo check).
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
	seedVaultProjectSecretForSmoke(t, binDataDir, smokeSecret)
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()

	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath,
		"--listen", "127.0.0.1:0",
		"--data-dir", binDataDir,
		"--modules", "echo,logs,alerts",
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

	runLogsLiveSmokeFlow(t, binDataDir, binBaseURL, smokeSecret, runtime.GOOS == "windows")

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

	// Verify audit chain via the compiled binary itself (`synapse --verify-audit --data-dir ...`).
	verifyCmd := exec.Command(binPath, "--verify-audit", "--data-dir", binDataDir)
	verifyOut, err := verifyCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(verifyOut), `"valid":true`) {
		t.Fatalf("built binary --verify-audit failed: err=%v out=%s", err, string(verifyOut))
	}
}

func runLogsLiveSmokeFlow(t *testing.T, dataDir, baseURL, smokeSecret string, stopModulesBeforeReturn bool) {
	t.Helper()

	// Verify <dataDir>/workspaces was provisioned automatically as the read-only workspace jail root.
	wsRoot := filepath.Join(dataDir, "workspaces")
	if st, err := os.Stat(wsRoot); err != nil || !st.IsDir() {
		t.Fatalf("expected <dataDir>/workspaces dir at %s, err=%v", wsRoot, err)
	}
	if err := os.MkdirAll(filepath.Join(wsRoot, "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	nowTS := time.Now().UTC().Add(-20 * time.Second).Format(time.RFC3339)
	rawLines := strings.Join([]string{
		nowTS + " INFO Service booted cleanly",
		nowTS + " ERROR Auth rejected key " + smokeSecret,
		nowTS + " ERROR Database retry failed for " + smokeSecret,
		nowTS + " ERROR Upstream gateway timeout with Bearer smoke-bearer-999",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(wsRoot, "app", "runtime.log"), []byte(rawLines), 0o600); err != nil {
		t.Fatal(err)
	}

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

	// Wait until echo, logs, and alerts child modules report healthy.
	deadline := time.Now().Add(5 * time.Second)
	modulesHealthy := false
	for time.Now().Before(deadline) {
		code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		if code == http.StatusOK &&
			strings.Contains(modBody, `"name":"echo"`) &&
			strings.Contains(modBody, `"name":"logs"`) &&
			strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 3 {
			modulesHealthy = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !modulesHealthy {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, logs, and alerts healthy, got %s", modBody)
	}

	// Create an alert rule listening for logs.error_burst.detected.
	code, ruleBody := callAPI(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id":          "logs-burst-smoke",
		"name":        "Logs Error Burst Rule",
		"enabled":     true,
		"event_types": []string{"logs.error_burst.detected"},
		"severities":  []string{"critical"},
		"channels":    []string{},
	})
	if code != http.StatusCreated || !strings.Contains(ruleBody, `"logs-burst-smoke"`) {
		t.Fatalf("POST /api/v2/alerts/rules = %d %s", code, ruleBody)
	}

	// Save query + bookmark over /api/v2/logs/*
	if code, body := callAPI(http.MethodPost, "/api/v2/logs/queries", map[string]any{
		"id": "app-errors", "name": "App Runtime Errors", "source": "workspace", "target": "app/runtime.log", "level": "error",
	}); code != http.StatusCreated {
		t.Fatalf("POST /api/v2/logs/queries = %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/logs/bookmarks", map[string]any{
		"id": "app-anchor", "name": "Incident Marker", "source": "workspace", "target": "app/runtime.log", "anchor_ts": nowTS,
	}); code != http.StatusCreated {
		t.Fatalf("POST /api/v2/logs/bookmarks = %d %s", code, body)
	}

	// Execute live POST /api/v2/logs/query and verify Vault project-secret + Bearer scrubbing over IPC!
	code, qBody := callAPI(http.MethodPost, "/api/v2/logs/query", map[string]any{
		"source": "workspace",
		"target": "app/runtime.log",
		"limit":  50,
	})
	if code != http.StatusOK || !strings.Contains(qBody, `"ok":true`) ||
		!strings.Contains(qBody, "[REDACTED_SECRET]") ||
		strings.Contains(qBody, smokeSecret) ||
		strings.Contains(qBody, "smoke-bearer-999") {
		t.Fatalf("POST /api/v2/logs/query failed or leaked secret: %d %s", code, qBody)
	}

	// Execute POST /api/v2/logs/detect-burst (omitting entries so Core pre-queries workspace logs) -> triggers outbox -> alerts incident!
	code, bBody := callAPI(http.MethodPost, "/api/v2/logs/detect-burst", map[string]any{
		"source":         "workspace",
		"target":         "app/runtime.log",
		"window_seconds": 300,
		"threshold":      3,
	})
	if code != http.StatusOK || !strings.Contains(bBody, `"burst_detected":true`) ||
		strings.Contains(bBody, smokeSecret) ||
		strings.Contains(bBody, "smoke-bearer-999") {
		t.Fatalf("POST /api/v2/logs/detect-burst failed or leaked secret: %d %s", code, bBody)
	}

	// Poll /api/v2/alerts/incidents?state=open until module:alerts consumes logs.error_burst.detected!
	incidentOpened := false
	pollDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(pollDeadline) {
		code, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents?state=open&limit=10", nil)
		if code == http.StatusOK && strings.Contains(incBody, `"logs-burst-smoke"`) && strings.Contains(incBody, `"logs.error_burst.detected"`) {
			incidentOpened = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !incidentOpened {
		_, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil)
		t.Fatalf("expected open alerts incident triggered by logs.error_burst.detected, got %s", incBody)
	}

	code, audBody := callAPI(http.MethodGet, "/api/v2/audit?limit=50", nil)
	if code != http.StatusOK || strings.Contains(audBody, smokeSecret) || !strings.Contains(audBody, `"logs.burst.detected"`) {
		t.Fatalf("GET /api/v2/audit unexpected or leaked secret: %d %s", code, audBody)
	}

	if stopModulesBeforeReturn {
		for _, mName := range []string{"alerts", "logs", "echo"} {
			_, _ = callAPI(http.MethodPost, "/api/v2/modules/"+mName+"/stop", nil)
		}
	}
}
