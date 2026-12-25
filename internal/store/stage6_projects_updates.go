package store

import (
	"context"
	"database/sql"
	"errors"
)

const (
	stage6NodeAssignColumns = `project_id,node_id,tenant_id,autonomy_tier,assigned_by,created_at,updated_at`
	stage6UpdatePlanColumns = `id,tenant_id,project_id,target_kind,target_version,target_nodes_json,canary_node_id,canary_verified,artifact_sha256,plan_sha256,signature_alg,autonomy_tier,approval_id,checkpoint_id,current_status,status_reason,created_at,updated_at`
	stage6GovernanceColumns = `project_id,tenant_id,visibility,active_cartridges_json,updated_by,created_at,updated_at`
)

// ProjectNodeAssignmentRecord represents a secret-free row in project_node_assignments.
type ProjectNodeAssignmentRecord struct {
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	TenantID     string `json:"tenant_id"`
	AutonomyTier string `json:"autonomy_tier"`
	AssignedBy   string `json:"assigned_by"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// SystemUpdatePlanRecord represents a secret-free, URL-free row in system_update_plans.
type SystemUpdatePlanRecord struct {
	ID              string `json:"id"`
	TenantID        string `json:"tenant_id"`
	ProjectID       string `json:"project_id"`
	TargetKind      string `json:"target_kind"`
	TargetVersion   string `json:"target_version"`
	TargetNodesJSON string `json:"target_nodes_json"`
	CanaryNodeID    string `json:"canary_node_id"`
	CanaryVerified  bool   `json:"canary_verified"`
	ArtifactSHA256  string `json:"artifact_sha256"`
	PlanSHA256      string `json:"plan_sha256"`
	SignatureAlg    string `json:"signature_alg"`
	AutonomyTier    string `json:"autonomy_tier"`
	ApprovalID      string `json:"approval_id"`
	CheckpointID    string `json:"checkpoint_id"`
	CurrentStatus   string `json:"current_status"`
	StatusReason    string `json:"status_reason"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// ProjectGovernanceRecord represents a secret-free row in project_governance.
type ProjectGovernanceRecord struct {
	ProjectID            string `json:"project_id"`
	TenantID             string `json:"tenant_id"`
	Visibility           string `json:"visibility"`
	ActiveCartridgesJSON string `json:"active_cartridges_json"`
	UpdatedBy            string `json:"updated_by"`
	CreatedAt            string `json:"created_at"`
	UpdatedAt            string `json:"updated_at"`
}

func scanProjectNodeAssignment(row rowScanner) (ProjectNodeAssignmentRecord, error) {
	var rec ProjectNodeAssignmentRecord
	err := row.Scan(
		&rec.ProjectID, &rec.NodeID, &rec.TenantID, &rec.AutonomyTier,
		&rec.AssignedBy, &rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}

func scanSystemUpdatePlan(row rowScanner) (SystemUpdatePlanRecord, error) {
	var rec SystemUpdatePlanRecord
	var canaryVerified int
	err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.TargetKind, &rec.TargetVersion,
		&rec.TargetNodesJSON, &rec.CanaryNodeID, &canaryVerified, &rec.ArtifactSHA256,
		&rec.PlanSHA256, &rec.SignatureAlg, &rec.AutonomyTier, &rec.ApprovalID,
		&rec.CheckpointID, &rec.CurrentStatus, &rec.StatusReason, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return SystemUpdatePlanRecord{}, err
	}
	rec.CanaryVerified = canaryVerified != 0
	return rec, nil
}

func scanProjectGovernance(row rowScanner) (ProjectGovernanceRecord, error) {
	var rec ProjectGovernanceRecord
	err := row.Scan(
		&rec.ProjectID, &rec.TenantID, &rec.Visibility, &rec.ActiveCartridgesJSON,
		&rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}

// CommitProjectNodeAssignmentTx atomically upserts a node assignment while enforcing
// MaxNodeAssignmentsPerProject on insert and running publishTx before commit.
func (s *Store) CommitProjectNodeAssignmentTx(ctx context.Context, rec ProjectNodeAssignmentRecord, publishTx func(tx *sql.Tx) error) (ProjectNodeAssignmentRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.AutonomyTier = defaultIfEmpty(rec.AutonomyTier, "TIER_2_WORKSPACE_JAIL")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreated string
	err = tx.QueryRowContext(
		ctx,
		`SELECT created_at FROM project_node_assignments WHERE project_id=? AND node_id=?`,
		rec.ProjectID, rec.NodeID,
	).Scan(&existingCreated)
	if errors.Is(err, sql.ErrNoRows) {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_node_assignments WHERE project_id=?`, rec.ProjectID).Scan(&count); err != nil {
			return ProjectNodeAssignmentRecord{}, err
		}
		if count >= MaxNodeAssignmentsPerProject {
			return ProjectNodeAssignmentRecord{}, ErrCapacityExceeded
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO project_node_assignments (`+stage6NodeAssignColumns+`) VALUES (?,?,?,?,?,?,?)`,
			rec.ProjectID, rec.NodeID, rec.TenantID, rec.AutonomyTier,
			rec.AssignedBy, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreated
		_, err = tx.ExecContext(ctx,
			`UPDATE project_node_assignments
			 SET tenant_id=?, autonomy_tier=?, assigned_by=?, updated_at=?
			 WHERE project_id=? AND node_id=?`,
			rec.TenantID, rec.AutonomyTier, rec.AssignedBy, rec.UpdatedAt,
			rec.ProjectID, rec.NodeID,
		)
	}
	if err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	return rec, nil
}

// GetProjectNodeAssignment returns a node assignment for (projectID, nodeID) or ErrNotFound.
func (s *Store) GetProjectNodeAssignment(ctx context.Context, projectID, nodeID string) (ProjectNodeAssignmentRecord, error) {
	rec, err := scanProjectNodeAssignment(s.reader.QueryRowContext(
		ctx,
		`SELECT `+stage6NodeAssignColumns+` FROM project_node_assignments WHERE project_id=? AND node_id=?`,
		projectID, nodeID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectNodeAssignmentRecord{}, ErrNotFound
	}
	return rec, err
}

// ListProjectNodeAssignments lists node assignments optionally filtered by projectID and nodeID.
func (s *Store) ListProjectNodeAssignments(ctx context.Context, projectID, nodeID string, limit int) ([]ProjectNodeAssignmentRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	return listStage6Rows(ctx, s.reader, "project_node_assignments", stage6NodeAssignColumns, clauses, args, "project_id ASC, node_id ASC", limit, scanProjectNodeAssignment)
}

// ListAllProjectNodeAssignments returns all node assignments across all projects ordered deterministically.
func (s *Store) ListAllProjectNodeAssignments(ctx context.Context) ([]ProjectNodeAssignmentRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+stage6NodeAssignColumns+` FROM project_node_assignments ORDER BY project_id ASC, node_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]ProjectNodeAssignmentRecord, 0)
	for rows.Next() {
		rec, scanErr := scanProjectNodeAssignment(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// CommitProjectNodeUnassignTx removes a node assignment and runs publishTx before commit.
func (s *Store) CommitProjectNodeUnassignTx(ctx context.Context, projectID, nodeID string, publishTx func(tx *sql.Tx) error) (ProjectNodeAssignmentRecord, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()
	rec, err := scanProjectNodeAssignment(tx.QueryRowContext(
		ctx,
		`SELECT `+stage6NodeAssignColumns+` FROM project_node_assignments WHERE project_id=? AND node_id=?`,
		projectID, nodeID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectNodeAssignmentRecord{}, ErrNotFound
	}
	if err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_node_assignments WHERE project_id=? AND node_id=?`, projectID, nodeID); err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return ProjectNodeAssignmentRecord{}, err
	}
	return rec, nil
}

// CommitSystemUpdatePlanTx atomically upserts a system update plan, prunes oldest rows past
// MaxSystemUpdatePlans (FIFO global), and runs publishTx before commit.
func (s *Store) CommitSystemUpdatePlanTx(ctx context.Context, rec SystemUpdatePlanRecord, publishTx func(tx *sql.Tx) error) (SystemUpdatePlanRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.TargetNodesJSON = defaultIfEmpty(rec.TargetNodesJSON, "[]")
	rec.AutonomyTier = defaultIfEmpty(rec.AutonomyTier, "TIER_3_SUPERVISED")
	rec.CurrentStatus = defaultIfEmpty(rec.CurrentStatus, "planned")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return SystemUpdatePlanRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreated string
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM system_update_plans WHERE id=?`, rec.ID).Scan(&existingCreated)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO system_update_plans (`+stage6UpdatePlanColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.TargetKind, rec.TargetVersion,
			rec.TargetNodesJSON, rec.CanaryNodeID, boolToInt(rec.CanaryVerified),
			rec.ArtifactSHA256, rec.PlanSHA256, rec.SignatureAlg, rec.AutonomyTier,
			rec.ApprovalID, rec.CheckpointID, rec.CurrentStatus, rec.StatusReason,
			rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreated
		_, err = tx.ExecContext(ctx,
			`UPDATE system_update_plans
			 SET tenant_id=?, project_id=?, target_kind=?, target_version=?, target_nodes_json=?,
			     canary_node_id=?, canary_verified=?, artifact_sha256=?, plan_sha256=?, signature_alg=?,
			     autonomy_tier=?, approval_id=?, checkpoint_id=?, current_status=?, status_reason=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.TargetKind, rec.TargetVersion, rec.TargetNodesJSON,
			rec.CanaryNodeID, boolToInt(rec.CanaryVerified), rec.ArtifactSHA256, rec.PlanSHA256,
			rec.SignatureAlg, rec.AutonomyTier, rec.ApprovalID, rec.CheckpointID,
			rec.CurrentStatus, rec.StatusReason, rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return SystemUpdatePlanRecord{}, ErrConflict
		}
		return SystemUpdatePlanRecord{}, err
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM system_update_plans`).Scan(&total); err != nil {
		return SystemUpdatePlanRecord{}, err
	}
	if excess := total - MaxSystemUpdatePlans; excess > 0 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM system_update_plans WHERE id IN (
				SELECT id FROM system_update_plans
				WHERE current_status != 'canary_applied'
				ORDER BY created_at ASC, id ASC LIMIT ?
			)`,
			excess,
		); err != nil {
			return SystemUpdatePlanRecord{}, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM system_update_plans`).Scan(&total); err != nil {
			return SystemUpdatePlanRecord{}, err
		}
		if total > MaxSystemUpdatePlans {
			return SystemUpdatePlanRecord{}, ErrCapacityExceeded
		}
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return SystemUpdatePlanRecord{}, err
	}
	return rec, nil
}

// GetSystemUpdatePlan returns a system update plan by ID or ErrNotFound.
func (s *Store) GetSystemUpdatePlan(ctx context.Context, id string) (SystemUpdatePlanRecord, error) {
	return getEdgeByID(ctx, s.reader, "system_update_plans", stage6UpdatePlanColumns, id, scanSystemUpdatePlan)
}

// ListSystemUpdatePlans lists update plans optionally filtered by projectID, newest first.
func (s *Store) ListSystemUpdatePlans(ctx context.Context, projectID string, limit int) ([]SystemUpdatePlanRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = []string{"project_id=?"}, []any{projectID}
	}
	return listStage6Rows(ctx, s.reader, "system_update_plans", stage6UpdatePlanColumns, clauses, args, "created_at DESC, id DESC", limit, scanSystemUpdatePlan)
}

// CommitSystemUpdatePlanDeleteTx deletes a system update plan by ID and runs publishTx before commit.
func (s *Store) CommitSystemUpdatePlanDeleteTx(ctx context.Context, id string, publishTx func(tx *sql.Tx) error) (SystemUpdatePlanRecord, error) {
	return deleteEdgeTx(ctx, s.writer, "system_update_plans", stage6UpdatePlanColumns, id, scanSystemUpdatePlan, publishTx)
}

// CommitProjectGovernanceTx atomically upserts project governance metadata and runs publishTx.
func (s *Store) CommitProjectGovernanceTx(ctx context.Context, rec ProjectGovernanceRecord, publishTx func(tx *sql.Tx) error) (ProjectGovernanceRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.Visibility = defaultIfEmpty(rec.Visibility, "private")
	rec.ActiveCartridgesJSON = defaultIfEmpty(rec.ActiveCartridgesJSON, "[]")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return ProjectGovernanceRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreated string
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM project_governance WHERE project_id=?`, rec.ProjectID).Scan(&existingCreated)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO project_governance (`+stage6GovernanceColumns+`) VALUES (?,?,?,?,?,?,?)`,
			rec.ProjectID, rec.TenantID, rec.Visibility, rec.ActiveCartridgesJSON,
			rec.UpdatedBy, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreated
		_, err = tx.ExecContext(ctx,
			`UPDATE project_governance
			 SET tenant_id=?, visibility=?, active_cartridges_json=?, updated_by=?, updated_at=?
			 WHERE project_id=?`,
			rec.TenantID, rec.Visibility, rec.ActiveCartridgesJSON,
			rec.UpdatedBy, rec.UpdatedAt, rec.ProjectID,
		)
	}
	if err != nil {
		return ProjectGovernanceRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return ProjectGovernanceRecord{}, err
	}
	return rec, nil
}

// GetProjectGovernance returns governance metadata for projectID or ErrNotFound.
func (s *Store) GetProjectGovernance(ctx context.Context, projectID string) (ProjectGovernanceRecord, error) {
	rec, err := scanProjectGovernance(s.reader.QueryRowContext(
		ctx,
		`SELECT `+stage6GovernanceColumns+` FROM project_governance WHERE project_id=?`,
		projectID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectGovernanceRecord{}, ErrNotFound
	}
	return rec, err
}

// ListProjectGovernance lists project governance rows optionally filtered by visibility.
func (s *Store) ListProjectGovernance(ctx context.Context, visibility string, limit int) ([]ProjectGovernanceRecord, error) {
	var clauses []string
	var args []any
	if visibility != "" {
		clauses, args = []string{"visibility=?"}, []any{visibility}
	}
	return listStage6Rows(ctx, s.reader, "project_governance", stage6GovernanceColumns, clauses, args, "project_id ASC", limit, scanProjectGovernance)
}

// ListAllProjectGovernance returns all project governance rows ordered by project_id.
func (s *Store) ListAllProjectGovernance(ctx context.Context) ([]ProjectGovernanceRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+stage6GovernanceColumns+` FROM project_governance ORDER BY project_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]ProjectGovernanceRecord, 0)
	for rows.Next() {
		rec, scanErr := scanProjectGovernance(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
