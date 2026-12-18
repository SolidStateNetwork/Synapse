package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// MaxAIMCPKeys caps total persisted MCP API key hash records in Core SQLite.
	MaxAIMCPKeys = 200
)

// AIProviderUsageRecord represents a secret-free ai_provider_usage row (ADR-030).
// Prompts, provider API keys, and raw upstream errors are never persisted here.
type AIProviderUsageRecord struct {
	ID               int64   `json:"id"`
	ConversationID   string  `json:"conversation_id,omitempty"`
	Scope            string  `json:"scope"`
	ProviderID       string  `json:"provider_id"`
	ProviderKind     string  `json:"provider_kind"`
	Model            string  `json:"model"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	ErrorClass       string  `json:"error_class,omitempty"`
	RecordedAt       string  `json:"recorded_at"`
}

// AIUsageSummary aggregates tokens, USD cost estimate, and request count over a rolling window.
type AIUsageSummary struct {
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	RequestCount     int64   `json:"request_count"`
}

// AIBudgetRecord represents a persisted ai_budgets row. Zero values mean unlimited for that dimension.
type AIBudgetRecord struct {
	Scope             string  `json:"scope"`
	MaxTokensDaily    int64   `json:"max_tokens_daily"`
	MaxCostUSDDaily   float64 `json:"max_cost_usd_daily"`
	MaxRequestsPerMin int     `json:"max_requests_per_min"`
	Enabled           bool    `json:"enabled"`
	UpdatedAt         string  `json:"updated_at"`
}

// AIMCPKeyRecord represents a persisted ai_mcp_keys row storing ONLY the SHA-256 hex digest.
// KeyHashSHA256 is excluded from JSON serialization so neither keys nor hashes leak on read APIs.
type AIMCPKeyRecord struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	KeyHashSHA256 string   `json:"-"`
	Scopes        []string `json:"scopes"`
	CreatedBy     string   `json:"created_by"`
	ExpiresAt     *string  `json:"expires_at,omitempty"`
	RevokedAt     *string  `json:"revoked_at,omitempty"`
	LastUsedAt    *string  `json:"last_used_at,omitempty"`
	CreatedAt     string   `json:"created_at"`
}

const (
	aiUsageColumns  = `id,conversation_id,scope,provider_id,provider_kind,model,prompt_tokens,completion_tokens,total_tokens,estimated_cost_usd,error_class,recorded_at`
	aiBudgetColumns = `scope,max_tokens_daily,max_cost_usd_daily,max_requests_per_min,enabled,updated_at`
	aiMCPKeyColumns = `id,label,key_hash_sha256,scopes_json,created_by,expires_at,revoked_at,last_used_at,created_at`
)

func scanAIUsage(row rowScanner) (AIProviderUsageRecord, error) {
	var rec AIProviderUsageRecord
	err := row.Scan(
		&rec.ID,
		&rec.ConversationID,
		&rec.Scope,
		&rec.ProviderID,
		&rec.ProviderKind,
		&rec.Model,
		&rec.PromptTokens,
		&rec.CompletionTokens,
		&rec.TotalTokens,
		&rec.EstimatedCostUSD,
		&rec.ErrorClass,
		&rec.RecordedAt,
	)
	return rec, err
}

func scanAIBudget(row rowScanner) (AIBudgetRecord, error) {
	var rec AIBudgetRecord
	var enabledInt int
	if err := row.Scan(
		&rec.Scope,
		&rec.MaxTokensDaily,
		&rec.MaxCostUSDDaily,
		&rec.MaxRequestsPerMin,
		&enabledInt,
		&rec.UpdatedAt,
	); err != nil {
		return AIBudgetRecord{}, err
	}
	rec.Enabled = enabledInt != 0
	return rec, nil
}

func scanAIMCPKey(row rowScanner) (AIMCPKeyRecord, error) {
	var rec AIMCPKeyRecord
	var scopesJSON string
	var expiresAt, revokedAt, lastUsedAt sql.NullString
	if err := row.Scan(
		&rec.ID,
		&rec.Label,
		&rec.KeyHashSHA256,
		&scopesJSON,
		&rec.CreatedBy,
		&expiresAt,
		&revokedAt,
		&lastUsedAt,
		&rec.CreatedAt,
	); err != nil {
		return AIMCPKeyRecord{}, err
	}
	if err := decodeNonNilStringSlice(scopesJSON, &rec.Scopes); err != nil {
		return AIMCPKeyRecord{}, err
	}
	if expiresAt.Valid {
		v := expiresAt.String
		rec.ExpiresAt = &v
	}
	if revokedAt.Valid {
		v := revokedAt.String
		rec.RevokedAt = &v
	}
	if lastUsedAt.Valid {
		v := lastUsedAt.String
		rec.LastUsedAt = &v
	}
	return rec, nil
}

// InsertAIProviderUsage records a sanitized token, cost, and error_class accounting row.
func (s *Store) InsertAIProviderUsage(ctx context.Context, rec AIProviderUsageRecord) (AIProviderUsageRecord, error) {
	res, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO ai_provider_usage (
			conversation_id,scope,provider_id,provider_kind,model,
			prompt_tokens,completion_tokens,total_tokens,estimated_cost_usd,error_class,recorded_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ConversationID,
		rec.Scope,
		rec.ProviderID,
		rec.ProviderKind,
		rec.Model,
		rec.PromptTokens,
		rec.CompletionTokens,
		rec.TotalTokens,
		rec.EstimatedCostUSD,
		rec.ErrorClass,
		rec.RecordedAt,
	)
	if err != nil {
		return AIProviderUsageRecord{}, err
	}
	rec.ID, _ = res.LastInsertId()
	return rec, nil
}

// ListAIProviderUsage returns newest usage records first, bounded to 1..500, optionally filtered by scope.
func (s *Store) ListAIProviderUsage(ctx context.Context, scope string, limit int) ([]AIProviderUsageRecord, error) {
	lim := clampAIListLimit(limit)
	cleanScope := strings.TrimSpace(scope)

	var (
		rows *sql.Rows
		err  error
	)
	if cleanScope == "" {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+aiUsageColumns+` FROM ai_provider_usage ORDER BY julianday(recorded_at) DESC, id DESC LIMIT ?`,
			lim,
		)
	} else {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+aiUsageColumns+` FROM ai_provider_usage WHERE scope=? ORDER BY julianday(recorded_at) DESC, id DESC LIMIT ?`,
			cleanScope,
			lim,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AIProviderUsageRecord{}
	for rows.Next() {
		rec, scanErr := scanAIUsage(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// SumAIUsageSince aggregates tokens, estimated USD cost, and request count with recorded_at >= sinceUTC.
// Passing scope "" or "global" aggregates across all scopes.
func (s *Store) SumAIUsageSince(ctx context.Context, scope, sinceUTC string) (AIUsageSummary, error) {
	cleanScope := strings.TrimSpace(scope)
	var sum AIUsageSummary
	var row *sql.Row
	if cleanScope == "" || cleanScope == "global" {
		row = s.reader.QueryRowContext(
			ctx,
			`SELECT
				COALESCE(SUM(prompt_tokens), 0),
				COALESCE(SUM(completion_tokens), 0),
				COALESCE(SUM(total_tokens), 0),
				COALESCE(SUM(estimated_cost_usd), 0.0),
				COUNT(*)
			 FROM ai_provider_usage
			 WHERE julianday(recorded_at) >= julianday(?)`,
			sinceUTC,
		)
	} else {
		row = s.reader.QueryRowContext(
			ctx,
			`SELECT
				COALESCE(SUM(prompt_tokens), 0),
				COALESCE(SUM(completion_tokens), 0),
				COALESCE(SUM(total_tokens), 0),
				COALESCE(SUM(estimated_cost_usd), 0.0),
				COUNT(*)
			 FROM ai_provider_usage
			 WHERE scope=? AND julianday(recorded_at) >= julianday(?)`,
			cleanScope,
			sinceUTC,
		)
	}
	err := row.Scan(
		&sum.PromptTokens,
		&sum.CompletionTokens,
		&sum.TotalTokens,
		&sum.EstimatedCostUSD,
		&sum.RequestCount,
	)
	return sum, err
}

// UpsertAIBudget inserts or updates a budget/rate-limit policy row keyed by scope.
func (s *Store) UpsertAIBudget(ctx context.Context, rec AIBudgetRecord) error {
	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}
	_, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO ai_budgets (`+aiBudgetColumns+`) VALUES (?,?,?,?,?,?)
		 ON CONFLICT(scope) DO UPDATE SET
			max_tokens_daily=excluded.max_tokens_daily,
			max_cost_usd_daily=excluded.max_cost_usd_daily,
			max_requests_per_min=excluded.max_requests_per_min,
			enabled=excluded.enabled,
			updated_at=excluded.updated_at`,
		rec.Scope,
		rec.MaxTokensDaily,
		rec.MaxCostUSDDaily,
		rec.MaxRequestsPerMin,
		enabledInt,
		rec.UpdatedAt,
	)
	return err
}

// GetAIBudget fetches a single AI budget row by scope.
func (s *Store) GetAIBudget(ctx context.Context, scope string) (AIBudgetRecord, error) {
	rec, err := scanAIBudget(s.reader.QueryRowContext(
		ctx,
		`SELECT `+aiBudgetColumns+` FROM ai_budgets WHERE scope=?`,
		scope,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AIBudgetRecord{}, ErrNotFound
	}
	return rec, err
}

// ListAIBudgets returns all persisted AI budgets ordered deterministically by scope ascending.
func (s *Store) ListAIBudgets(ctx context.Context) ([]AIBudgetRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+aiBudgetColumns+` FROM ai_budgets ORDER BY scope ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AIBudgetRecord{}
	for rows.Next() {
		rec, scanErr := scanAIBudget(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteAIBudget deletes an AI budget row by scope.
func (s *Store) DeleteAIBudget(ctx context.Context, scope string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM ai_budgets WHERE scope=?`, scope)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// InsertAIMCPKey persists a SHA-256 hashed MCP key record while enforcing MaxAIMCPKeys atomically.
func (s *Store) InsertAIMCPKey(ctx context.Context, rec AIMCPKeyRecord) error {
	scopes := rec.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	scopesBytes, err := json.Marshal(scopes)
	if err != nil {
		return err
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ai_mcp_keys`).Scan(&count); err != nil {
		return err
	}
	if count >= MaxAIMCPKeys {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO ai_mcp_keys (`+aiMCPKeyColumns+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.Label,
		rec.KeyHashSHA256,
		string(scopesBytes),
		rec.CreatedBy,
		rec.ExpiresAt,
		rec.RevokedAt,
		rec.LastUsedAt,
		rec.CreatedAt,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// GetAIMCPKey fetches a single MCP key metadata row by ID.
func (s *Store) GetAIMCPKey(ctx context.Context, id string) (AIMCPKeyRecord, error) {
	rec, err := scanAIMCPKey(s.reader.QueryRowContext(
		ctx,
		`SELECT `+aiMCPKeyColumns+` FROM ai_mcp_keys WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AIMCPKeyRecord{}, ErrNotFound
	}
	return rec, err
}

// GetAIMCPKeyByHash fetches a single MCP key row by its 64-char lowercase SHA-256 hex digest.
func (s *Store) GetAIMCPKeyByHash(ctx context.Context, keyHashSHA256 string) (AIMCPKeyRecord, error) {
	rec, err := scanAIMCPKey(s.reader.QueryRowContext(
		ctx,
		`SELECT `+aiMCPKeyColumns+` FROM ai_mcp_keys WHERE key_hash_sha256=?`,
		keyHashSHA256,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AIMCPKeyRecord{}, ErrNotFound
	}
	return rec, err
}

// ListAIMCPKeys returns all MCP key records ordered newest first (created_at DESC, id ASC).
func (s *Store) ListAIMCPKeys(ctx context.Context) ([]AIMCPKeyRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+aiMCPKeyColumns+` FROM ai_mcp_keys ORDER BY julianday(created_at) DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AIMCPKeyRecord{}
	for rows.Next() {
		rec, scanErr := scanAIMCPKey(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// TouchAIMCPKey records the most recent successful verification timestamp for an MCP key.
func (s *Store) TouchAIMCPKey(ctx context.Context, id, lastUsedAt string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE ai_mcp_keys SET last_used_at=? WHERE id=?`,
		lastUsedAt,
		id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// RevokeAIMCPKey permanently marks an MCP key revoked, preserving the initial revoked_at timestamp.
func (s *Store) RevokeAIMCPKey(ctx context.Context, id, revokedAt string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE ai_mcp_keys SET revoked_at=COALESCE(revoked_at, ?) WHERE id=?`,
		revokedAt,
		id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
