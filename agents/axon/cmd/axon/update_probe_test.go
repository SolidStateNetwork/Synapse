package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

func TestUpdateHardeningBranches(t *testing.T) {
	tmp := t.TempDir()
	okSHA := sha256.Sum256([]byte("x"))
	hexSHA := hex.EncodeToString(okSHA[:])
	nowStr := time.Now().UTC().Format(time.RFC3339)

	// readStagedPlan field validations
	badPlans := []stagedPlan{
		{FromSlot: "z", TargetSlot: "b"},
		{FromSlot: "a", TargetSlot: "a"},
		{FromSlot: "a", TargetSlot: "b", FromSHA256: "bad"},
		{FromSlot: "a", TargetSlot: "b", FromSHA256: hexSHA, TargetSHA256: "bad"},
		{FromSlot: "a", TargetSlot: "b", FromSHA256: hexSHA, TargetSHA256: hexSHA, FromVersion: "", TargetVersion: "v2"},
		{FromSlot: "a", TargetSlot: "b", FromSHA256: hexSHA, TargetSHA256: hexSHA, FromVersion: "v1", TargetVersion: "v2", CheckpointID: "bad"},
		{FromSlot: "a", TargetSlot: "b", FromSHA256: hexSHA, TargetSHA256: hexSHA, FromVersion: "v1", TargetVersion: "v2", CheckpointID: "chk-axon-1", StagedAt: "nope"},
	}
	for i, bp := range badPlans {
		_ = writeStagedPlanAtomic(tmp, bp)
		if _, err := readStagedPlan(tmp); err == nil {
			t.Fatalf("badPlan %d unexpectedly accepted", i)
		}
	}

	// validateUpdaterSubdirs rejects symlinked slots/
	symRoot := filepath.Join(tmp, "symroot")
	_ = os.MkdirAll(symRoot, 0o700)
	_ = os.Symlink(t.TempDir(), filepath.Join(symRoot, "slots"))
	if err := validateUpdaterSubdirs(symRoot); err == nil {
		t.Fatal("expected symlinked slots/ to be rejected")
	}

	// loadAxonMinisignKeyRing empty path & invalid key file
	if _, err := loadAxonMinisignKeyRing(nil, []string{"   "}); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("empty keyfile path err=%v", err)
	}
	badPub := filepath.Join(tmp, "bad.pub")
	_ = os.WriteFile(badPub, []byte("invalid-key"), 0o600)
	if _, err := loadAxonMinisignKeyRing(nil, []string{badPub}); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("invalid keyfile err=%v", err)
	}

	// Verify rejects symlink artifact and zero-byte artifact
	pair := newTestMinisignPair(t)
	pubFile := filepath.Join(tmp, "p.pub")
	sigFile := filepath.Join(tmp, "s.minisig")
	realBin := filepath.Join(tmp, "real.bin")
	_ = os.WriteFile(realBin, []byte("abc"), 0o755)
	_ = os.WriteFile(pubFile, []byte(pair.pubTxt), 0o600)
	_ = os.WriteFile(sigFile, []byte(pair.sign(t, "ED", []byte("abc"), "tc")), 0o600)
	symBin := filepath.Join(tmp, "sym.bin")
	_ = os.Symlink(realBin, symBin)
	ring, _ := loadAxonMinisignKeyRing(nil, []string{pubFile})
	if err := newAxonSigVerifier(ring, sigFile, "", nil, 0).Verify(context.Background(), symBin, ""); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("symlink artifact err=%v want ErrSignatureInvalid", err)
	}
	emptyBin := filepath.Join(tmp, "empty.bin")
	_ = os.WriteFile(emptyBin, nil, 0o755)
	if err := newAxonSigVerifier(ring, sigFile, "", nil, 0).Verify(context.Background(), emptyBin, ""); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("empty artifact err=%v want ErrSignatureInvalid", err)
	}

	// fetchSig empty body & invalid URL
	emptySigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer emptySigSrv.Close()
	tp, _ := prepareUpdateTransport(emptySigSrv.URL+"/s.minisig", "", true, nil, 2*time.Second)
	if err := newAxonSigVerifier(ring, "", tp.effectiveURL, tp.client, 2*time.Second).Verify(context.Background(), realBin, ""); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("empty remote sig err=%v", err)
	}

	// diagnosticsTunnelProbe error branches: cancelled ctx, no targets, bad CA, bad keypair
	cfgDir := filepath.Join(tmp, "probe-cfg")
	_ = os.MkdirAll(cfgDir, 0o700)
	_, stop := seedMTLS13Fixture(t, cfgDir)
	stop()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := diagnosticsTunnelProbe(cfgDir).Probe(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled probe err=%v want context.Canceled", err)
	}
	noTargetCfg := filepath.Join(tmp, "no-target")
	_ = os.MkdirAll(noTargetCfg, 0o700)
	_ = os.WriteFile(filepath.Join(noTargetCfg, "config.json"), []byte(`{"node_id":"n"}`), 0o600)
	if err := diagnosticsTunnelProbe(noTargetCfg).Probe(context.Background()); !errors.Is(err, updater.ErrProbeFatal) {
		t.Fatalf("no target probe err=%v want ErrProbeFatal", err)
	}
	_ = os.WriteFile(filepath.Join(cfgDir, "ca.crt"), []byte("not-pem"), 0o600)
	if err := diagnosticsTunnelProbe(cfgDir).Probe(context.Background()); !errors.Is(err, updater.ErrProbeFatal) {
		t.Fatalf("bad CA probe err=%v want ErrProbeFatal", err)
	}
	_ = os.Remove(filepath.Join(cfgDir, "ca.crt"))
	if err := diagnosticsTunnelProbe(cfgDir).Probe(context.Background()); !errors.Is(err, updater.ErrProbeFatal) {
		t.Fatalf("missing CA probe err=%v want ErrProbeFatal", err)
	}

	// downloadAndVerifyToSlot Content-Length > max, signature mismatch, validator failure
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "999999999999")
		w.WriteHeader(http.StatusOK)
	}))
	defer bigSrv.Close()
	bigTP, _ := prepareUpdateTransport(bigSrv.URL+"/big", "", true, nil, 2*time.Second)
	if err := downloadAndVerifyToSlot(context.Background(), bigTP, filepath.Join(tmp, "out"), filepath.Join(tmp, "slot"), hexSHA, "v2", nil, nil); !errors.Is(err, updater.ErrDownloadTooLarge) {
		t.Fatalf("big Content-Length err=%v want ErrDownloadTooLarge", err)
	}

	// promoteStagedPlan pending confirmation, missing checkpoint, bad staged sig, corrupt binary
	rootDir := filepath.Join(tmp, "prom-root")
	v1Bytes, _ := writeFakeAxonScript(t, tmp, "pv1", "v1.0.0")
	v2Bytes, v2SHA := writeFakeAxonScript(t, tmp, "pv2", "v2.0.0")
	mgr, _ := updater.NewManager(updater.Config{RootDir: rootDir})
	st, _ := mgr.Bootstrap(context.Background(), updater.SlotA, v1Bytes, "v1.0.0")
	slotB, _ := updater.SlotBinaryPath(rootDir, updater.SlotB)
	_ = os.MkdirAll(filepath.Dir(slotB), 0o750)
	_ = os.WriteFile(slotB, v2Bytes, 0o755)
	cpID := "chk-axon-20261226T000001Z-123456"
	goodPlan := stagedPlan{
		FromSlot: st.ActiveSlot, FromSHA256: st.ActiveSHA256, FromVersion: st.ActiveVersion,
		TargetSlot: updater.SlotB, TargetSHA256: v2SHA, TargetVersion: "v2.0.0",
		CheckpointID: cpID, StagedAt: nowStr,
	}
	_ = writeStagedPlanAtomic(rootDir, goodPlan)
	var outBuf, errBuf bytes.Buffer
	okHooks := updateHooks{Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil })}
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("missing checkpoint exit=%d want 1", code)
	}
	cpBytes, _ := json.Marshal(updater.Checkpoint{
		CheckpointID: cpID, ActiveSlot: st.ActiveSlot, ActiveSHA256: st.ActiveSHA256,
		ActiveVersion: st.ActiveVersion, TargetVersion: "v2.0.0", TargetSHA256: v2SHA, CreatedAt: nowStr,
	})
	_ = os.WriteFile(filepath.Join(rootDir, "checkpoints", cpID+".json"), cpBytes, 0o600)
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir, "--pubkey-file", pubFile, "--sig-file", sigFile}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("promote bad sig exit=%d want 1", code)
	}
	_ = os.WriteFile(slotB, []byte("tampered"), 0o755)
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("promote corrupt digest exit=%d want 1", code)
	}
	// bad keypair in probe
	badKeyCfg := filepath.Join(tmp, "bad-key-cfg")
	_ = os.MkdirAll(badKeyCfg, 0o700)
	_, stop2 := seedMTLS13Fixture(t, badKeyCfg)
	stop2()
	_ = os.WriteFile(filepath.Join(badKeyCfg, "node.key"), []byte("bad-key"), 0o600)
	if err := diagnosticsTunnelProbe(badKeyCfg).Probe(context.Background()); !errors.Is(err, updater.ErrProbeFatal) {
		t.Fatalf("bad keypair probe err=%v want ErrProbeFatal", err)
	}
	// text mode status & empty readBoundedRegular
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", filepath.Join(tmp, "newroot"), "--json=false"}, &outBuf, &errBuf, okHooks); code != 0 {
		t.Fatalf("text status exit=%d", code)
	}
	if _, err := readBoundedRegular(emptyBin, 100); err == nil {
		t.Fatal("expected empty readBoundedRegular error")
	}

	// downloadAndVerifyToSlot bad sig & bad validator
	okBin := []byte("valid-dl-payload")
	okBinSum := sha256.Sum256(okBin)
	okBinHex := hex.EncodeToString(okBinSum[:])
	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(okBin)
	}))
	defer dlSrv.Close()
	dlTP, _ := prepareUpdateTransport(dlSrv.URL+"/b", "", true, nil, 2*time.Second)
	badSigV := newAxonSigVerifier(ring, sigFile, "", nil, 0)
	if err := downloadAndVerifyToSlot(context.Background(), dlTP, filepath.Join(tmp, "o2"), filepath.Join(tmp, "s2"), okBinHex, "v2", badSigV, okHooks.Validator); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("dl bad sig err=%v want ErrSignatureInvalid", err)
	}
	badVal := updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return errors.New("boom") })
	if err := downloadAndVerifyToSlot(context.Background(), dlTP, filepath.Join(tmp, "o3"), filepath.Join(tmp, "s3"), okBinHex, "v2", nil, badVal); !errors.Is(err, updater.ErrCandidateValidation) {
		t.Fatalf("dl bad validator err=%v want ErrCandidateValidation", err)
	}

	// promoteStagedPlan pending confirmation & direct stage validator failure
	_ = updater.WriteStateAtomic(rootDir, updater.UpdateState{
		ActiveSlot: updater.SlotB, PreviousSlot: updater.SlotA,
		ActiveSHA256: v2SHA, ActiveVersion: "v2.0.0",
		PreviousSHA256: st.ActiveSHA256, PreviousVersion: st.ActiveVersion,
		PendingConfirmation: true, CheckpointID: cpID, UpdatedAt: nowStr,
	})
	_ = updater.WriteCurrentPointer(rootDir, updater.SlotB, updater.PointerModeAuto)
	_ = os.WriteFile(slotB, v2Bytes, 0o755)
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("promote pending exit=%d want 1", code)
	}
	// Reset to clean state and trigger stage bad validator + direct apply no-op + apply symlink root
	_ = updater.WriteStateAtomic(rootDir, updater.UpdateState{
		ActiveSlot: updater.SlotB, ActiveSHA256: v2SHA, ActiveVersion: "v2.0.0", UpdatedAt: nowStr,
	})
	if code := runUpdateWithIO(context.Background(), []string{
		"stage", "--root-dir", rootDir, "--url", dlSrv.URL + "/b", "--sha256", okBinHex,
		"--target-version", "v3.0.0", "--allow-loopback-http",
	}, &outBuf, &errBuf, updateHooks{Validator: badVal}); code != 1 {
		t.Fatalf("stage bad validator exit=%d want 1", code)
	}
	if code := runUpdateWithIO(context.Background(), []string{
		"apply", "--root-dir", rootDir, "--url", dlSrv.URL + "/b", "--sha256", v2SHA,
		"--target-version", "v2.0.0", "--allow-loopback-http",
	}, &outBuf, &errBuf, okHooks); code != 0 {
		t.Fatalf("direct apply no_op exit=%d err=%s", code, errBuf.String())
	}
	// Missing --url with invalid --root-dir triggers newUpdaterManager/parse errors cleanly
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", "   "}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("blank root-dir exit=%d want 1", code)
	}
	// promoteStagedPlan where WriteStateAtomic rollback path is checked + bad staged-plan symlink
	_ = os.Remove(filepath.Join(rootDir, stagedPlanFileName))
	_ = os.Symlink(filepath.Join(tmp, "real.bin"), filepath.Join(rootDir, stagedPlanFileName))
	outBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 0 {
		t.Fatalf("status with symlink staged-plan exit=%d", code)
	}
	if !bytes.Contains(outBuf.Bytes(), []byte("staged_plan_error")) {
		t.Fatalf("expected staged_plan_error for symlink plan: %s", outBuf.String())
	}

	// Extra edge coverage: parseAxonMinisignSig bad alg & bad global sig len, empty rootDir confirm/rollback
	if _, err := parseAxonMinisignSig([]byte("untrusted comment: x\n" +
		"WFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFg=\n" +
		"trusted comment: y\nAAAA\n")); err == nil {
		t.Fatal("expected bad alg error")
	}
	if code := runUpdateWithIO(context.Background(), []string{"stage", "--root-dir", filepath.Join(tmp, "uninit"), "--url", dlSrv.URL + "/b", "--sha256", okBinHex, "--target-version", "v3.0.0", "--allow-loopback-http"}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("stage uninit exit=%d want 1", code)
	}
	// Watchdog timeout auto-rollback returns exit 1 with rolled_back=true
	toutRoot := filepath.Join(tmp, "tout")
	toutMgr, _ := updater.NewManager(updater.Config{RootDir: toutRoot, PollInterval: 5 * time.Millisecond})
	_, _ = toutMgr.Bootstrap(context.Background(), updater.SlotA, v1Bytes, "v1.0.0")
	_ = runUpdateWithIO(context.Background(), []string{
		"apply", "--root-dir", toutRoot, "--url", dlSrv.URL + "/b", "--sha256", okBinHex,
		"--target-version", "v2.0.0", "--allow-loopback-http",
	}, &outBuf, &errBuf, okHooks)
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{
		"confirm", "--root-dir", toutRoot, "--timeout", "30ms",
	}, &outBuf, &errBuf, updateHooks{
		Probe: updater.TunnelProbeFunc(func(_ context.Context) error { return errors.New("transient") }),
	}); code != 1 || !bytes.Contains(errBuf.Bytes(), []byte(`"rolled_back": true`)) {
		t.Fatalf("timeout rollback failed: code=%d err=%s", code, errBuf.String())
	}
	// apply --url with bad bootstrap file returns error
	if code := runUpdateWithIO(context.Background(), []string{
		"stage", "--root-dir", filepath.Join(tmp, "badboot"), "--bootstrap-from", filepath.Join(tmp, "missing"),
		"--url", dlSrv.URL + "/b", "--sha256", okBinHex, "--target-version", "v3.0.0", "--allow-loopback-http",
	}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("stage bad bootstrap exit=%d want 1", code)
	}
	// makeRestartTrigger actually executes when restartSystemd=false returns nil
	if rt := makeRestartTrigger(updateOpts{}, updateHooks{}); rt != nil {
		t.Fatal("expected nil restart trigger")
	}
}
