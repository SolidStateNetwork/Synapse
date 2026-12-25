package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxEdgeCertificates caps total persisted edge certificate rows.
	MaxEdgeCertificates = 200

	edgeCertificateColumns = `id,tenant_id,project_id,domain,monitor_id,not_after,auto_renew,state,days_left,renew_recommended,last_renewed_at,last_evaluated_at,source,created_at,updated_at`
)

// EdgeCertificateRecord represents a secret-free row in edge_certificates.
type EdgeCertificateRecord struct {
	ID               string `json:"id"`
	TenantID         string `json:"tenant_id"`
	ProjectID        string `json:"project_id"`
	Domain           string `json:"domain"`
	MonitorID        string `json:"monitor_id"`
	NotAfter         string `json:"not_after"`
	AutoRenew        bool   `json:"auto_renew"`
	State            string `json:"state"`
	DaysLeft         int    `json:"days_left"`
	RenewRecommended bool   `json:"renew_recommended"`
	LastRenewedAt    string `json:"last_renewed_at"`
	LastEvaluatedAt  string `json:"last_evaluated_at"`
	Source           string `json:"source"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

func scanEdgeCertificate(row rowScanner) (EdgeCertificateRecord, error) {
	var rec EdgeCertificateRecord
	var autoRenew, renewRec int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.Domain, &rec.MonitorID,
		&rec.NotAfter, &autoRenew, &rec.State, &rec.DaysLeft, &renewRec,
		&rec.LastRenewedAt, &rec.LastEvaluatedAt, &rec.Source, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return EdgeCertificateRecord{}, err
	}
	rec.AutoRenew = autoRenew != 0
	rec.RenewRecommended = renewRec != 0
	return rec, nil
}

// UpsertEdgeCertificate inserts or updates an edge certificate row while enforcing
// MaxEdgeCertificates on new rows and preserving created_at and non-empty last_renewed_at.
func (s *Store) UpsertEdgeCertificate(ctx context.Context, rec EdgeCertificateRecord) (EdgeCertificateRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.Source = defaultIfEmpty(rec.Source, "manual")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return EdgeCertificateRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreatedAt, existingLastRenewed string
	err = tx.QueryRowContext(
		ctx, `SELECT created_at, last_renewed_at FROM edge_certificates WHERE id=?`, rec.ID,
	).Scan(&existingCreatedAt, &existingLastRenewed)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "edge_certificates", MaxEdgeCertificates); err != nil {
			return EdgeCertificateRecord{}, err
		}
		_, err = tx.ExecContext(
			ctx,
			`INSERT INTO edge_certificates (`+edgeCertificateColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.Domain, rec.MonitorID, rec.NotAfter,
			boolToInt(rec.AutoRenew), rec.State, rec.DaysLeft, boolToInt(rec.RenewRecommended),
			rec.LastRenewedAt, rec.LastEvaluatedAt, rec.Source, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreatedAt
		if rec.LastRenewedAt == "" && existingLastRenewed != "" {
			rec.LastRenewedAt = existingLastRenewed
		}
		_, err = tx.ExecContext(
			ctx,
			`UPDATE edge_certificates
			 SET tenant_id=?, project_id=?, domain=?, monitor_id=?, not_after=?, auto_renew=?,
			     state=?, days_left=?, renew_recommended=?, last_renewed_at=?, last_evaluated_at=?,
			     source=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.Domain, rec.MonitorID, rec.NotAfter,
			boolToInt(rec.AutoRenew), rec.State, rec.DaysLeft, boolToInt(rec.RenewRecommended),
			rec.LastRenewedAt, rec.LastEvaluatedAt, rec.Source, rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		return EdgeCertificateRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return EdgeCertificateRecord{}, err
	}
	return rec, nil
}

// GetEdgeCertificate returns a single edge certificate by ID or ErrNotFound.
func (s *Store) GetEdgeCertificate(ctx context.Context, id string) (EdgeCertificateRecord, error) {
	rec, err := scanEdgeCertificate(s.reader.QueryRowContext(
		ctx, `SELECT `+edgeCertificateColumns+` FROM edge_certificates WHERE id=?`, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return EdgeCertificateRecord{}, ErrNotFound
	}
	return rec, err
}

// GetEdgeCertificateByMonitorID returns the most recently updated certificate linked to monitorID.
func (s *Store) GetEdgeCertificateByMonitorID(ctx context.Context, monitorID string) (EdgeCertificateRecord, error) {
	if monitorID == "" {
		return EdgeCertificateRecord{}, ErrNotFound
	}
	rec, err := scanEdgeCertificate(s.reader.QueryRowContext(
		ctx,
		`SELECT `+edgeCertificateColumns+` FROM edge_certificates WHERE monitor_id=? ORDER BY updated_at DESC, id ASC LIMIT 1`,
		monitorID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return EdgeCertificateRecord{}, ErrNotFound
	}
	return rec, err
}

// ListEdgeCertificates lists certificates optionally filtered by projectID and state (bounded 1..500).
func (s *Store) ListEdgeCertificates(ctx context.Context, projectID, state string, limit int) ([]EdgeCertificateRecord, error) {
	clauses := []string{}
	args := []any{}
	if projectID != "" {
		clauses = append(clauses, "project_id=?")
		args = append(args, projectID)
	}
	if state != "" {
		clauses = append(clauses, "state=?")
		args = append(args, state)
	}
	query := `SELECT ` + edgeCertificateColumns + ` FROM edge_certificates`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY id ASC LIMIT ?`
	args = append(args, clampEdgeListLimit(limit))

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []EdgeCertificateRecord{}
	for rows.Next() {
		rec, scanErr := scanEdgeCertificate(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteEdgeCertificate removes an edge certificate by ID or returns ErrNotFound.
func (s *Store) DeleteEdgeCertificate(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM edge_certificates WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateEdgeCertificateEvaluationsTx atomically updates evaluation state across existing certificates.
func (s *Store) UpdateEdgeCertificateEvaluationsTx(ctx context.Context, evals []EdgeCertificateRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, ev := range evals {
		res, err := tx.ExecContext(
			ctx,
			`UPDATE edge_certificates
			 SET state=?, days_left=?, renew_recommended=?, last_evaluated_at=?, updated_at=?
			 WHERE id=?`,
			ev.State, ev.DaysLeft, boolToInt(ev.RenewRecommended), ev.LastEvaluatedAt, ev.UpdatedAt, ev.ID,
		)
		if err != nil {
			return err
		}
		if err := requireAffected(res); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CommitEdgeCertificateRenewalTx updates an existing certificate renewal outcome and runs
// publishTx atomically before committing.
func (s *Store) CommitEdgeCertificateRenewalTx(ctx context.Context, rec EdgeCertificateRecord, publishTx func(tx *sql.Tx) error) (EdgeCertificateRecord, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return EdgeCertificateRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(
		ctx,
		`UPDATE edge_certificates
		 SET not_after=?, state=?, days_left=?, renew_recommended=?, last_renewed_at=?, last_evaluated_at=?, updated_at=?
		 WHERE id=?`,
		rec.NotAfter, rec.State, rec.DaysLeft, boolToInt(rec.RenewRecommended),
		rec.LastRenewedAt, rec.LastEvaluatedAt, rec.UpdatedAt, rec.ID,
	)
	if err != nil {
		return EdgeCertificateRecord{}, err
	}
	if err := requireAffected(res); err != nil {
		return EdgeCertificateRecord{}, err
	}
	updated, err := scanEdgeCertificate(tx.QueryRowContext(
		ctx, `SELECT `+edgeCertificateColumns+` FROM edge_certificates WHERE id=?`, rec.ID,
	))
	if err != nil {
		return EdgeCertificateRecord{}, err
	}
	if publishTx != nil {
		if err := publishTx(tx); err != nil {
			return EdgeCertificateRecord{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return EdgeCertificateRecord{}, err
	}
	return updated, nil
}
