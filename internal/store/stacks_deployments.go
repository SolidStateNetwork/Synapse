package store

import (
	"context"
	"database/sql"
	"errors"
)

const (
	stackRevColumns    = `id,stack_id,revision_number,compose_text,normalized_sha256,env_sha256,env_scrubbed_preview,injected_secret_keys_json,required_autonomy_tier,created_by,created_at`
	stackDeployColumns = `id,stack_id,revision_id,action,status,actor,autonomy_tier,approval_id,checkpoint_id,env_changed,summary,error_class,created_at`
)

// StackRevisionRecord represents a secret-free, rendered_env-free row in stacks_revisions.
type StackRevisionRecord struct {
	ID                     string   `json:"id"`
	StackID                string   `json:"stack_id"`
	RevisionNumber         int      `json:"revision_number"`
	ComposeText            string   `json:"compose_text"`
	NormalizedSHA256       string   `json:"normalized_sha256"`
	EnvSHA256              string   `json:"env_sha256"`
	EnvScrubbedPreview     string   `json:"env_scrubbed_preview"`
	InjectedSecretKeys     []string `json:"injected_secret_keys"`
	InjectedSecretKeysJSON string   `json:"-"`
	RequiredAutonomyTier   string   `json:"required_autonomy_tier"`
	CreatedBy              string   `json:"created_by"`
	CreatedAt              string   `json:"created_at"`
}

// StackDeploymentRecord represents a secret-free row in stacks_deployments.
type StackDeploymentRecord struct {
	ID           string `json:"id"`
	StackID      string `json:"stack_id"`
	RevisionID   string `json:"revision_id"`
	Action       string `json:"action"`
	Status       string `json:"status"`
	Actor        string `json:"actor"`
	AutonomyTier string `json:"autonomy_tier"`
	ApprovalID   string `json:"approval_id"`
	CheckpointID string `json:"checkpoint_id"`
	EnvChanged   bool   `json:"env_changed"`
	Summary      string `json:"summary"`
	ErrorClass   string `json:"error_class"`
	CreatedAt    string `json:"created_at"`
}

// CommitStackDeploymentInput groups an atomic revision insert, definition status/pointer update,
// deployment audit row insert, and bounded retention pruning for a single stack.
type CommitStackDeploymentInput struct {
	StackID          string
	InsertRevision   *StackRevisionRecord
	ActiveRevisionID *string
	CurrentStatus    *string
	StatusReason     *string
	Deployment       StackDeploymentRecord
	UpdatedAt        string
}

// CommitStackDeploymentResult returns the committed definition, optional revision, and deployment row.
type CommitStackDeploymentResult struct {
	Definition StackDefinitionRecord
	Revision   *StackRevisionRecord
	Deployment StackDeploymentRecord
}

func scanStackRevision(row rowScanner) (StackRevisionRecord, error) {
	var rec StackRevisionRecord
	if err := row.Scan(
		&rec.ID,
		&rec.StackID,
		&rec.RevisionNumber,
		&rec.ComposeText,
		&rec.NormalizedSHA256,
		&rec.EnvSHA256,
		&rec.EnvScrubbedPreview,
		&rec.InjectedSecretKeysJSON,
		&rec.RequiredAutonomyTier,
		&rec.CreatedBy,
		&rec.CreatedAt,
	); err != nil {
		return StackRevisionRecord{}, err
	}
	rec.InjectedSecretKeys = decodeStringSliceJSON(rec.InjectedSecretKeysJSON)
	return rec, nil
}

func scanStackDeployment(row rowScanner) (StackDeploymentRecord, error) {
	var rec StackDeploymentRecord
	var revID sql.NullString
	var envChanged int
	if err := row.Scan(
		&rec.ID,
		&rec.StackID,
		&revID,
		&rec.Action,
		&rec.Status,
		&rec.Actor,
		&rec.AutonomyTier,
		&rec.ApprovalID,
		&rec.CheckpointID,
		&envChanged,
		&rec.Summary,
		&rec.ErrorClass,
		&rec.CreatedAt,
	); err != nil {
		return StackDeploymentRecord{}, err
	}
	if revID.Valid {
		rec.RevisionID = revID.String
	}
	rec.EnvChanged = envChanged != 0
	return rec, nil
}

// CommitStackDeploymentTx atomically inserts an optional monotonically numbered revision,
// optionally updates active_revision_id/current_status/status_reason, inserts the deployment
// record, prunes unreferenced revisions beyond MaxRevisionsPerStack (never deleting
// active_revision_id), and FIFO-prunes deployments beyond MaxDeploymentsPerStack.
func (s *Store) CommitStackDeploymentTx(
	ctx context.Context,
	in CommitStackDeploymentInput,
) (CommitStackDeploymentResult, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return CommitStackDeploymentResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	def, err := scanStackDefinition(tx.QueryRowContext(
		ctx,
		`SELECT `+stackDefColumns+` FROM stacks_definitions WHERE id=?`,
		in.StackID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return CommitStackDeploymentResult{}, ErrNotFound
	}
	if err != nil {
		return CommitStackDeploymentResult{}, err
	}

	var insertedRev *StackRevisionRecord
	dep := in.Deployment
	dep.StackID = in.StackID

	if in.InsertRevision != nil {
		var nextNum int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT COALESCE(MAX(revision_number), 0) + 1 FROM stacks_revisions WHERE stack_id=?`,
			in.StackID,
		).Scan(&nextNum); err != nil {
			return CommitStackDeploymentResult{}, err
		}
		rev := *in.InsertRevision
		rev.StackID = in.StackID
		rev.RevisionNumber = nextNum
		rev.InjectedSecretKeysJSON = encodeStringSliceJSON(rev.InjectedSecretKeys, rev.InjectedSecretKeysJSON)
		rev.InjectedSecretKeys = decodeStringSliceJSON(rev.InjectedSecretKeysJSON)
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO stacks_revisions (`+stackRevColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			rev.ID,
			rev.StackID,
			rev.RevisionNumber,
			rev.ComposeText,
			rev.NormalizedSHA256,
			rev.EnvSHA256,
			rev.EnvScrubbedPreview,
			rev.InjectedSecretKeysJSON,
			rev.RequiredAutonomyTier,
			rev.CreatedBy,
			rev.CreatedAt,
		); err != nil {
			if isSQLiteUniqueErr(err) {
				return CommitStackDeploymentResult{}, ErrConflict
			}
			return CommitStackDeploymentResult{}, err
		}
		insertedRev = &rev
		if dep.RevisionID == "" {
			dep.RevisionID = rev.ID
		}
	}

	if in.ActiveRevisionID != nil || in.CurrentStatus != nil || in.StatusReason != nil {
		if in.ActiveRevisionID != nil {
			def.ActiveRevisionID = *in.ActiveRevisionID
		}
		if in.CurrentStatus != nil {
			def.CurrentStatus = *in.CurrentStatus
		}
		if in.StatusReason != nil {
			def.StatusReason = *in.StatusReason
		}
		if in.UpdatedAt != "" {
			def.UpdatedAt = in.UpdatedAt
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE stacks_definitions SET active_revision_id=?, current_status=?, status_reason=?, updated_at=? WHERE id=?`,
			def.ActiveRevisionID,
			def.CurrentStatus,
			def.StatusReason,
			def.UpdatedAt,
			in.StackID,
		); err != nil {
			return CommitStackDeploymentResult{}, err
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO stacks_deployments (`+stackDeployColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		dep.ID,
		dep.StackID,
		dep.RevisionID,
		dep.Action,
		dep.Status,
		dep.Actor,
		dep.AutonomyTier,
		dep.ApprovalID,
		dep.CheckpointID,
		boolToInt(dep.EnvChanged),
		dep.Summary,
		dep.ErrorClass,
		dep.CreatedAt,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return CommitStackDeploymentResult{}, ErrConflict
		}
		return CommitStackDeploymentResult{}, err
	}

	if err := pruneStackRevisionsTx(ctx, tx, in.StackID, def.ActiveRevisionID); err != nil {
		return CommitStackDeploymentResult{}, err
	}
	if _, err := tx.ExecContext(
		ctx,
		`DELETE FROM stacks_deployments
		 WHERE stack_id=?
		   AND id NOT IN (
		       SELECT id FROM stacks_deployments
		       WHERE stack_id=?
		       ORDER BY created_at DESC, rowid DESC
		       LIMIT ?
		   )`,
		in.StackID,
		in.StackID,
		MaxDeploymentsPerStack,
	); err != nil {
		return CommitStackDeploymentResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return CommitStackDeploymentResult{}, err
	}
	return CommitStackDeploymentResult{
		Definition: def,
		Revision:   insertedRev,
		Deployment: dep,
	}, nil
}

func pruneStackRevisionsTx(ctx context.Context, tx *sql.Tx, stackID, activeRevID string) error {
	if activeRevID != "" {
		var exists int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT count(*) FROM stacks_revisions WHERE stack_id=? AND id=?`,
			stackID,
			activeRevID,
		).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			keepOthers := MaxRevisionsPerStack - 1
			_, err := tx.ExecContext(
				ctx,
				`DELETE FROM stacks_revisions
				 WHERE stack_id=?
				   AND id != ?
				   AND id NOT IN (
				       SELECT id FROM stacks_revisions
				       WHERE stack_id=? AND id != ?
				       ORDER BY revision_number DESC
				       LIMIT ?
				   )`,
				stackID,
				activeRevID,
				stackID,
				activeRevID,
				keepOthers,
			)
			return err
		}
	}
	_, err := tx.ExecContext(
		ctx,
		`DELETE FROM stacks_revisions
		 WHERE stack_id=?
		   AND id NOT IN (
		       SELECT id FROM stacks_revisions
		       WHERE stack_id=?
		       ORDER BY revision_number DESC
		       LIMIT ?
		   )`,
		stackID,
		stackID,
		MaxRevisionsPerStack,
	)
	return err
}

// GetStackRevision returns a single stack revision scoped to stackID or ErrNotFound.
func (s *Store) GetStackRevision(ctx context.Context, stackID, revisionID string) (StackRevisionRecord, error) {
	rec, err := scanStackRevision(s.reader.QueryRowContext(
		ctx,
		`SELECT `+stackRevColumns+` FROM stacks_revisions WHERE stack_id=? AND id=?`,
		stackID,
		revisionID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return StackRevisionRecord{}, ErrNotFound
	}
	return rec, err
}

// ListStackRevisions returns revisions for stackID newest first (revision_number DESC),
// bounded to 1..500 rows (always returning a non-nil slice).
func (s *Store) ListStackRevisions(ctx context.Context, stackID string, limit int) ([]StackRevisionRecord, error) {
	lim := clampStacksListLimit(limit)
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+stackRevColumns+` FROM stacks_revisions WHERE stack_id=? ORDER BY revision_number DESC LIMIT ?`,
		stackID,
		lim,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []StackRevisionRecord{}
	for rows.Next() {
		rec, scanErr := scanStackRevision(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListStackDeployments returns deployments for stackID newest first (created_at DESC, rowid DESC),
// bounded to 1..500 rows (always returning a non-nil slice).
func (s *Store) ListStackDeployments(ctx context.Context, stackID string, limit int) ([]StackDeploymentRecord, error) {
	lim := clampStacksListLimit(limit)
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+stackDeployColumns+` FROM stacks_deployments WHERE stack_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		stackID,
		lim,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []StackDeploymentRecord{}
	for rows.Next() {
		rec, scanErr := scanStackDeployment(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
