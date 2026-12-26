package archivesvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func checkModuleRequestSize(req any) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return ErrValidationFailed
	}
	defer clear(raw)
	if len(raw) > MaxModuleRequestBytes {
		return ErrPayloadTooLarge
	}
	return nil
}

func (s *Service) cleanupArtifactsLocked(ctx context.Context, paths []string) (removed, failed int) {
	removedByTenant := make(map[string]map[string]struct{})
	for _, rel := range paths {
		if rErr := s.removeArtifactByRelPath(rel); rErr != nil {
			failed++
			continue
		}
		removed++
		if tID, sID, pErr := parseArchiveRelPath(rel); pErr == nil {
			if removedByTenant[tID] == nil {
				removedByTenant[tID] = make(map[string]struct{})
			}
			removedByTenant[tID][sID] = struct{}{}
		}
	}
	for tID, ids := range removedByTenant {
		if recErr := s.reconcileLatestSnapshotLocked(ctx, tID, ids); recErr != nil {
			failed++
		}
	}
	return removed, failed
}

func (s *Service) loadAuditEntriesAsc(ctx context.Context, fromSeq, toSeq int64) ([]AuditEntry, error) {
	var clauses []string
	var args []any
	if fromSeq > 0 {
		clauses, args = append(clauses, "seq >= ?"), append(args, fromSeq)
	}
	if toSeq > 0 {
		clauses, args = append(clauses, "seq <= ?"), append(args, toSeq)
	}
	query := `SELECT seq, timestamp, actor, action, target, status, summary, details_json, prev_hash, entry_hash FROM audit_logs`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY seq ASC LIMIT ?`
	args = append(args, MaxSnapshotEntries)

	rows, err := s.store.ReaderDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if scanErr := rows.Scan(
			&e.Seq, &e.Timestamp, &e.Actor, &e.Action, &e.Target,
			&e.Status, &e.Summary, &e.DetailsJSON, &e.PrevHash, &e.EntryHash,
		); scanErr != nil {
			return nil, scanErr
		}
		if e.DetailsJSON == "" {
			e.DetailsJSON = "{}"
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SealAuditSnapshot reads audit entries (explicitly preserving details_json parity),
// derives the tenant HKDF signing key, calls POST /v1/seal-audit-snapshot, writes a
// symlink-jailed 0600 snapshot artifact exclusively, commits SQLite metadata, and only
// after commit succeeds updates AuditSnapshot.json and cleans up evicted artifacts.
func (s *Service) SealAuditSnapshot(ctx context.Context, in SealSnapshotInput) (store.ArchiveSignedDigestRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}
	snapshotID := strings.TrimSpace(in.SnapshotID)
	if snapshotID == "" {
		snapshotID = generateID("snap")
	} else if snapshotID, err = validateSlug(snapshotID); err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		if projectID, err = validateSlug(projectID); err != nil {
			return store.ArchiveSignedDigestRecord{}, err
		}
	}
	policyID := strings.TrimSpace(in.PolicyID)
	if policyID != "" {
		if policyID, err = validateSlug(policyID); err != nil {
			return store.ArchiveSignedDigestRecord{}, err
		}
		if err = s.validatePolicyTenant(ctx, policyID, tenantID); err != nil {
			return store.ArchiveSignedDigestRecord{}, err
		}
	}
	if in.FromSeq < 0 || in.ToSeq < 0 || (in.FromSeq > 0 && in.ToSeq > 0 && in.ToSeq < in.FromSeq) {
		return store.ArchiveSignedDigestRecord{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return store.ArchiveSignedDigestRecord{}, ErrModuleUnavailable
	}
	if _, gErr := s.store.GetArchiveSignedDigest(ctx, snapshotID); gErr == nil {
		return store.ArchiveSignedDigestRecord{}, ErrConflict
	} else if !errors.Is(gErr, ErrNotFound) {
		return store.ArchiveSignedDigestRecord{}, gErr
	}

	var entries []AuditEntry
	if len(in.Entries) > 0 {
		entries = make([]AuditEntry, len(in.Entries))
		for i, e := range in.Entries {
			if e.DetailsJSON == "" {
				e.DetailsJSON = "{}"
			}
			entries[i] = e
		}
	} else {
		entries, err = s.loadAuditEntriesAsc(ctx, in.FromSeq, in.ToSeq)
		if err != nil {
			return store.ArchiveSignedDigestRecord{}, err
		}
	}
	if len(entries) == 0 || len(entries) > MaxSnapshotEntries {
		return store.ArchiveSignedDigestRecord{}, ErrInvalidInput
	}

	knownSecrets, cleanupSecrets := s.collectProjectSecrets(ctx, projectID)
	defer cleanupSecrets()

	rawKey, err := s.deriveSigningKey(tenantID)
	if err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}
	defer clear(rawKey)

	b64Buf := make([]byte, base64.StdEncoding.EncodedLen(len(rawKey)))
	base64.StdEncoding.Encode(b64Buf, rawKey)
	defer clear(b64Buf)

	req := SealAuditSnapshotRequest{
		SigningKeyB64:      string(b64Buf),
		SnapshotID:         snapshotID,
		TenantID:           tenantID,
		ProjectID:          projectID,
		SealedAt:           s.nowRFC3339(),
		PrevSnapshotSHA256: strings.TrimSpace(in.PrevSnapshotSHA256),
		Entries:            entries,
		KnownSecrets:       knownSecrets,
	}
	defer func() { req.SigningKeyB64 = "" }()
	if err := checkModuleRequestSize(&req); err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}

	var resp SealAuditSnapshotResponse
	if callErr := s.callModule(ctx, endpointSealAuditSnapshot, &req, &resp); callErr != nil {
		return store.ArchiveSignedDigestRecord{}, callErr
	}
	if !resp.OK {
		return store.ArchiveSignedDigestRecord{}, ErrValidationFailed
	}
	snap := resp.Snapshot
	if snap.SnapshotID != snapshotID || snap.TenantID != tenantID || snap.ProjectID != projectID {
		return store.ArchiveSignedDigestRecord{}, ErrValidationFailed
	}
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}

	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()

	if _, gErr := s.store.GetArchiveSignedDigest(ctx, snapshotID); gErr == nil {
		return store.ArchiveSignedDigestRecord{}, ErrConflict
	} else if !errors.Is(gErr, ErrNotFound) {
		return store.ArchiveSignedDigestRecord{}, gErr
	}
	relPath, err := s.writeSnapshotExclusive(snap.TenantID, snap.SnapshotID, rawSnap)
	if err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}
	rec := store.ArchiveSignedDigestRecord{
		ID:                  snap.SnapshotID,
		TenantID:            snap.TenantID,
		ProjectID:           snap.ProjectID,
		PolicyID:            policyID,
		FirstSeq:            snap.FirstSeq,
		LastSeq:             snap.LastSeq,
		EntryCount:          snap.EntryCount,
		HeadHash:            snap.HeadHash,
		TipHash:             snap.TipHash,
		PrevSnapshotSHA256:  snap.PrevSnapshotSHA256,
		SnapshotSHA256:      snap.SnapshotSHA256,
		SignerFingerprint:   snap.SignerFingerprint,
		SignatureHMACSHA256: snap.SignatureHMACSHA256,
		ArtifactRelPath:     relPath,
		Verified:            false,
		SealedAt:            snap.SealedAt,
	}
	saved, evictedPaths, err := s.store.CommitArchiveSignedDigestTx(ctx, rec, nil)
	if err != nil {
		_ = s.removeArtifactByRelPath(relPath)
		return store.ArchiveSignedDigestRecord{}, err
	}
	// Only update AuditSnapshot.json and prune evicted files after DB commit succeeds.
	_ = s.writeLatestSnapshot(snap.TenantID, rawSnap)
	_, _ = s.cleanupArtifactsLocked(ctx, evictedPaths)
	s.appendAuditWithSecrets(ctx, actor, "archive.snapshot.sealed", saved.ID, "success", projectID, "audit snapshot sealed", map[string]any{
		"first_seq": saved.FirstSeq, "last_seq": saved.LastSeq, "entry_count": saved.EntryCount,
	}, knownSecrets, false)
	return saved, nil
}

// VerifyAuditSnapshot verifies a stored or caller-supplied snapshot via POST /v1/verify-audit-snapshot.
// Stored snapshot verification pins tenant, metadata, and DB digests before key derivation and updates
// verified and verified_at in archive_signed_digests on completion.
func (s *Service) VerifyAuditSnapshot(ctx context.Context, in VerifySnapshotInput) (VerifyAuditSnapshotResponse, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return VerifyAuditSnapshotResponse{}, err
	}
	hasInTenant := strings.TrimSpace(in.TenantID) != ""
	var cleanInTenant string
	if hasInTenant {
		cleanInTenant, err = validateTenantID(in.TenantID)
		if err != nil {
			return VerifyAuditSnapshotResponse{}, err
		}
	}
	if !s.ModuleAvailable(ctx) {
		return VerifyAuditSnapshotResponse{}, ErrModuleUnavailable
	}

	var snap SealedAuditSnapshot
	var storedID, tenantID string
	expectedSnapSHA := in.ExpectedSnapshotSHA256
	expectedPrevSHA := in.ExpectedPrevSnapshotSHA256

	if in.Snapshot != nil {
		snap = *in.Snapshot
		if hasInTenant && cleanInTenant != snap.TenantID {
			return VerifyAuditSnapshotResponse{}, ErrInvalidInput
		}
		if hasInTenant {
			tenantID = cleanInTenant
		} else {
			tenantID, err = validateTenantID(snap.TenantID)
			if err != nil {
				return VerifyAuditSnapshotResponse{}, err
			}
		}
	} else {
		cleanID, vErr := validateSlug(in.SnapshotID)
		if vErr != nil {
			return VerifyAuditSnapshotResponse{}, vErr
		}
		s.snapshotMu.Lock()
		rec, gErr := s.store.GetArchiveSignedDigest(ctx, cleanID)
		if gErr != nil {
			s.snapshotMu.Unlock()
			return VerifyAuditSnapshotResponse{}, gErr
		}
		if hasInTenant && cleanInTenant != rec.TenantID {
			s.snapshotMu.Unlock()
			return VerifyAuditSnapshotResponse{}, ErrInvalidInput
		}
		raw, rErr := s.readArtifactByRelPath(rec.ArtifactRelPath)
		s.snapshotMu.Unlock()
		if rErr != nil {
			return VerifyAuditSnapshotResponse{}, rErr
		}
		if dErr := decodeStrictSnapshotJSON(raw, &snap); dErr != nil {
			if uErr := s.store.UpdateArchiveSignedDigestVerification(ctx, cleanID, false, s.nowRFC3339()); uErr != nil {
				return VerifyAuditSnapshotResponse{}, uErr
			}
			return VerifyAuditSnapshotResponse{}, ErrSignatureInvalid
		}
		if snap.SnapshotID != rec.ID || snap.TenantID != rec.TenantID || snap.ProjectID != rec.ProjectID {
			if uErr := s.store.UpdateArchiveSignedDigestVerification(ctx, cleanID, false, s.nowRFC3339()); uErr != nil {
				return VerifyAuditSnapshotResponse{}, uErr
			}
			return VerifyAuditSnapshotResponse{}, ErrSignatureInvalid
		}
		if expectedSnapSHA != nil {
			if *expectedSnapSHA != rec.SnapshotSHA256 {
				return VerifyAuditSnapshotResponse{}, ErrSignatureInvalid
			}
		} else {
			pin := rec.SnapshotSHA256
			expectedSnapSHA = &pin
		}
		if expectedPrevSHA != nil {
			if *expectedPrevSHA != rec.PrevSnapshotSHA256 {
				return VerifyAuditSnapshotResponse{}, ErrSignatureInvalid
			}
		} else {
			pin := rec.PrevSnapshotSHA256
			expectedPrevSHA = &pin
		}
		tenantID = rec.TenantID
		storedID = cleanID
	}

	rawKey, err := s.deriveSigningKey(tenantID)
	if err != nil {
		return VerifyAuditSnapshotResponse{}, err
	}
	defer clear(rawKey)

	b64Buf := make([]byte, base64.StdEncoding.EncodedLen(len(rawKey)))
	base64.StdEncoding.Encode(b64Buf, rawKey)
	defer clear(b64Buf)

	req := VerifyAuditSnapshotRequest{
		SigningKeyB64:              string(b64Buf),
		ExpectedSnapshotSHA256:     expectedSnapSHA,
		ExpectedPrevSnapshotSHA256: expectedPrevSHA,
		Snapshot:                   snap,
	}
	defer func() { req.SigningKeyB64 = "" }()
	if err := checkModuleRequestSize(&req); err != nil {
		return VerifyAuditSnapshotResponse{}, err
	}

	var resp VerifyAuditSnapshotResponse
	if callErr := s.callModule(ctx, endpointVerifyAuditSnapshot, &req, &resp); callErr != nil {
		return VerifyAuditSnapshotResponse{}, callErr
	}

	nowStr := s.nowRFC3339()
	if storedID != "" {
		if uErr := s.store.UpdateArchiveSignedDigestVerification(ctx, storedID, resp.Valid, nowStr); uErr != nil {
			return VerifyAuditSnapshotResponse{}, uErr
		}
	}
	status := "success"
	if !resp.Valid {
		status = "failure"
	}
	s.appendAudit(ctx, actor, "archive.snapshot.verified", defaultStr(storedID, snap.SnapshotID), status, snap.ProjectID, "audit snapshot verification completed", map[string]any{
		"valid": resp.Valid, "signature_valid": resp.SignatureValid, "chain_valid": resp.ChainValid, "error_class": resp.ErrorClass,
	})
	if !resp.Valid {
		if resp.SignatureValid && (!resp.ChainValid || resp.ErrorClass == "chain_broken" || resp.ErrorClass == "metadata_mismatch") {
			return resp, ErrChainBroken
		}
		return resp, ErrSignatureInvalid
	}
	return resp, nil
}

// ExportAuditSnapshot reads the raw JSON bytes of a stored snapshot from the symlink-jailed directory.
func (s *Service) ExportAuditSnapshot(ctx context.Context, snapshotID string) ([]byte, error) {
	cleanID, err := validateSlug(snapshotID)
	if err != nil {
		return nil, err
	}
	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()
	rec, err := s.store.GetArchiveSignedDigest(ctx, cleanID)
	if err != nil {
		return nil, err
	}
	return s.readArtifactByRelPath(rec.ArtifactRelPath)
}

// GetSnapshot returns signed digest metadata by snapshot ID (works offline per Z5).
func (s *Service) GetSnapshot(ctx context.Context, snapshotID string) (store.ArchiveSignedDigestRecord, error) {
	cleanID, err := validateSlug(snapshotID)
	if err != nil {
		return store.ArchiveSignedDigestRecord{}, err
	}
	return s.store.GetArchiveSignedDigest(ctx, cleanID)
}

// ListSnapshots lists persisted signed audit digest rows.
func (s *Service) ListSnapshots(ctx context.Context, tenantID, projectID string, limit int) ([]store.ArchiveSignedDigestRecord, error) {
	return s.store.ListArchiveSignedDigests(ctx, strings.TrimSpace(tenantID), strings.TrimSpace(projectID), limit)
}

// DeleteSnapshot deletes a signed digest row from SQLite, unlinks its jailed disk artifact,
// and refreshes or unlinks AuditSnapshot.json if it referenced the deleted snapshot.
func (s *Service) DeleteSnapshot(ctx context.Context, snapshotID, actorRaw string) error {
	actor, err := validateActor(actorRaw)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(snapshotID)
	if err != nil {
		return err
	}
	s.snapshotMu.Lock()
	relPath, err := s.store.DeleteArchiveSignedDigest(ctx, cleanID)
	if err != nil {
		s.snapshotMu.Unlock()
		return err
	}
	if relPath != "" {
		_, _ = s.cleanupArtifactsLocked(ctx, []string{relPath})
	}
	s.snapshotMu.Unlock()
	s.appendAudit(ctx, actor, "archive.snapshot.deleted", cleanID, "success", "", "audit snapshot deleted", map[string]any{})
	return nil
}
