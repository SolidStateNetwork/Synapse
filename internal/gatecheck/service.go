package gatecheck

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func isSafeActorByte(b byte) bool {
	if b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' {
		return true
	}
	switch b {
	case '.', '_', ':', '@', '/', ' ', '-':
		return true
	default:
		return false
	}
}

func validateActor(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f || !isSafeActorByte(raw[i]) {
			return "", fmt.Errorf("%w: actor contains invalid characters", ErrInvalidConfig)
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: actor must not be whitespace-only", ErrInvalidConfig)
	}
	if len(trimmed) > MaxActorLength {
		return "", fmt.Errorf("%w: actor exceeds %d bytes", ErrInvalidConfig, MaxActorLength)
	}
	return trimmed, nil
}

func normalizeConfig(cfg Config) (Config, error) {
	if cfg.ShadowDaysTarget < 0 || cfg.ShadowDaysTarget > MaxDaysTarget {
		return Config{}, fmt.Errorf("%w: shadow_days_target out of range", ErrInvalidConfig)
	}
	if cfg.PanicShadowDaysTarget < 0 || cfg.PanicShadowDaysTarget > MaxDaysTarget {
		return Config{}, fmt.Errorf("%w: panic_shadow_days_target out of range", ErrInvalidConfig)
	}
	if cfg.StandbyDaysTarget < 0 || cfg.StandbyDaysTarget > MaxDaysTarget {
		return Config{}, fmt.Errorf("%w: standby_days_target out of range", ErrInvalidConfig)
	}
	if cfg.ShadowDaysTarget == 0 {
		cfg.ShadowDaysTarget = DefaultShadowDaysTarget
	}
	if cfg.PanicShadowDaysTarget == 0 {
		cfg.PanicShadowDaysTarget = DefaultPanicShadowDaysTarget
	}
	if cfg.StandbyDaysTarget == 0 {
		cfg.StandbyDaysTarget = DefaultStandbyDaysTarget
	}
	actor, err := validateActor(cfg.Actor)
	if err != nil {
		return Config{}, err
	}
	cfg.Actor = actor
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return cfg, nil
}

func checkAudit(ctx context.Context, verifier AuditVerifier) auditStatus {
	rep, err := verifier.Verify(ctx)
	if err != nil || rep == nil {
		return auditStatus{valid: false, entries: 0, reason: "audit_verify_error"}
	}
	if rep.TotalEntries < 0 {
		return auditStatus{valid: false, entries: 0, reason: "audit_verify_error"}
	}
	if !rep.Valid {
		return auditStatus{valid: false, entries: rep.TotalEntries, reason: "audit_chain_invalid"}
	}
	if rep.TotalEntries == 0 {
		return auditStatus{valid: true, entries: 0, reason: "audit_chain_empty"}
	}
	return auditStatus{valid: true, entries: rep.TotalEntries, reason: ""}
}

// computeReportSHA256 hashes the canonical Go json.Marshal payload of r with ReportSHA256 cleared.
// Note: Go's json.Marshal escapes '<', '>', and '&'; the digest binds the report object offline only.
func computeReportSHA256(r *Report) (string, error) {
	clone := *r
	clone.ReportSHA256 = ""
	raw, err := json.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("gatecheck: marshal report digest payload: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func marshalTracksJSON(tracks []TrackReport, maxBytes int) ([]byte, error) {
	raw, err := json.Marshal(tracks)
	if err != nil {
		return nil, fmt.Errorf("gatecheck: marshal tracks_json: %w", err)
	}
	if len(raw) > maxBytes {
		return nil, ErrTracksPayloadTooLarge
	}
	return raw, nil
}

func newEvaluationID(now time.Time) (string, error) {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("gatecheck: generate evaluation id: %w", err)
	}
	return fmt.Sprintf("gate-%s-%s", now.UTC().Format("20060102T150405Z"), hex.EncodeToString(buf[:])), nil
}

// Evaluate runs a strictly read-only replacement-gate readiness evaluation across all 8 tracks.
// Writes occur only when cfg.Persist is true, appending a single summary row to replacement_gate_evaluations.
func Evaluate(ctx context.Context, st *store.Store, verifier AuditVerifier, cfg Config) (*Report, error) {
	if st == nil || st.ReaderDB() == nil {
		return nil, fmt.Errorf("%w: store must not be nil", ErrInvalidConfig)
	}
	if verifier == nil {
		return nil, fmt.Errorf("%w: audit verifier must not be nil", ErrInvalidConfig)
	}
	if typed, ok := verifier.(*audit.Logger); ok && typed == nil {
		return nil, fmt.Errorf("%w: audit verifier must not be nil", ErrInvalidConfig)
	}
	norm, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	nowUTC := norm.Now().UTC()
	as := checkAudit(ctx, verifier)
	db := st.ReaderDB()

	t1, err := evalTrackHealthStatus(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t2, err := evalTrackAlertsLogs(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t3, err := evalTrackAISentinel(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t4, err := evalTrackBackupOrch(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t5, err := evalTrackPanicBreakglass(ctx, st, nowUTC, norm.PanicShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t6, err := evalTrackStacksDeployEdgeSecurity(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t7, err := evalTrackStage6NextjsMJS(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}
	t8, err := evalTrackArchiveCompliance(ctx, db, nowUTC, norm.ShadowDaysTarget, norm.StandbyDaysTarget, as)
	if err != nil {
		return nil, err
	}

	tracks := []TrackReport{t1, t2, t3, t4, t5, t6, t7, t8}
	readyCount := 0
	blockedCount := 0
	var topReasons []string
	if as.reason != "" {
		topReasons = append(topReasons, as.reason)
	}
	for _, tr := range tracks {
		if tr.Verdict == VerdictReadyForOwnerReview {
			readyCount++
		} else {
			blockedCount++
			topReasons = append(topReasons, tr.ReasonCodes...)
		}
	}

	verdict := VerdictBlocked
	if readyCount == len(tracks) && as.valid && as.entries > 0 {
		verdict = VerdictReadyForOwnerReview
	}

	report := &Report{
		SchemaVersion:         SchemaVersion,
		OverallVerdict:        verdict,
		ReadyTracks:           readyCount,
		BlockedTracks:         blockedCount,
		ShadowDaysTarget:      norm.ShadowDaysTarget,
		PanicShadowDaysTarget: norm.PanicShadowDaysTarget,
		StandbyDaysTarget:     norm.StandbyDaysTarget,
		AdvisoryEstimateE16:   true,
		OwnerSignoffRequired:  true,
		CutoverAllowed:        false,
		AuditChainValid:       as.valid,
		AuditEntryCount:       as.entries,
		AuditReason:           as.reason,
		ReasonCodes:           dedupeSort(topReasons),
		Tracks:                tracks,
		Actor:                 norm.Actor,
		EvaluatedAt:           nowUTC.Format(time.RFC3339),
	}
	digest, err := computeReportSHA256(report)
	if err != nil {
		return nil, err
	}
	report.ReportSHA256 = digest

	if norm.Persist {
		tracksBytes, err := marshalTracksJSON(report.Tracks, MaxTracksJSONBytes)
		if err != nil {
			return nil, err
		}
		evalID, err := newEvaluationID(nowUTC)
		if err != nil {
			return nil, err
		}
		row := &store.ReplacementGateEvaluation{
			ID:                    evalID,
			OverallVerdict:        report.OverallVerdict,
			ReadyTracks:           report.ReadyTracks,
			BlockedTracks:         report.BlockedTracks,
			ShadowDaysTarget:      report.ShadowDaysTarget,
			PanicShadowDaysTarget: report.PanicShadowDaysTarget,
			StandbyDaysTarget:     report.StandbyDaysTarget,
			AdvisoryEstimateE16:   true,
			OwnerSignoffRequired:  true,
			AuditChainValid:       report.AuditChainValid,
			AuditEntryCount:       report.AuditEntryCount,
			TracksJSON:            string(tracksBytes),
			ReportSHA256:          report.ReportSHA256,
			Actor:                 report.Actor,
			EvaluatedAt:           report.EvaluatedAt,
		}
		if err := st.AppendReplacementGateEvaluation(ctx, row); err != nil {
			return nil, fmt.Errorf("gatecheck: persist evaluation: %w", err)
		}
	}

	return report, nil
}
