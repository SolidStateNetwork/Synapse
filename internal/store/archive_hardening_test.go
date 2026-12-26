package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestArchiveCrossPolicyPruneIsolationAndLockedCutoff(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339)

	polA := sampleArchivePolicy("pol-a", ts)
	polA.RetentionDays = 10
	polB := sampleArchivePolicy("pol-b", ts)
	polB.RetentionDays = 365
	if err := st.CreateArchivePolicy(ctx, polA); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateArchivePolicy(ctx, polB); err != nil {
		t.Fatal(err)
	}

	oldTS := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
	// Bound to pol-b (must survive pol-a prune).
	if _, err := st.CommitArchiveRollupTx(ctx, sampleArchiveRollup("rl-b", "pol-b", oldTS, oldTS), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest("dg-b", "pol-b", oldTS), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport("rp-b", "pol-b", oldTS), false, nil); err != nil {
		t.Fatal(err)
	}
	// Unowned rows (policy_id IS NULL) sharing pol-a scope (must be pruned by pol-a).
	unownedTS := now.Add(-31 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := st.CommitArchiveRollupTx(ctx, sampleArchiveRollup("rl-null", "", unownedTS, unownedTS), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest("dg-null", "", unownedTS), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport("rp-null", "", unownedTS), false, nil); err != nil {
		t.Fatal(err)
	}
	// Explicitly bound to pol-a (must be pruned by pol-a).
	aTS := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := st.CommitArchiveRollupTx(ctx, sampleArchiveRollup("rl-a", "pol-a", aTS, aTS), nil); err != nil {
		t.Fatal(err)
	}

	res, err := st.PruneArchivePolicyExpired(ctx, "pol-a", now)
	if err != nil {
		t.Fatal(err)
	}
	if res.RollupsDeleted != 2 || res.DigestsDeleted != 1 || res.ReportsDeleted != 1 {
		t.Fatalf("unexpected pol-a prune result: %+v", res)
	}
	if _, err := st.GetArchiveRollup(ctx, "rl-b"); err != nil {
		t.Fatalf("pol-b rollup was deleted by pol-a prune: %v", err)
	}
	if _, err := st.GetArchiveSignedDigest(ctx, "dg-b"); err != nil {
		t.Fatalf("pol-b digest was deleted by pol-a prune: %v", err)
	}
	if _, err := st.GetArchiveComplianceReport(ctx, "rp-b"); err != nil {
		t.Fatalf("pol-b report was deleted by pol-a prune: %v", err)
	}

	// Changing pol-b retention to 15 days makes next PruneArchivePolicyExpired use updated DB value.
	polB.RetentionDays = 15
	if err := st.UpdateArchivePolicy(ctx, polB); err != nil {
		t.Fatal(err)
	}
	resB, err := st.PruneArchivePolicyExpired(ctx, "pol-b", now)
	if err != nil {
		t.Fatal(err)
	}
	if resB.RollupsDeleted != 1 || resB.DigestsDeleted != 1 || resB.ReportsDeleted != 1 {
		t.Fatalf("expected locked updated retention on pol-b to prune 1 each, got %+v", resB)
	}
}

func TestArchiveIgnoreDupCrossTenantAndRollupPolicyPreservation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	ts := "2026-12-26T12:00:00Z"

	// ignoreDup cross-tenant and cross-project conflict checks.
	rp := sampleArchiveReport("rp-shared", "", ts)
	rp.TenantID = "tenant-a"
	rp.ProjectID = "proj-a"
	if _, created, err := st.CommitArchiveComplianceReportTx(ctx, rp, false, nil); err != nil || !created {
		t.Fatalf("insert rp-shared: created=%v err=%v", created, err)
	}
	crossTenant := rp
	crossTenant.TenantID = "tenant-b"
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, crossTenant, true, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for cross-tenant ignoreDup, got %v", err)
	}
	crossProj := rp
	crossProj.ProjectID = "proj-b"
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, crossProj, true, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for cross-project ignoreDup, got %v", err)
	}
	if existing, created, err := st.CommitArchiveComplianceReportTx(ctx, rp, true, nil); err != nil || created || existing.ID != rp.ID {
		t.Fatalf("expected same-tenant ignoreDup no-op, got %+v created=%v err=%v", existing, created, err)
	}

	// Rollup upsert preserves existing policy_id when rec.PolicyID == "".
	pol1 := sampleArchivePolicy("pol-keep", ts)
	pol2 := sampleArchivePolicy("pol-new", ts)
	if err := st.CreateArchivePolicy(ctx, pol1); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateArchivePolicy(ctx, pol2); err != nil {
		t.Fatal(err)
	}
	rl := sampleArchiveRollup("rl-keep", "pol-keep", ts, ts)
	if _, err := st.CommitArchiveRollupTx(ctx, rl, nil); err != nil {
		t.Fatal(err)
	}
	updEmpty := rl
	updEmpty.ID = "rl-ignored"
	updEmpty.PolicyID = ""
	updEmpty.AvgValue = 42
	saved, err := st.CommitArchiveRollupTx(ctx, updEmpty, nil)
	if err != nil || saved.PolicyID != "pol-keep" || saved.AvgValue != 42 {
		t.Fatalf("expected policy_id preserved as pol-keep, got %+v (%v)", saved, err)
	}
	reread, err := st.GetArchiveRollup(ctx, "rl-keep")
	if err != nil || reread.PolicyID != "pol-keep" {
		t.Fatalf("expected persisted policy_id pol-keep, got %+v (%v)", reread, err)
	}
	updNew := updEmpty
	updNew.PolicyID = "pol-new"
	if _, err := st.CommitArchiveRollupTx(ctx, updNew, nil); err != nil {
		t.Fatal(err)
	}
	reread2, err := st.GetArchiveRollup(ctx, "rl-keep")
	if err != nil || reread2.PolicyID != "pol-new" {
		t.Fatalf("expected policy_id updated to pol-new, got %+v (%v)", reread2, err)
	}
}

func TestArchiveSameSecondFIFORowidOrdering(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	sameTS := "2026-12-26T12:00:00Z"

	// Insert oldest write with lexicographically LARGER ID "z-first" to prove rowid wins over id ASC.
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest("z-first", "", sameTS), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxArchiveSignedDigests; i++ {
		if _, _, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest(fmt.Sprintf("a-%03d", i), "", sameTS), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetArchiveSignedDigest(ctx, "z-first"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected earliest-inserted z-first digest evicted by rowid FIFO, got %v", err)
	}

	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport("z-rep-first", "", sameTS), false, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxArchiveComplianceReports; i++ {
		if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport(fmt.Sprintf("a-rep-%03d", i), "", sameTS), false, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetArchiveComplianceReport(ctx, "z-rep-first"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected earliest-inserted z-rep-first report evicted by rowid FIFO, got %v", err)
	}

	rlFirst := sampleArchiveRollup("z-rl-first", "", "2026-12-26T12:00:00Z", sameTS)
	if _, err := st.CommitArchiveRollupTx(ctx, rlFirst, nil); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	for i := 0; i < MaxArchiveRollups; i++ {
		bs := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if _, err := st.CommitArchiveRollupTx(ctx, sampleArchiveRollup(fmt.Sprintf("a-rl-%03d", i), "", bs, sameTS), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetArchiveRollup(ctx, "z-rl-first"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected earliest-inserted z-rl-first rollup evicted by rowid FIFO, got %v", err)
	}
}
