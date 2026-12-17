package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type identitySnapshot struct {
	files map[string][]byte
	modes map[string]os.FileMode
}

func seedIdentityFiles(t *testing.T, dir string) identitySnapshot {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll identity dir: %v", err)
	}
	rawFiles := map[string][]byte{
		"ca.crt":     []byte("-----BEGIN CERTIFICATE-----\nSYNAPSE-TEST-ROOT-CA-FIXTURE\n-----END CERTIFICATE-----\n"),
		"client.crt": []byte("-----BEGIN CERTIFICATE-----\nSYNAPSE-TEST-NODE-CERT-FIXTURE\n-----END CERTIFICATE-----\n"),
		"client.key": []byte("SYNAPSE-TEST-EPHEMERAL-KEY-BYTES-NOT-PEM\n"),
	}
	snap := identitySnapshot{
		files: make(map[string][]byte, len(rawFiles)),
		modes: make(map[string]os.FileMode, len(rawFiles)),
	}
	for name, content := range rawFiles {
		full := filepath.Join(dir, name)
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
		info, err := os.Stat(full)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		snap.files[name] = append([]byte(nil), content...)
		snap.modes[name] = info.Mode().Perm()
	}
	return snap
}

func assertIdentityPreserved(t *testing.T, dir string, want identitySnapshot) {
	t.Helper()
	for name, wantBytes := range want.files {
		full := filepath.Join(dir, name)
		gotBytes, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("identity file %s missing or unreadable: %v", name, err)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("identity file %s was modified", name)
		}
		info, err := os.Stat(full)
		if err != nil {
			t.Fatalf("stat identity file %s: %v", name, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("identity file %s perm = %#o, want 0600", name, info.Mode().Perm())
		}
		if info.Mode().Perm() != want.modes[name] {
			t.Fatalf("identity file %s perm changed from %#o to %#o", name, want.modes[name], info.Mode().Perm())
		}
	}
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestNewManagerValidation(t *testing.T) {
	t.Parallel()

	if _, err := NewManager(Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("empty RootDir error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewManager(Config{RootDir: t.TempDir(), PointerMode: PointerMode("bad")}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("bad PointerMode error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewManager(Config{RootDir: t.TempDir(), MaxDownloadBytes: -1}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative MaxDownloadBytes error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewManager(Config{RootDir: t.TempDir(), DownloadTimeout: -time.Second}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative DownloadTimeout error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewManager(Config{RootDir: t.TempDir(), PollInterval: -time.Millisecond}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative PollInterval error = %v, want ErrInvalidConfig", err)
	}
}

func TestManagerMultiCycleUpgradeCheckpointsNoOpAndIdentityPreservation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Place mTLS identity files right inside RootDir to prove staging, switching,
	// confirming, and rolling back never alter or chmod identity material.
	idSnap := seedIdentityFiles(t, root)

	binV1 := []byte("axon-binary-v2.5.1")
	binV2 := []byte("axon-binary-v3.0.0")
	binV3 := []byte("axon-binary-v3.1.0")
	shaV1 := sha256HexBytes(binV1)
	shaV2 := sha256HexBytes(binV2)
	shaV3 := sha256HexBytes(binV3)

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3.0.0/axon":
			_, _ = w.Write(binV2)
		case "/v3.1.0/axon":
			_, _ = w.Write(binV3)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(tlsSrv.Close)

	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	var restartCalls []string
	mgr, err := NewManager(Config{
		RootDir:    root,
		HTTPClient: tlsSrv.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error {
			return nil
		}),
		RestartTrigger: RestartTriggerFunc(func(_ context.Context, slot, ver string) error {
			restartCalls = append(restartCalls, slot+":"+ver)
			return nil
		}),
		Clock: func() time.Time {
			now = now.Add(time.Minute)
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Missing update-state.json before Bootstrap must fail closed.
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/v3.0.0/axon",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	}); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("StageAndSwitch without bootstrap error = %v, want ErrCorruptState", err)
	}

	initState, err := mgr.Bootstrap(context.Background(), SlotA, binV1, "v2.5.1")
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if initState.ActiveSlot != SlotA || initState.ActiveSHA256 != shaV1 {
		t.Fatalf("unexpected initial state: %+v", initState)
	}

	// Step 1: Idempotent no-op when ExpectedSHA256 matches active binary.
	noopRes, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/v3.0.0/axon",
		ExpectedSHA256: strings.ToUpper(shaV1),
		TargetVersion:  "v2.5.1",
	})
	if err != nil {
		t.Fatalf("StageAndSwitch no-op error: %v", err)
	}
	if !noopRes.NoOp || noopRes.ActiveSlot != SlotA || len(restartCalls) != 0 {
		t.Fatalf("unexpected no-op result: %+v, restarts=%v", noopRes, restartCalls)
	}

	// Cycle 1: Upgrade A (v2.5.1) -> B (v3.0.0).
	sw1, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/v3.0.0/axon",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	})
	if err != nil {
		t.Fatalf("StageAndSwitch A->B: %v", err)
	}
	if sw1.NoOp || sw1.ActiveSlot != SlotB || sw1.PreviousSlot != SlotA || !sw1.PendingConfirmation {
		t.Fatalf("unexpected A->B SwitchResult: %+v", sw1)
	}
	if !strings.HasPrefix(sw1.CheckpointID, "chk-axon-") {
		t.Fatalf("expected chk-axon-... checkpoint ID, got %q", sw1.CheckpointID)
	}

	cp1, err := mgr.LoadCheckpoint(sw1.CheckpointID)
	if err != nil {
		t.Fatalf("LoadCheckpoint 1: %v", err)
	}
	if cp1.ActiveSlot != SlotA || cp1.ActiveSHA256 != shaV1 || cp1.TargetSHA256 != shaV2 || cp1.TargetVersion != "v3.0.0" {
		t.Fatalf("unexpected checkpoint 1 contents: %+v", cp1)
	}

	// Blocking another StageAndSwitch while PendingConfirmation is true protects rollback slot A!
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/v3.1.0/axon",
		ExpectedSHA256: shaV3,
		TargetVersion:  "v3.1.0",
	}); !errors.Is(err, ErrPendingConfirmation) {
		t.Fatalf("StageAndSwitch while pending error = %v, want ErrPendingConfirmation", err)
	}

	// Confirm slot B via Watchdog.
	wd1, err := mgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		return nil
	}), time.Second)
	if err != nil {
		t.Fatalf("ConfirmOrRollback B: %v", err)
	}
	if !wd1.Confirmed || wd1.RolledBack || wd1.ActiveSlot != SlotB {
		t.Fatalf("unexpected WatchdogResult B: %+v", wd1)
	}

	// Cycle 2: Upgrade B (v3.0.0) -> A (v3.1.0).
	sw2, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/v3.1.0/axon",
		ExpectedSHA256: shaV3,
		TargetVersion:  "v3.1.0",
	})
	if err != nil {
		t.Fatalf("StageAndSwitch B->A: %v", err)
	}
	if sw2.ActiveSlot != SlotA || sw2.PreviousSlot != SlotB || !sw2.PendingConfirmation {
		t.Fatalf("unexpected B->A SwitchResult: %+v", sw2)
	}
	cp2, err := mgr.LoadCheckpoint(sw2.CheckpointID)
	if err != nil {
		t.Fatalf("LoadCheckpoint 2: %v", err)
	}
	if cp2.ActiveSlot != SlotB || cp2.ActiveSHA256 != shaV2 || cp2.TargetSHA256 != shaV3 {
		t.Fatalf("unexpected checkpoint 2 contents: %+v", cp2)
	}

	wd2, err := mgr.ConfirmOrRollback(context.Background(), TunnelProbeFunc(func(context.Context) error {
		return nil
	}), time.Second)
	if err != nil || !wd2.Confirmed || wd2.ActiveSlot != SlotA {
		t.Fatalf("ConfirmOrRollback A: res=%+v err=%v", wd2, err)
	}

	if len(restartCalls) != 2 || restartCalls[0] != "b:v3.0.0" || restartCalls[1] != "a:v3.1.0" {
		t.Fatalf("unexpected restartCalls: %v", restartCalls)
	}

	// Manual Rollback from A (v3.1.0) back to B (v3.0.0).
	rbRes, err := mgr.Rollback(context.Background(), "operator manual revert")
	if err != nil {
		t.Fatalf("manual Rollback: %v", err)
	}
	if rbRes.FromSlot != SlotA || rbRes.RestoredSlot != SlotB || rbRes.RestoredVer != "v3.0.0" {
		t.Fatalf("unexpected manual RollbackResult: %+v", rbRes)
	}
	// Second consecutive Rollback without a previous slot must fail closed with ErrNoRollbackSlot.
	if _, err := mgr.Rollback(context.Background(), "double rollback"); !errors.Is(err, ErrNoRollbackSlot) {
		t.Fatalf("second Rollback error = %v, want ErrNoRollbackSlot", err)
	}

	assertIdentityPreserved(t, root, idSnap)
}

func TestManagerSynchronousRestartFailureRollsBackImmediately(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	idSnap := seedIdentityFiles(t, root)
	binV1 := []byte("axon-v2.5.1")
	binV2 := []byte("axon-v3.0.0")
	shaV1 := sha256HexBytes(binV1)
	shaV2 := sha256HexBytes(binV2)

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(binV2)
	}))
	t.Cleanup(tlsSrv.Close)

	boom := errors.New("systemd restart unit dbus error")
	mgr, err := NewManager(Config{
		RootDir:         root,
		HTTPClient:      tlsSrv.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
		RestartTrigger: RestartTriggerFunc(func(context.Context, string, string) error {
			return boom
		}),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, binV1, "v2.5.1"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	_, err = mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/axon",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	})
	if !errors.Is(err, boom) {
		t.Fatalf("StageAndSwitch restart failure error = %v, want %v", err, boom)
	}

	st, err := mgr.LoadState()
	if err != nil {
		t.Fatalf("LoadState after sync rollback: %v", err)
	}
	if st.ActiveSlot != SlotA || st.ActiveSHA256 != shaV1 || st.PendingConfirmation {
		t.Fatalf("expected immediate rollback to slot A, got %+v", st)
	}
	if !strings.Contains(st.LastRollbackReason, "restart trigger failed") {
		t.Fatalf("expected LastRollbackReason recorded, got %q", st.LastRollbackReason)
	}
	ptrSlot, _, err := ReadCurrentPointer(root)
	if err != nil || ptrSlot != SlotA {
		t.Fatalf("expected current pointer reverted to slot A, got slot=%q err=%v", ptrSlot, err)
	}
	assertIdentityPreserved(t, root, idSnap)
}

func TestManagerStageFailuresLeaveActiveSlotUntouched(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	binV1 := []byte("axon-v2.5.1-known-good")
	binV2 := []byte("axon-v3.0.0-candidate")
	shaV1 := sha256HexBytes(binV1)
	shaV2 := sha256HexBytes(binV2)

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad-sum" {
			_, _ = w.Write([]byte("corrupted-bytes"))
			return
		}
		_, _ = w.Write(binV2)
	}))
	t.Cleanup(tlsSrv.Close)

	failSig := false
	failVal := false
	mgr, err := NewManager(Config{
		RootDir:    root,
		HTTPClient: tlsSrv.Client(),
		SignatureVerifier: SignatureVerifierFunc(func(context.Context, string, string) error {
			if failSig {
				return errors.New("bad signature")
			}
			return nil
		}),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error {
			if failVal {
				return errors.New("self-test crashed")
			}
			return nil
		}),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, binV1, "v2.5.1"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	// 1. Plain HTTP rejected before touching disk.
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    "http://insecure.example.invalid/axon",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	}); !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("http error = %v, want ErrInsecureTransport", err)
	}

	// 2. Checksum mismatch rejected.
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/bad-sum",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("bad checksum error = %v, want ErrChecksumMismatch", err)
	}

	// 3. SignatureVerifier failure rejected.
	failSig = true
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/good",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	}); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("bad sig error = %v, want ErrSignatureInvalid", err)
	}
	failSig = false

	// 4. Candidate BinaryValidator failure rejected.
	failVal = true
	if _, err := mgr.StageAndSwitch(context.Background(), Request{
		DownloadURL:    tlsSrv.URL + "/good",
		ExpectedSHA256: shaV2,
		TargetVersion:  "v3.0.0",
	}); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("bad validator error = %v, want ErrCandidateValidation", err)
	}

	st, err := mgr.LoadState()
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.ActiveSlot != SlotA || st.ActiveSHA256 != shaV1 || st.PendingConfirmation {
		t.Fatalf("active slot A should be untouched, got %+v", st)
	}
}

func TestManagerConcurrentCallSerialization(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	binV1 := []byte("axon-v2.5.1")
	binV2 := []byte("axon-v3.0.0")
	shaV2 := sha256HexBytes(binV2)

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(binV2)
	}))
	t.Cleanup(tlsSrv.Close)

	mgr, err := NewManager(Config{
		RootDir:         root,
		HTTPClient:      tlsSrv.Client(),
		BinaryValidator: BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, binV1, "v2.5.1"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	results := make([]SwitchResult, workers)

	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			res, sErr := mgr.StageAndSwitch(context.Background(), Request{
				DownloadURL:    tlsSrv.URL + "/axon",
				ExpectedSHA256: shaV2,
				TargetVersion:  "v3.0.0",
			})
			results[idx] = res
			errs[idx] = sErr
			_, _ = mgr.LoadState()
		}(i)
	}
	wg.Wait()

	var succeeded, blockedPending int
	for i := range workers {
		switch {
		case errs[i] == nil && !results[i].NoOp:
			succeeded++
		case errors.Is(errs[i], ErrPendingConfirmation):
			blockedPending++
		default:
			t.Fatalf("worker %d unexpected result=%+v err=%v", i, results[i], errs[i])
		}
	}
	if succeeded != 1 || blockedPending != workers-1 {
		t.Fatalf("expected exactly 1 switch and %d ErrPendingConfirmation, got succeeded=%d blocked=%d", workers-1, succeeded, blockedPending)
	}
}
