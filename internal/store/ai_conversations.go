package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// MaxAIConversations caps total persisted AI conversations in Core SQLite.
	MaxAIConversations = 500
	// MaxAIMessagesPerConversation caps total persisted messages retained per conversation query.
	MaxAIMessagesPerConversation = 500

	defaultAIListLimit = 100
	maxAIListLimit     = 500
)

// AIToolCallRecord captures a scrubbed tool-call entry stored inside ai_messages.tool_calls_json.
type AIToolCallRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// AIConversationRecord represents a persisted ai_conversations row (ADR-030).
type AIConversationRecord struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Title     string `json:"title"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// AIMessageRecord represents a persisted scrubbed ai_messages row (ADR-030).
type AIMessageRecord struct {
	ID             int64              `json:"id"`
	ConversationID string             `json:"conversation_id"`
	Role           string             `json:"role"`
	Content        string             `json:"content"`
	ToolCalls      []AIToolCallRecord `json:"tool_calls"`
	ProviderID     string             `json:"provider_id,omitempty"`
	Model          string             `json:"model,omitempty"`
	RedactedCount  int                `json:"redacted_count"`
	CreatedAt      string             `json:"created_at"`
}

const (
	aiConversationColumns = `id,project_id,title,created_by,created_at,updated_at`
	aiMessageColumns      = `id,conversation_id,role,content,tool_calls_json,provider_id,model,redacted_count,created_at`
)

func clampAIListLimit(limit int) int {
	if limit <= 0 {
		return defaultAIListLimit
	}
	if limit > maxAIListLimit {
		return maxAIListLimit
	}
	return limit
}

func scanAIConversation(row rowScanner) (AIConversationRecord, error) {
	var rec AIConversationRecord
	if err := row.Scan(
		&rec.ID,
		&rec.ProjectID,
		&rec.Title,
		&rec.CreatedBy,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return AIConversationRecord{}, err
	}
	return rec, nil
}

func scanAIMessage(row rowScanner) (AIMessageRecord, error) {
	var rec AIMessageRecord
	var callsJSON string
	if err := row.Scan(
		&rec.ID,
		&rec.ConversationID,
		&rec.Role,
		&rec.Content,
		&callsJSON,
		&rec.ProviderID,
		&rec.Model,
		&rec.RedactedCount,
		&rec.CreatedAt,
	); err != nil {
		return AIMessageRecord{}, err
	}
	rec.ToolCalls = []AIToolCallRecord{}
	if trimmed := strings.TrimSpace(callsJSON); trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &rec.ToolCalls); err != nil {
			return AIMessageRecord{}, err
		}
		if rec.ToolCalls == nil {
			rec.ToolCalls = []AIToolCallRecord{}
		}
	}
	return rec, nil
}

// InsertAIConversation inserts a new conversation while enforcing the atomic 500-conversation ceiling.
func (s *Store) InsertAIConversation(ctx context.Context, rec AIConversationRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ai_conversations`).Scan(&count); err != nil {
		return err
	}
	if count >= MaxAIConversations {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO ai_conversations (`+aiConversationColumns+`) VALUES (?,?,?,?,?,?)`,
		rec.ID,
		rec.ProjectID,
		rec.Title,
		rec.CreatedBy,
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

// EnsureAIConversation returns an existing conversation by ID or inserts rec atomically (respecting MaxAIConversations).
func (s *Store) EnsureAIConversation(ctx context.Context, rec AIConversationRecord) (AIConversationRecord, bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return AIConversationRecord{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanAIConversation(tx.QueryRowContext(
		ctx,
		`SELECT `+aiConversationColumns+` FROM ai_conversations WHERE id=?`,
		rec.ID,
	))
	if err == nil {
		return existing, false, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return AIConversationRecord{}, false, err
	}

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ai_conversations`).Scan(&count); err != nil {
		return AIConversationRecord{}, false, err
	}
	if count >= MaxAIConversations {
		return AIConversationRecord{}, false, ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO ai_conversations (`+aiConversationColumns+`) VALUES (?,?,?,?,?,?)`,
		rec.ID,
		rec.ProjectID,
		rec.Title,
		rec.CreatedBy,
		rec.CreatedAt,
		rec.UpdatedAt,
	); err != nil {
		return AIConversationRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return AIConversationRecord{}, false, err
	}
	return rec, true, nil
}

// GetAIConversation fetches a single conversation by ID.
func (s *Store) GetAIConversation(ctx context.Context, id string) (AIConversationRecord, error) {
	rec, err := scanAIConversation(s.reader.QueryRowContext(
		ctx,
		`SELECT `+aiConversationColumns+` FROM ai_conversations WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AIConversationRecord{}, ErrNotFound
	}
	return rec, err
}

// ListAIConversations returns conversations ordered by updated_at descending, optionally filtered by projectID.
func (s *Store) ListAIConversations(ctx context.Context, projectID string, limit int) ([]AIConversationRecord, error) {
	lim := clampAIListLimit(limit)
	cleanProj := strings.TrimSpace(projectID)

	var (
		rows *sql.Rows
		err  error
	)
	if cleanProj == "" {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+aiConversationColumns+` FROM ai_conversations ORDER BY julianday(updated_at) DESC, id ASC LIMIT ?`,
			lim,
		)
	} else {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+aiConversationColumns+` FROM ai_conversations WHERE project_id=? ORDER BY julianday(updated_at) DESC, id ASC LIMIT ?`,
			cleanProj,
			lim,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AIConversationRecord{}
	for rows.Next() {
		rec, scanErr := scanAIConversation(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpdateAIConversationTitle updates the title and updated_at timestamp of an existing conversation.
func (s *Store) UpdateAIConversationTitle(ctx context.Context, id, title, updatedAt string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE ai_conversations SET title=?, updated_at=? WHERE id=?`,
		title,
		updatedAt,
		id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteAIConversation deletes a conversation and cascades removal of all child ai_messages rows.
func (s *Store) DeleteAIConversation(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM ai_conversations WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// InsertAIMessage appends a scrubbed message to an existing conversation and bumps its updated_at atomically.
func (s *Store) InsertAIMessage(ctx context.Context, rec AIMessageRecord) (AIMessageRecord, error) {
	calls := rec.ToolCalls
	if calls == nil {
		calls = []AIToolCallRecord{}
	}
	callsBytes, err := json.Marshal(calls)
	if err != nil {
		return AIMessageRecord{}, err
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return AIMessageRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(
		ctx,
		`SELECT count(*) FROM ai_conversations WHERE id=?`,
		rec.ConversationID,
	).Scan(&exists); err != nil {
		return AIMessageRecord{}, err
	}
	if exists == 0 {
		return AIMessageRecord{}, ErrNotFound
	}

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO ai_messages (conversation_id,role,content,tool_calls_json,provider_id,model,redacted_count,created_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		rec.ConversationID,
		rec.Role,
		rec.Content,
		string(callsBytes),
		rec.ProviderID,
		rec.Model,
		rec.RedactedCount,
		rec.CreatedAt,
	)
	if err != nil {
		return AIMessageRecord{}, err
	}
	msgID, _ := res.LastInsertId()

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE ai_conversations SET updated_at=? WHERE id=?`,
		rec.CreatedAt,
		rec.ConversationID,
	); err != nil {
		return AIMessageRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return AIMessageRecord{}, err
	}
	rec.ID = msgID
	rec.ToolCalls = calls
	return rec, nil
}

// ListAIMessages returns up to limit (clamped 1..500) of the most recent messages in chronological (id ASC) order.
func (s *Store) ListAIMessages(ctx context.Context, conversationID string, limit int) ([]AIMessageRecord, error) {
	lim := clampAIListLimit(limit)
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+aiMessageColumns+` FROM (
			SELECT `+aiMessageColumns+` FROM ai_messages WHERE conversation_id=? ORDER BY id DESC LIMIT ?
		 ) ORDER BY id ASC`,
		conversationID,
		lim,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AIMessageRecord{}
	for rows.Next() {
		rec, scanErr := scanAIMessage(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
