package coreupdate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// RootDirName is the confined subdirectory under <DataDir> owned by coreupdate.
	RootDirName = "core-updates"
	// SlotsDirName holds slot-a and slot-b subdirectories.
	SlotsDirName = "slots"
	// SlotA names the first Core binary slot.
	SlotA = "a"
	// SlotB names the second Core binary slot.
	SlotB = "b"
	// BinaryName is the executable filename inside each slot directory.
	BinaryName = "synapse"
	// CurrentPointerName names the active-slot pointer file in core-updates/.
	CurrentPointerName = "current"
	// StateFileName names the persisted JSON state file in core-updates/.
	StateFileName = "update-state.json"
	// CheckpointsDirName names the pre-staging checkpoint directory in core-updates/.
	CheckpointsDirName = "checkpoints"
	// LockFileName names the cross-process advisory exclusion lock file.
	LockFileName = ".update.lock"
	// MaxCheckpoints is the FIFO retention ceiling for checkpoint JSON files.
	MaxCheckpoints = 50

	maxPointerFileBytes = 256
)

func isValidSlot(slot string) bool {
	return slot == SlotA || slot == SlotB
}

func otherSlot(slot string) string {
	if slot == SlotA {
		return SlotB
	}
	return SlotA
}

func slotDirName(slot string) string {
	return "slot-" + slot
}

func slotPointerTarget(slot string) string {
	return SlotsDirName + "/" + slotDirName(slot) + "/" + BinaryName
}

func isSafeSingleName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if b < 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func openDataDirRoot(dataDir string) (*os.Root, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("%w: empty data directory", ErrInvalidConfig)
	}
	clean := filepath.Clean(dataDir)
	fi, err := os.Lstat(clean)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: data directory is a symlink", ErrPathViolation)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%w: data directory is not a directory", ErrPathViolation)
	}
	root, err := os.OpenRoot(clean)
	if err != nil {
		return nil, err
	}
	rootStat, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if !os.SameFile(fi, rootStat) {
		_ = root.Close()
		return nil, fmt.Errorf("%w: data directory identity changed", ErrPathViolation)
	}
	return root, nil
}

func openSubRoot(parent *os.Root, name string, create bool) (*os.Root, error) {
	if parent == nil {
		return nil, ErrInvalidConfig
	}
	if !isSafeSingleName(name) {
		return nil, fmt.Errorf("%w: unsafe directory name %q", ErrPathViolation, name)
	}
	lfi, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, err
		}
		if mkErr := parent.Mkdir(name, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return nil, mkErr
		}
		if err := syncDir(parent); err != nil {
			return nil, err
		}
		lfi, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %q is a symlink", ErrPathViolation, name)
	}
	if !lfi.IsDir() {
		return nil, fmt.Errorf("%w: %q is not a directory", ErrPathViolation, name)
	}

	dirFD, err := parent.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	ffi, err := dirFD.Stat()
	if err != nil {
		_ = dirFD.Close()
		return nil, err
	}
	if !os.SameFile(lfi, ffi) || !ffi.IsDir() {
		_ = dirFD.Close()
		return nil, fmt.Errorf("%w: directory %q identity mismatch", ErrPathViolation, name)
	}
	if runtime.GOOS != "windows" {
		if err := dirFD.Chmod(0o700); err != nil {
			_ = dirFD.Close()
			return nil, err
		}
	}
	if err := dirFD.Close(); err != nil {
		return nil, err
	}

	sub, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	subStat, err := sub.Stat(".")
	if err != nil {
		_ = sub.Close()
		return nil, err
	}
	if !os.SameFile(ffi, subStat) {
		_ = sub.Close()
		return nil, fmt.Errorf("%w: opened sub-root %q identity mismatch", ErrPathViolation, name)
	}
	return sub, nil
}

func syncDir(root *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	err = d.Sync()
	_ = d.Close()
	return err
}

func ensureLayout(dataDir string) (*os.Root, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("%w: empty data directory", ErrInvalidConfig)
	}
	clean := filepath.Clean(dataDir)
	if _, err := os.Lstat(clean); errors.Is(err, os.ErrNotExist) {
		if mkErr := os.MkdirAll(clean, 0o700); mkErr != nil {
			return nil, mkErr
		}
	}
	dataRoot, err := openDataDirRoot(clean)
	if err != nil {
		return nil, err
	}
	defer dataRoot.Close()

	coreRoot, err := openSubRoot(dataRoot, RootDirName, true)
	if err != nil {
		return nil, err
	}
	slotsRoot, err := openSubRoot(coreRoot, SlotsDirName, true)
	if err != nil {
		_ = coreRoot.Close()
		return nil, err
	}
	for _, slot := range []string{SlotA, SlotB} {
		sr, sErr := openSubRoot(slotsRoot, slotDirName(slot), true)
		if sErr != nil {
			_ = slotsRoot.Close()
			_ = coreRoot.Close()
			return nil, sErr
		}
		_ = sr.Close()
	}
	_ = slotsRoot.Close()
	cpRoot, err := openSubRoot(coreRoot, CheckpointsDirName, true)
	if err != nil {
		_ = coreRoot.Close()
		return nil, err
	}
	_ = cpRoot.Close()
	return coreRoot, nil
}

func writeFileAtomicInRoot(dirRoot *os.Root, fileName string, data []byte, perm os.FileMode) error {
	if !isSafeSingleName(fileName) {
		return fmt.Errorf("%w: unsafe filename %q", ErrPathViolation, fileName)
	}
	if fi, err := dirRoot.Lstat(fileName); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: existing %q is not a regular file", ErrPathViolation, fileName)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeTempAndRename(dirRoot, fileName, data, perm)
}

func writeTempAndRename(dirRoot *os.Root, fileName string, data []byte, perm os.FileMode) error {
	return writeStreamAtomicInRoot(dirRoot, fileName, bytes.NewReader(data), perm)
}

func writeStreamAtomicInRoot(dirRoot *os.Root, targetName string, r io.Reader, perm os.FileMode) error {
	randPart, err := randomHex(6)
	if err != nil {
		return err
	}
	tmpName := ".tmp-" + randPart
	f, err := dirRoot.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = dirRoot.Remove(tmpName)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := f.Chmod(perm); err != nil {
			return err
		}
	}
	if _, err := io.Copy(f, r); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	wroteFI, err := f.Stat()
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fi, err := dirRoot.Lstat(tmpName)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: temp file %q is not regular", ErrPathViolation, tmpName)
	}
	if !os.SameFile(wroteFI, fi) {
		return fmt.Errorf("%w: temp file %q identity changed before rename", ErrPathViolation, tmpName)
	}
	if err := dirRoot.Rename(tmpName, targetName); err != nil {
		return err
	}
	cleanup = false
	return syncDir(dirRoot)
}

func promoteTempInRoot(coreRoot *os.Root, tmpName, slot string) error {
	if !isValidSlot(slot) {
		return fmt.Errorf("%w: invalid slot %q", ErrInvalidConfig, slot)
	}
	if !isSafeSingleName(tmpName) {
		return fmt.Errorf("%w: unsafe temp name %q", ErrPathViolation, tmpName)
	}
	lfi, err := coreRoot.Lstat(tmpName)
	if err != nil {
		return err
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return fmt.Errorf("%w: staged temp %q is not a regular file", ErrPathViolation, tmpName)
	}
	src, err := coreRoot.Open(tmpName)
	if err != nil {
		return err
	}
	defer src.Close()
	ffi, err := src.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(lfi, ffi) || !ffi.Mode().IsRegular() {
		return fmt.Errorf("%w: staged temp %q identity mismatch", ErrPathViolation, tmpName)
	}
	slotsRoot, err := openSubRoot(coreRoot, SlotsDirName, true)
	if err != nil {
		return err
	}
	defer slotsRoot.Close()
	slotRoot, err := openSubRoot(slotsRoot, slotDirName(slot), true)
	if err != nil {
		return err
	}
	defer slotRoot.Close()
	if err := writeStreamAtomicInRoot(slotRoot, BinaryName, src, 0o700); err != nil {
		return err
	}
	if err := coreRoot.Remove(tmpName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(coreRoot)
}

func removeSlotBinary(coreRoot *os.Root, slot string) error {
	if !isValidSlot(slot) {
		return fmt.Errorf("%w: invalid slot %q", ErrInvalidConfig, slot)
	}
	slotsRoot, err := openSubRoot(coreRoot, SlotsDirName, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer slotsRoot.Close()
	slotRoot, err := openSubRoot(slotsRoot, slotDirName(slot), false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer slotRoot.Close()
	if err := slotRoot.Remove(BinaryName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(slotRoot)
}
