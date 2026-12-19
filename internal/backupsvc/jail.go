package backupsvc

import (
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

func readJailedRegularFile(path string, maxBytes int64) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, ErrPathViolation
	}
	if info.Size() > maxBytes {
		return nil, false, ErrArchiveTooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxBytes {
		return nil, false, ErrPathViolation
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, false, ErrArchiveTooLarge
	}
	return data, true, nil
}

func (s *Service) resolveJailedArtifactPath(policyID, runID string) (string, string, error) {
	if err := ValidateID(policyID); err != nil {
		return "", "", ErrPathViolation
	}
	if err := ValidateID(runID); err != nil {
		return "", "", ErrPathViolation
	}
	backupsRoot := filepath.Join(s.dataDir, "backups")
	policyDir := filepath.Join(backupsRoot, policyID)
	artPath := filepath.Join(policyDir, runID+".synbak")
	rel, err := filepath.Rel(s.dataDir, artPath)
	if err != nil || rel != filepath.Join("backups", policyID, runID+".synbak") {
		return "", "", ErrPathViolation
	}
	return policyDir, artPath, nil
}

func (s *Service) checkJailedArtifactParents(policyID, runID string) (string, bool, error) {
	if err := checkNoSymlinkDir(s.dataDir); err != nil {
		return "", false, err
	}
	if ok, err := checkOptionalJailedDir(filepath.Join(s.dataDir, "backups")); !ok || err != nil {
		return "", false, err
	}
	policyDir, artPath, err := s.resolveJailedArtifactPath(policyID, runID)
	if err != nil {
		return "", false, err
	}
	if ok, err := checkOptionalJailedDir(policyDir); !ok || err != nil {
		return "", false, err
	}
	return artPath, true, nil
}

func (s *Service) writeJailedEnvelope(policyID, runID string, env SealedBackupEnvelope) (string, error) {
	if err := checkNoSymlinkDir(s.dataDir); err != nil {
		return "", err
	}
	backupsRoot := filepath.Join(s.dataDir, "backups")
	if err := ensureJailedDir(backupsRoot); err != nil {
		return "", err
	}
	policyDir, artPath, err := s.resolveJailedArtifactPath(policyID, runID)
	if err != nil {
		return "", err
	}
	if err := ensureJailedDir(policyDir); err != nil {
		return "", err
	}
	if info, lErr := os.Lstat(artPath); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return "", ErrPathViolation
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > MaxArchiveEnvelopeBytes {
		return "", ErrArchiveTooLarge
	}
	tmp, err := os.CreateTemp(policyDir, ".synbak-tmp-*")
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
	if err := os.Rename(tmpPath, artPath); err != nil {
		return "", err
	}
	cleanup = false
	_ = os.Chmod(artPath, 0o600)
	return "backups/" + policyID + "/" + runID + ".synbak", nil
}

func (s *Service) readJailedEnvelope(policyID, runID string) ([]byte, bool, error) {
	artPath, ok, err := s.checkJailedArtifactParents(policyID, runID)
	if !ok || err != nil {
		return nil, false, err
	}
	return readJailedRegularFile(artPath, MaxArchiveEnvelopeBytes)
}

func (s *Service) removeJailedArtifact(policyID, runID string) error {
	artPath, ok, err := s.checkJailedArtifactParents(policyID, runID)
	if !ok || err != nil {
		return err
	}
	info, err := os.Lstat(artPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrPathViolation
	}
	return os.Remove(artPath)
}

func (s *Service) removePolicyBackupDir(policyID string) error {
	if err := ValidateID(policyID); err != nil {
		return ErrPathViolation
	}
	if err := checkNoSymlinkDir(s.dataDir); err != nil {
		return err
	}
	backupsRoot := filepath.Join(s.dataDir, "backups")
	if ok, err := checkOptionalJailedDir(backupsRoot); !ok || err != nil {
		return err
	}
	policyDir := filepath.Join(backupsRoot, policyID)
	if ok, err := checkOptionalJailedDir(policyDir); !ok || err != nil {
		return err
	}
	return os.RemoveAll(policyDir)
}
