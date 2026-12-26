package store

import (
	"context"
	"database/sql"
	"errors"
)

const (
	archiveDigestColumns = `id,tenant_id,project_id,policy_id,first_seq,last_seq,entry_count,head_hash,tip_hash,prev_snapshot_sha256,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,artifact_rel_path,verified,verified_at,sealed_at`
	archiveReportColumns = `id,tenant_id,project_id,policy_id,period_label,overall_status,summary_json,markdown,redactions_applied,content_sha256,generated_at`
)

// ArchiveSignedDigestRecord represents a secret-free row in archive_signed_digests.
type ArchiveSignedDigestRecord struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	ProjectID           string `json:"project_id"`
	PolicyID            string `json:"policy_id"`
	FirstSeq            int64  `json:"first_seq"`
	LastSeq             int64  `json:"last_seq"`
	EntryCount          int    `json:"entry_count"`
	HeadHash            string `json:"head_hash"`
	TipHash             string `json:"tip_hash"`
	PrevSnapshotSHA256  string `json:"prev_snapshot_sha256"`
	SnapshotSHA256      string `json:"snapshot_sha256"`
	SignerFingerprint   string `json:"signer_fingerprint"`
	SignatureHMACSHA256 string `json:"signature_hmac_sha256"`
	ArtifactRelPath     string `json:"artifact_rel_path"`
	Verified            bool   `json:"verified"`
	VerifiedAt          string `json:"verified_at"`
	SealedAt            string `json:"sealed_at"`
}

// ArchiveComplianceReportRecord represents a secret-free row in archive_compliance_reports.
type ArchiveComplianceReportRecord struct {
	ID                string `json:"id"`
	TenantID          string `json:"tenant_id"`
	ProjectID         string `json:"project_id"`
	PolicyID          string `json:"policy_id"`
	PeriodLabel       string `json:"period_label"`
	OverallStatus     string `json:"overall_status"`
	SummaryJSON       string `json:"summary_json"`
	Markdown          string `json:"markdown"`
	RedactionsApplied int    `json:"redactions_applied"`
	ContentSHA256     string `json:"content_sha256"`
	GeneratedAt       string `json:"generated_at"`
}

func scanArchiveSignedDigest(row rowScanner) (ArchiveSignedDigestRecord, error) {
	var rec ArchiveSignedDigestRecord
	var policyID sql.NullString
	var verified int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &policyID,
		&rec.FirstSeq, &rec.LastSeq, &rec.EntryCount,
		&rec.HeadHash, &rec.TipHash, &rec.PrevSnapshotSHA256, &rec.SnapshotSHA256,
		&rec.SignerFingerprint, &rec.SignatureHMACSHA256, &rec.ArtifactRelPath,
		&verified, &rec.VerifiedAt, &rec.SealedAt,
	); err != nil {
		return ArchiveSignedDigestRecord{}, err
	}
	if policyID.Valid {
		rec.PolicyID = policyID.String
	}
	rec.Verified = verified != 0
	return rec, nil
}

func scanArchiveComplianceReport(row rowScanner) (ArchiveComplianceReportRecord, error) {
	var rec ArchiveComplianceReportRecord
	var policyID sql.NullString
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &policyID,
		&rec.PeriodLabel, &rec.OverallStatus, &rec.SummaryJSON, &rec.Markdown,
		&rec.RedactionsApplied, &rec.ContentSHA256, &rec.GeneratedAt,
	); err != nil {
		return ArchiveComplianceReportRecord{}, err
	}
	if policyID.Valid {
		rec.PolicyID = policyID.String
	}
	return rec, nil
}

func pruneArchiveDigestsTx(ctx context.Context, tx *sql.Tx) ([]string, error) {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM archive_signed_digests`).Scan(&total); err != nil {
		return nil, err
	}
	excess := total - MaxArchiveSignedDigests
	if excess <= 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, artifact_rel_path FROM archive_signed_digests ORDER BY sealed_at ASC, rowid ASC, id ASC LIMIT ?`, excess,
	)
	if err != nil {
		return nil, err
	}
	var ids []string
	var evictedPaths []string
	for rows.Next() {
		var id, rel string
		if scanErr := rows.Scan(&id, &rel); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		ids = append(ids, id)
		if rel != "" {
			evictedPaths = append(evictedPaths, rel)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM archive_signed_digests WHERE id=?`, id); err != nil {
			return nil, err
		}
	}
	return evictedPaths, nil
}

// CommitArchiveSignedDigestTx inserts a signed audit digest (returning ErrConflict on duplicate ID),
// FIFO-prunes oldest rows past MaxArchiveSignedDigests returning evicted artifact paths, and runs publishTx.
func (s *Store) CommitArchiveSignedDigestTx(ctx context.Context, rec ArchiveSignedDigestRecord, publishTx func(tx *sql.Tx) error) (ArchiveSignedDigestRecord, []string, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveSignedDigestRecord{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO archive_signed_digests (`+archiveDigestColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.TenantID, rec.ProjectID, nullIfEmpty(rec.PolicyID),
		rec.FirstSeq, rec.LastSeq, rec.EntryCount,
		rec.HeadHash, rec.TipHash, rec.PrevSnapshotSHA256, rec.SnapshotSHA256,
		rec.SignerFingerprint, rec.SignatureHMACSHA256, rec.ArtifactRelPath,
		boolToInt(rec.Verified), rec.VerifiedAt, rec.SealedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ArchiveSignedDigestRecord{}, nil, ErrConflict
		}
		return ArchiveSignedDigestRecord{}, nil, err
	}
	evicted, err := pruneArchiveDigestsTx(ctx, tx)
	if err != nil {
		return ArchiveSignedDigestRecord{}, nil, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return ArchiveSignedDigestRecord{}, nil, err
	}
	return rec, evicted, nil
}

// GetArchiveSignedDigest returns a signed digest row by ID or ErrNotFound.
func (s *Store) GetArchiveSignedDigest(ctx context.Context, id string) (ArchiveSignedDigestRecord, error) {
	return getEdgeByID(ctx, s.reader, "archive_signed_digests", archiveDigestColumns, id, scanArchiveSignedDigest)
}

// ListArchiveSignedDigests lists signed audit digests optionally filtered by tenantID and projectID, newest first.
func (s *Store) ListArchiveSignedDigests(ctx context.Context, tenantID, projectID string, limit int) ([]ArchiveSignedDigestRecord, error) {
	var clauses []string
	var args []any
	if tenantID != "" {
		clauses, args = append(clauses, "tenant_id=?"), append(args, tenantID)
	}
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	return listArchiveRows(ctx, s.reader, "archive_signed_digests", archiveDigestColumns, clauses, args, "sealed_at DESC, id ASC", limit, scanArchiveSignedDigest)
}

// UpdateArchiveSignedDigestVerification updates verified and verified_at for a stored digest.
func (s *Store) UpdateArchiveSignedDigestVerification(ctx context.Context, id string, verified bool, verifiedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE archive_signed_digests SET verified=?, verified_at=? WHERE id=?`,
		boolToInt(verified), verifiedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteArchiveSignedDigest removes a signed digest row by ID and returns its artifact_rel_path.
func (s *Store) DeleteArchiveSignedDigest(ctx context.Context, id string) (string, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	var relPath string
	err = tx.QueryRowContext(ctx, `SELECT artifact_rel_path FROM archive_signed_digests WHERE id=?`, id).Scan(&relPath)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM archive_signed_digests WHERE id=?`, id); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return relPath, nil
}

func pruneArchiveReportsTx(ctx context.Context, tx *sql.Tx) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM archive_compliance_reports`).Scan(&total); err != nil {
		return err
	}
	excess := total - MaxArchiveComplianceReports
	if excess <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM archive_compliance_reports WHERE id IN (
			SELECT id FROM archive_compliance_reports ORDER BY generated_at ASC, rowid ASC, id ASC LIMIT ?
		)`, excess,
	)
	return err
}

// CommitArchiveComplianceReportTx inserts a compliance report (ignoring duplicate ID when ignoreDup is true),
// FIFO-prunes oldest rows past MaxArchiveComplianceReports, and runs publishTx only when created.
func (s *Store) CommitArchiveComplianceReportTx(ctx context.Context, rec ArchiveComplianceReportRecord, ignoreDup bool, publishTx func(tx *sql.Tx) error) (ArchiveComplianceReportRecord, bool, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.SummaryJSON = defaultIfEmpty(rec.SummaryJSON, "{}")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveComplianceReportRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO archive_compliance_reports (`+archiveReportColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.TenantID, rec.ProjectID, nullIfEmpty(rec.PolicyID),
		rec.PeriodLabel, rec.OverallStatus, rec.SummaryJSON, rec.Markdown,
		rec.RedactionsApplied, rec.ContentSHA256, rec.GeneratedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			if ignoreDup {
				existing, gerr := scanArchiveComplianceReport(tx.QueryRowContext(ctx, `SELECT `+archiveReportColumns+` FROM archive_compliance_reports WHERE id=?`, rec.ID))
				if gerr != nil {
					return ArchiveComplianceReportRecord{}, false, gerr
				}
				if existing.TenantID != rec.TenantID || existing.ProjectID != rec.ProjectID {
					return ArchiveComplianceReportRecord{}, false, ErrConflict
				}
				return existing, false, nil
			}
			return ArchiveComplianceReportRecord{}, false, ErrConflict
		}
		return ArchiveComplianceReportRecord{}, false, err
	}
	if err := pruneArchiveReportsTx(ctx, tx); err != nil {
		return ArchiveComplianceReportRecord{}, false, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return ArchiveComplianceReportRecord{}, false, err
	}
	return rec, true, nil
}

// GetArchiveComplianceReport returns a compliance report by ID or ErrNotFound.
func (s *Store) GetArchiveComplianceReport(ctx context.Context, id string) (ArchiveComplianceReportRecord, error) {
	return getEdgeByID(ctx, s.reader, "archive_compliance_reports", archiveReportColumns, id, scanArchiveComplianceReport)
}

// ListArchiveComplianceReports lists compliance reports optionally filtered by tenant, project, and overall status.
func (s *Store) ListArchiveComplianceReports(ctx context.Context, tenantID, projectID, status string, limit int) ([]ArchiveComplianceReportRecord, error) {
	var clauses []string
	var args []any
	if tenantID != "" {
		clauses, args = append(clauses, "tenant_id=?"), append(args, tenantID)
	}
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if status != "" {
		clauses, args = append(clauses, "overall_status=?"), append(args, status)
	}
	return listArchiveRows(ctx, s.reader, "archive_compliance_reports", archiveReportColumns, clauses, args, "generated_at DESC, id ASC", limit, scanArchiveComplianceReport)
}

// DeleteArchiveComplianceReport removes a compliance report by ID or returns ErrNotFound.
func (s *Store) DeleteArchiveComplianceReport(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM archive_compliance_reports WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
