package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxBlueprintDeployments caps total persisted blueprint deployment rows globally.
	MaxBlueprintDeployments = 200
	// MaxPlaybooks caps total persisted playbook rows globally.
	MaxPlaybooks = 200
	// MaxPlaybookRunsPerPlaybook caps persisted run history per playbook (FIFO pruned).
	MaxPlaybookRunsPerPlaybook = 200
	// MaxNodeAssignmentsPerProject caps assigned nodes per project.
	MaxNodeAssignmentsPerProject = 200
	// MaxSystemUpdatePlans caps total persisted system update plans globally (FIFO pruned).
	MaxSystemUpdatePlans = 200
	// DefaultStage6ListLimit is the default page size for Stage 6 list queries.
	DefaultStage6ListLimit = 200
	// MaxStage6ListLimit is the maximum page size accepted by Stage 6 list queries.
	MaxStage6ListLimit = 500

	stage6BlueprintColumns = `id,tenant_id,project_id,node_id,blueprint_id,port,bind_address,cors_policy,autonomy_tier,approval_id,checkpoint_id,current_status,status_reason,created_at,updated_at`
	stage6PlaybookColumns  = `id,tenant_id,project_id,name,cron_expr,enabled,steps_json,webhook_configured,last_status,last_run_at,created_at,updated_at`
	stage6RunColumns       = `id,tenant_id,playbook_id,project_id,trigger_kind,status,checkpoint_id,summary,steps_executed,started_at,finished_at,created_at`
)

// BlueprintDeploymentRecord represents a secret-free row in blueprint_deployments.
type BlueprintDeploymentRecord struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id"`
	ProjectID     string `json:"project_id"`
	NodeID        string `json:"node_id"`
	BlueprintID   string `json:"blueprint_id"`
	Port          int    `json:"port"`
	BindAddress   string `json:"bind_address"`
	CORSPolicy    string `json:"cors_policy"`
	AutonomyTier  string `json:"autonomy_tier"`
	ApprovalID    string `json:"approval_id"`
	CheckpointID  string `json:"checkpoint_id"`
	CurrentStatus string `json:"current_status"`
	StatusReason  string `json:"status_reason"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// PlaybookRecord represents a secret-free row in playbooks.
type PlaybookRecord struct {
	ID                string `json:"id"`
	TenantID          string `json:"tenant_id"`
	ProjectID         string `json:"project_id"`
	Name              string `json:"name"`
	CronExpr          string `json:"cron_expr"`
	Enabled           bool   `json:"enabled"`
	StepsJSON         string `json:"steps_json"`
	WebhookConfigured bool   `json:"webhook_configured"`
	LastStatus        string `json:"last_status"`
	LastRunAt         string `json:"last_run_at"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

// PlaybookRunRecord represents a secret-free row in playbook_runs.
type PlaybookRunRecord struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id"`
	PlaybookID    string `json:"playbook_id"`
	ProjectID     string `json:"project_id"`
	TriggerKind   string `json:"trigger_kind"`
	Status        string `json:"status"`
	CheckpointID  string `json:"checkpoint_id"`
	Summary       string `json:"summary"`
	StepsExecuted int    `json:"steps_executed"`
	StartedAt     string `json:"started_at"`
	FinishedAt    string `json:"finished_at"`
	CreatedAt     string `json:"created_at"`
}

func clampStage6ListLimit(limit int) int {
	if limit <= 0 {
		return DefaultStage6ListLimit
	}
	if limit > MaxStage6ListLimit {
		return MaxStage6ListLimit
	}
	return limit
}

func listStage6Rows[T any](ctx context.Context, db *sql.DB, table, cols string, clauses []string, args []any, orderBy string, limit int, scan func(rowScanner) (T, error)) ([]T, error) {
	query := `SELECT ` + cols + ` FROM ` + table
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY ` + orderBy + ` LIMIT ?`
	rows, err := db.QueryContext(ctx, query, append(args, clampStage6ListLimit(limit))...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]T, 0)
	for rows.Next() {
		rec, scanErr := scan(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanBlueprintDeployment(row rowScanner) (BlueprintDeploymentRecord, error) {
	var rec BlueprintDeploymentRecord
	err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.BlueprintID,
		&rec.Port, &rec.BindAddress, &rec.CORSPolicy, &rec.AutonomyTier,
		&rec.ApprovalID, &rec.CheckpointID, &rec.CurrentStatus, &rec.StatusReason,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}

func scanPlaybook(row rowScanner) (PlaybookRecord, error) {
	var rec PlaybookRecord
	var enabled, webhookCfg int
	err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.Name, &rec.CronExpr,
		&enabled, &rec.StepsJSON, &webhookCfg, &rec.LastStatus, &rec.LastRunAt,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return PlaybookRecord{}, err
	}
	rec.Enabled = enabled != 0
	rec.WebhookConfigured = webhookCfg != 0
	return rec, nil
}

func scanPlaybookRun(row rowScanner) (PlaybookRunRecord, error) {
	var rec PlaybookRunRecord
	err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.PlaybookID, &rec.ProjectID, &rec.TriggerKind,
		&rec.Status, &rec.CheckpointID, &rec.Summary, &rec.StepsExecuted,
		&rec.StartedAt, &rec.FinishedAt, &rec.CreatedAt,
	)
	return rec, err
}

// CommitBlueprintDeploymentTx atomically upserts a deployment keyed by (project_id, node_id, blueprint_id)
// while enforcing MaxBlueprintDeployments on insert and running publishTx before commit.
func (s *Store) CommitBlueprintDeploymentTx(ctx context.Context, rec BlueprintDeploymentRecord, publishTx func(tx *sql.Tx) error) (BlueprintDeploymentRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.BindAddress = defaultIfEmpty(rec.BindAddress, "127.0.0.1")
	rec.CORSPolicy = defaultIfEmpty(rec.CORSPolicy, "same-origin")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return BlueprintDeploymentRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID, existingCreated string
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, created_at FROM blueprint_deployments WHERE project_id=? AND node_id=? AND blueprint_id=?`,
		rec.ProjectID, rec.NodeID, rec.BlueprintID,
	).Scan(&existingID, &existingCreated)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "blueprint_deployments", MaxBlueprintDeployments); err != nil {
			return BlueprintDeploymentRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO blueprint_deployments (`+stage6BlueprintColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, rec.BlueprintID,
			rec.Port, rec.BindAddress, rec.CORSPolicy, rec.AutonomyTier,
			rec.ApprovalID, rec.CheckpointID, rec.CurrentStatus, rec.StatusReason,
			rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.ID = existingID
		rec.CreatedAt = existingCreated
		_, err = tx.ExecContext(ctx,
			`UPDATE blueprint_deployments
			 SET tenant_id=?, port=?, bind_address=?, cors_policy=?, autonomy_tier=?,
			     approval_id=?, checkpoint_id=?, current_status=?, status_reason=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.Port, rec.BindAddress, rec.CORSPolicy, rec.AutonomyTier,
			rec.ApprovalID, rec.CheckpointID, rec.CurrentStatus, rec.StatusReason,
			rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return BlueprintDeploymentRecord{}, ErrConflict
		}
		return BlueprintDeploymentRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return BlueprintDeploymentRecord{}, err
	}
	return rec, nil
}

// GetBlueprintDeployment returns a blueprint deployment by ID or ErrNotFound.
func (s *Store) GetBlueprintDeployment(ctx context.Context, id string) (BlueprintDeploymentRecord, error) {
	return getEdgeByID(ctx, s.reader, "blueprint_deployments", stage6BlueprintColumns, id, scanBlueprintDeployment)
}

// GetBlueprintDeploymentByTuple returns a deployment for (projectID, nodeID, blueprintID) or ErrNotFound.
func (s *Store) GetBlueprintDeploymentByTuple(ctx context.Context, projectID, nodeID, blueprintID string) (BlueprintDeploymentRecord, error) {
	rec, err := scanBlueprintDeployment(s.reader.QueryRowContext(
		ctx,
		`SELECT `+stage6BlueprintColumns+` FROM blueprint_deployments WHERE project_id=? AND node_id=? AND blueprint_id=?`,
		projectID, nodeID, blueprintID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return BlueprintDeploymentRecord{}, ErrNotFound
	}
	return rec, err
}

// ListBlueprintDeployments lists deployments optionally filtered by projectID and nodeID.
func (s *Store) ListBlueprintDeployments(ctx context.Context, projectID, nodeID string, limit int) ([]BlueprintDeploymentRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	return listStage6Rows(ctx, s.reader, "blueprint_deployments", stage6BlueprintColumns, clauses, args, "id ASC", limit, scanBlueprintDeployment)
}

// CommitBlueprintDeploymentDeleteTx deletes a deployment by ID and runs publishTx before commit.
func (s *Store) CommitBlueprintDeploymentDeleteTx(ctx context.Context, id string, publishTx func(tx *sql.Tx) error) (BlueprintDeploymentRecord, error) {
	return deleteEdgeTx(ctx, s.writer, "blueprint_deployments", stage6BlueprintColumns, id, scanBlueprintDeployment, publishTx)
}

// CommitPlaybookTx atomically upserts a playbook by ID while enforcing MaxPlaybooks on insert.
func (s *Store) CommitPlaybookTx(ctx context.Context, rec PlaybookRecord, publishTx func(tx *sql.Tx) error) (PlaybookRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.LastStatus = defaultIfEmpty(rec.LastStatus, "idle")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return PlaybookRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreated, existingStatus, existingRunAt string
	var existingWebhook int
	err = tx.QueryRowContext(
		ctx,
		`SELECT created_at, webhook_configured, last_status, last_run_at FROM playbooks WHERE id=?`,
		rec.ID,
	).Scan(&existingCreated, &existingWebhook, &existingStatus, &existingRunAt)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "playbooks", MaxPlaybooks); err != nil {
			return PlaybookRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO playbooks (`+stage6PlaybookColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.Name, rec.CronExpr,
			boolToInt(rec.Enabled), rec.StepsJSON, boolToInt(rec.WebhookConfigured),
			rec.LastStatus, rec.LastRunAt, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreated
		if !rec.WebhookConfigured && existingWebhook != 0 {
			rec.WebhookConfigured = true
		}
		if rec.LastRunAt == "" {
			rec.LastStatus = existingStatus
			rec.LastRunAt = existingRunAt
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE playbooks
			 SET tenant_id=?, project_id=?, name=?, cron_expr=?, enabled=?, steps_json=?,
			     webhook_configured=?, last_status=?, last_run_at=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.Name, rec.CronExpr, boolToInt(rec.Enabled),
			rec.StepsJSON, boolToInt(rec.WebhookConfigured), rec.LastStatus, rec.LastRunAt,
			rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return PlaybookRecord{}, ErrConflict
		}
		return PlaybookRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return PlaybookRecord{}, err
	}
	return rec, nil
}

// SetPlaybookWebhookConfigured updates webhook_configured for a playbook.
func (s *Store) SetPlaybookWebhookConfigured(ctx context.Context, id string, configured bool, updatedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE playbooks SET webhook_configured=?, updated_at=? WHERE id=?`,
		boolToInt(configured), updatedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// GetPlaybook returns a playbook by ID or ErrNotFound.
func (s *Store) GetPlaybook(ctx context.Context, id string) (PlaybookRecord, error) {
	return getEdgeByID(ctx, s.reader, "playbooks", stage6PlaybookColumns, id, scanPlaybook)
}

// ListPlaybooks lists playbooks optionally filtered by projectID.
func (s *Store) ListPlaybooks(ctx context.Context, projectID string, limit int) ([]PlaybookRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = []string{"project_id=?"}, []any{projectID}
	}
	return listStage6Rows(ctx, s.reader, "playbooks", stage6PlaybookColumns, clauses, args, "id ASC", limit, scanPlaybook)
}

// CommitPlaybookDeleteTx deletes a playbook (cascading playbook_runs) and runs publishTx before commit.
func (s *Store) CommitPlaybookDeleteTx(ctx context.Context, id string, publishTx func(tx *sql.Tx) error) (PlaybookRecord, error) {
	return deleteEdgeTx(ctx, s.writer, "playbooks", stage6PlaybookColumns, id, scanPlaybook, publishTx)
}

// CommitPlaybookRunTx inserts a run record, updates parent playbook last_status/last_run_at,
// prunes oldest runs for that playbook past MaxPlaybookRunsPerPlaybook, and runs publishTx.
func (s *Store) CommitPlaybookRunTx(ctx context.Context, rec PlaybookRunRecord, publishTx func(tx *sql.Tx) error) (PlaybookRunRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return PlaybookRunRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO playbook_runs (`+stage6RunColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.TenantID, rec.PlaybookID, rec.ProjectID, rec.TriggerKind,
		rec.Status, rec.CheckpointID, rec.Summary, rec.StepsExecuted,
		rec.StartedAt, rec.FinishedAt, rec.CreatedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return PlaybookRunRecord{}, ErrConflict
		}
		return PlaybookRunRecord{}, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE playbooks SET last_status=?, last_run_at=?, updated_at=? WHERE id=?`,
		rec.Status, rec.FinishedAt, rec.FinishedAt, rec.PlaybookID,
	)
	if err != nil {
		return PlaybookRunRecord{}, err
	}
	if err := requireAffected(res); err != nil {
		return PlaybookRunRecord{}, err
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM playbook_runs WHERE playbook_id=?`, rec.PlaybookID).Scan(&total); err != nil {
		return PlaybookRunRecord{}, err
	}
	if excess := total - MaxPlaybookRunsPerPlaybook; excess > 0 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM playbook_runs WHERE id IN (
				SELECT id FROM playbook_runs WHERE playbook_id=?
				ORDER BY created_at ASC, id ASC LIMIT ?
			)`,
			rec.PlaybookID, excess,
		); err != nil {
			return PlaybookRunRecord{}, err
		}
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return PlaybookRunRecord{}, err
	}
	return rec, nil
}

// GetPlaybookRun returns a playbook run by ID or ErrNotFound.
func (s *Store) GetPlaybookRun(ctx context.Context, id string) (PlaybookRunRecord, error) {
	return getEdgeByID(ctx, s.reader, "playbook_runs", stage6RunColumns, id, scanPlaybookRun)
}

// ListPlaybookRuns lists runs for a playbook (or all runs if playbookID is empty), newest first.
func (s *Store) ListPlaybookRuns(ctx context.Context, playbookID string, limit int) ([]PlaybookRunRecord, error) {
	var clauses []string
	var args []any
	if playbookID != "" {
		clauses, args = []string{"playbook_id=?"}, []any{playbookID}
	}
	return listStage6Rows(ctx, s.reader, "playbook_runs", stage6RunColumns, clauses, args, "created_at DESC, id DESC", limit, scanPlaybookRun)
}
