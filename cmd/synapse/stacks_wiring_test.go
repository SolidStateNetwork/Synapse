package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func resetStacksTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		vault.MasterKeyEnvVar, ListenAddrEnvVar, EnabledModulesEnvVar,
		StacksFakeRuntimeURLEnvVar, StacksEnableLocalDockerEnvVar,
	} {
		t.Setenv(k, "")
	}
}

func TestModuleSubcommandDispatchesStacks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "stacks", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"stacks"`) {
		cancel()
		t.Fatalf("module stacks did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module stacks subcommand returned %v", err)
	}
	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "stacks", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid stacks module flag")
	}
}

func TestStacksEchoOnlyDefaultAndOfflineCRUD(t *testing.T) {
	resetStacksTestEnv(t)

	// Default --modules remains echo-only; offline CRUD works.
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
	if code, modBody := lcDef.call(http.MethodGet, "/api/v2/modules", nil); code != http.StatusOK || strings.Contains(modBody, `"name":"stacks"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}
	if code, stBody := lcDef.call(http.MethodGet, "/api/v2/stacks/status", nil); code != http.StatusOK ||
		!strings.Contains(stBody, `"module_available":false`) || !strings.Contains(stBody, `"docker_available":false`) {
		t.Fatalf("default stacks status = %d %s", code, stBody)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/stacks", map[string]any{
		"id": "offline-stk", "project_id": "proj-1", "node_id": "local-node", "name": "Offline",
	}); code != http.StatusCreated {
		t.Fatalf("offline create = %d %s", code, body)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/stacks/offline-stk/deploy", map[string]any{"compose": "services:\n  w:\n    image: alpine:3.20.3\n"}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline deploy = %d %s, want 503", code, body)
	}
}

func TestStacksOptInWithDockerAbsent(t *testing.T) {
	resetStacksTestEnv(t)

	// --modules echo,stacks with Docker absent returns status=disabled / docker_engine_unavailable; deploy returns 503.
	modDir := t.TempDir()
	lcMod := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", modDir, "--modules", "echo,stacks"})
	defer lcMod.stop()
	tok2, _ := os.ReadFile(filepath.Join(modDir, auth.SetupTokenFilename))
	lcMod.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(tok2)), "username": "admin", "password": "StrongAdminPassword!2026",
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, modBody := lcMod.call(http.MethodGet, "/api/v2/modules", nil); code == http.StatusOK && strings.Contains(modBody, `"name":"stacks"`) && strings.Count(modBody, `"status":"healthy"`) == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if code, body := lcMod.call(http.MethodPost, "/api/v2/stacks", map[string]any{
		"id": "nodocker", "project_id": "proj-1", "node_id": "local-node", "name": "NoDocker",
	}); code != http.StatusCreated {
		t.Fatalf("create nodocker = %d %s", code, body)
	}
	if code, body := lcMod.call(http.MethodPost, "/api/v2/stacks/nodocker/refresh-status", nil); code != http.StatusOK ||
		!strings.Contains(body, `"status":"disabled"`) || !strings.Contains(body, `"reason":"docker_engine_unavailable"`) {
		t.Fatalf("docker absent refresh-status = %d %s", code, body)
	}
	if code, body := lcMod.call(http.MethodPost, "/api/v2/stacks/nodocker/deploy", map[string]any{"compose": "services:\n  w:\n    image: alpine:3.20.3\n"}); code != http.StatusServiceUnavailable {
		t.Fatalf("docker absent deploy = %d %s, want 503", code, body)
	}
}

func TestStacksCompiledBinaryEndToEndSmoke(t *testing.T) {
	resetStacksTestEnv(t)

	const (
		dbSecret       = "SmokeStacksVaultSecret-2026!"
		tier2ComposeV1 = "services:\n  worker:\n    image: alpine:3.20.3\n    restart: unless-stopped\n    environment:\n      APP_ENV: \"${APP_ENV}\"\n      DB_PASSWORD: \"${DB_PASSWORD}\"\n"
		tier2ComposeV2 = "services:\n  worker:\n    image: alpine:3.20.4\n    restart: unless-stopped\n    environment:\n      APP_ENV: \"${APP_ENV}\"\n      DB_PASSWORD: \"${DB_PASSWORD}\"\n"
		tier3Compose   = "services:\n  proxy:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    ports:\n      - \"8080:80\"\n    environment:\n      APP_ENV: \"${APP_ENV}\"\n      DB_PASSWORD: \"${DB_PASSWORD}\"\n"
	)

	var (
		mu         sync.Mutex
		containers = map[string][]stackssvc.ContainerStatus{}
	)
	fakeRT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/docker-available":
			_, _ = w.Write([]byte(`{"available":true}`))
		case "/containers":
			stackID := r.URL.Query().Get("stack_id")
			mu.Lock()
			list := containers[stackID]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"containers": list})
		case "/apply":
			var req struct {
				StackID string `json:"stack_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			svcName, img := "worker", "alpine:3.20.3"
			if req.StackID == "edge-proxy" {
				svcName, img = "proxy", "nginx:1.27.3"
			}
			mu.Lock()
			containers[req.StackID] = []stackssvc.ContainerStatus{{Service: svcName, Image: img, State: "running", Health: "healthy"}}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/remove":
			var req struct {
				StackID string `json:"stack_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			delete(containers, req.StackID)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeRT.Close()

	binName := "synapse"
	if runtime.GOOS == "windows" {
		binName = "synapse.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	if out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/synapse failed: %v\n%s", err, string(out))
	}

	dataDir := t.TempDir()
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()
	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,alerts,stacks")
	cmd.Env = append(os.Environ(), StacksFakeRuntimeURLEnvVar+"="+fakeRT.URL)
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
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil); code == http.StatusOK &&
			strings.Contains(modBody, `"name":"echo"`) && strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Contains(modBody, `"name":"stacks"`) && strings.Count(modBody, `"status":"healthy"`) == 3 {
			ready = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, alerts, and stacks healthy, got %s", modBody)
	}

	if code, body := callAPI(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "stacks-degraded-rule", "name": "Stacks Degraded", "enabled": true,
		"event_types": []string{stackssvc.TopicStackDegraded},
	}); code != http.StatusCreated {
		t.Fatalf("create alert rule = %d %s", code, body)
	}

	// 1. Create TIER_3 edge-proxy + Vault secret -> deploy without approval_id blocked 409.
	if code, body := callAPI(http.MethodPost, "/api/v2/stacks", map[string]any{
		"id": "edge-proxy", "project_id": "proj-1", "node_id": "local-node", "name": "Edge Proxy",
		"non_secret_env": map[string]string{"APP_ENV": "prod"},
	}); code != http.StatusCreated {
		t.Fatalf("create edge-proxy = %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPut, "/api/v2/stacks/edge-proxy/secrets", map[string]any{"key": "DB_PASSWORD", "value": dbSecret}); code != http.StatusOK || strings.Contains(body, dbSecret) {
		t.Fatalf("put edge-proxy secret = %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/stacks/edge-proxy/deploy", map[string]any{"compose": tier3Compose}); code != http.StatusConflict {
		t.Fatalf("TIER_3 deploy without approval = %d %s, want 409", code, body)
	}

	// 2. Deploy with approval_id -> 200, checkpoint recorded, 0600 .env staged, redacted preview.
	code, depBody := callAPI(http.MethodPost, "/api/v2/stacks/edge-proxy/deploy", map[string]any{"compose": tier3Compose, "approval_id": "apr-edge-smoke"})
	if code != http.StatusOK || !strings.Contains(depBody, stackssvc.RedactedPlaceholder) || strings.Contains(depBody, dbSecret) {
		t.Fatalf("TIER_3 deploy with approval = %d %s", code, depBody)
	}
	if cpCode, cpBody := callAPI(http.MethodGet, "/api/v2/checkpoints?project_id=proj-1", nil); cpCode != http.StatusOK || !strings.Contains(cpBody, "Pre-Flight Stack create: edge-proxy") {
		t.Fatalf("expected pre-flight checkpoint: %d %s", cpCode, cpBody)
	}
	edgeEnvPath := filepath.Join(dataDir, "stacks", "edge-proxy", ".env")
	if info, err := os.Lstat(edgeEnvPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 .env at %s, info=%v err=%v", edgeEnvPath, info, err)
	}

	// 3. Rotate webhook token (user:admin audited); TIER_3 webhook blocked 409.
	code, rotBody := callAPI(http.MethodPost, "/api/v2/stacks/edge-proxy/webhook/rotate", nil)
	var edgeRot struct {
		Token string `json:"plaintext_token"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(rotBody), &edgeRot) != nil || !strings.HasPrefix(edgeRot.Token, stackssvc.WebhookTokenPrefix) {
		t.Fatalf("rotate edge-proxy webhook = %d %s", code, rotBody)
	}
	if audCode, audBody := callAPI(http.MethodGet, "/api/v2/audit?limit=50", nil); audCode != http.StatusOK || !strings.Contains(audBody, `"actor":"user:admin"`) || !strings.Contains(audBody, `"action":"stacks.webhook.rotated"`) {
		t.Fatalf("expected user:admin audit for webhook rotation: %d %s", audCode, audBody)
	}
	whPost := func(tok string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v2/stacks/webhook", nil)
		req.Header.Set("X-Synapse-Webhook-Token", tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		return resp.StatusCode, b.String()
	}
	if c, b := whPost(edgeRot.Token); c != http.StatusConflict {
		t.Fatalf("TIER_3 webhook = %d %s, want 409", c, b)
	}

	// 4. Create & deploy TIER_2 worker-stack -> webhook redeploy succeeds 200.
	if c, b := callAPI(http.MethodPost, "/api/v2/stacks", map[string]any{
		"id": "worker-stack", "project_id": "proj-1", "node_id": "local-node", "name": "Worker Stack",
		"non_secret_env": map[string]string{"APP_ENV": "prod"},
	}); c != http.StatusCreated {
		t.Fatalf("create worker-stack = %d %s", c, b)
	}
	if c, b := callAPI(http.MethodPut, "/api/v2/stacks/worker-stack/secrets", map[string]any{"key": "DB_PASSWORD", "value": dbSecret}); c != http.StatusOK {
		t.Fatalf("put worker-stack secret = %d %s", c, b)
	}
	c1, b1 := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/deploy", map[string]any{"compose": tier2ComposeV1})
	var rev1Resp struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	if c1 != http.StatusOK || json.Unmarshal([]byte(b1), &rev1Resp) != nil || rev1Resp.Revision.ID == "" {
		t.Fatalf("deploy worker-stack v1 = %d %s", c1, b1)
	}
	_, wRotBody := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/webhook/rotate", nil)
	var workerRot struct {
		Token string `json:"plaintext_token"`
	}
	_ = json.Unmarshal([]byte(wRotBody), &workerRot)
	if c, b := whPost(workerRot.Token); c != http.StatusOK {
		t.Fatalf("TIER_2 webhook = %d %s, want 200", c, b)
	}

	// 5. Flip fake runtime to unhealthy -> single stacks.degraded event + alerts incident.
	mu.Lock()
	containers["worker-stack"] = []stackssvc.ContainerStatus{{Service: "worker", Image: "alpine:3.20.3", State: "running", Health: "unhealthy"}}
	mu.Unlock()
	if c, b := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/refresh-status", nil); c != http.StatusOK || !strings.Contains(b, `"status":"degraded"`) {
		t.Fatalf("first degraded refresh = %d %s", c, b)
	}
	if c, b := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/refresh-status", nil); c != http.StatusOK || !strings.Contains(b, `"status":"degraded"`) {
		t.Fatalf("second degraded refresh = %d %s", c, b)
	}
	incFound := false
	for incDeadline := time.Now().Add(6 * time.Second); time.Now().Before(incDeadline); time.Sleep(40 * time.Millisecond) {
		if c, b := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil); c == http.StatusOK && strings.Contains(b, stackssvc.TopicStackDegraded) {
			incFound = true
			break
		}
	}
	if !incFound {
		t.Fatalf("expected alerts incident for %s", stackssvc.TopicStackDegraded)
	}

	// 6. Deploy rev 2, roll back to rev 1, verify active DELETE 409, remove (unlink .env), then DELETE 200.
	mu.Lock()
	containers["worker-stack"] = []stackssvc.ContainerStatus{{Service: "worker", Image: "alpine:3.20.4", State: "running", Health: "healthy"}}
	mu.Unlock()
	if c, b := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/deploy", map[string]any{"compose": tier2ComposeV2}); c != http.StatusOK {
		t.Fatalf("deploy worker-stack v2 = %d %s", c, b)
	}
	if c, b := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/rollback", map[string]any{"revision_id": rev1Resp.Revision.ID}); c != http.StatusOK {
		t.Fatalf("rollback worker-stack = %d %s", c, b)
	}
	if c, b := callAPI(http.MethodDelete, "/api/v2/stacks/worker-stack", nil); c != http.StatusConflict {
		t.Fatalf("active DELETE worker-stack = %d %s, want 409", c, b)
	}
	if c, b := callAPI(http.MethodPost, "/api/v2/stacks/worker-stack/remove", map[string]any{"approval_id": "apr-rm-worker"}); c != http.StatusOK {
		t.Fatalf("remove worker-stack = %d %s", c, b)
	}
	workerEnvPath := filepath.Join(dataDir, "stacks", "worker-stack", ".env")
	if _, err := os.Lstat(workerEnvPath); !os.IsNotExist(err) {
		t.Fatalf("expected worker-stack .env unlinked after remove, err=%v", err)
	}
	if c, b := callAPI(http.MethodDelete, "/api/v2/stacks/worker-stack", nil); c != http.StatusOK {
		t.Fatalf("DELETE removed worker-stack = %d %s", c, b)
	}

	// 7. Graceful SIGINT shutdown (< 5s), --verify-audit valid:true, zero leaked secrets/tokens in DB & audit.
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
	assertStacksSmokeZeroLeaks(t, dataDir, verOut, dbSecret, edgeRot.Token, workerRot.Token)
}

func assertStacksSmokeZeroLeaks(t *testing.T, dataDir string, verifyAuditOut []byte, secrets ...string) {
	t.Helper()
	longWebhookRx := regexp.MustCompile(`syn_whk_[0-9a-f]{13,}`)
	for _, s := range secrets {
		if s != "" && bytes.Contains(verifyAuditOut, []byte(s)) {
			t.Fatalf("audit verify output leaked secret")
		}
	}
	if longWebhookRx.Match(verifyAuditOut) {
		t.Fatal("audit verify output leaked full webhook token")
	}
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var degradedEvents int
	if err := st.ReaderDB().QueryRow(`SELECT count(*) FROM events WHERE topic=?`, stackssvc.TopicStackDegraded).Scan(&degradedEvents); err != nil {
		t.Fatal(err)
	}
	if degradedEvents != 1 {
		t.Fatalf("expected exactly 1 transition-only stacks.degraded event, got %d", degradedEvents)
	}
	for _, fname := range []string{"synapse.db", "synapse.db-wal"} {
		raw, rerr := os.ReadFile(filepath.Join(dataDir, fname))
		if rerr != nil {
			continue
		}
		for _, s := range secrets {
			if s != "" && bytes.Contains(raw, []byte(s)) {
				t.Fatalf("%s leaked plaintext secret or webhook token", fname)
			}
		}
		if longWebhookRx.Match(raw) {
			t.Fatalf("%s leaked full syn_whk_ token", fname)
		}
	}
}
