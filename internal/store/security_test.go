package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func sampleSecurityLAPI(id, nodeID string) SecurityLAPITargetRecord {
	return SecurityLAPITargetRecord{
		ID: id, TenantID: "default", Name: "Primary LAPI " + id,
		NodeID: nodeID, EndpointMode: "both", AuthScheme: "api_key",
		Enabled: true, LastSummaryJSON: "{}",
		CreatedAt: "2026-12-25T10:00:00Z", UpdatedAt: "2026-12-25T10:00:00Z",
	}
}

func sampleSecurityFIM(id, projectID, nodeID string) SecurityFIMBaselineRecord {
	return SecurityFIMBaselineRecord{
		ID: id, TenantID: "default", ProjectID: projectID, NodeID: nodeID,
		Name: "Core Baseline " + id, FilesJSON: `[{"path":"/etc/hosts","sha256":"` + strings.Repeat("a", 64) + `"}]`,
		BaselineSHA256: strings.Repeat("a", 64), LastStatus: "clean",
		CreatedAt: "2026-12-25T10:00:00Z", UpdatedAt: "2026-12-25T10:00:00Z",
	}
}

func sampleSecurityBlocklist(id, projectID, nodeID, cidr string) SecurityBlocklistRecord {
	return SecurityBlocklistRecord{
		ID: id, TenantID: "default", ProjectID: projectID, NodeID: nodeID,
		CIDROrIP: cidr, Protocol: "tcp", Port: 443, Reason: "burst scanner",
		AutonomyTier: "TIER_3_SUPERVISED", ApprovalID: "apr-1", CheckpointID: "chk-1",
		PlanSHA256: strings.Repeat("b", 64), CurrentStatus: "applied",
		CreatedAt: "2026-12-25T10:00:00Z", UpdatedAt: "2026-12-25T10:00:00Z",
	}
}

func sampleSecurityScore(id, projectID, nodeID string, score int, grade string) SecurityAuditScoreRecord {
	return SecurityAuditScoreRecord{
		ID: id, TenantID: "default", ProjectID: projectID, NodeID: nodeID,
		Score: score, Grade: grade, FIMDriftCount: 0, OpenIntrusionCount: 0,
		LAPIReachable: true, AntiLockoutActive: true, FailedBlocklistCount: 0,
		PenaltiesJSON: `{"fim":0,"intrusion":0,"lapi":0,"anti_lockout":0,"blocklist":0}`,
		EvaluatedAt:   "2026-12-25T10:00:00Z",
	}
}

func TestSecurityLAPITargetCRUDAndCapacity(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Empty list returns non-nil slice.
	empty, err := st.ListSecurityLAPITargets(ctx, "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty list, got %#v err=%v", empty, err)
	}

	rec := sampleSecurityLAPI("lapi-1", "node-a")
	if err := st.CreateSecurityLAPITarget(ctx, rec); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := st.CreateSecurityLAPITarget(ctx, rec); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create: got %v, want ErrConflict", err)
	}

	if err := st.UpdateSecurityLAPIProbeResult(ctx, "lapi-1", true, "", `{"active_decisions":3}`, "2026-12-25T10:05:00Z"); err != nil {
		t.Fatalf("probe update: %v", err)
	}
	rec.Name = "Renamed LAPI"
	rec.EndpointMode = "decisions"
	rec.UpdatedAt = "2026-12-25T10:06:00Z"
	if err := st.UpdateSecurityLAPITarget(ctx, rec); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := st.GetSecurityLAPITarget(ctx, "lapi-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name != "Renamed LAPI" || !got.LastReachable || got.LastSummaryJSON != `{"active_decisions":3}` || got.LastCheckedAt != "2026-12-25T10:05:00Z" {
		t.Fatalf("expected probe state preserved across update: %+v", got)
	}

	// Capacity limit.
	for i := 1; i < MaxSecurityLAPITargets; i++ {
		if err := st.CreateSecurityLAPITarget(ctx, sampleSecurityLAPI(fmt.Sprintf("cap-%02d", i), "node-b")); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
	if err := st.CreateSecurityLAPITarget(ctx, sampleSecurityLAPI("cap-overflow", "node-b")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}

	listA, err := st.ListSecurityLAPITargets(ctx, "node-a", 1000)
	if err != nil || len(listA) != 1 || listA[0].ID != "lapi-1" {
		t.Fatalf("filtered list: %+v err=%v", listA, err)
	}
	if err := st.DeleteSecurityLAPITarget(ctx, "lapi-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := st.DeleteSecurityLAPITarget(ctx, "lapi-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: got %v, want ErrNotFound", err)
	}
}

func TestSecurityFIMBaselineCRUDAndCapacity(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	base := sampleSecurityFIM("fim-1", "proj-1", "node-a")
	saved, err := st.UpsertSecurityFIMBaseline(ctx, base)
	if err != nil {
		t.Fatalf("upsert insert: %v", err)
	}
	if saved.CreatedAt != "2026-12-25T10:00:00Z" {
		t.Fatalf("unexpected created_at: %+v", saved)
	}
	if err := st.UpdateSecurityFIMEvaluation(ctx, "fim-1", "drift_detected", 1, 2, 0, "2026-12-25T10:10:00Z"); err != nil {
		t.Fatalf("eval update: %v", err)
	}

	// Updating definition without LastEvaluatedAt preserves created_at and evaluation counters.
	base.Name = "Updated Baseline"
	base.CreatedAt = "2027-01-01T00:00:00Z"
	base.UpdatedAt = "2026-12-25T10:15:00Z"
	base.LastEvaluatedAt = ""
	updated, err := st.UpsertSecurityFIMBaseline(ctx, base)
	if err != nil {
		t.Fatalf("upsert update: %v", err)
	}
	if updated.CreatedAt != "2026-12-25T10:00:00Z" || updated.LastStatus != "drift_detected" || updated.LastModifiedCount != 1 || updated.LastAddedCount != 2 {
		t.Fatalf("expected created_at and eval preserved: %+v", updated)
	}

	list, err := st.ListSecurityFIMBaselines(ctx, "proj-1", "node-a", 10)
	if err != nil || len(list) != 1 || list[0].Name != "Updated Baseline" {
		t.Fatalf("list: %+v err=%v", list, err)
	}

	for i := 1; i < MaxSecurityFIMBaselines; i++ {
		if _, err := st.UpsertSecurityFIMBaseline(ctx, sampleSecurityFIM(fmt.Sprintf("fim-cap-%03d", i), "proj-2", "node-b")); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
	if _, err := st.UpsertSecurityFIMBaseline(ctx, sampleSecurityFIM("fim-overflow", "proj-2", "node-b")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}

	if err := st.DeleteSecurityFIMBaseline(ctx, "fim-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.GetSecurityFIMBaseline(ctx, "fim-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestSecurityFindingsFIFOAndRollback(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Insert + repeat upsert preserves first_seen_at and increments event_count.
	f1 := SecurityFindingRecord{
		ID: "f-1", ProjectID: "proj-1", NodeID: "node-a", Category: "intrusion",
		Code: "ssh_burst", Severity: "high", Status: "open", Summary: "SSH auth burst",
		Source: "anomaly_event", LastSeenAt: "2026-12-25T10:00:00Z",
	}
	committed, err := st.CommitSecurityFindingsTx(ctx, []SecurityFindingRecord{f1}, nil)
	if err != nil || len(committed) != 1 || committed[0].EventCount != 1 {
		t.Fatalf("insert finding: %+v err=%v", committed, err)
	}
	f1.LastSeenAt = "2026-12-25T10:05:00Z"
	f1.EventCount = 1
	committed, err = st.CommitSecurityFindingsTx(ctx, []SecurityFindingRecord{f1}, nil)
	if err != nil || committed[0].FirstSeenAt != "2026-12-25T10:00:00Z" || committed[0].EventCount != 2 {
		t.Fatalf("repeat finding: %+v err=%v", committed, err)
	}

	// Failing publishTx rolls back finding insert.
	wantErr := errors.New("publish failed")
	_, err = st.CommitSecurityFindingsTx(ctx, []SecurityFindingRecord{{
		ID: "f-rollback", Category: "intrusion", Severity: "low", Summary: "temp",
		LastSeenAt: "2026-12-25T10:06:00Z",
	}}, func(*sql.Tx) error { return wantErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if _, err := st.GetSecurityFinding(ctx, "f-rollback"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rolled back finding absent, got %v", err)
	}

	// Resolve + list filters + delete.
	if err := st.ResolveSecurityFinding(ctx, "f-1", "2026-12-25T10:07:00Z"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	resolved, err := st.ListSecurityFindings(ctx, "proj-1", "node-a", "intrusion", "resolved", 10)
	if err != nil || len(resolved) != 1 || resolved[0].ResolvedAt != "2026-12-25T10:07:00Z" {
		t.Fatalf("resolved list: %+v err=%v", resolved, err)
	}
	if err := st.DeleteSecurityFinding(ctx, "f-1"); err != nil {
		t.Fatalf("delete finding: %v", err)
	}

	// Smart FIFO pruning protects open critical findings and evicts resolved/low oldest rows first.
	if _, err := st.CommitSecurityFindingsTx(ctx, []SecurityFindingRecord{
		{ID: "crit-open", Category: "intrusion", Severity: "critical", Status: "open", Summary: "keep me", LastSeenAt: "2026-12-25T09:00:00Z"},
		{ID: "res-old", Category: "intrusion", Severity: "critical", Status: "resolved", Summary: "evict resolved", LastSeenAt: "2026-12-25T09:01:00Z", ResolvedAt: "2026-12-25T09:02:00Z"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	batch := make([]SecurityFindingRecord, 0, MaxSecurityFindings+5)
	for i := 0; i < MaxSecurityFindings+5; i++ {
		batch = append(batch, SecurityFindingRecord{
			ID: fmt.Sprintf("fifo-%04d", i), Category: "intrusion", Severity: "low", Status: "open",
			Summary: "event", LastSeenAt: fmt.Sprintf("2026-12-25T10:%02d:%02dZ", i/60, i%60),
		})
	}
	if _, err := st.CommitSecurityFindingsTx(ctx, batch, nil); err != nil {
		t.Fatalf("fifo batch: %v", err)
	}
	var total int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM security_findings`).Scan(&total); err != nil || total != MaxSecurityFindings {
		t.Fatalf("expected FIFO capped at %d, got %d err=%v", MaxSecurityFindings, total, err)
	}
	if _, err := st.GetSecurityFinding(ctx, "crit-open"); err != nil {
		t.Fatalf("expected open critical finding preserved under low flood, got %v", err)
	}
	if _, err := st.GetSecurityFinding(ctx, "res-old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected resolved finding evicted first, got %v", err)
	}
	if _, err := st.GetSecurityFinding(ctx, "fifo-0000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest low finding pruned, got %v", err)
	}
	if _, err := st.GetSecurityFinding(ctx, fmt.Sprintf("fifo-%04d", MaxSecurityFindings+4)); err != nil {
		t.Fatalf("expected newest low finding retained, got %v", err)
	}
}

func TestSecurityAtomicProbeEvalAndBlocklistTupleLookup(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Tuple lookup missing -> ErrNotFound, present -> returns owner.
	if _, err := st.GetSecurityBlocklistByTuple(ctx, "node-a", "198.51.100.1", "tcp", 443); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	bl := sampleSecurityBlocklist("bl-tup", "proj-1", "node-a", "198.51.100.1")
	if _, err := st.CommitSecurityBlocklistTx(ctx, bl, nil); err != nil {
		t.Fatal(err)
	}
	owner, err := st.GetSecurityBlocklistByTuple(ctx, "node-a", "198.51.100.1", "tcp", 443)
	if err != nil || owner.ID != "bl-tup" {
		t.Fatalf("GetSecurityBlocklistByTuple: %+v err=%v", owner, err)
	}

	// Atomic LAPI probe + finding tx.
	if err := st.CreateSecurityLAPITarget(ctx, sampleSecurityLAPI("lapi-tx", "node-a")); err != nil {
		t.Fatal(err)
	}
	lf := &SecurityFindingRecord{ID: "lapi-lapi-tx", Category: "lapi", LAPITargetID: "lapi-tx", Code: "timeout", Severity: "medium", Status: "open", Summary: "down", Source: "lapi_probe", LastSeenAt: "2026-12-25T10:00:00Z"}
	if err := st.UpdateSecurityLAPIProbeAndFindingTx(ctx, "lapi-tx", false, "timeout", "{}", "2026-12-25T10:00:00Z", lf); err != nil {
		t.Fatal(err)
	}
	if f, err := st.GetSecurityFinding(ctx, "lapi-lapi-tx"); err != nil || f.Status != "open" {
		t.Fatalf("expected open lapi finding: %+v err=%v", f, err)
	}
	if err := st.UpdateSecurityLAPIProbeAndFindingTx(ctx, "lapi-tx", true, "", "{}", "2026-12-25T10:05:00Z", lf); err != nil {
		t.Fatal(err)
	}
	if f, err := st.GetSecurityFinding(ctx, "lapi-lapi-tx"); err != nil || f.Status != "resolved" {
		t.Fatalf("expected resolved lapi finding: %+v err=%v", f, err)
	}
	if err := st.UpdateSecurityLAPIProbeAndFindingTx(ctx, "missing", false, "timeout", "{}", "2026-12-25T10:06:00Z", lf); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing LAPI target, got %v", err)
	}

	// Atomic FIM eval + finding tx.
	if _, err := st.UpsertSecurityFIMBaseline(ctx, sampleSecurityFIM("fim-tx", "proj-1", "node-a")); err != nil {
		t.Fatal(err)
	}
	ff := &SecurityFindingRecord{ID: "fim-fim-tx", ProjectID: "proj-1", NodeID: "node-a", Category: "fim", BaselineID: "fim-tx", Code: "fim_drift", Severity: "high", Status: "open", Summary: "drift", Source: "fim_eval", LastSeenAt: "2026-12-25T10:00:00Z"}
	if err := st.UpdateSecurityFIMEvaluationAndFindingsTx(ctx, "fim-tx", "drift_detected", 1, 0, 0, "2026-12-25T10:00:00Z", ff); err != nil {
		t.Fatal(err)
	}
	if f, err := st.GetSecurityFinding(ctx, "fim-fim-tx"); err != nil || f.Status != "open" {
		t.Fatalf("expected open fim finding: %+v err=%v", f, err)
	}
	if err := st.UpdateSecurityFIMEvaluationAndFindingsTx(ctx, "fim-tx", "clean", 0, 0, 0, "2026-12-25T10:05:00Z", ff); err != nil {
		t.Fatal(err)
	}
	if f, err := st.GetSecurityFinding(ctx, "fim-fim-tx"); err != nil || f.Status != "resolved" {
		t.Fatalf("expected resolved fim finding: %+v err=%v", f, err)
	}
	if err := st.UpdateSecurityFIMEvaluationAndFindingsTx(ctx, "missing", "clean", 0, 0, 0, "2026-12-25T10:06:00Z", ff); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing FIM baseline, got %v", err)
	}
}

func TestSecurityBlocklistAndScoresCRUD(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Blocklist insert, update preserving created_at, rollback, delete.
	b1 := sampleSecurityBlocklist("bl-1", "proj-1", "node-a", "198.51.100.10")
	pubCalled := false
	saved, err := st.CommitSecurityBlocklistTx(ctx, b1, func(*sql.Tx) error {
		pubCalled = true
		return nil
	})
	if err != nil || !pubCalled || saved.CreatedAt != "2026-12-25T10:00:00Z" {
		t.Fatalf("blocklist insert: %+v pub=%v err=%v", saved, pubCalled, err)
	}
	b1.CreatedAt = "2027-01-01T00:00:00Z"
	b1.UpdatedAt = "2026-12-25T10:05:00Z"
	b1.CurrentStatus = "disabled"
	updated, err := st.CommitSecurityBlocklistTx(ctx, b1, nil)
	if err != nil || updated.CreatedAt != "2026-12-25T10:00:00Z" || updated.CurrentStatus != "disabled" {
		t.Fatalf("blocklist update: %+v err=%v", updated, err)
	}
	listB, err := st.ListSecurityBlocklistEntries(ctx, "proj-1", "node-a", "disabled", 10)
	if err != nil || len(listB) != 1 || listB[0].ID != "bl-1" {
		t.Fatalf("blocklist list: %+v err=%v", listB, err)
	}

	// Failing publishTx on delete leaves row intact.
	wantErr := errors.New("del publish failed")
	if _, err := st.CommitSecurityBlocklistDeleteTx(ctx, "bl-1", func(*sql.Tx) error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("expected delete rollback error, got %v", err)
	}
	if _, err := st.GetSecurityBlocklistEntry(ctx, "bl-1"); err != nil {
		t.Fatalf("expected row kept after delete rollback: %v", err)
	}
	if _, err := st.CommitSecurityBlocklistDeleteTx(ctx, "bl-1", nil); err != nil {
		t.Fatalf("delete blocklist: %v", err)
	}

	// Score upsert preserves id per (project_id, node_id).
	s1 := sampleSecurityScore("sc-1", "proj-1", "node-a", 95, "A")
	if _, err := st.CommitSecurityScoreTx(ctx, s1, nil); err != nil {
		t.Fatalf("score insert: %v", err)
	}
	s2 := sampleSecurityScore("sc-2-ignored", "proj-1", "node-a", 72, "C")
	up, err := st.CommitSecurityScoreTx(ctx, s2, nil)
	if err != nil || up.ID != "sc-1" || up.Score != 72 || up.Grade != "C" {
		t.Fatalf("expected score upsert to preserve sc-1: %+v err=%v", up, err)
	}
	byScope, err := st.GetSecurityAuditScoreByScope(ctx, "proj-1", "node-a")
	if err != nil || byScope.ID != "sc-1" || byScope.Score != 72 {
		t.Fatalf("GetSecurityAuditScoreByScope: %+v err=%v", byScope, err)
	}
	if _, err := st.GetSecurityAuditScoreByScope(ctx, "proj-none", "node-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown scope, got %v", err)
	}
	listS, err := st.ListSecurityAuditScores(ctx, "proj-1", "node-a", 10)
	if err != nil || len(listS) != 1 {
		t.Fatalf("score list: %+v err=%v", listS, err)
	}

	for i := 1; i < MaxSecurityAuditScores; i++ {
		if _, err := st.CommitSecurityScoreTx(ctx, sampleSecurityScore(fmt.Sprintf("sc-cap-%03d", i), fmt.Sprintf("proj-%03d", i), "node-a", 100, "A"), nil); err != nil {
			t.Fatalf("score fill %d: %v", i, err)
		}
	}
	if _, err := st.CommitSecurityScoreTx(ctx, sampleSecurityScore("sc-overflow", "proj-over", "node-a", 100, "A"), nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded on score, got %v", err)
	}
	if err := st.DeleteSecurityAuditScore(ctx, "sc-1"); err != nil {
		t.Fatalf("delete score: %v", err)
	}
}
