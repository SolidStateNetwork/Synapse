package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// MaxStackDefinitions caps total persisted stack definitions in Core SQLite.
	MaxStackDefinitions = 200
	// MaxRevisionsPerStack caps retained revisions per stack (active_revision_id is never pruned).
	MaxRevisionsPerStack = 50
	// MaxDeploymentsPerStack caps retained deployment history rows per stack (FIFO).
	MaxDeploymentsPerStack = 200
	// DefaultStacksListLimit is the default page size for stacks list queries.
	DefaultStacksListLimit = 100
	// MaxStacksListLimit is the maximum page size accepted by stacks list queries.
	MaxStacksListLimit = 500

	stackDefColumns = `id,project_id,node_id,name,filename,repo_url,branch,compose_path,active_revision_id,current_status,status_reason,policy_json,non_secret_env_json,secret_keys_json,webhook_enabled,webhook_key_hash_sha256,webhook_key_prefix,source,created_at,updated_at`
)

// StackDefinitionRecord represents a secret-free, rendered_env-free, start_command-free
// row in stacks_definitions (migration 0013, ADR-034).
type StackDefinitionRecord struct {
	ID                   string            `json:"id"`
	ProjectID            string            `json:"project_id"`
	NodeID               string            `json:"node_id"`
	Name                 string            `json:"name"`
	Filename             string            `json:"filename"`
	RepoURL              string            `json:"repo_url"`
	Branch               string            `json:"branch"`
	ComposePath          string            `json:"compose_path"`
	ActiveRevisionID     string            `json:"active_revision_id"`
	CurrentStatus        string            `json:"current_status"`
	StatusReason         string            `json:"status_reason"`
	PolicyJSON           string            `json:"policy_json"`
	NonSecretEnv         map[string]string `json:"non_secret_env"`
	NonSecretEnvJSON     string            `json:"-"`
	SecretKeys           []string          `json:"secret_keys"`
	SecretKeysJSON       string            `json:"-"`
	WebhookEnabled       bool              `json:"webhook_enabled"`
	WebhookKeyHashSHA256 string            `json:"-"`
	WebhookKeyPrefix     string            `json:"webhook_key_prefix"`
	Source               string            `json:"source"`
	CreatedAt            string            `json:"created_at"`
	UpdatedAt            string            `json:"updated_at"`
}

func clampStacksListLimit(limit int) int {
	if limit <= 0 {
		return DefaultStacksListLimit
	}
	if limit > MaxStacksListLimit {
		return MaxStacksListLimit
	}
	return limit
}

func isLowerSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func encodeStringMapJSON(m map[string]string, fallback string) string {
	if m != nil {
		raw, err := json.Marshal(m)
		if err == nil {
			return string(raw)
		}
	}
	if strings.TrimSpace(fallback) != "" {
		return fallback
	}
	return "{}"
}

func decodeStringMapJSON(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return out
	}
	return parsed
}

func encodeStringSliceJSON(items []string, fallback string) string {
	if items != nil {
		raw, err := json.Marshal(items)
		if err == nil {
			return string(raw)
		}
	}
	if strings.TrimSpace(fallback) != "" {
		return fallback
	}
	return "[]"
}

func decodeStringSliceJSON(raw string) []string {
	out := []string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var parsed []string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return out
	}
	return parsed
}

func defaultIfEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func scanStackDefinition(row rowScanner) (StackDefinitionRecord, error) {
	var rec StackDefinitionRecord
	var activeRev sql.NullString
	var webhookEnabled int
	if err := row.Scan(
		&rec.ID,
		&rec.ProjectID,
		&rec.NodeID,
		&rec.Name,
		&rec.Filename,
		&rec.RepoURL,
		&rec.Branch,
		&rec.ComposePath,
		&activeRev,
		&rec.CurrentStatus,
		&rec.StatusReason,
		&rec.PolicyJSON,
		&rec.NonSecretEnvJSON,
		&rec.SecretKeysJSON,
		&webhookEnabled,
		&rec.WebhookKeyHashSHA256,
		&rec.WebhookKeyPrefix,
		&rec.Source,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return StackDefinitionRecord{}, err
	}
	if activeRev.Valid {
		rec.ActiveRevisionID = activeRev.String
	}
	rec.WebhookEnabled = webhookEnabled != 0
	rec.NonSecretEnv = decodeStringMapJSON(rec.NonSecretEnvJSON)
	rec.SecretKeys = decodeStringSliceJSON(rec.SecretKeysJSON)
	return rec, nil
}

// CreateStackDefinition inserts a new stack definition while enforcing the atomic
// MaxStackDefinitions cap and unique webhook hash collision guard.
func (s *Store) CreateStackDefinition(ctx context.Context, rec StackDefinitionRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM stacks_definitions WHERE id=?`, rec.ID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM stacks_definitions`).Scan(&total); err != nil {
		return err
	}
	if total >= MaxStackDefinitions {
		return ErrCapacityExceeded
	}
	if rec.WebhookKeyHashSHA256 != "" {
		var dup int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT count(*) FROM stacks_definitions WHERE webhook_key_hash_sha256=?`,
			rec.WebhookKeyHashSHA256,
		).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return ErrConflict
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO stacks_definitions (`+stackDefColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.ProjectID,
		rec.NodeID,
		rec.Name,
		defaultIfEmpty(rec.Filename, "compose.yaml"),
		rec.RepoURL,
		defaultIfEmpty(rec.Branch, "main"),
		defaultIfEmpty(rec.ComposePath, "compose.yaml"),
		rec.ActiveRevisionID,
		defaultIfEmpty(rec.CurrentStatus, "pending"),
		rec.StatusReason,
		defaultIfEmpty(rec.PolicyJSON, "{}"),
		encodeStringMapJSON(rec.NonSecretEnv, rec.NonSecretEnvJSON),
		encodeStringSliceJSON(rec.SecretKeys, rec.SecretKeysJSON),
		boolToInt(rec.WebhookEnabled),
		rec.WebhookKeyHashSHA256,
		rec.WebhookKeyPrefix,
		defaultIfEmpty(rec.Source, "core"),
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

// GetStackDefinition returns a single stack definition by ID or ErrNotFound.
func (s *Store) GetStackDefinition(ctx context.Context, id string) (StackDefinitionRecord, error) {
	rec, err := scanStackDefinition(s.reader.QueryRowContext(
		ctx,
		`SELECT `+stackDefColumns+` FROM stacks_definitions WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return StackDefinitionRecord{}, ErrNotFound
	}
	return rec, err
}

// UpdateStackDefinition updates mutable fields of an existing stack definition,
// checking webhook hash uniqueness against other stack IDs.
func (s *Store) UpdateStackDefinition(ctx context.Context, rec StackDefinitionRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if rec.WebhookKeyHashSHA256 != "" {
		var dup int
		if err := tx.QueryRowContext(
			ctx,
			`SELECT count(*) FROM stacks_definitions WHERE webhook_key_hash_sha256=? AND id!=?`,
			rec.WebhookKeyHashSHA256,
			rec.ID,
		).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return ErrConflict
		}
	}

	res, err := tx.ExecContext(
		ctx,
		`UPDATE stacks_definitions
		 SET project_id=?, node_id=?, name=?, filename=?, repo_url=?, branch=?, compose_path=?,
		     active_revision_id=?, current_status=?, status_reason=?, policy_json=?,
		     non_secret_env_json=?, secret_keys_json=?, webhook_enabled=?,
		     webhook_key_hash_sha256=?, webhook_key_prefix=?, source=?, updated_at=?
		 WHERE id=?`,
		rec.ProjectID,
		rec.NodeID,
		rec.Name,
		defaultIfEmpty(rec.Filename, "compose.yaml"),
		rec.RepoURL,
		defaultIfEmpty(rec.Branch, "main"),
		defaultIfEmpty(rec.ComposePath, "compose.yaml"),
		rec.ActiveRevisionID,
		defaultIfEmpty(rec.CurrentStatus, "pending"),
		rec.StatusReason,
		defaultIfEmpty(rec.PolicyJSON, "{}"),
		encodeStringMapJSON(rec.NonSecretEnv, rec.NonSecretEnvJSON),
		encodeStringSliceJSON(rec.SecretKeys, rec.SecretKeysJSON),
		boolToInt(rec.WebhookEnabled),
		rec.WebhookKeyHashSHA256,
		rec.WebhookKeyPrefix,
		defaultIfEmpty(rec.Source, "core"),
		rec.UpdatedAt,
		rec.ID,
	)
	if err != nil {
		return err
	}
	if err := requireAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateStackStatus updates only current_status, status_reason, and updated_at on a stack definition.
func (s *Store) UpdateStackStatus(ctx context.Context, id, currentStatus, statusReason, updatedAt string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE stacks_definitions SET current_status=?, status_reason=?, updated_at=? WHERE id=?`,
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

// DeleteStackDefinition deletes a stack definition, cascading its revisions and deployments.
func (s *Store) DeleteStackDefinition(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM stacks_definitions WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListStackDefinitions returns stack definitions filtered optionally by projectID and nodeID,
// bounded to 1..500 rows (always returning a non-nil slice).
func (s *Store) ListStackDefinitions(ctx context.Context, projectID, nodeID string, limit int) ([]StackDefinitionRecord, error) {
	lim := clampStacksListLimit(limit)
	clauses := []string{}
	args := []any{}
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if nodeID != "" {
		clauses = append(clauses, "node_id=?")
		args = append(args, nodeID)
	}
	query := `SELECT ` + stackDefColumns + ` FROM stacks_definitions`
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

	out := []StackDefinitionRecord{}
	for rows.Next() {
		rec, scanErr := scanStackDefinition(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// LookupStackByWebhookHash looks up an enabled webhook stack by its lowercase 64-hex SHA-256 hash.
func (s *Store) LookupStackByWebhookHash(ctx context.Context, hashSHA256 string) (StackDefinitionRecord, error) {
	if !isLowerSHA256Hex(hashSHA256) {
		return StackDefinitionRecord{}, ErrNotFound
	}
	rec, err := scanStackDefinition(s.reader.QueryRowContext(
		ctx,
		`SELECT `+stackDefColumns+` FROM stacks_definitions WHERE webhook_enabled=1 AND webhook_key_hash_sha256=?`,
		hashSHA256,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return StackDefinitionRecord{}, ErrNotFound
	}
	return rec, err
}
