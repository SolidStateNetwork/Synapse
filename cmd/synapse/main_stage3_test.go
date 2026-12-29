package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestLiveCLIStage3DebugEnvGateServiceOpsAndBuiltBinarySmoke(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "")
	t.Setenv(ListenAddrEnvVar, "")
	t.Setenv(EnabledModulesEnvVar, "")
	t.Setenv(projects.CoreGatewayURLEnvVar, "")
	t.Setenv(projects.InternalTokenEnvVar, "")
	t.Setenv(api.MetricsTokenEnvVar, "")

	const (
		gwInternalToken = "syn_internal_stage3_cli_token_32chars_secret"
		leakedPAT       = "gh" + "p_Stage3CLIDoNotLeakToken123456"
		leakedCronCmd   = "PGPASSWORD=Stage3CronSecret999 pg_dump prod"
	)

	fakeGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes" || r.Header.Get(projects.InternalTokenHeader) != gwInternalToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"nodes": []map[string]any{
				{"node_id": "node-a", "remote_addr": "198.51.100.77:51111", "online": true},
			},
		})
	}))
	defer fakeGW.Close()

	seedStage3Fixtures := func(t *testing.T, dataDir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dataDir, projects.InternalTokenFilename), []byte(gwInternalToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		projDir := filepath.Join(dataDir, "projects", "default-project")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		stacksRaw, _ := json.Marshal([]map[string]any{
			{
				"stack_id":              "stack-web",
				"name":                  "Web Stack",
				"repo_url":              "https://deploy:" + leakedPAT + "@git.example.com/org/web.git",
				"branch":                "main",
				"node_id":               "node-a",
				"port":                  3000,
				"category":              "webui",
				"compose_path":          "docker-compose.yml",
				"start_command":         "SECRET=hide node app.js",
				"injected_secret_keys":  []string{"API_KEY"},
				"webhook_token_sha256":  "deadbeef",
				"webhook_token_preview": "syn_git_hide",
				"last_deployed_at":      "2026-12-18T15:00:00Z",
				"status":                "deployed",
			},
		})
		if err := os.WriteFile(filepath.Join(projDir, "GitStacks.json"), stacksRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		cronRaw, _ := json.Marshal([]map[string]any{
			{
				"id":              "cron-1",
				"name":            "DB Check",
				"cron_expression": "*/15 * * * *",
				"node_id":         "node-a",
				"command":         leakedCronCmd,
				"enabled":         true,
				"last_output":     "Bearer secretBearerToken123 ok",
			},
		})
		if err := os.WriteFile(filepath.Join(projDir, "CronJobs.json"), cronRaw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Phase 1: SYNAPSE_DEBUG unset -> /api/v2/debug is 404 even for authenticated admin;
	// default --modules remains echo; GET /api/v2/service-ops serves scrubbed read-only state.
	t.Setenv(api.DebugEnvVar, "")
	dataDir := t.TempDir()
	seedStage3Fixtures(t, dataDir)

	lcOff := startLiveCore(t, []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", dataDir,
		"--gateway-control-url", fakeGW.URL,
	})
	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		lcOff.stop()
		t.Fatal(err)
	}
	lcOff.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})

	if code, modBody := lcOff.call(http.MethodGet, "/api/v2/modules", nil); code != http.StatusOK || !strings.Contains(modBody, `"name":"echo"`) {
		lcOff.stop()
		t.Fatalf("expected default --modules echo, got %d %s", code, modBody)
	}
	if code, body := lcOff.call(http.MethodGet, "/api/v2/debug", nil); code != http.StatusNotFound {
		lcOff.stop()
		t.Fatalf("expected 404 on GET /api/v2/debug when SYNAPSE_DEBUG is unset, got %d (%s)", code, body)
	}
	if code, body := lcOff.call(http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"}); code != http.StatusNotFound {
		lcOff.stop()
		t.Fatalf("expected 404 on POST /api/v2/debug when SYNAPSE_DEBUG is unset, got %d (%s)", code, body)
	}

	opsCode, opsBody := lcOff.call(http.MethodGet, "/api/v2/service-ops", nil)
	if opsCode != http.StatusOK ||
		strings.Contains(opsBody, leakedPAT) ||
		strings.Contains(opsBody, leakedCronCmd) ||
		strings.Contains(opsBody, "secretBearerToken123") ||
		!strings.Contains(opsBody, `"https://git.example.com/org/web.git"`) ||
		!strings.Contains(opsBody, `"command_configured":true`) {
		lcOff.stop()
		t.Fatalf("unexpected /api/v2/service-ops response: %d %s", opsCode, opsBody)
	}
	if code, _ := lcOff.call(http.MethodPost, "/api/v2/service-ops", map[string]string{"action": "deploy_git_stack"}); code != http.StatusMethodNotAllowed {
		lcOff.stop()
		t.Fatalf("expected 405 on POST /api/v2/service-ops, got %d", code)
	}
	lcOff.stop()

	// Phase 2: Built standalone `synapse` binary subprocess with SYNAPSE_DEBUG=1 + --verify-audit.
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
	seedStage3Fixtures(t, binDataDir)
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()

	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath,
		"--listen", "127.0.0.1:0",
		"--data-dir", binDataDir,
		"--modules", "none",
		"--gateway-control-url", fakeGW.URL,
	)
	cmd.Env = append(os.Environ(), api.DebugEnvVar+"=1")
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
	for range 600 {
		if m := addrRx.FindStringSubmatch(binErr.String()); len(m) == 2 {
			binBaseURL = "http://" + m[1]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if binBaseURL == "" {
		cmdDone = true
		procCancel()
		_ = cmd.Wait()
		t.Fatalf("built synapse binary did not start in time; stderr=%s", binErr.String())
	}

	// Unauthenticated GET /api/v2/debug must still return 404 even with SYNAPSE_DEBUG=1.
	unauthResp, err := http.Get(binBaseURL + "/api/v2/debug")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusNotFound {
		t.Fatalf("unauth GET /api/v2/debug with SYNAPSE_DEBUG=1 = %d, want 404", unauthResp.StatusCode)
	}

	binSetupTok, err := os.ReadFile(filepath.Join(binDataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	setupRaw, _ := json.Marshal(map[string]string{
		"setup_token": strings.TrimSpace(string(binSetupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})
	setupResp, err := http.Post(binBaseURL+"/api/v2/auth/setup", "application/json", bytes.NewReader(setupRaw))
	if err != nil {
		t.Fatal(err)
	}
	var setupBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.NewDecoder(setupResp.Body).Decode(&setupBody)
	_ = setupResp.Body.Close()
	var adminCookie *http.Cookie
	for _, c := range setupResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			adminCookie = c
		}
	}
	if setupResp.StatusCode != http.StatusOK || adminCookie == nil || setupBody.CSRFToken == "" {
		t.Fatalf("binary setup failed: %d", setupResp.StatusCode)
	}

	callBin := func(method, path string, payload any) (int, string) {
		var rdr io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, binBaseURL+path, rdr)
		req.AddCookie(adminCookie)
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

	dbgCode, dbgBody := callBin(http.MethodGet, "/api/v2/debug", nil)
	if dbgCode != http.StatusOK || !strings.Contains(dbgBody, `"connected_nodes":1`) || !strings.Contains(dbgBody, `"mode":"stage3"`) {
		t.Fatalf("GET /api/v2/debug = %d %s", dbgCode, dbgBody)
	}
	stCode, stBody := callBin(http.MethodPost, "/api/v2/debug", map[string]string{"action": "self_test"})
	if stCode != http.StatusOK || !strings.Contains(stBody, `"all_passed":true`) {
		t.Fatalf("POST /api/v2/debug self_test = %d %s", stCode, stBody)
	}
	for _, leak := range []string{binDataDir, filepath.ToSlash(binDataDir), fakeGW.URL, gwInternalToken, "198.51.100.77"} {
		if strings.Contains(dbgBody, leak) || strings.Contains(stBody, leak) {
			t.Fatalf("R19 leak %q detected in built binary debug payload", leak)
		}
	}

	if code, body := callBin(http.MethodGet, "/api/v2/service-ops", nil); code != http.StatusOK || strings.Contains(body, leakedPAT) {
		t.Fatalf("built binary GET /api/v2/service-ops = %d %s", code, body)
	}

	if runtime.GOOS == "windows" {
		cmdDone = true
		procCancel()
		_ = cmd.Wait()
	} else {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		cmdDone = true
	}

	verifyCmd := exec.Command(binPath, "--verify-audit", "--data-dir", binDataDir)
	verifyOut, err := verifyCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(verifyOut), `"valid":true`) {
		t.Fatalf("built binary --verify-audit failed: err=%v out=%s", err, string(verifyOut))
	}
}
