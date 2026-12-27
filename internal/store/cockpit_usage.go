package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const (
	// MaxCockpitServiceUnits caps registered declarative service units.
	MaxCockpitServiceUnits = 200
	// MaxCockpitUpgradePlans caps persisted OS package upgrade plans (FIFO pruned).
	MaxCockpitUpgradePlans = 200
	// MaxCockpitGatewayChecks caps persisted LiteLLM/Bifrost probe history rows (FIFO pruned).
	MaxCockpitGatewayChecks = 200
	// MaxERPUsageExports caps persisted N2 ERP usage export metadata rows (FIFO pruned).
	MaxERPUsageExports = 200

	cockpitUnitCols = `id,project_id,node_id,unit_name,display_name,autonomy_tier,life_support,last_action,last_status,last_checkpoint_id,last_plan_sha256,updated_at`
	cockpitPlanCols = `id,project_id,node_id,mode,reboot_policy,packages_json,package_count,autonomy_tier,plan_sha256,approval_id,checkpoint_id,status,actor,created_at,applied_at`
	cockpitGwCols   = `id,gateway_id,gateway_kind,display_name,reachable,health_status,models_status,latency_ms,model_count,error_class,checked_at`
	erpExportCols   = `id,tenant_id,period_start,period_end,format,total_ai_units,total_cost_micro_usd,host_metric_samples,probe_samples,archive_rollups,row_count,content_hash,actor,created_at`
)

// ErrCockpitCapExceeded indicates a hard entity cap was reached.
var ErrCockpitCapExceeded = errors.New("store: cockpit capacity limit reached")

// CockpitServiceUnit mirrors a secret-free row in cockpit_service_units (migration 0020).
type CockpitServiceUnit struct {
	ID               string `json:"id"`
	ProjectID        string `json:"project_id"`
	NodeID           string `json:"node_id"`
	UnitName         string `json:"unit_name"`
	DisplayName      string `json:"display_name"`
	AutonomyTier     string `json:"autonomy_tier"`
	LifeSupport      bool   `json:"life_support"`
	LastAction       string `json:"last_action"`
	LastStatus       string `json:"last_status"`
	LastCheckpointID string `json:"last_checkpoint_id"`
	LastPlanSHA256   string `json:"last_plan_sha256"`
	UpdatedAt        string `json:"updated_at"`
}

// CockpitUpgradePlan mirrors a secret-free row in cockpit_upgrade_plans (migration 0020).
type CockpitUpgradePlan struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	Mode         string `json:"mode"`
	RebootPolicy string `json:"reboot_policy"`
	PackagesJSON string `json:"packages_json"`
	PackageCount int    `json:"package_count"`
	AutonomyTier string `json:"autonomy_tier"`
	PlanSHA256   string `json:"plan_sha256"`
	ApprovalID   string `json:"approval_id"`
	CheckpointID string `json:"checkpoint_id"`
	Status       string `json:"status"`
	Actor        string `json:"actor"`
	CreatedAt    string `json:"created_at"`
	AppliedAt    string `json:"applied_at"`
}

// CockpitGatewayCheck mirrors a secret-free/URL-free row in cockpit_gateway_checks (migration 0020).
type CockpitGatewayCheck struct {
	ID           string `json:"id"`
	GatewayID    string `json:"gateway_id"`
	GatewayKind  string `json:"gateway_kind"`
	DisplayName  string `json:"display_name"`
	Reachable    bool   `json:"reachable"`
	HealthStatus int    `json:"health_status"`
	ModelsStatus int    `json:"models_status"`
	LatencyMS    int64  `json:"latency_ms"`
	ModelCount   int    `json:"model_count"`
	ErrorClass   string `json:"error_class"`
	CheckedAt    string `json:"checked_at"`
}

// ERPUsageExport mirrors a secret-free row in erp_usage_exports (migration 0020).
type ERPUsageExport struct {
	ID                string `json:"id"`
	TenantID          string `json:"tenant_id"`
	PeriodStart       string `json:"period_start"`
	PeriodEnd         string `json:"period_end"`
	Format            string `json:"format"`
	TotalAIUnits      int64  `json:"total_ai_units"`
	TotalCostMicroUSD int64  `json:"total_cost_micro_usd"`
	HostMetricSamples int    `json:"host_metric_samples"`
	ProbeSamples      int    `json:"probe_samples"`
	ArchiveRollups    int    `json:"archive_rollups"`
	RowCount          int    `json:"row_count"`
	ContentHash       string `json:"content_hash"`
	Actor             string `json:"actor"`
	CreatedAt         string `json:"created_at"`
}

func isUniqueConstraintErr(err error) bool {
	return err != nil && strings.Contains(strings.ToUpper(err.Error()), "UNIQUE CONSTRAINT FAILED")
}

func clampCockpitLimit(limit int) int {
	if limit <= 0 || limit > 200 {
		return 50
	}
	return limit
}

// InsertCockpitServiceUnitTx inserts a service unit enforcing the hard 200-row cap.
func (s *Store) InsertCockpitServiceUnitTx(ctx context.Context, tx *sql.Tx, u CockpitServiceUnit) (CockpitServiceUnit, error) {
	if err := rejectControlChars("id", u.ID); err != nil {
		return CockpitServiceUnit{}, err
	}
	if err := rejectControlChars("display_name", u.DisplayName); err != nil {
		return CockpitServiceUnit{}, err
	}
	if err := rejectControlChars("last_checkpoint_id", u.LastCheckpointID); err != nil {
		return CockpitServiceUnit{}, err
	}
	ts, err := normalizeGateTimestamp(u.UpdatedAt)
	if err != nil {
		return CockpitServiceUnit{}, err
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cockpit_service_units`).Scan(&total); err != nil {
		return CockpitServiceUnit{}, err
	}
	if total >= MaxCockpitServiceUnits {
		return CockpitServiceUnit{}, ErrCockpitCapExceeded
	}
	u.UpdatedAt = ts
	_, err = tx.ExecContext(ctx, `INSERT INTO cockpit_service_units (`+cockpitUnitCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.ID, u.ProjectID, u.NodeID, u.UnitName, u.DisplayName, u.AutonomyTier,
		boolToInt(u.LifeSupport), u.LastAction, u.LastStatus, u.LastCheckpointID, u.LastPlanSHA256, u.UpdatedAt)
	if isUniqueConstraintErr(err) {
		return CockpitServiceUnit{}, ErrConflict
	}
	if err != nil {
		return CockpitServiceUnit{}, fmt.Errorf("store: insert cockpit_service_units: %w", err)
	}
	return u, nil
}

// UpdateCockpitServiceUnitStatusTx updates action/status/checkpoint/plan digest on an existing unit.
func (s *Store) UpdateCockpitServiceUnitStatusTx(ctx context.Context, tx *sql.Tx, id, action, status, checkpointID, planSHA, updatedAt string) error {
	ts, err := normalizeGateTimestamp(updatedAt)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE cockpit_service_units SET last_action=?, last_status=?, last_checkpoint_id=?, last_plan_sha256=?, updated_at=? WHERE id=?`,
		action, status, checkpointID, planSHA, ts, id)
	if err != nil {
		return fmt.Errorf("store: update cockpit_service_units: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetCockpitServiceUnit returns a single service unit by ID.
func (s *Store) GetCockpitServiceUnit(ctx context.Context, id string) (CockpitServiceUnit, error) {
	row := s.reader.QueryRowContext(ctx, `SELECT `+cockpitUnitCols+` FROM cockpit_service_units WHERE id=?`, id)
	var u CockpitServiceUnit
	var ls int
	if err := row.Scan(&u.ID, &u.ProjectID, &u.NodeID, &u.UnitName, &u.DisplayName, &u.AutonomyTier,
		&ls, &u.LastAction, &u.LastStatus, &u.LastCheckpointID, &u.LastPlanSHA256, &u.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CockpitServiceUnit{}, ErrNotFound
		}
		return CockpitServiceUnit{}, err
	}
	u.LifeSupport = ls != 0
	return u, nil
}

// ListCockpitServiceUnits lists service units with optional project_id and node_id filters.
func (s *Store) ListCockpitServiceUnits(ctx context.Context, projectID, nodeID string, limit int) ([]CockpitServiceUnit, error) {
	q := `SELECT ` + cockpitUnitCols + ` FROM cockpit_service_units WHERE 1=1`
	var args []any
	if projectID != "" {
		q += ` AND project_id=?`
		args = append(args, projectID)
	}
	if nodeID != "" {
		q += ` AND node_id=?`
		args = append(args, nodeID)
	}
	q += ` ORDER BY updated_at DESC, id ASC LIMIT ?`
	args = append(args, clampCockpitLimit(limit))
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CockpitServiceUnit, 0)
	for rows.Next() {
		var u CockpitServiceUnit
		var ls int
		if err := rows.Scan(&u.ID, &u.ProjectID, &u.NodeID, &u.UnitName, &u.DisplayName, &u.AutonomyTier,
			&ls, &u.LastAction, &u.LastStatus, &u.LastCheckpointID, &u.LastPlanSHA256, &u.UpdatedAt); err != nil {
			return nil, err
		}
		u.LifeSupport = ls != 0
		out = append(out, u)
	}
	return out, rows.Err()
}

// DeleteCockpitServiceUnitTx removes a service unit by ID.
func (s *Store) DeleteCockpitServiceUnitTx(ctx context.Context, tx *sql.Tx, id string) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM cockpit_service_units WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// InsertCockpitUpgradePlanTx inserts an upgrade plan and FIFO-prunes oldest completed rows above 200.
func (s *Store) InsertCockpitUpgradePlanTx(ctx context.Context, tx *sql.Tx, p CockpitUpgradePlan) (CockpitUpgradePlan, error) {
	if err := rejectControlChars("id", p.ID); err != nil {
		return CockpitUpgradePlan{}, err
	}
	if err := rejectControlChars("actor", p.Actor); err != nil {
		return CockpitUpgradePlan{}, err
	}
	ts, err := normalizeGateTimestamp(p.CreatedAt)
	if err != nil {
		return CockpitUpgradePlan{}, err
	}
	p.CreatedAt = ts
	if p.AppliedAt != "" {
		ats, aErr := normalizeGateTimestamp(p.AppliedAt)
		if aErr != nil {
			return CockpitUpgradePlan{}, aErr
		}
		p.AppliedAt = ats
	}
	if err := pruneUpgradePlansForInsertTx(ctx, tx); err != nil {
		return CockpitUpgradePlan{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cockpit_upgrade_plans (`+cockpitPlanCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.ProjectID, p.NodeID, p.Mode, p.RebootPolicy, p.PackagesJSON, p.PackageCount,
		p.AutonomyTier, p.PlanSHA256, p.ApprovalID, p.CheckpointID, p.Status, p.Actor, p.CreatedAt, p.AppliedAt)
	if isUniqueConstraintErr(err) {
		return CockpitUpgradePlan{}, ErrConflict
	}
	if err != nil {
		return CockpitUpgradePlan{}, fmt.Errorf("store: insert cockpit_upgrade_plans: %w", err)
	}
	return p, nil
}

func pruneUpgradePlansForInsertTx(ctx context.Context, tx *sql.Tx) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cockpit_upgrade_plans`).Scan(&total); err != nil {
		return err
	}
	excess := (total + 1) - MaxCockpitUpgradePlans
	if excess <= 0 {
		return nil
	}
	// Prune oldest applied/failed plans first; never silently evict active planned rows.
	res, err := tx.ExecContext(ctx, `DELETE FROM cockpit_upgrade_plans WHERE id IN (
		SELECT id FROM cockpit_upgrade_plans WHERE status IN ('applied','failed') ORDER BY created_at ASC, id ASC LIMIT ?
	)`, excess)
	if err != nil {
		return err
	}
	deleted, _ := res.RowsAffected()
	if int(deleted) < excess {
		return ErrCockpitCapExceeded
	}
	return nil
}

// GetCockpitUpgradePlan returns a single upgrade plan by ID.
func (s *Store) GetCockpitUpgradePlan(ctx context.Context, id string) (CockpitUpgradePlan, error) {
	row := s.reader.QueryRowContext(ctx, `SELECT `+cockpitPlanCols+` FROM cockpit_upgrade_plans WHERE id=?`, id)
	var p CockpitUpgradePlan
	if err := row.Scan(&p.ID, &p.ProjectID, &p.NodeID, &p.Mode, &p.RebootPolicy, &p.PackagesJSON, &p.PackageCount,
		&p.AutonomyTier, &p.PlanSHA256, &p.ApprovalID, &p.CheckpointID, &p.Status, &p.Actor, &p.CreatedAt, &p.AppliedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CockpitUpgradePlan{}, ErrNotFound
		}
		return CockpitUpgradePlan{}, err
	}
	return p, nil
}

// UpdateCockpitUpgradePlanStatusTx updates status, approval_id, checkpoint_id, and applied_at.
// Enforces CAS semantics so already-applied plans cannot be overwritten concurrently.
func (s *Store) UpdateCockpitUpgradePlanStatusTx(ctx context.Context, tx *sql.Tx, id, status, approvalID, checkpointID, appliedAt string) error {
	ats := ""
	if appliedAt != "" {
		var err error
		ats, err = normalizeGateTimestamp(appliedAt)
		if err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE cockpit_upgrade_plans SET status=?, approval_id=?, checkpoint_id=?, applied_at=? WHERE id=? AND status != 'applied'`,
		status, approvalID, checkpointID, ats, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var existing string
		if qErr := tx.QueryRowContext(ctx, `SELECT status FROM cockpit_upgrade_plans WHERE id=?`, id).Scan(&existing); qErr == nil && existing == "applied" {
			return ErrConflict
		}
		return ErrNotFound
	}
	return nil
}

// ListCockpitUpgradePlans lists upgrade plans newest first.
func (s *Store) ListCockpitUpgradePlans(ctx context.Context, projectID string, limit int) ([]CockpitUpgradePlan, error) {
	q := `SELECT ` + cockpitPlanCols + ` FROM cockpit_upgrade_plans`
	var args []any
	if projectID != "" {
		q += ` WHERE project_id=?`
		args = append(args, projectID)
	}
	q += ` ORDER BY created_at DESC, id ASC LIMIT ?`
	args = append(args, clampCockpitLimit(limit))
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CockpitUpgradePlan, 0)
	for rows.Next() {
		var p CockpitUpgradePlan
		if err := rows.Scan(&p.ID, &p.ProjectID, &p.NodeID, &p.Mode, &p.RebootPolicy, &p.PackagesJSON, &p.PackageCount,
			&p.AutonomyTier, &p.PlanSHA256, &p.ApprovalID, &p.CheckpointID, &p.Status, &p.Actor, &p.CreatedAt, &p.AppliedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteCockpitUpgradePlanTx removes a non-applied upgrade plan by ID.
func (s *Store) DeleteCockpitUpgradePlanTx(ctx context.Context, tx *sql.Tx, id string) error {
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM cockpit_upgrade_plans WHERE id=?`, id).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status == "applied" {
		return ErrConflict
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM cockpit_upgrade_plans WHERE id=?`, id)
	return err
}

type sqlTxAlias = sql.Tx
