package coreupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
)

func readRegularFileInRoot(dirRoot *os.Root, fileName string, maxBytes int64) ([]byte, error) {
	if !isSafeSingleName(fileName) {
		return nil, fmt.Errorf("%w: unsafe filename %q", ErrPathViolation, fileName)
	}
	lfi, err := dirRoot.Lstat(fileName)
	if err != nil {
		return nil, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrPathViolation, fileName)
	}
	f, err := dirRoot.Open(fileName)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ffi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(lfi, ffi) || !ffi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q identity changed", ErrPathViolation, fileName)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %q exceeds size cap", ErrCorruptState, fileName)
	}
	return data, nil
}

func hashFileInSlot(coreRoot *os.Root, slot string) (string, error) {
	if !isValidSlot(slot) {
		return "", fmt.Errorf("%w: invalid slot %q", ErrInvalidConfig, slot)
	}
	slotsRoot, err := openSubRoot(coreRoot, SlotsDirName, false)
	if err != nil {
		return "", err
	}
	defer slotsRoot.Close()
	slotRoot, err := openSubRoot(slotsRoot, slotDirName(slot), false)
	if err != nil {
		return "", err
	}
	defer slotRoot.Close()

	lfi, err := slotRoot.Lstat(BinaryName)
	if err != nil {
		return "", err
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: slot %s binary is not regular", ErrPathViolation, slot)
	}
	f, err := slotRoot.Open(BinaryName)
	if err != nil {
		return "", err
	}
	defer f.Close()
	ffi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(lfi, ffi) || !ffi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: slot %s binary identity changed", ErrPathViolation, slot)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func acquireFileLock(coreRoot *os.Root, now time.Time) (func(), error) {
	created := false
	lfi, err := coreRoot.Lstat(LockFileName)
	if errors.Is(err, os.ErrNotExist) {
		created = true
	} else if err != nil {
		return nil, err
	} else if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: lock file is not regular", ErrPathViolation)
	}

	f, err := coreRoot.OpenFile(LockFileName, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	keepOpen := false
	defer func() {
		if !keepOpen {
			_ = f.Close()
		}
	}()

	ffi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !ffi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: lock file is not regular", ErrPathViolation)
	}
	if lfi != nil && !os.SameFile(lfi, ffi) {
		return nil, fmt.Errorf("%w: lock file identity changed", ErrPathViolation)
	}
	if created {
		if err := syncDir(coreRoot); err != nil {
			return nil, err
		}
	}
	if err := tryFlockExclusive(f); err != nil {
		return nil, err
	}

	// Verify the locked inode is still linked at LockFileName (guard against external unlink).
	postFI, err := coreRoot.Lstat(LockFileName)
	if err != nil || postFI.Mode()&os.ModeSymlink != 0 || !postFI.Mode().IsRegular() || !os.SameFile(ffi, postFI) {
		unlockFlock(f)
		return nil, ErrLockBusy
	}
	if runtime.GOOS != "windows" {
		if err := f.Chmod(0o600); err != nil {
			unlockFlock(f)
			return nil, err
		}
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, io.SeekStart)
	_, _ = fmt.Fprintf(f, "%d %s\n", os.Getpid(), now.UTC().Format(time.RFC3339))
	_ = f.Sync()

	keepOpen = true
	return func() {
		unlockFlock(f)
		_ = f.Close()
	}, nil
}

func writeCurrentPointer(coreRoot *os.Root, slot string) error {
	if !isValidSlot(slot) {
		return fmt.Errorf("%w: invalid slot %q", ErrInvalidConfig, slot)
	}
	// If current exists, allow replacing either a regular file or a strictly valid relative slot symlink.
	if fi, err := coreRoot.Lstat(CurrentPointerName); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			target, rErr := coreRoot.Readlink(CurrentPointerName)
			if rErr != nil || (target != slotPointerTarget(SlotA) && target != slotPointerTarget(SlotB)) {
				return fmt.Errorf("%w: unexpected current pointer symlink", ErrPathViolation)
			}
		} else if !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: current pointer is not a regular file", ErrPathViolation)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := []byte(slotPointerTarget(slot) + "\n")
	return writeTempAndRename(coreRoot, CurrentPointerName, content, 0o600)
}

func readCurrentPointer(coreRoot *os.Root) (string, error) {
	fi, err := coreRoot.Lstat(CurrentPointerName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrStateMissing
		}
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := coreRoot.Readlink(CurrentPointerName)
		if err != nil {
			return "", err
		}
		switch target {
		case slotPointerTarget(SlotA):
			return SlotA, nil
		case slotPointerTarget(SlotB):
			return SlotB, nil
		default:
			return "", fmt.Errorf("%w: invalid current pointer symlink target", ErrPathViolation)
		}
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: current pointer is not a regular file", ErrPathViolation)
	}
	data, err := readRegularFileInRoot(coreRoot, CurrentPointerName, maxPointerFileBytes)
	if err != nil {
		return "", err
	}
	switch strings.TrimSpace(string(data)) {
	case slotPointerTarget(SlotA):
		return SlotA, nil
	case slotPointerTarget(SlotB):
		return SlotB, nil
	default:
		return "", fmt.Errorf("%w: invalid current pointer content", ErrCorruptState)
	}
}
