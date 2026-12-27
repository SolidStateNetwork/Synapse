package gatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type stubAuditVerifier struct {
	report *audit.VerifyReport
	err    error
}

func (s stubAuditVerifier) Verify(_ context.Context) (*audit.VerifyReport, error) {
	return s.report, s.err
}

func openTestEnv(t *testing.T) (*store.Store, *audit.Logger) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lg, err := audit.New(st)
	if err != nil {
		t.Fatalf("new audit logger: %v", err)
	}
	return st, lg
}

func seedAllTracksReady(t *testing.T, st *store.Store, lg *audit.Logger, start, end time.Time) {
	t.Helper()
	ctx := context.Background()
	t0 := start.UTC().Format(time.RFC3339)
	t1 := end.UTC().Format(time.RFC3339)
	hex64 := strings.Repeat("a", 64)
	fp := "sha256:" + strings.Repeat("b", 16)
	db := st.WriterDB()

	stmts := []struct {
		sql  string
		args []any
	}{
		// Track 1: health_status
		{`INSERT INTO health_monitors (id,name,kind,target,created_at,updated_at) VALUES ('hm1','Web','http','http://example.invalid',?,?)`, []any{t0, t1}},
		{`INSERT INTO health_probe_samples (monitor_id,ts,state) VALUES ('hm1',?,'up')`, []any{t0}},
		{`INSERT INTO health_probe_samples (monitor_id,ts,state) VALUES ('hm1',?,'up')`, []any{t1}},
		{`INSERT INTO health_incidents (id,monitor_id,started_at,resolved_at,last_error_class) VALUES ('hi1','hm1',?,?,'timeout')`, []any{t0, t1}},
		{`INSERT INTO status_pages (id,slug,title,created_at,updated_at) VALUES ('sp1','main','Main',?,?)`, []any{t0, t1}},
		// Track 2: alerts_logs
		{`INSERT INTO alert_rules (id,name,event_types_json,severities_json,channels_json,created_at,updated_at) VALUES ('ar1','Rule','[]','[]','[]',?,?)`, []any{t0, t1}},
		{`INSERT INTO alert_deliveries (dedup_key,channel,status,attempted_at) VALUES ('dk1','ntfy','delivered',?)`, []any{t1}},
		{`INSERT INTO log_saved_queries (id,name,source,target,created_by,created_at,updated_at) VALUES ('lq1','Q','journald','synapse','admin',?,?)`, []any{t0, t1}},
		// Track 3: ai_sentinel
		{`INSERT INTO ai_conversations (id,title,created_by,created_at,updated_at) VALUES ('ac1','Triage','admin',?,?)`, []any{t0, t1}},
		{`INSERT INTO ai_provider_usage (scope,provider_id,provider_kind,model,recorded_at) VALUES ('default','p1','openai_compat','m1',?)`, []any{t1}},
		{`INSERT INTO events (topic,idempotency_key,payload_json,created_at) VALUES ('ai.triage.completed','evt-1','{}',?)`, []any{t1}},
		// Track 4: backup_orch
		{`INSERT INTO backup_policies (id,name,kind,interval_s,created_at,updated_at) VALUES ('bp1','Daily','core_archive',3600,?,?)`, []any{t0, t1}},
		{`INSERT INTO backup_runs (id,policy_id,status,started_at,completed_at) VALUES ('br1','bp1','succeeded',?,?)`, []any{t0, t1}},
		{`INSERT INTO backup_restore_drills (policy_id,run_id,verified,sqlite_header_ok,checked_at) VALUES ('bp1','br1',1,1,?)`, []any{t1}},
		// Track 5: panic_breakglass
		{`INSERT INTO panic_states (node_id,updated_at) VALUES ('node-1',?)`, []any{t0}},
		{`INSERT INTO panic_drills (id,node_id,key_id,actor,verified,action_chain_valid,checked_at) VALUES ('pd1','node-1','kid1','admin',1,1,?)`, []any{t1}},
		// Track 6: stacks_deploy_edge_security
		{`INSERT INTO stacks_definitions (id,project_id,node_id,name,created_at,updated_at) VALUES ('sd1','proj','node-1','app',?,?)`, []any{t0, t1}},
		{`INSERT INTO deploy_pipelines (id,project_id,name,environment,strategy,created_at,updated_at) VALUES ('dp1','proj','pipe','prod','canary',?,?)`, []any{t0, t1}},
		{`INSERT INTO deploy_rollbacks (id,pipeline_id,to_release_id,to_artifact_sha256,trigger_kind,actor,status,created_at) VALUES ('dr1','dp1','rel1',?,'manual','admin','succeeded',?)`, []any{hex64, t1}},
		{`INSERT INTO edge_routes (id,project_id,domain,upstream_service,upstream_port,tls_mode,autonomy_tier,plan_sha256,current_status,created_at,updated_at) VALUES ('er1','proj','app.example.invalid','web',8080,'auto_tls','TIER_2_WORKSPACE_JAIL',?,'applied',?,?)`, []any{hex64, t0, t1}},
		{`INSERT INTO security_findings (id,category,severity,summary,first_seen_at,last_seen_at) VALUES ('sf1','fim','low','clean',?,?)`, []any{t0, t1}},
		// Track 7: stage6_nextjs_mjs
		{`INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,autonomy_tier,current_status,created_at,updated_at) VALUES ('bd1','proj','node-1','bp',3000,'TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{t0, t1}},
		{`INSERT INTO playbooks (id,project_id,name,steps_json,created_at,updated_at) VALUES ('pb1','proj','restart','[]',?,?)`, []any{t0, t1}},
		{`INSERT INTO playbook_runs (id,playbook_id,project_id,trigger_kind,status,started_at,finished_at,created_at) VALUES ('pr1','pb1','proj','manual','succeeded',?,?,?)`, []any{t1, t1, t1}},
		{`INSERT INTO system_update_plans (id,project_id,target_kind,target_version,artifact_sha256,plan_sha256,current_status,created_at,updated_at) VALUES ('up1','proj','core','v2.5.2',?,?,'planned',?,?)`, []any{hex64, hex64, t1, t1}},
		// Track 8: archive_compliance
		{`INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,created_at,updated_at) VALUES ('ap1','proj','cpu','cpu_pct','daily',?,?)`, []any{t0, t1}},
		{`INSERT INTO archive_signed_digests (id,project_id,policy_id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,verified,verified_at,sealed_at) VALUES ('ad1','proj','ap1',1,1,1,?,?,?,?,?,1,?,?)`, []any{hex64, hex64, hex64, fp, hex64, t1, t1}},
		{`INSERT INTO archive_compliance_reports (id,project_id,policy_id,period_label,overall_status,summary_json,markdown,content_sha256,generated_at) VALUES ('acr1','proj','ap1','2026-12','compliant','{}','# ok',?,?)`, []any{hex64, t1}},
	}
	for i, s := range stmts {
		if _, err := db.ExecContext(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed stmt %d failed: %v", i, err)
		}
	}
	if _, err := st.AppendPanicAction(ctx, store.PanicActionInput{
		NodeID: "node-1", Actor: "admin", Source: "human", Action: "drill_completed",
		PreviousLevel: "DEFCON_5", TargetLevel: "DEFCON_5", Reason: "drill", CreatedAt: t1,
	}); err != nil {
		t.Fatalf("AppendPanicAction: %v", err)
	}
	if _, err := lg.Append(ctx, audit.EntryInput{
		Timestamp: end, Actor: "admin", Action: "gate.seed", Status: "ok", Summary: "seeded",
	}); err != nil {
		t.Fatalf("audit append: %v", err)
	}
}

func TestEvaluateValidationErrors(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()

	if _, err := Evaluate(ctx, nil, lg, Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil store: want ErrInvalidConfig, got %v", err)
	}
	if _, err := Evaluate(ctx, st, nil, Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil verifier: want ErrInvalidConfig, got %v", err)
	}
	for _, cfg := range []Config{
		{ShadowDaysTarget: -1},
		{ShadowDaysTarget: MaxDaysTarget + 1},
		{PanicShadowDaysTarget: -5},
		{PanicShadowDaysTarget: MaxDaysTarget + 1},
		{StandbyDaysTarget: -1},
		{StandbyDaysTarget: MaxDaysTarget + 1},
		{Actor: strings.Repeat("x", 97)},
	} {
		if _, err := Evaluate(ctx, st, lg, cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("cfg %+v: want ErrInvalidConfig, got %v", cfg, err)
		}
	}
}

func TestEvaluateEmptyStoreBlocksOnEmptyAuditAndZeroWindows(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	rep, err := Evaluate(ctx, st, lg, Config{Now: func() time.Time { return fixedNow }, Actor: "operator"})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if rep.OverallVerdict != VerdictBlocked {
		t.Fatalf("verdict = %q, want %q", rep.OverallVerdict, VerdictBlocked)
	}
	if rep.ReadyTracks != 0 || rep.BlockedTracks != 8 || len(rep.Tracks) != 8 {
		t.Fatalf("counts: ready=%d blocked=%d tracks=%d", rep.ReadyTracks, rep.BlockedTracks, len(rep.Tracks))
	}
	if !rep.AdvisoryEstimateE16 || !rep.OwnerSignoffRequired || rep.CutoverAllowed {
		t.Fatalf("policy flags violated: e16=%v owner=%v cutover=%v", rep.AdvisoryEstimateE16, rep.OwnerSignoffRequired, rep.CutoverAllowed)
	}
	if rep.ShadowDaysTarget != DefaultShadowDaysTarget || rep.PanicShadowDaysTarget != DefaultPanicShadowDaysTarget || rep.StandbyDaysTarget != DefaultStandbyDaysTarget {
		t.Fatalf("unexpected defaults: %+v", rep)
	}
	if rep.AuditReason != "audit_chain_empty" || !rep.AuditChainValid || rep.AuditEntryCount != 0 {
		t.Fatalf("unexpected audit status: reason=%q valid=%v count=%d", rep.AuditReason, rep.AuditChainValid, rep.AuditEntryCount)
	}
	if len(rep.ReportSHA256) != 64 {
		t.Fatalf("expected 64-hex digest, got %q", rep.ReportSHA256)
	}
	// Verify zero rows written when Persist is false.
	evals, err := st.ListReplacementGateEvaluations(ctx, "", 10)
	if err != nil || len(evals) != 0 {
		t.Fatalf("expected zero persisted evaluations, got %d (%v)", len(evals), err)
	}

	// Track 8 must reflect [BB-128] auth audit IP redaction plus historical pre-[BB-128] DB advisory.
	t8 := rep.Tracks[7]
	joinedNotes := strings.Join(t8.Notes, " ")
	if t8.ID != "archive_compliance" || len(t8.Notes) == 0 || !strings.Contains(joinedNotes, "[BB-128]") || !strings.Contains(joinedNotes, "clean_room_violation") {
		t.Fatalf("track 8 missing [BB-128] clean-room advisory note: %+v", t8)
	}
}

func TestEvaluateAllTracksReadyAndPersistAndExports(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()
	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	end := start.Add(29 * 24 * time.Hour)
	seedAllTracksReady(t, st, lg, start, end)

	fixedNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	rep1, err := Evaluate(ctx, st, lg, Config{
		Now:     func() time.Time { return fixedNow },
		Actor:   "admin",
		Persist: true,
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if rep1.OverallVerdict != VerdictReadyForOwnerReview {
		t.Fatalf("verdict=%q reasons=%v tracks=%+v", rep1.OverallVerdict, rep1.ReasonCodes, rep1.Tracks)
	}
	if rep1.ReadyTracks != 8 || rep1.BlockedTracks != 0 {
		t.Fatalf("ready=%d blocked=%d", rep1.ReadyTracks, rep1.BlockedTracks)
	}
	// CutoverAllowed, owner_signoff, and warm_standby NEVER auto-pass.
	if rep1.CutoverAllowed || !rep1.OwnerSignoffRequired || !rep1.AdvisoryEstimateE16 {
		t.Fatalf("invariant broken: cutover=%v owner=%v e16=%v", rep1.CutoverAllowed, rep1.OwnerSignoffRequired, rep1.AdvisoryEstimateE16)
	}
	wantAnchors := []string{
		"docs/REPLACEMENT_GATES.md#track-1-p3-health_status",
		"docs/REPLACEMENT_GATES.md#track-2-p4-alerts_logs",
		"docs/REPLACEMENT_GATES.md#track-3-p5-ai_sentinel",
		"docs/REPLACEMENT_GATES.md#track-4-p6-backup_orch",
		"docs/REPLACEMENT_GATES.md#track-5-p6-panic_breakglass",
		"docs/REPLACEMENT_GATES.md#track-6-p7-stacks_deploy_edge_security",
		"docs/REPLACEMENT_GATES.md#track-7-p7c-stage6_nextjs_mjs",
		"docs/REPLACEMENT_GATES.md#track-8-p8-archive_compliance",
	}
	for i, tr := range rep1.Tracks {
		if tr.RollbackAnchor != wantAnchors[i] {
			t.Errorf("track %d anchor = %q, want %q", i+1, tr.RollbackAnchor, wantAnchors[i])
		}
		if len(tr.Criteria) != 6 {
			t.Errorf("track %s criteria count = %d, want 6", tr.ID, len(tr.Criteria))
		}
		if tr.Criteria[3].Status != StatusPendingOwnerSignoff || !tr.Criteria[3].OwnerSignoffRequired {
			t.Errorf("track %s owner_signoff must never auto-pass: %+v", tr.ID, tr.Criteria[3])
		}
		if tr.Criteria[4].Status != StatusParallelActive || !tr.Criteria[4].AdvisoryEstimateE16 {
			t.Errorf("track %s warm_standby must remain parallel_active: %+v", tr.ID, tr.Criteria[4])
		}
	}

	// Deterministic digest when re-evaluated at same fixedNow.
	rep2, err := Evaluate(ctx, st, lg, Config{
		Now:   func() time.Time { return fixedNow },
		Actor: "admin",
	})
	if err != nil {
		t.Fatalf("second Evaluate: %v", err)
	}
	if rep1.ReportSHA256 != rep2.ReportSHA256 {
		t.Fatalf("non-deterministic ReportSHA256: %s vs %s", rep1.ReportSHA256, rep2.ReportSHA256)
	}

	// Verify persistence row written once.
	saved, err := st.ListReplacementGateEvaluations(ctx, "", 10)
	if err != nil || len(saved) != 1 {
		t.Fatalf("expected 1 persisted evaluation, got %d (%v)", len(saved), err)
	}
	if saved[0].ReportSHA256 != rep1.ReportSHA256 || saved[0].ReadyTracks != 8 || saved[0].BlockedTracks != 0 {
		t.Fatalf("unexpected persisted evaluation: %+v", saved[0])
	}

	// Verify JSON & Markdown exports and clean-room output (zero raw test URL).
	rawJSON, err := RenderJSON(rep1)
	if err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	if !strings.HasSuffix(string(rawJSON), "\n") || !json.Valid(rawJSON) {
		t.Fatalf("invalid RenderJSON output")
	}
	md, err := RenderMarkdown(rep1)
	if err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	for _, needle := range []string{
		"ready_for_owner_review", "cutover_allowed: false", "E16 [OPEN]",
		"archive_compliance", "clean_room_violation", "422",
	} {
		if !strings.Contains(md, needle) {
			t.Errorf("markdown missing %q", needle)
		}
	}
	if strings.Contains(string(rawJSON), "example.invalid") || strings.Contains(md, "example.invalid") {
		t.Fatal("clean-room violation: raw target leaked into rendered export")
	}
	if _, err := RenderJSON(nil); !errors.Is(err, ErrNilReport) {
		t.Fatalf("RenderJSON(nil): want ErrNilReport, got %v", err)
	}
	if _, err := RenderMarkdown(nil); !errors.Is(err, ErrNilReport) {
		t.Fatalf("RenderMarkdown(nil): want ErrNilReport, got %v", err)
	}
}

func TestEvaluateTamperedAuditPanicChainAndPartialWindow(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(15 * 24 * time.Hour) // 15 days: passes 14-day shadow, blocks 28-day panic!
	seedAllTracksReady(t, st, lg, start, end)

	// Tamper panic_action_log entry hash to prove Track 5 catches it.
	badHash := strings.Repeat("0", 64)
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE panic_action_log SET entry_hash = ? WHERE seq = 1`, badHash); err != nil {
		t.Fatal(err)
	}

	rep, err := Evaluate(ctx, st, lg, Config{})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if rep.OverallVerdict != VerdictBlocked || rep.ReadyTracks != 7 || rep.BlockedTracks != 1 {
		t.Fatalf("expected 7 ready / 1 blocked (panic), got verdict=%q ready=%d blocked=%d", rep.OverallVerdict, rep.ReadyTracks, rep.BlockedTracks)
	}
	panicReasons := strings.Join(rep.Tracks[4].ReasonCodes, ",")
	if !strings.Contains(panicReasons, "shadow_window_short") || !strings.Contains(panicReasons, "panic_action_chain_invalid") {
		t.Fatalf("unexpected panic reasons: %q", panicReasons)
	}

	// Tampered audit chain blocks ALL 8 tracks.
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE audit_logs SET summary = 'tampered' WHERE seq = 1`); err != nil {
		t.Fatal(err)
	}
	repBadAudit, err := Evaluate(ctx, st, lg, Config{})
	if err != nil {
		t.Fatalf("Evaluate tampered audit: %v", err)
	}
	if repBadAudit.OverallVerdict != VerdictBlocked || repBadAudit.AuditReason != "audit_chain_invalid" || repBadAudit.AuditChainValid || repBadAudit.ReadyTracks != 0 {
		t.Fatalf("expected all blocked on invalid audit chain: verdict=%q reason=%q ready=%d", repBadAudit.OverallVerdict, repBadAudit.AuditReason, repBadAudit.ReadyTracks)
	}

	// Verifier returning error or nil report fails closed.
	repErr, err := Evaluate(ctx, st, stubAuditVerifier{err: errors.New("boom")}, Config{})
	if err != nil || repErr.OverallVerdict != VerdictBlocked || repErr.AuditReason != "audit_verify_error" {
		t.Fatalf("expected audit_verify_error blocked report, got %+v (%v)", repErr, err)
	}
	repNil, err := Evaluate(ctx, st, stubAuditVerifier{}, Config{})
	if err != nil || repNil.OverallVerdict != VerdictBlocked || repNil.AuditReason != "audit_verify_error" {
		t.Fatalf("expected audit_verify_error on nil verify report, got %+v (%v)", repNil, err)
	}
}

func TestEvaluateUnverifiedDrillsAndQueryErrors(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()
	ts := "2026-12-26T12:00:00Z"
	hex64 := strings.Repeat("a", 64)
	fp := "sha256:" + strings.Repeat("b", 16)
	db := st.WriterDB()

	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO alert_deliveries (dedup_key,channel,status,attempted_at) VALUES ('dk-fail','ntfy','failed',?)`, []any{ts}},
		{`INSERT INTO backup_policies (id,name,kind,interval_s,created_at,updated_at) VALUES ('bp1','Daily','core_archive',3600,?,?)`, []any{ts, ts}},
		{`INSERT INTO backup_runs (id,policy_id,status,started_at) VALUES ('br1','bp1','failed',?)`, []any{ts}},
		{`INSERT INTO backup_restore_drills (policy_id,run_id,verified,checked_at) VALUES ('bp1','br1',0,?)`, []any{ts}},
		{`INSERT INTO panic_drills (id,node_id,key_id,actor,verified,checked_at) VALUES ('pd-fail','n1','k1','admin',0,?)`, []any{ts}},
		{`INSERT INTO deploy_pipelines (id,project_id,name,environment,strategy,created_at,updated_at) VALUES ('dp1','proj','p','prod','canary',?,?)`, []any{ts, ts}},
		{`INSERT INTO deploy_rollbacks (id,pipeline_id,to_release_id,to_artifact_sha256,trigger_kind,actor,status,created_at) VALUES ('dr-fail','dp1','r1',?,'manual','admin','failed',?)`, []any{hex64, ts}},
		{`INSERT INTO playbooks (id,project_id,name,steps_json,created_at,updated_at) VALUES ('pb1','proj','n','[]',?,?)`, []any{ts, ts}},
		{`INSERT INTO playbook_runs (id,playbook_id,project_id,trigger_kind,status,started_at,finished_at,created_at) VALUES ('pr-fail','pb1','proj','manual','failed',?,?,?)`, []any{ts, ts, ts}},
		{`INSERT INTO archive_signed_digests (id,project_id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,verified,sealed_at) VALUES ('ad-fail','proj',1,1,1,?,?,?,?,?,0,?)`, []any{hex64, hex64, hex64, fp, hex64, ts}},
	}
	for i, s := range stmts {
		if _, err := db.ExecContext(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("unverified seed %d: %v", i, err)
		}
	}

	rep, err := Evaluate(ctx, st, lg, Config{
		ShadowDaysTarget:      7,
		PanicShadowDaysTarget: 14,
		StandbyDaysTarget:     21,
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if rep.ShadowDaysTarget != 7 || rep.PanicShadowDaysTarget != 14 || rep.StandbyDaysTarget != 21 {
		t.Fatalf("custom targets ignored: %+v", rep)
	}
	for _, idx := range []int{1, 3, 4, 5, 6, 7} {
		reasons := strings.Join(rep.Tracks[idx].ReasonCodes, ",")
		if !strings.Contains(reasons, "live_drill_not_verified") {
			t.Errorf("track %s expected live_drill_not_verified, got %q", rep.Tracks[idx].ID, reasons)
		}
	}

	// Dropping replacement_gate_evaluations triggers Persist failure path cleanly.
	if _, err := db.ExecContext(ctx, `DROP TABLE replacement_gate_evaluations`); err != nil {
		t.Fatal(err)
	}
	if _, err := Evaluate(ctx, st, lg, Config{Persist: true}); err == nil {
		t.Fatal("expected persist error after dropping replacement_gate_evaluations")
	}

	// Closed DB fails cleanly on read queries.
	_ = st.Close()
	if _, err := Evaluate(ctx, st, lg, Config{}); err == nil {
		t.Fatal("expected error evaluating closed store")
	}

	// Test missing table error in each track query helper via fresh DBs.
	for _, tbl := range []string{
		"health_monitors", "alert_rules", "ai_conversations",
		"backup_policies", "panic_states", "stacks_definitions",
		"blueprint_deployments", "archive_policies",
	} {
		tmp, tmpLg := openTestEnv(t)
		if _, err := tmp.WriterDB().ExecContext(ctx, `DROP TABLE `+tbl); err != nil {
			t.Fatalf("drop %s: %v", tbl, err)
		}
		if _, err := Evaluate(ctx, tmp, tmpLg, Config{}); err == nil {
			t.Errorf("expected error when table %s missing", tbl)
		}
	}
}
