package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrCapacityExceeded is returned when an insert or import would exceed a configured row ceiling.
var ErrCapacityExceeded = errors.New("store: capacity limit exceeded")

// WidgetItemRecord is a persisted widgets_items row (ADR-012, ADR-026). It never holds credentials.
type WidgetItemRecord struct {
	ID                  string    `json:"id"`
	TenantID            string    `json:"tenant_id"`
	Title               string    `json:"title"`
	URL                 string    `json:"url"`
	Icon                string    `json:"icon"`
	Category            string    `json:"category"`
	SortOrder           int       `json:"sort_order"`
	OpenMode            string    `json:"open_mode"`
	AuthHint            string    `json:"auth_hint"`
	CheckKind           string    `json:"check_kind"`
	CheckURL            string    `json:"check_url"`
	CheckExpectedStatus int       `json:"check_expected_status"`
	CheckTimeoutMS      int       `json:"check_timeout_ms"`
	CheckIntervalS      int       `json:"check_interval_s"`
	Roles               []string  `json:"roles"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// WidgetPingRecord is a persisted widgets_ping_cache row holding the last reachability result of a tile.
type WidgetPingRecord struct {
	ItemID       string `json:"item_id"`
	State        string `json:"state"`
	HTTPStatus   int    `json:"http_status"`
	LatencyMS    int64  `json:"latency_ms"`
	ErrorClass   string `json:"error_class"`
	CheckedAt    string `json:"checked_at"`
	LastChangeAt string `json:"last_change_at"`
}

const widgetItemColumns = `id, tenant_id, title, url, icon, category, sort_order, open_mode, auth_hint,
	check_kind, check_url, check_expected_status, check_timeout_ms, check_interval_s, roles_json, created_at, updated_at`

func scanWidgetItem(row rowScanner) (WidgetItemRecord, error) {
	var rec WidgetItemRecord
	var rolesJSON, createdStr, updatedStr string
	if err := row.Scan(&rec.ID, &rec.TenantID, &rec.Title, &rec.URL, &rec.Icon, &rec.Category, &rec.SortOrder,
		&rec.OpenMode, &rec.AuthHint, &rec.CheckKind, &rec.CheckURL, &rec.CheckExpectedStatus,
		&rec.CheckTimeoutMS, &rec.CheckIntervalS, &rolesJSON, &createdStr, &updatedStr); err != nil {
		return WidgetItemRecord{}, err
	}
	rec.Roles = []string{}
	if strings.TrimSpace(rolesJSON) != "" {
		_ = json.Unmarshal([]byte(rolesJSON), &rec.Roles)
		if rec.Roles == nil {
			rec.Roles = []string{}
		}
	}
	rec.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	rec.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return rec, nil
}

func widgetItemArgs(rec WidgetItemRecord) ([]any, error) {
	roles := rec.Roles
	if roles == nil {
		roles = []string{}
	}
	rolesJSON, err := json.Marshal(roles)
	if err != nil {
		return nil, err
	}
	tenant := strings.TrimSpace(rec.TenantID)
	if tenant == "" {
		tenant = "default"
	}
	return []any{
		rec.ID, tenant, rec.Title, rec.URL, rec.Icon, rec.Category, rec.SortOrder, rec.OpenMode, rec.AuthHint,
		rec.CheckKind, rec.CheckURL, rec.CheckExpectedStatus, rec.CheckTimeoutMS, rec.CheckIntervalS,
		string(rolesJSON), rec.CreatedAt.UTC().Format(time.RFC3339Nano), rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}, nil
}

const insertWidgetItemSQL = `INSERT INTO widgets_items (` + widgetItemColumns + `)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

const upsertWidgetItemSQL = insertWidgetItemSQL + `
	ON CONFLICT(id) DO UPDATE SET
		title = excluded.title, url = excluded.url, icon = excluded.icon, category = excluded.category,
		sort_order = excluded.sort_order, open_mode = excluded.open_mode, auth_hint = excluded.auth_hint,
		check_kind = excluded.check_kind, check_url = excluded.check_url,
		check_expected_status = excluded.check_expected_status, check_timeout_ms = excluded.check_timeout_ms,
		check_interval_s = excluded.check_interval_s, roles_json = excluded.roles_json,
		updated_at = excluded.updated_at`

// InsertWidgetItem inserts a new tile, failing with ErrConflict on duplicate IDs and ErrCapacityExceeded
// when maxTotal (> 0) tiles already exist.
func (s *Store) InsertWidgetItem(ctx context.Context, rec WidgetItemRecord, maxTotal int) error {
	args, err := widgetItemArgs(rec)
	if err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if maxTotal > 0 {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM widgets_items`).Scan(&count); err != nil {
			return err
		}
		if count >= maxTotal {
			return ErrCapacityExceeded
		}
	}
	if _, err := tx.ExecContext(ctx, insertWidgetItemSQL, args...); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return fmt.Errorf("insert widget item: %w", err)
	}
	return tx.Commit()
}

// ImportWidgetItems upserts all records atomically (all or nothing) and enforces maxTotal (> 0) afterwards.
func (s *Store) ImportWidgetItems(ctx context.Context, recs []WidgetItemRecord, maxTotal int) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, rec := range recs {
		args, argErr := widgetItemArgs(rec)
		if argErr != nil {
			return argErr
		}
		if _, execErr := tx.ExecContext(ctx, upsertWidgetItemSQL, args...); execErr != nil {
			return fmt.Errorf("import widget item: %w", execErr)
		}
	}
	if maxTotal > 0 {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM widgets_items`).Scan(&count); err != nil {
			return err
		}
		if count > maxTotal {
			return ErrCapacityExceeded
		}
	}
	return tx.Commit()
}

// UpdateWidgetItem replaces all mutable fields of an existing tile (created_at stays unchanged).
func (s *Store) UpdateWidgetItem(ctx context.Context, rec WidgetItemRecord) error {
	args, err := widgetItemArgs(rec)
	if err != nil {
		return err
	}
	res, err := s.writer.ExecContext(ctx, `UPDATE widgets_items SET
		title = ?, url = ?, icon = ?, category = ?, sort_order = ?, open_mode = ?, auth_hint = ?,
		check_kind = ?, check_url = ?, check_expected_status = ?, check_timeout_ms = ?, check_interval_s = ?,
		roles_json = ?, updated_at = ?
		WHERE id = ?`,
		args[2], args[3], args[4], args[5], args[6], args[7], args[8], args[9], args[10], args[11], args[12],
		args[13], args[14], args[16], rec.ID)
	if err != nil {
		return fmt.Errorf("update widget item: %w", err)
	}
	return requireAffected(res)
}

// DeleteWidgetItem removes a tile; its widgets_ping_cache row is removed by ON DELETE CASCADE.
func (s *Store) DeleteWidgetItem(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM widgets_items WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete widget item: %w", err)
	}
	return requireAffected(res)
}

// GetWidgetItem loads a single tile by ID.
func (s *Store) GetWidgetItem(ctx context.Context, id string) (WidgetItemRecord, error) {
	row := s.reader.QueryRowContext(ctx, `SELECT `+widgetItemColumns+` FROM widgets_items WHERE id = ?`, id)
	rec, err := scanWidgetItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return WidgetItemRecord{}, ErrNotFound
	}
	return rec, err
}

// ListWidgetItems returns all tiles ordered by category, sort_order, title, and ID.
func (s *Store) ListWidgetItems(ctx context.Context) ([]WidgetItemRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+widgetItemColumns+` FROM widgets_items
		ORDER BY category, sort_order, title, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WidgetItemRecord{}
	for rows.Next() {
		rec, scanErr := scanWidgetItem(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpsertWidgetPing stores the latest reachability result of a tile.
func (s *Store) UpsertWidgetPing(ctx context.Context, p WidgetPingRecord) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO widgets_ping_cache
		(item_id, state, http_status, latency_ms, error_class, checked_at, last_change_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id) DO UPDATE SET
			state = excluded.state, http_status = excluded.http_status, latency_ms = excluded.latency_ms,
			error_class = excluded.error_class, checked_at = excluded.checked_at,
			last_change_at = excluded.last_change_at`,
		p.ItemID, p.State, p.HTTPStatus, p.LatencyMS, p.ErrorClass, p.CheckedAt, p.LastChangeAt)
	if err != nil {
		return fmt.Errorf("upsert widget ping: %w", err)
	}
	return nil
}

// ListWidgetPings returns all cached reachability results keyed by tile ID.
func (s *Store) ListWidgetPings(ctx context.Context) (map[string]WidgetPingRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT item_id, state, http_status, latency_ms, error_class,
		checked_at, last_change_at FROM widgets_ping_cache`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]WidgetPingRecord)
	for rows.Next() {
		var p WidgetPingRecord
		if scanErr := rows.Scan(&p.ItemID, &p.State, &p.HTTPStatus, &p.LatencyMS, &p.ErrorClass,
			&p.CheckedAt, &p.LastChangeAt); scanErr != nil {
			return nil, scanErr
		}
		out[p.ItemID] = p
	}
	return out, rows.Err()
}

func requireAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
