package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// StatusPageRecord is a persisted status_pages row (ADR-026, shadow mode).
type StatusPageRecord struct {
	ID             string    `json:"id"`
	TenantID       string    `json:"tenant_id"`
	Slug           string    `json:"slug"`
	Title          string    `json:"title"`
	ComponentCount int       `json:"component_count"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// StatusComponentRecord is a persisted status_components row. SourceRef is internal and never published.
type StatusComponentRecord struct {
	ID            string    `json:"id"`
	PageID        string    `json:"page_id"`
	Name          string    `json:"name"`
	SortOrder     int       `json:"sort_order"`
	SourceKind    string    `json:"source_kind"`
	SourceRef     string    `json:"source_ref"`
	ManualState   string    `json:"manual_state"`
	ObservedState string    `json:"observed_state"`
	ObservedAt    string    `json:"observed_at"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// StatusIncidentRecord is a persisted status_public_incidents row.
type StatusIncidentRecord struct {
	ID         string `json:"id"`
	PageID     string `json:"page_id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Severity   string `json:"severity"`
	State      string `json:"state"`
	StartedAt  string `json:"started_at"`
	ResolvedAt string `json:"resolved_at"`
}

func fmtTS(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(raw string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, raw)
	return parsed
}

// InsertStatusPage creates a status page; duplicate IDs or slugs return ErrConflict.
func (s *Store) InsertStatusPage(ctx context.Context, p StatusPageRecord) error {
	tenant := strings.TrimSpace(p.TenantID)
	if tenant == "" {
		tenant = "default"
	}
	_, err := s.writer.ExecContext(ctx, `INSERT INTO status_pages (id, tenant_id, slug, title, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, p.ID, tenant, p.Slug, p.Title, fmtTS(p.CreatedAt), fmtTS(p.UpdatedAt))
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return fmt.Errorf("insert status page: %w", err)
	}
	return nil
}

// UpdateStatusPageTitle renames a status page.
func (s *Store) UpdateStatusPageTitle(ctx context.Context, id, title string, updatedAt time.Time) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE status_pages SET title = ?, updated_at = ? WHERE id = ?`,
		title, fmtTS(updatedAt), id)
	if err != nil {
		return fmt.Errorf("update status page: %w", err)
	}
	return requireAffected(res)
}

// DeleteStatusPage removes a page; components and incidents cascade.
func (s *Store) DeleteStatusPage(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM status_pages WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete status page: %w", err)
	}
	return requireAffected(res)
}

const statusPageSelect = `SELECT p.id, p.tenant_id, p.slug, p.title,
	(SELECT COUNT(*) FROM status_components c WHERE c.page_id = p.id), p.created_at, p.updated_at
	FROM status_pages p`

func scanStatusPage(row rowScanner) (StatusPageRecord, error) {
	var p StatusPageRecord
	var created, updated string
	if err := row.Scan(&p.ID, &p.TenantID, &p.Slug, &p.Title, &p.ComponentCount, &created, &updated); err != nil {
		return StatusPageRecord{}, err
	}
	p.CreatedAt, p.UpdatedAt = parseTS(created), parseTS(updated)
	return p, nil
}

// GetStatusPageBySlug loads a page (with its component count) by slug.
func (s *Store) GetStatusPageBySlug(ctx context.Context, slug string) (StatusPageRecord, error) {
	p, err := scanStatusPage(s.reader.QueryRowContext(ctx, statusPageSelect+` WHERE p.slug = ?`, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return StatusPageRecord{}, ErrNotFound
	}
	return p, err
}

// ListStatusPages returns all pages ordered by slug.
func (s *Store) ListStatusPages(ctx context.Context) ([]StatusPageRecord, error) {
	rows, err := s.reader.QueryContext(ctx, statusPageSelect+` ORDER BY p.slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StatusPageRecord{}
	for rows.Next() {
		p, scanErr := scanStatusPage(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

const statusComponentColumns = `id, page_id, name, sort_order, source_kind, source_ref, manual_state,
	observed_state, observed_at, created_at, updated_at`

func scanStatusComponent(row rowScanner) (StatusComponentRecord, error) {
	var c StatusComponentRecord
	var created, updated string
	if err := row.Scan(&c.ID, &c.PageID, &c.Name, &c.SortOrder, &c.SourceKind, &c.SourceRef, &c.ManualState,
		&c.ObservedState, &c.ObservedAt, &created, &updated); err != nil {
		return StatusComponentRecord{}, err
	}
	c.CreatedAt, c.UpdatedAt = parseTS(created), parseTS(updated)
	return c, nil
}

// InsertStatusComponent adds a component to a page.
func (s *Store) InsertStatusComponent(ctx context.Context, c StatusComponentRecord) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO status_components (`+statusComponentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.PageID, c.Name, c.SortOrder, c.SourceKind, c.SourceRef, c.ManualState, c.ObservedState,
		c.ObservedAt, fmtTS(c.CreatedAt), fmtTS(c.UpdatedAt))
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return fmt.Errorf("insert status component: %w", err)
	}
	return nil
}

// UpdateStatusComponent replaces the mutable fields of a component scoped to its page.
func (s *Store) UpdateStatusComponent(ctx context.Context, c StatusComponentRecord) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE status_components SET name = ?, sort_order = ?, source_kind = ?,
		source_ref = ?, manual_state = ?, updated_at = ? WHERE id = ? AND page_id = ?`,
		c.Name, c.SortOrder, c.SourceKind, c.SourceRef, c.ManualState, fmtTS(c.UpdatedAt), c.ID, c.PageID)
	if err != nil {
		return fmt.Errorf("update status component: %w", err)
	}
	return requireAffected(res)
}

// DeleteStatusComponent removes a component scoped to its page.
func (s *Store) DeleteStatusComponent(ctx context.Context, pageID, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM status_components WHERE id = ? AND page_id = ?`, id, pageID)
	if err != nil {
		return fmt.Errorf("delete status component: %w", err)
	}
	return requireAffected(res)
}

// GetStatusComponent loads a component scoped to its page.
func (s *Store) GetStatusComponent(ctx context.Context, pageID, id string) (StatusComponentRecord, error) {
	c, err := scanStatusComponent(s.reader.QueryRowContext(ctx, `SELECT `+statusComponentColumns+
		` FROM status_components WHERE id = ? AND page_id = ?`, id, pageID))
	if errors.Is(err, sql.ErrNoRows) {
		return StatusComponentRecord{}, ErrNotFound
	}
	return c, err
}

// ListStatusComponents returns the components of a page ordered by sort_order, name, and ID.
func (s *Store) ListStatusComponents(ctx context.Context, pageID string) ([]StatusComponentRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+statusComponentColumns+` FROM status_components
		WHERE page_id = ? ORDER BY sort_order, name, id`, pageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StatusComponentRecord{}
	for rows.Next() {
		c, scanErr := scanStatusComponent(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetHealthComponentObservedState updates observed_state of a component with source_kind 'health'.
// It returns ErrNotFound when no such health-sourced component exists.
func (s *Store) SetHealthComponentObservedState(ctx context.Context, id, state, observedAt string) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE status_components SET observed_state = ?, observed_at = ?
		WHERE id = ? AND source_kind = 'health'`, state, observedAt, id)
	if err != nil {
		return fmt.Errorf("set observed state: %w", err)
	}
	return requireAffected(res)
}

const statusIncidentColumns = `id, page_id, title, body, severity, state, started_at, resolved_at`

func scanStatusIncident(row rowScanner) (StatusIncidentRecord, error) {
	var i StatusIncidentRecord
	err := row.Scan(&i.ID, &i.PageID, &i.Title, &i.Body, &i.Severity, &i.State, &i.StartedAt, &i.ResolvedAt)
	return i, err
}

// InsertStatusIncident opens a new public incident on a page.
func (s *Store) InsertStatusIncident(ctx context.Context, i StatusIncidentRecord) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO status_public_incidents (`+statusIncidentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		i.ID, i.PageID, i.Title, i.Body, i.Severity, i.State, i.StartedAt, i.ResolvedAt)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return fmt.Errorf("insert status incident: %w", err)
	}
	return nil
}

// UpdateStatusIncident replaces the mutable fields of an incident scoped to its page.
func (s *Store) UpdateStatusIncident(ctx context.Context, i StatusIncidentRecord) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE status_public_incidents SET title = ?, body = ?, severity = ?,
		state = ?, resolved_at = ? WHERE id = ? AND page_id = ?`,
		i.Title, i.Body, i.Severity, i.State, i.ResolvedAt, i.ID, i.PageID)
	if err != nil {
		return fmt.Errorf("update status incident: %w", err)
	}
	return requireAffected(res)
}

// GetStatusIncident loads an incident scoped to its page.
func (s *Store) GetStatusIncident(ctx context.Context, pageID, id string) (StatusIncidentRecord, error) {
	i, err := scanStatusIncident(s.reader.QueryRowContext(ctx, `SELECT `+statusIncidentColumns+
		` FROM status_public_incidents WHERE id = ? AND page_id = ?`, id, pageID))
	if errors.Is(err, sql.ErrNoRows) {
		return StatusIncidentRecord{}, ErrNotFound
	}
	return i, err
}

// ListStatusIncidents returns the incidents of a page, newest first.
func (s *Store) ListStatusIncidents(ctx context.Context, pageID string) ([]StatusIncidentRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+statusIncidentColumns+` FROM status_public_incidents
		WHERE page_id = ? ORDER BY started_at DESC, id`, pageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StatusIncidentRecord{}
	for rows.Next() {
		i, scanErr := scanStatusIncident(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, i)
	}
	return out, rows.Err()
}
