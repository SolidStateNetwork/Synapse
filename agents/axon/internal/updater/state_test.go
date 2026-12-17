package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testDigest(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func TestUpdateStatePersistenceAndValidation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	shaA := testDigest("binary-a")
	shaB := testDigest("binary-b")

	t.Run("missing update-state.json fails closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		_, err := ReadState(root)
		if !errors.Is(err, ErrCorruptState) || !errors.Is(err, ErrStateMissing) {
			t.Fatalf("ReadState missing error = %v, want ErrCorruptState + ErrStateMissing", err)
		}
	})

	t.Run("atomic write and strict read round-trip", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		want := UpdateState{
			ActiveSlot:          SlotB,
			PreviousSlot:        SlotA,
			ActiveSHA256:        shaB,
			ActiveVersion:       "v3.0.0",
			PreviousSHA256:      shaA,
			PreviousVersion:     "v2.5.1",
			PendingConfirmation: true,
			CheckpointID:        "chk-axon-20261217T090000Z-deadbeef",
			UpdatedAt:           now.Format(time.RFC3339),
		}

		if err := WriteStateAtomic(root, want); err != nil {
			t.Fatalf("WriteStateAtomic: %v", err)
		}

		if runtime.GOOS != "windows" {
			info, err := os.Stat(StateFilePath(root))
			if err != nil {
				t.Fatalf("Stat state: %v", err)
			}
			if gotPerm := info.Mode().Perm(); gotPerm != 0o600 {
				t.Fatalf("update-state.json perm = %#o, want 0600", gotPerm)
			}
		}

		got, err := ReadState(root)
		if err != nil {
			t.Fatalf("ReadState: %v", err)
		}
		if got != want {
			t.Fatalf("ReadState got %+v, want %+v", got, want)
		}
	})

	t.Run("corrupt JSON and invalid state invariants fail closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()

		badPayloads := []struct {
			name string
			raw  string
		}{
			{name: "empty file", raw: ""},
			{name: "malformed json", raw: `{"active_slot":`},
			{name: "unknown field", raw: `{"active_slot":"a","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"2026-12-17T09:00:00Z","unexpected":true}`},
			{name: "trailing token", raw: `{"active_slot":"a","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"2026-12-17T09:00:00Z"}{}`},
			{name: "invalid active slot", raw: `{"active_slot":"c","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "invalid active sha256", raw: `{"active_slot":"a","active_sha256":"not-hex","active_version":"v1","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "same active and previous slot", raw: `{"active_slot":"a","previous_slot":"a","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "pending confirmation without previous slot", raw: `{"active_slot":"b","active_sha256":"` + shaB + `","active_version":"v2","pending_confirmation":true,"updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "pending confirmation without previous sha256", raw: `{"active_slot":"b","previous_slot":"a","active_sha256":"` + shaB + `","active_version":"v2","pending_confirmation":true,"updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "empty active version", raw: `{"active_slot":"a","active_sha256":"` + shaA + `","active_version":"  ","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "invalid previous slot", raw: `{"active_slot":"a","previous_slot":"z","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "invalid previous sha256", raw: `{"active_slot":"a","previous_slot":"b","previous_sha256":"bad","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "invalid checkpoint id", raw: `{"active_slot":"a","active_sha256":"` + shaA + `","active_version":"v1","checkpoint_id":"bad-prefix","updated_at":"2026-12-17T09:00:00Z"}`},
			{name: "invalid timestamp", raw: `{"active_slot":"a","active_sha256":"` + shaA + `","active_version":"v1","updated_at":"not-a-timestamp"}`},
			{name: "oversized file", raw: strings.Repeat(" ", int(maxJSONStateBytes)+10)},
		}

		for _, tc := range badPayloads {
			if err := os.WriteFile(StateFilePath(root), []byte(tc.raw), 0o600); err != nil {
				t.Fatalf("write %s: %v", tc.name, err)
			}
			if _, err := ReadState(root); !errors.Is(err, ErrCorruptState) {
				t.Fatalf("ReadState(%s) error = %v, want ErrCorruptState", tc.name, err)
			}
		}

		_ = os.Remove(StateFilePath(root))
		if err := os.Mkdir(StateFilePath(root), 0o700); err != nil {
			t.Fatalf("mkdir state path: %v", err)
		}
		if _, err := ReadState(root); !errors.Is(err, ErrCorruptState) {
			t.Fatalf("ReadState directory error = %v, want ErrCorruptState", err)
		}
		if _, err := ReadState(""); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("ReadState empty root error = %v, want ErrInvalidConfig", err)
		}
		if err := WriteStateAtomic("", UpdateState{}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("WriteStateAtomic empty root error = %v, want ErrInvalidConfig", err)
		}
	})

	t.Run("WriteStateAtomic rejects invalid state before touching disk", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		err := WriteStateAtomic(root, UpdateState{
			ActiveSlot:    "invalid",
			ActiveSHA256:  shaA,
			ActiveVersion: "v1",
			UpdatedAt:     now.Format(time.RFC3339),
		})
		if !errors.Is(err, ErrCorruptState) {
			t.Fatalf("WriteStateAtomic invalid error = %v, want ErrCorruptState", err)
		}
		if _, statErr := os.Stat(StateFilePath(root)); !os.IsNotExist(statErr) {
			t.Fatalf("expected no state file written on invalid state")
		}
	})
}

func TestPreFlightCheckpointPersistenceAndTraversalGuard(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 9, 15, 30, 0, time.UTC)
	id1, err := NewCheckpointID(now)
	if err != nil {
		t.Fatalf("NewCheckpointID 1: %v", err)
	}
	id2, err := NewCheckpointID(now)
	if err != nil {
		t.Fatalf("NewCheckpointID 2: %v", err)
	}
	if !strings.HasPrefix(id1, "chk-axon-20261217T091530Z-") {
		t.Fatalf("unexpected checkpoint ID prefix: %q", id1)
	}
	if id1 == id2 {
		t.Fatalf("expected distinct random suffix across checkpoint IDs, got %q", id1)
	}

	root := t.TempDir()
	if err := EnsureLayout(root); err != nil {
		t.Fatalf("EnsureLayout: %v", err)
	}

	cp := Checkpoint{
		CheckpointID:  id1,
		ActiveSlot:    SlotA,
		ActiveSHA256:  testDigest("active-v251"),
		ActiveVersion: "v2.5.1",
		TargetVersion: "v3.0.0",
		TargetSHA256:  testDigest("target-v300"),
		CreatedAt:     now.Format(time.RFC3339),
	}
	if err := WriteCheckpointAtomic(root, cp); err != nil {
		t.Fatalf("WriteCheckpointAtomic: %v", err)
	}

	cpPath := filepath.Join(CheckpointsDir(root), id1+".json")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(cpPath)
		if err != nil {
			t.Fatalf("Stat checkpoint: %v", err)
		}
		if gotPerm := info.Mode().Perm(); gotPerm != 0o600 {
			t.Fatalf("checkpoint perm = %#o, want 0600", gotPerm)
		}
	}

	loaded, err := ReadCheckpoint(root, id1)
	if err != nil {
		t.Fatalf("ReadCheckpoint: %v", err)
	}
	if loaded != cp {
		t.Fatalf("ReadCheckpoint got %+v, want %+v", loaded, cp)
	}

	for _, badID := range []string{"", "../update-state", "chk-axon-../../secret", "chk-other-123", "chk-axon-bad/id"} {
		if _, err := ReadCheckpoint(root, badID); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("ReadCheckpoint(%q) error = %v, want ErrInvalidConfig", badID, err)
		}
	}
	if _, err := ReadCheckpoint("", id1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ReadCheckpoint empty root error = %v, want ErrInvalidConfig", err)
	}
	if err := WriteCheckpointAtomic("", cp); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("WriteCheckpointAtomic empty root error = %v, want ErrInvalidConfig", err)
	}

	invalidCPs := []Checkpoint{
		{CheckpointID: "bad", ActiveSlot: SlotA, ActiveSHA256: cp.ActiveSHA256, ActiveVersion: "v1", TargetVersion: "v2", TargetSHA256: cp.TargetSHA256, CreatedAt: cp.CreatedAt},
		{CheckpointID: id1, ActiveSlot: "z", ActiveSHA256: cp.ActiveSHA256, ActiveVersion: "v1", TargetVersion: "v2", TargetSHA256: cp.TargetSHA256, CreatedAt: cp.CreatedAt},
		{CheckpointID: id1, ActiveSlot: SlotA, ActiveSHA256: "bad", ActiveVersion: "v1", TargetVersion: "v2", TargetSHA256: cp.TargetSHA256, CreatedAt: cp.CreatedAt},
		{CheckpointID: id1, ActiveSlot: SlotA, ActiveSHA256: cp.ActiveSHA256, ActiveVersion: "v1", TargetVersion: "v2", TargetSHA256: "bad", CreatedAt: cp.CreatedAt},
		{CheckpointID: id1, ActiveSlot: SlotA, ActiveSHA256: cp.ActiveSHA256, ActiveVersion: "", TargetVersion: "v2", TargetSHA256: cp.TargetSHA256, CreatedAt: cp.CreatedAt},
		{CheckpointID: id1, ActiveSlot: SlotA, ActiveSHA256: cp.ActiveSHA256, ActiveVersion: "v1", TargetVersion: "v2", TargetSHA256: cp.TargetSHA256, CreatedAt: "bad-time"},
	}
	for i, badCP := range invalidCPs {
		if err := WriteCheckpointAtomic(root, badCP); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("invalidCP[%d] error = %v, want ErrInvalidConfig", i, err)
		}
	}

	// Corrupt and ID-mismatched checkpoint file on disk must fail closed.
	if err := os.WriteFile(filepath.Join(CheckpointsDir(root), id2+".json"), []byte(`{"checkpoint_id":"`+id1+`"}`), 0o600); err != nil {
		t.Fatalf("write mismatched checkpoint: %v", err)
	}
	if _, err := ReadCheckpoint(root, id2); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("ReadCheckpoint ID mismatch error = %v, want ErrCorruptState", err)
	}
	if err := os.WriteFile(filepath.Join(CheckpointsDir(root), id2+".json"), []byte(`{bad`), 0o600); err != nil {
		t.Fatalf("write malformed checkpoint: %v", err)
	}
	if _, err := ReadCheckpoint(root, id2); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("ReadCheckpoint malformed JSON error = %v, want ErrCorruptState", err)
	}
	if _, err := ReadCheckpoint(root, "chk-axon-20261217T000000Z-missing"); err == nil {
		t.Fatalf("expected ReadCheckpoint on missing file to fail")
	}
	// Checkpoint with invalid field values inside valid JSON fails closed with ErrCorruptState.
	badSemanticJSON := `{"checkpoint_id":"` + id2 + `","active_slot":"z","active_sha256":"` + cp.ActiveSHA256 + `","active_version":"v1","target_version":"v2","target_sha256":"` + cp.TargetSHA256 + `","created_at":"` + cp.CreatedAt + `"}`
	if err := os.WriteFile(filepath.Join(CheckpointsDir(root), id2+".json"), []byte(badSemanticJSON), 0o600); err != nil {
		t.Fatalf("write bad semantic checkpoint: %v", err)
	}
	if _, err := ReadCheckpoint(root, id2); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("ReadCheckpoint semantic validation error = %v, want ErrCorruptState", err)
	}
	// Obstructed checkpoints directory fails closed on WriteCheckpointAtomic.
	blockedCPRoot := t.TempDir()
	_ = os.WriteFile(CheckpointsDir(blockedCPRoot), []byte("x"), 0o600)
	if err := WriteCheckpointAtomic(blockedCPRoot, cp); err == nil {
		t.Fatalf("expected WriteCheckpointAtomic on file-blocked checkpoints path to fail")
	}
}
