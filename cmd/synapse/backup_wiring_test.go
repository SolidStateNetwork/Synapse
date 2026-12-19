package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func resetBackupTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{vault.MasterKeyEnvVar, ListenAddrEnvVar, EnabledModulesEnvVar, projects.CoreGatewayURLEnvVar, projects.InternalTokenEnvVar, BackupAllowLoopbackHTTPEnvVar} {
		t.Setenv(k, "")
	}
}

func TestModuleSubcommandDispatchesBackup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "backup", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"backup"`) {
		cancel()
		t.Fatalf("module backup did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module backup subcommand returned %v", err)
	}

	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "backup", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid backup module flag")
	}

	// Verify closed-store consumer registration stops the started backup scheduler cleanly.
	closedSt, err := store.OpenDataDir(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	aud, _ := audit.New(closedSt)
	ob, _ := events.New(closedSt, events.Config{})
	_ = closedSt.Close()
	if _, err := initDomainServices(context.Background(), "backup,status", nil, closedSt, aud, ob); err == nil {
		t.Fatal("expected error registering status consumer on closed store")
	}
}

func TestBackupEchoOnlyDefaultAndOfflineCRUD(t *testing.T) {
	resetBackupTestEnv(t)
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

	// 1. Default --modules remains strictly echo; backup is NOT registered or started.
	code, modBody := lc.call(http.MethodGet, "/api/v2/modules", nil)
	if code != http.StatusOK || strings.Contains(modBody, `"name":"backup"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}

	// 2. GET /api/v2/backups/status and /policies return 200 with module_available:false.
	code, stBody := lc.call(http.MethodGet, "/api/v2/backups/status", nil)
	if code != http.StatusOK || !strings.Contains(stBody, `"mode":"shadow"`) || !strings.Contains(stBody, `"module_available":false`) {
		t.Fatalf("GET /api/v2/backups/status default = %d %s", code, stBody)
	}
	code, polList := lc.call(http.MethodGet, "/api/v2/backups/policies", nil)
	if code != http.StatusOK || !strings.Contains(polList, `"policies":[]`) || !strings.Contains(polList, `"module_available":false`) {
		t.Fatalf("GET /api/v2/backups/policies default = %d %s", code, polList)
	}

	// 3. Offline policy CRUD works without backup module running.
	code, createBody := lc.call(http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "offline-core", "name": "Offline Core", "kind": "core_archive",
		"enabled": true, "interval_s": 3600, "retain_count": 2, "include_lexicon": true,
	})
	if code != http.StatusCreated || !strings.Contains(createBody, `"offline-core"`) {
		t.Fatalf("offline POST policy = %d %s", code, createBody)
	}

	// 4. Loopback http:// PBS URL rejected by default when SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP is unset.
	if code, body := lc.call(http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "offline-pbs", "name": "Offline PBS", "kind": "pbs_monitor",
		"enabled": true, "interval_s": 3600, "pbs_datastore": "ds1",
		"pbs_base_url": "http://127.0.0.1:8007", "pbs_auth_id": "syn@pbs!tok", "pbs_auth_secret": "sec-1234",
	}); code != http.StatusBadRequest {
		t.Fatalf("default loopback http PBS URL = %d %s, want 400", code, body)
	}

	// 5. All action routes fail closed with 503 when backup module is disabled.
	for _, path := range []string{
		"/api/v2/backups/policies/offline-core/run",
		"/api/v2/backups/policies/offline-core/verify-pbs",
		"/api/v2/backups/runs/run-deadbeef/drill",
		"/api/v2/backups/evaluate-due",
	} {
		if code, body := lc.call(http.MethodPost, path, map[string]any{}); code != http.StatusServiceUnavailable {
			t.Fatalf("POST %s offline = %d %s, want 503", path, code, body)
		}
	}
}

func TestBackupOptInLiveCoreAndBuiltBinaryEndToEndSmoke(t *testing.T) {
	resetBackupTestEnv(t)
	t.Setenv(BackupAllowLoopbackHTTPEnvVar, "1")
	const (
		projSecret = "vlt-smoke-backup-proj-secret-2026"
		pbsAuthID  = "synapse@pbs!smokemon"
		pbsSecret  = "vlt-smoke-backup-pbs-secret-2026"
	)

	// Phase 1: In-process liveCore (--modules echo,alerts,backup).
	liveDataDir := t.TempDir()
	seedBackupSmokeProject(t, liveDataDir, projSecret)
	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", liveDataDir, "--modules", "echo,alerts,backup"})
	lcStopped := false
	defer func() {
		if !lcStopped {
			lc.stop()
		}
	}()
	runBackupLiveSmokeFlow(t, liveDataDir, lc.baseURL, projSecret, pbsAuthID, pbsSecret, false)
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
	seedBackupSmokeProject(t, binDataDir, projSecret)
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()

	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", binDataDir, "--modules", "echo,alerts,backup")
	cmd.Env = append(os.Environ(), BackupAllowLoopbackHTTPEnvVar+"=1")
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

	runBackupLiveSmokeFlow(t, binDataDir, binBaseURL, projSecret, pbsAuthID, pbsSecret, runtime.GOOS == "windows")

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

func seedBackupSmokeProject(t *testing.T, dataDir, secretVal string) {
	t.Helper()
	seedVaultProjectSecretForSmoke(t, dataDir, secretVal)
	projDir := filepath.Join(dataDir, "projects", "smoke")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatalf("mkdir project dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte("Secret "+secretVal+"\n"), 0o600); err != nil {
		t.Fatalf("write lexicon file: %v", err)
	}
}

func runBackupLiveSmokeFlow(t *testing.T, dataDir, baseURL, projSecret, pbsAuthID, pbsSecret string, stopModulesBeforeReturn bool) {
	t.Helper()

	var pbsHealthy atomic.Bool
	pbsHealthy.Store(true)
	fakePBS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PBSAPIToken="+pbsAuthID+":"+pbsSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/snapshots") {
			ts := time.Now().UTC().Add(-1 * time.Hour).Unix()
			state := "ok"
			if !pbsHealthy.Load() {
				state = "failed"
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"backup-time":%d,"verification":{"state":%q}}]}`, ts, state)
			return
		}
		if strings.Contains(r.URL.Path, "/tasks") {
			st := "OK"
			if !pbsHealthy.Load() {
				st = "verification failed"
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"status":%q}]}`, st)
			return
		}
		http.NotFound(w, r)
	}))
	defer fakePBS.Close()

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

	// Wait until echo, alerts, and backup child modules report healthy.
	deadline := time.Now().Add(5 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		if code == http.StatusOK &&
			strings.Contains(modBody, `"name":"echo"`) &&
			strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Contains(modBody, `"name":"backup"`) &&
			strings.Count(modBody, `"status":"healthy"`) == 3 {
			healthy = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !healthy {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, alerts, and backup healthy, got %s", modBody)
	}

	// Non-loopback http:// PBS URL must STILL be rejected (400) even with loopback opt-in.
	if code, body := callAPI(http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "pbs-nonloop", "name": "PBS NonLoop", "kind": "pbs_monitor",
		"enabled": true, "interval_s": 3600, "pbs_datastore": "ds1",
		"pbs_base_url": "http://10.0.0.5:8007", "pbs_auth_id": pbsAuthID, "pbs_auth_secret": pbsSecret,
	}); code != http.StatusBadRequest || strings.Contains(body, pbsSecret) {
		t.Fatalf("non-loopback http PBS = %d %s, want 400 without secret", code, body)
	}

	// Create core_archive policy -> run backup -> verify 0600 .synbak -> restore drill.
	if code, body := callAPI(http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "core-smoke", "name": "Core Smoke", "kind": "core_archive",
		"enabled": true, "interval_s": 3600, "drill_interval_s": 3600,
		"retain_count": 3, "include_lexicon": true,
	}); code != http.StatusCreated {
		t.Fatalf("create core-smoke = %d %s", code, body)
	}
	code, runBody := callAPI(http.MethodPost, "/api/v2/backups/policies/core-smoke/run", map[string]any{})
	if code != http.StatusCreated || !strings.Contains(runBody, `"status":"succeeded"`) {
		t.Fatalf("run core-smoke = %d %s", code, runBody)
	}
	var runResp struct {
		Run struct {
			ID              string `json:"id"`
			ArtifactRelPath string `json:"artifact_rel_path"`
		} `json:"run"`
	}
	_ = json.Unmarshal([]byte(runBody), &runResp)
	artPath := filepath.Join(dataDir, filepath.FromSlash(runResp.Run.ArtifactRelPath))
	if info, err := os.Lstat(artPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 .synbak at %s, info=%v err=%v", artPath, info, err)
	}
	artData, err := os.ReadFile(artPath)
	if err != nil {
		t.Fatal(err)
	}

	// Derive policy archive key to confirm zero raw/base64/hex key leaks anywhere.
	stCheck, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	vCheck, err := vault.NewFromDataDir(dataDir, stCheck)
	if err != nil {
		_ = stCheck.Close()
		t.Fatal(err)
	}
	rawKey, err := vCheck.DeriveSubkey(backupsvc.PurposeArchiveKeyPrefix + "core-smoke")
	_ = stCheck.Close()
	if err != nil {
		t.Fatal(err)
	}
	keyB64 := base64.StdEncoding.EncodeToString(rawKey)
	keyHex := hex.EncodeToString(rawKey)
	for _, sec := range []string{projSecret, pbsAuthID, pbsSecret, keyB64, keyHex} {
		if bytes.Contains(artData, []byte(sec)) {
			t.Fatalf(".synbak leaked secret %q", sec)
		}
	}
	if bytes.Contains(artData, rawKey) {
		t.Fatal(".synbak leaked raw derived key")
	}

	code, drillBody := callAPI(http.MethodPost, "/api/v2/backups/runs/"+runResp.Run.ID+"/drill", map[string]any{})
	if code != http.StatusCreated || !strings.Contains(drillBody, `"verified":true`) ||
		!strings.Contains(drillBody, `"sqlite_header_ok":true`) {
		t.Fatalf("drill failed: %d %s", code, drillBody)
	}

	// Loopback fake PBS: healthy verify -> alerts rule on backup.verify.failed -> unhealthy verify opens incident.
	if code, body := callAPI(http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "pbs-smoke", "name": "PBS Smoke", "kind": "pbs_monitor",
		"enabled": true, "interval_s": 3600, "pbs_datastore": "prod-ds",
		"pbs_base_url": fakePBS.URL, "pbs_auth_id": pbsAuthID, "pbs_auth_secret": pbsSecret,
		"pbs_stale_hours": 24, "pbs_timeout_ms": 5000,
	}); code != http.StatusCreated || strings.Contains(body, pbsSecret) {
		t.Fatalf("create pbs-smoke = %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/backups/policies/pbs-smoke/verify-pbs", map[string]any{}); code != http.StatusCreated ||
		!strings.Contains(body, `"healthy":true`) {
		t.Fatalf("healthy verify-pbs = %d %s", code, body)
	}
	if code, body := callAPI(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "backup-fail-rule", "name": "Backup Verify Failed", "enabled": true,
		"event_types": []string{backupsvc.TopicBackupVerifyFailed},
	}); code != http.StatusCreated {
		t.Fatalf("create alert rule = %d %s", code, body)
	}

	pbsHealthy.Store(false)
	if code, body := callAPI(http.MethodPost, "/api/v2/backups/policies/pbs-smoke/verify-pbs", map[string]any{}); code != http.StatusCreated ||
		!strings.Contains(body, `"healthy":false`) {
		t.Fatalf("unhealthy verify-pbs = %d %s", code, body)
	}

	incDeadline := time.Now().Add(6 * time.Second)
	incidentFound := false
	for time.Now().Before(incDeadline) {
		code, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil)
		if code == http.StatusOK && strings.Contains(incBody, backupsvc.TopicBackupVerifyFailed) {
			incidentFound = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !incidentFound {
		_, incBody := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil)
		t.Fatalf("expected alerts incident for %s, got %s", backupsvc.TopicBackupVerifyFailed, incBody)
	}

	// Verify audit logs contain zero plaintext secrets or derived archive keys.
	code, audBody := callAPI(http.MethodGet, "/api/v2/audit?limit=100", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/v2/audit = %d %s", code, audBody)
	}
	for _, sec := range []string{projSecret, pbsAuthID, pbsSecret, keyB64, keyHex} {
		if strings.Contains(audBody, sec) {
			t.Fatalf("audit log leaked secret %q", sec)
		}
	}

	if stopModulesBeforeReturn {
		for _, mName := range []string{"backup", "alerts", "echo"} {
			_, _ = callAPI(http.MethodPost, "/api/v2/modules/"+mName+"/stop", nil)
		}
	}
}
