package updater

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setupSwitchedManager(
	t *testing.T,
	onRestart func(ctx context.Context, slot, ver string) error,
) (*Manager, string, identitySnapshot, string) {
	t.Helper()
	root := t.TempDir()
	idSnap := seedIdentityFiles(t, root)

	binV1 := []byte("axon-v2.5.1-stable")
	binV2 := []byte("axon-v3.0.0-broken-tunnel")
	shaV1 := sha256HexBytes(binV1)
	shaV2 := sha256HexBytes(binV2)

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(binV2)
	}))
	t.Cleanup(tlsSrv.Close)

	var trigger RestartTrigger
	if onRestart != nil {
		trigger = RestartTriggerFunc(onRestart)
	}

	mgr, err := NewManager(Config{
		RootDir:         root,
		HTTPClient:      tlsSrv.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
		RestartTrigger:  trigger,
		PollInterval:    2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, binV1, "v2.5.1"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/axon",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	}); err != nil {
		t.Fatalf("StageAndSwitch: %v", err)
	}
	return mgr, root, idSnap, shaV1
}

func TestWatchdogConfirmAfterTransientProbeRetry(t *testing.T) {
	t.Parallel()

	mgr, root, idSnap, _ := setupSwitchedManager(t, nil)
	var attempts atomic.Int32

	res, err := mgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		if attempts.Add(1) < 3 {
			return errors.New("mTLS handshake still dialing")
		}
		return nil
	}), 2*time.Second)
	if err != nil {
		t.Fatalf("ConfirmOrRollback error: %v", err)
	}
	if !res.Confirmed || res.RolledBack || res.NoPendingUpdate || res.ActiveSlot != SlotB {
		t.Fatalf("unexpected WatchdogResult: %+v", res)
	}

	st, err := mgr.LoadState()
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.PendingConfirmation || st.ActiveSlot != SlotB || st.PreviousSlot != SlotA {
		t.Fatalf("unexpected confirmed state: %+v", st)
	}
	assertIdentityPreserved(t, root, idSnap)

	// Calling ConfirmOrRollback again when PendingConfirmation is already false is a safe no-op.
	noopRes, err := mgr.ConfirmOrRollback(context.Background(), nil, time.Second)
	if err != nil {
		t.Fatalf("ConfirmOrRollback no-pending error: %v", err)
	}
	if !noopRes.Confirmed || !noopRes.NoPendingUpdate || noopRes.RolledBack {
		t.Fatalf("unexpected no-pending WatchdogResult: %+v", noopRes)
	}
}

func TestWatchdogTimeoutTriggersAutoRollbackAndRestartAndPreservesIdentity(t *testing.T) {
	t.Parallel()

	var restartSlots []string
	mgr, root, idSnap, shaV1 := setupSwitchedManager(t, func(_ context.Context, slot, ver string) error {
		restartSlots = append(restartSlots, slot+":"+ver)
		return nil
	})

	// Clear the initial StageAndSwitch restart record so we measure the watchdog's auto-rollback restart.
	restartSlots = restartSlots[:0]

	res, err := mgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}), 25*time.Millisecond)
	if err != nil {
		t.Fatalf("ConfirmOrRollback timeout unexpected error: %v", err)
	}
	if res.Confirmed || !res.RolledBack {
		t.Fatalf("expected RolledBack=true Confirmed=false, got %+v", res)
	}
	if res.ActiveSlot != SlotA || res.FailedSlot != SlotB || res.ActiveSHA256 != shaV1 {
		t.Fatalf("unexpected rollback slots/digest in WatchdogResult: %+v", res)
	}
	if !strings.Contains(res.RollbackReason, "watchdog") {
		t.Fatalf("expected rollback reason populated, got %q", res.RollbackReason)
	}
	if len(restartSlots) != 1 || restartSlots[0] != "a:v2.5.1" {
		t.Fatalf("expected RestartTrigger called for known-good slot a:v2.5.1, got %v", restartSlots)
	}

	st, err := mgr.LoadState()
	if err != nil {
		t.Fatalf("LoadState after rollback: %v", err)
	}
	if st.ActiveSlot != SlotA || st.PendingConfirmation || st.LastRollbackReason == "" {
		t.Fatalf("unexpected state after auto-rollback: %+v", st)
	}
	ptrSlot, _, err := ReadCurrentPointer(root)
	if err != nil || ptrSlot != SlotA {
		t.Fatalf("expected current pointer on slot A, got %q (err=%v)", ptrSlot, err)
	}
	assertIdentityPreserved(t, root, idSnap)
}

func TestWatchdogFatalProbeTriggersImmediateRollback(t *testing.T) {
	t.Parallel()

	var restartCount atomic.Int32
	mgr, root, idSnap, _ := setupSwitchedManager(t, func(context.Context, string, string) error {
		restartCount.Add(1)
		return nil
	})
	restartCount.Store(0)

	res, err := mgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		return errors.Join(ErrProbeFatal, errors.New("x509 client certificate rejected"))
	}), 10*time.Second)
	if err != nil {
		t.Fatalf("ConfirmOrRollback fatal probe error: %v", err)
	}
	if !res.RolledBack || res.Confirmed || res.ActiveSlot != SlotA || res.FailedSlot != SlotB {
		t.Fatalf("unexpected fatal probe WatchdogResult: %+v", res)
	}
	if restartCount.Load() != 1 {
		t.Fatalf("expected 1 rollback restart trigger, got %d", restartCount.Load())
	}
	assertIdentityPreserved(t, root, idSnap)
}

func TestWatchdogFailsClosedOnMissingProbeOrCorruptRollbackSlot(t *testing.T) {
	t.Parallel()

	mgr, root, _, _ := setupSwitchedManager(t, nil)

	if _, err := mgr.ConfirmOrRollback(context.Background(), nil, time.Second); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil probe error = %v, want ErrInvalidConfig", err)
	}

	// Remove the previous slot binary to simulate disk loss and verify ErrNoRollbackSlot.
	slotABin, _ := SlotBinaryPath(root, SlotA)
	if err := os.Remove(slotABin); err != nil {
		t.Fatalf("Remove slot A binary: %v", err)
	}
	_, err := mgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		return ErrProbeFatal
	}), time.Second)
	if !errors.Is(err, ErrNoRollbackSlot) {
		t.Fatalf("missing rollback binary error = %v, want ErrNoRollbackSlot", err)
	}

	// Missing update-state.json fails closed.
	freshMgr, _ := NewManager(Config{RootDir: t.TempDir()})
	if _, err := freshMgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error { return nil }), 0); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("missing state ConfirmOrRollback error = %v, want ErrCorruptState", err)
	}

	// Pre-cancelled context with default (<=0) timeout triggers emergency rollback and still invokes RestartTrigger.
	var emergencyRestarts atomic.Int32
	mgr2, _, _, _ := setupSwitchedManager(t, func(ctx context.Context, _ string, _ string) error {
		if ctx.Err() == nil {
			emergencyRestarts.Add(1)
		}
		return nil
	})
	emergencyRestarts.Store(0)
	expiredCtx, cancel := context.WithCancel(context.Background())
	cancel()
	wdRes, wdErr := mgr2.ConfirmOrRollback(expiredCtx, TunnelProbeFunc(func(ctx context.Context) error {
		return ctx.Err()
	}), 0)
	if wdErr != nil || !wdRes.RolledBack || emergencyRestarts.Load() != 1 {
		t.Fatalf("pre-cancelled ConfirmOrRollback res=%+v err=%v emergencyRestarts=%d", wdRes, wdErr, emergencyRestarts.Load())
	}

	// Poll-timer wait timeout branch: probe fails fast with transient error, then deadline expires during poll sleep.
	mgr3Root := t.TempDir()
	bin1 := []byte("axon-v1")
	bin2 := []byte("axon-v2")
	srv3 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bin2)
	}))
	t.Cleanup(srv3.Close)
	mgr3, _ := NewManager(Config{
		RootDir:         mgr3Root,
		HTTPClient:      srv3.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
		PollInterval:    3 * time.Millisecond,
	})
	_, _ = mgr3.Bootstrap(context.Background(), SlotA, bin1, "v1")
	_, _ = mgr3.StageAndSwitch(context.Background(), Request{
		DownloadURL:    srv3.URL + "/axon",
		ExpectedSHA256: sha256HexBytes(bin2),
		TargetVersion:  "v2",
	})
	var pollTries atomic.Int32
	wdTimerRes, wdTimerErr := mgr3.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		pollTries.Add(1)
		return errors.New("transient dial refusal")
	}), 15*time.Millisecond)
	if wdTimerErr != nil || !wdTimerRes.RolledBack || wdTimerRes.ActiveSlot != SlotA || pollTries.Load() < 2 {
		t.Fatalf("timer-wait timeout res=%+v err=%v tries=%d", wdTimerRes, wdTimerErr, pollTries.Load())
	}

	// StageAndSwitch filesystem obstruction errors leave active slot A intact.
	obstructRoot := t.TempDir()
	obstructMgr, _ := NewManager(Config{
		RootDir:         obstructRoot,
		PointerMode:     PointerModeFile,
		HTTPClient:      srv3.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
	})
	_, _ = obstructMgr.Bootstrap(context.Background(), SlotA, bin1, "v1")
	_ = os.RemoveAll(CheckpointsDir(obstructRoot))
	_ = os.WriteFile(CheckpointsDir(obstructRoot), []byte("file"), 0o600)
	if _, err := obstructMgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    srv3.URL + "/axon",
		ExpectedSHA256: sha256HexBytes(bin2),
		TargetVersion:  "v2",
	}); err == nil {
		t.Fatalf("expected StageAndSwitch to fail when checkpoints dir is obstructed")
	}
	_ = os.Remove(CheckpointsDir(obstructRoot))

	// Obstruct slot-b/axon destination with a non-empty directory to test stageCandidate promotion failure.
	slotBBin, _ := SlotBinaryPath(obstructRoot, SlotB)
	_ = os.MkdirAll(slotBBin+"/sub", 0o700)
	if _, err := obstructMgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    srv3.URL + "/axon",
		ExpectedSHA256: sha256HexBytes(bin2),
		TargetVersion:  "v2",
	}); err == nil {
		t.Fatalf("expected StageAndSwitch to fail when inactive binary path is a directory")
	}

	// Fault injection: if WriteStateAtomic fails after pointer switch, pointer is immediately reverted to SlotA.
	revertRoot := t.TempDir()
	var revertMgr *Manager
	revertMgr, _ = NewManager(Config{
		RootDir:     revertRoot,
		PointerMode: PointerModeFile,
		HTTPClient:  srv3.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error {
			_ = os.Remove(StateFilePath(revertRoot))
			return os.MkdirAll(StateFilePath(revertRoot)+"/blocker", 0o700)
		}),
	})
	_, _ = revertMgr.Bootstrap(context.Background(), SlotA, bin1, "v1")
	if _, err := revertMgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    srv3.URL + "/axon",
		ExpectedSHA256: sha256HexBytes(bin2),
		TargetVersion:  "v2",
	}); err == nil {
		t.Fatalf("expected StageAndSwitch to fail when state write is obstructed")
	}
	revertedSlot, _, ptrErr := ReadCurrentPointer(revertRoot)
	if ptrErr != nil || revertedSlot != SlotA {
		t.Fatalf("expected current pointer reverted to slot A on state write fault, got %q (%v)", revertedSlot, ptrErr)
	}

	// Fault injection: WriteCurrentPointer failure during StageAndSwitch and WriteStateAtomic failure on ConfirmOrRollback.
	ptrFailRoot := t.TempDir()
	ptrFailMgr, _ := NewManager(Config{
		RootDir:     ptrFailRoot,
		PointerMode: PointerModeFile,
		HTTPClient:  srv3.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error {
			_ = os.Remove(CurrentPointerPath(ptrFailRoot))
			return os.MkdirAll(CurrentPointerPath(ptrFailRoot)+"/blocker", 0o700)
		}),
	})
	_, _ = ptrFailMgr.Bootstrap(context.Background(), SlotA, bin1, "v1")
	if _, err := ptrFailMgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    srv3.URL + "/axon",
		ExpectedSHA256: sha256HexBytes(bin2),
		TargetVersion:  "v2",
	}); err == nil {
		t.Fatalf("expected StageAndSwitch to fail when pointer switch is obstructed")
	}

	confirmFailMgr, confirmFailRoot, _, _ := setupSwitchedManager(t, nil)
	if _, err := confirmFailMgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		_ = os.Remove(StateFilePath(confirmFailRoot))
		_ = os.MkdirAll(StateFilePath(confirmFailRoot)+"/blocker", 0o700)
		return nil
	}), time.Second); err == nil {
		t.Fatalf("expected ConfirmOrRollback to fail when confirmed state persistence is obstructed")
	}

	// Fault injection: interrupted mid-stream download cleans up temp file and fails closed.
	dropSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, hErr := hj.Hijack(); hErr == nil {
				_ = conn.Close()
			}
		}
	}))
	t.Cleanup(dropSrv.Close)
	dropSlotDir := t.TempDir()
	if err := stageCandidate(context.Background(), stageParams{
		client:         dropSrv.Client(),
		downloadURL:    dropSrv.URL + "/drop",
		expectedSHA256: sha256HexBytes(bin2),
		targetVersion:  "v2",
		slotDir:        dropSlotDir,
		destPath:       dropSlotDir + "/axon",
		validator:      BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
	}); err == nil {
		t.Fatalf("expected interrupted download stream to fail")
	}
	assertZeroTempFiles(t, dropSlotDir)

	// Obstructed slotDir (regular file instead of directory) fails closed in stageCandidate.
	fileSlotPath := dropSlotDir + "-file"
	_ = os.WriteFile(fileSlotPath, []byte("x"), 0o600)
	if err := stageCandidate(context.Background(), stageParams{
		client:         srv3.Client(),
		downloadURL:    srv3.URL + "/axon",
		expectedSHA256: sha256HexBytes(bin2),
		targetVersion:  "v2",
		slotDir:        fileSlotPath,
		destPath:       fileSlotPath + "/axon",
		validator:      BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
	}); err == nil {
		t.Fatalf("expected obstructed slotDir in stageCandidate to fail")
	}
}
