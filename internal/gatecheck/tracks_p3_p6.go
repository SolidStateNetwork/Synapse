package gatecheck

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type countQuery struct {
	label string
	sql   string
}

type spanQuery struct {
	label string
	sql   string
}

func queryCounts(ctx context.Context, db *sql.DB, specs []countQuery) (map[string]int, error) {
	out := make(map[string]int, len(specs))
	for _, sp := range specs {
		var n int
		if err := db.QueryRowContext(ctx, sp.sql).Scan(&n); err != nil {
			return nil, fmt.Errorf("count query %s: %w", sp.label, err)
		}
		out[sp.label] = n
	}
	return out, nil
}

func querySpanDays(ctx context.Context, db *sql.DB, nowUTC time.Time, specs []spanQuery) (int, error) {
	nowArg := sql.Named("now", nowUTC.UTC().Format(time.RFC3339Nano))
	var minJD, maxJD float64
	hasMin, hasMax := false, false
	for _, sp := range specs {
		var lo, hi sql.NullFloat64
		if err := db.QueryRowContext(ctx, sp.sql, nowArg).Scan(&lo, &hi); err != nil {
			return 0, fmt.Errorf("span query %s: %w", sp.label, err)
		}
		if lo.Valid && (!hasMin || lo.Float64 < minJD) {
			minJD = lo.Float64
			hasMin = true
		}
		if hi.Valid && (!hasMax || hi.Float64 > maxJD) {
			maxJD = hi.Float64
			hasMax = true
		}
	}
	if !hasMin || !hasMax || maxJD <= minJD {
		return 0, nil
	}
	return int(math.Floor(maxJD - minJD)), nil
}

func buildTrackReport(
	id, phase, anchor string,
	observedDays, shadowTarget, standbyTarget int,
	liveDrillOK bool,
	liveDrillSummary string,
	liveDrillReason string,
	extraReasons []string,
	counts map[string]int,
	notes []string,
	as auditStatus,
) TrackReport {
	reasons := make([]string, 0, len(extraReasons)+4)
	shadowStatus := StatusPassed
	shadowSummary := fmt.Sprintf("observed %d days against advisory target %d days (E16 [OPEN])", observedDays, shadowTarget)
	if observedDays < shadowTarget {
		shadowStatus = StatusBlocked
		reasons = append(reasons, "shadow_window_short")
	}

	drillStatus := StatusPassed
	if !liveDrillOK {
		drillStatus = StatusBlocked
		if liveDrillReason != "" {
			reasons = append(reasons, liveDrillReason)
		}
	}

	auditCritStatus := StatusPassed
	auditSummary := fmt.Sprintf("audit chain valid (%d entries)", as.entries)
	if as.reason != "" {
		auditCritStatus = StatusBlocked
		auditSummary = "audit chain blocked: " + as.reason
		reasons = append(reasons, as.reason)
	}

	reasons = append(reasons, extraReasons...)
	reasons = dedupeSort(reasons)

	verdict := VerdictReadyForOwnerReview
	if len(reasons) > 0 {
		verdict = VerdictBlocked
	}
	if notes == nil {
		notes = []string{}
	}

	return TrackReport{
		ID:                 id,
		Phase:              phase,
		Verdict:            verdict,
		RollbackAnchor:     anchor,
		ObservedShadowDays: observedDays,
		ShadowDaysTarget:   shadowTarget,
		ReasonCodes:        reasons,
		TableCounts:        counts,
		Notes:              notes,
		Criteria: []CriterionResult{
			{
				Name:                "shadow_run",
				Status:              shadowStatus,
				Summary:             shadowSummary,
				AdvisoryEstimateE16: true,
				ObservedDays:        observedDays,
				TargetDays:          shadowTarget,
			},
			{
				Name:    "live_drill",
				Status:  drillStatus,
				Summary: liveDrillSummary,
			},
			{
				Name:    "rollback_plan",
				Status:  StatusPassed,
				Summary: "rollback procedure anchored at " + anchor,
			},
			{
				Name:                 "owner_signoff",
				Status:               StatusPendingOwnerSignoff,
				Summary:              "explicit project owner sign-off required; never auto-passes",
				OwnerSignoffRequired: true,
			},
			{
				Name:                "warm_standby",
				Status:              StatusParallelActive,
				Summary:             fmt.Sprintf("keep legacy service in warm standby for %d days (E16 [OPEN])", standbyTarget),
				AdvisoryEstimateE16: true,
				TargetDays:          standbyTarget,
			},
			{
				Name:    "blackbox_audit",
				Status:  auditCritStatus,
				Summary: auditSummary,
			},
		},
	}
}

func dedupeSort(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func drillReason(ok bool, total int) string {
	if ok {
		return ""
	}
	if total > 0 {
		return "live_drill_not_verified"
	}
	return "live_drill_missing"
}

func evalTrackHealthStatus(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "health_monitors", sql: `SELECT count(*) FROM health_monitors`},
		{label: "health_probe_samples", sql: `SELECT count(*) FROM health_probe_samples`},
		{label: "health_incidents", sql: `SELECT count(*) FROM health_incidents`},
		{label: "status_pages", sql: `SELECT count(*) FROM status_pages`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "health_monitors", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM health_monitors WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "health_probe_samples", sql: `SELECT min(julianday(ts)), max(julianday(ts)) FROM health_probe_samples WHERE julianday(ts) IS NOT NULL AND julianday(ts) <= julianday(:now)`},
		{label: "health_incidents", sql: `SELECT min(julianday(started_at)), max(julianday(started_at)) FROM health_incidents WHERE julianday(started_at) IS NOT NULL AND julianday(started_at) <= julianday(:now)`},
		{label: "status_pages", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM status_pages WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	incidents := counts["health_incidents"]
	drillOK := incidents >= 1
	summary := fmt.Sprintf("health_incidents=%d recorded", incidents)
	if !drillOK {
		summary = "no health_incidents recorded yet"
	}
	return buildTrackReport(
		"health_status", "P3", "docs/REPLACEMENT_GATES.md#track-1-p3-health_status",
		days, shadowTarget, standbyTarget, drillOK, summary, drillReason(drillOK, 0), nil, counts, nil, as,
	), nil
}

func evalTrackAlertsLogs(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "alert_rules", sql: `SELECT count(*) FROM alert_rules`},
		{label: "alert_deliveries", sql: `SELECT count(*) FROM alert_deliveries`},
		{label: "alert_deliveries_delivered", sql: `SELECT count(*) FROM alert_deliveries WHERE status = 'delivered'`},
		{label: "log_saved_queries", sql: `SELECT count(*) FROM log_saved_queries`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "alert_rules", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM alert_rules WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "alert_deliveries", sql: `SELECT min(julianday(attempted_at)), max(julianday(attempted_at)) FROM alert_deliveries WHERE julianday(attempted_at) IS NOT NULL AND julianday(attempted_at) <= julianday(:now)`},
		{label: "log_saved_queries", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM log_saved_queries WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	delivered, total := counts["alert_deliveries_delivered"], counts["alert_deliveries"]
	drillOK := delivered >= 1
	return buildTrackReport(
		"alerts_logs", "P4", "docs/REPLACEMENT_GATES.md#track-2-p4-alerts_logs",
		days, shadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("delivered alert_deliveries=%d of %d", delivered, total),
		drillReason(drillOK, total), nil, counts, nil, as,
	), nil
}

func evalTrackAISentinel(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "ai_conversations", sql: `SELECT count(*) FROM ai_conversations`},
		{label: "ai_provider_usage", sql: `SELECT count(*) FROM ai_provider_usage`},
		{label: "events_ai_triage_completed", sql: `SELECT count(*) FROM events WHERE topic = 'ai.triage.completed'`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "ai_conversations", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM ai_conversations WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "ai_provider_usage", sql: `SELECT min(julianday(recorded_at)), max(julianday(recorded_at)) FROM ai_provider_usage WHERE julianday(recorded_at) IS NOT NULL AND julianday(recorded_at) <= julianday(:now)`},
		{label: "events_ai_triage", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM events WHERE topic = 'ai.triage.completed' AND julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	triages := counts["events_ai_triage_completed"]
	drillOK := triages >= 1
	return buildTrackReport(
		"ai_sentinel", "P5", "docs/REPLACEMENT_GATES.md#track-3-p5-ai_sentinel",
		days, shadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("ai.triage.completed events=%d", triages),
		drillReason(drillOK, 0), nil, counts, nil, as,
	), nil
}

func evalTrackBackupOrch(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "backup_policies", sql: `SELECT count(*) FROM backup_policies`},
		{label: "backup_runs", sql: `SELECT count(*) FROM backup_runs`},
		{label: "backup_restore_drills", sql: `SELECT count(*) FROM backup_restore_drills`},
		{label: "backup_restore_drills_verified", sql: `SELECT count(*) FROM backup_restore_drills WHERE verified = 1`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "backup_policies", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM backup_policies WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "backup_runs", sql: `SELECT min(julianday(started_at)), max(julianday(started_at)) FROM backup_runs WHERE julianday(started_at) IS NOT NULL AND julianday(started_at) <= julianday(:now)`},
		{label: "backup_restore_drills", sql: `SELECT min(julianday(checked_at)), max(julianday(checked_at)) FROM backup_restore_drills WHERE julianday(checked_at) IS NOT NULL AND julianday(checked_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	verified, total := counts["backup_restore_drills_verified"], counts["backup_restore_drills"]
	drillOK := verified >= 1
	return buildTrackReport(
		"backup_orch", "P6", "docs/REPLACEMENT_GATES.md#track-4-p6-backup_orch",
		days, shadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("verified backup_restore_drills=%d of %d", verified, total),
		drillReason(drillOK, total), nil, counts, nil, as,
	), nil
}

func evalTrackPanicBreakglass(ctx context.Context, st *store.Store, nowUTC time.Time, panicShadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	db := st.ReaderDB()
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "panic_states", sql: `SELECT count(*) FROM panic_states`},
		{label: "panic_drills", sql: `SELECT count(*) FROM panic_drills`},
		{label: "panic_drills_verified", sql: `SELECT count(*) FROM panic_drills WHERE verified = 1`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	chainValid, actionCount, err := st.VerifyPanicActionChain(ctx)
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "panic_states", sql: `SELECT min(julianday(updated_at)), max(julianday(updated_at)) FROM panic_states WHERE julianday(updated_at) IS NOT NULL AND julianday(updated_at) <= julianday(:now)`},
		{label: "panic_drills", sql: `SELECT min(julianday(checked_at)), max(julianday(checked_at)) FROM panic_drills WHERE julianday(checked_at) IS NOT NULL AND julianday(checked_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	var extra []string
	chainValidInt := 0
	if chainValid {
		chainValidInt = 1
		if actionCount == 0 {
			extra = append(extra, "panic_action_chain_empty")
		}
	} else {
		extra = append(extra, "panic_action_chain_invalid")
	}
	counts["panic_action_chain_valid"] = chainValidInt
	counts["panic_action_chain_entries"] = actionCount
	verified, total := counts["panic_drills_verified"], counts["panic_drills"]
	drillOK := verified >= 1 && chainValid && actionCount > 0
	return buildTrackReport(
		"panic_breakglass", "P6", "docs/REPLACEMENT_GATES.md#track-5-p6-panic_breakglass",
		days, panicShadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("verified panic_drills=%d of %d; action_chain_valid=%t (%d entries)", verified, total, chainValid, actionCount),
		drillReason(verified >= 1, total), extra, counts, nil, as,
	), nil
}
