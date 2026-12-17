// Package updater implements safe A/B binary slot staging, pre-flight
// checkpoints, HTTPS-only candidate verification, post-restart tunnel watchdog
// confirmation, and automatic rollback for the static axon node agent (R7).
package updater

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// SlotA identifies the first binary staging slot ("slots/slot-a/axon").
	SlotA = "a"
	// SlotB identifies the second binary staging slot ("slots/slot-b/axon").
	SlotB = "b"

	slotDirPerm        os.FileMode = 0o750
	checkpointsDirPerm os.FileMode = 0o700
	binaryFilePerm     os.FileMode = 0o755
	stateFilePerm      os.FileMode = 0o600
	maxPointerBytes    int64       = 256
)

// PointerMode selects how the active "current" slot pointer is materialized on disk.
type PointerMode string

const (
	// PointerModeAuto uses an atomic relative symlink on Unix hosts and an atomic
	// pointer file on Windows hosts where unprivileged symlink privileges may be absent.
	PointerModeAuto PointerMode = ""
	// PointerModeSymlink materializes "current" as a relative symlink swapped via os.Rename.
	PointerModeSymlink PointerMode = "symlink"
	// PointerModeFile materializes "current" as a 0600 pointer file swapped via os.Rename.
	PointerModeFile PointerMode = "file"
)

var (
	// ErrInvalidConfig indicates invalid updater configuration or caller arguments.
	ErrInvalidConfig = errors.New("updater: invalid configuration")
	// ErrCorruptState indicates missing, unreadable, or inconsistent persisted slot state.
	ErrCorruptState = errors.New("updater: corrupt or inconsistent update state")
	// ErrStateMissing indicates that update-state.json does not exist yet.
	ErrStateMissing = errors.New("updater: update-state.json not found")
	// ErrPendingConfirmation blocks staging another update before the current switch is confirmed.
	ErrPendingConfirmation = errors.New("updater: previous slot switch is still pending confirmation")
	// ErrInsecureTransport rejects non-HTTPS schemes, empty hosts, userinfo URLs, or unsafe redirects.
	ErrInsecureTransport = errors.New("updater: insecure download transport")
	// ErrDownloadTooLarge rejects candidate binaries exceeding MaxDownloadBytes.
	ErrDownloadTooLarge = errors.New("updater: candidate binary exceeds maximum download size")
	// ErrInvalidChecksum rejects malformed expected SHA-256 hex digests.
	ErrInvalidChecksum = errors.New("updater: invalid SHA-256 digest format")
	// ErrChecksumMismatch rejects downloaded candidates whose SHA-256 does not match ExpectedSHA256.
	ErrChecksumMismatch = errors.New("updater: candidate SHA-256 checksum mismatch")
	// ErrSignatureInvalid rejects candidates failing cryptographic SignatureVerifier checks.
	ErrSignatureInvalid = errors.New("updater: candidate cryptographic signature verification failed")
	// ErrCandidateValidation rejects candidates failing BinaryValidator pre-switch execution self-tests.
	ErrCandidateValidation = errors.New("updater: candidate binary self-test validation failed")
	// ErrNoRollbackSlot indicates no verified previous slot binary is available for rollback.
	ErrNoRollbackSlot = errors.New("updater: no previous rollback slot available")
	// ErrProbeFatal signals an unrecoverable tunnel probe error requiring immediate rollback.
	ErrProbeFatal = errors.New("updater: fatal tunnel probe failure")
	// ErrCanaryNotFound indicates the requested canary node ID is absent from the target node set.
	ErrCanaryNotFound = errors.New("updater: canary node not found in target fleet")
	// ErrEmptyFleet rejects canary planning against an empty target node list.
	ErrEmptyFleet = errors.New("updater: target node list is empty")
)

func cleanRootDir(rootDir string) (string, error) {
	trimmed := strings.TrimSpace(rootDir)
	if trimmed == "" {
		return "", fmt.Errorf("%w: root directory must not be empty", ErrInvalidConfig)
	}
	return filepath.Clean(trimmed), nil
}

// ValidateSlot checks that slot is either SlotA ("a") or SlotB ("b").
func ValidateSlot(slot string) error {
	if slot == SlotA || slot == SlotB {
		return nil
	}
	return fmt.Errorf("%w: unsupported slot %q", ErrInvalidConfig, slot)
}

// InactiveSlot returns the opposite staging slot for a validated active slot.
func InactiveSlot(active string) (string, error) {
	switch active {
	case SlotA:
		return SlotB, nil
	case SlotB:
		return SlotA, nil
	default:
		return "", fmt.Errorf("%w: unsupported active slot %q", ErrInvalidConfig, active)
	}
}

func slotDirPath(cleanRoot, slot string) string {
	return filepath.Join(cleanRoot, "slots", "slot-"+slot)
}

func slotBinPath(cleanRoot, slot string) string {
	return filepath.Join(slotDirPath(cleanRoot, slot), "axon")
}

// SlotDir returns "<rootDir>/slots/slot-<slot>" after validating rootDir and slot.
func SlotDir(rootDir, slot string) (string, error) {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return "", err
	}
	if err := ValidateSlot(slot); err != nil {
		return "", err
	}
	return slotDirPath(cleanRoot, slot), nil
}

// SlotBinaryPath returns "<rootDir>/slots/slot-<slot>/axon" after validating rootDir and slot.
func SlotBinaryPath(rootDir, slot string) (string, error) {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return "", err
	}
	if err := ValidateSlot(slot); err != nil {
		return "", err
	}
	return slotBinPath(cleanRoot, slot), nil
}

// CurrentPointerPath returns "<rootDir>/current".
func CurrentPointerPath(rootDir string) string {
	return filepath.Join(filepath.Clean(rootDir), "current")
}

// StateFilePath returns "<rootDir>/update-state.json".
func StateFilePath(rootDir string) string {
	return filepath.Join(filepath.Clean(rootDir), "update-state.json")
}

// CheckpointsDir returns "<rootDir>/checkpoints".
func CheckpointsDir(rootDir string) string {
	return filepath.Join(filepath.Clean(rootDir), "checkpoints")
}

// EnsureLayout creates the deterministic A/B slot and checkpoint directories under rootDir.
func EnsureLayout(rootDir string) error {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return err
	}
	for _, slot := range []string{SlotA, SlotB} {
		dir := slotDirPath(cleanRoot, slot)
		if mkErr := os.MkdirAll(dir, slotDirPerm); mkErr != nil {
			return fmt.Errorf("creating slot directory %q: %w", dir, mkErr)
		}
	}
	cpDir := CheckpointsDir(cleanRoot)
	if mkErr := os.MkdirAll(cpDir, checkpointsDirPerm); mkErr != nil {
		return fmt.Errorf("creating checkpoints directory %q: %w", cpDir, mkErr)
	}
	return nil
}

// WriteCurrentPointer atomically updates "<rootDir>/current" to reference the target slot binary.
func WriteCurrentPointer(rootDir, slot string, mode PointerMode) error {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return err
	}
	if err := ValidateSlot(slot); err != nil {
		return err
	}
	if err := os.MkdirAll(cleanRoot, slotDirPerm); err != nil {
		return fmt.Errorf("creating root directory %q: %w", cleanRoot, err)
	}

	effective := mode
	if effective == PointerModeAuto {
		effective = PointerModeSymlink
		if runtime.GOOS == "windows" {
			effective = PointerModeFile
		}
	}

	currentPath := CurrentPointerPath(cleanRoot)
	switch effective {
	case PointerModeFile:
		payload := []byte("slots/slot-" + slot + "/axon\n")
		return writeFileAtomic(cleanRoot, currentPath, payload, stateFilePerm)
	case PointerModeSymlink:
		suffix, randErr := randomHex(4)
		if randErr != nil {
			return randErr
		}
		tmpLink := filepath.Join(cleanRoot, ".current.tmp."+suffix)
		_ = os.Remove(tmpLink)
		relTarget := filepath.Join("slots", "slot-"+slot, "axon")
		if symErr := os.Symlink(relTarget, tmpLink); symErr != nil {
			return fmt.Errorf("creating temporary symlink %q: %w", tmpLink, symErr)
		}
		if renErr := os.Rename(tmpLink, currentPath); renErr != nil {
			_ = os.Remove(tmpLink)
			return fmt.Errorf("swapping active symlink %q: %w", currentPath, renErr)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported pointer mode %q", ErrInvalidConfig, mode)
	}
}

// ReadCurrentPointer resolves "<rootDir>/current" (symlink or atomic pointer file)
// and validates that it points strictly to slots/slot-a/axon or slots/slot-b/axon.
func ReadCurrentPointer(rootDir string) (string, string, error) {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return "", "", err
	}
	currentPath := CurrentPointerPath(cleanRoot)
	info, err := os.Lstat(currentPath)
	if err != nil {
		return "", "", fmt.Errorf("%w: reading current pointer: %w", ErrCorruptState, err)
	}

	var rawTarget string
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		linkTarget, linkErr := os.Readlink(currentPath)
		if linkErr != nil {
			return "", "", fmt.Errorf("%w: reading current symlink: %w", ErrCorruptState, linkErr)
		}
		rawTarget = linkTarget
	case info.Mode().IsRegular():
		if info.Size() <= 0 || info.Size() > maxPointerBytes {
			return "", "", fmt.Errorf("%w: invalid current pointer file size %d", ErrCorruptState, info.Size())
		}
		b, readErr := os.ReadFile(currentPath)
		if readErr != nil {
			return "", "", fmt.Errorf("%w: reading current pointer file: %w", ErrCorruptState, readErr)
		}
		rawTarget = string(b)
	default:
		return "", "", fmt.Errorf("%w: current pointer has unexpected mode %v", ErrCorruptState, info.Mode())
	}

	normalized := strings.TrimSpace(filepath.ToSlash(rawTarget))
	var slot string
	switch normalized {
	case "slots/slot-a/axon":
		slot = SlotA
	case "slots/slot-b/axon":
		slot = SlotB
	default:
		return "", "", fmt.Errorf("%w: invalid current pointer target %q", ErrCorruptState, normalized)
	}

	return slot, slotBinPath(cleanRoot, slot), nil
}

// NormalizeSHA256Hex validates a 64-character hexadecimal SHA-256 digest and returns lowercase hex.
func NormalizeSHA256Hex(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != sha256.Size*2 {
		return "", fmt.Errorf("%w: expected 64 hex characters, got length %d", ErrInvalidChecksum, len(trimmed))
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != sha256.Size {
		return "", fmt.Errorf("%w: invalid hex encoding", ErrInvalidChecksum)
	}
	return hex.EncodeToString(decoded), nil
}

// EqualSHA256Hex compares two 64-hex SHA-256 digests in constant time.
func EqualSHA256Hex(actualHex, expectedHex string) bool {
	aNorm, errA := NormalizeSHA256Hex(actualHex)
	bNorm, errB := NormalizeSHA256Hex(expectedHex)
	if errA != nil || errB != nil {
		return false
	}
	aBytes, _ := hex.DecodeString(aNorm)
	bBytes, _ := hex.DecodeString(bNorm)
	return subtle.ConstantTimeCompare(aBytes, bBytes) == 1
}

// ComputeFileSHA256 streams a regular non-empty binary file and returns its lowercase SHA-256 hex digest.
func ComputeFileSHA256(path string) (string, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("%w: stat binary %q: %w", ErrCorruptState, path, err)
	}
	if !linfo.Mode().IsRegular() || linfo.Size() <= 0 {
		return "", fmt.Errorf("%w: binary %q must be a non-empty regular file", ErrCorruptState, path)
	}

	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: opening binary %q: %w", ErrCorruptState, path, err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("%w: hashing binary %q: %w", ErrCorruptState, path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("reading cryptographic randomness: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func writeFileAtomic(dir, destPath string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(dir, slotDirPerm); err != nil {
		return fmt.Errorf("ensuring directory %q: %w", dir, err)
	}
	tmpFile, err := os.CreateTemp(dir, ".tmp-axon-updater-*")
	if err != nil {
		return fmt.Errorf("creating temp file in %q: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("writing temp file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Chmod(perm); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("fsync temp file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("closing temp file %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("renaming %q to %q: %w", tmpPath, destPath, err)
	}
	committed = true
	return nil
}
