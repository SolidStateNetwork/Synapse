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
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
)

func TestModuleSubcommandDispatchesSecurity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "security", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"security"`) {
		cancel()
		t.Fatalf("module security did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module security subcommand returned %v", err)
	}
	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "security", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid security module flag")
	}
}

func TestSecurityEchoOnlyDefaultKeepsOffline(t *testing.T) {
	resetSecurityTestEnv(t)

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
		strings.Contains(modBody, `"name":"security"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}
	if code, stBody := lcDef.call(http.MethodGet, "/api/v2/security/status", nil); code != http.StatusOK ||
		!strings.Contains(stBody, `"module_available":false`) || !strings.Contains(stBody, `"applier_available":false`) {
		t.Fatalf("default security status = %d %s", code, stBody)
	}
	for _, path := range []string{
		"/api/v2/security/lapi", "/api/v2/security/fim",
		"/api/v2/security/blocklist", "/api/v2/security/findings", "/api/v2/security/scores",
	} {
		if code, body := lcDef.call(http.MethodGet, path, nil); code != http.StatusOK || !strings.Contains(body, ":[]") {
			t.Fatalf("offline GET %s = %d %s, want 200 with []", path, code, body)
		}
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/security/blocklist", map[string]any{
		"entry_id": "bl-off", "project_id": "proj-1", "cidr_or_ip": "203.0.113.10", "protocol": "tcp", "port": 443,
	}); code != http.StatusServiceUnavailable || !strings.Contains(body, "security module unavailable") {
		t.Fatalf("offline POST blocklist = %d %s, want 503", code, body)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/security/intrusion/evaluate", map[string]any{
		"node_id": "local-node", "events": []any{},
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline intrusion evaluate = %d %s, want 503", code, body)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/security/scores/evaluate", map[string]any{
		"project_id": "proj-1",
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline score evaluate = %d %s, want 503", code, body)
	}
}

func TestSecurityCompiledBinaryEndToEndSmoke(t *testing.T) {
	resetSecurityTestEnv(t)

	const (
		lapiAPIKey   = "smoke-crowdsec-lapi-key-998877"
		anomalyToken = "syn_smoke_anomaly_tok_1234567890"
	)

	var (
		mu         sync.Mutex
		sawAPIKeys []string
	)
	fakeLAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Api-Key")
		mu.Lock()
		sawAPIKeys = append(sawAPIKeys, key)
		mu.Unlock()
		if key != lapiAPIKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/decisions":
			_, _ = w.Write([]byte(`[{"type":"ban","value":"203.0.113.55"}]`))
		case "/v1/alerts":
			_, _ = w.Write([]byte(`[{"remediation":true,"source":{"ip":"198.51.100.77"}}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeLAPI.Close()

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
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,alerts,security")
	cmd.Env = append(os.Environ(),
		SecurityAllowLoopbackHTTPEnvVar+"=1",
		SecurityLocalManifestDirEnvVar+"=1",
	)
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
			strings.Contains(modBody, `"name":"security"`) && strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 3 {
			ready = true
			break
		}
	}
	if !ready {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, alerts, and security healthy, got %s", modBody)
	}

	// 1. Configure alerts rule watching security.intrusion.detected.
	if c, b := callTracked(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "sec-intr-rule", "name": "Security Intrusion", "enabled": true,
		"event_types": []string{securitysvc.TopicSecurityIntrusionDetected},
		"severities":  []string{"info", "warning", "critical"},
	}); c != http.StatusCreated {
		t.Fatalf("create alert rule = %d %s", c, b)
	}

	// 2. Create & probe CrowdSec LAPI target; verify last_reachable:true and zero leaks.
	if c, b := callTracked(http.MethodPost, "/api/v2/security/lapi", map[string]any{
		"id": "lapi-1", "name": "Local CrowdSec", "node_id": "local-node",
		"endpoint_mode": "both", "auth_scheme": "api_key",
		"base_url": fakeLAPI.URL, "auth_token": lapiAPIKey, "enabled": true,
	}); c != http.StatusCreated {
		t.Fatalf("create lapi target = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/security/lapi/lapi-1/probe", map[string]any{}); c != http.StatusOK ||
		!strings.Contains(b, `"last_reachable":true`) || !strings.Contains(b, `"ban_decisions":1`) {
		t.Fatalf("probe lapi = %d %s", c, b)
	}
	mu.Lock()
	if len(sawAPIKeys) == 0 || sawAPIKeys[0] != lapiAPIKey {
		mu.Unlock()
		t.Fatalf("expected fake LAPI to receive X-Api-Key, got %v", sawAPIKeys)
	}
	mu.Unlock()

	// 3. Create FIM baseline & evaluate drift (modified/added/removed).
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	hashC := strings.Repeat("c", 64)
	if c, b := callTracked(http.MethodPost, "/api/v2/security/fim", map[string]any{
		"id": "fim-1", "project_id": "proj-1", "node_id": "local-node", "name": "SSH Config",
		"files": []map[string]string{
			{"path": "/etc/ssh/sshd_config", "sha256": hashA, "mode": "0644"},
			{"path": "/etc/hosts", "sha256": hashB, "mode": "0644"},
		},
	}); c != http.StatusOK {
		t.Fatalf("upsert fim baseline = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/security/fim/fim-1/evaluate", map[string]any{
		"observed": []map[string]string{
			{"path": "/etc/ssh/sshd_config", "sha256": hashC, "mode": "0644"},
			{"path": "/etc/new.conf", "sha256": hashB, "mode": "0644"},
		},
	}); c != http.StatusOK || !strings.Contains(b, `"modified":1`) || !strings.Contains(b, `"added":1`) || !strings.Contains(b, `"removed":1`) {
		t.Fatalf("evaluate fim drift = %d %s", c, b)
	}

	// 4. TIER_3 blocklist upsert: 409 without approval -> 200 with approval + checkpoint + 0600 manifest file.
	blBody := map[string]any{
		"entry_id": "bl-smoke-1", "project_id": "proj-1", "node_id": "local-node",
		"cidr_or_ip": "203.0.113.42", "protocol": "tcp", "port": 443, "reason": "brute force",
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/security/blocklist", blBody); c != http.StatusConflict {
		t.Fatalf("blocklist without approval = %d %s, want 409", c, b)
	}
	blBody["approval_id"] = "apr-sec-1"
	c, b := callTracked(http.MethodPost, "/api/v2/security/blocklist", blBody)
	var blOut struct {
		Entry struct {
			CurrentStatus string `json:"current_status"`
			CheckpointID  string `json:"checkpoint_id"`
		} `json:"entry"`
	}
	if c != http.StatusOK || json.Unmarshal([]byte(b), &blOut) != nil || blOut.Entry.CurrentStatus != "applied" || blOut.Entry.CheckpointID == "" {
		t.Fatalf("blocklist upsert applied = %d %s", c, b)
	}
	manifestPath := filepath.Join(dataDir, "security-manifests", "blocklist", "local-node", "bl-smoke-1.blocklist.json")
	if info, serr := os.Stat(manifestPath); serr != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("expected 0600 manifest at %s, stat=%v err=%v", manifestPath, info, serr)
	}

	// 5. Anti-lockout guard returns 422 "security anti-lockout guard blocked target".
	for _, tc := range []struct {
		name string
		cidr string
		port int
	}{
		{"loopback", "127.0.0.1", 443},
		{"rfc1918-lan", "192.168.1.0/24", 443},
		{"broad-supernet", "198.51.100.0/16", 443},
		{"ssh-port", "203.0.113.50", 22},
	} {
		if code, body := callTracked(http.MethodPost, "/api/v2/security/blocklist", map[string]any{
			"entry_id": "bl-bad-" + tc.name, "project_id": "proj-1", "node_id": "local-node",
			"cidr_or_ip": tc.cidr, "protocol": "tcp", "port": tc.port, "approval_id": "apr-x",
		}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "security anti-lockout guard blocked target") {
			t.Fatalf("anti-lockout %s = %d %s, want 422 anti-lockout error", tc.name, code, body)
		}
	}

	// 6. Publish anomaly with synthetic secret in both code and message -> alerts incident created + scrubbed finding persisted.
	const codeSecret = "syn_smoke_code_tok_9876543210"
	if c, b := callTracked(http.MethodPost, "/api/v2/security/anomalies", map[string]any{
		"topic": securitysvc.TopicCoreNodeAnomaly, "project_id": "proj-1", "node_id": "local-node",
		"code": "spike " + codeSecret, "severity": "critical", "message": "anomaly leak " + anomalyToken,
	}); c != http.StatusAccepted {
		t.Fatalf("POST anomalies = %d %s, want 202", c, b)
	}
	incFound := false
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		if code, body := callTracked(http.MethodGet, "/api/v2/alerts/incidents", nil); code == http.StatusOK &&
			strings.Contains(body, securitysvc.TopicSecurityIntrusionDetected) {
			incFound = true
			break
		}
	}
	if !incFound {
		t.Fatalf("expected alerts incident for %s", securitysvc.TopicSecurityIntrusionDetected)
	}
	if code, body := callTracked(http.MethodGet, "/api/v2/security/findings", nil); code != http.StatusOK ||
		!strings.Contains(body, "spike") || strings.Contains(body, anomalyToken) || strings.Contains(body, codeSecret) {
		t.Fatalf("GET findings = %d %s, want scrubbed spike", code, body)
	}

	// 7. Evaluate posture score -> persisted, and DELETE blocklist removes 0600 manifest file.
	if code, body := callTracked(http.MethodPost, "/api/v2/security/scores/evaluate", map[string]any{
		"project_id": "proj-1", "node_id": "local-node",
	}); code != http.StatusOK || !strings.Contains(body, `"grade":`) {
		t.Fatalf("evaluate score = %d %s", code, body)
	}
	if code, body := callTracked(http.MethodDelete, "/api/v2/security/blocklist/bl-smoke-1?approval_id=apr-sec-del", nil); code != http.StatusOK {
		t.Fatalf("delete blocklist = %d %s", code, body)
	}
	if _, serr := os.Stat(manifestPath); !os.IsNotExist(serr) {
		t.Fatalf("expected manifest %s removed after DELETE, err=%v", manifestPath, serr)
	}

	// 8. Clean SIGINT shutdown (< 5s), --verify-audit valid:true, zero leaks.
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

	forbidden := []string{lapiAPIKey, fakeLAPI.URL, anomalyToken, codeSecret}
	for _, hb := range httpBodies {
		for _, s := range forbidden {
			if strings.Contains(hb, s) {
				t.Fatalf("HTTP response leaked secret or LAPI URL (%q)", s)
			}
		}
	}
	for _, s := range forbidden {
		if strings.Contains(string(verOut), s) {
			t.Fatalf("--verify-audit leaked secret or LAPI URL (%q)", s)
		}
	}
	for _, fname := range []string{"synapse.db", "synapse.db-wal"} {
		raw, rerr := os.ReadFile(filepath.Join(dataDir, fname))
		if rerr != nil {
			continue
		}
		for _, s := range forbidden {
			if bytes.Contains(raw, []byte(s)) {
				t.Fatalf("%s leaked secret or LAPI URL (%q)", fname, s)
			}
		}
	}
}
