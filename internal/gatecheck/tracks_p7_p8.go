package gatecheck

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

func evalTrackStacksDeployEdgeSecurity(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "stacks_definitions", sql: `SELECT count(*) FROM stacks_definitions`},
		{label: "deploy_rollbacks", sql: `SELECT count(*) FROM deploy_rollbacks`},
		{label: "deploy_rollbacks_succeeded", sql: `SELECT count(*) FROM deploy_rollbacks WHERE status = 'succeeded'`},
		{label: "edge_routes", sql: `SELECT count(*) FROM edge_routes`},
		{label: "security_findings", sql: `SELECT count(*) FROM security_findings`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "stacks_definitions", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM stacks_definitions WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "deploy_rollbacks", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM deploy_rollbacks WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "edge_routes", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM edge_routes WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "security_findings", sql: `SELECT min(julianday(first_seen_at)), max(julianday(last_seen_at)) FROM security_findings WHERE julianday(first_seen_at) IS NOT NULL AND julianday(last_seen_at) IS NOT NULL AND julianday(first_seen_at) <= julianday(:now) AND julianday(last_seen_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	succeeded, total := counts["deploy_rollbacks_succeeded"], counts["deploy_rollbacks"]
	drillOK := succeeded >= 1
	return buildTrackReport(
		"stacks_deploy_edge_security", "P7", "docs/REPLACEMENT_GATES.md#track-6-p7-stacks_deploy_edge_security",
		days, shadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("succeeded deploy_rollbacks=%d of %d", succeeded, total),
		drillReason(drillOK, total), nil, counts, nil, as,
	), nil
}

func evalTrackStage6NextjsMJS(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "blueprint_deployments", sql: `SELECT count(*) FROM blueprint_deployments`},
		{label: "playbooks", sql: `SELECT count(*) FROM playbooks`},
		{label: "playbook_runs", sql: `SELECT count(*) FROM playbook_runs`},
		{label: "playbook_runs_ok", sql: `SELECT count(*) FROM playbook_runs WHERE status IN ('succeeded','rolled_back')`},
		{label: "system_update_plans", sql: `SELECT count(*) FROM system_update_plans`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "blueprint_deployments", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM blueprint_deployments WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "playbooks", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM playbooks WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "playbook_runs", sql: `SELECT min(julianday(started_at)), max(julianday(started_at)) FROM playbook_runs WHERE julianday(started_at) IS NOT NULL AND julianday(started_at) <= julianday(:now)`},
		{label: "system_update_plans", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM system_update_plans WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	validRuns, totalRuns, plans := counts["playbook_runs_ok"], counts["playbook_runs"], counts["system_update_plans"]
	var extra []string
	if plans == 0 {
		extra = append(extra, "system_update_plan_missing")
	}
	drillOK := validRuns >= 1 && plans >= 1
	return buildTrackReport(
		"stage6_nextjs_mjs", "P7c", "docs/REPLACEMENT_GATES.md#track-7-p7c-stage6_nextjs_mjs",
		days, shadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("playbook_runs_ok=%d of %d; system_update_plans=%d", validRuns, totalRuns, plans),
		drillReason(validRuns >= 1, totalRuns), extra, counts, nil, as,
	), nil
}

func evalTrackArchiveCompliance(ctx context.Context, db *sql.DB, nowUTC time.Time, shadowTarget, standbyTarget int, as auditStatus) (TrackReport, error) {
	counts, err := queryCounts(ctx, db, []countQuery{
		{label: "archive_policies", sql: `SELECT count(*) FROM archive_policies`},
		{label: "archive_signed_digests", sql: `SELECT count(*) FROM archive_signed_digests`},
		{label: "archive_signed_digests_verified", sql: `SELECT count(*) FROM archive_signed_digests WHERE verified = 1`},
		{label: "archive_compliance_reports", sql: `SELECT count(*) FROM archive_compliance_reports`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	days, err := querySpanDays(ctx, db, nowUTC, []spanQuery{
		{label: "archive_policies", sql: `SELECT min(julianday(created_at)), max(julianday(created_at)) FROM archive_policies WHERE julianday(created_at) IS NOT NULL AND julianday(created_at) <= julianday(:now)`},
		{label: "archive_signed_digests", sql: `SELECT min(julianday(sealed_at)), max(julianday(sealed_at)) FROM archive_signed_digests WHERE julianday(sealed_at) IS NOT NULL AND julianday(sealed_at) <= julianday(:now)`},
		{label: "archive_compliance_reports", sql: `SELECT min(julianday(generated_at)), max(julianday(generated_at)) FROM archive_compliance_reports WHERE julianday(generated_at) IS NOT NULL AND julianday(generated_at) <= julianday(:now)`},
	})
	if err != nil {
		return TrackReport{}, err
	}
	verified, total, reports := counts["archive_signed_digests_verified"], counts["archive_signed_digests"], counts["archive_compliance_reports"]
	var extra []string
	if reports == 0 {
		extra = append(extra, "compliance_report_missing")
	}
	drillOK := verified >= 1 && reports >= 1
	return buildTrackReport(
		"archive_compliance", "P8", "docs/REPLACEMENT_GATES.md#track-8-p8-archive_compliance",
		days, shadowTarget, standbyTarget, drillOK,
		fmt.Sprintf("verified archive_signed_digests=%d of %d; compliance_reports=%d", verified, total, reports),
		drillReason(verified >= 1, total), extra, counts,
		[]string{Track8CleanRoomNote}, as,
	), nil
}
