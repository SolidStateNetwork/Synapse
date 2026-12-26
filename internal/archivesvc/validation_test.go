package archivesvc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestValidationEdgeCasesAndModuleErrorPaths(t *testing.T) {
	ctx := context.Background()
	st, aud, ob := newTestDeps(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	validKey := []byte(strings.Repeat("z", 32))

	c := &fakeCaller{
		status: "healthy", circuitState: "closed",
		callFn: func(path string, _, resp any) error {
			switch path {
			case "/v1/verify-audit-snapshot":
				r := resp.(*archivesvc.VerifyAuditSnapshotResponse)
				r.OK, r.Valid, r.SignatureValid, r.ChainValid, r.ErrorClass = true, false, true, false, "chain_broken"
				return nil
			case "/v1/compact-rollup":
				return errors.New("transport reset")
			}
			return errors.New("module HTTP 422: {not-json")
		},
	}
	svc, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: c,
		Subkeys: &fakeSubkeys{key: validKey},
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Input validation matrix across every public entrypoint.
	badActor := "bad\x01actor"
	badSlug := "../bad"
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{Actor: badActor}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "p1", TenantID: strings.Repeat("t", 65)}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "p1", ProjectID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "p1", ProjectID: "proj", NodeID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{ID: "p1", ProjectID: "proj", Name: " "}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GetPolicy(ctx, badSlug); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "missing"}); !errors.Is(err, archivesvc.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, badSlug, "admin"); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, "missing", "admin"); !errors.Is(err, archivesvc.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{Actor: badActor}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{TenantID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{ProjectID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{ProjectID: "p", NodeID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{ProjectID: "p", MetricKind: "bad"}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{ID: badSlug, ProjectID: "p", MetricKind: "cpu_pct", WindowKind: "hourly", Samples: []archivesvc.RollupSample{{Value: 1}}}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{PolicyID: badSlug, ProjectID: "p", MetricKind: "cpu_pct", WindowKind: "hourly", Samples: []archivesvc.RollupSample{{Value: 1}}}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GetRollup(ctx, badSlug); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if err := svc.DeleteRollup(ctx, badSlug, "admin"); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PruneExpired(ctx, badSlug, "admin"); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PruneExpired(ctx, "missing", "admin"); !errors.Is(err, archivesvc.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{Actor: badActor}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{SnapshotID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{FromSeq: 5, ToSeq: 2}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{Actor: badActor}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "missing"}); !errors.Is(err, archivesvc.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.ExportAuditSnapshot(ctx, badSlug); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GetSnapshot(ctx, badSlug); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if err := svc.DeleteSnapshot(ctx, badSlug, "admin"); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{Actor: badActor}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{ProjectID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{ProjectID: "p", ReportID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{ProjectID: "p", PolicyID: badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{ProjectID: "p", PeriodLabel: ""}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.GetReport(ctx, badSlug); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if err := svc.DeleteReport(ctx, badSlug, "admin"); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}

	// VerifyAuditSnapshot caller-provided chain_broken & module error mappings.
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{
		Snapshot: &archivesvc.SealedAuditSnapshot{SnapshotID: "ext-1", TenantID: "default"},
	}); !errors.Is(err, archivesvc.ErrChainBroken) {
		t.Fatalf("expected ErrChainBroken, got %v", err)
	}
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{
		ProjectID: "proj-a", MetricKind: "cpu_pct", WindowKind: "hourly",
		BucketStart: "2026-12-26T00:00:00Z", BucketEnd: "2026-12-26T01:00:00Z",
		Samples: []archivesvc.RollupSample{{Value: 10}},
	}); !errors.Is(err, archivesvc.ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		Entries: []archivesvc.AuditEntry{{Seq: 1, Timestamp: now.Format(time.RFC3339), Actor: "a", Action: "b", Status: "ok"}},
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed, got %v", err)
	}

	// PatchPolicy covers NodeID & MetricKind + invalid patches + NotFound helpers.
	if _, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{
		ID: "pol-patch", ProjectID: "proj-a", Name: "P", MetricKind: "cpu_pct", WindowKind: "hourly", RetentionDays: 10, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	newNode, newMetric := "node-2", "ram_pct"
	if p, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "pol-patch", NodeID: &newNode, MetricKind: &newMetric}); err != nil || p.NodeID != "node-2" || p.MetricKind != "ram_pct" {
		t.Fatalf("PatchPolicy node/metric: %+v (%v)", p, err)
	}
	badMetric, badWin, badDays := "bad", "bad", 9999
	badName := " "
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "pol-patch", Name: &badName}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "pol-patch", NodeID: &badSlug}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "pol-patch", MetricKind: &badMetric}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "pol-patch", WindowKind: &badWin}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{ID: "pol-patch", RetentionDays: &badDays}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatal(err)
	}
	for _, e := range []error{
		func() error { _, err := svc.GetRollup(ctx, "missing"); return err }(),
		func() error { _, err := svc.GetReport(ctx, "missing"); return err }(),
		func() error { _, err := svc.GetSnapshot(ctx, "missing"); return err }(),
		func() error { _, err := svc.ExportAuditSnapshot(ctx, "missing"); return err }(),
		svc.DeleteSnapshot(ctx, "missing", "admin"),
		svc.DeleteRollup(ctx, "missing", "admin"),
		svc.DeleteReport(ctx, "missing", "admin"),
	} {
		if !errors.Is(e, archivesvc.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", e)
		}
	}

	// resp.OK == false on rollup, seal, and report endpoints.
	okFalse := &fakeCaller{status: "healthy", circuitState: "closed", callFn: func(string, any, any) error { return nil }}
	svcFalse, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: okFalse,
		Subkeys: &fakeSubkeys{key: validKey}, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcFalse.CompactRollup(ctx, archivesvc.CompactRollupInput{
		ProjectID: "proj-a", MetricKind: "cpu_pct", WindowKind: "hourly",
		BucketStart: "2026-12-26T00:00:00Z", BucketEnd: "2026-12-26T01:00:00Z",
		Samples: []archivesvc.RollupSample{{Value: 1}},
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed on rollup OK=false, got %v", err)
	}
	if _, err := svcFalse.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		Entries: []archivesvc.AuditEntry{{Seq: 1, Timestamp: now.Format(time.RFC3339), Actor: "a", Action: "b", Status: "ok"}},
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed on seal OK=false, got %v", err)
	}
	if _, err := svcFalse.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{
		ProjectID: "proj-a", PeriodLabel: "2026-12",
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed on report OK=false, got %v", err)
	}
	// DeletePolicy unlinks cascaded digest files, and PruneExpired removes expired files.
	oldTS := now.Add(-60 * 24 * time.Hour).Format(time.RFC3339)
	h := strings.Repeat("a", 64)
	expPath := "archive/default/dg-exp.AuditSnapshot.json"
	if err := os.MkdirAll(filepath.Join(st.DataDir(), "archive", "default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.DataDir(), expPath), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, store.ArchiveSignedDigestRecord{
		ID: "dg-exp", TenantID: "default", ProjectID: "proj-a", PolicyID: "pol-patch",
		FirstSeq: 1, LastSeq: 1, EntryCount: 1, HeadHash: h, TipHash: h, SnapshotSHA256: h,
		SignerFingerprint: "sha256:" + strings.Repeat("b", 16), SignatureHMACSHA256: h,
		ArtifactRelPath: expPath, SealedAt: oldTS,
	}, nil); err != nil {
		t.Fatal(err)
	}
	pRes, err := svc.PruneExpired(ctx, "pol-patch", "admin")
	if err != nil || pRes.DigestsDeleted != 1 || pRes.FilesRemoved != 1 {
		t.Fatalf("expected 1 expired digest & file pruned, got %+v (%v)", pRes, err)
	}
	casPath := "archive/default/dg-cas.AuditSnapshot.json"
	if err := os.WriteFile(filepath.Join(st.DataDir(), casPath), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, store.ArchiveSignedDigestRecord{
		ID: "dg-cas", TenantID: "default", ProjectID: "proj-a", PolicyID: "pol-patch",
		FirstSeq: 1, LastSeq: 1, EntryCount: 1, HeadHash: h, TipHash: h, SnapshotSHA256: h,
		SignerFingerprint: "sha256:" + strings.Repeat("b", 16), SignatureHMACSHA256: h,
		ArtifactRelPath: casPath, SealedAt: now.Format(time.RFC3339),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, "pol-patch", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(st.DataDir(), casPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected cascaded snapshot file deleted")
	}

	// Verify offline Status after store close returns DB error cleanly.
	_, _ = aud.Append(ctx, audit.EntryInput{Timestamp: now, Actor: "a", Action: "b", Status: "ok"})
	_ = st.Close()
	if _, err := svc.Status(ctx); err == nil {
		t.Fatal("expected error from Status on closed DB")
	}
}

func TestSubkeyErrorsCorruptSnapshotAndEventIsolation(t *testing.T) {
	ctx := context.Background()
	st, aud, ob := newTestDeps(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	// Subkeys nil -> ErrSubkeyUnavailable.
	caller := &fakeCaller{status: "healthy", circuitState: "closed", callFn: func(string, any, any) error {
		return errors.New("module HTTP 422: {\"error_class\":\"bad_req\"}")
	}}
	svcNoKey, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcNoKey.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		Entries: []archivesvc.AuditEntry{{Seq: 1, Timestamp: now.Format(time.RFC3339), Actor: "a", Action: "b", Status: "ok"}},
	}); !errors.Is(err, archivesvc.ErrSubkeyUnavailable) {
		t.Fatalf("expected ErrSubkeyUnavailable, got %v", err)
	}
	if _, err := svcNoKey.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{
		Snapshot: &archivesvc.SealedAuditSnapshot{SnapshotID: "s1", TenantID: "default"},
	}); !errors.Is(err, archivesvc.ErrSubkeyUnavailable) {
		t.Fatalf("expected ErrSubkeyUnavailable on verify, got %v", err)
	}

	// Subkey DeriveSubkey error -> ErrSubkeyUnavailable.
	svcErrKey, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller,
		Subkeys: &fakeSubkeys{err: errors.New("hkdf failed")},
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcErrKey.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{
		Snapshot: &archivesvc.SealedAuditSnapshot{SnapshotID: "s1", TenantID: "default"},
	}); !errors.Is(err, archivesvc.ErrSubkeyUnavailable) {
		t.Fatalf("expected ErrSubkeyUnavailable on hkdf error, got %v", err)
	}

	// Offline VerifyAuditSnapshot -> ErrModuleUnavailable.
	svcOff, err := archivesvc.New(archivesvc.Config{Store: st, Audit: aud, Outbox: ob, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcOff.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "s1"}); !errors.Is(err, archivesvc.ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}

	// Corrupt JSON on disk -> ErrSignatureInvalid.
	h := strings.Repeat("f", 64)
	badRel := "archive/default/dg-corrupt.AuditSnapshot.json"
	if err := os.MkdirAll(filepath.Join(st.DataDir(), "archive", "default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.DataDir(), badRel), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CommitArchiveSignedDigestTx(ctx, store.ArchiveSignedDigestRecord{
		ID: "dg-corrupt", TenantID: "default", FirstSeq: 1, LastSeq: 1, EntryCount: 1,
		HeadHash: h, TipHash: h, SnapshotSHA256: h,
		SignerFingerprint: "sha256:" + strings.Repeat("a", 16), SignatureHMACSHA256: h,
		ArtifactRelPath: badRel, SealedAt: now.Format(time.RFC3339),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svcErrKey.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "dg-corrupt"}); !errors.Is(err, archivesvc.ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for corrupt snapshot JSON, got %v", err)
	}
	// Invalid tenant/project/policy on SealAuditSnapshot & GenerateComplianceReport.
	for _, err := range []error{
		func() error {
			_, e := svcErrKey.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{TenantID: "../bad"})
			return e
		}(),
		func() error {
			_, e := svcErrKey.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{ProjectID: "../bad"})
			return e
		}(),
		func() error {
			_, e := svcErrKey.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{PolicyID: "../bad"})
			return e
		}(),
		func() error {
			_, e := svcErrKey.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{TenantID: "../bad", ProjectID: "p", PeriodLabel: "2026"})
			return e
		}(),
		func() error {
			_, e := svcErrKey.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{TenantID: "../bad", Snapshot: &archivesvc.SealedAuditSnapshot{SnapshotID: "s1"}})
			return e
		}(),
	} {
		if !errors.Is(err, archivesvc.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
	}
}
