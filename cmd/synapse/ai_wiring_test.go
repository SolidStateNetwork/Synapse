package main

import (
	"bytes"
	"context"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func resetAITestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{vault.MasterKeyEnvVar, ListenAddrEnvVar, EnabledModulesEnvVar, projects.CoreGatewayURLEnvVar, projects.InternalTokenEnvVar} {
		t.Setenv(k, "")
	}
}

func TestModuleSubcommandDispatchesAI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"module", "ai", "--listen", "127.0.0.1:0"}, &out, &errBuf)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"ai"`) {
		cancel()
		t.Fatalf("module ai did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module ai subcommand returned %v", err)
	}

	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "ai", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid ai module flag")
	}

	// Verify closed-store ai consumer registration branch returns clean error.
	closedSt, err := store.OpenDataDir(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	aud, _ := audit.New(closedSt)
	ob, _ := events.New(closedSt, events.Config{})
	_ = closedSt.Close()
	if _, err := initDomainServices(context.Background(), "ai", nil, closedSt, aud, ob); err == nil {
		t.Fatal("expected error registering ai consumer on closed store")
	}
}

func TestAIEchoOnlyDefaultAndOfflineCRUD(t *testing.T) {
	resetAITestEnv(t)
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

	// 1. Default --modules remains strictly echo; ai is NOT registered or started.
	code, modBody := lc.call(http.MethodGet, "/api/v2/modules", nil)
	if code != http.StatusOK || strings.Contains(modBody, `"name":"ai"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}

	// 2. GET /api/v2/ai/providers returns 200 with module_available:false and empty [].
	code, provBody := lc.call(http.MethodGet, "/api/v2/ai/providers", nil)
	if code != http.StatusOK || !strings.Contains(provBody, `"mode":"shadow"`) ||
		!strings.Contains(provBody, `"module_available":false`) || !strings.Contains(provBody, `"providers":[]`) {
		t.Fatalf("GET /api/v2/ai/providers default boot = %d %s", code, provBody)
	}

	// 3. POST /api/v2/ai/chat returns 503 BEFORE any provider is configured (Z5 fail isolation).
	if code, body := lc.call(http.MethodPost, "/api/v2/ai/chat", map[string]any{"message": "hello"}); code != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/v2/ai/chat without ai module = %d %s, want 503", code, body)
	}

	// 4. Offline SQLite/Vault CRUD works even when ai module is disabled.
	if code, body := lc.call(http.MethodPut, "/api/v2/ai/providers/local-llm", map[string]any{
		"kind": "openai_compat", "base_url": "http://127.0.0.1:11434/v1", "model": "llama-test", "priority": 1, "enabled": true,
	}); code != http.StatusOK || !strings.Contains(body, `"local-llm"`) {
		t.Fatalf("offline PUT provider = %d %s", code, body)
	}
	if code, body := lc.call(http.MethodPut, "/api/v2/ai/budgets/chat", map[string]any{
		"max_tokens_daily": 10000, "enabled": true,
	}); code != http.StatusOK || !strings.Contains(body, `"scope":"chat"`) {
		t.Fatalf("offline PUT budget = %d %s", code, body)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/ai/conversations", map[string]any{
		"id": "offline-conv", "title": "Offline Chat",
	}); code != http.StatusCreated || !strings.Contains(body, `"offline-conv"`) {
		t.Fatalf("offline POST conversation = %d %s", code, body)
	}
	code, keyCreate := lc.call(http.MethodPost, "/api/v2/ai/mcp-keys", map[string]any{
		"label": "Offline Key", "scopes": []string{"read"},
	})
	if code != http.StatusCreated || !strings.Contains(keyCreate, `"syn_mcp_`) {
		t.Fatalf("offline POST mcp-key = %d %s", code, keyCreate)
	}
	var kc struct {
		Key struct {
			Key struct {
				ID string `json:"id"`
			} `json:"key"`
			PlaintextKey string `json:"plaintext_key"`
		} `json:"key"`
	}
	_ = json.Unmarshal([]byte(keyCreate), &kc)
	if code, body := lc.call(http.MethodGet, "/api/v2/ai/mcp-keys", nil); code != http.StatusOK || strings.Contains(body, kc.Key.PlaintextKey) {
		t.Fatalf("offline GET mcp-keys = %d %s", code, body)
	}
	if code, body := lc.call(http.MethodDelete, "/api/v2/ai/mcp-keys/"+kc.Key.Key.ID, nil); code != http.StatusOK {
		t.Fatalf("offline DELETE mcp-key = %d %s", code, body)
	}

	// Still returns 503 with provider configured because ai module is disabled.
	if code, body := lc.call(http.MethodPost, "/api/v2/ai/chat", map[string]any{"message": "still offline"}); code != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/v2/ai/chat offline with provider = %d %s, want 503", code, body)
	}
}

func TestAIOptInLiveCoreAndBuiltBinaryEndToEndSmoke(t *testing.T) {
	resetAITestEnv(t)
	const (
		projSecret = "vlt-smoke-ai-project-secret-2026"
		provKey    = "vlt-smoke-ai-provider-key-2026"
	)

	// Phase 1: In-process liveCore (--modules echo,ai) spawning real child module processes.
	liveDataDir := t.TempDir()
	seedVaultProjectSecretForSmoke(t, liveDataDir, projSecret)
	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", liveDataDir, "--modules", "echo,ai"})
	lcStopped := false
	defer func() {
		if !lcStopped {
			lc.stop()
		}
	}()
	runAILiveSmokeFlow(t, liveDataDir, lc.baseURL, projSecret, provKey, false)
	lcStopped = true
	lc.stop()

	var audOut, audErr bytes.Buffer
	if err := run(context.Background(), []string{"--verify-audit", "--data-dir", liveDataDir}, &audOut, &audErr); err != nil {
		t.Fatalf("--verify-audit failed after live smoke: %v (%s)", err, audOut.String())
	}
	if !strings.Contains(audOut.String(), `"valid":true`) {
		t.Fatalf("expected valid:true in --verify-audit output: %s", audOut.String())
	}

	// Phase 2: Compiled standalone `synapse` binary smoke test as an external OS process.
	binName := "synapse"
	if runtime.GOOS == "windows" {
		binName = "synapse.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	if out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/synapse failed: %v\n%s", err, string(out))
	}

	binDataDir := t.TempDir()
	seedVaultProjectSecretForSmoke(t, binDataDir, projSecret)
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()

	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath,
		"--listen", "127.0.0.1:0",
		"--data-dir", binDataDir,
		"--modules", "echo,ai",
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

	runAILiveSmokeFlow(t, binDataDir, binBaseURL, projSecret, provKey, runtime.GOOS == "windows")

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

	verifyOut, err := exec.Command(binPath, "--verify-audit", "--data-dir", binDataDir).CombinedOutput()
	if err != nil || !strings.Contains(string(verifyOut), `"valid":true`) {
		t.Fatalf("built binary --verify-audit failed: err=%v out=%s", err, string(verifyOut))
	}
}

func runAILiveSmokeFlow(t *testing.T, dataDir, baseURL, projSecret, provKey string, stopModulesBeforeReturn bool) {
	t.Helper()

	var llmCalls atomic.Int32
	fakeLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+provKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		if strings.Contains(bodyStr, projSecret) {
			t.Errorf("outbound LLM request leaked project secret!")
		}
		llmCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(bodyStr, "untrusted_telemetry_data") {
			_, _ = w.Write([]byte(`{"model":"smoke-gpt","choices":[{"finish_reason":"stop","message":{"content":"{\"summary\":\"Latency spike with ` + projSecret + `\",\"probable_causes\":[\"db pool saturation\"],\"suggested_readonly_checks\":[\"systemctl status synapse.service\",\"rm -rf /\"]}"}}],"usage":{"prompt_tokens":60,"completion_tokens":30,"total_tokens":90}}`))
			return
		}
		_, _ = w.Write([]byte(`{"model":"smoke-gpt","choices":[{"finish_reason":"stop","message":{"content":"Fleet looks healthy; redacted check ` + projSecret + ` and ` + provKey + `"}}],"usage":{"prompt_tokens":40,"completion_tokens":20,"total_tokens":60}}`))
	}))
	defer fakeLLM.Close()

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

	// Wait until echo and ai child modules report healthy.
	deadline := time.Now().Add(5 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		if code == http.StatusOK &&
			strings.Contains(modBody, `"name":"echo"`) &&
			strings.Contains(modBody, `"name":"ai"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 2 {
			healthy = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !healthy {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo and ai healthy, got %s", modBody)
	}

	// SSRF link-local provider URL blocked with 400 and no secret leak.
	if code, body := callAPI(http.MethodPut, "/api/v2/ai/providers/bad-ssrf", map[string]any{
		"kind": "openai_compat", "base_url": "http://169.254.169.254/v1", "model": "m1", "api_key": provKey, "enabled": true,
	}); code != http.StatusBadRequest || strings.Contains(body, provKey) {
		t.Fatalf("SSRF provider = %d %s, want 400 without secret", code, body)
	}

	// Configure loopback fake OpenAI-compatible provider & chat budget.
	code, pBody := callAPI(http.MethodPut, "/api/v2/ai/providers/local-llm", map[string]any{
		"kind": "openai_compat", "base_url": fakeLLM.URL + "/v1", "model": "smoke-gpt",
		"api_key": provKey, "priority": 1, "enabled": true,
		"input_cost_per_million_usd": 1.0, "output_cost_per_million_usd": 2.0,
	})
	if code != http.StatusOK || !strings.Contains(pBody, `"api_key_configured":true`) || strings.Contains(pBody, provKey) {
		t.Fatalf("PUT provider = %d %s", code, pBody)
	}
	if code, bBody := callAPI(http.MethodPut, "/api/v2/ai/budgets/chat", map[string]any{
		"max_tokens_daily": 10000, "max_requests_per_min": 30, "enabled": true,
	}); code != http.StatusOK || !strings.Contains(bBody, `"scope":"chat"`) {
		t.Fatalf("PUT budget = %d %s", code, bBody)
	}

	// Interactive chat completion over subprocess IPC -> verify scrubbed reply & persisted messages/usage.
	code, chatBody := callAPI(http.MethodPost, "/api/v2/ai/chat", map[string]any{
		"conversation_id": "smoke-conv",
		"message":         "Inspect node with " + projSecret,
	})
	if code != http.StatusOK || !strings.Contains(chatBody, `"ok":true`) ||
		!strings.Contains(chatBody, aisvc.RedactedPlaceholder) ||
		strings.Contains(chatBody, projSecret) || strings.Contains(chatBody, provKey) {
		t.Fatalf("POST /api/v2/ai/chat failed or leaked secret: %d %s", code, chatBody)
	}
	code, msgBody := callAPI(http.MethodGet, "/api/v2/ai/conversations/smoke-conv/messages?limit=10", nil)
	if code != http.StatusOK || !strings.Contains(msgBody, aisvc.RedactedPlaceholder) ||
		strings.Contains(msgBody, projSecret) || strings.Contains(msgBody, provKey) {
		t.Fatalf("GET messages failed or leaked secret: %d %s", code, msgBody)
	}
	code, usageBody := callAPI(http.MethodGet, "/api/v2/ai/usage?scope=chat&limit=10", nil)
	if code != http.StatusOK || !strings.Contains(usageBody, `"provider_id":"local-llm"`) || strings.Contains(usageBody, provKey) {
		t.Fatalf("GET usage failed or leaked secret: %d %s", code, usageBody)
	}

	// Publish alerts.incident.opened into SQLite outbox -> module:ai consumer performs read-only triage.
	stLive, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatalf("open live store: %v", err)
	}
	defer stLive.Close()
	obLive, err := events.New(stLive, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	incEv, _, err := obLive.Publish(context.Background(), events.PublishInput{
		Topic:          aisvc.TopicAlertsIncidentOpened,
		IdempotencyKey: "alerts:ai-smoke:opened:1",
		Payload:        map[string]any{"incident_id": 1, "severity": "critical", "summary": "Spike " + projSecret},
		Consumers:      []string{"module:ai"},
	})
	if err != nil {
		t.Fatalf("publish alerts.incident.opened: %v", err)
	}
	wantKey := "ai:triage:" + strconv.FormatInt(incEv.ID, 10)
	var triagePayload string
	pollDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(pollDeadline) {
		err := stLive.ReaderDB().QueryRowContext(
			context.Background(),
			`SELECT payload_json FROM events WHERE topic=? AND idempotency_key=?`,
			aisvc.TopicTriageCompleted,
			wantKey,
		).Scan(&triagePayload)
		if err == nil {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if triagePayload == "" || strings.Contains(triagePayload, "rm -rf") ||
		strings.Contains(triagePayload, projSecret) || strings.Contains(triagePayload, provKey) {
		t.Fatalf("expected scrubbed ai.triage.completed without rm -rf, got %q", triagePayload)
	}

	// Publish self-event ai.triage.completed to verify O(1) loop guard performs zero extra LLM calls.
	callsBefore := llmCalls.Load()
	_, _, _ = obLive.Publish(context.Background(), events.PublishInput{
		Topic:          aisvc.TopicTriageCompleted,
		IdempotencyKey: "ai:smoke:self:1",
		Payload:        map[string]any{"summary": "ignore me"},
		Consumers:      []string{"module:ai"},
	})
	time.Sleep(350 * time.Millisecond)
	if llmCalls.Load() != callsBefore {
		t.Fatalf("ai.* self-event triggered LLM call loop: before=%d after=%d", callsBefore, llmCalls.Load())
	}

	// MCP key lifecycle: plaintext shown once on 201, absent on GET & audit.
	code, kBody := callAPI(http.MethodPost, "/api/v2/ai/mcp-keys", map[string]any{
		"label": "Smoke MCP Key", "scopes": []string{"read"},
	})
	var kc struct {
		Key struct {
			Key struct {
				ID string `json:"id"`
			} `json:"key"`
			PlaintextKey string `json:"plaintext_key"`
		} `json:"key"`
	}
	_ = json.Unmarshal([]byte(kBody), &kc)
	if code != http.StatusCreated || !strings.HasPrefix(kc.Key.PlaintextKey, "syn_mcp_") {
		t.Fatalf("POST /api/v2/ai/mcp-keys = %d %s", code, kBody)
	}
	sum := sha256.Sum256([]byte(kc.Key.PlaintextKey))
	hashHex := hex.EncodeToString(sum[:])
	code, klBody := callAPI(http.MethodGet, "/api/v2/ai/mcp-keys", nil)
	if code != http.StatusOK || strings.Contains(klBody, kc.Key.PlaintextKey) || strings.Contains(klBody, hashHex) {
		t.Fatalf("GET /api/v2/ai/mcp-keys leaked key or hash: %d %s", code, klBody)
	}
	if code, kdBody := callAPI(http.MethodDelete, "/api/v2/ai/mcp-keys/"+kc.Key.Key.ID, nil); code != http.StatusOK || !strings.Contains(kdBody, `"revoked"`) {
		t.Fatalf("DELETE /api/v2/ai/mcp-keys = %d %s", code, kdBody)
	}

	// Audit log contains zero secrets or MCP hashes.
	code, audBody := callAPI(http.MethodGet, "/api/v2/audit?limit=100", nil)
	if code != http.StatusOK || strings.Contains(audBody, projSecret) || strings.Contains(audBody, provKey) ||
		strings.Contains(audBody, kc.Key.PlaintextKey) || strings.Contains(audBody, hashHex) {
		t.Fatalf("GET /api/v2/audit leaked secret: %d %s", code, audBody)
	}
	if stopModulesBeforeReturn {
		for _, mName := range []string{"ai", "echo"} {
			_, _ = callAPI(http.MethodPost, "/api/v2/modules/"+mName+"/stop", nil)
		}
	}
}
