package archivesvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

const (
	archiveRootDirName = "archive"
	snapshotSuffix     = ".AuditSnapshot.json"
	latestSnapshotName = "AuditSnapshot.json"
)

func openDataDirRoot(dataDir string) (*os.Root, error) {
	info, err := os.Lstat(dataDir)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, ErrPathViolation
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	rst, err := root.Stat(".")
	if err != nil || !rst.IsDir() || !os.SameFile(info, rst) {
		_ = root.Close()
		return nil, ErrPathViolation
	}
	return root, nil
}

func openSubRoot(parent *os.Root, name string, create bool) (*os.Root, bool, error) {
	info, err := parent.Lstat(name)
	created := false
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, false, nil
		}
		if mkErr := parent.Mkdir(name, 0o700); mkErr != nil {
			return nil, false, mkErr
		}
		created = true
		info, err = parent.Lstat(name)
		if err != nil {
			return nil, false, err
		}
	} else if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, false, ErrPathViolation
	}
	sub, err := parent.OpenRoot(name)
	if err != nil {
		return nil, false, err
	}
	sst, err := sub.Stat(".")
	if err != nil || !sst.IsDir() || !os.SameFile(info, sst) {
		_ = sub.Close()
		return nil, false, ErrPathViolation
	}
	if created || sst.Mode().Perm() != 0o700 {
		if f, oErr := sub.Open("."); oErr == nil {
			_ = f.Chmod(0o700)
			_ = f.Close()
		}
	}
	return sub, true, nil
}

func (s *Service) openTenantRoot(tenantID string, create bool) (*os.Root, bool, error) {
	dataRoot, err := openDataDirRoot(s.dataDir)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = dataRoot.Close() }()
	archiveRoot, ok, err := openSubRoot(dataRoot, archiveRootDirName, create)
	if err != nil || !ok {
		return nil, false, err
	}
	defer func() { _ = archiveRoot.Close() }()
	return openSubRoot(archiveRoot, tenantID, create)
}

func parseArchiveRelPath(relPath string) (tenantID, snapshotID string, err error) {
	if relPath == "" || strings.Contains(relPath, "..") || strings.Contains(relPath, "\\") || strings.HasPrefix(relPath, "/") {
		return "", "", ErrPathViolation
	}
	parts := strings.Split(relPath, "/")
	if len(parts) != 3 || parts[0] != archiveRootDirName {
		return "", "", ErrPathViolation
	}
	tenantID, err = validateSlug(parts[1])
	if err != nil || tenantID != parts[1] {
		return "", "", ErrPathViolation
	}
	if !strings.HasSuffix(parts[2], snapshotSuffix) {
		return "", "", ErrPathViolation
	}
	rawSnapID := strings.TrimSuffix(parts[2], snapshotSuffix)
	snapshotID, err = validateSlug(rawSnapID)
	if err != nil || snapshotID != rawSnapID {
		return "", "", ErrPathViolation
	}
	return tenantID, snapshotID, nil
}

func decodeStrictSnapshotJSON(raw []byte, dst *SealedAuditSnapshot) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing json token")
	}
	return nil
}

func writeExclusiveInRoot(dirRoot *os.Root, fileName string, data []byte) error {
	if info, lErr := dirRoot.Lstat(fileName); lErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return ErrPathViolation
		}
		return ErrConflict
	} else if !errors.Is(lErr, os.ErrNotExist) {
		return lErr
	}
	f, err := dirRoot.OpenFile(fileName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		if info, lErr := dirRoot.Lstat(fileName); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
			return ErrPathViolation
		}
		return ErrConflict
	}
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = dirRoot.Remove(fileName)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeAtomicInRoot(dirRoot *os.Root, fileName string, data []byte) error {
	if info, lErr := dirRoot.Lstat(fileName); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return ErrPathViolation
	} else if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
		return lErr
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmpName := ".snapshot-tmp-" + hex.EncodeToString(rnd[:])
	tmp, err := dirRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = dirRoot.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if info, lErr := dirRoot.Lstat(fileName); lErr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return ErrPathViolation
	} else if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
		return lErr
	}
	if err := dirRoot.Rename(tmpName, fileName); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func readFileInRoot(dirRoot *os.Root, fileName string) ([]byte, error) {
	info, err := dirRoot.Lstat(fileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, ErrPathViolation
	}
	if info.Size() > MaxSnapshotFileBytes {
		return nil, ErrValidationFailed
	}
	f, err := dirRoot.Open(fileName)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || !os.SameFile(info, st) {
		return nil, ErrPathViolation
	}
	if st.Size() > MaxSnapshotFileBytes {
		return nil, ErrValidationFailed
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSnapshotFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxSnapshotFileBytes {
		return nil, ErrValidationFailed
	}
	return data, nil
}

func removeFileInRoot(dirRoot *os.Root, fileName string) error {
	info, err := dirRoot.Lstat(fileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrPathViolation
	}
	return dirRoot.Remove(fileName)
}

func (s *Service) writeSnapshotExclusive(tenantID, snapshotID string, raw []byte) (string, error) {
	cleanTenant, err := validateSlug(tenantID)
	if err != nil {
		return "", ErrPathViolation
	}
	cleanSnap, err := validateSlug(snapshotID)
	if err != nil {
		return "", ErrPathViolation
	}
	if int64(len(raw)) > MaxSnapshotFileBytes {
		return "", ErrValidationFailed
	}
	tenantRoot, _, err := s.openTenantRoot(cleanTenant, true)
	if err != nil {
		return "", err
	}
	defer func() { _ = tenantRoot.Close() }()
	if err := writeExclusiveInRoot(tenantRoot, cleanSnap+snapshotSuffix, raw); err != nil {
		return "", err
	}
	return archiveRootDirName + "/" + cleanTenant + "/" + cleanSnap + snapshotSuffix, nil
}

func (s *Service) writeLatestSnapshot(tenantID string, raw []byte) error {
	cleanTenant, err := validateSlug(tenantID)
	if err != nil {
		return ErrPathViolation
	}
	if int64(len(raw)) > MaxSnapshotFileBytes {
		return ErrValidationFailed
	}
	tenantRoot, _, err := s.openTenantRoot(cleanTenant, true)
	if err != nil {
		return err
	}
	defer func() { _ = tenantRoot.Close() }()
	return writeAtomicInRoot(tenantRoot, latestSnapshotName, raw)
}

func (s *Service) writeJailedSnapshotAndLatest(tenantID, snapshotID string, snap SealedAuditSnapshot) (string, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	rel, err := s.writeSnapshotExclusive(tenantID, snapshotID, raw)
	if err != nil {
		return "", err
	}
	if err := s.writeLatestSnapshot(tenantID, raw); err != nil {
		_ = s.removeArtifactByRelPath(rel)
		return "", err
	}
	return rel, nil
}

func (s *Service) readArtifactByRelPath(relPath string) ([]byte, error) {
	tenantID, snapshotID, err := parseArchiveRelPath(relPath)
	if err != nil {
		return nil, err
	}
	tenantRoot, ok, err := s.openTenantRoot(tenantID, false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}
	defer func() { _ = tenantRoot.Close() }()
	return readFileInRoot(tenantRoot, snapshotID+snapshotSuffix)
}

func (s *Service) removeArtifactByRelPath(relPath string) error {
	tenantID, snapshotID, err := parseArchiveRelPath(relPath)
	if err != nil {
		return err
	}
	tenantRoot, ok, err := s.openTenantRoot(tenantID, false)
	if err != nil || !ok {
		return err
	}
	defer func() { _ = tenantRoot.Close() }()
	return removeFileInRoot(tenantRoot, snapshotID+snapshotSuffix)
}

// reconcileLatestSnapshotLocked ensures AuditSnapshot.json for tenantID does not
// reference any removed snapshot ID or contain invalid JSON. When stale or invalid,
// it refreshes from the newest readable DB snapshot for that tenant or unlinks it.
func (s *Service) reconcileLatestSnapshotLocked(ctx context.Context, tenantID string, removedIDs map[string]struct{}) error {
	cleanTenant, err := validateSlug(tenantID)
	if err != nil {
		return ErrPathViolation
	}
	tenantRoot, ok, err := s.openTenantRoot(cleanTenant, false)
	if err != nil || !ok {
		return err
	}
	defer func() { _ = tenantRoot.Close() }()

	raw, rErr := readFileInRoot(tenantRoot, latestSnapshotName)
	if errors.Is(rErr, ErrNotFound) {
		return nil
	}
	if rErr != nil {
		if errors.Is(rErr, ErrPathViolation) {
			return rErr
		}
		return removeFileInRoot(tenantRoot, latestSnapshotName)
	}
	var cur SealedAuditSnapshot
	if dErr := decodeStrictSnapshotJSON(raw, &cur); dErr == nil && cur.SnapshotID != "" && cur.TenantID == cleanTenant {
		if _, removed := removedIDs[cur.SnapshotID]; !removed {
			return nil
		}
	}
	remaining, lErr := s.store.ListArchiveSignedDigests(ctx, cleanTenant, "", 10)
	if lErr == nil {
		for _, rec := range remaining {
			tID, sID, pErr := parseArchiveRelPath(rec.ArtifactRelPath)
			if pErr != nil || tID != cleanTenant {
				continue
			}
			candRaw, cErr := readFileInRoot(tenantRoot, sID+snapshotSuffix)
			if cErr != nil {
				continue
			}
			var cand SealedAuditSnapshot
			if decodeStrictSnapshotJSON(candRaw, &cand) == nil && cand.SnapshotID == rec.ID && cand.TenantID == rec.TenantID && cand.ProjectID == rec.ProjectID {
				return writeAtomicInRoot(tenantRoot, latestSnapshotName, candRaw)
			}
		}
	}
	return removeFileInRoot(tenantRoot, latestSnapshotName)
}
