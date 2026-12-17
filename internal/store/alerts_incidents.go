package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// AlertTransitionKind identifies the atomic state mutation executed by CommitAlertTransition.
type AlertTransitionKind string

const (
	AlertTransitionOpen        AlertTransitionKind = "open"
	AlertTransitionEscalate    AlertTransitionKind = "escalate"
	AlertTransitionSuppress    AlertTransitionKind = "suppress"
	AlertTransitionAcknowledge AlertTransitionKind = "acknowledge"
	AlertTransitionResolve     AlertTransitionKind = "resolve"

	defaultAlertListLimit = 100
	maxAlertListLimit     = 500
)

// AlertIncidentRecord represents a persisted alert_incidents row (ADR-028).
type AlertIncidentRecord struct {
	ID             int64   `json:"id"`
	DedupKey       string  `json:"dedup_key"`
	RuleID         string  `json:"rule_id"`
	EventType      string  `json:"event_type"`
	EntityID       string  `json:"entity_id"`
	Severity       string  `json:"severity"`
	State          string  `json:"state"`
	Step           int     `json:"step"`
	Summary        string  `json:"summary"`
	OpenedAt       string  `json:"opened_at"`
	AcknowledgedAt *string `json:"acknowledged_at,omitempty"`
	ResolvedAt     *string `json:"resolved_at,omitempty"`
	UpdatedAt      string  `json:"updated_at"`
}

// AlertDeliveryRecord represents a sanitized alert_deliveries row (never holds credentials or URLs).
type AlertDeliveryRecord struct {
	ID          int64  `json:"id"`
	IncidentID  *int64 `json:"incident_id,omitempty"`
	DedupKey    string `json:"dedup_key"`
	Channel     string `json:"channel"`
	Status      string `json:"status"`
	StatusCode  int    `json:"status_code"`
	ErrorClass  string `json:"error_class"`
	AttemptedAt string `json:"attempted_at"`
}

// AlertBriefingRecord represents a clean-room morning briefing persisted in alert_briefings.
type AlertBriefingRecord struct {
	ID          int64  `json:"id"`
	GeneratedAt string `json:"generated_at"`
	WindowHours int    `json:"window_hours"`
	Severity    string `json:"severity"`
	Subject     string `json:"subject"`
	TextBody    string `json:"text_body"`
	ContentHash string `json:"content_hash"`
	Delivered   bool   `json:"delivered"`
}

// AlertTransitionMutation specifies an atomic incident + delivery + outbox transition.
type AlertTransitionMutation struct {
	Kind       AlertTransitionKind
	IncidentID int64
	DedupKey   string
	RuleID     string
	EventType  string
	EntityID   string
	Severity   string
	Step       int
	Summary    string
	Channels   []string
	NowUTC     string
}

// AlertTransitionOutcome describes the incident and queued delivery rows produced inside CommitAlertTransition.
type AlertTransitionOutcome struct {
	Incident   AlertIncidentRecord
	Deliveries []AlertDeliveryRecord
	Changed    bool
}

const alertIncidentColumns = `id,dedup_key,rule_id,event_type,entity_id,severity,state,step,summary,
	opened_at,acknowledged_at,resolved_at,updated_at`

func scanAlertIncident(row rowScanner) (AlertIncidentRecord, error) {
	var rec AlertIncidentRecord
	var ackAt, resAt sql.NullString
	if err := row.Scan(
		&rec.ID, &rec.DedupKey, &rec.RuleID, &rec.EventType, &rec.EntityID, &rec.Severity,
		&rec.State, &rec.Step, &rec.Summary, &rec.OpenedAt, &ackAt, &resAt, &rec.UpdatedAt,
	); err != nil {
		return AlertIncidentRecord{}, err
	}
	if ackAt.Valid {
		v := ackAt.String
		rec.AcknowledgedAt = &v
	}
	if resAt.Valid {
		v := resAt.String
		rec.ResolvedAt = &v
	}
	return rec, nil
}

func clampAlertLimit(limit int) int {
	if limit <= 0 {
		return defaultAlertListLimit
	}
	if limit > maxAlertListLimit {
		return maxAlertListLimit
	}
	return limit
}

func findActiveIncidentTx(ctx context.Context, tx *sql.Tx, dedupKey string) (*AlertIncidentRecord, error) {
	rec, err := scanAlertIncident(tx.QueryRowContext(
		ctx,
		`SELECT `+alertIncidentColumns+` FROM alert_incidents WHERE dedup_key=? AND state IN ('open','acknowledged')`,
		dedupKey,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &rec, err
}

func getIncidentByIDTx(ctx context.Context, tx *sql.Tx, id int64) (AlertIncidentRecord, error) {
	rec, err := scanAlertIncident(tx.QueryRowContext(
		ctx,
		`SELECT `+alertIncidentColumns+` FROM alert_incidents WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AlertIncidentRecord{}, ErrNotFound
	}
	return rec, err
}

func insertOpenIncidentTx(ctx context.Context, tx *sql.Tx, in AlertTransitionMutation, step int) (AlertIncidentRecord, error) {
	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO alert_incidents(dedup_key,rule_id,event_type,entity_id,severity,state,step,summary,opened_at,updated_at)
		 VALUES (?,?,?,?,?,'open',?,?,?,?)`,
		in.DedupKey, in.RuleID, in.EventType, in.EntityID, in.Severity, step, in.Summary, in.NowUTC, in.NowUTC,
	)
	if err != nil {
		return AlertIncidentRecord{}, err
	}
	incID, _ := res.LastInsertId()
	return getIncidentByIDTx(ctx, tx, incID)
}

func insertQueuedDeliveriesTx(ctx context.Context, tx *sql.Tx, incidentID int64, dedupKey string, channels []string, nowUTC string) ([]AlertDeliveryRecord, error) {
	out := make([]AlertDeliveryRecord, 0, len(channels))
	for _, ch := range channels {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO alert_deliveries(incident_id,dedup_key,channel,status,status_code,error_class,attempted_at)
			 VALUES (?,?,?,'queued',0,'',?)`,
			incidentID, dedupKey, ch, nowUTC,
		)
		if err != nil {
			return nil, err
		}
		delID, _ := res.LastInsertId()
		incCopy := incidentID
		out = append(out, AlertDeliveryRecord{
			ID: delID, IncidentID: &incCopy, DedupKey: dedupKey,
			Channel: ch, Status: "queued", AttemptedAt: nowUTC,
		})
	}
	return out, nil
}

// CommitAlertTransition atomically mutates alert_incidents, inserts queued alert_deliveries,
// and executes the optional outbox publish hook in a single writer transaction.
// Any error from publish rolls back every incident and delivery mutation.
func (s *Store) CommitAlertTransition(
	ctx context.Context,
	in AlertTransitionMutation,
	publish func(context.Context, *sql.Tx, AlertTransitionOutcome) error,
) (AlertTransitionOutcome, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return AlertTransitionOutcome{}, err
	}
	defer func() { _ = tx.Rollback() }()

	outcome, err := applyAlertTransitionTx(ctx, tx, in)
	if err != nil {
		return AlertTransitionOutcome{}, err
	}
	if publish != nil {
		if err := publish(ctx, tx, outcome); err != nil {
			return AlertTransitionOutcome{}, err
		}
	}
	return outcome, tx.Commit()
}

func applyAlertTransitionTx(ctx context.Context, tx *sql.Tx, in AlertTransitionMutation) (AlertTransitionOutcome, error) {
	switch in.Kind {
	case AlertTransitionOpen:
		existing, err := findActiveIncidentTx(ctx, tx, in.DedupKey)
		if err != nil || existing != nil {
			var inc AlertIncidentRecord
			if existing != nil {
				inc = *existing
			}
			return AlertTransitionOutcome{Incident: inc, Deliveries: []AlertDeliveryRecord{}, Changed: false}, err
		}
		inc, err := insertOpenIncidentTx(ctx, tx, in, in.Step)
		if err != nil {
			return AlertTransitionOutcome{}, err
		}
		dels, err := insertQueuedDeliveriesTx(ctx, tx, inc.ID, in.DedupKey, in.Channels, in.NowUTC)
		return AlertTransitionOutcome{Incident: inc, Deliveries: dels, Changed: true}, err

	case AlertTransitionSuppress:
		existing, err := findActiveIncidentTx(ctx, tx, in.DedupKey)
		if err != nil {
			return AlertTransitionOutcome{}, err
		}
		if existing != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE alert_incidents SET updated_at=? WHERE id=?`, in.NowUTC, existing.ID); err != nil {
				return AlertTransitionOutcome{}, err
			}
			updated, err := getIncidentByIDTx(ctx, tx, existing.ID)
			return AlertTransitionOutcome{Incident: updated, Deliveries: []AlertDeliveryRecord{}, Changed: false}, err
		}
		inc, err := insertOpenIncidentTx(ctx, tx, in, 0)
		return AlertTransitionOutcome{Incident: inc, Deliveries: []AlertDeliveryRecord{}, Changed: true}, err

	case AlertTransitionEscalate:
		existing, err := findActiveIncidentTx(ctx, tx, in.DedupKey)
		if err != nil {
			return AlertTransitionOutcome{}, err
		}
		if existing == nil {
			return AlertTransitionOutcome{}, ErrNotFound
		}
		if existing.State == "acknowledged" || existing.Step >= in.Step {
			return AlertTransitionOutcome{Incident: *existing, Deliveries: []AlertDeliveryRecord{}, Changed: false}, nil
		}
		summary, severity := in.Summary, in.Severity
		if summary == "" {
			summary = existing.Summary
		}
		if severity == "" {
			severity = existing.Severity
		}
		if _, err := tx.ExecContext(ctx, `UPDATE alert_incidents SET severity=?,step=?,summary=?,updated_at=? WHERE id=?`,
			severity, in.Step, summary, in.NowUTC, existing.ID); err != nil {
			return AlertTransitionOutcome{}, err
		}
		inc, err := getIncidentByIDTx(ctx, tx, existing.ID)
		if err != nil {
			return AlertTransitionOutcome{}, err
		}
		dels, err := insertQueuedDeliveriesTx(ctx, tx, inc.ID, in.DedupKey, in.Channels, in.NowUTC)
		return AlertTransitionOutcome{Incident: inc, Deliveries: dels, Changed: true}, err

	case AlertTransitionAcknowledge:
		existing, err := getIncidentByIDTx(ctx, tx, in.IncidentID)
		if err != nil {
			return AlertTransitionOutcome{}, err
		}
		if existing.State == "resolved" {
			return AlertTransitionOutcome{}, ErrConflict
		}
		if existing.State == "acknowledged" {
			return AlertTransitionOutcome{Incident: existing, Deliveries: []AlertDeliveryRecord{}, Changed: false}, nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE alert_incidents SET state='acknowledged',acknowledged_at=COALESCE(acknowledged_at,?),updated_at=? WHERE id=?`,
			in.NowUTC, in.NowUTC, existing.ID); err != nil {
			return AlertTransitionOutcome{}, err
		}
		inc, err := getIncidentByIDTx(ctx, tx, existing.ID)
		return AlertTransitionOutcome{Incident: inc, Deliveries: []AlertDeliveryRecord{}, Changed: true}, err

	case AlertTransitionResolve:
		existing, err := findActiveIncidentTx(ctx, tx, in.DedupKey)
		if err != nil || existing == nil {
			return AlertTransitionOutcome{Deliveries: []AlertDeliveryRecord{}, Changed: false}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE alert_incidents SET state='resolved',resolved_at=?,updated_at=? WHERE id=?`,
			in.NowUTC, in.NowUTC, existing.ID); err != nil {
			return AlertTransitionOutcome{}, err
		}
		inc, err := getIncidentByIDTx(ctx, tx, existing.ID)
		return AlertTransitionOutcome{Incident: inc, Deliveries: []AlertDeliveryRecord{}, Changed: true}, err

	default:
		return AlertTransitionOutcome{}, errors.New("store: unsupported alert transition kind")
	}
}

// GetAlertIncident fetches a single alert incident by integer ID.
func (s *Store) GetAlertIncident(ctx context.Context, id int64) (AlertIncidentRecord, error) {
	rec, err := scanAlertIncident(s.reader.QueryRowContext(ctx, `SELECT `+alertIncidentColumns+` FROM alert_incidents WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return AlertIncidentRecord{}, ErrNotFound
	}
	return rec, err
}

// ListAlertIncidents returns alert incidents filtered by state ("", "active", "open", "acknowledged", "resolved").
func (s *Store) ListAlertIncidents(ctx context.Context, stateFilter string, limit int) ([]AlertIncidentRecord, error) {
	lim := clampAlertLimit(limit)
	filter := strings.TrimSpace(stateFilter)

	var (
		rows *sql.Rows
		err  error
	)
	switch filter {
	case "":
		rows, err = s.reader.QueryContext(ctx,
			`SELECT `+alertIncidentColumns+` FROM alert_incidents ORDER BY julianday(updated_at) DESC, id DESC LIMIT ?`, lim)
	case "active":
		rows, err = s.reader.QueryContext(ctx,
			`SELECT `+alertIncidentColumns+` FROM alert_incidents WHERE state IN ('open','acknowledged') ORDER BY julianday(updated_at) DESC, id DESC LIMIT ?`, lim)
	default:
		rows, err = s.reader.QueryContext(ctx,
			`SELECT `+alertIncidentColumns+` FROM alert_incidents WHERE state=? ORDER BY julianday(updated_at) DESC, id DESC LIMIT ?`, filter, lim)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AlertIncidentRecord{}
	for rows.Next() {
		rec, scanErr := scanAlertIncident(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// InsertAlertDelivery persists a sanitized delivery attempt row (e.g. for morning briefings).
func (s *Store) InsertAlertDelivery(ctx context.Context, rec AlertDeliveryRecord) (AlertDeliveryRecord, error) {
	res, err := s.writer.ExecContext(ctx,
		`INSERT INTO alert_deliveries(incident_id,dedup_key,channel,status,status_code,error_class,attempted_at) VALUES (?,?,?,?,?,?,?)`,
		rec.IncidentID, rec.DedupKey, rec.Channel, rec.Status, rec.StatusCode, rec.ErrorClass, rec.AttemptedAt)
	if err != nil {
		return AlertDeliveryRecord{}, err
	}
	rec.ID, _ = res.LastInsertId()
	return rec, nil
}

// CompleteAlertDelivery updates a queued delivery row with its sanitized outcome.
func (s *Store) CompleteAlertDelivery(ctx context.Context, id int64, status string, statusCode int, errorClass, attemptedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE alert_deliveries SET status=?,status_code=?,error_class=?,attempted_at=? WHERE id=?`,
		status, statusCode, errorClass, attemptedAt, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListAlertDeliveries returns the newest sanitized delivery attempts ordered by attempted_at descending.
func (s *Store) ListAlertDeliveries(ctx context.Context, limit int) ([]AlertDeliveryRecord, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id,incident_id,dedup_key,channel,status,status_code,error_class,attempted_at
		 FROM alert_deliveries ORDER BY julianday(attempted_at) DESC, id DESC LIMIT ?`,
		clampAlertLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AlertDeliveryRecord{}
	for rows.Next() {
		var rec AlertDeliveryRecord
		var incID sql.NullInt64
		if err := rows.Scan(&rec.ID, &incID, &rec.DedupKey, &rec.Channel, &rec.Status, &rec.StatusCode, &rec.ErrorClass, &rec.AttemptedAt); err != nil {
			return nil, err
		}
		if incID.Valid {
			v := incID.Int64
			rec.IncidentID = &v
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// InsertAlertBriefing persists a clean-room morning briefing row.
func (s *Store) InsertAlertBriefing(ctx context.Context, rec AlertBriefingRecord) (AlertBriefingRecord, error) {
	deliveredInt := 0
	if rec.Delivered {
		deliveredInt = 1
	}
	res, err := s.writer.ExecContext(ctx,
		`INSERT INTO alert_briefings(generated_at,window_hours,severity,subject,text_body,content_hash,delivered) VALUES (?,?,?,?,?,?,?)`,
		rec.GeneratedAt, rec.WindowHours, rec.Severity, rec.Subject, rec.TextBody, rec.ContentHash, deliveredInt)
	if err != nil {
		return AlertBriefingRecord{}, err
	}
	rec.ID, _ = res.LastInsertId()
	return rec, nil
}

// MarkAlertBriefingDelivered marks a persisted morning briefing row as delivered.
func (s *Store) MarkAlertBriefingDelivered(ctx context.Context, id int64) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE alert_briefings SET delivered=1 WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListAlertBriefings returns persisted morning briefings ordered by generated_at descending.
func (s *Store) ListAlertBriefings(ctx context.Context, limit int) ([]AlertBriefingRecord, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id,generated_at,window_hours,severity,subject,text_body,content_hash,delivered
		 FROM alert_briefings ORDER BY julianday(generated_at) DESC, id DESC LIMIT ?`,
		clampAlertLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AlertBriefingRecord{}
	for rows.Next() {
		var rec AlertBriefingRecord
		var delInt int
		if err := rows.Scan(&rec.ID, &rec.GeneratedAt, &rec.WindowHours, &rec.Severity, &rec.Subject, &rec.TextBody, &rec.ContentHash, &delInt); err != nil {
			return nil, err
		}
		rec.Delivered = delInt != 0
		out = append(out, rec)
	}
	return out, rows.Err()
}

// CountEventsSince counts durable outbox events for topic created at or after sinceUTC.
func (s *Store) CountEventsSince(ctx context.Context, topic, sinceUTC string) (int, error) {
	var count int
	err := s.reader.QueryRowContext(ctx,
		`SELECT count(*) FROM events WHERE topic=? AND julianday(created_at) >= julianday(?)`,
		topic, sinceUTC).Scan(&count)
	return count, err
}
