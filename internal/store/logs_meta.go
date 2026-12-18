package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxLogSavedQueries caps total persisted saved log queries in Core SQLite.
	MaxLogSavedQueries = 200
	// MaxLogBookmarks caps total persisted log stream bookmarks in Core SQLite.
	MaxLogBookmarks = 200
)

// LogSavedQueryRecord represents a persisted log_saved_queries row (ADR-029).
// It never stores raw log lines, cursors, or Vault secrets.
type LogSavedQueryRecord struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Level      string `json:"level"`
	Contains   string `json:"contains"`
	LimitLines int    `json:"limit_lines"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// LogBookmarkRecord represents a persisted log_stream_bookmarks row (ADR-029).
// It never stores raw log lines, cursors, or Vault secrets.
type LogBookmarkRecord struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Target    string `json:"target"`
	AnchorTS  string `json:"anchor_ts"`
	Note      string `json:"note"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
}

const logSavedQueryColumns = `id,name,source,target,level,contains,limit_lines,created_by,created_at,updated_at`

const logBookmarkColumns = `id,name,source,target,anchor_ts,note,created_by,created_at`

func scanLogSavedQuery(row rowScanner) (LogSavedQueryRecord, error) {
	var rec LogSavedQueryRecord
	if err := row.Scan(
		&rec.ID,
		&rec.Name,
		&rec.Source,
		&rec.Target,
		&rec.Level,
		&rec.Contains,
		&rec.LimitLines,
		&rec.CreatedBy,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return LogSavedQueryRecord{}, err
	}
	return rec, nil
}

func scanLogBookmark(row rowScanner) (LogBookmarkRecord, error) {
	var rec LogBookmarkRecord
	if err := row.Scan(
		&rec.ID,
		&rec.Name,
		&rec.Source,
		&rec.Target,
		&rec.AnchorTS,
		&rec.Note,
		&rec.CreatedBy,
		&rec.CreatedAt,
	); err != nil {
		return LogBookmarkRecord{}, err
	}
	return rec, nil
}

// InsertLogSavedQuery inserts a saved log query while enforcing the atomic 200-query ceiling.
func (s *Store) InsertLogSavedQuery(ctx context.Context, rec LogSavedQueryRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM log_saved_queries`).Scan(&count); err != nil {
		return err
	}
	if count >= MaxLogSavedQueries {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO log_saved_queries (`+logSavedQueryColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.Name,
		rec.Source,
		rec.Target,
		rec.Level,
		rec.Contains,
		rec.LimitLines,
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

// UpdateLogSavedQuery updates mutable fields on an existing saved log query, preserving created_by and created_at.
func (s *Store) UpdateLogSavedQuery(ctx context.Context, rec LogSavedQueryRecord) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE log_saved_queries
		 SET name=?, source=?, target=?, level=?, contains=?, limit_lines=?, updated_at=?
		 WHERE id=?`,
		rec.Name,
		rec.Source,
		rec.Target,
		rec.Level,
		rec.Contains,
		rec.LimitLines,
		rec.UpdatedAt,
		rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// GetLogSavedQuery fetches a single saved log query by ID.
func (s *Store) GetLogSavedQuery(ctx context.Context, id string) (LogSavedQueryRecord, error) {
	rec, err := scanLogSavedQuery(s.reader.QueryRowContext(
		ctx,
		`SELECT `+logSavedQueryColumns+` FROM log_saved_queries WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return LogSavedQueryRecord{}, ErrNotFound
	}
	return rec, err
}

// ListLogSavedQueries returns all saved log queries ordered deterministically by ID ascending.
func (s *Store) ListLogSavedQueries(ctx context.Context) ([]LogSavedQueryRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+logSavedQueryColumns+` FROM log_saved_queries ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []LogSavedQueryRecord{}
	for rows.Next() {
		rec, scanErr := scanLogSavedQuery(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteLogSavedQuery removes a saved log query by ID.
func (s *Store) DeleteLogSavedQuery(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM log_saved_queries WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// InsertLogBookmark inserts a log stream bookmark while enforcing the atomic 200-bookmark ceiling.
func (s *Store) InsertLogBookmark(ctx context.Context, rec LogBookmarkRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM log_stream_bookmarks`).Scan(&count); err != nil {
		return err
	}
	if count >= MaxLogBookmarks {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO log_stream_bookmarks (`+logBookmarkColumns+`) VALUES (?,?,?,?,?,?,?,?)`,
		rec.ID,
		rec.Name,
		rec.Source,
		rec.Target,
		rec.AnchorTS,
		rec.Note,
		rec.CreatedBy,
		rec.CreatedAt,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// GetLogBookmark fetches a single log stream bookmark by ID.
func (s *Store) GetLogBookmark(ctx context.Context, id string) (LogBookmarkRecord, error) {
	rec, err := scanLogBookmark(s.reader.QueryRowContext(
		ctx,
		`SELECT `+logBookmarkColumns+` FROM log_stream_bookmarks WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return LogBookmarkRecord{}, ErrNotFound
	}
	return rec, err
}

// ListLogBookmarks returns all persisted log stream bookmarks ordered by anchor_ts descending, then ID ascending.
func (s *Store) ListLogBookmarks(ctx context.Context) ([]LogBookmarkRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+logBookmarkColumns+` FROM log_stream_bookmarks ORDER BY julianday(anchor_ts) DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []LogBookmarkRecord{}
	for rows.Next() {
		rec, scanErr := scanLogBookmark(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteLogBookmark removes a log stream bookmark by ID.
func (s *Store) DeleteLogBookmark(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM log_stream_bookmarks WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListVaultScopesByPurpose enumerates distinct vault_entries scopes for purpose in ascending order without exposing ciphertext.
func (s *Store) ListVaultScopesByPurpose(ctx context.Context, purpose string) ([]string, error) {
	cleanPurpose := strings.TrimSpace(purpose)
	if cleanPurpose == "" {
		return []string{}, nil
	}
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT DISTINCT scope FROM vault_entries WHERE purpose = ? ORDER BY scope ASC`,
		cleanPurpose,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var scope string
		if scanErr := rows.Scan(&scope); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, scope)
	}
	return out, rows.Err()
}
