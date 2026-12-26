package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func sampleArchivePolicy(id, ts string) ArchivePolicyRecord {
	return ArchivePolicyRecord{
		ID:            id,
		TenantID:      "default",
		ProjectID:     "proj-a",
		NodeID:        "local-node",
		Name:          "Policy " + id,
		MetricKind:    "cpu_pct",
		WindowKind:    "hourly",
		RetentionDays: 30,
		Enabled:       true,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
}

func sampleArchiveRollup(id, policyID, bucketStart, ts string) ArchiveRollupRecord {
	return ArchiveRollupRecord{
		ID:           id,
		TenantID:     "default",
		ProjectID:    "proj-a",
		NodeID:       "local-node",
		PolicyID:     policyID,
		MetricKind:   "cpu_pct",
		WindowKind:   "hourly",
		BucketStart:  bucketStart,
		BucketEnd:    bucketStart,
		SampleCount:  10,
		MinValue:     10,
		MaxValue:     50,
		AvgValue:     25,
		P95Value:     45,
		RollupSHA256: strings.Repeat("a", 64),
		CreatedAt:    ts,
	}
}

func sampleArchiveDigest(id, policyID, sealedAt string) ArchiveSignedDigestRecord {
	h := strings.Repeat("c", 64)
	return ArchiveSignedDigestRecord{
		ID:                  id,
		TenantID:            "default",
		ProjectID:           "proj-a",
		PolicyID:            policyID,
		FirstSeq:            1,
		LastSeq:             5,
		EntryCount:          5,
		HeadHash:            h,
		TipHash:             h,
		PrevSnapshotSHA256:  "",
		SnapshotSHA256:      h,
		SignerFingerprint:   "sha256:" + strings.Repeat("d", 16),
		SignatureHMACSHA256: h,
		ArtifactRelPath:     "archive/default/" + id + ".AuditSnapshot.json",
		Verified:            false,
		SealedAt:            sealedAt,
	}
}

func sampleArchiveReport(id, policyID, genAt string) ArchiveComplianceReportRecord {
	return ArchiveComplianceReportRecord{
		ID:                id,
		TenantID:          "default",
		ProjectID:         "proj-a",
		PolicyID:          policyID,
		PeriodLabel:       "2026-12",
		OverallStatus:     "compliant",
		SummaryJSON:       `{"audit_chain_valid":true}`,
		Markdown:          "# Report " + id,
		RedactionsApplied: 1,
		ContentSHA256:     strings.Repeat("e", 64),
		GeneratedAt:       genAt,
	}
}

func TestArchivePoliciesCRUDCapacityCascadeAndPrune(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	ts := "2026-12-26T09:00:00Z"

	pol := sampleArchivePolicy("pol-1", ts)
	if err := st.CreateArchivePolicy(ctx, pol); err != nil {
		t.Fatalf("CreateArchivePolicy: %v", err)
	}
	if err := st.CreateArchivePolicy(ctx, pol); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	got, err := st.GetArchivePolicy(ctx, "pol-1")
	if err != nil || got.Name != "Policy pol-1" || !got.Enabled {
		t.Fatalf("GetArchivePolicy: %+v (%v)", got, err)
	}
	if _, err := st.GetArchivePolicy(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := st.UpdateArchivePolicyPrunedAt(ctx, "pol-1", "2026-12-26T10:00:00Z"); err != nil {
		t.Fatalf("UpdateArchivePolicyPrunedAt: %v", err)
	}
	if err := st.UpdateArchivePolicyPrunedAt(ctx, "missing", ts); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	upd := pol
	upd.Name = "Renamed Policy"
	upd.TenantID = "ignored-immutable"
	upd.ProjectID = "ignored-immutable"
	upd.RetentionDays = 60
	upd.Enabled = false
	upd.CreatedAt = "2099-01-01T00:00:00Z"
	upd.LastPrunedAt = ""
	upd.UpdatedAt = "2026-12-26T11:00:00Z"
	if err := st.UpdateArchivePolicy(ctx, upd); err != nil {
		t.Fatalf("UpdateArchivePolicy: %v", err)
	}
	reread, err := st.GetArchivePolicy(ctx, "pol-1")
	if err != nil {
		t.Fatal(err)
	}
	if reread.Name != "Renamed Policy" || reread.TenantID != "default" || reread.ProjectID != "proj-a" ||
		reread.CreatedAt != ts || reread.LastPrunedAt != "2026-12-26T10:00:00Z" || reread.Enabled || reread.RetentionDays != 60 {
		t.Fatalf("UpdateArchivePolicy violated immutability: %+v", reread)
	}
	if err := st.UpdateArchivePolicy(ctx, sampleArchivePolicy("missing", ts)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Attach rollup, digest, and report to pol-1 and verify DeleteArchivePolicy collects artifact paths.
	if _, err := st.CommitArchiveRollupTx(ctx, sampleArchiveRollup("rl-1", "pol-1", "2026-12-01T00:00:00Z", "2026-12-01T00:00:00Z"), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest("dg-1", "pol-1", "2026-12-01T00:00:00Z"), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport("rp-1", "pol-1", "2026-12-01T00:00:00Z"), false, nil); err != nil {
		t.Fatal(err)
	}
	if r, err := st.GetArchiveRollup(ctx, "rl-1"); err != nil || r.PolicyID != "pol-1" {
		t.Fatalf("expected policy_id pol-1 on rollup: %+v (%v)", r, err)
	}
	if d, err := st.GetArchiveSignedDigest(ctx, "dg-1"); err != nil || d.PolicyID != "pol-1" {
		t.Fatalf("expected policy_id pol-1 on digest: %+v (%v)", d, err)
	}
	if rp, err := st.GetArchiveComplianceReport(ctx, "rp-1"); err != nil || rp.PolicyID != "pol-1" {
		t.Fatalf("expected policy_id pol-1 on report: %+v (%v)", rp, err)
	}
	if _, err := st.PruneArchivePolicyExpired(ctx, "missing", time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound pruning missing policy, got %v", err)
	}

	// Prune expired rows older than 2026-12-10.
	rl2 := sampleArchiveRollup("rl-fresh", "pol-1", "2026-12-20T00:00:00Z", "2026-12-20T00:00:00Z")
	if _, err := st.CommitArchiveRollupTx(ctx, rl2, nil); err != nil {
		t.Fatal(err)
	}
	dg2 := sampleArchiveDigest("dg-fresh", "pol-1", "2026-12-20T00:00:00Z")
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, dg2, nil); err != nil {
		t.Fatal(err)
	}
	rp2 := sampleArchiveReport("rp-fresh", "pol-1", "2026-12-20T00:00:00Z")
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, rp2, false, nil); err != nil {
		t.Fatal(err)
	}
	res, err := st.PruneArchivePolicyExpired(ctx, "pol-1", time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("PruneArchivePolicyExpired: %v", err)
	}
	if res.RollupsDeleted != 1 || res.DigestsDeleted != 1 || res.ReportsDeleted != 1 || len(res.PrunedPaths) != 1 || res.PrunedPaths[0] != "archive/default/dg-1.AuditSnapshot.json" {
		t.Fatalf("unexpected prune result: %+v", res)
	}
	if got, _ := st.GetArchivePolicy(ctx, "pol-1"); got.LastPrunedAt != "2027-02-10T12:00:00Z" {
		t.Fatalf("expected updated last_pruned_at, got %+v", got)
	}

	paths, err := st.DeleteArchivePolicy(ctx, "pol-1")
	if err != nil {
		t.Fatalf("DeleteArchivePolicy: %v", err)
	}
	if len(paths) != 1 || paths[0] != "archive/default/dg-fresh.AuditSnapshot.json" {
		t.Fatalf("expected cascaded artifact path, got %v", paths)
	}
	if _, err := st.DeleteArchivePolicy(ctx, "pol-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Verify MaxArchivePolicies = 100 ceiling.
	for i := 0; i < MaxArchivePolicies; i++ {
		if err := st.CreateArchivePolicy(ctx, sampleArchivePolicy(fmt.Sprintf("cap-%03d", i), ts)); err != nil {
			t.Fatalf("insert policy %d: %v", i, err)
		}
	}
	if err := st.CreateArchivePolicy(ctx, sampleArchivePolicy("cap-overflow", ts)); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}
	list, err := st.ListArchivePolicies(ctx, "default", "proj-a", 0)
	if err != nil || len(list) != MaxArchivePolicies {
		t.Fatalf("ListArchivePolicies: len=%d err=%v", len(list), err)
	}
	// Verify empty filter lists all.
	listAll, err := st.ListArchivePolicies(ctx, "", "", 9999)
	if err != nil || len(listAll) != MaxArchivePolicies {
		t.Fatalf("ListArchivePolicies all: len=%d err=%v", len(listAll), err)
	}
}

func TestArchiveRollupsFIFOUpsertAndRollback(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	rl := sampleArchiveRollup("rl-a", "", base.Format(time.RFC3339), base.Format(time.RFC3339))
	saved, err := st.CommitArchiveRollupTx(ctx, rl, nil)
	if err != nil || saved.ID != "rl-a" {
		t.Fatalf("CommitArchiveRollupTx: %+v (%v)", saved, err)
	}

	// Upsert same unique tuple updates values while preserving existing ID.
	rlUpd := rl
	rlUpd.ID = "rl-different"
	rlUpd.AvgValue = 33.5
	saved2, err := st.CommitArchiveRollupTx(ctx, rlUpd, nil)
	if err != nil || saved2.ID != "rl-a" || saved2.AvgValue != 33.5 {
		t.Fatalf("upsert rollup mismatch: %+v (%v)", saved2, err)
	}

	// publishTx error rolls back insert cleanly.
	boom := errors.New("boom")
	_, err = st.CommitArchiveRollupTx(ctx, sampleArchiveRollup("rl-rollback", "", base.Add(time.Hour).Format(time.RFC3339), base.Format(time.RFC3339)), func(*sql.Tx) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if _, err := st.GetArchiveRollup(ctx, "rl-rollback"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rollback of rl-rollback, got %v", err)
	}

	// FIFO pruning past MaxArchiveRollups (500).
	for i := 1; i <= MaxArchiveRollups+5; i++ {
		ts := base.Add(time.Duration(i) * time.Hour).Format(time.RFC3339)
		rec := sampleArchiveRollup(fmt.Sprintf("rl-%04d", i), "", ts, ts)
		if _, err := st.CommitArchiveRollupTx(ctx, rec, nil); err != nil {
			t.Fatalf("insert rollup %d: %v", i, err)
		}
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM archive_rollups`).Scan(&cnt); err != nil || cnt != MaxArchiveRollups {
		t.Fatalf("expected FIFO cap %d, got %d (%v)", MaxArchiveRollups, cnt, err)
	}
	if _, err := st.GetArchiveRollup(ctx, "rl-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest rollup evicted, got %v", err)
	}
	list, err := st.ListArchiveRollups(ctx, "default", "proj-a", "local-node", "cpu_pct", "hourly", 10)
	if err != nil || len(list) != 10 {
		t.Fatalf("ListArchiveRollups: len=%d err=%v", len(list), err)
	}
	if err := st.DeleteArchiveRollup(ctx, list[0].ID); err != nil {
		t.Fatalf("DeleteArchiveRollup: %v", err)
	}
	if err := st.DeleteArchiveRollup(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestArchiveDigestsAndReportsFIFOIgnoreDupAndRollback(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	dg := sampleArchiveDigest("dg-0", "", base.Format(time.RFC3339))
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, dg, nil); err != nil {
		t.Fatalf("insert digest: %v", err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, dg, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if err := st.UpdateArchiveSignedDigestVerification(ctx, "dg-0", true, base.Add(time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatalf("UpdateArchiveSignedDigestVerification: %v", err)
	}
	if err := st.UpdateArchiveSignedDigestVerification(ctx, "missing", true, base.Format(time.RFC3339)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	gotDG, err := st.GetArchiveSignedDigest(ctx, "dg-0")
	if err != nil || !gotDG.Verified {
		t.Fatalf("GetArchiveSignedDigest: %+v (%v)", gotDG, err)
	}

	boom := errors.New("boom")
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest("dg-rb", "", base.Add(time.Second).Format(time.RFC3339)), func(*sql.Tx) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if _, err := st.GetArchiveSignedDigest(ctx, "dg-rb"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected digest rollback, got %v", err)
	}

	var totalEvicted []string
	for i := 1; i <= MaxArchiveSignedDigests+2; i++ {
		ts := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		_, evicted, err := st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest(fmt.Sprintf("dg-%03d", i), "", ts), nil)
		if err != nil {
			t.Fatalf("insert digest %d: %v", i, err)
		}
		totalEvicted = append(totalEvicted, evicted...)
	}
	if len(totalEvicted) != 3 || totalEvicted[0] != "archive/default/dg-0.AuditSnapshot.json" {
		t.Fatalf("unexpected evicted digest paths: %v", totalEvicted)
	}
	dList, err := st.ListArchiveSignedDigests(ctx, "default", "proj-a", 10)
	if err != nil || len(dList) != 10 {
		t.Fatalf("ListArchiveSignedDigests: len=%d err=%v", len(dList), err)
	}
	delPath, err := st.DeleteArchiveSignedDigest(ctx, dList[0].ID)
	if err != nil || delPath != dList[0].ArtifactRelPath {
		t.Fatalf("DeleteArchiveSignedDigest: path=%q err=%v", delPath, err)
	}
	if _, err := st.DeleteArchiveSignedDigest(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Compliance reports: conflict vs ignoreDup, rollback, FIFO cap 200.
	rp := sampleArchiveReport("rp-0", "", base.Format(time.RFC3339))
	if _, created, err := st.CommitArchiveComplianceReportTx(ctx, rp, false, nil); err != nil || !created {
		t.Fatalf("insert report: created=%v err=%v", created, err)
	}
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, rp, false, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	called := false
	if _, created, err := st.CommitArchiveComplianceReportTx(ctx, rp, true, func(*sql.Tx) error { called = true; return nil }); err != nil || created || called {
		t.Fatalf("expected ignoreDup no-op without publishTx, created=%v called=%v err=%v", created, called, err)
	}
	if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport("rp-rb", "", base.Add(time.Second).Format(time.RFC3339)), false, func(*sql.Tx) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if _, err := st.GetArchiveComplianceReport(ctx, "rp-rb"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected report rollback, got %v", err)
	}
	for i := 1; i <= MaxArchiveComplianceReports+2; i++ {
		ts := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if _, _, err := st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport(fmt.Sprintf("rp-%03d", i), "", ts), false, nil); err != nil {
			t.Fatalf("insert report %d: %v", i, err)
		}
	}
	if _, err := st.GetArchiveComplianceReport(ctx, "rp-0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest report evicted, got %v", err)
	}
	rList, err := st.ListArchiveComplianceReports(ctx, "default", "proj-a", "compliant", 10)
	if err != nil || len(rList) != 10 {
		t.Fatalf("ListArchiveComplianceReports: len=%d err=%v", len(rList), err)
	}
	if err := st.DeleteArchiveComplianceReport(ctx, rList[0].ID); err != nil {
		t.Fatalf("DeleteArchiveComplianceReport: %v", err)
	}
	if err := st.DeleteArchiveComplianceReport(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestArchiveStoreClosedDBErrors(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	_ = st.Close()
	ts := "2026-12-26T09:00:00Z"

	errs := map[string]error{
		"CreateArchivePolicy":                   st.CreateArchivePolicy(ctx, sampleArchivePolicy("p", ts)),
		"UpdateArchivePolicy":                   st.UpdateArchivePolicy(ctx, sampleArchivePolicy("p", ts)),
		"UpdateArchivePolicyPrunedAt":           st.UpdateArchivePolicyPrunedAt(ctx, "p", ts),
		"DeleteArchiveRollup":                   st.DeleteArchiveRollup(ctx, "r"),
		"UpdateArchiveSignedDigestVerification": st.UpdateArchiveSignedDigestVerification(ctx, "d", true, ts),
		"DeleteArchiveComplianceReport":         st.DeleteArchiveComplianceReport(ctx, "rp"),
	}
	_, errs["GetArchivePolicy"] = st.GetArchivePolicy(ctx, "p")
	_, errs["DeleteArchivePolicy"] = st.DeleteArchivePolicy(ctx, "p")
	_, errs["ListArchivePolicies"] = st.ListArchivePolicies(ctx, "", "", 0)
	_, errs["CommitArchiveRollupTx"] = st.CommitArchiveRollupTx(ctx, sampleArchiveRollup("r", "", ts, ts), nil)
	_, errs["GetArchiveRollup"] = st.GetArchiveRollup(ctx, "r")
	_, errs["ListArchiveRollups"] = st.ListArchiveRollups(ctx, "", "", "", "", "", 0)
	_, errs["PruneArchivePolicyExpired"] = st.PruneArchivePolicyExpired(ctx, "p", time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))
	_, _, errs["CommitArchiveSignedDigestTx"] = st.CommitArchiveSignedDigestTx(ctx, sampleArchiveDigest("d", "", ts), nil)
	_, errs["GetArchiveSignedDigest"] = st.GetArchiveSignedDigest(ctx, "d")
	_, errs["ListArchiveSignedDigests"] = st.ListArchiveSignedDigests(ctx, "", "", 0)
	_, errs["DeleteArchiveSignedDigest"] = st.DeleteArchiveSignedDigest(ctx, "d")
	_, _, errs["CommitArchiveComplianceReportTx"] = st.CommitArchiveComplianceReportTx(ctx, sampleArchiveReport("rp", "", ts), false, nil)
	_, errs["GetArchiveComplianceReport"] = st.GetArchiveComplianceReport(ctx, "rp")
	_, errs["ListArchiveComplianceReports"] = st.ListArchiveComplianceReports(ctx, "", "", "", 0)
	for name, err := range errs {
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("%s on closed DB expected DB error, got %v", name, err)
		}
	}
	st2 := openTestStore(t)
	badPol := sampleArchivePolicy("bad-pol", ts)
	badPol.MetricKind = "invalid"
	if err := st2.CreateArchivePolicy(ctx, badPol); err == nil || errors.Is(err, ErrConflict) {
		t.Fatalf("expected CHECK error on CreateArchivePolicy, got %v", err)
	}
	badRL := sampleArchiveRollup("bad-rl", "", ts, ts)
	badRL.SampleCount = 0
	if _, err := st2.CommitArchiveRollupTx(ctx, badRL, nil); err == nil || errors.Is(err, ErrConflict) {
		t.Fatalf("expected CHECK error on CommitArchiveRollupTx, got %v", err)
	}
	badDG := sampleArchiveDigest("bad-dg", "", ts)
	badDG.FirstSeq, badDG.LastSeq = 10, 1
	if _, _, err := st2.CommitArchiveSignedDigestTx(ctx, badDG, nil); err == nil || errors.Is(err, ErrConflict) {
		t.Fatalf("expected CHECK error on CommitArchiveSignedDigestTx, got %v", err)
	}
	badRP := sampleArchiveReport("bad-rp", "", ts)
	badRP.OverallStatus = "bogus"
	if _, _, err := st2.CommitArchiveComplianceReportTx(ctx, badRP, false, nil); err == nil || errors.Is(err, ErrConflict) {
		t.Fatalf("expected CHECK error on CommitArchiveComplianceReportTx, got %v", err)
	}
	if _, err := st2.ListArchiveRollups(ctx, "", "", "", "", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.ListArchiveSignedDigests(ctx, "", "", 9999); err != nil {
		t.Fatal(err)
	}
}
