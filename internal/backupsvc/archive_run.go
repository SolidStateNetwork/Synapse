package backupsvc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var allowlistedLexiconFiles = []string{
	"Architecture.md",
	"Memory.md",
	"Milestones.md",
	"AGENTS.md",
	"State.json",
}

// RunBackup executes a Core SQLite + optional scrubbed lexicon archive backup against modules/backup,
// persisting the sealed .synbak envelope atomically inside the symlink-jailed backups directory.
func (s *Service) RunBackup(ctx context.Context, actor, policyID string) (store.BackupRunRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.BackupRunRecord{}, err
	}
	if err := ValidateID(policyID); err != nil {
		return store.BackupRunRecord{}, err
	}
	// Z5 fail-isolation: verify module availability before Vault reads, snapshots, or outbound calls.
	if !s.ModuleAvailable(ctx) {
		return store.BackupRunRecord{}, ErrModuleUnavailable
	}
	if isNilInterface(s.subkeys) {
		return store.BackupRunRecord{}, ErrSecretsUnavailable
	}

	pol, err := s.store.GetBackupPolicy(ctx, policyID)
	if err != nil {
		return store.BackupRunRecord{}, err
	}
	if pol.Kind != KindCoreArchive {
		return store.BackupRunRecord{}, ErrInvalidInput
	}

	runID, err := generateRunID("run")
	if err != nil {
		return store.BackupRunRecord{}, err
	}
	startedAt := stamp(s.clock())
	run := store.BackupRunRecord{
		ID:        runID,
		PolicyID:  pol.ID,
		Status:    RunStatusRunning,
		StartedAt: startedAt,
	}
	if err := s.store.InsertBackupRun(ctx, run); err != nil {
		return store.BackupRunRecord{}, err
	}

	failRun := func(errClass string, retErr error) (store.BackupRunRecord, error) {
		completedAt := stamp(s.clock())
		safeClass := sanitizeRunErrorClass(errClass)
		_ = s.store.CompleteBackupRun(ctx, runID, store.BackupRunCompletion{
			Status:      RunStatusFailed,
			ErrorClass:  safeClass,
			CompletedAt: completedAt,
		})
		s.publishEvent(ctx, TopicBackupRunFailed, "backup:run:"+runID+":failed", map[string]any{
			"policy_id":   pol.ID,
			"run_id":      runID,
			"status":      RunStatusFailed,
			"error_class": safeClass,
		})
		_ = s.auditAction(ctx, cleanActor, "backup.run.failed", runID, "error", "Core backup run failed", map[string]any{
			"policy_id":   pol.ID,
			"run_id":      runID,
			"error_class": safeClass,
		})
		failedRec, getErr := s.store.GetBackupRun(ctx, runID)
		if getErr != nil {
			run.Status = RunStatusFailed
			run.ErrorClass = safeClass
			run.CompletedAt = completedAt
			return run, retErr
		}
		return failedRec, retErr
	}

	rawKey, err := s.subkeys.DeriveSubkey(PurposeArchiveKeyPrefix + pol.ID)
	if err != nil || len(rawKey) != AES256KeyBytes {
		clear(rawKey)
		return failRun("seal_failed", ErrSecretsUnavailable)
	}
	defer clear(rawKey)
	keyB64 := base64.StdEncoding.EncodeToString(rawKey)

	dbBytes, err := s.store.SnapshotSQLiteBytes(ctx, s.maxRawArchiveBytes)
	if errors.Is(err, store.ErrSnapshotTooLarge) {
		return failRun("size_limit", ErrArchiveTooLarge)
	}
	if err != nil {
		return failRun("snapshot_failed", err)
	}

	totalBytes := int64(len(dbBytes))
	entries := []ArchiveEntryInput{
		{Name: "core-db.sqlite", ContentBase64: base64.StdEncoding.EncodeToString(dbBytes)},
	}
	manifestEntries := []ArchiveManifestEntry{
		{Name: "core-db.sqlite", Bytes: int64(len(dbBytes)), SHA256: sha256Hex(dbBytes)},
	}

	if pol.IncludeLexicon {
		lexEntries, lexMeta, lexBytes, lexErr := s.collectScrubbedLexicon(ctx, totalBytes)
		if errors.Is(lexErr, ErrArchiveTooLarge) {
			return failRun("size_limit", ErrArchiveTooLarge)
		}
		if errors.Is(lexErr, ErrPathViolation) {
			return failRun("storage_failed", ErrPathViolation)
		}
		if lexErr != nil {
			return failRun("snapshot_failed", lexErr)
		}
		totalBytes += lexBytes
		entries = append(entries, lexEntries...)
		manifestEntries = append(manifestEntries, lexMeta...)
	}

	sort.Slice(manifestEntries, func(i, j int) bool { return manifestEntries[i].Name < manifestEntries[j].Name })
	manifestBytes, err := json.Marshal(ArchiveManifest{
		Format:        BackupEnvelopeFormat,
		PolicyID:      pol.ID,
		RunID:         runID,
		CreatedAt:     startedAt,
		SchemaVersion: store.LatestSchemaVersion,
		Entries:       manifestEntries,
	})
	if err != nil {
		return failRun("snapshot_failed", err)
	}
	totalBytes += int64(len(manifestBytes))
	if totalBytes > s.maxRawArchiveBytes {
		return failRun("size_limit", ErrArchiveTooLarge)
	}
	entries = append(entries, ArchiveEntryInput{
		Name:          "manifest.json",
		ContentBase64: base64.StdEncoding.EncodeToString(manifestBytes),
	})

	var sealResp ArchiveSealResponse
	sealReq := ArchiveSealRequest{
		PolicyID:  pol.ID,
		RunID:     runID,
		CreatedAt: startedAt,
		KeyBase64: keyB64,
		Entries:   entries,
	}
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, "/v1/archive-seal", sealReq, &sealResp, DefaultArchiveCallTimeout); err != nil {
		if !s.ModuleAvailable(ctx) {
			return failRun("module_unavailable", ErrModuleUnavailable)
		}
		return failRun("seal_failed", err)
	}
	if !sealResp.OK || sealResp.CiphertextBase64 == "" || sealResp.NonceBase64 == "" || len(sealResp.CiphertextSHA256) != 64 {
		return failRun("seal_failed", errors.New("backup: invalid seal response"))
	}

	env := SealedBackupEnvelope{
		Format:           BackupEnvelopeFormat,
		PolicyID:         pol.ID,
		RunID:            runID,
		CreatedAt:        startedAt,
		NonceBase64:      sealResp.NonceBase64,
		CiphertextBase64: sealResp.CiphertextBase64,
		CiphertextSHA256: sealResp.CiphertextSHA256,
		PlaintextBytes:   sealResp.PlaintextBytes,
		CiphertextBytes:  sealResp.CiphertextBytes,
		EntryCount:       sealResp.EntryCount,
	}
	relPath, err := s.writeJailedEnvelope(pol.ID, runID, env)
	if err != nil {
		return failRun("storage_failed", err)
	}

	completedAt := stamp(s.clock())
	if err := s.store.CompleteBackupRun(ctx, runID, store.BackupRunCompletion{
		Status:           RunStatusSucceeded,
		ArtifactRelPath:  relPath,
		CiphertextSHA256: sealResp.CiphertextSHA256,
		PlaintextBytes:   sealResp.PlaintextBytes,
		CiphertextBytes:  sealResp.CiphertextBytes,
		EntryCount:       sealResp.EntryCount,
		CompletedAt:      completedAt,
	}); err != nil {
		return failRun("storage_failed", err)
	}

	s.publishEvent(ctx, TopicBackupRunSucceeded, "backup:run:"+runID+":succeeded", map[string]any{
		"policy_id":         pol.ID,
		"run_id":            runID,
		"status":            RunStatusSucceeded,
		"ciphertext_sha256": sealResp.CiphertextSHA256,
		"entry_count":       sealResp.EntryCount,
	})
	_ = s.auditAction(ctx, cleanActor, "backup.run.succeeded", runID, "ok", "Core backup run succeeded", map[string]any{
		"policy_id":        pol.ID,
		"run_id":           runID,
		"ciphertext_bytes": sealResp.CiphertextBytes,
		"entry_count":      sealResp.EntryCount,
	})
	return s.store.GetBackupRun(ctx, runID)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sanitizeRunErrorClass(raw string) string {
	switch raw {
	case "", "invalid_input", "snapshot_failed", "size_limit", "module_unavailable", "seal_failed", "storage_failed":
		return raw
	default:
		return "seal_failed"
	}
}

func (s *Service) collectScrubbedLexicon(ctx context.Context, usedBytes int64) ([]ArchiveEntryInput, []ArchiveManifestEntry, int64, error) {
	projectsRoot := filepath.Join(s.dataDir, "projects")
	if err := checkNoSymlinkDir(s.dataDir); err != nil {
		return nil, nil, 0, err
	}
	info, err := os.Lstat(projectsRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, 0, nil
	}
	if err != nil {
		return nil, nil, 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil, 0, ErrPathViolation
	}

	knownSecrets, err := s.resolveRedactSecrets(ctx)
	if err != nil {
		return nil, nil, 0, err
	}

	dirEntries, err := os.ReadDir(projectsRoot)
	if err != nil {
		return nil, nil, 0, err
	}
	sort.Slice(dirEntries, func(i, j int) bool { return dirEntries[i].Name() < dirEntries[j].Name() })

	var outEntries []ArchiveEntryInput
	var outMeta []ArchiveManifestEntry
	var added int64

	for _, de := range dirEntries {
		projID := de.Name()
		if !validatePBSSlug(projID) {
			continue
		}
		projDir := filepath.Join(projectsRoot, projID)
		pInfo, lErr := os.Lstat(projDir)
		if lErr != nil {
			return nil, nil, 0, lErr
		}
		if pInfo.Mode()&os.ModeSymlink != 0 {
			return nil, nil, 0, ErrPathViolation
		}
		if !pInfo.IsDir() {
			continue
		}
		for _, fname := range allowlistedLexiconFiles {
			fpath := filepath.Join(projDir, fname)
			raw, exists, rErr := readJailedRegularFile(fpath, MaxLexiconFileBytes)
			if rErr != nil {
				return nil, nil, 0, rErr
			}
			if !exists {
				continue
			}
			scrubbed := []byte(scrubText(string(raw), knownSecrets))
			added += int64(len(scrubbed))
			if usedBytes+added > s.maxRawArchiveBytes {
				return nil, nil, 0, ErrArchiveTooLarge
			}
			entryName := "projects/" + projID + "/" + fname
			outEntries = append(outEntries, ArchiveEntryInput{
				Name:          entryName,
				ContentBase64: base64.StdEncoding.EncodeToString(scrubbed),
			})
			outMeta = append(outMeta, ArchiveManifestEntry{
				Name:   entryName,
				Bytes:  int64(len(scrubbed)),
				SHA256: sha256Hex(scrubbed),
			})
		}
	}
	return outEntries, outMeta, added, nil
}
