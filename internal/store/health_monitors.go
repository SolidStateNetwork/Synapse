package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// HealthMonitorRecord contains configuration only. Observation state is owned by
// the future scheduler and cannot be overwritten by configuration CRUD.
type HealthMonitorRecord struct {
	ID                string `json:"id"`
	TenantID          string `json:"tenant_id"`
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	Target            string `json:"target"`
	ExpectedStatus    int    `json:"expected_status"`
	TimeoutMS         int    `json:"timeout_ms"`
	IntervalS         int    `json:"interval_s"`
	FailureThreshold  int    `json:"failure_threshold"`
	RecoveryThreshold int    `json:"recovery_threshold"`
	CertWarnDays      []int  `json:"cert_warn_days"`
	Enabled           bool   `json:"enabled"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

const healthMonitorColumns = `id,tenant_id,name,kind,target,expected_status,timeout_ms,interval_s,
 failure_threshold,recovery_threshold,cert_warn_days_json,enabled,created_at,updated_at`

func scanHealthMonitor(row rowScanner) (HealthMonitorRecord, error) {
	var rec HealthMonitorRecord
	var days string
	if err := row.Scan(&rec.ID, &rec.TenantID, &rec.Name, &rec.Kind, &rec.Target, &rec.ExpectedStatus,
		&rec.TimeoutMS, &rec.IntervalS, &rec.FailureThreshold, &rec.RecoveryThreshold, &days, &rec.Enabled,
		&rec.CreatedAt, &rec.UpdatedAt); err != nil {
		return rec, err
	}
	if err := json.Unmarshal([]byte(days), &rec.CertWarnDays); err != nil {
		return rec, err
	}
	return rec, nil
}

func healthMonitorArgs(rec HealthMonitorRecord) []any {
	tenant := rec.TenantID
	if tenant == "" {
		tenant = "default"
	}
	days := rec.CertWarnDays
	if days == nil {
		days = []int{}
	}
	encoded, _ := json.Marshal(days) // []int is always JSON-serializable.
	return []any{rec.ID, tenant, rec.Name, rec.Kind, rec.Target, rec.ExpectedStatus, rec.TimeoutMS, rec.IntervalS,
		rec.FailureThreshold, rec.RecoveryThreshold, string(encoded), rec.Enabled, rec.CreatedAt, rec.UpdatedAt}
}

// InsertHealthMonitor enforces the global 200-monitor ceiling in the same writer
// transaction as insertion. Semantic target validation belongs to healthsvc.
func (s *Store) InsertHealthMonitor(ctx context.Context, rec HealthMonitorRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM health_monitors`).Scan(&count); err != nil {
		return err
	}
	if count >= 200 {
		return ErrCapacityExceeded
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO health_monitors (`+healthMonitorColumns+`)
  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, healthMonitorArgs(rec)...)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// UpdateHealthMonitor replaces mutable configuration, preserving tenant,
// creation time and every scheduler-owned observation/counter.
func (s *Store) UpdateHealthMonitor(ctx context.Context, rec HealthMonitorRecord) error {
	args := healthMonitorArgs(rec)
	res, err := s.writer.ExecContext(ctx, `UPDATE health_monitors SET name=?,kind=?,target=?,expected_status=?,
  timeout_ms=?,interval_s=?,failure_threshold=?,recovery_threshold=?,cert_warn_days_json=?,enabled=?,updated_at=?
  WHERE id=?`, args[2], args[3], args[4], args[5], args[6], args[7], args[8], args[9], args[10], args[11], args[13], rec.ID)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteHealthMonitor cascades samples, incidents and certificate notification keys.
func (s *Store) DeleteHealthMonitor(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM health_monitors WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// GetHealthMonitor returns configuration without exposing internal counters.
func (s *Store) GetHealthMonitor(ctx context.Context, id string) (HealthMonitorRecord, error) {
	rec, err := scanHealthMonitor(s.reader.QueryRowContext(ctx,
		`SELECT `+healthMonitorColumns+` FROM health_monitors WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return HealthMonitorRecord{}, ErrNotFound
	}
	return rec, err
}

// ListHealthMonitors returns configurations in deterministic ID order.
func (s *Store) ListHealthMonitors(ctx context.Context) ([]HealthMonitorRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+healthMonitorColumns+` FROM health_monitors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HealthMonitorRecord{}
	for rows.Next() {
		rec, err := scanHealthMonitor(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
