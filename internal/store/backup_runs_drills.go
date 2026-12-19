package store

import (
	"context"
	"database/sql"
	"errors"
)

const (
	backupRunColumns    = `id,policy_id,status,artifact_rel_path,ciphertext_sha256,plaintext_bytes,ciphertext_bytes,entry_count,error_class,started_at,completed_at,last_drill_at,pruned_at`
	backupVerifyColumns = `id,policy_id,healthy,datastore,snapshot_count,latest_backup_at,stale,unverified_count,failed_verify_count,error_class,checked_at`
	backupDrillColumns  = `id,policy_id,run_id,verified,entry_count,sqlite_header_ok,duration_ms,error_class,checked_at`
)

// BackupRunRecord represents a persisted backup_runs row (ADR-031).
type BackupRunRecord struct {
	ID               string `json:"id"`
	PolicyID         string `json:"policy_id"`
	Status           string `json:"status"`
	ArtifactRelPath  string `json:"artifact_rel_path,omitempty"`
	CiphertextSHA256 string `json:"ciphertext_sha256,omitempty"`
	PlaintextBytes   int64  `json:"plaintext_bytes"`
	CiphertextBytes  int64  `json:"ciphertext_bytes"`
	EntryCount       int    `json:"entry_count"`
	ErrorClass       string `json:"error_class,omitempty"`
	StartedAt        string `json:"started_at"`
	CompletedAt      string `json:"completed_at,omitempty"`
	LastDrillAt      string `json:"last_drill_at,omitempty"`
	PrunedAt         string `json:"pruned_at,omitempty"`
}

// BackupRunCompletion captures terminal outcome fields when finalizing a running backup.
type BackupRunCompletion struct {
	Status           string
	ArtifactRelPath  string
	CiphertextSHA256 string
	PlaintextBytes   int64
	CiphertextBytes  int64
	EntryCount       int
	ErrorClass       string
	CompletedAt      string
}

// BackupVerifyResultRecord represents a persisted backup_verify_results row (ADR-031).
type BackupVerifyResultRecord struct {
	ID                int64  `json:"id"`
	PolicyID          string `json:"policy_id"`
	Healthy           bool   `json:"healthy"`
	Datastore         string `json:"datastore"`
	SnapshotCount     int    `json:"snapshot_count"`
	LatestBackupAt    string `json:"latest_backup_at,omitempty"`
	Stale             bool   `json:"stale"`
	UnverifiedCount   int    `json:"unverified_count"`
	FailedVerifyCount int    `json:"failed_verify_count"`
	ErrorClass        string `json:"error_class,omitempty"`
	CheckedAt         string `json:"checked_at"`
}

// BackupRestoreDrillRecord represents a persisted backup_restore_drills row (ADR-031).
type BackupRestoreDrillRecord struct {
	ID             int64  `json:"id"`
	PolicyID       string `json:"policy_id"`
	RunID          string `json:"run_id"`
	Verified       bool   `json:"verified"`
	EntryCount     int    `json:"entry_count"`
	SQLiteHeaderOK bool   `json:"sqlite_header_ok"`
	DurationMS     int64  `json:"duration_ms"`
	ErrorClass     string `json:"error_class,omitempty"`
	CheckedAt      string `json:"checked_at"`
}

func scanBackupRun(row rowScanner) (BackupRunRecord, error) {
	var rec BackupRunRecord
	if err := row.Scan(
		&rec.ID,
		&rec.PolicyID,
		&rec.Status,
		&rec.ArtifactRelPath,
		&rec.CiphertextSHA256,
		&rec.PlaintextBytes,
		&rec.CiphertextBytes,
		&rec.EntryCount,
		&rec.ErrorClass,
		&rec.StartedAt,
		&rec.CompletedAt,
		&rec.LastDrillAt,
		&rec.PrunedAt,
	); err != nil {
		return BackupRunRecord{}, err
	}
	return rec, nil
}

func scanBackupVerifyResult(row rowScanner) (BackupVerifyResultRecord, error) {
	var rec BackupVerifyResultRecord
	var healthy, stale int
	if err := row.Scan(
		&rec.ID,
		&rec.PolicyID,
		&healthy,
		&rec.Datastore,
		&rec.SnapshotCount,
		&rec.LatestBackupAt,
		&stale,
		&rec.UnverifiedCount,
		&rec.FailedVerifyCount,
		&rec.ErrorClass,
		&rec.CheckedAt,
	); err != nil {
		return BackupVerifyResultRecord{}, err
	}
	rec.Healthy = healthy != 0
	rec.Stale = stale != 0
	return rec, nil
}

func scanBackupRestoreDrill(row rowScanner) (BackupRestoreDrillRecord, error) {
	var rec BackupRestoreDrillRecord
	var verified, sqliteOK int
	if err := row.Scan(
		&rec.ID,
		&rec.PolicyID,
		&rec.RunID,
		&verified,
		&rec.EntryCount,
		&sqliteOK,
		&rec.DurationMS,
		&rec.ErrorClass,
		&rec.CheckedAt,
	); err != nil {
		return BackupRestoreDrillRecord{}, err
	}
	rec.Verified = verified != 0
	rec.SQLiteHeaderOK = sqliteOK != 0
	return rec, nil
}

// InsertBackupRun records a new backup run row.
func (s *Store) InsertBackupRun(ctx context.Context, rec BackupRunRecord) error {
	_, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO backup_runs (`+backupRunColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.PolicyID,
		rec.Status,
		rec.ArtifactRelPath,
		rec.CiphertextSHA256,
		rec.PlaintextBytes,
		rec.CiphertextBytes,
		rec.EntryCount,
		rec.ErrorClass,
		rec.StartedAt,
		rec.CompletedAt,
		rec.LastDrillAt,
		rec.PrunedAt,
	)
	if isSQLiteUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// CompleteBackupRun finalizes a backup run row with its terminal status and metrics.
func (s *Store) CompleteBackupRun(ctx context.Context, id string, done BackupRunCompletion) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE backup_runs
		 SET status=?, artifact_rel_path=?, ciphertext_sha256=?, plaintext_bytes=?,
		     ciphertext_bytes=?, entry_count=?, error_class=?, completed_at=?
		 WHERE id=?`,
		done.Status,
		done.ArtifactRelPath,
		done.CiphertextSHA256,
		done.PlaintextBytes,
		done.CiphertextBytes,
		done.EntryCount,
		done.ErrorClass,
		done.CompletedAt,
		id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// GetBackupRun returns a single backup run by ID.
func (s *Store) GetBackupRun(ctx context.Context, id string) (BackupRunRecord, error) {
	rec, err := scanBackupRun(s.reader.QueryRowContext(
		ctx,
		`SELECT `+backupRunColumns+` FROM backup_runs WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return BackupRunRecord{}, ErrNotFound
	}
	return rec, err
}

// ListBackupRuns returns backup runs ordered newest first, optionally filtered by policyID (limit 1..500).
func (s *Store) ListBackupRuns(ctx context.Context, policyID string, limit int) ([]BackupRunRecord, error) {
	lim := clampBackupListLimit(limit)
	var rows *sql.Rows
	var err error
	if policyID != "" {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupRunColumns+` FROM backup_runs WHERE policy_id=? ORDER BY started_at DESC, id DESC LIMIT ?`,
			policyID,
			lim,
		)
	} else {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupRunColumns+` FROM backup_runs ORDER BY started_at DESC, id DESC LIMIT ?`,
			lim,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []BackupRunRecord{}
	for rows.Next() {
		rec, scanErr := scanBackupRun(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListActiveBackupRunsForSchedule lists unpruned runs (pruned_at = ”) so pruned runs are never re-emitted.
func (s *Store) ListActiveBackupRunsForSchedule(ctx context.Context, limit int) ([]BackupRunRecord, error) {
	lim := maxBackupListLimit
	if limit > 0 && limit < maxBackupListLimit {
		lim = limit
	}
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+backupRunColumns+` FROM backup_runs
		 WHERE pruned_at = ''
		 ORDER BY CASE WHEN status = 'running' THEN 0 ELSE 1 END ASC, completed_at DESC, started_at DESC, id DESC
		 LIMIT ?`,
		lim,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []BackupRunRecord{}
	for rows.Next() {
		rec, scanErr := scanBackupRun(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// MarkBackupRunPruned records the UTC pruning timestamp on a backup run row.
func (s *Store) MarkBackupRunPruned(ctx context.Context, id, prunedAt string) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE backup_runs SET pruned_at=? WHERE id=?`, prunedAt, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// InsertBackupVerifyResult stores a sanitized PBS verification result and returns it with its ID.
func (s *Store) InsertBackupVerifyResult(ctx context.Context, rec BackupVerifyResultRecord) (BackupVerifyResultRecord, error) {
	res, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO backup_verify_results (policy_id,healthy,datastore,snapshot_count,latest_backup_at,stale,unverified_count,failed_verify_count,error_class,checked_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		rec.PolicyID,
		boolToSQLiteInt(rec.Healthy),
		rec.Datastore,
		rec.SnapshotCount,
		rec.LatestBackupAt,
		boolToSQLiteInt(rec.Stale),
		rec.UnverifiedCount,
		rec.FailedVerifyCount,
		rec.ErrorClass,
		rec.CheckedAt,
	)
	if err != nil {
		return BackupVerifyResultRecord{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return BackupVerifyResultRecord{}, err
	}
	rec.ID = id
	return rec, nil
}

// ListBackupVerifyResults returns PBS verification results newest first, optionally filtered by policyID.
func (s *Store) ListBackupVerifyResults(ctx context.Context, policyID string, limit int) ([]BackupVerifyResultRecord, error) {
	lim := clampBackupListLimit(limit)
	var rows *sql.Rows
	var err error
	if policyID != "" {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupVerifyColumns+` FROM backup_verify_results WHERE policy_id=? ORDER BY checked_at DESC, id DESC LIMIT ?`,
			policyID,
			lim,
		)
	} else {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupVerifyColumns+` FROM backup_verify_results ORDER BY checked_at DESC, id DESC LIMIT ?`,
			lim,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []BackupVerifyResultRecord{}
	for rows.Next() {
		rec, scanErr := scanBackupVerifyResult(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// InsertBackupRestoreDrill stores a restore drill result and returns it with its generated ID.
func (s *Store) InsertBackupRestoreDrill(ctx context.Context, rec BackupRestoreDrillRecord) (BackupRestoreDrillRecord, error) {
	res, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO backup_restore_drills (policy_id,run_id,verified,entry_count,sqlite_header_ok,duration_ms,error_class,checked_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		rec.PolicyID,
		rec.RunID,
		boolToSQLiteInt(rec.Verified),
		rec.EntryCount,
		boolToSQLiteInt(rec.SQLiteHeaderOK),
		rec.DurationMS,
		rec.ErrorClass,
		rec.CheckedAt,
	)
	if err != nil {
		return BackupRestoreDrillRecord{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return BackupRestoreDrillRecord{}, err
	}
	rec.ID = id
	return rec, nil
}

// ListBackupRestoreDrills returns restore drills newest first, optionally filtered by policyID and/or runID.
func (s *Store) ListBackupRestoreDrills(ctx context.Context, policyID, runID string, limit int) ([]BackupRestoreDrillRecord, error) {
	lim := clampBackupListLimit(limit)
	var rows *sql.Rows
	var err error
	switch {
	case policyID != "" && runID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupDrillColumns+` FROM backup_restore_drills WHERE policy_id=? AND run_id=? ORDER BY checked_at DESC, id DESC LIMIT ?`,
			policyID,
			runID,
			lim,
		)
	case policyID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupDrillColumns+` FROM backup_restore_drills WHERE policy_id=? ORDER BY checked_at DESC, id DESC LIMIT ?`,
			policyID,
			lim,
		)
	case runID != "":
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupDrillColumns+` FROM backup_restore_drills WHERE run_id=? ORDER BY checked_at DESC, id DESC LIMIT ?`,
			runID,
			lim,
		)
	default:
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+backupDrillColumns+` FROM backup_restore_drills ORDER BY checked_at DESC, id DESC LIMIT ?`,
			lim,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []BackupRestoreDrillRecord{}
	for rows.Next() {
		rec, scanErr := scanBackupRestoreDrill(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpdateBackupDrillTimestamp atomically updates last_drill_at on both backup_runs and backup_policies.
func (s *Store) UpdateBackupDrillTimestamp(ctx context.Context, policyID, runID, drilledAt string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `UPDATE backup_runs SET last_drill_at=? WHERE id=? AND policy_id=?`, drilledAt, runID, policyID)
	if err != nil {
		return err
	}
	if err := requireAffected(res); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `UPDATE backup_policies SET last_drill_at=? WHERE id=?`, drilledAt, policyID)
	if err != nil {
		return err
	}
	if err := requireAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}
