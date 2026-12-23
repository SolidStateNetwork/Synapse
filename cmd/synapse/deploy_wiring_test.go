package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestModuleSubcommandDispatchesDeploy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "deploy", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"deploy"`) {
		cancel()
		t.Fatalf("module deploy did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module deploy subcommand returned %v", err)
	}
	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "deploy", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid deploy module flag")
	}
}

func TestDeployEchoOnlyDefaultAndOfflineCRUD(t *testing.T) {
	resetDeployTestEnv(t)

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
	if code, modBody := lcDef.call(http.MethodGet, "/api/v2/modules", nil); code != http.StatusOK || strings.Contains(modBody, `"name":"deploy"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}
	if code, stBody := lcDef.call(http.MethodGet, "/api/v2/deploy/status", nil); code != http.StatusOK ||
		!strings.Contains(stBody, `"module_available":false`) || !strings.Contains(stBody, `"targets_available":false`) {
		t.Fatalf("default deploy status = %d %s", code, stBody)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
		"id": "offline-pipe", "project_id": "proj-1", "name": "Offline Pipe",
		"environment": "staging", "strategy": "canary", "target_nodes": []string{"node-1"},
		"canary_probe": map[string]any{"url": "http://127.0.0.1:19999/health", "method": "GET", "expected_status": 200},
	}); code != http.StatusCreated {
		t.Fatalf("offline create pipeline = %d %s", code, body)
	}
	if code, body := lcDef.call(http.MethodGet, "/api/v2/deploy/pipelines/offline-pipe", nil); code != http.StatusOK {
		t.Fatalf("offline get pipeline = %d %s", code, body)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/deploy/pipelines/offline-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:v1", "artifact_sha256": strings.Repeat("1", 64),
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline rollout = %d %s, want 503", code, body)
	}
}

func TestDeployOptInWithClosedDefaultApplier(t *testing.T) {
	resetDeployTestEnv(t)

	modDir := t.TempDir()
	lcMod := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", modDir, "--modules", "echo,deploy"})
	defer lcMod.stop()
	tok, _ := os.ReadFile(filepath.Join(modDir, auth.SetupTokenFilename))
	lcMod.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(tok)), "username": "admin", "password": "StrongAdminPassword!2026",
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if code, modBody := lcMod.call(http.MethodGet, "/api/v2/modules", nil); code == http.StatusOK && strings.Contains(modBody, `"name":"deploy"`) && strings.Count(modBody, `"status":"healthy"`) == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if code, stBody := lcMod.call(http.MethodGet, "/api/v2/deploy/status", nil); code != http.StatusOK ||
		!strings.Contains(stBody, `"module_available":true`) || !strings.Contains(stBody, `"targets_available":false`) {
		t.Fatalf("opt-in closed applier status = %d %s", code, stBody)
	}
	if code, body := lcMod.call(http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
		"id": "closed-pipe", "project_id": "proj-1", "name": "Closed Pipe",
		"environment": "staging", "strategy": "canary", "target_nodes": []string{"node-1"},
		"canary_probe": map[string]any{"url": "http://127.0.0.1:19999/health", "method": "GET", "expected_status": 200},
	}); code != http.StatusCreated {
		t.Fatalf("create closed-pipe = %d %s", code, body)
	}
	if code, body := lcMod.call(http.MethodPost, "/api/v2/deploy/pipelines/closed-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:v1", "artifact_sha256": strings.Repeat("2", 64),
	}); code != http.StatusServiceUnavailable || !strings.Contains(body, "deploy target nodes unavailable") {
		t.Fatalf("closed applier rollout = %d %s, want 503 deploy target nodes unavailable", code, body)
	}
}

func TestDeployCompiledBinaryEndToEndSmoke(t *testing.T) {
	resetDeployTestEnv(t)

	const (
		summarySecretToken = "SmokeDeployRuntimeSecret2026"
		shaV1Char          = "1"
		shaV2Char          = "2"
		shaV3Char          = "3"
	)

	var (
		mu         sync.Mutex
		applyCalls []deploysvc.TargetApplyRequest
	)
	fakeRT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/targets-available":
			_, _ = w.Write([]byte(`{"targets_available":true}`))
		case "/apply":
			var req struct {
				PipelineID     string   `json:"pipeline_id"`
				ProjectID      string   `json:"project_id"`
				Environment    string   `json:"environment"`
				ReleaseID      string   `json:"release_id"`
				Stage          string   `json:"stage"`
				ArtifactRef    string   `json:"artifact_ref"`
				ArtifactSHA256 string   `json:"artifact_sha256"`
				TargetNodes    []string `json:"target_nodes"`
				IsRollback     bool     `json:"is_rollback"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			applyCalls = append(applyCalls, deploysvc.TargetApplyRequest{
				PipelineID: req.PipelineID, ProjectID: req.ProjectID, Environment: req.Environment,
				ReleaseID: req.ReleaseID, Stage: req.Stage, ArtifactRef: req.ArtifactRef,
				ArtifactSHA256: req.ArtifactSHA256, TargetNodes: req.TargetNodes, IsRollback: req.IsRollback,
			})
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeRT.Close()

	var canaryStatus atomic.Int32
	canaryStatus.Store(http.StatusOK)
	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := int(canaryStatus.Load())
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = w.Write([]byte("ok"))
		} else {
			_, _ = w.Write([]byte("unhealthy " + summarySecretToken))
		}
	}))
	defer canarySrv.Close()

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
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,alerts,deploy")
	cmd.Env = append(os.Environ(), DeployFakeRuntimeURLEnvVar+"="+fakeRT.URL)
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
	ready := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil); code == http.StatusOK &&
			strings.Contains(modBody, `"name":"echo"`) && strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Contains(modBody, `"name":"deploy"`) && strings.Count(modBody, `"status":"healthy"`) == 3 {
			ready = true
			break
		}
	}
	if !ready {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, alerts, and deploy healthy, got %s", modBody)
	}

	// 1. Configure alerts rule watching deploy.rolled_back.
	if c, b := callAPI(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "deploy-rollback-rule", "name": "Deploy Rolled Back", "enabled": true,
		"event_types": []string{deploysvc.TopicDeployRolledBack},
	}); c != http.StatusCreated {
		t.Fatalf("create alert rule = %d %s", c, b)
	}

	// 2. Create prod multi-node canary pipeline web-prod.
	if c, b := callAPI(http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
		"id": "web-prod", "project_id": "proj-1", "name": "Web Prod",
		"environment": "prod", "strategy": "canary",
		"target_nodes": []string{"node-1", "node-2", "node-3"}, "canary_nodes": []string{"node-1"},
		"canary_probe":            map[string]any{"url": canarySrv.URL, "method": "GET", "expected_status": 200, "expected_body_contains": "ok"},
		"auto_rollback":           true,
		"require_topology_verify": true,
	}); c != http.StatusCreated {
		t.Fatalf("create web-prod = %d %s", c, b)
	}

	// 3. Sign topology bundle, verify drift, confirm tampered signature fails 422.
	signCode, signBody := callAPI(http.MethodPost, "/api/v2/deploy/topology/sign", map[string]any{
		"project_id": "proj-1",
		"bundle": map[string]any{
			"project_id":        "proj-1",
			"services":          []map[string]any{{"service_id": "svc-web", "name": "web", "port": 8080, "protocol": "http"}},
			"active_cartridges": []string{"docker-first"},
			"routes":            []map[string]any{{"route_id": "rt-web", "service_id": "svc-web", "path": "/"}},
		},
	})
	var signedResp struct {
		Bundle deploysvc.TopologyBundle `json:"bundle"`
	}
	if signCode != http.StatusOK || json.Unmarshal([]byte(signBody), &signedResp) != nil || len(signedResp.Bundle.BundleSignature) != 64 {
		t.Fatalf("topology/sign = %d %s", signCode, signBody)
	}
	if c, b := callAPI(http.MethodPost, "/api/v2/deploy/topology/verify-drift", map[string]any{
		"project_id": "proj-1", "desired_bundle": signedResp.Bundle,
		"current_services":   []map[string]any{{"service_id": "svc-web", "name": "web", "port": 8080, "protocol": "http"}},
		"current_cartridges": []string{"docker-first"},
		"current_routes":     []map[string]any{{"route_id": "rt-web", "service_id": "svc-web", "path": "/"}},
	}); c != http.StatusOK || !strings.Contains(b, `"signature_valid":true`) {
		t.Fatalf("verify-drift valid = %d %s", c, b)
	}
	tampered := signedResp.Bundle
	tampered.BundleSignature = strings.Repeat("0", 64)
	if c, b := callAPI(http.MethodPost, "/api/v2/deploy/topology/verify-drift", map[string]any{
		"project_id": "proj-1", "desired_bundle": tampered,
	}); c != http.StatusUnprocessableEntity || strings.Contains(b, "svc-web") || strings.Contains(b, signedResp.Bundle.SignerFingerprint) {
		t.Fatalf("verify-drift tampered = %d %s (want 422 without leaks)", c, b)
	}

	// 4. Rollout v1 without approval_id -> blocked 409 (0 fake applier calls).
	sha1, sha2, sha3 := strings.Repeat(shaV1Char, 64), strings.Repeat(shaV2Char, 64), strings.Repeat(shaV3Char, 64)
	if c, b := callAPI(http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/web:v1.0.0", "artifact_sha256": sha1, "desired_topology": signedResp.Bundle,
	}); c != http.StatusConflict {
		t.Fatalf("TIER_3 rollout without approval = %d %s, want 409", c, b)
	}
	mu.Lock()
	if len(applyCalls) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 applier calls on blocked rollout, got %d", len(applyCalls))
	}
	mu.Unlock()

	// 5. Rollout v1 with approval_id + signed topology + INFO-03 current inventory -> promoted 200.
	c1, b1 := callAPI(http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"approval_id": "apr-smoke-v1", "artifact_ref": "oci://registry.example/web:v1.0.0", "artifact_sha256": sha1,
		"summary": "rollout Bearer " + summarySecretToken, "desired_topology": signedResp.Bundle,
		"current_services":   []map[string]any{{"service_id": "svc-web", "name": "web", "port": 8080, "protocol": "http"}},
		"current_cartridges": []string{"docker-first"},
		"current_routes":     []map[string]any{{"route_id": "rt-web", "service_id": "svc-web", "path": "/"}},
	})
	var v1Out struct {
		Pipeline store.DeployPipelineRecord `json:"pipeline"`
		Release  store.DeployReleaseRecord  `json:"release"`
	}
	if c1 != http.StatusOK || json.Unmarshal([]byte(b1), &v1Out) != nil || v1Out.Release.Status != "promoted" ||
		v1Out.Pipeline.ActiveReleaseID != v1Out.Release.ID || v1Out.Pipeline.LastKnownGoodReleaseID != v1Out.Release.ID ||
		strings.Contains(b1, summarySecretToken) || !strings.Contains(b1, deploysvc.RedactedPlaceholder) {
		t.Fatalf("rollout v1 promoted = %d %s", c1, b1)
	}
	if cpCode, cpBody := callAPI(http.MethodGet, "/api/v2/checkpoints?project_id=proj-1", nil); cpCode != http.StatusOK || !strings.Contains(cpBody, "Pre-Flight Deploy: web-prod") {
		t.Fatalf("expected pre-flight checkpoint: %d %s", cpCode, cpBody)
	}

	// 6. Flip canary to 500 -> v2 auto-rollback restoring v1 on canary nodes + alerts incident.
	canaryStatus.Store(http.StatusInternalServerError)
	c2, b2 := callAPI(http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"approval_id": "apr-smoke-v2", "artifact_ref": "oci://registry.example/web:v2.0.0", "artifact_sha256": sha2,
		"desired_topology": signedResp.Bundle,
	})
	var v2Out struct {
		Pipeline    store.DeployPipelineRecord    `json:"pipeline"`
		Release     store.DeployReleaseRecord     `json:"release"`
		CanaryCheck store.DeployCanaryCheckRecord `json:"canary_check"`
		Rollback    store.DeployRollbackRecord    `json:"rollback"`
	}
	if c2 != http.StatusOK || json.Unmarshal([]byte(b2), &v2Out) != nil || v2Out.Release.Status != "rolled_back" ||
		v2Out.CanaryCheck.Passed || v2Out.Rollback.TriggerKind != "auto_canary" ||
		v2Out.Pipeline.ActiveReleaseID != v1Out.Release.ID || v2Out.Pipeline.LastKnownGoodReleaseID != v1Out.Release.ID {
		t.Fatalf("rollout v2 auto-rollback = %d %s", c2, b2)
	}
	incFound := false
	for incDeadline := time.Now().Add(6 * time.Second); time.Now().Before(incDeadline); time.Sleep(40 * time.Millisecond) {
		if c, b := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil); c == http.StatusOK && strings.Contains(b, deploysvc.TopicDeployRolledBack) {
			incFound = true
			break
		}
	}
	if !incFound {
		t.Fatalf("expected alerts incident for %s", deploysvc.TopicDeployRolledBack)
	}

	// 7. Flip canary back to 200 -> promote v3 -> 1-click manual rollback back to v1.
	canaryStatus.Store(http.StatusOK)
	c3, b3 := callAPI(http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"approval_id": "apr-smoke-v3", "artifact_ref": "oci://registry.example/web:v3.0.0", "artifact_sha256": sha3,
		"desired_topology": signedResp.Bundle,
	})
	if c3 != http.StatusOK || !strings.Contains(b3, `"status":"promoted"`) {
		t.Fatalf("rollout v3 promoted = %d %s", c3, b3)
	}
	crb, brb := callAPI(http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollback", map[string]any{
		"target_release_id": v1Out.Release.ID, "approval_id": "apr-smoke-rb", "reason": "manual revert", "verify_canary": true,
	})
	var rbOut struct {
		Pipeline store.DeployPipelineRecord `json:"pipeline"`
		Rollback store.DeployRollbackRecord `json:"rollback"`
	}
	if crb != http.StatusOK || json.Unmarshal([]byte(brb), &rbOut) != nil || rbOut.Rollback.TriggerKind != "manual" ||
		rbOut.Pipeline.ActiveReleaseID != v1Out.Release.ID {
		t.Fatalf("manual rollback = %d %s", crb, brb)
	}

	// Verify auto_canary rollback call targeted canary node-1 with v1 release.
	mu.Lock()
	var sawAutoRB bool
	for _, call := range applyCalls {
		if call.IsRollback && call.ReleaseID == v1Out.Release.ID && len(call.TargetNodes) == 1 && call.TargetNodes[0] == "node-1" {
			sawAutoRB = true
		}
	}
	mu.Unlock()
	if !sawAutoRB {
		t.Fatalf("expected auto-rollback apply restoring v1 on canary node-1; calls=%+v", applyCalls)
	}

	// 8. Graceful SIGINT (< 5s), --verify-audit valid:true, zero HKDF subkey or secret leaks.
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
	assertDeploySmokeZeroLeaks(t, dataDir, verOut, summarySecretToken)
}

func assertDeploySmokeZeroLeaks(t *testing.T, dataDir string, verifyAuditOut []byte, secrets ...string) {
	t.Helper()
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := v.DeriveSubkey(deploysvc.PurposeTopologyKeyPrefix + "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(rawKey)
	derivedSecrets := append([]string{
		string(rawKey),
		hex.EncodeToString(rawKey),
		base64.StdEncoding.EncodeToString(rawKey),
	}, secrets...)

	for _, s := range derivedSecrets {
		if s != "" && bytes.Contains(verifyAuditOut, []byte(s)) {
			t.Fatal("audit verify output leaked derived HKDF subkey or secret")
		}
	}
	for _, fname := range []string{"synapse.db", "synapse.db-wal"} {
		raw, rerr := os.ReadFile(filepath.Join(dataDir, fname))
		if rerr != nil {
			continue
		}
		for _, s := range derivedSecrets {
			if s != "" && bytes.Contains(raw, []byte(s)) {
				t.Fatalf("%s leaked derived HKDF subkey or secret", fname)
			}
		}
	}
}
