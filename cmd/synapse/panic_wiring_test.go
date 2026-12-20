package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
)

func resetPanicTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		vault.MasterKeyEnvVar, ListenAddrEnvVar, EnabledModulesEnvVar,
		projects.CoreGatewayURLEnvVar, projects.InternalTokenEnvVar,
		PanicTOTPCodeEnvVar, PanicBreakGlassKeyB64EnvVar, PanicActorEnvVar,
	} {
		t.Setenv(k, "")
	}
}

func TestModuleSubcommandDispatchesPanic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "panic", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"panic"`) {
		cancel()
		t.Fatalf("module panic did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module panic subcommand returned %v", err)
	}
	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "panic", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid panic module flag")
	}
}

func TestPanicEchoOnlyDefaultAndFirewallCoordinator(t *testing.T) {
	resetPanicTestEnv(t)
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

	if code, modBody := lc.call(http.MethodGet, "/api/v2/modules", nil); code != http.StatusOK || strings.Contains(modBody, `"name":"panic"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}
	if code, stBody := lc.call(http.MethodGet, "/api/v2/panic/status", nil); code != http.StatusOK || !strings.Contains(stBody, `"mode":"shadow"`) || !strings.Contains(stBody, `"module_available":false`) {
		t.Fatalf("GET /api/v2/panic/status default = %d %s", code, stBody)
	}
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v2/panic/transition", map[string]any{"target_level": "DEFCON_1", "reason": "test", "totp_code": "123456"}},
		{"/api/v2/panic/bundle/export", map[string]any{}},
		{"/api/v2/panic/drills", map[string]any{}},
	} {
		if code, resp := lc.call(http.MethodPost, tc.path, tc.body); code != http.StatusServiceUnavailable {
			t.Fatalf("POST %s offline = %d %s, want 503", tc.path, code, resp)
		}
	}
	ctx, ogDir := context.Background(), t.TempDir()
	st, err := store.OpenDataDir(ctx, ogDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, _ := audit.New(st)
	ob, _ := events.New(st, events.Config{})
	v, _ := vault.NewFromDataDir(ogDir, st)
	og, err := opsguard.New(opsguard.Config{Store: st, Audit: aud, Outbox: ob, Secrets: v, DataDir: ogDir})
	if err != nil {
		t.Fatal(err)
	}
	coord := &opsguardFirewallCoordinator{og: og}
	chkID, err := coord.ApplyLockdown(ctx, "user:admin", "proj-1", "node-1", opsguard.ProfileSynapseStealth, []int{80, 9090, 22}, 0)
	if err != nil || chkID == "" {
		t.Fatalf("ApplyLockdown failed: chk=%q err=%v", chkID, err)
	}
	if fw, fwErr := og.GetFirewall(ctx, "proj-1", "node-1"); fwErr != nil || !slices.Contains(fw.Policy.ShieldedPorts, 9090) || slices.Contains(fw.Policy.ShieldedPorts, 22) {
		t.Fatalf("unexpected firewall after extra shield: %+v (%v)", fw, fwErr)
	}
	if err := coord.ReleaseLockdown(ctx, "user:admin", "proj-1", "node-1", chkID, 0); err != nil {
		t.Fatalf("ReleaseLockdown checkpoint failed: %v", err)
	}
	if err := coord.ReleaseLockdown(ctx, "user:admin", "proj-1", "node-1", "", 0); err != nil {
		t.Fatalf("ReleaseLockdown empty checkpoint failed: %v", err)
	}
	if fw, _ := og.GetFirewall(ctx, "proj-1", "node-1"); fw.Policy.Profile != opsguard.ProfileWebStandard {
		t.Fatalf("expected web_standard after fallback release, got %s", fw.Policy.Profile)
	}
	if _, err := coord.ApplyLockdown(ctx, "user:admin", "proj-1", "node-1", "invalid_profile", nil, 22); err == nil {
		t.Fatal("expected error for invalid lockdown profile")
	}
	if err := coord.ReleaseLockdown(ctx, "user:admin", "proj-1", "node-1", "chk-nonexistent", 22); err == nil {
		t.Fatal("expected error for missing release checkpoint")
	}
}

func TestPanicCompiledBinaryLiveOfflineAIAndNoCoreFallbackDrill(t *testing.T) {
	resetPanicTestEnv(t)
	binName := "synapse"
	if runtime.GOOS == "windows" {
		binName = "synapse.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	if out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/synapse failed: %v\n%s", err, string(out))
	}

	coreDataDir := t.TempDir()
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()
	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", coreDataDir, "--modules", "echo,alerts,panic")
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
	var coreAddr, baseURL string
	for i := 0; i < 400; i++ {
		if m := addrRx.FindStringSubmatch(binErr.String()); len(m) == 2 {
			coreAddr, baseURL = m[1], "http://"+m[1]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if baseURL == "" {
		t.Fatalf("built synapse binary did not start in time; stderr=%s", binErr.String())
	}

	callAPI := setupBinaryAdminClient(t, coreDataDir, baseURL)
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		if code == http.StatusOK && strings.Contains(modBody, `"name":"echo"`) && strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Contains(modBody, `"name":"panic"`) && !strings.Contains(modBody, `"name":"ai"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 3 {
			ready = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, alerts, panic healthy with ai disabled, got %s", modBody)
	}

	if code, body := callAPI(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "panic-lockdown-rule", "name": "Panic Lockdown", "enabled": true,
		"event_types": []string{panicsvc.TopicPanicLockdownTriggered},
	}); code != http.StatusCreated {
		t.Fatalf("create alert rule = %d %s", code, body)
	}
	const nodeID = "edge-node-01"
	step := waitForTOTPBucket(t)
	secret := enrollDistinctTOTPViaAPI(t, callAPI, nodeID, step)
	codeAct, codeLock, codeRel := testGenTOTP(t, secret, step-1), testGenTOTP(t, secret, step), testGenTOTP(t, secret, step+1)
	if code, body := callAPI(http.MethodPost, "/api/v2/panic/totp/activate", map[string]any{"node_id": nodeID, "code": codeAct}); code != http.StatusOK || !strings.Contains(body, `"totp_configured":true`) {
		t.Fatalf("activate failed: %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/panic/bundle/export", map[string]any{"node_id": nodeID, "ttl_hours": 24}); code != http.StatusCreated || !strings.Contains(body, panicmod.BreakGlassBundleFormat) {
		t.Fatalf("bundle export failed: %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/panic/transition", map[string]any{"node_id": nodeID, "target_level": "DEFCON_1", "reason": "live offline-ai drill", "totp_code": codeLock}); code != http.StatusOK || !strings.Contains(body, `"lockdown_active":true`) {
		t.Fatalf("DEFCON_1 escalation failed: %d %s", code, body)
	}
	code, fwBody := callAPI(http.MethodGet, "/api/v2/firewall?node_id="+nodeID, nil)
	var fwResp struct {
		Policy opsguard.FirewallPolicyView `json:"policy"`
	}
	_ = json.Unmarshal([]byte(fwBody), &fwResp)
	if code != http.StatusOK || fwResp.Policy.Profile != opsguard.ProfileSynapseStealth || fwResp.Policy.SSHPort != 22 || slices.Contains(fwResp.Policy.ShieldedPorts, 22) {
		t.Fatalf("unexpected firewall during DEFCON_1: %d %s", code, fwBody)
	}
	incFound := false
	for incDeadline := time.Now().Add(6 * time.Second); time.Now().Before(incDeadline); time.Sleep(40 * time.Millisecond) {
		if c, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil); c == http.StatusOK && strings.Contains(incBody, panicsvc.TopicPanicLockdownTriggered) {
			incFound = true
			break
		}
	}
	if !incFound {
		t.Fatalf("expected alerts incident for %s", panicsvc.TopicPanicLockdownTriggered)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/panic/transition", map[string]any{"node_id": nodeID, "target_level": "DEFCON_5", "reason": "replay check", "totp_code": codeLock}); code != http.StatusConflict {
		t.Fatalf("replay release = %d %s, want 409", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/panic/transition", map[string]any{"node_id": nodeID, "target_level": "DEFCON_5", "reason": "live drill release", "totp_code": codeRel}); code != http.StatusOK || !strings.Contains(body, `"lockdown_active":false`) {
		t.Fatalf("DEFCON_5 release failed: %d %s", code, body)
	}
	if code, fwAfter := callAPI(http.MethodGet, "/api/v2/firewall?node_id="+nodeID, nil); code != http.StatusOK || !strings.Contains(fwAfter, `"profile":"web_standard"`) {
		t.Fatalf("expected firewall rolled back to web_standard: %d %s", code, fwAfter)
	}
	// Stop Core (SIGINT) and confirm TCP port is closed.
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
	if conn, dialErr := net.DialTimeout("tcp", coreAddr, 200*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("Core listener %s remained reachable after SIGINT", coreAddr)
	}
	bundleBytes, validStateBytes, derivedKey := runIsolatedNoCoreFallbackDrill(t, binPath, coreDataDir, nodeID, codeLock, codeRel)
	verOut, err := exec.Command(binPath, "--verify-audit", "--data-dir", coreDataDir).CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), `"valid":true`) {
		t.Fatalf("built binary --verify-audit failed: err=%v out=%s", err, string(verOut))
	}
	forbidden := []string{secret, base64.StdEncoding.EncodeToString(derivedKey), hex.EncodeToString(derivedKey), codeAct, codeLock, codeRel}
	for _, sec := range forbidden {
		if bytes.Contains(bundleBytes, []byte(sec)) || bytes.Contains(validStateBytes, []byte(sec)) || bytes.Contains(verOut, []byte(sec)) {
			t.Fatalf("sensitive value %q leaked outside Vault", sec)
		}
	}
	if bytes.Contains(bundleBytes, derivedKey) || bytes.Contains(validStateBytes, derivedKey) {
		t.Fatal("raw derived break-glass key leaked into bundle or offline state")
	}
	assertNoPanicSecretsInCoreDB(t, coreDataDir, forbidden)
}

func runIsolatedNoCoreFallbackDrill(t *testing.T, binPath, coreDataDir, nodeID, codeLock, codeRel string) ([]byte, []byte, []byte) {
	t.Helper()
	masterKeyRaw, err := os.ReadFile(filepath.Join(coreDataDir, vault.MasterKeyFilename))
	if err != nil {
		t.Fatal(err)
	}
	vCheck, err := vault.New(string(masterKeyRaw), nil)
	if err != nil {
		t.Fatal(err)
	}
	derivedKey, err := vCheck.DeriveSubkey(panicsvc.PurposeBreakGlassKeyPrefix + nodeID)
	if err != nil {
		t.Fatal(err)
	}
	bundleBytes, err := os.ReadFile(filepath.Join(coreDataDir, "panic", nodeID+".breakglass.json"))
	if err != nil {
		t.Fatal(err)
	}
	nodeDir := t.TempDir()
	nodeBundlePath, nodeKeyPath, nodeStatePath := filepath.Join(nodeDir, nodeID+".breakglass.json"), filepath.Join(nodeDir, nodeID+".key"), filepath.Join(nodeDir, nodeID+".offline-state.json")
	if err := os.WriteFile(nodeBundlePath, bundleBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nodeKeyPath, []byte(base64.StdEncoding.EncodeToString(derivedKey)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"synapse.db", vault.MasterKeyFilename} {
		if _, err := os.Lstat(filepath.Join(nodeDir, f)); !os.IsNotExist(err) {
			t.Fatalf("isolated nodeDir must not contain %s", f)
		}
	}
	runCLI := func(totp string, args ...string) ([]byte, error) {
		c := exec.Command(binPath, args...)
		c.Env = append([]string{}, os.Environ()...)
		if totp != "" {
			c.Env = append(c.Env, PanicTOTPCodeEnvVar+"="+totp)
		}
		return c.CombinedOutput()
	}
	if out, err := runCLI("", "panic", "status", "--bundle", nodeBundlePath, "--state-file", nodeStatePath); err != nil || !strings.Contains(string(out), `"current_level":"DEFCON_5"`) {
		t.Fatalf("no-core status failed: err=%v out=%s", err, string(out))
	}
	out, err := runCLI(codeLock, "panic", "lockdown", "--target", "DEFCON_1", "--reason", "core outage drill", "--bundle", nodeBundlePath, "--key-file", nodeKeyPath, "--state-file", nodeStatePath)
	if err != nil || !strings.Contains(string(out), `"lockdown_active":true`) {
		t.Fatalf("no-core lockdown failed: err=%v out=%s", err, string(out))
	}
	var lockOut struct {
		ProtectedPorts []int `json:"protected_ports"`
		ShieldPorts    []int `json:"shield_ports"`
	}
	_ = json.Unmarshal(out, &lockOut)
	if !slices.Contains(lockOut.ProtectedPorts, 22) || !slices.Contains(lockOut.ProtectedPorts, 51820) ||
		slices.Contains(lockOut.ShieldPorts, 22) || slices.Contains(lockOut.ShieldPorts, 51820) {
		t.Fatalf("protected port invariant violated in no-core drill: %+v", lockOut)
	}
	if _, err := runCLI(codeLock, "panic", "release", "--reason", "replay", "--bundle", nodeBundlePath, "--key-file", nodeKeyPath, "--state-file", nodeStatePath); err == nil {
		t.Fatal("expected no-core replay rejection")
	}
	if out, err = runCLI(codeRel, "panic", "release", "--reason", "drill recovery", "--bundle", nodeBundlePath, "--key-file", nodeKeyPath, "--state-file", nodeStatePath); err != nil || !strings.Contains(string(out), `"current_level":"DEFCON_5"`) || !strings.Contains(string(out), `"action_chain_valid":true`) {
		t.Fatalf("no-core release failed: err=%v out=%s", err, string(out))
	}
	if out, err = runCLI("", "panic", "drill", "--bundle", nodeBundlePath, "--key-file", nodeKeyPath, "--state-file", nodeStatePath); err != nil || !strings.Contains(string(out), `"verified":true`) {
		t.Fatalf("no-core drill failed: err=%v out=%s", err, string(out))
	}
	validStateBytes, err := os.ReadFile(nodeStatePath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), validStateBytes...)
	if idx := bytes.Index(tampered, []byte("drill recovery")); idx >= 0 {
		tampered[idx] = 'D'
	} else {
		tampered[0] ^= 0x01
	}
	if err := os.WriteFile(nodeStatePath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI("", "panic", "status", "--bundle", nodeBundlePath, "--state-file", nodeStatePath); err == nil {
		t.Fatal("expected tampered offline-state.json to fail closed")
	}
	return bundleBytes, validStateBytes, derivedKey
}

func setupBinaryAdminClient(t *testing.T, dataDir, baseURL string) func(method, path string, payload any) (int, string) {
	t.Helper()
	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"setup_token": strings.TrimSpace(string(setupTok)), "username": "admin", "password": "StrongAdminPassword!2026"})
	resp, err := http.Post(baseURL+"/api/v2/auth/setup", "application/json", bytes.NewReader(raw))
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
		t.Fatalf("setup failed: status=%d", resp.StatusCode)
	}
	return func(method, path string, payload any) (int, string) {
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
			req.Header.Set("Content-Type", "application/json")
		}
		res, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("%s %s: %v", method, path, doErr)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
}

func enrollDistinctTOTPViaAPI(t *testing.T, callAPI func(string, string, any) (int, string), nodeID string, step int64) string {
	t.Helper()
	for range 5 {
		code, enrBody := callAPI(http.MethodPost, "/api/v2/panic/totp/enroll", map[string]any{"node_id": nodeID})
		if code != http.StatusCreated {
			t.Fatalf("enroll failed: %d %s", code, enrBody)
		}
		var enrResp struct {
			Enrollment panicsvc.TOTPEnrollment `json:"enrollment"`
		}
		_ = json.Unmarshal([]byte(enrBody), &enrResp)
		s := enrResp.Enrollment.SecretBase32
		if c0, c1, c2 := testGenTOTP(t, s, step-1), testGenTOTP(t, s, step), testGenTOTP(t, s, step+1); c0 != c1 && c1 != c2 && c0 != c2 {
			return s
		}
	}
	t.Fatal("failed to enroll distinct TOTP codes")
	return ""
}

func assertNoPanicSecretsInCoreDB(t *testing.T, coreDataDir string, forbidden []string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, coreDataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	queries := map[string]string{
		"panic_states":             `SELECT node_id,current_level,recommended_firewall_profile,shield_ports_json,protected_ports_json,pre_lockdown_checkpoint_id,reason,updated_by FROM panic_states`,
		"panic_totp_verifications": `SELECT node_id,actor,source,purpose,error_class,checked_at FROM panic_totp_verifications`,
		"panic_drills":             `SELECT id,node_id,key_id,actor,final_chain_hash,error_class,checked_at FROM panic_drills`,
		"panic_action_log":         `SELECT node_id,actor,source,action,previous_level,target_level,reason,checkpoint_id,prev_hash,entry_hash FROM panic_action_log`,
		"events":                   `SELECT topic,idempotency_key,payload_json FROM events`,
		"audit_logs":               `SELECT actor,action,target,summary,details_json FROM audit_logs`,
	}
	for tbl, q := range queries {
		rows, qErr := st.ReaderDB().QueryContext(ctx, q)
		if qErr != nil {
			t.Fatalf("query %s: %v", tbl, qErr)
		}
		cols, _ := rows.Columns()
		vals, ptrs := make([]string, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if scanErr := rows.Scan(ptrs...); scanErr != nil {
				_ = rows.Close()
				t.Fatal(scanErr)
			}
			for _, sec := range forbidden {
				if strings.Contains(strings.Join(vals, " "), sec) {
					_ = rows.Close()
					t.Fatalf("table %s leaked sensitive value %q", tbl, sec)
				}
			}
		}
		_ = rows.Close()
	}
}
