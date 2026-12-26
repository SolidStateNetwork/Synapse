package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	// MaxCoreUpdateEvents caps total persisted core_update_events rows (FIFO pruned).
	MaxCoreUpdateEvents = 200
	// MaxReplacementGateEvaluations caps total persisted replacement_gate_evaluations rows (FIFO pruned).
	MaxReplacementGateEvaluations = 200

	canonicalUTCTimestampLayout = "2006-01-02T15:04:05.000000000Z"

	coreUpdateEventColumns = `id,action,channel,outcome,active_slot,target_slot,from_version,to_version,artifact_sha256,signer_id,checkpoint_id,actor,reason_class,created_at`
	gateEvaluationColumns  = `id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,advisory_estimate_e16,owner_signoff_required,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,actor,evaluated_at`
)

// CoreUpdateEvent represents a secret-free row in core_update_events (migration 0019).
type CoreUpdateEvent struct {
	ID             string `json:"id"`
	Action         string `json:"action"`
	Channel        string `json:"channel"`
	Outcome        string `json:"outcome"`
	ActiveSlot     string `json:"active_slot"`
	TargetSlot     string `json:"target_slot"`
	FromVersion    string `json:"from_version"`
	ToVersion      string `json:"to_version"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	SignerID       string `json:"signer_id"`
	CheckpointID   string `json:"checkpoint_id"`
	Actor          string `json:"actor"`
	ReasonClass    string `json:"reason_class"`
	CreatedAt      string `json:"created_at"`
}

// ReplacementGateEvaluation represents a secret-free row in replacement_gate_evaluations (migration 0019).
type ReplacementGateEvaluation struct {
	ID                    string `json:"id"`
	OverallVerdict        string `json:"overall_verdict"`
	ReadyTracks           int    `json:"ready_tracks"`
	BlockedTracks         int    `json:"blocked_tracks"`
	ShadowDaysTarget      int    `json:"shadow_days_target"`
	PanicShadowDaysTarget int    `json:"panic_shadow_days_target"`
	StandbyDaysTarget     int    `json:"standby_days_target"`
	AdvisoryEstimateE16   bool   `json:"advisory_estimate_e16"`
	OwnerSignoffRequired  bool   `json:"owner_signoff_required"`
	AuditChainValid       bool   `json:"audit_chain_valid"`
	AuditEntryCount       int    `json:"audit_entry_count"`
	TracksJSON            string `json:"tracks_json"`
	ReportSHA256          string `json:"report_sha256"`
	Actor                 string `json:"actor"`
	EvaluatedAt           string `json:"evaluated_at"`
}

func normalizeGateTimestamp(raw string) (string, error) {
	if raw == "" {
		return time.Now().UTC().Format(canonicalUTCTimestampLayout), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return "", fmt.Errorf("store: invalid RFC3339 timestamp %q: %w", raw, err)
	}
	return parsed.UTC().Format(canonicalUTCTimestampLayout), nil
}

func rejectControlChars(field, val string) error {
	for i := 0; i < len(val); i++ {
		if val[i] < 0x20 || val[i] == 0x7f {
			return fmt.Errorf("store: %s must not contain control characters", field)
		}
	}
	return nil
}

func scanCoreUpdateEvent(row rowScanner) (CoreUpdateEvent, error) {
	var rec CoreUpdateEvent
	if err := row.Scan(
		&rec.ID, &rec.Action, &rec.Channel, &rec.Outcome,
		&rec.ActiveSlot, &rec.TargetSlot, &rec.FromVersion, &rec.ToVersion,
		&rec.ArtifactSHA256, &rec.SignerID, &rec.CheckpointID, &rec.Actor,
		&rec.ReasonClass, &rec.CreatedAt,
	); err != nil {
		return CoreUpdateEvent{}, err
	}
	return rec, nil
}

func scanReplacementGateEvaluation(row rowScanner) (ReplacementGateEvaluation, error) {
	var rec ReplacementGateEvaluation
	var advisoryInt, signoffInt, auditValidInt int
	if err := row.Scan(
		&rec.ID, &rec.OverallVerdict, &rec.ReadyTracks, &rec.BlockedTracks,
		&rec.ShadowDaysTarget, &rec.PanicShadowDaysTarget, &rec.StandbyDaysTarget,
		&advisoryInt, &signoffInt, &auditValidInt, &rec.AuditEntryCount,
		&rec.TracksJSON, &rec.ReportSHA256, &rec.Actor, &rec.EvaluatedAt,
	); err != nil {
		return ReplacementGateEvaluation{}, err
	}
	rec.AdvisoryEstimateE16 = advisoryInt != 0
	rec.OwnerSignoffRequired = signoffInt != 0
	rec.AuditChainValid = auditValidInt != 0
	return rec, nil
}

func pruneCoreUpdateEventsTx(ctx context.Context, tx *sql.Tx) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM core_update_events`).Scan(&total); err != nil {
		return err
	}
	excess := total - MaxCoreUpdateEvents
	if excess <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM core_update_events WHERE rowid IN (
			SELECT rowid FROM core_update_events ORDER BY rowid ASC LIMIT ?
		)`, excess,
	)
	return err
}

func pruneReplacementGateEvaluationsTx(ctx context.Context, tx *sql.Tx) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM replacement_gate_evaluations`).Scan(&total); err != nil {
		return err
	}
	excess := total - MaxReplacementGateEvaluations
	if excess <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM replacement_gate_evaluations WHERE rowid IN (
			SELECT rowid FROM replacement_gate_evaluations ORDER BY rowid ASC LIMIT ?
		)`, excess,
	)
	return err
}

// AppendCoreUpdateEvent inserts a Core A/B self-update event and FIFO-prunes rows past MaxCoreUpdateEvents by rowid.
func (s *Store) AppendCoreUpdateEvent(ctx context.Context, ev *CoreUpdateEvent) error {
	if ev == nil {
		return errors.New("store: core update event must not be nil")
	}
	if err := rejectControlChars("actor", ev.Actor); err != nil {
		return err
	}
	if err := rejectControlChars("reason_class", ev.ReasonClass); err != nil {
		return err
	}
	createdAt, err := normalizeGateTimestamp(ev.CreatedAt)
	if err != nil {
		return err
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO core_update_events (`+coreUpdateEventColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ev.ID, ev.Action, ev.Channel, ev.Outcome,
		ev.ActiveSlot, ev.TargetSlot, ev.FromVersion, ev.ToVersion,
		ev.ArtifactSHA256, ev.SignerID, ev.CheckpointID, ev.Actor,
		ev.ReasonClass, createdAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	if err := pruneCoreUpdateEventsTx(ctx, tx); err != nil {
		return err
	}
	ev.CreatedAt = createdAt
	return tx.Commit()
}

// GetCoreUpdateEvent returns a core_update_events row by ID or ErrNotFound.
func (s *Store) GetCoreUpdateEvent(ctx context.Context, id string) (CoreUpdateEvent, error) {
	return getEdgeByID(ctx, s.reader, "core_update_events", coreUpdateEventColumns, id, scanCoreUpdateEvent)
}

// ListCoreUpdateEvents lists core_update_events optionally filtered by action and outcome, newest insertion first.
func (s *Store) ListCoreUpdateEvents(ctx context.Context, action, outcome string, limit int) ([]CoreUpdateEvent, error) {
	var clauses []string
	var args []any
	if action != "" {
		clauses, args = append(clauses, "action=?"), append(args, action)
	}
	if outcome != "" {
		clauses, args = append(clauses, "outcome=?"), append(args, outcome)
	}
	return listArchiveRows(ctx, s.reader, "core_update_events", coreUpdateEventColumns, clauses, args, "rowid DESC", limit, scanCoreUpdateEvent)
}

// AppendReplacementGateEvaluation inserts a gate readiness evaluation and FIFO-prunes rows past MaxReplacementGateEvaluations by rowid.
func (s *Store) AppendReplacementGateEvaluation(ctx context.Context, eval *ReplacementGateEvaluation) error {
	if eval == nil {
		return errors.New("store: replacement gate evaluation must not be nil")
	}
	if err := rejectControlChars("actor", eval.Actor); err != nil {
		return err
	}
	evaluatedAt, err := normalizeGateTimestamp(eval.EvaluatedAt)
	if err != nil {
		return err
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO replacement_gate_evaluations (`+gateEvaluationColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		eval.ID, eval.OverallVerdict, eval.ReadyTracks, eval.BlockedTracks,
		eval.ShadowDaysTarget, eval.PanicShadowDaysTarget, eval.StandbyDaysTarget,
		boolToInt(eval.AdvisoryEstimateE16), boolToInt(eval.OwnerSignoffRequired),
		boolToInt(eval.AuditChainValid), eval.AuditEntryCount,
		eval.TracksJSON, eval.ReportSHA256, eval.Actor, evaluatedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	if err := pruneReplacementGateEvaluationsTx(ctx, tx); err != nil {
		return err
	}
	eval.EvaluatedAt = evaluatedAt
	return tx.Commit()
}

// GetReplacementGateEvaluation returns a replacement_gate_evaluations row by ID or ErrNotFound.
func (s *Store) GetReplacementGateEvaluation(ctx context.Context, id string) (ReplacementGateEvaluation, error) {
	return getEdgeByID(ctx, s.reader, "replacement_gate_evaluations", gateEvaluationColumns, id, scanReplacementGateEvaluation)
}

// ListReplacementGateEvaluations lists replacement_gate_evaluations optionally filtered by verdict, newest insertion first.
func (s *Store) ListReplacementGateEvaluations(ctx context.Context, verdict string, limit int) ([]ReplacementGateEvaluation, error) {
	var clauses []string
	var args []any
	if verdict != "" {
		clauses, args = append(clauses, "overall_verdict=?"), append(args, verdict)
	}
	return listArchiveRows(ctx, s.reader, "replacement_gate_evaluations", gateEvaluationColumns, clauses, args, "rowid DESC", limit, scanReplacementGateEvaluation)
}
