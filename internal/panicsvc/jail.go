package panicsvc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func checkNoSymlinkDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrPathViolation
	}
	return nil
}

func checkOptionalJailedDir(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, ErrPathViolation
	}
	return true, nil
}

func ensureJailedDir(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.Mkdir(path, 0o700); mkErr != nil {
			return mkErr
		}
		return os.Chmod(path, 0o700)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrPathViolation
	}
	return os.Chmod(path, 0o700)
}

func (s *Service) resolveBreakGlassPath(nodeID string) (string, string, error) {
	cleanNode, err := NormalizeNodeID(nodeID)
	if err != nil {
		return "", "", ErrPathViolation
	}
	panicDir := filepath.Join(s.dataDir, "panic")
	fileName := cleanNode + ".breakglass.json"
	bundlePath := filepath.Join(panicDir, fileName)
	rel, err := filepath.Rel(s.dataDir, bundlePath)
	if err != nil || rel != filepath.Join("panic", fileName) {
		return "", "", ErrPathViolation
	}
	return panicDir, bundlePath, nil
}

func (s *Service) writeJailedBreakGlassBundle(nodeID string, bundle SealedBreakGlassBundle) (string, error) {
	if err := checkNoSymlinkDir(s.dataDir); err != nil {
		return "", err
	}
	panicDir, bundlePath, err := s.resolveBreakGlassPath(nodeID)
	if err != nil {
		return "", err
	}
	if err := ensureJailedDir(panicDir); err != nil {
		return "", err
	}
	if info, lErr := os.Lstat(bundlePath); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return "", ErrPathViolation
	}

	raw, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxBreakGlassBundleBytes {
		return "", ErrBundleTooLarge
	}

	tmp, err := os.CreateTemp(panicDir, ".breakglass-tmp-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, bundlePath); err != nil {
		return "", err
	}
	cleanup = false
	_ = os.Chmod(bundlePath, 0o600)
	return bundlePath, nil
}

func (s *Service) readJailedBreakGlassBundle(nodeID string) (SealedBreakGlassBundle, bool, error) {
	if err := checkNoSymlinkDir(s.dataDir); err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	panicDir, bundlePath, err := s.resolveBreakGlassPath(nodeID)
	if err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	ok, err := checkOptionalJailedDir(panicDir)
	if !ok || err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	info, err := os.Lstat(bundlePath)
	if errors.Is(err, os.ErrNotExist) {
		return SealedBreakGlassBundle{}, false, nil
	}
	if err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return SealedBreakGlassBundle{}, false, ErrPathViolation
	}
	if info.Size() > MaxBreakGlassBundleBytes {
		return SealedBreakGlassBundle{}, false, ErrBundleTooLarge
	}

	f, err := os.Open(bundlePath)
	if err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxBreakGlassBundleBytes {
		return SealedBreakGlassBundle{}, false, ErrPathViolation
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBreakGlassBundleBytes+1))
	if err != nil {
		return SealedBreakGlassBundle{}, false, err
	}
	if len(raw) > MaxBreakGlassBundleBytes {
		return SealedBreakGlassBundle{}, false, ErrBundleTooLarge
	}

	var bundle SealedBreakGlassBundle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		return SealedBreakGlassBundle{}, true, ErrInvalidInput
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return SealedBreakGlassBundle{}, true, ErrInvalidInput
	}
	return bundle, true, nil
}
