package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func buildSynapseBinary(t *testing.T, outPath, ver string) []byte {
	t.Helper()
	cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+ver, "-o", outPath, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s failed: %v\n%s", ver, err, string(out))
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func runBin(t *testing.T, bin string, env []string, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), env...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return out.String(), errBuf.String(), err
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func freeSmokeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestUpdateAndGateCompiledBinarySmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary smoke test in -short mode")
	}
	tmp := t.TempDir()
	binV1Path := filepath.Join(tmp, "synapse-v1")
	binV2Path := filepath.Join(tmp, "synapse-v2")
	binBadPath := filepath.Join(tmp, "synapse-bad")

	binV1 := buildSynapseBinary(t, binV1Path, "v2.5.1")
	binV2 := buildSynapseBinary(t, binV2Path, "v2.5.2")
	binBad := buildSynapseBinary(t, binBadPath, "v9.9.9")

	signer := newUpdateCLITestSigner(t)
	dataDir := t.TempDir()
	pubFile := filepath.Join(tmp, "release.pub")
	if err := os.WriteFile(pubFile, []byte("untrusted comment: smoke\n"+signer.pubTxt+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Start compiled v1 server briefly to seed synapse.db, master key, setup token, and RBAC users.
	addr := freeSmokeLoopbackAddr(t)
	baseURL := "http://" + addr
	serverEnv := []string{
		CoreUpdateMinisignPubFileEnvVar + "=" + pubFile,
		CoreUpdateAllowLoopbackEnvVar + "=1",
		CoreUpdateChannelEnvVar + "=stable",
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvCmd := exec.CommandContext(srvCtx, binV1Path, "--listen", addr, "--data-dir", dataDir, "--modules", "none")
	srvCmd.Env = append(os.Environ(), serverEnv...)
	var srvOut, srvErr safeBuffer
	srvCmd.Stdout = &srvOut
	srvCmd.Stderr = &srvErr
	srvCmd.WaitDelay = 2 * time.Second
	if err := srvCmd.Start(); err != nil {
		srvCancel()
		t.Fatal(err)
	}
	stopped := false
	stopServer := func() {
		if stopped {
			return
		}
		stopped = true
		srvCancel()
		_ = srvCmd.Wait()
	}
	t.Cleanup(stopServer)

	// Wait for /healthz
	httpClient := &http.Client{Timeout: 5 * time.Second}
	var healthy bool
	for range 150 {
		resp, err := httpClient.Get(baseURL + "/healthz")
		if err == nil {
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				healthy = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !healthy {
		stopServer()
		t.Fatalf("compiled server did not become healthy; stderr=%s", srvErr.String())
	}

	// Read setup token & record byte-for-byte hashes of protected key/token files.
	setupTokBytes, err := os.ReadFile(filepath.Join(dataDir, ".synapse-setup.token"))
	if err != nil {
		t.Fatal(err)
	}
	setupTok := strings.TrimSpace(string(setupTokBytes))
	masterKeyPath := filepath.Join(dataDir, ".synapse-master.key")
	setupTokPath := filepath.Join(dataDir, ".synapse-setup.token")
	masterHashBefore := sha256File(t, masterKeyPath)
	_ = setupTokPath

	// Setup admin + create operator + login operator via live HTTP.
	doLive := func(method, path string, body any, cookie *http.Cookie, headers map[string]string) (*http.Response, string) {
		var r io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			r = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, baseURL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	sResp, sBody := doLive(http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": setupTok, "username": "admin", "password": "SmokeAdmin!2026Long",
	}, nil, nil)
	if sResp.StatusCode != http.StatusOK {
		t.Fatalf("live setup failed: %d %s", sResp.StatusCode, sBody)
	}
	var adminC *http.Cookie
	for _, c := range sResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			adminC = c
		}
	}
	var sJSON struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal([]byte(sBody), &sJSON)
	admH := map[string]string{auth.CSRFHeaderName: sJSON.CSRFToken}

	oResp, oBody := doLive(http.MethodPost, "/api/v2/auth/users", map[string]any{
		"username": "ops", "password": "SmokeOperator!2026", "role": auth.RoleOperator,
	}, adminC, admH)
	if oResp.StatusCode != http.StatusCreated && oResp.StatusCode != http.StatusOK {
		t.Fatalf("create operator failed: %d %s", oResp.StatusCode, oBody)
	}
	lResp, lBody := doLive(http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "ops", "password": "SmokeOperator!2026",
	}, nil, nil)
	if lResp.StatusCode != http.StatusOK {
		t.Fatalf("operator login failed: %d %s", lResp.StatusCode, lBody)
	}
	var opC *http.Cookie
	for _, c := range lResp.Cookies() {
		if c.Name == auth.SessionCookieName {
			opC = c
		}
	}
	var lJSON struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal([]byte(lBody), &lJSON)

	// Scenario 6: Live HTTP RBAC + raw export attachment headers.
	if r, _ := doLive(http.MethodGet, "/api/v2/core-update", nil, nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth core-update expected 401, got %d", r.StatusCode)
	}
	if r, _ := doLive(http.MethodGet, "/api/v2/core-update", nil, opC, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("operator GET core-update expected 200, got %d", r.StatusCode)
	}
	if r, _ := doLive(http.MethodPost, "/api/v2/core-update/apply", map[string]any{}, opC, map[string]string{auth.CSRFHeaderName: lJSON.CSRFToken}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("operator POST core-update expected 403, got %d", r.StatusCode)
	}
	if r, _ := doLive(http.MethodPost, "/api/v2/core-update/apply", map[string]any{}, adminC, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF expected 403, got %d", r.StatusCode)
	}
	if r, _ := doLive(http.MethodGet, "/api/v2/gates", nil, opC, map[string]string{"Authorization": "Bearer smoke-tok"}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bearer header expected 401, got %d", r.StatusCode)
	}
	exR, _ := doLive(http.MethodGet, "/api/v2/gates/export?format=markdown", nil, opC, nil)
	if exR.StatusCode != http.StatusOK || exR.Header.Get("X-Content-Type-Options") != "nosniff" || exR.Header.Get("Cache-Control") != "no-store" || !strings.Contains(exR.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("bad export headers: code=%d headers=%v", exR.StatusCode, exR.Header)
	}

	// Bootstrap slot A with compiled v1 binary.
	mgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir: dataDir, Channel: coreupdate.ChannelStable, KeyRing: signer.ring,
		AllowLoopbackHTTP: true, PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Bootstrap(context.Background(), coreupdate.SlotA, binV1, "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}

	// Scenario 4: Tampered signature rejected cleanly (422 via HTTP, exit 1 via CLI).
	badSigSrv := newCLIReleaseServer(t, signer, "v2.5.2", coreupdate.ChannelStable, binV2, true)
	tResp, tBody := doLive(http.MethodPost, "/api/v2/core-update/stage", map[string]any{
		"manifest_url": badSigSrv.URL + "/manifest.json", "channel": "stable",
	}, adminC, admH)
	if tResp.StatusCode != http.StatusUnprocessableEntity || strings.Contains(tBody, badSigSrv.URL) {
		t.Fatalf("tampered sig HTTP expected sanitized 422, got %d: %s", tResp.StatusCode, tBody)
	}
	if _, eStr, cliErr := runBin(t, binV1Path, serverEnv, "update", "stage", "--data-dir", dataDir, "--manifest-url", badSigSrv.URL+"/manifest.json", "--pubkey-file", pubFile, "--allow-loopback-http"); cliErr == nil || strings.Contains(eStr, badSigSrv.URL) {
		t.Fatalf("tampered sig CLI expected sanitized failure, err=%v stderr=%s", cliErr, eStr)
	}

	// Scenario 2: Failing candidate self-test (--version mismatch v9.9.9 vs v2.5.2) rejected pre-switch.
	badCandSrv := newCLIReleaseServer(t, signer, "v2.5.2", coreupdate.ChannelStable, binBad, false)
	if _, eStr, cliErr := runBin(t, binV1Path, serverEnv, "update", "stage", "--data-dir", dataDir, "--manifest-url", badCandSrv.URL+"/manifest.json", "--pubkey-file", pubFile, "--allow-loopback-http"); cliErr == nil || strings.Contains(eStr, badCandSrv.URL) {
		t.Fatalf("bad candidate CLI expected failure, err=%v stderr=%s", cliErr, eStr)
	}
	if st, err := mgr.Status(); err != nil || st.ActiveSlot != coreupdate.SlotA || st.StagedSlot != "" {
		t.Fatalf("slot should be clean after failed candidate, got st=%+v err=%v", st, err)
	}

	// Scenario 1: Happy path stage -> apply -> confirm with real compiled v2 binary.
	goodSrv := newCLIReleaseServer(t, signer, "v2.5.2", coreupdate.ChannelStable, binV2, false)
	for _, args := range [][]string{
		{"update", "stage", "--data-dir", dataDir, "--manifest-url", goodSrv.URL + "/manifest.json", "--pubkey-file", pubFile, "--allow-loopback-http", "--json"},
		{"update", "apply", "--data-dir", dataDir, "--json"},
		{"update", "confirm", "--data-dir", dataDir, "--json"},
	} {
		if out, errStr, err := runBin(t, binV1Path, serverEnv, args...); err != nil {
			t.Fatalf("cli %v failed: %v out=%s err=%s", args, err, out, errStr)
		}
	}
	if st, err := mgr.Status(); err != nil || st.ActiveSlot != coreupdate.SlotB || st.ActiveVersion != "v2.5.2" || st.PendingConfirmation {
		t.Fatalf("unexpected confirmed state: st=%+v err=%v", st, err)
	}

	// Scenario 3: apply -> failing /healthz watchdog -> automatic rollback.
	badHealth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer badHealth.Close()
	// Re-stage v2.5.2 onto a DB-less dir to assert byte-for-byte preservation of synapse.db, master key, and setup token during ConfirmOrRollback.
	isoDir := t.TempDir()
	isoDB := filepath.Join(isoDir, "synapse.db")
	isoKey := filepath.Join(isoDir, ".synapse-master.key")
	isoTok := filepath.Join(isoDir, ".synapse-setup.token")
	for p, b := range map[string][]byte{isoDB: []byte("iso-db"), isoKey: []byte("iso-key"), isoTok: []byte("iso-tok")} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	isoDBBefore, isoKeyBefore, isoTokBefore := sha256File(t, isoDB), sha256File(t, isoKey), sha256File(t, isoTok)
	isoMgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir: isoDir, Channel: coreupdate.ChannelStable, KeyRing: signer.ring,
		AllowLoopbackHTTP: true, PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := isoMgr.Bootstrap(context.Background(), coreupdate.SlotA, binV1, "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := isoMgr.Stage(context.Background(), goodSrv.URL+"/manifest.json", coreupdate.ChannelStable); err != nil {
		t.Fatal(err)
	}
	if _, err := isoMgr.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	wbRes, _ := isoMgr.ConfirmOrRollback(context.Background(), badHealth.URL+"/healthz", 120*time.Millisecond)
	if !wbRes.RolledBack {
		t.Fatalf("expected isolated auto rollback, got %+v", wbRes)
	}
	if sha256File(t, isoDB) != isoDBBefore || sha256File(t, isoKey) != isoKeyBefore || sha256File(t, isoTok) != isoTokBefore {
		t.Fatal("protected files modified during watchdog auto-rollback")
	}
	// Live master key untouched byte-for-byte (one-time setup token was consumed by /api/v2/auth/setup).
	if sha256File(t, masterKeyPath) != masterHashBefore {
		t.Fatal("live master key modified")
	}

	// Also verify compiled CLI confirm --healthz-url triggers automatic rollback on failing /healthz.
	cliWDDir := t.TempDir()
	cliWDMgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir: cliWDDir, Channel: coreupdate.ChannelStable, KeyRing: signer.ring,
		AllowLoopbackHTTP: true, PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cliWDMgr.Bootstrap(context.Background(), coreupdate.SlotA, binV1, "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := cliWDMgr.Stage(context.Background(), goodSrv.URL+"/manifest.json", coreupdate.ChannelStable); err != nil {
		t.Fatal(err)
	}
	if _, err := cliWDMgr.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	wdOut, wdErr, wdRunErr := runBin(t, binV1Path, serverEnv, "update", "confirm", "--data-dir", cliWDDir, "--healthz-url", badHealth.URL+"/healthz", "--timeout", "120ms", "--allow-loopback-http", "--json")
	if wdRunErr == nil || !strings.Contains(wdOut, `"rolled_back":true`) {
		t.Fatalf("compiled CLI watchdog rollback failed: err=%v out=%s stderr=%s", wdRunErr, wdOut, wdErr)
	}

	// Scenario 5: synapse gate evaluate --persist & export exit 0 even when blocked.
	gOut, gErr, err := runBin(t, binV1Path, serverEnv, "gate", "evaluate", "--data-dir", dataDir, "--persist")
	if err != nil || !strings.Contains(gOut, `"overall_verdict": "blocked"`) {
		t.Fatalf("gate evaluate failed: err=%v out=%s stderr=%s", err, gOut, gErr)
	}
	gxOut, gxErr, err := runBin(t, binV1Path, serverEnv, "gate", "export", "--data-dir", dataDir, "--format", "markdown")
	if err != nil || !strings.Contains(gxOut, "cutover_allowed: false") {
		t.Fatalf("gate export markdown failed: err=%v out=%s stderr=%s", err, gxOut, gxErr)
	}

	// Stop live server before opening DB for leak scan + --verify-audit.
	stopServer()

	// Scenario 7: --verify-audit returns valid:true.
	vaOut, vaErr, err := runBin(t, binV1Path, serverEnv, "--data-dir", dataDir, "--verify-audit")
	if err != nil || !strings.Contains(vaOut, `"valid":true`) {
		t.Fatalf("--verify-audit failed: err=%v out=%s stderr=%s", err, vaOut, vaErr)
	}

	// Scenario 8: zero leaked keys/tokens/URLs in DB events, audit_logs, stdout, and stderr.
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	evs, err := st.ListCoreUpdateEvents(context.Background(), "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	evJSON, _ := json.Marshal(evs)
	auditRows, err := st.ReaderDB().QueryContext(context.Background(), `SELECT action, target, status, summary, details_json FROM audit_logs`)
	if err != nil {
		t.Fatal(err)
	}
	var auditBuf strings.Builder
	for auditRows.Next() {
		var act, tgt, sts, sum, det string
		if err := auditRows.Scan(&act, &tgt, &sts, &sum, &det); err != nil {
			t.Fatal(err)
		}
		auditBuf.WriteString(act + " " + tgt + " " + sts + " " + sum + " " + det + "\n")
	}
	_ = auditRows.Close()
	leaks := []string{setupTok, signer.pubTxt, goodSrv.URL, badSigSrv.URL, badCandSrv.URL, badHealth.URL}
	for _, needle := range leaks {
		for label, hay := range map[string]string{
			"events": string(evJSON), "audit_logs": auditBuf.String(),
			"server_stdout": srvOut.String(), "server_stderr": srvErr.String(),
			"wd_out": wdOut, "wd_err": wdErr,
			"gate_out": gOut + gxOut, "gate_err": gErr + gxErr,
			"verify_out": vaOut, "verify_err": vaErr,
		} {
			if strings.Contains(hay, needle) {
				t.Fatalf("secret/URL leaked in %s: matched %q", label, needle)
			}
		}
	}
}
