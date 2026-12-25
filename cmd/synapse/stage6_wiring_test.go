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

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

func TestStage6CompiledBinaryEndToEndWiring(t *testing.T) {
	resetStage6TestEnv(t)
	tk := newStage6TestKey(t)

	var (
		mu             sync.Mutex
		blueprintCalls int
		updateCalls    int
	)
	fakeApplier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blueprints/apply", "/blueprints/undeploy":
			mu.Lock()
			blueprintCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/updates/apply":
			mu.Lock()
			updateCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/approval/verify":
			var req struct {
				ApprovalID string `json:"approval_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			approved := req.ApprovalID == "apr-approved-1"
			if approved {
				_, _ = w.Write([]byte(`{"approved":true}`))
			} else {
				_, _ = w.Write([]byte(`{"approved":false}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeApplier.Close()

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
	// Default --modules echo (Stage 6 is wired unconditionally!)
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", dataDir)
	cmd.Env = append(os.Environ(),
		Stage6FakeApplierURLEnvVar+"="+fakeApplier.URL,
		Stage6MinisignPubEnvVar+"="+tk.pubB64,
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
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		if m := addrRx.FindStringSubmatch(binErr.String()); len(m) == 2 {
			baseURL = "http://" + m[1]
			break
		}
	}
	if baseURL == "" {
		t.Fatalf("built synapse binary did not start in time; stderr=%s", binErr.String())
	}

	callAPI := setupBinaryAdminClient(t, dataDir, baseURL)
	var httpBodies []string
	callTracked := func(method, path string, payload any) (int, string) {
		c, b := callAPI(method, path, payload)
		httpBodies = append(httpBodies, b)
		if (c == http.StatusOK || c == http.StatusCreated) && !strings.Contains(b, `"mode":"stage6"`) {
			t.Fatalf("%s %s (%d) missing \"mode\":\"stage6\": %s", method, path, c, b)
		}
		return c, b
	}

	// 1. Blueprint bp-postgres-redis (TIER_3): 409 without approval (0 applier calls) -> 200 with approval + checkpoint
	if c, b := callTracked(http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", map[string]any{}); c != http.StatusConflict {
		t.Fatalf("TIER_3 blueprint without approval = %d %s, want 409", c, b)
	}
	mu.Lock()
	if blueprintCalls != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 applier calls before approval, got %d", blueprintCalls)
	}
	mu.Unlock()
	if c, b := callTracked(http.MethodPost, "/api/v2/blueprints/bp-postgres-redis/deploy", map[string]any{
		"approval_id": "apr-approved-1",
	}); c != http.StatusOK || !strings.Contains(b, `"checkpoint_id":"chk-`) || !strings.Contains(b, `"deployed"`) || strings.Contains(b, "syn_bp_") {
		t.Fatalf("TIER_3 blueprint deploy = %d %s", c, b)
	}

	// 2. Playbook create + webhook rotate + HMAC / forged / expired / R16 webhook_secret tests
	if c, b := callTracked(http.MethodPost, "/api/v2/playbooks", map[string]any{
		"id": "pb-e2e", "name": "E2E Playbook", "enabled": true,
		"steps": []map[string]any{{"id": "step-1", "action": "audit_note", "note": "ok"}},
	}); c != http.StatusCreated {
		t.Fatalf("create playbook = %d %s", c, b)
	}
	rotCode, rotBody := callAPI(http.MethodPost, "/api/v2/playbooks/pb-e2e/webhook/rotate", map[string]any{})
	var rot struct {
		Secret string `json:"secret"`
	}
	if rotCode != http.StatusOK || json.Unmarshal([]byte(rotBody), &rot) != nil || rot.Secret == "" {
		t.Fatalf("rotate webhook = %d %s", rotCode, rotBody)
	}
	postWebhook := func(raw []byte, ts, sig string) (int, string) {
		req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v2/playbooks/webhook", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Synapse-Timestamp", ts)
		req.Header.Set("X-Synapse-Signature", sig)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		httpBodies = append(httpBodies, string(out))
		return resp.StatusCode, string(out)
	}
	sign := func(ts string, raw []byte) string {
		mac := hmac.New(sha256.New, []byte(rot.Secret))
		mac.Write([]byte(ts))
		mac.Write([]byte("."))
		mac.Write(raw)
		return hex.EncodeToString(mac.Sum(nil))
	}
	nowTS := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	whBody := []byte(`{"playbook_id":"pb-e2e","event":"smoke"}`)
	if c, b := postWebhook(whBody, nowTS, sign(nowTS, whBody)); c != http.StatusOK {
		t.Fatalf("valid HMAC webhook = %d %s", c, b)
	}
	if c, _ := postWebhook(whBody, nowTS, strings.Repeat("0", 64)); c != http.StatusUnauthorized {
		t.Fatalf("forged HMAC webhook = %d, want 401", c)
	}
	oldTS := strconv.FormatInt(time.Now().UTC().Add(-10*time.Minute).Unix(), 10)
	if c, _ := postWebhook(whBody, oldTS, sign(oldTS, whBody)); c != http.StatusUnauthorized {
		t.Fatalf("expired HMAC webhook = %d, want 401", c)
	}
	r16Body := []byte(`{"playbook_id":"pb-e2e","webhook_` + `secret":"forbidden"}`)
	if c, b := postWebhook(r16Body, nowTS, sign(nowTS, r16Body)); c != http.StatusBadRequest {
		t.Fatalf("R16 webhook_secret = %d %s, want 400", c, b)
	}

	// 3. System-Update: plain http:// -> 422, signed multi-node fleet before canary -> 409, canary -> 200, fleet -> 200
	extArtifactURL := "https://releases.example.test/synapse-e2e.tar.gz"
	artifactBytes := []byte("synapse-e2e-signed-release")
	sum := sha256.Sum256(artifactBytes)
	artifactSHA := hex.EncodeToString(sum[:])
	sig := string(tk.sign(minisign.AlgED, artifactBytes))

	if c, b := callTracked(http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "check", "artifact_url": "http://releases.example.test/plain.tar.gz", "artifact_sha256": artifactSHA,
	}); c != http.StatusUnprocessableEntity {
		t.Fatalf("plain http update check = %d %s, want 422", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "plan", "id": "upd-e2e-1", "target_kind": "fleet", "target_version": "2.6.0",
		"target_nodes": []string{"n-alpha", "n-beta"}, "canary_node_id": "n-alpha",
		"artifact_url": extArtifactURL, "artifact_sha256": artifactSHA,
		"signature": sig, "payload": artifactBytes,
	}); c != http.StatusOK {
		t.Fatalf("plan signed fleet update = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "plan_id": "upd-e2e-1", "stage": "fleet", "approval_id": "apr-approved-1",
	}); c != http.StatusConflict {
		t.Fatalf("fleet before canary = %d %s, want 409", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "plan_id": "upd-e2e-1", "stage": "canary", "approval_id": "apr-approved-1",
	}); c != http.StatusOK || !strings.Contains(b, `"canary_applied"`) {
		t.Fatalf("canary apply = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "plan_id": "upd-e2e-1", "stage": "fleet", "approval_id": "apr-approved-1",
	}); c != http.StatusOK || !strings.Contains(b, `"applied"`) {
		t.Fatalf("fleet apply = %d %s", c, b)
	}
	mu.Lock()
	if blueprintCalls != 1 || updateCalls != 2 {
		mu.Unlock()
		t.Fatalf("unexpected applier counts: blueprint=%d update=%d, want 1 and 2", blueprintCalls, updateCalls)
	}
	mu.Unlock()

	// 4. Project visibility public + Clean-Room Guard on Lexicon
	if c, b := callTracked(http.MethodPut, "/api/v2/projects/pub-proj/visibility", map[string]any{"visibility": "public"}); c != http.StatusOK {
		t.Fatalf("set visibility public = %d %s", c, b)
	}
	dynHome := "/home/" + "alice" + "/key"
	dynPrivIP := strings.Join([]string{"10", "20", "30", "40"}, ".")
	for _, bad := range []string{"path " + dynHome, "host " + dynPrivIP} {
		if c, b := callTracked(http.MethodPut, "/api/v2/projects/pub-proj/lexicon", map[string]any{
			"name": "Architecture.md", "mode": "overwrite", "content": bad,
		}); c != http.StatusUnprocessableEntity {
			t.Fatalf("clean-room reject %q = %d %s, want 422", bad, c, b)
		}
	}
	if c, b := callTracked(http.MethodPut, "/api/v2/projects/pub-proj/lexicon", map[string]any{
		"name": "Architecture.md", "mode": "overwrite", "content": "# Clean Public Architecture\n",
	}); c != http.StatusOK {
		t.Fatalf("clean lexicon write = %d %s", c, b)
	}

	// 5. Clean SIGINT shutdown (< 5s), --verify-audit valid:true, zero leaks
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
				t.Fatalf("clean shutdown failed: %v (stderr=%s)", err, binErr.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("built binary did not exit within 5s after SIGINT")
		}
	}
	verOut, err := exec.Command(binPath, "--verify-audit", "--data-dir", dataDir).CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), `"valid":true`) {
		t.Fatalf("--verify-audit failed: err=%v out=%s", err, string(verOut))
	}

	forbidden := []string{rot.Secret, extArtifactURL}
	for _, hb := range httpBodies {
		for _, s := range forbidden {
			if strings.Contains(hb, s) {
				t.Fatalf("HTTP response leaked secret or external URL (%q)", s)
			}
		}
	}
	for _, s := range forbidden {
		if strings.Contains(string(verOut), s) {
			t.Fatalf("--verify-audit leaked secret or external URL (%q)", s)
		}
	}
	for _, fname := range []string{"synapse.db", "synapse.db-wal", "State.json"} {
		raw, rerr := os.ReadFile(filepath.Join(dataDir, fname))
		if rerr != nil {
			continue
		}
		for _, s := range forbidden {
			if bytes.Contains(raw, []byte(s)) {
				t.Fatalf("%s leaked secret or external URL (%q)", fname, s)
			}
		}
		if bytes.Contains(raw, []byte("syn_bp_")) {
			t.Fatalf("%s leaked blueprint Vault secret prefix", fname)
		}
	}
}
