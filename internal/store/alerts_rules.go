package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	// MaxAlertRules caps total persisted alert rules in Core SQLite.
	MaxAlertRules = 200
	// MaxActiveAlertSilences caps non-expired alert silences in Core SQLite.
	MaxActiveAlertSilences = 100
)

// AlertQuietHours represents an optional UTC HH:MM-HH:MM window and severity bypass list.
type AlertQuietHours struct {
	Start            string   `json:"start"`
	End              string   `json:"end"`
	BypassSeverities []string `json:"bypass_severities,omitempty"`
}

// AlertEscalationStep represents one unacknowledged escalation step persisted on a rule.
type AlertEscalationStep struct {
	Step           int      `json:"step"`
	EscalateAfterS int64    `json:"escalate_after_s"`
	Channels       []string `json:"channels"`
}

// AlertRuleRecord represents a persisted alert_rules row (ADR-028). It never holds credentials.
type AlertRuleRecord struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Enabled      bool                  `json:"enabled"`
	EventTypes   []string              `json:"event_types"`
	Severities   []string              `json:"severities"`
	EntityFilter string                `json:"entity_filter"`
	Channels     []string              `json:"channels"`
	QuietHours   *AlertQuietHours      `json:"quiet_hours,omitempty"`
	Escalation   []AlertEscalationStep `json:"escalation"`
	CreatedAt    string                `json:"created_at"`
	UpdatedAt    string                `json:"updated_at"`
}

// AlertSilenceMatcher scopes an alert silence window to matching rules, events, entities, or tags.
type AlertSilenceMatcher struct {
	RuleID    string   `json:"rule_id,omitempty"`
	EventType string   `json:"event_type,omitempty"`
	EntityID  string   `json:"entity_id,omitempty"`
	MonitorID string   `json:"monitor_id,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Severity  string   `json:"severity,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// AlertSilenceRecord represents a persisted alert_silences row (ADR-028).
type AlertSilenceRecord struct {
	ID        string              `json:"id"`
	Reason    string              `json:"reason"`
	Matcher   AlertSilenceMatcher `json:"matcher"`
	StartsAt  string              `json:"starts_at"`
	EndsAt    string              `json:"ends_at"`
	CreatedBy string              `json:"created_by"`
	CreatedAt string              `json:"created_at"`
}

const alertRuleColumns = `id,name,enabled,event_types_json,severities_json,entity_filter,
	channels_json,quiet_hours_json,escalation_json,created_at,updated_at`

const alertSilenceColumns = `id,reason,matcher_json,starts_at,ends_at,created_by,created_at`

func scanAlertRule(row rowScanner) (AlertRuleRecord, error) {
	var rec AlertRuleRecord
	var enabledInt int
	var eventsJSON, sevsJSON, chansJSON, quietJSON, escJSON string
	if err := row.Scan(
		&rec.ID, &rec.Name, &enabledInt, &eventsJSON, &sevsJSON, &rec.EntityFilter,
		&chansJSON, &quietJSON, &escJSON, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return AlertRuleRecord{}, err
	}
	rec.Enabled = enabledInt != 0
	if err := decodeNonNilStringSlice(eventsJSON, &rec.EventTypes); err != nil {
		return AlertRuleRecord{}, err
	}
	if err := decodeNonNilStringSlice(sevsJSON, &rec.Severities); err != nil {
		return AlertRuleRecord{}, err
	}
	if err := decodeNonNilStringSlice(chansJSON, &rec.Channels); err != nil {
		return AlertRuleRecord{}, err
	}
	if trimmedQuiet := strings.TrimSpace(quietJSON); trimmedQuiet != "" && trimmedQuiet != "null" {
		var qh AlertQuietHours
		if err := json.Unmarshal([]byte(trimmedQuiet), &qh); err != nil {
			return AlertRuleRecord{}, err
		}
		if qh.BypassSeverities == nil {
			qh.BypassSeverities = []string{}
		}
		rec.QuietHours = &qh
	}
	rec.Escalation = []AlertEscalationStep{}
	if trimmedEsc := strings.TrimSpace(escJSON); trimmedEsc != "" && trimmedEsc != "null" {
		if err := json.Unmarshal([]byte(trimmedEsc), &rec.Escalation); err != nil {
			return AlertRuleRecord{}, err
		}
		if rec.Escalation == nil {
			rec.Escalation = []AlertEscalationStep{}
		}
	}
	return rec, nil
}

func decodeNonNilStringSlice(raw string, dst *[]string) error {
	*dst = []string{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if err := json.Unmarshal([]byte(trimmed), dst); err != nil {
		return err
	}
	if *dst == nil {
		*dst = []string{}
	}
	return nil
}

func alertRuleArgs(rec AlertRuleRecord) []any {
	eventTypes := rec.EventTypes
	if eventTypes == nil {
		eventTypes = []string{}
	}
	severities := rec.Severities
	if severities == nil {
		severities = []string{}
	}
	channels := rec.Channels
	if channels == nil {
		channels = []string{}
	}
	escalation := rec.Escalation
	if escalation == nil {
		escalation = []AlertEscalationStep{}
	}
	evBytes, _ := json.Marshal(eventTypes)
	sevBytes, _ := json.Marshal(severities)
	chBytes, _ := json.Marshal(channels)
	escBytes, _ := json.Marshal(escalation)
	quietStr := ""
	if rec.QuietHours != nil {
		qhBytes, _ := json.Marshal(rec.QuietHours)
		quietStr = string(qhBytes)
	}
	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}
	return []any{
		rec.ID, rec.Name, enabledInt, string(evBytes), string(sevBytes), rec.EntityFilter,
		string(chBytes), quietStr, string(escBytes), rec.CreatedAt, rec.UpdatedAt,
	}
}

// InsertAlertRule inserts a new alert rule while enforcing the atomic 200-rule ceiling.
func (s *Store) InsertAlertRule(ctx context.Context, rec AlertRuleRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alert_rules`).Scan(&count); err != nil {
		return err
	}
	if count >= MaxAlertRules {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO alert_rules (`+alertRuleColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		alertRuleArgs(rec)...,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// UpdateAlertRule replaces mutable fields on an existing alert rule, preserving created_at.
func (s *Store) UpdateAlertRule(ctx context.Context, rec AlertRuleRecord) error {
	args := alertRuleArgs(rec)
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE alert_rules SET name=?,enabled=?,event_types_json=?,severities_json=?,entity_filter=?,
		 channels_json=?,quiet_hours_json=?,escalation_json=?,updated_at=?
		 WHERE id=?`,
		args[1], args[2], args[3], args[4], args[5], args[6], args[7], args[8], args[10], rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteAlertRule removes an alert rule by ID.
func (s *Store) DeleteAlertRule(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM alert_rules WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// GetAlertRule fetches a single alert rule by ID.
func (s *Store) GetAlertRule(ctx context.Context, id string) (AlertRuleRecord, error) {
	rec, err := scanAlertRule(s.reader.QueryRowContext(
		ctx,
		`SELECT `+alertRuleColumns+` FROM alert_rules WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AlertRuleRecord{}, ErrNotFound
	}
	return rec, err
}

// ListAlertRules returns all alert rules ordered deterministically by ID ascending.
func (s *Store) ListAlertRules(ctx context.Context) ([]AlertRuleRecord, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+alertRuleColumns+` FROM alert_rules ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AlertRuleRecord{}
	for rows.Next() {
		rec, scanErr := scanAlertRule(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanAlertSilence(row rowScanner) (AlertSilenceRecord, error) {
	var rec AlertSilenceRecord
	var matcherJSON string
	if err := row.Scan(
		&rec.ID, &rec.Reason, &matcherJSON, &rec.StartsAt, &rec.EndsAt, &rec.CreatedBy, &rec.CreatedAt,
	); err != nil {
		return AlertSilenceRecord{}, err
	}
	if strings.TrimSpace(matcherJSON) != "" {
		if err := json.Unmarshal([]byte(matcherJSON), &rec.Matcher); err != nil {
			return AlertSilenceRecord{}, err
		}
	}
	return rec, nil
}

// InsertAlertSilence inserts a silence while enforcing MaxActiveAlertSilences in the writer transaction.
func (s *Store) InsertAlertSilence(ctx context.Context, rec AlertSilenceRecord, nowUTC string) error {
	matcherBytes, _ := json.Marshal(rec.Matcher)
	refNow := strings.TrimSpace(nowUTC)
	if refNow == "" {
		refNow = time.Now().UTC().Format(time.RFC3339Nano)
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var activeCount int
	if err := tx.QueryRowContext(
		ctx,
		`SELECT count(*) FROM alert_silences WHERE julianday(ends_at) > julianday(?)`,
		refNow,
	).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount >= MaxActiveAlertSilences {
		return ErrCapacityExceeded
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO alert_silences (`+alertSilenceColumns+`) VALUES (?,?,?,?,?,?,?)`,
		rec.ID, rec.Reason, string(matcherBytes), rec.StartsAt, rec.EndsAt, rec.CreatedBy, rec.CreatedAt,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// DeleteAlertSilence deletes an alert silence by ID.
func (s *Store) DeleteAlertSilence(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM alert_silences WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// GetAlertSilence fetches a single alert silence by ID.
func (s *Store) GetAlertSilence(ctx context.Context, id string) (AlertSilenceRecord, error) {
	rec, err := scanAlertSilence(s.reader.QueryRowContext(
		ctx,
		`SELECT `+alertSilenceColumns+` FROM alert_silences WHERE id=?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return AlertSilenceRecord{}, ErrNotFound
	}
	return rec, err
}

// ListAlertSilences returns all persisted silences ordered by starts_at descending, then ID ascending.
func (s *Store) ListAlertSilences(ctx context.Context) ([]AlertSilenceRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+alertSilenceColumns+` FROM alert_silences ORDER BY julianday(starts_at) DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectAlertSilences(rows)
}

// ListActiveAlertSilences returns all non-expired silences (ends_at > nowUTC) ordered by starts_at ascending.
func (s *Store) ListActiveAlertSilences(ctx context.Context, nowUTC string) ([]AlertSilenceRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+alertSilenceColumns+` FROM alert_silences
		 WHERE julianday(ends_at) > julianday(?)
		 ORDER BY julianday(starts_at) ASC, id ASC`,
		nowUTC,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectAlertSilences(rows)
}

// PruneExpiredAlertSilences removes silences whose ends_at is strictly before beforeUTC.
func (s *Store) PruneExpiredAlertSilences(ctx context.Context, beforeUTC string) error {
	_, err := s.writer.ExecContext(
		ctx,
		`DELETE FROM alert_silences WHERE julianday(ends_at) < julianday(?)`,
		beforeUTC,
	)
	return err
}

func collectAlertSilences(rows *sql.Rows) ([]AlertSilenceRecord, error) {
	out := []AlertSilenceRecord{}
	for rows.Next() {
		rec, err := scanAlertSilence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
