package securitysvc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestFIMBaselineAndEvaluationLifecycle(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)

	shaA := strings.Repeat("A", 64)
	shaB := strings.Repeat("b", 64)
	// Reject invalid paths, duplicates, bad sha, bad mode.
	for _, bad := range []FIMFileEntry{
		{Path: "relative/path", SHA256: shaA},
		{Path: "/etc/../passwd", SHA256: shaA},
		{Path: "/etc/hosts/", SHA256: shaA},
		{Path: "/etc//hosts", SHA256: shaA},
		{Path: "/etc/hosts", SHA256: "short"},
		{Path: "/etc/hosts", SHA256: shaA, Mode: "999"},
	} {
		if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{
			ID: "fim-bad", ProjectID: "proj-1", NodeID: "node-a", Name: "Bad", Files: []FIMFileEntry{bad},
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %+v, got %v", bad, err)
		}
	}

	base, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{
		ID: "fim-core", ProjectID: "proj-1", NodeID: "node-a", Name: "Core Configs",
		Files: []FIMFileEntry{
			{Path: "/etc/ssh/sshd_config", SHA256: shaA, Mode: "600"},
			{Path: "/etc/hosts", SHA256: shaB, Mode: "0644"},
		},
		Actor: "alice",
	})
	if err != nil {
		t.Fatalf("UpsertFIMBaseline: %v", err)
	}
	if !strings.Contains(base.FilesJSON, `"mode":"0600"`) {
		t.Fatalf("expected 3-digit mode padded to 0600: %s", base.FilesJSON)
	}

	// Drift evaluation opens finding with baseline_id.
	driftResp, err := env.svc.EvaluateFIMBaseline(ctx, "fim-core", []FIMFileEntry{
		{Path: "/etc/ssh/sshd_config", SHA256: shaB, Mode: "0600"},
		{Path: "/etc/hosts", SHA256: shaB, Mode: "0644"},
		{Path: "/etc/new.conf", SHA256: shaB, Mode: "0644"},
	}, "alice")
	if err != nil || !driftResp.Summary.DriftDetected || driftResp.Summary.Modified != 1 || driftResp.Summary.Added != 1 {
		t.Fatalf("EvaluateFIMBaseline drift: %+v err=%v", driftResp, err)
	}
	f, err := env.svc.GetFinding(ctx, "fim-fim-core")
	if err != nil || f.Status != "open" || f.Severity != "high" || f.BaselineID != "fim-core" {
		t.Fatalf("expected open high fim finding: %+v err=%v", f, err)
	}

	// Clean re-evaluation resolves finding.
	cleanResp, err := env.svc.EvaluateFIMBaseline(ctx, "fim-core", []FIMFileEntry{
		{Path: "/etc/ssh/sshd_config", SHA256: shaA, Mode: "0600"},
		{Path: "/etc/hosts", SHA256: shaB, Mode: "0644"},
	}, "alice")
	if err != nil || cleanResp.Summary.DriftDetected {
		t.Fatalf("EvaluateFIMBaseline clean: %+v err=%v", cleanResp, err)
	}
	f, err = env.svc.GetFinding(ctx, "fim-fim-core")
	if err != nil || f.Status != "resolved" {
		t.Fatalf("expected fim finding resolved: %+v err=%v", f, err)
	}

	if list, err := env.svc.ListFIMBaselines(ctx, "proj-1", "node-a", 10); err != nil || len(list) != 1 {
		t.Fatalf("ListFIMBaselines: %+v err=%v", list, err)
	}
	if _, err := env.svc.GetFIMBaseline(ctx, "fim-core"); err != nil {
		t.Fatalf("GetFIMBaseline: %v", err)
	}
	if err := env.svc.DeleteFIMBaseline(ctx, "fim-core", "alice"); err != nil {
		t.Fatalf("DeleteFIMBaseline: %v", err)
	}
	if _, err := env.svc.GetFinding(ctx, "fim-fim-core"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected fim finding cascaded, got %v", err)
	}
}

func TestBlocklistLifecycleGuardsAndCompensation(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)

	// Missing approval_id -> ErrApprovalRequired.
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-1", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.10", Protocol: "tcp", Port: 443, Reason: "scanner",
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired, got %v", err)
	}

	// Anti-lockout port 22 rejected by real modules/security engine.
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-ssh", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.10", Protocol: "tcp", Port: 22, ApprovalID: "apr-1",
	}); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for port 22, got %v", err)
	}

	// Offline applier -> disabled shadow state.
	env.applier.available = false
	shadow, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-shadow", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.20", Protocol: "tcp", Port: 443, ApprovalID: "apr-1",
	})
	if err != nil || shadow.CurrentStatus != "disabled" || shadow.StatusReason != "security_applier_unavailable" {
		t.Fatalf("shadow state: %+v err=%v", shadow, err)
	}
	// Noop short-circuit when unchanged and still disabled.
	noopShadow, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-shadow", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.20", Protocol: "tcp", Port: 443, ApprovalID: "apr-1",
	})
	if err != nil || noopShadow.UpdatedAt != shadow.UpdatedAt {
		t.Fatalf("expected noop short-circuit: %+v err=%v", noopShadow, err)
	}

	// Online apply requires checkpoint.
	env.applier.available = true
	env.checkpoints.err = errors.New("checkpoint down")
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-1", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.10", Protocol: "tcp", Port: 443, ApprovalID: "apr-1",
	}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	env.checkpoints.err = nil

	// Online apply succeeds.
	applied, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-1", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.10", Protocol: "tcp", Port: 443, Reason: "burst", ApprovalID: "apr-1", Actor: "alice",
	})
	if err != nil || applied.CurrentStatus != "applied" || applied.CheckpointID != "chk-sec-001" {
		t.Fatalf("applied upsert: %+v err=%v", applied, err)
	}

	// Changing node_id on an applied entry -> ErrConflict.
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-1", ProjectID: "proj-1", NodeID: "node-b",
		CIDROrIP: "198.51.100.10", Protocol: "tcp", Port: 443, ApprovalID: "apr-2",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on node_id change, got %v", err)
	}

	// Applier failure persists failed status and returns ErrApplierFailed.
	env.applier.applyErr = errors.New("nft failed")
	failed, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-fail", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "203.0.113.50", Protocol: "tcp", Port: 443, ApprovalID: "apr-1",
	})
	if !errors.Is(err, ErrApplierFailed) || failed.CurrentStatus != "failed" {
		t.Fatalf("expected ErrApplierFailed + failed row, got %+v err=%v", failed, err)
	}
	env.applier.applyErr = nil

	// Compensating RemoveBlocklistEntry invoked when DB commit fails after ApplyBlocklistEntry.
	if _, err := env.st.WriterDB().ExecContext(ctx, `
		CREATE TRIGGER fail_bl_insert BEFORE INSERT ON security_blocklist_entries
		WHEN NEW.id = 'bl-comp'
		BEGIN SELECT RAISE(ABORT, 'forced bl fail'); END;
	`); err != nil {
		t.Fatal(err)
	}
	removedBefore := len(env.applier.removed)
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-comp", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "203.0.113.99", Protocol: "udp", Port: 53, ApprovalID: "apr-1",
	}); err == nil {
		t.Fatal("expected DB commit failure")
	}
	if len(env.applier.removed) != removedBefore+1 || env.applier.removed[len(env.applier.removed)-1] != "bl-comp" {
		t.Fatalf("expected compensating remove for bl-comp, removed=%v", env.applier.removed)
	}

	// Delete requires approval and online applier when applied.
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-1", "", "alice"); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired on delete, got %v", err)
	}
	env.applier.available = false
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-1", "apr-del", "alice"); !errors.Is(err, ErrApplierUnavailable) {
		t.Fatalf("expected ErrApplierUnavailable on delete, got %v", err)
	}
	env.applier.available = true
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-1", "apr-del", "alice"); err != nil {
		t.Fatalf("DeleteBlocklistEntry: %v", err)
	}
	if _, err := env.svc.GetBlocklistEntry(ctx, "bl-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected bl-1 deleted, got %v", err)
	}
	var delDetails string
	if err := env.st.ReaderDB().QueryRowContext(ctx, `SELECT details_json FROM audit_logs WHERE action='security.blocklist.removed' AND target='bl-1' ORDER BY seq DESC LIMIT 1`).Scan(&delDetails); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(delDetails, `"approval_id":"apr-del"`) {
		t.Fatalf("expected approval_id in delete audit details, got %s", delDetails)
	}
}

func TestEvaluateScoreAggregationAndOfflineReads(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)

	// Seed failed blocklist + open critical intrusion + antiLockoutOff => score < 50 (critical).
	if _, err := env.st.CommitSecurityFindingsTx(ctx, []store.SecurityFindingRecord{{
		ID: "intr-crit", ProjectID: "proj-s", NodeID: "node-s", Category: "intrusion",
		Severity: "critical", Status: "open", Summary: "critical burst", LastSeenAt: env.svc.nowRFC3339(),
	}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.CommitSecurityBlocklistTx(ctx, store.SecurityBlocklistRecord{
		ID: "bl-s-fail", ProjectID: "proj-s", NodeID: "node-s", CIDROrIP: "198.51.100.7",
		Protocol: "tcp", Port: 443, AutonomyTier: AutonomyTier3Supervised,
		PlanSHA256: strings.Repeat("c", 64), CurrentStatus: "failed",
		CreatedAt: env.svc.nowRFC3339(), UpdatedAt: env.svc.nowRFC3339(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	antiOff := false
	sc, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{
		ProjectID: "proj-s", NodeID: "node-s", AntiLockoutActive: &antiOff, Actor: "alice",
	})
	if err != nil || sc.Score >= 50 || sc.Grade != "F" || sc.OpenIntrusionCount != 1 || sc.FailedBlocklistCount != 1 {
		t.Fatalf("unexpected low score: %+v err=%v", sc, err)
	}
	if got, err := env.svc.GetScore(ctx, sc.ID); err != nil || got.Score != sc.Score {
		t.Fatalf("GetScore: %+v err=%v", got, err)
	}
	if got, err := env.svc.GetScoreByScope(ctx, "proj-s", "node-s"); err != nil || got.ID != sc.ID {
		t.Fatalf("GetScoreByScope: %+v err=%v", got, err)
	}
	if list, err := env.svc.ListScores(ctx, "proj-s", "node-s", 10); err != nil || len(list) != 1 {
		t.Fatalf("ListScores: %+v err=%v", list, err)
	}
	if list, err := env.svc.ListBlocklistEntries(ctx, "proj-s", "node-s", "failed", 10); err != nil || len(list) != 1 {
		t.Fatalf("ListBlocklistEntries: %+v err=%v", list, err)
	}

	// Score >= 80 ("info") and 50..79 ("warning").
	scInfo, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "proj-clean", NodeID: "node-clean", Actor: "alice"})
	if err != nil || scInfo.Score < 80 || scInfo.Grade != "A" {
		t.Fatalf("expected high score >= 80, got %+v err=%v", scInfo, err)
	}
	antiOffWarn := false
	scWarn, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "proj-warn", NodeID: "node-warn", AntiLockoutActive: &antiOffWarn})
	if err != nil || scWarn.Score < 50 || scWarn.Score >= 80 {
		t.Fatalf("expected warning score 50..79, got %+v err=%v", scWarn, err)
	}

	// Error paths for invalid IDs & offline module.
	if _, err := env.svc.GetBlocklistEntry(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetBlocklistEntry bad id: %v", err)
	}
	if _, err := env.svc.GetFIMBaseline(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetFIMBaseline bad id: %v", err)
	}
	if err := env.svc.DeleteFIMBaseline(ctx, "bad id", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteFIMBaseline bad id: %v", err)
	}
	if _, err := env.svc.GetScore(ctx, "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetScore bad id: %v", err)
	}
	if _, err := env.svc.GetScoreByScope(ctx, "bad id", "n"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetScoreByScope bad project: %v", err)
	}
	if _, err := env.svc.GetScoreByScope(ctx, "proj-1", "bad id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetScoreByScope bad node: %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{ID: "f1", ProjectID: "p1", NodeID: "n1", Name: ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty FIM name, got %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{
		ID: "f1", ProjectID: "p1", NodeID: "n1", Name: "Dup",
		Files: []FIMFileEntry{
			{Path: "/etc/hosts", SHA256: strings.Repeat("a", 64)},
			{Path: "/etc/hosts", SHA256: strings.Repeat("b", 64)},
		},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for duplicate FIM path, got %v", err)
	}

	env.caller.status = "unhealthy"
	if _, err := env.svc.EvaluateFIMBaseline(ctx, "missing", nil, "alice"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on EvaluateFIMBaseline, got %v", err)
	}
	if _, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "p1"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on EvaluateScore, got %v", err)
	}
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-s-fail", "apr-1", "alice"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on DeleteBlocklistEntry, got %v", err)
	}
	env.caller.status = "healthy"

	// DeleteBlocklistEntry remove checkpoint error and applier remove error.
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-del-err", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.77", Protocol: "tcp", Port: 8444, ApprovalID: "apr-1",
	}); err != nil {
		t.Fatal(err)
	}
	env.checkpoints.err = errors.New("chk fail")
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-del-err", "apr-del", "alice"); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable on delete, got %v", err)
	}
	env.checkpoints.err = nil
	env.applier.removeErr = errors.New("rm fail")
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-del-err", "apr-del", "alice"); !errors.Is(err, ErrApplierFailed) {
		t.Fatalf("expected ErrApplierFailed on delete, got %v", err)
	}
	if err := env.svc.DeleteBlocklistEntry(ctx, "bad id", "apr-del", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteBlocklistEntry bad id: %v", err)
	}
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-del-err", "apr-del", "bad\x00"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteBlocklistEntry bad actor: %v", err)
	}
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-del-err", strings.Repeat("x", 130), "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteBlocklistEntry bad approval: %v", err)
	}
	if err := env.svc.DeleteBlocklistEntry(ctx, "no-such", "apr-del", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteBlocklistEntry missing: %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{ID: "bad id", ProjectID: "p1", Name: "N"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertFIMBaseline bad id: %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{ID: "f1", ProjectID: "bad id", Name: "N"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertFIMBaseline bad project: %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{ID: "f1", ProjectID: "p1", NodeID: "bad id", Name: "N"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertFIMBaseline bad node: %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{ID: "f1", ProjectID: "p1", Name: "N", Actor: "bad\x00"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertFIMBaseline bad actor: %v", err)
	}
	if _, err := env.svc.UpsertFIMBaseline(ctx, FIMBaselineInput{ID: "f1", ProjectID: "p1", Name: "bad\x00name"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("UpsertFIMBaseline control name: %v", err)
	}
	if err := env.svc.DeleteFIMBaseline(ctx, "f1", "bad\x00"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteFIMBaseline bad actor: %v", err)
	}
	if err := env.svc.DeleteFIMBaseline(ctx, "no-such", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteFIMBaseline missing: %v", err)
	}
	if _, err := env.svc.EvaluateFIMBaseline(ctx, "bad id", nil, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateFIMBaseline bad id: %v", err)
	}
	if _, err := env.svc.EvaluateFIMBaseline(ctx, "f1", nil, "bad\x00"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateFIMBaseline bad actor: %v", err)
	}
	if _, err := env.svc.EvaluateFIMBaseline(ctx, "f1", []FIMFileEntry{{Path: "rel", SHA256: "x"}}, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateFIMBaseline bad observed: %v", err)
	}
	if _, err := env.svc.EvaluateFIMBaseline(ctx, "no-such", nil, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("EvaluateFIMBaseline missing: %v", err)
	}
	if _, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "bad id"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateScore bad project: %v", err)
	}
	if _, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "p1", NodeID: "bad id"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateScore bad node: %v", err)
	}
	if _, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "p1", Actor: "bad\x00"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("EvaluateScore bad actor: %v", err)
	}
	// Enabled reachable LAPI target + medium/high intrusion findings exercise score branches.
	if err := env.st.CreateSecurityLAPITarget(ctx, store.SecurityLAPITargetRecord{
		ID: "lapi-sc", Name: "L", NodeID: "node-full", EndpointMode: "both", AuthScheme: "none",
		Enabled: true, LastReachable: true, LastSummaryJSON: "{}",
		CreatedAt: env.svc.nowRFC3339(), UpdatedAt: env.svc.nowRFC3339(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.CommitSecurityFindingsTx(ctx, []store.SecurityFindingRecord{
		{ID: "fi-h", ProjectID: "proj-full", NodeID: "node-full", Category: "intrusion", Severity: "high", Status: "open", Summary: "h", LastSeenAt: env.svc.nowRFC3339()},
		{ID: "fi-m", ProjectID: "proj-full", NodeID: "node-full", Category: "intrusion", Severity: "medium", Status: "open", Summary: "m", LastSeenAt: env.svc.nowRFC3339()},
	}, nil); err != nil {
		t.Fatal(err)
	}
	scFull, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "proj-full", NodeID: "node-full"})
	if err != nil || !scFull.LAPIReachable || scFull.OpenIntrusionCount != 2 {
		t.Fatalf("EvaluateScore full: %+v err=%v", scFull, err)
	}
}
