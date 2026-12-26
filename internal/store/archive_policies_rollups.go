package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	// MaxArchivePolicies caps total persisted archive retention policy rows.
	MaxArchivePolicies = 100
	// MaxArchiveRollups caps total persisted archive rollup rows (FIFO pruned).
	MaxArchiveRollups = 500
	// MaxArchiveSignedDigests caps total persisted signed audit digest rows (FIFO pruned).
	MaxArchiveSignedDigests = 200
	// MaxArchiveComplianceReports caps total persisted compliance report rows (FIFO pruned).
	MaxArchiveComplianceReports = 200
	// DefaultArchiveListLimit is the default page size for archive list queries.
	DefaultArchiveListLimit = 200
	// MaxArchiveListLimit is the maximum page size accepted by archive list queries.
	MaxArchiveListLimit = 500

	archivePolicyColumns = `id,tenant_id,project_id,node_id,name,metric_kind,window_kind,retention_days,enabled,last_pruned_at,created_at,updated_at`
	archiveRollupColumns = `id,tenant_id,project_id,node_id,policy_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at`
)

// ArchivePolicyRecord represents a secret-free row in archive_policies.
type ArchivePolicyRecord struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id"`
	ProjectID     string `json:"project_id"`
	NodeID        string `json:"node_id"`
	Name          string `json:"name"`
	MetricKind    string `json:"metric_kind"`
	WindowKind    string `json:"window_kind"`
	RetentionDays int    `json:"retention_days"`
	Enabled       bool   `json:"enabled"`
	LastPrunedAt  string `json:"last_pruned_at"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// ArchiveRollupRecord represents a secret-free row in archive_rollups.
type ArchiveRollupRecord struct {
	ID           string  `json:"id"`
	TenantID     string  `json:"tenant_id"`
	ProjectID    string  `json:"project_id"`
	NodeID       string  `json:"node_id"`
	PolicyID     string  `json:"policy_id"`
	MetricKind   string  `json:"metric_kind"`
	WindowKind   string  `json:"window_kind"`
	BucketStart  string  `json:"bucket_start"`
	BucketEnd    string  `json:"bucket_end"`
	SampleCount  int     `json:"sample_count"`
	MinValue     float64 `json:"min_value"`
	MaxValue     float64 `json:"max_value"`
	AvgValue     float64 `json:"avg_value"`
	P95Value     float64 `json:"p95_value"`
	RollupSHA256 string  `json:"rollup_sha256"`
	CreatedAt    string  `json:"created_at"`
}

// ArchivePruneResult reports row deletions and evicted snapshot artifact paths from pruning.
type ArchivePruneResult struct {
	RollupsDeleted int      `json:"rollups_deleted"`
	DigestsDeleted int      `json:"digests_deleted"`
	ReportsDeleted int      `json:"reports_deleted"`
	PrunedPaths    []string `json:"pruned_paths"`
}

func clampArchiveListLimit(limit int) int {
	if limit <= 0 {
		return DefaultArchiveListLimit
	}
	if limit > MaxArchiveListLimit {
		return MaxArchiveListLimit
	}
	return limit
}

func scanArchivePolicy(row rowScanner) (ArchivePolicyRecord, error) {
	var rec ArchivePolicyRecord
	var enabled int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.Name,
		&rec.MetricKind, &rec.WindowKind, &rec.RetentionDays, &enabled,
		&rec.LastPrunedAt, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return ArchivePolicyRecord{}, err
	}
	rec.Enabled = enabled != 0
	return rec, nil
}

func scanArchiveRollup(row rowScanner) (ArchiveRollupRecord, error) {
	var rec ArchiveRollupRecord
	var policyID sql.NullString
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &policyID,
		&rec.MetricKind, &rec.WindowKind, &rec.BucketStart, &rec.BucketEnd,
		&rec.SampleCount, &rec.MinValue, &rec.MaxValue, &rec.AvgValue, &rec.P95Value,
		&rec.RollupSHA256, &rec.CreatedAt,
	); err != nil {
		return ArchiveRollupRecord{}, err
	}
	if policyID.Valid {
		rec.PolicyID = policyID.String
	}
	return rec, nil
}

func listArchiveRows[T any](ctx context.Context, db *sql.DB, table, cols string, clauses []string, args []any, orderBy string, limit int, scan func(rowScanner) (T, error)) ([]T, error) {
	query := `SELECT ` + cols + ` FROM ` + table
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY ` + orderBy + ` LIMIT ?`
	rows, err := db.QueryContext(ctx, query, append(args, clampArchiveListLimit(limit))...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		rec, scanErr := scan(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// CreateArchivePolicy inserts a retention policy while enforcing MaxArchivePolicies.
func (s *Store) CreateArchivePolicy(ctx context.Context, rec ArchivePolicyRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM archive_policies WHERE id=?`, rec.ID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	if err := checkEdgeCapacity(ctx, tx, "archive_policies", MaxArchivePolicies); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO archive_policies (`+archivePolicyColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, defaultIfEmpty(rec.TenantID, "default"), rec.ProjectID,
		defaultIfEmpty(rec.NodeID, "local-node"), rec.Name, rec.MetricKind, rec.WindowKind,
		rec.RetentionDays, boolToInt(rec.Enabled), rec.LastPrunedAt, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// GetArchivePolicy returns an archive retention policy by ID or ErrNotFound.
func (s *Store) GetArchivePolicy(ctx context.Context, id string) (ArchivePolicyRecord, error) {
	return getEdgeByID(ctx, s.reader, "archive_policies", archivePolicyColumns, id, scanArchivePolicy)
}

// UpdateArchivePolicy updates mutable fields while preserving id, tenant_id, project_id, created_at, and last_pruned_at.
func (s *Store) UpdateArchivePolicy(ctx context.Context, rec ArchivePolicyRecord) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE archive_policies
		 SET node_id=?, name=?, metric_kind=?, window_kind=?, retention_days=?, enabled=?, updated_at=?
		 WHERE id=?`,
		defaultIfEmpty(rec.NodeID, "local-node"), rec.Name, rec.MetricKind, rec.WindowKind,
		rec.RetentionDays, boolToInt(rec.Enabled), rec.UpdatedAt, rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateArchivePolicyPrunedAt updates last_pruned_at and updated_at for a policy.
func (s *Store) UpdateArchivePolicyPrunedAt(ctx context.Context, id, prunedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE archive_policies SET last_pruned_at=?, updated_at=? WHERE id=?`,
		prunedAt, prunedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

func scanArtifactPaths(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, rows.Err()
}

// DeleteArchivePolicy deletes a policy (cascading dependent rows) and returns artifact_rel_paths
// of cascaded signed digests so the caller can unlink them from disk.
func (s *Store) DeleteArchivePolicy(ctx context.Context, id string) ([]string, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT artifact_rel_path FROM archive_signed_digests WHERE policy_id=? AND artifact_rel_path != ''`, id)
	if err != nil {
		return nil, err
	}
	paths, err := scanArtifactPaths(rows)
	if err != nil {
		return nil, err
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM archive_policies WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if err := requireAffected(res); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return paths, nil
}

// ListArchivePolicies lists archive policies optionally filtered by tenantID and projectID.
func (s *Store) ListArchivePolicies(ctx context.Context, tenantID, projectID string, limit int) ([]ArchivePolicyRecord, error) {
	var clauses []string
	var args []any
	if tenantID != "" {
		clauses, args = append(clauses, "tenant_id=?"), append(args, tenantID)
	}
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	return listArchiveRows(ctx, s.reader, "archive_policies", archivePolicyColumns, clauses, args, "id ASC", limit, scanArchivePolicy)
}

func pruneArchiveRollupsTx(ctx context.Context, tx *sql.Tx) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM archive_rollups`).Scan(&total); err != nil {
		return err
	}
	excess := total - MaxArchiveRollups
	if excess <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM archive_rollups WHERE id IN (
			SELECT id FROM archive_rollups ORDER BY created_at ASC, rowid ASC, id ASC LIMIT ?
		)`, excess,
	)
	return err
}

// CommitArchiveRollupTx upserts a rollup by unique tuple (tenant, project, node, metric, window, bucket_start),
// FIFO-prunes oldest rows past MaxArchiveRollups, and runs publishTx atomically before commit.
func (s *Store) CommitArchiveRollupTx(ctx context.Context, rec ArchiveRollupRecord, publishTx func(tx *sql.Tx) error) (ArchiveRollupRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.NodeID = defaultIfEmpty(rec.NodeID, "local-node")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveRollupRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID string
	var existingPolicyID sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT id, policy_id FROM archive_rollups WHERE tenant_id=? AND project_id=? AND node_id=? AND metric_kind=? AND window_kind=? AND bucket_start=?`,
		rec.TenantID, rec.ProjectID, rec.NodeID, rec.MetricKind, rec.WindowKind, rec.BucketStart,
	).Scan(&existingID, &existingPolicyID)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO archive_rollups (`+archiveRollupColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, nullIfEmpty(rec.PolicyID),
			rec.MetricKind, rec.WindowKind, rec.BucketStart, rec.BucketEnd, rec.SampleCount,
			rec.MinValue, rec.MaxValue, rec.AvgValue, rec.P95Value, rec.RollupSHA256, rec.CreatedAt,
		)
	} else if err == nil {
		rec.ID = existingID
		if rec.PolicyID == "" && existingPolicyID.Valid {
			rec.PolicyID = existingPolicyID.String
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE archive_rollups
			 SET policy_id = CASE WHEN ? = '' THEN policy_id ELSE ? END,
			     bucket_end=?, sample_count=?, min_value=?, max_value=?, avg_value=?, p95_value=?, rollup_sha256=?, created_at=?
			 WHERE id=?`,
			rec.PolicyID, rec.PolicyID, rec.BucketEnd, rec.SampleCount,
			rec.MinValue, rec.MaxValue, rec.AvgValue, rec.P95Value, rec.RollupSHA256, rec.CreatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ArchiveRollupRecord{}, ErrConflict
		}
		return ArchiveRollupRecord{}, err
	}
	if err := pruneArchiveRollupsTx(ctx, tx); err != nil {
		return ArchiveRollupRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return ArchiveRollupRecord{}, err
	}
	return rec, nil
}

// GetArchiveRollup returns an archive rollup by ID or ErrNotFound.
func (s *Store) GetArchiveRollup(ctx context.Context, id string) (ArchiveRollupRecord, error) {
	return getEdgeByID(ctx, s.reader, "archive_rollups", archiveRollupColumns, id, scanArchiveRollup)
}

// ListArchiveRollups lists archive rollups matching optional filters, newest bucket_start first.
func (s *Store) ListArchiveRollups(ctx context.Context, tenantID, projectID, nodeID, metricKind, windowKind string, limit int) ([]ArchiveRollupRecord, error) {
	var clauses []string
	var args []any
	if tenantID != "" {
		clauses, args = append(clauses, "tenant_id=?"), append(args, tenantID)
	}
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	if metricKind != "" {
		clauses, args = append(clauses, "metric_kind=?"), append(args, metricKind)
	}
	if windowKind != "" {
		clauses, args = append(clauses, "window_kind=?"), append(args, windowKind)
	}
	return listArchiveRows(ctx, s.reader, "archive_rollups", archiveRollupColumns, clauses, args, "bucket_start DESC, id ASC", limit, scanArchiveRollup)
}

// DeleteArchiveRollup deletes an archive rollup by ID or returns ErrNotFound.
func (s *Store) DeleteArchiveRollup(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM archive_rollups WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// PruneArchivePolicyExpired atomically deletes expired rollups, signed digests, and compliance reports
// associated with policyID (or unowned rows matching its scope) using the locked policy's retention_days
// relative to now, updates last_pruned_at, and returns deleted counts and artifact paths.
func (s *Store) PruneArchivePolicyExpired(ctx context.Context, policyID string, now time.Time) (ArchivePruneResult, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ArchivePruneResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	pol, err := scanArchivePolicy(tx.QueryRowContext(ctx, `SELECT `+archivePolicyColumns+` FROM archive_policies WHERE id=?`, policyID))
	if errors.Is(err, sql.ErrNoRows) {
		return ArchivePruneResult{}, ErrNotFound
	}
	if err != nil {
		return ArchivePruneResult{}, err
	}
	nowUTC := now.UTC()
	cutoff := nowUTC.Add(-time.Duration(pol.RetentionDays) * 24 * time.Hour).Format(time.RFC3339)
	prunedAt := nowUTC.Format(time.RFC3339)

	var out ArchivePruneResult
	rRes, err := tx.ExecContext(ctx,
		`DELETE FROM archive_rollups
		 WHERE (policy_id=? OR (policy_id IS NULL AND tenant_id=? AND project_id=? AND node_id=? AND metric_kind=? AND window_kind=?))
		   AND bucket_end < ?`,
		pol.ID, pol.TenantID, pol.ProjectID, pol.NodeID, pol.MetricKind, pol.WindowKind, cutoff,
	)
	if err != nil {
		return ArchivePruneResult{}, err
	}
	if n, nErr := rRes.RowsAffected(); nErr == nil {
		out.RollupsDeleted = int(n)
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT artifact_rel_path FROM archive_signed_digests
		 WHERE (policy_id=? OR (policy_id IS NULL AND tenant_id=? AND project_id=?)) AND sealed_at < ? AND artifact_rel_path != ''`,
		pol.ID, pol.TenantID, pol.ProjectID, cutoff,
	)
	if err != nil {
		return ArchivePruneResult{}, err
	}
	out.PrunedPaths, err = scanArtifactPaths(rows)
	if err != nil {
		return ArchivePruneResult{}, err
	}

	dRes, err := tx.ExecContext(ctx,
		`DELETE FROM archive_signed_digests
		 WHERE (policy_id=? OR (policy_id IS NULL AND tenant_id=? AND project_id=?)) AND sealed_at < ?`,
		pol.ID, pol.TenantID, pol.ProjectID, cutoff,
	)
	if err != nil {
		return ArchivePruneResult{}, err
	}
	if n, nErr := dRes.RowsAffected(); nErr == nil {
		out.DigestsDeleted = int(n)
	}

	rpRes, err := tx.ExecContext(ctx,
		`DELETE FROM archive_compliance_reports
		 WHERE (policy_id=? OR (policy_id IS NULL AND tenant_id=? AND project_id=?)) AND generated_at < ?`,
		pol.ID, pol.TenantID, pol.ProjectID, cutoff,
	)
	if err != nil {
		return ArchivePruneResult{}, err
	}
	if n, nErr := rpRes.RowsAffected(); nErr == nil {
		out.ReportsDeleted = int(n)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE archive_policies SET last_pruned_at=?, updated_at=? WHERE id=?`, prunedAt, prunedAt, pol.ID); err != nil {
		return ArchivePruneResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ArchivePruneResult{}, err
	}
	return out, nil
}
