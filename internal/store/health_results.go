package store

import (
	"context"
	"database/sql"
	"errors"
)

// HealthObservation is scheduler-owned state, never written by configuration CRUD.
type HealthObservation struct {
	State                string `json:"state"`
	ConsecutiveFailures  int    `json:"consecutive_failures"`
	ConsecutiveSuccesses int    `json:"consecutive_successes"`
	CheckedAt            string `json:"checked_at"`
	LastChangeAt         string `json:"last_change_at"`
}

// HealthSample contains a sanitized probe measurement; timestamps are canonical UTC.
type HealthSample struct {
	ID           int64   `json:"id"`
	MonitorID    string  `json:"monitor_id"`
	TS           string  `json:"ts"`
	State        string  `json:"state"`
	LatencyMS    int64   `json:"latency_ms"`
	HTTPStatus   int     `json:"http_status"`
	ErrorClass   string  `json:"error_class"`
	CertDaysLeft *int    `json:"cert_days_left,omitempty"`
	NotAfter     *string `json:"not_after,omitempty"`
}

type HealthIncident struct {
	ID             string `json:"id"`
	MonitorID      string `json:"monitor_id"`
	StartedAt      string `json:"started_at"`
	ResolvedAt     string `json:"resolved_at"`
	LastErrorClass string `json:"last_error_class"`
}

type HealthCertNotification struct {
	MonitorID string
	Threshold int
	NotAfter  string
}

// HealthResultMutation uses optimistic observation and configuration checks to
// discard stale in-flight probes (including disable/delete/reconfigure races).
type HealthResultMutation struct {
	Monitor       HealthMonitorRecord
	Previous      HealthObservation
	Observation   HealthObservation
	Sample        HealthSample
	OpenIncident  *HealthIncident
	CloseIncident bool
	Notifications []HealthCertNotification
}

func (s *Store) GetHealthObservation(ctx context.Context, id string) (HealthObservation, error) {
	var o HealthObservation
	err := s.reader.QueryRowContext(ctx, `SELECT state,consecutive_failures,consecutive_successes,checked_at,last_change_at FROM health_monitors WHERE id=?`, id).Scan(&o.State, &o.ConsecutiveFailures, &o.ConsecutiveSuccesses, &o.CheckedAt, &o.LastChangeAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return o, err
}

// CommitHealthResult atomically persists a sample, threshold state, incident,
// certificate keys and caller-staged outbox events. publish must not commit tx.
// A publication failure rolls back every mutation, so transitions remain retryable.
func (s *Store) CommitHealthResult(ctx context.Context, in HealthResultMutation, publish func(context.Context, *sql.Tx, []HealthCertNotification) error) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	o, p := in.Observation, in.Previous
	res, err := tx.ExecContext(ctx, `UPDATE health_monitors SET state=?,consecutive_failures=?,consecutive_successes=?,checked_at=?,last_change_at=? WHERE id=? AND enabled=1 AND updated_at=? AND state=? AND checked_at=? AND consecutive_failures=? AND consecutive_successes=? AND last_change_at=?`, o.State, o.ConsecutiveFailures, o.ConsecutiveSuccesses, o.CheckedAt, o.LastChangeAt, in.Monitor.ID, in.Monitor.UpdatedAt, p.State, p.CheckedAt, p.ConsecutiveFailures, p.ConsecutiveSuccesses, p.LastChangeAt)
	if err != nil {
		return err
	}
	if err := requireAffected(res); err != nil {
		return ErrConflict
	}
	v := in.Sample
	if _, err := tx.ExecContext(ctx, `INSERT INTO health_probe_samples(monitor_id,ts,state,latency_ms,http_status,error_class,cert_days_left,not_after) VALUES(?,?,?,?,?,?,?,?)`, v.MonitorID, v.TS, v.State, v.LatencyMS, v.HTTPStatus, v.ErrorClass, v.CertDaysLeft, v.NotAfter); err != nil {
		return err
	}
	if i := in.OpenIncident; i != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO health_incidents(id,monitor_id,started_at,last_error_class) VALUES(?,?,?,?)`, i.ID, i.MonitorID, i.StartedAt, i.LastErrorClass); err != nil {
			return err
		}
	}
	if in.CloseIncident {
		if _, err := tx.ExecContext(ctx, `UPDATE health_incidents SET resolved_at=? WHERE monitor_id=? AND resolved_at=''`, o.CheckedAt, in.Monitor.ID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE health_incidents SET last_error_class=? WHERE monitor_id=? AND resolved_at=''`, v.ErrorClass, in.Monitor.ID); err != nil {
		return err
	}
	fresh := []HealthCertNotification{}
	for _, key := range in.Notifications {
		r, err := tx.ExecContext(ctx, `INSERT INTO health_cert_notifications(monitor_id,threshold,not_after) VALUES(?,?,?) ON CONFLICT DO NOTHING`, key.MonitorID, key.Threshold, key.NotAfter)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			fresh = append(fresh, key)
		}
	}
	if publish != nil {
		if err := publish(ctx, tx, fresh); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListHealthSamples returns newest first, bounded to 500 samples.
func (s *Store) ListHealthSamples(ctx context.Context, id string, limit int) ([]HealthSample, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,monitor_id,ts,state,latency_ms,http_status,error_class,cert_days_left,not_after FROM health_probe_samples WHERE monitor_id=? ORDER BY julianday(ts) DESC,id DESC LIMIT ?`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HealthSample{}
	for rows.Next() {
		var v HealthSample
		if err := rows.Scan(&v.ID, &v.MonitorID, &v.TS, &v.State, &v.LatencyMS, &v.HTTPStatus, &v.ErrorClass, &v.CertDaysLeft, &v.NotAfter); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListHealthIncidents returns all open incidents and the latest 50 resolved ones.
func (s *Store) ListHealthIncidents(ctx context.Context) ([]HealthIncident, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,monitor_id,started_at,resolved_at,last_error_class FROM health_incidents WHERE resolved_at='' OR id IN (SELECT id FROM health_incidents WHERE resolved_at<>'' ORDER BY resolved_at DESC,id LIMIT 50) ORDER BY started_at DESC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HealthIncident{}
	for rows.Next() {
		var v HealthIncident
		if err := rows.Scan(&v.ID, &v.MonitorID, &v.StartedAt, &v.ResolvedAt, &v.LastErrorClass); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// HealthAvailability is a sample-weighted ratio of non-down probes in [from,to).
// Nil means no observations, not zero availability.
func (s *Store) HealthAvailability(ctx context.Context, id, from, to string) (*float64, error) {
	var ratio *float64
	err := s.reader.QueryRowContext(ctx, `SELECT avg(CASE WHEN state='down' THEN 0.0 ELSE 1.0 END) FROM health_probe_samples WHERE monitor_id=? AND julianday(ts)>=julianday(?) AND julianday(ts)<julianday(?)`, id, from, to).Scan(&ratio)
	return ratio, err
}

func (s *Store) PruneHealthSamples(ctx context.Context, before string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM health_probe_samples WHERE julianday(ts)<julianday(?)`, before)
	return err
}
