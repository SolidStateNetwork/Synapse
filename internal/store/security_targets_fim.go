package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxSecurityLAPITargets caps total persisted CrowdSec LAPI target rows.
	MaxSecurityLAPITargets = 50
	// MaxSecurityFIMBaselines caps total persisted FIM baseline rows.
	MaxSecurityFIMBaselines = 200
	// MaxSecurityBlocklistEntries caps total persisted blocklist entry rows.
	MaxSecurityBlocklistEntries = 500
	// MaxSecurityFindings caps total persisted security finding rows (FIFO pruned).
	MaxSecurityFindings = 500
	// MaxSecurityAuditScores caps total persisted security audit score rows.
	MaxSecurityAuditScores = 200
	// DefaultSecurityListLimit is the default page size for security list queries.
	DefaultSecurityListLimit = 200
	// MaxSecurityListLimit is the maximum page size accepted by security list queries.
	MaxSecurityListLimit = 500

	securityLAPIColumns    = `id,tenant_id,name,node_id,endpoint_mode,auth_scheme,enabled,last_reachable,last_error_class,last_summary_json,last_checked_at,created_at,updated_at`
	securityFIMColumns     = `id,tenant_id,project_id,node_id,name,files_json,baseline_sha256,last_status,last_modified_count,last_added_count,last_removed_count,last_evaluated_at,created_at,updated_at`
	securityFindingColumns = `id,tenant_id,project_id,node_id,category,baseline_id,lapi_target_id,code,severity,status,summary,event_count,source,first_seen_at,last_seen_at,resolved_at`
)

// SecurityLAPITargetRecord represents a secret-free row in security_lapi_targets.
type SecurityLAPITargetRecord struct {
	ID              string `json:"id"`
	TenantID        string `json:"tenant_id"`
	Name            string `json:"name"`
	NodeID          string `json:"node_id"`
	EndpointMode    string `json:"endpoint_mode"`
	AuthScheme      string `json:"auth_scheme"`
	Enabled         bool   `json:"enabled"`
	LastReachable   bool   `json:"last_reachable"`
	LastErrorClass  string `json:"last_error_class"`
	LastSummaryJSON string `json:"last_summary_json"`
	LastCheckedAt   string `json:"last_checked_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// SecurityFIMBaselineRecord represents a secret-free row in security_fim_baselines.
type SecurityFIMBaselineRecord struct {
	ID                string `json:"id"`
	TenantID          string `json:"tenant_id"`
	ProjectID         string `json:"project_id"`
	NodeID            string `json:"node_id"`
	Name              string `json:"name"`
	FilesJSON         string `json:"files_json"`
	BaselineSHA256    string `json:"baseline_sha256"`
	LastStatus        string `json:"last_status"`
	LastModifiedCount int    `json:"last_modified_count"`
	LastAddedCount    int    `json:"last_added_count"`
	LastRemovedCount  int    `json:"last_removed_count"`
	LastEvaluatedAt   string `json:"last_evaluated_at"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

// SecurityFindingRecord represents a secret-free row in security_findings.
type SecurityFindingRecord struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenant_id"`
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	Category     string `json:"category"`
	BaselineID   string `json:"baseline_id"`
	LAPITargetID string `json:"lapi_target_id"`
	Code         string `json:"code"`
	Severity     string `json:"severity"`
	Status       string `json:"status"`
	Summary      string `json:"summary"`
	EventCount   int    `json:"event_count"`
	Source       string `json:"source"`
	FirstSeenAt  string `json:"first_seen_at"`
	LastSeenAt   string `json:"last_seen_at"`
	ResolvedAt   string `json:"resolved_at"`
}

func clampSecurityListLimit(limit int) int {
	if limit <= 0 {
		return DefaultSecurityListLimit
	}
	if limit > MaxSecurityListLimit {
		return MaxSecurityListLimit
	}
	return limit
}

func nullIfEmpty(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func scanSecurityLAPITarget(row rowScanner) (SecurityLAPITargetRecord, error) {
	var rec SecurityLAPITargetRecord
	var enabled, reachable int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.Name, &rec.NodeID, &rec.EndpointMode, &rec.AuthScheme,
		&enabled, &reachable, &rec.LastErrorClass, &rec.LastSummaryJSON,
		&rec.LastCheckedAt, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return SecurityLAPITargetRecord{}, err
	}
	rec.Enabled, rec.LastReachable = enabled != 0, reachable != 0
	return rec, nil
}

func scanSecurityFIMBaseline(row rowScanner) (SecurityFIMBaselineRecord, error) {
	var rec SecurityFIMBaselineRecord
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.Name,
		&rec.FilesJSON, &rec.BaselineSHA256, &rec.LastStatus,
		&rec.LastModifiedCount, &rec.LastAddedCount, &rec.LastRemovedCount,
		&rec.LastEvaluatedAt, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return SecurityFIMBaselineRecord{}, err
	}
	return rec, nil
}

func scanSecurityFinding(row rowScanner) (SecurityFindingRecord, error) {
	var rec SecurityFindingRecord
	var baselineID, lapiTargetID sql.NullString
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.Category,
		&baselineID, &lapiTargetID, &rec.Code, &rec.Severity, &rec.Status,
		&rec.Summary, &rec.EventCount, &rec.Source,
		&rec.FirstSeenAt, &rec.LastSeenAt, &rec.ResolvedAt,
	); err != nil {
		return SecurityFindingRecord{}, err
	}
	if baselineID.Valid {
		rec.BaselineID = baselineID.String
	}
	if lapiTargetID.Valid {
		rec.LAPITargetID = lapiTargetID.String
	}
	return rec, nil
}

func listSecurityRows[T any](ctx context.Context, db *sql.DB, table, cols string, clauses []string, args []any, orderBy string, limit int, scan func(rowScanner) (T, error)) ([]T, error) {
	query := `SELECT ` + cols + ` FROM ` + table
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY ` + orderBy + ` LIMIT ?`
	rows, err := db.QueryContext(ctx, query, append(args, clampSecurityListLimit(limit))...)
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

// CreateSecurityLAPITarget inserts a CrowdSec LAPI target while enforcing MaxSecurityLAPITargets.
func (s *Store) CreateSecurityLAPITarget(ctx context.Context, rec SecurityLAPITargetRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM security_lapi_targets WHERE id=?`, rec.ID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	if err := checkEdgeCapacity(ctx, tx, "security_lapi_targets", MaxSecurityLAPITargets); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO security_lapi_targets (`+securityLAPIColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, defaultIfEmpty(rec.TenantID, "default"), rec.Name,
		defaultIfEmpty(rec.NodeID, "local-node"), defaultIfEmpty(rec.EndpointMode, "both"),
		defaultIfEmpty(rec.AuthScheme, "api_key"), boolToInt(rec.Enabled),
		boolToInt(rec.LastReachable), rec.LastErrorClass,
		defaultIfEmpty(rec.LastSummaryJSON, "{}"), rec.LastCheckedAt, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// GetSecurityLAPITarget returns a CrowdSec LAPI target by ID or ErrNotFound.
func (s *Store) GetSecurityLAPITarget(ctx context.Context, id string) (SecurityLAPITargetRecord, error) {
	return getEdgeByID(ctx, s.reader, "security_lapi_targets", securityLAPIColumns, id, scanSecurityLAPITarget)
}

// UpdateSecurityLAPITarget updates mutable configuration fields while preserving probe state.
func (s *Store) UpdateSecurityLAPITarget(ctx context.Context, rec SecurityLAPITargetRecord) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE security_lapi_targets
		 SET tenant_id=?, name=?, node_id=?, endpoint_mode=?, auth_scheme=?, enabled=?, updated_at=?
		 WHERE id=?`,
		defaultIfEmpty(rec.TenantID, "default"), rec.Name,
		defaultIfEmpty(rec.NodeID, "local-node"), defaultIfEmpty(rec.EndpointMode, "both"),
		defaultIfEmpty(rec.AuthScheme, "api_key"), boolToInt(rec.Enabled), rec.UpdatedAt, rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateSecurityLAPIProbeResult updates reachability and sanitized summary metadata from a probe.
func (s *Store) UpdateSecurityLAPIProbeResult(ctx context.Context, id string, reachable bool, errorClass, summaryJSON, checkedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE security_lapi_targets
		 SET last_reachable=?, last_error_class=?, last_summary_json=?, last_checked_at=?, updated_at=?
		 WHERE id=?`,
		boolToInt(reachable), errorClass, defaultIfEmpty(summaryJSON, "{}"), checkedAt, checkedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateSecurityLAPIProbeAndFindingTx atomically updates a LAPI target probe result and
// opens or resolves its linked finding (avoiding split-brain across concurrent updates/deletes).
func (s *Store) UpdateSecurityLAPIProbeAndFindingTx(ctx context.Context, id string, reachable bool, errorClass, summaryJSON, checkedAt string, finding *SecurityFindingRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE security_lapi_targets
		 SET last_reachable=?, last_error_class=?, last_summary_json=?, last_checked_at=?, updated_at=?
		 WHERE id=?`,
		boolToInt(reachable), errorClass, defaultIfEmpty(summaryJSON, "{}"), checkedAt, checkedAt, id,
	)
	if err != nil {
		return err
	}
	if err := requireAffected(res); err != nil {
		return err
	}
	if finding != nil {
		if reachable {
			if _, err := tx.ExecContext(ctx, `UPDATE security_findings SET status='resolved', resolved_at=? WHERE id=?`, checkedAt, finding.ID); err != nil {
				return err
			}
		} else {
			if _, err := upsertSecurityFindingInTx(ctx, tx, *finding); err != nil {
				return err
			}
			if err := pruneSecurityFindingsTx(ctx, tx); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// DeleteSecurityLAPITarget removes a CrowdSec LAPI target by ID (cascading linked findings).
func (s *Store) DeleteSecurityLAPITarget(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM security_lapi_targets WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListSecurityLAPITargets lists CrowdSec LAPI targets optionally filtered by nodeID.
func (s *Store) ListSecurityLAPITargets(ctx context.Context, nodeID string, limit int) ([]SecurityLAPITargetRecord, error) {
	var clauses []string
	var args []any
	if nodeID != "" {
		clauses, args = []string{"node_id=?"}, []any{nodeID}
	}
	return listSecurityRows(ctx, s.reader, "security_lapi_targets", securityLAPIColumns, clauses, args, "id ASC", limit, scanSecurityLAPITarget)
}

// UpsertSecurityFIMBaseline inserts or updates a FIM baseline while enforcing MaxSecurityFIMBaselines
// on new rows and preserving created_at and prior evaluation fields on updates.
func (s *Store) UpsertSecurityFIMBaseline(ctx context.Context, rec SecurityFIMBaselineRecord) (SecurityFIMBaselineRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.NodeID = defaultIfEmpty(rec.NodeID, "local-node")
	rec.FilesJSON = defaultIfEmpty(rec.FilesJSON, "[]")
	rec.LastStatus = defaultIfEmpty(rec.LastStatus, "clean")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return SecurityFIMBaselineRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreatedAt, existingStatus, existingEvalAt string
	var existingMod, existingAdd, existingRem int
	err = tx.QueryRowContext(
		ctx,
		`SELECT created_at, last_status, last_modified_count, last_added_count, last_removed_count, last_evaluated_at
		 FROM security_fim_baselines WHERE id=?`,
		rec.ID,
	).Scan(&existingCreatedAt, &existingStatus, &existingMod, &existingAdd, &existingRem, &existingEvalAt)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "security_fim_baselines", MaxSecurityFIMBaselines); err != nil {
			return SecurityFIMBaselineRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO security_fim_baselines (`+securityFIMColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, rec.Name, rec.FilesJSON, rec.BaselineSHA256,
			rec.LastStatus, rec.LastModifiedCount, rec.LastAddedCount, rec.LastRemovedCount,
			rec.LastEvaluatedAt, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreatedAt
		if rec.LastEvaluatedAt == "" {
			rec.LastStatus = existingStatus
			rec.LastModifiedCount = existingMod
			rec.LastAddedCount = existingAdd
			rec.LastRemovedCount = existingRem
			rec.LastEvaluatedAt = existingEvalAt
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE security_fim_baselines
			 SET tenant_id=?, project_id=?, node_id=?, name=?, files_json=?, baseline_sha256=?,
			     last_status=?, last_modified_count=?, last_added_count=?, last_removed_count=?,
			     last_evaluated_at=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.NodeID, rec.Name, rec.FilesJSON, rec.BaselineSHA256,
			rec.LastStatus, rec.LastModifiedCount, rec.LastAddedCount, rec.LastRemovedCount,
			rec.LastEvaluatedAt, rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		return SecurityFIMBaselineRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return SecurityFIMBaselineRecord{}, err
	}
	return rec, nil
}

// UpdateSecurityFIMEvaluation persists deterministic drift evaluation counters for a baseline.
func (s *Store) UpdateSecurityFIMEvaluation(ctx context.Context, id, status string, modified, added, removed int, evaluatedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE security_fim_baselines
		 SET last_status=?, last_modified_count=?, last_added_count=?, last_removed_count=?,
		     last_evaluated_at=?, updated_at=?
		 WHERE id=?`,
		status, modified, added, removed, evaluatedAt, evaluatedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateSecurityFIMEvaluationAndFindingsTx atomically updates a FIM baseline evaluation and
// opens or resolves its linked drift finding.
func (s *Store) UpdateSecurityFIMEvaluationAndFindingsTx(ctx context.Context, id, status string, modified, added, removed int, evaluatedAt string, finding *SecurityFindingRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE security_fim_baselines
		 SET last_status=?, last_modified_count=?, last_added_count=?, last_removed_count=?,
		     last_evaluated_at=?, updated_at=?
		 WHERE id=?`,
		status, modified, added, removed, evaluatedAt, evaluatedAt, id,
	)
	if err != nil {
		return err
	}
	if err := requireAffected(res); err != nil {
		return err
	}
	if finding != nil {
		if status == "clean" {
			if _, err := tx.ExecContext(ctx, `UPDATE security_findings SET status='resolved', resolved_at=? WHERE id=?`, evaluatedAt, finding.ID); err != nil {
				return err
			}
		} else {
			if _, err := upsertSecurityFindingInTx(ctx, tx, *finding); err != nil {
				return err
			}
			if err := pruneSecurityFindingsTx(ctx, tx); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// GetSecurityFIMBaseline returns a FIM baseline by ID or ErrNotFound.
func (s *Store) GetSecurityFIMBaseline(ctx context.Context, id string) (SecurityFIMBaselineRecord, error) {
	return getEdgeByID(ctx, s.reader, "security_fim_baselines", securityFIMColumns, id, scanSecurityFIMBaseline)
}

// DeleteSecurityFIMBaseline deletes a FIM baseline by ID (cascading linked findings).
func (s *Store) DeleteSecurityFIMBaseline(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM security_fim_baselines WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListSecurityFIMBaselines lists FIM baselines optionally filtered by projectID and nodeID.
func (s *Store) ListSecurityFIMBaselines(ctx context.Context, projectID, nodeID string, limit int) ([]SecurityFIMBaselineRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	return listSecurityRows(ctx, s.reader, "security_fim_baselines", securityFIMColumns, clauses, args, "id ASC", limit, scanSecurityFIMBaseline)
}
