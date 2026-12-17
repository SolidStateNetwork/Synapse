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
)

func TestValidateSlotAndInactiveSlot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		slot         string
		wantValid    bool
		wantInactive string
	}{
		{name: "slot a", slot: SlotA, wantValid: true, wantInactive: SlotB},
		{name: "slot b", slot: SlotB, wantValid: true, wantInactive: SlotA},
		{name: "empty slot", slot: "", wantValid: false},
		{name: "unknown slot c", slot: "c", wantValid: false},
		{name: "path traversal attempt", slot: "../a", wantValid: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := ValidateSlot(tt.slot)
			if tt.wantValid && err != nil {
				t.Fatalf("ValidateSlot(%q) unexpected error: %v", tt.slot, err)
			}
			if !tt.wantValid && !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("ValidateSlot(%q) error = %v, want ErrInvalidConfig", tt.slot, err)
			}

			gotInactive, inactiveErr := InactiveSlot(tt.slot)
			if tt.wantValid {
				if inactiveErr != nil {
					t.Fatalf("InactiveSlot(%q) unexpected error: %v", tt.slot, inactiveErr)
				}
				if gotInactive != tt.wantInactive {
					t.Fatalf("InactiveSlot(%q) = %q, want %q", tt.slot, gotInactive, tt.wantInactive)
				}
				return
			}
			if !errors.Is(inactiveErr, ErrInvalidConfig) {
				t.Fatalf("InactiveSlot(%q) error = %v, want ErrInvalidConfig", tt.slot, inactiveErr)
			}
		})
	}
}

func TestSlotPathsAndEnsureLayout(t *testing.T) {
	t.Parallel()

	if _, err := SlotDir("", SlotA); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("SlotDir empty root error = %v, want ErrInvalidConfig", err)
	}
	if _, err := SlotDir(t.TempDir(), "bad"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("SlotDir invalid slot error = %v, want ErrInvalidConfig", err)
	}
	if _, _, err := ReadCurrentPointer(""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("ReadCurrentPointer empty root error = %v, want ErrInvalidConfig", err)
	}
	if _, err := SlotBinaryPath("   ", SlotA); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("SlotBinaryPath blank root error = %v, want ErrInvalidConfig", err)
	}
	if _, err := SlotBinaryPath(t.TempDir(), "invalid"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("SlotBinaryPath invalid slot error = %v, want ErrInvalidConfig", err)
	}
	if err := EnsureLayout(""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("EnsureLayout empty root error = %v, want ErrInvalidConfig", err)
	}

	root := t.TempDir()
	if err := EnsureLayout(root); err != nil {
		t.Fatalf("EnsureLayout(%q) error: %v", root, err)
	}

	for _, dir := range []string{
		filepath.Join(root, "slots", "slot-a"),
		filepath.Join(root, "slots", "slot-b"),
		CheckpointsDir(root),
	} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("expected directory %q to exist: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("expected %q to be a directory", dir)
		}
	}

	binA, err := SlotBinaryPath(root, SlotA)
	if err != nil {
		t.Fatalf("SlotBinaryPath A: %v", err)
	}
	wantA := filepath.Join(root, "slots", "slot-a", "axon")
	if binA != wantA {
		t.Fatalf("SlotBinaryPath A = %q, want %q", binA, wantA)
	}

	dirA, err := SlotDir(root, SlotA)
	if err != nil || dirA != filepath.Join(root, "slots", "slot-a") {
		t.Fatalf("SlotDir A = %q, err = %v", dirA, err)
	}

	blocker := filepath.Join(root, "file-blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := EnsureLayout(blocker); err == nil {
		t.Fatalf("expected EnsureLayout to fail when rootDir is a regular file")
	}
	cpBlockerRoot := t.TempDir()
	if err := os.WriteFile(CheckpointsDir(cpBlockerRoot), []byte("x"), 0o600); err != nil {
		t.Fatalf("write checkpoints blocker: %v", err)
	}
	if err := EnsureLayout(cpBlockerRoot); err == nil {
		t.Fatalf("expected EnsureLayout to fail when checkpoints path is a regular file")
	}
	if err := WriteCurrentPointer(filepath.Join(blocker, "nested"), SlotA, PointerModeFile); err == nil {
		t.Fatalf("expected WriteCurrentPointer to fail when rootDir parent is a file")
	}
	// Rename over a non-empty directory fails and exercises atomic temp cleanup.
	dirDest := filepath.Join(root, "non-empty-dir")
	if err := os.MkdirAll(filepath.Join(dirDest, "child"), 0o700); err != nil {
		t.Fatalf("mkdir non-empty-dir: %v", err)
	}
	if err := writeFileAtomic(root, dirDest, []byte("payload"), 0o600); err == nil {
		t.Fatalf("expected writeFileAtomic rename over non-empty directory to fail")
	}
}

func TestCurrentPointerAtomicSwapAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("atomic file pointer swap A to B to A", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := EnsureLayout(root); err != nil {
			t.Fatalf("EnsureLayout: %v", err)
		}

		for _, slot := range []string{SlotA, SlotB, SlotA} {
			if err := WriteCurrentPointer(root, slot, PointerModeFile); err != nil {
				t.Fatalf("WriteCurrentPointer(%q, file): %v", slot, err)
			}
			gotSlot, gotPath, err := ReadCurrentPointer(root)
			if err != nil {
				t.Fatalf("ReadCurrentPointer after %q: %v", slot, err)
			}
			if gotSlot != slot {
				t.Fatalf("ReadCurrentPointer slot = %q, want %q", gotSlot, slot)
			}
			wantPath, _ := SlotBinaryPath(root, slot)
			if gotPath != wantPath {
				t.Fatalf("ReadCurrentPointer path = %q, want %q", gotPath, wantPath)
			}
		}
	})

	t.Run("auto pointer mode works portably", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := EnsureLayout(root); err != nil {
			t.Fatalf("EnsureLayout: %v", err)
		}

		if err := WriteCurrentPointer(root, SlotA, PointerModeAuto); err != nil {
			t.Fatalf("WriteCurrentPointer auto A: %v", err)
		}
		if err := WriteCurrentPointer(root, SlotB, PointerModeAuto); err != nil {
			t.Fatalf("WriteCurrentPointer auto B: %v", err)
		}
		gotSlot, _, err := ReadCurrentPointer(root)
		if err != nil {
			t.Fatalf("ReadCurrentPointer auto: %v", err)
		}
		if gotSlot != SlotB {
			t.Fatalf("ReadCurrentPointer auto slot = %q, want %q", gotSlot, SlotB)
		}

		if runtime.GOOS != "windows" {
			info, lerr := os.Lstat(CurrentPointerPath(root))
			if lerr != nil {
				t.Fatalf("Lstat current: %v", lerr)
			}
			if info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("expected symlink on %s, got mode %v", runtime.GOOS, info.Mode())
			}
		}
	})

	t.Run("symlink pointer mode swap when supported by host OS", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := EnsureLayout(root); err != nil {
			t.Fatalf("EnsureLayout: %v", err)
		}

		err := WriteCurrentPointer(root, SlotA, PointerModeSymlink)
		if err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("unprivileged Windows symlink not available: %v", err)
			}
			t.Fatalf("WriteCurrentPointer symlink A: %v", err)
		}
		if err := WriteCurrentPointer(root, SlotB, PointerModeSymlink); err != nil {
			t.Fatalf("WriteCurrentPointer symlink B: %v", err)
		}
		gotSlot, _, rerr := ReadCurrentPointer(root)
		if rerr != nil {
			t.Fatalf("ReadCurrentPointer symlink: %v", rerr)
		}
		if gotSlot != SlotB {
			t.Fatalf("ReadCurrentPointer symlink slot = %q, want %q", gotSlot, SlotB)
		}
		// Symlink swap over a non-empty directory fails and cleans up temp symlink.
		dirRoot := t.TempDir()
		_ = os.MkdirAll(filepath.Join(CurrentPointerPath(dirRoot), "sub"), 0o700)
		if symSwapErr := WriteCurrentPointer(dirRoot, SlotA, PointerModeSymlink); symSwapErr == nil {
			t.Fatalf("expected symlink swap over non-empty directory to fail")
		}
		assertZeroTempFiles(t, dirRoot)
	})

	t.Run("tampered or missing pointer fails closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if _, _, err := ReadCurrentPointer(root); !errors.Is(err, ErrCorruptState) {
			t.Fatalf("missing pointer error = %v, want ErrCorruptState", err)
		}

		badTargets := []string{
			"",
			"../../etc/passwd",
			"/usr/bin/axon",
			"slots/slot-c/axon",
			strings.Repeat("a", 512),
		}
		for _, target := range badTargets {
			if err := os.WriteFile(CurrentPointerPath(root), []byte(target+"\n"), 0o600); err != nil {
				t.Fatalf("write bad pointer: %v", err)
			}
			if _, _, err := ReadCurrentPointer(root); !errors.Is(err, ErrCorruptState) {
				t.Fatalf("ReadCurrentPointer(%q) error = %v, want ErrCorruptState", target, err)
			}
		}

		_ = os.Remove(CurrentPointerPath(root))
		if err := os.Mkdir(CurrentPointerPath(root), 0o700); err != nil {
			t.Fatalf("mkdir current: %v", err)
		}
		if _, _, err := ReadCurrentPointer(root); !errors.Is(err, ErrCorruptState) {
			t.Fatalf("directory current pointer error = %v, want ErrCorruptState", err)
		}
	})

	t.Run("invalid write inputs fail closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := WriteCurrentPointer("", SlotA, PointerModeFile); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("empty root error = %v, want ErrInvalidConfig", err)
		}
		if err := WriteCurrentPointer(root, "invalid", PointerModeFile); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("invalid slot error = %v, want ErrInvalidConfig", err)
		}
		if err := WriteCurrentPointer(root, SlotA, PointerMode("bogus")); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("invalid mode error = %v, want ErrInvalidConfig", err)
		}
	})
}

func TestSHA256Helpers(t *testing.T) {
	t.Parallel()

	payload := []byte("axon-static-binary-payload")
	sum := sha256.Sum256(payload)
	hexLower := hex.EncodeToString(sum[:])
	hexUpper := strings.ToUpper(hexLower)

	norm, err := NormalizeSHA256Hex("  " + hexUpper + " ")
	if err != nil {
		t.Fatalf("NormalizeSHA256Hex valid upper: %v", err)
	}
	if norm != hexLower {
		t.Fatalf("NormalizeSHA256Hex = %q, want %q", norm, hexLower)
	}

	for _, bad := range []string{"", "abcd", strings.Repeat("z", 64), strings.Repeat("a", 63), strings.Repeat("a", 65)} {
		if _, err := NormalizeSHA256Hex(bad); !errors.Is(err, ErrInvalidChecksum) {
			t.Fatalf("NormalizeSHA256Hex(%q) error = %v, want ErrInvalidChecksum", bad, err)
		}
	}

	if !EqualSHA256Hex(hexLower, hexUpper) {
		t.Fatalf("EqualSHA256Hex expected true for identical digest in different case")
	}
	otherSum := sha256.Sum256([]byte("other"))
	if EqualSHA256Hex(hexLower, hex.EncodeToString(otherSum[:])) {
		t.Fatalf("EqualSHA256Hex expected false for distinct digests")
	}
	if EqualSHA256Hex("invalid", hexLower) || EqualSHA256Hex(hexLower, "invalid") {
		t.Fatalf("EqualSHA256Hex expected false for malformed hex")
	}

	root := t.TempDir()
	binPath := filepath.Join(root, "axon")
	if err := os.WriteFile(binPath, payload, 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	gotDigest, err := ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	if gotDigest != hexLower {
		t.Fatalf("ComputeFileSHA256 = %q, want %q", gotDigest, hexLower)
	}

	emptyPath := filepath.Join(root, "empty")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if _, err := ComputeFileSHA256(emptyPath); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("ComputeFileSHA256 empty file error = %v, want ErrCorruptState", err)
	}
	if _, err := ComputeFileSHA256(root); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("ComputeFileSHA256 directory error = %v, want ErrCorruptState", err)
	}
}
