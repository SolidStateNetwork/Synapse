package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// MaxBackupPolicies caps total persisted backup policies in Core SQLite.
	MaxBackupPolicies = 100
	// BackupPolicyKindCoreArchive identifies Core SQLite + scrubbed lexicon archive policies.
	BackupPolicyKindCoreArchive = "core_archive"
	// BackupPolicyKindPBSMonitor identifies read-only PBS datastore verification policies.
	BackupPolicyKindPBSMonitor = "pbs_monitor"

	sqliteFormat3Magic     = "SQLite format 3\x00"
	defaultBackupListLimit = 100
	maxBackupListLimit     = 500
	backupPolicyColumns    = `id,name,kind,enabled,interval_s,drill_interval_s,retain_count,include_lexicon,pbs_datastore,pbs_node,pbs_stale_hours,pbs_timeout_ms,last_drill_at,created_at,updated_at`
)

// ErrSnapshotTooLarge is returned when a consistent SQLite snapshot exceeds maxBytes.
var ErrSnapshotTooLarge = errors.New("store: sqlite snapshot exceeds size limit")

// BackupPolicyRecord represents a secret-free backup_policies row (ADR-031).
type BackupPolicyRecord struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Enabled        bool   `json:"enabled"`
	IntervalS      int64  `json:"interval_s"`
	DrillIntervalS int64  `json:"drill_interval_s"`
	RetainCount    int    `json:"retain_count"`
	IncludeLexicon bool   `json:"include_lexicon"`
	PBSDatastore   string `json:"pbs_datastore,omitempty"`
	PBSNode        string `json:"pbs_node,omitempty"`
	PBSStaleHours  int    `json:"pbs_stale_hours,omitempty"`
	PBSTimeoutMS   int    `json:"pbs_timeout_ms,omitempty"`
	LastDrillAt    string `json:"last_drill_at,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

func boolToSQLiteInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func clampBackupListLimit(limit int) int {
	if limit <= 0 {
		return defaultBackupListLimit
	}
	if limit > maxBackupListLimit {
		return maxBackupListLimit
	}
	return limit
}

func scanBackupPolicy(row rowScanner) (BackupPolicyRecord, error) {
	var rec BackupPolicyRecord
	var enabled, includeLexicon int
	if err := row.Scan(
		&rec.ID,
		&rec.Name,
		&rec.Kind,
		&enabled,
		&rec.IntervalS,
		&rec.DrillIntervalS,
		&rec.RetainCount,
		&includeLexicon,
		&rec.PBSDatastore,
		&rec.PBSNode,
		&rec.PBSStaleHours,
		&rec.PBSTimeoutMS,
		&rec.LastDrillAt,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return BackupPolicyRecord{}, err
	}
	rec.Enabled = enabled != 0
	rec.IncludeLexicon = includeLexicon != 0
	return rec, nil
}

// CreateBackupPolicy inserts a new backup policy while enforcing the atomic MaxBackupPolicies cap.
func (s *Store) CreateBackupPolicy(ctx context.Context, rec BackupPolicyRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM backup_policies WHERE id=?`, rec.ID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM backup_policies`).Scan(&total); err != nil {
		return err
	}
	if total >= MaxBackupPolicies {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO backup_policies (`+backupPolicyColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.Name,
		rec.Kind,
		boolToSQLiteInt(rec.Enabled),
		rec.IntervalS,
		rec.DrillIntervalS,
		rec.RetainCount,
		boolToSQLiteInt(rec.IncludeLexicon),
		rec.PBSDatastore,
		rec.PBSNode,
		rec.PBSStaleHours,
		rec.PBSTimeoutMS,
		rec.LastDrillAt,
		rec.CreatedAt,
		rec.UpdatedAt,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// GetBackupPolicy returns a single backup policy by ID.
func (s *Store) GetBackupPolicy(ctx context.Context, id string) (BackupPolicyRecord, error) {
	rec, err := scanBackupPolicy(s.reader.QueryRowContext(
		ctx,
		`SELECT `+backupPolicyColumns+` FROM backup_policies WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return BackupPolicyRecord{}, ErrNotFound
	}
	return rec, err
}

// ListBackupPolicies returns all backup policies ordered by ID ascending (non-nil empty slice when none).
func (s *Store) ListBackupPolicies(ctx context.Context) ([]BackupPolicyRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+backupPolicyColumns+` FROM backup_policies ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []BackupPolicyRecord{}
	for rows.Next() {
		rec, scanErr := scanBackupPolicy(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpdateBackupPolicy updates mutable columns of an existing backup policy (preserving created_at and last_drill_at).
func (s *Store) UpdateBackupPolicy(ctx context.Context, rec BackupPolicyRecord) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE backup_policies
		 SET name=?, kind=?, enabled=?, interval_s=?, drill_interval_s=?, retain_count=?,
		     include_lexicon=?, pbs_datastore=?, pbs_node=?, pbs_stale_hours=?, pbs_timeout_ms=?, updated_at=?
		 WHERE id=?`,
		rec.Name,
		rec.Kind,
		boolToSQLiteInt(rec.Enabled),
		rec.IntervalS,
		rec.DrillIntervalS,
		rec.RetainCount,
		boolToSQLiteInt(rec.IncludeLexicon),
		rec.PBSDatastore,
		rec.PBSNode,
		rec.PBSStaleHours,
		rec.PBSTimeoutMS,
		rec.UpdatedAt,
		rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteBackupPolicy deletes a backup policy by ID, cascading runs, verify results, and restore drills.
func (s *Store) DeleteBackupPolicy(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM backup_policies WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SnapshotSQLiteBytes creates an online consistent SQLite snapshot via VACUUM INTO
// inside a fresh 0700 temp directory, enforcing maxBytes and validating the 16-byte magic header.
func (s *Store) SnapshotSQLiteBytes(ctx context.Context, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("store: maxBytes must be positive")
	}
	tmpDir, err := os.MkdirTemp("", "synapse-sqlite-snap-*")
	if err != nil {
		return nil, fmt.Errorf("create sqlite snapshot temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod sqlite snapshot temp dir: %w", err)
	}

	snapPath := filepath.Join(tmpDir, "core-db.sqlite")
	if _, err := s.writer.ExecContext(ctx, `VACUUM INTO ?`, snapPath); err != nil {
		return nil, fmt.Errorf("vacuum sqlite snapshot: %w", err)
	}

	info, err := os.Lstat(snapPath)
	if err != nil {
		return nil, fmt.Errorf("stat sqlite snapshot: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("store: sqlite snapshot is not a regular file")
	}
	if info.Size() > maxBytes {
		return nil, ErrSnapshotTooLarge
	}

	f, err := os.Open(snapPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite snapshot: %w", err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read sqlite snapshot: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrSnapshotTooLarge
	}
	if len(data) < len(sqliteFormat3Magic) || string(data[:len(sqliteFormat3Magic)]) != sqliteFormat3Magic {
		return nil, errors.New("store: sqlite snapshot has invalid header")
	}
	return data, nil
}
