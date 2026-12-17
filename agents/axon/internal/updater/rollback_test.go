package updater

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestRollbackEdgeCasesAndFailClosedGuards(t *testing.T) {
	t.Parallel()

	t.Run("cancelled context rejected immediately", func(t *testing.T) {
		t.Parallel()
		mgr, err := NewManager(Config{RootDir: t.TempDir()})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := mgr.Rollback(ctx, "cancelled"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Rollback cancelled error = %v, want context.Canceled", err)
		}
	})

	t.Run("missing state fails closed with ErrCorruptState", func(t *testing.T) {
		t.Parallel()
		mgr, err := NewManager(Config{RootDir: t.TempDir()})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		if _, err := mgr.Rollback(context.Background(), "missing"); !errors.Is(err, ErrCorruptState) {
			t.Fatalf("Rollback missing state error = %v, want ErrCorruptState", err)
		}
	})

	t.Run("tampered previous slot binary rejected with ErrCorruptState", func(t *testing.T) {
		t.Parallel()
		mgr, root, _, _ := setupSwitchedManager(t, nil)
		slotABin, _ := SlotBinaryPath(root, SlotA)
		if err := os.WriteFile(slotABin, []byte("tampered-rollback-binary"), 0o755); err != nil {
			t.Fatalf("tamper slot A: %v", err)
		}
		if _, err := mgr.Rollback(context.Background(), "tampered check"); !errors.Is(err, ErrCorruptState) {
			t.Fatalf("Rollback tampered previous slot error = %v, want ErrCorruptState", err)
		}
	})

	t.Run("default reason fallback and restart trigger failure preserves restored pointer", func(t *testing.T) {
		t.Parallel()
		restartErr := errors.New("restart supervisor unavailable")
		failNextRestart := false
		mgr, root, _, shaV1 := setupSwitchedManager(t, func(context.Context, string, string) error {
			if failNextRestart {
				return restartErr
			}
			return nil
		})
		failNextRestart = true

		// Also exercise blank PreviousVersion fallback ("unknown") in persisted state.
		st, err := ReadState(root)
		if err != nil {
			t.Fatalf("ReadState: %v", err)
		}
		st.PreviousVersion = ""
		st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := WriteStateAtomic(root, st); err != nil {
			t.Fatalf("WriteStateAtomic: %v", err)
		}

		res, rbErr := mgr.Rollback(context.Background(), "   ")
		if !errors.Is(rbErr, restartErr) {
			t.Fatalf("Rollback restart error = %v, want %v", rbErr, restartErr)
		}
		if res.RestoredSlot != SlotA || res.RestoredSHA256 != shaV1 || res.Reason != "manual rollback" || res.RestoredVer != "unknown" {
			t.Fatalf("unexpected RollbackResult: %+v", res)
		}
		ptrSlot, _, ptrErr := ReadCurrentPointer(root)
		if ptrErr != nil || ptrSlot != SlotA {
			t.Fatalf("expected current pointer restored to slot A despite restart error, got %q (%v)", ptrSlot, ptrErr)
		}
	})
}

func TestBootstrapFromExistingAndDriftDetection(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := EnsureLayout(root); err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}

	mgr, err := NewManager(Config{RootDir: root, PointerMode: PointerModeFile})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := mgr.Bootstrap(ctx, SlotA, []byte("x"), "v1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Bootstrap cancelled error = %v, want context.Canceled", err)
	}
	if _, err := mgr.BootstrapFromExisting(ctx, SlotA, "v1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("BootstrapFromExisting cancelled error = %v, want context.Canceled", err)
	}

	if _, err := mgr.Bootstrap(context.Background(), "bad", []byte("x"), "v1"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Bootstrap bad slot error = %v, want ErrInvalidConfig", err)
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, nil, "v1"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Bootstrap empty binary error = %v, want ErrInvalidConfig", err)
	}
	if _, err := mgr.BootstrapFromExisting(context.Background(), "bad", "v1"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("BootstrapFromExisting bad slot error = %v, want ErrInvalidConfig", err)
	}
	if _, err := mgr.BootstrapFromExisting(context.Background(), SlotA, "  "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("BootstrapFromExisting blank version error = %v, want ErrInvalidConfig", err)
	}
	if _, err := mgr.BootstrapFromExisting(context.Background(), SlotA, "v2.5.1"); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("BootstrapFromExisting missing binary error = %v, want ErrCorruptState", err)
	}

	slotABin, _ := SlotBinaryPath(root, SlotA)
	payload := []byte("existing-axon-binary-v2.5.1")
	if err := os.WriteFile(slotABin, payload, 0o755); err != nil {
		t.Fatalf("WriteFile slot A: %v", err)
	}
	st, err := mgr.BootstrapFromExisting(context.Background(), SlotA, "v2.5.1")
	if err != nil {
		t.Fatalf("BootstrapFromExisting valid: %v", err)
	}
	if st.ActiveSlot != SlotA || st.ActiveVersion != "v2.5.1" {
		t.Fatalf("unexpected state: %+v", st)
	}

	// StageAndSwitch input validation checks.
	if _, err := mgr.StageAndSwitch(ctx, Request{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("StageAndSwitch cancelled error = %v, want context.Canceled", err)
	}
	if _, err := mgr.StageAndSwitch(context.Background(), Request{ExpectedSHA256: "bad"}); !errors.Is(err, ErrInvalidChecksum) {
		t.Fatalf("StageAndSwitch bad checksum error = %v, want ErrInvalidChecksum", err)
	}
	if _, err := mgr.StageAndSwitch(context.Background(), Request{ExpectedSHA256: st.ActiveSHA256, TargetVersion: " "}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("StageAndSwitch blank version error = %v, want ErrInvalidConfig", err)
	}

	// Detect tampered active binary on disk in LoadState.
	if err := os.WriteFile(slotABin, []byte("tampered-on-disk"), 0o755); err != nil {
		t.Fatalf("tamper active binary: %v", err)
	}
	if _, err := mgr.LoadState(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("LoadState tampered binary error = %v, want ErrCorruptState", err)
	}

	// Restore binary, then drift pointer to slot B while state says slot A.
	if err := os.WriteFile(slotABin, payload, 0o755); err != nil {
		t.Fatalf("restore active binary: %v", err)
	}
	if err := WriteCurrentPointer(root, SlotB, PointerModeFile); err != nil {
		t.Fatalf("drift pointer: %v", err)
	}
	if _, err := mgr.LoadState(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("LoadState pointer drift error = %v, want ErrCorruptState", err)
	}

	// Remove current pointer completely while update-state.json exists.
	if err := os.Remove(CurrentPointerPath(root)); err != nil {
		t.Fatalf("remove current pointer: %v", err)
	}
	if _, err := mgr.LoadState(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("LoadState missing pointer error = %v, want ErrCorruptState", err)
	}

	// Bootstrap failure paths when filesystem paths are obstructed.
	fileRoot := root + "-blocker"
	if err := os.WriteFile(fileRoot, []byte("file"), 0o600); err != nil {
		t.Fatalf("write fileRoot: %v", err)
	}
	blockedMgr, _ := NewManager(Config{RootDir: fileRoot, PointerMode: PointerModeFile})
	if _, err := blockedMgr.Bootstrap(context.Background(), SlotA, payload, "v2.5.1"); err == nil {
		t.Fatalf("expected Bootstrap on file-blocked root to fail")
	}
	if _, err := blockedMgr.BootstrapFromExisting(context.Background(), SlotA, "v2.5.1"); err == nil {
		t.Fatalf("expected BootstrapFromExisting on file-blocked root to fail")
	}

	// Obstruct state file with a non-empty directory to verify Bootstrap state-write error handling.
	stateBlockedRoot := t.TempDir()
	if err := os.MkdirAll(StateFilePath(stateBlockedRoot)+"/sub", 0o700); err != nil {
		t.Fatalf("mkdir state blocker: %v", err)
	}
	stateBlockedMgr, _ := NewManager(Config{RootDir: stateBlockedRoot, PointerMode: PointerModeFile})
	if _, err := stateBlockedMgr.Bootstrap(context.Background(), SlotA, payload, "v2.5.1"); err == nil {
		t.Fatalf("expected Bootstrap to fail when update-state.json is a non-empty directory")
	}

	// Obstruct current pointer with a non-empty directory to cover WriteCurrentPointer error in Bootstrap.
	ptrBlockedRoot := t.TempDir()
	if err := os.MkdirAll(CurrentPointerPath(ptrBlockedRoot)+"/sub", 0o700); err != nil {
		t.Fatalf("mkdir current blocker: %v", err)
	}
	ptrBlockedMgr, _ := NewManager(Config{RootDir: ptrBlockedRoot, PointerMode: PointerModeFile})
	if _, err := ptrBlockedMgr.Bootstrap(context.Background(), SlotA, payload, "v2.5.1"); err == nil {
		t.Fatalf("expected Bootstrap to fail when current pointer is a non-empty directory")
	}

	// Obstruct slot-a/axon with a non-empty directory to cover writeFileAtomic failure in Bootstrap.
	binBlockedRoot := t.TempDir()
	binBlockedPath, _ := SlotBinaryPath(binBlockedRoot, SlotA)
	if err := os.MkdirAll(binBlockedPath+"/sub", 0o700); err != nil {
		t.Fatalf("mkdir bin blocker: %v", err)
	}
	binBlockedMgr, _ := NewManager(Config{RootDir: binBlockedRoot, PointerMode: PointerModeFile})
	if _, err := binBlockedMgr.Bootstrap(context.Background(), SlotA, payload, "v2.5.1"); err == nil {
		t.Fatalf("expected Bootstrap to fail when slot binary path is a non-empty directory")
	}

	// Missing active binary on disk fails closed in LoadState.
	missingBinRoot := t.TempDir()
	missingBinMgr, _ := NewManager(Config{RootDir: missingBinRoot, PointerMode: PointerModeFile})
	if _, err := missingBinMgr.Bootstrap(context.Background(), SlotA, payload, "v2.5.1"); err != nil {
		t.Fatalf("Bootstrap missingBinRoot: %v", err)
	}
	activeBin, _ := SlotBinaryPath(missingBinRoot, SlotA)
	if err := os.Remove(activeBin); err != nil {
		t.Fatalf("remove active binary: %v", err)
	}
	if _, err := missingBinMgr.LoadState(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("LoadState missing active binary error = %v, want ErrCorruptState", err)
	}
}
