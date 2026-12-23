package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxDeployPipelines caps total persisted deploy pipelines in Core SQLite.
	MaxDeployPipelines = 200
	// MaxReleasesPerPipeline caps retained releases per pipeline (active and last_known_good are never pruned).
	MaxReleasesPerPipeline = 100
	// MaxCanaryChecksPerPipeline caps retained canary check rows per pipeline (FIFO).
	MaxCanaryChecksPerPipeline = 200
	// MaxRollbacksPerPipeline caps retained rollback rows per pipeline (FIFO).
	MaxRollbacksPerPipeline = 200
	// DefaultDeployListLimit is the default page size for deploy list queries.
	DefaultDeployListLimit = 100
	// MaxDeployListLimit is the maximum page size accepted by deploy list queries.
	MaxDeployListLimit = 500

	deployPipelineColumns = `id,project_id,name,environment,strategy,target_nodes_json,canary_nodes_json,canary_count,canary_probe_json,auto_rollback,require_topology_verify,active_release_id,last_known_good_release_id,current_status,status_reason,created_at,updated_at`
)

// DeployPipelineRecord represents a secret-free, key-free, rollback_cmd-free
// row in deploy_pipelines (migration 0014, ADR-035).
type DeployPipelineRecord struct {
	ID                     string   `json:"id"`
	ProjectID              string   `json:"project_id"`
	Name                   string   `json:"name"`
	Environment            string   `json:"environment"`
	Strategy               string   `json:"strategy"`
	TargetNodes            []string `json:"target_nodes"`
	TargetNodesJSON        string   `json:"-"`
	CanaryNodes            []string `json:"canary_nodes"`
	CanaryNodesJSON        string   `json:"-"`
	CanaryCount            int      `json:"canary_count"`
	CanaryProbeJSON        string   `json:"canary_probe_json"`
	AutoRollback           bool     `json:"auto_rollback"`
	RequireTopologyVerify  bool     `json:"require_topology_verify"`
	ActiveReleaseID        string   `json:"active_release_id"`
	LastKnownGoodReleaseID string   `json:"last_known_good_release_id"`
	CurrentStatus          string   `json:"current_status"`
	StatusReason           string   `json:"status_reason"`
	CreatedAt              string   `json:"created_at"`
	UpdatedAt              string   `json:"updated_at"`
}

func clampDeployListLimit(limit int) int {
	if limit <= 0 {
		return DefaultDeployListLimit
	}
	if limit > MaxDeployListLimit {
		return MaxDeployListLimit
	}
	return limit
}

func scanDeployPipeline(row rowScanner) (DeployPipelineRecord, error) {
	var rec DeployPipelineRecord
	var autoRollback, reqTopo int
	if err := row.Scan(
		&rec.ID,
		&rec.ProjectID,
		&rec.Name,
		&rec.Environment,
		&rec.Strategy,
		&rec.TargetNodesJSON,
		&rec.CanaryNodesJSON,
		&rec.CanaryCount,
		&rec.CanaryProbeJSON,
		&autoRollback,
		&reqTopo,
		&rec.ActiveReleaseID,
		&rec.LastKnownGoodReleaseID,
		&rec.CurrentStatus,
		&rec.StatusReason,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return DeployPipelineRecord{}, err
	}
	rec.AutoRollback = autoRollback != 0
	rec.RequireTopologyVerify = reqTopo != 0
	rec.TargetNodes = decodeStringSliceJSON(rec.TargetNodesJSON)
	rec.CanaryNodes = decodeStringSliceJSON(rec.CanaryNodesJSON)
	return rec, nil
}

// CreateDeployPipeline inserts a new deploy pipeline while enforcing the atomic
// MaxDeployPipelines cap inside a single writer transaction.
func (s *Store) CreateDeployPipeline(ctx context.Context, rec DeployPipelineRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM deploy_pipelines WHERE id=?`, rec.ID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM deploy_pipelines`).Scan(&total); err != nil {
		return err
	}
	if total >= MaxDeployPipelines {
		return ErrCapacityExceeded
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO deploy_pipelines (`+deployPipelineColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.ProjectID,
		rec.Name,
		rec.Environment,
		rec.Strategy,
		encodeStringSliceJSON(rec.TargetNodes, rec.TargetNodesJSON),
		encodeStringSliceJSON(rec.CanaryNodes, rec.CanaryNodesJSON),
		rec.CanaryCount,
		defaultIfEmpty(rec.CanaryProbeJSON, "{}"),
		boolToInt(rec.AutoRollback),
		boolToInt(rec.RequireTopologyVerify),
		rec.ActiveReleaseID,
		rec.LastKnownGoodReleaseID,
		defaultIfEmpty(rec.CurrentStatus, "idle"),
		rec.StatusReason,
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

// GetDeployPipeline returns a single deploy pipeline by ID or ErrNotFound.
func (s *Store) GetDeployPipeline(ctx context.Context, id string) (DeployPipelineRecord, error) {
	rec, err := scanDeployPipeline(s.reader.QueryRowContext(
		ctx,
		`SELECT `+deployPipelineColumns+` FROM deploy_pipelines WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return DeployPipelineRecord{}, ErrNotFound
	}
	return rec, err
}

// UpdateDeployPipeline updates mutable configuration fields on an existing deploy pipeline.
func (s *Store) UpdateDeployPipeline(ctx context.Context, rec DeployPipelineRecord) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE deploy_pipelines
		 SET project_id=?, name=?, environment=?, strategy=?, target_nodes_json=?,
		     canary_nodes_json=?, canary_count=?, canary_probe_json=?, auto_rollback=?,
		     require_topology_verify=?, active_release_id=?, last_known_good_release_id=?,
		     current_status=?, status_reason=?, updated_at=?
		 WHERE id=?`,
		rec.ProjectID,
		rec.Name,
		rec.Environment,
		rec.Strategy,
		encodeStringSliceJSON(rec.TargetNodes, rec.TargetNodesJSON),
		encodeStringSliceJSON(rec.CanaryNodes, rec.CanaryNodesJSON),
		rec.CanaryCount,
		defaultIfEmpty(rec.CanaryProbeJSON, "{}"),
		boolToInt(rec.AutoRollback),
		boolToInt(rec.RequireTopologyVerify),
		rec.ActiveReleaseID,
		rec.LastKnownGoodReleaseID,
		defaultIfEmpty(rec.CurrentStatus, "idle"),
		rec.StatusReason,
		rec.UpdatedAt,
		rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateDeployPipelineStatus updates only current_status, status_reason, and updated_at.
func (s *Store) UpdateDeployPipelineStatus(ctx context.Context, id, currentStatus, statusReason, updatedAt string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE deploy_pipelines SET current_status=?, status_reason=?, updated_at=? WHERE id=?`,
		currentStatus,
		statusReason,
		updatedAt,
		id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteDeployPipeline deletes a deploy pipeline, cascading its releases, canary checks, and rollbacks.
func (s *Store) DeleteDeployPipeline(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM deploy_pipelines WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListDeployPipelines returns deploy pipelines filtered optionally by projectID and environment,
// bounded to 1..500 rows (always returning a non-nil slice).
func (s *Store) ListDeployPipelines(ctx context.Context, projectID, environment string, limit int) ([]DeployPipelineRecord, error) {
	lim := clampDeployListLimit(limit)
	clauses := []string{}
	args := []any{}
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if environment != "" {
		clauses = append(clauses, "environment=?")
		args = append(args, environment)
	}
	query := `SELECT ` + deployPipelineColumns + ` FROM deploy_pipelines`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY id ASC LIMIT ?`
	args = append(args, lim)

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []DeployPipelineRecord{}
	for rows.Next() {
		rec, scanErr := scanDeployPipeline(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
