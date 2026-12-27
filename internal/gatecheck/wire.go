package gatecheck

import (
	"context"
	"errors"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
)

const (
	// SchemaVersion identifies the replacement-gate report contract.
	SchemaVersion = "synapse.replacement-gates.v1"

	// DefaultShadowDaysTarget is the advisory parallel shadow run window (E16 [OPEN]).
	DefaultShadowDaysTarget = 14
	// DefaultPanicShadowDaysTarget is the extended advisory shadow run window for break-glass panic (E16 [OPEN]).
	DefaultPanicShadowDaysTarget = 28
	// DefaultStandbyDaysTarget is the advisory warm-standby window before decommissioning legacy systems (E16 [OPEN]).
	DefaultStandbyDaysTarget = 30
	// MaxDaysTarget bounds configurable day targets to prevent invalid windows.
	MaxDaysTarget = 3650
	// MaxTracksJSONBytes mirrors the SQLite CHECK constraint on replacement_gate_evaluations.tracks_json.
	MaxTracksJSONBytes = 65536
	// MaxActorLength mirrors the SQLite CHECK constraint on replacement_gate_evaluations.actor.
	MaxActorLength = 96

	// VerdictReadyForOwnerReview indicates all technical criteria passed; owner sign-off and standby remain mandatory.
	VerdictReadyForOwnerReview = "ready_for_owner_review"
	// VerdictBlocked indicates at least one technical criterion or audit check did not pass.
	VerdictBlocked = "blocked"

	// StatusPassed marks a satisfied technical criterion.
	StatusPassed = "passed"
	// StatusBlocked marks an unsatisfied technical criterion.
	StatusBlocked = "blocked"
	// StatusPendingOwnerSignoff marks criterion 4, which never auto-passes.
	StatusPendingOwnerSignoff = "pending_owner_signoff"
	// StatusParallelActive marks criterion 5 (warm standby), which never auto-passes.
	StatusParallelActive = "parallel_active"

	// Track8CleanRoomNote documents [BB-128] auth audit IP redaction and the advisory check for historical pre-[BB-128] DB rows.
	Track8CleanRoomNote = "advisory_history_check: new internal/auth writes emit HMAC ip_tag digests ([BB-128]); historical pre-[BB-128] audit_logs rows with raw-ip literals remain subject to 422 clean_room_violation review before archive cut-over"
)

var (
	// ErrInvalidConfig is returned when Evaluate receives a nil store, nil verifier, or out-of-range targets.
	ErrInvalidConfig = errors.New("gatecheck: invalid evaluation configuration")
	// ErrNilReport is returned when rendering helpers receive a nil report.
	ErrNilReport = errors.New("gatecheck: report must not be nil")
	// ErrTracksPayloadTooLarge is returned if serialized tracks JSON exceeds MaxTracksJSONBytes.
	ErrTracksPayloadTooLarge = errors.New("gatecheck: serialized tracks payload exceeds size limit")
)

// AuditVerifier verifies the append-only SHA-256 audit log chain without mutating state.
// *audit.Logger implements this interface directly.
type AuditVerifier interface {
	Verify(ctx context.Context) (*audit.VerifyReport, error)
}

// Config configures a read-only replacement-gate evaluation.
type Config struct {
	ShadowDaysTarget      int
	PanicShadowDaysTarget int
	StandbyDaysTarget     int
	Actor                 string
	Persist               bool
	Now                   func() time.Time
}

// CriterionResult captures the honest status of one mandatory gate criterion (docs/ROADMAP.md section 4).
type CriterionResult struct {
	Name                 string `json:"name"`
	Status               string `json:"status"`
	Summary              string `json:"summary"`
	AdvisoryEstimateE16  bool   `json:"advisory_estimate_e16,omitempty"`
	OwnerSignoffRequired bool   `json:"owner_signoff_required,omitempty"`
	ObservedDays         int    `json:"observed_days,omitempty"`
	TargetDays           int    `json:"target_days,omitempty"`
}

// TrackReport captures readiness evidence for a single replacement track.
type TrackReport struct {
	ID                 string            `json:"id"`
	Phase              string            `json:"phase"`
	Verdict            string            `json:"verdict"`
	RollbackAnchor     string            `json:"rollback_anchor"`
	ObservedShadowDays int               `json:"observed_shadow_days"`
	ShadowDaysTarget   int               `json:"shadow_days_target"`
	ReasonCodes        []string          `json:"reason_codes"`
	Criteria           []CriterionResult `json:"criteria"`
	TableCounts        map[string]int    `json:"table_counts"`
	Notes              []string          `json:"notes"`
}

// Report captures the complete read-only readiness evaluation across all eight replacement tracks.
// CutoverAllowed is unconditionally false.
type Report struct {
	SchemaVersion         string        `json:"schema_version"`
	OverallVerdict        string        `json:"overall_verdict"`
	ReadyTracks           int           `json:"ready_tracks"`
	BlockedTracks         int           `json:"blocked_tracks"`
	ShadowDaysTarget      int           `json:"shadow_days_target"`
	PanicShadowDaysTarget int           `json:"panic_shadow_days_target"`
	StandbyDaysTarget     int           `json:"standby_days_target"`
	AdvisoryEstimateE16   bool          `json:"advisory_estimate_e16"`
	OwnerSignoffRequired  bool          `json:"owner_signoff_required"`
	CutoverAllowed        bool          `json:"cutover_allowed"`
	AuditChainValid       bool          `json:"audit_chain_valid"`
	AuditEntryCount       int           `json:"audit_entry_count"`
	AuditReason           string        `json:"audit_reason,omitempty"`
	ReasonCodes           []string      `json:"reason_codes"`
	Tracks                []TrackReport `json:"tracks"`
	ReportSHA256          string        `json:"report_sha256"`
	Actor                 string        `json:"actor"`
	EvaluatedAt           string        `json:"evaluated_at"`
}

type auditStatus struct {
	valid   bool
	entries int
	reason  string
}
