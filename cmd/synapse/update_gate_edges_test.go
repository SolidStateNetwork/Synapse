package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/gatecheck"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestUpdateCLIFullLifecycleAndEdgeBranches(t *testing.T) {
	t.Setenv(CoreUpdateMinisignPubEnvVar, "")
	t.Setenv(CoreUpdateMinisignPubFileEnvVar, "")
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "")
	t.Setenv(CoreUpdateChannelEnvVar, "")
	stubVal := coreupdate.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil })
	runStub := func(args []string, stdout, stderr *bytes.Buffer) error {
		return runUpdateSubcommandWithValidator(context.Background(), args[1:], stdout, stderr, stubVal)
	}

	dbDir := t.TempDir()
	st, err := store.OpenDataDir(context.Background(), dbDir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	signer := newUpdateCLITestSigner(t)
	pubFile := filepath.Join(t.TempDir(), "cli.pub")
	if err := os.WriteFile(pubFile, []byte("untrusted comment: cli\n"+signer.pubTxt+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir: dbDir, Channel: coreupdate.ChannelStable, KeyRing: signer.ring,
		AllowLoopbackHTTP: true, Validator: stubVal,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Bootstrap(context.Background(), coreupdate.SlotA, []byte("v251"), "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	// Read-only status must NOT create a missing --data-dir.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if code := runMain([]string{"update", "status", "--data-dir", missingDir}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "uninitialized") {
		t.Fatalf("expected uninitialized text status, code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("update status must not create missing data-dir, err=%v", err)
	}
	out.Reset()
	if code := runMain([]string{"update", "status", "--data-dir", dbDir}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "slot=a") {
		t.Fatalf("expected initialized text status, code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	for _, args := range [][]string{
		{"update", "status", "--data-dir", dbDir, "extra"},
		{"update", "status", "--data-dir", dbDir, "--channel", "nightly"},
		{"update", "check", "--data-dir", dbDir},
		{"update", "apply", "--data-dir", dbDir},
		{"update", "rollback", "--data-dir", dbDir},
		{"update", "rollback", "--data-dir", dbDir, "--reason", "https://bad.example"},
		{"update", "rollback", "--data-dir", dbDir, "--reason", "//bad.example/path"},
		{"update", "rollback", "--data-dir", dbDir, "--reason", "bad\nreason"},
		{"update", "confirm", "--data-dir", dbDir, "--healthz-url", "http://127.0.0.1/healthz", "--timeout", "0s"},
		{"update", "confirm", "--data-dir", dbDir, "--healthz-url", "http://127.0.0.1/healthz", "--timeout", "61s"},
		{"update", "confirm", "--data-dir", dbDir, "--healthz-url", "http://public.example/healthz", "--allow-loopback-http"},
	} {
		if code := runMain(args, &out, &errBuf); code != 1 {
			t.Fatalf("args %v expected exit 1, got %d", args, code)
		}
	}

	t.Setenv(CoreUpdateMinisignPubFileEnvVar, pubFile)
	badSigSrv := newCLIReleaseServer(t, signer, "v2.5.2", coreupdate.ChannelStable, []byte("v252"), true)
	if err := runStub([]string{"update", "stage", "--data-dir", dbDir, "--manifest-url", badSigSrv.URL + "/manifest.json", "--allow-loopback-http"}, &out, &errBuf); err == nil {
		t.Fatal("tampered stage expected error")
	}
	if err := runStub([]string{"update", "check", "--data-dir", dbDir, "--manifest-url", "http://public.example/manifest.json", "--allow-loopback-http"}, &out, &errBuf); err == nil {
		t.Fatal("insecure check expected error")
	}

	relSrv := newCLIReleaseServer(t, signer, "v2.5.2", coreupdate.ChannelStable, []byte("v252"), false)
	okHealth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"synapse-core","version":"v2.5.2"}`))
	}))
	defer okHealth.Close()

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"update", "check", "--data-dir", dbDir, "--manifest-url", relSrv.URL + "/manifest.json", "--allow-loopback-http"}, "update_available=true"},
		{[]string{"update", "stage", "--data-dir", dbDir, "--manifest-url", relSrv.URL + "/manifest.json", "--allow-loopback-http"}, "staged:"},
		{[]string{"update", "apply", "--data-dir", dbDir}, "applied:"},
		{[]string{"update", "confirm", "--data-dir", dbDir, "--healthz-url", okHealth.URL + "/healthz", "--timeout", "1s", "--allow-loopback-http", "--json"}, `"mode":"watchdog"`},
		{[]string{"update", "confirm", "--data-dir", dbDir, "--healthz-url", okHealth.URL + "/healthz", "--timeout", "1s", "--allow-loopback-http"}, "mode=watchdog"},
		{[]string{"update", "confirm", "--data-dir", dbDir, "--json"}, `"mode":"manual"`},
		{[]string{"update", "stage", "--data-dir", dbDir, "--manifest-url", relSrv.URL + "/manifest.json", "--allow-loopback-http", "--json"}, `"outcome":"noop"`},
		{[]string{"update", "rollback", "--data-dir", dbDir, "--reason", "cli rollback test", "--json"}, `"restored_slot":"a"`},
	} {
		out.Reset()
		errBuf.Reset()
		if err := runStub(tc.args, &out, &errBuf); err != nil || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("args %v failed: err=%v want=%q out=%s stderr=%s", tc.args, err, tc.want, out.String(), errBuf.String())
		}
	}

	rel3 := newCLIReleaseServer(t, signer, "v2.5.3", coreupdate.ChannelStable, []byte("v253"), false)
	for _, args := range [][]string{
		{"update", "stage", "--data-dir", dbDir, "--manifest-url", rel3.URL + "/manifest.json", "--allow-loopback-http"},
		{"update", "apply", "--data-dir", dbDir, "--json"},
		{"update", "confirm", "--data-dir", dbDir},
	} {
		out.Reset()
		if err := runStub(args, &out, &errBuf); err != nil {
			t.Fatalf("args %v failed: %v stderr=%s", args, err, errBuf.String())
		}
	}
	rel4 := newCLIReleaseServer(t, signer, "v2.5.4", coreupdate.ChannelStable, []byte("v254"), false)
	badHealth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer badHealth.Close()
	if err := runStub([]string{"update", "stage", "--data-dir", dbDir, "--manifest-url", rel4.URL + "/manifest.json", "--allow-loopback-http"}, &out, &errBuf); err != nil {
		t.Fatalf("stage v2.5.4 failed: %v", err)
	}
	if err := runStub([]string{"update", "apply", "--data-dir", dbDir}, &out, &errBuf); err != nil {
		t.Fatalf("apply v2.5.4 failed: %v", err)
	}
	out.Reset()
	if err := runStub([]string{"update", "confirm", "--data-dir", dbDir, "--healthz-url", badHealth.URL + "/healthz", "--timeout", "120ms", "--allow-loopback-http", "--json"}, &out, &errBuf); err == nil || !strings.Contains(out.String(), `"rolled_back":true`) {
		t.Fatalf("expected auto-rollback rolled_back=true, err=%v out=%s", err, out.String())
	}

	// Simulate rollback_failed by corrupting previous slot binary before failing watchdog.
	if err := runStub([]string{"update", "stage", "--data-dir", dbDir, "--manifest-url", rel4.URL + "/manifest.json", "--allow-loopback-http"}, &out, &errBuf); err != nil {
		t.Fatalf("re-stage v2.5.4 failed: %v", err)
	}
	if err := runStub([]string{"update", "apply", "--data-dir", dbDir}, &out, &errBuf); err != nil {
		t.Fatalf("re-apply v2.5.4 failed: %v", err)
	}
	prevBin := filepath.Join(dbDir, coreupdate.RootDirName, coreupdate.SlotsDirName, "slot-b", coreupdate.BinaryName)
	_ = os.WriteFile(prevBin, []byte("corrupted"), 0o600)
	out.Reset()
	if err := runStub([]string{"update", "confirm", "--data-dir", dbDir, "--healthz-url", badHealth.URL + "/healthz", "--timeout", "120ms", "--allow-loopback-http", "--json"}, &out, &errBuf); err == nil || !strings.Contains(out.String(), `"reason_class":"rollback_failed"`) {
		t.Fatalf("expected rollback_failed JSON, err=%v out=%s", err, out.String())
	}

	if code := runMain([]string{"update", "confirm", "--data-dir", t.TempDir()}, &out, &errBuf); code != 1 {
		t.Fatalf("confirm uninit expected exit 1, got %d", code)
	}
	_ = os.WriteFile(filepath.Join(dbDir, coreupdate.RootDirName, coreupdate.StateFileName), []byte("{bad"), 0o600)
	if code := runMain([]string{"update", "status", "--data-dir", dbDir}, &out, &errBuf); code != 1 {
		t.Fatalf("corrupt status expected exit 1, got %d", code)
	}

	// Helper & sentinel parity assertions
	for _, tc := range []struct {
		err  error
		want string
	}{
		{coreupdate.ErrInvalidConfig, "invalid_config"},
		{coreupdate.ErrNoEligibleRelease, "no_eligible_release"},
		{coreupdate.ErrMinVersionNotMet, "min_version_not_met"},
		{coreupdate.ErrDownloadTooLarge, "download_too_large"},
		{coreupdate.ErrPathViolation, "path_violation"},
		{coreupdate.ErrCorruptState, "corrupt_state"},
		{coreupdate.ErrUpstreamHTTP, "upstream_http_error"},
	} {
		if rc, _ := classifyUpdateCLIError(tc.err); rc != tc.want {
			t.Fatalf("sentinel %v expected %s, got %s", tc.err, tc.want, rc)
		}
	}
	if cliOutcomeForReasonClass("internal_error") != "failed" || cliOutcomeForReasonClass("rollback_failed") != "failed" || cliOutcomeForReasonClass("invalid_reason") != "rejected" {
		t.Fatal("unexpected cliOutcomeForReasonClass mapping")
	}
	if sanitizeCoreUpdateCLIError(coreupdate.ErrLockBusy) == nil || cliLowerHex64("bad") != "" || cliLowerHex64(strings.Repeat("Z", 64)) != "" || cliUpperHex16("bad") != "" || cliUpperHex16(strings.Repeat("z", 16)) != "" {
		t.Fatal("unexpected sanitizer helper result")
	}
	if !cliHasControlOrFormat(string([]byte{0xff})) {
		t.Fatal("expected invalid UTF-8 to fail cliHasControlOrFormat")
	}
	var warnBuf bytes.Buffer
	logUpdatePersistWarning(&warnBuf, "test warning")
	if !strings.Contains(warnBuf.String(), "test warning") {
		t.Fatalf("expected warning in buffer, got %q", warnBuf.String())
	}
	logUpdatePersistWarning(nil, "test warning nil stderr")
	corruptDBDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(corruptDBDir, "synapse.db"), []byte("not-a-sqlite-db"), 0o600)
	persistUpdateEventIfDBExists(context.Background(), &warnBuf, corruptDBDir, store.CoreUpdateEvent{Action: "check", Outcome: "rejected"}, "rejected", "test")
	if _, err := resolveDataDirReadOnly(""); err != nil {
		t.Fatalf("resolveDataDirReadOnly empty failed: %v", err)
	}
	if got := cliSafeASCII("x\néy"+strings.Repeat("z", 10), 4); len(got) != 4 || strings.Contains(got, "\n") || strings.Contains(got, "é") {
		t.Fatalf("unexpected cliSafeASCII: %q", got)
	}
}

func TestGateCLIEdgeBranches(t *testing.T) {
	dataDir := t.TempDir()
	var out, errBuf bytes.Buffer
	for _, args := range [][]string{
		{"gate", "status", "--data-dir", dataDir, "extra"},
		{"gate", "status", "--data-dir", dataDir, "--limit", "0"},
		{"gate", "export", "--data-dir", dataDir, "--evaluation-id", "gate-missing-1"},
	} {
		if code := runMain(args, &out, &errBuf); code != 1 {
			t.Fatalf("args %v expected exit 1, got %d", args, code)
		}
	}
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	tracksRaw, _ := json.Marshal([]gatecheck.TrackReport{{ID: "t1", Verdict: gatecheck.VerdictBlocked, ReasonCodes: []string{"r1"}}})
	row := store.ReplacementGateEvaluation{
		ID: "gate-invalid-cli", OverallVerdict: gatecheck.VerdictBlocked, ReadyTracks: 0, BlockedTracks: 8,
		ShadowDaysTarget: 14, PanicShadowDaysTarget: 28, StandbyDaysTarget: 30, AdvisoryEstimateE16: true, OwnerSignoffRequired: true,
		AuditChainValid: false, AuditEntryCount: 1, TracksJSON: string(tracksRaw), ReportSHA256: strings.Repeat("a", 64), Actor: "cli:test", EvaluatedAt: "2026-12-26T00:00:00Z",
	}
	if err := st.AppendReplacementGateEvaluation(context.Background(), &row); err != nil {
		t.Fatal(err)
	}
	st.Close()

	out.Reset()
	if code := runMain([]string{"gate", "status", "--data-dir", dataDir, "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "gate-invalid-cli") {
		t.Fatalf("gate status expected persisted row, code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	out.Reset()
	if code := runMain([]string{"gate", "export", "--data-dir", dataDir, "--evaluation-id", "gate-invalid-cli", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "audit_chain_invalid") {
		t.Fatalf("gate export expected audit_chain_invalid, code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
}
