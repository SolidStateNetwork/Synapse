package archivesvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

type countingSecrets struct {
	fakeSecrets
	listCalls atomic.Int64
	getCalls  atomic.Int64
}

func (c *countingSecrets) ListKeys(ctx context.Context, scope string) ([]string, error) {
	c.listCalls.Add(1)
	return c.fakeSecrets.ListKeys(ctx, scope)
}

func (c *countingSecrets) Get(ctx context.Context, purpose, scope, key string) ([]byte, error) {
	c.getCalls.Add(1)
	return c.fakeSecrets.Get(ctx, purpose, scope, key)
}

func TestConsumeEnvelopeNeverDecryptsVaultSecrets(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	st, aud, ob := newTestDeps(t)
	sec := &countingSecrets{}
	if err := sec.Set(ctx, archivesvc.VaultPurposeProjectSecrets, "proj-alpha", "TOKEN", []byte("SecretNeverRead99")); err != nil {
		t.Fatal(err)
	}
	caller := &fakeCaller{
		status: "healthy", circuitState: "closed",
		callFn: func(path string, req, resp any) error {
			if path != "/v1/render-compliance-report" {
				return errors.New("unexpected path")
			}
			r := req.(archivesvc.RenderComplianceReportRequest)
			out := resp.(*archivesvc.RenderComplianceReportResponse)
			out.OK = true
			out.Report = archivesvc.ComplianceReport{
				SchemaVersion: "synapse.archive.compliance-report.v1",
				ReportID:      r.ReportID,
				TenantID:      r.TenantID,
				ProjectID:     r.ProjectID,
				PeriodLabel:   r.PeriodLabel,
				GeneratedAt:   r.GeneratedAt,
				OverallStatus: "compliant",
				Markdown:      "# OK",
				ContentSHA256: strings.Repeat("a", 64),
			}
			return nil
		},
	}
	svc, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller, Secrets: sec,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	env := modulecontract.EventEnvelope{
		EventID: 101, TenantID: "tenant-1", Topic: archivesvc.TopicBackupDrillCompleted,
		CreatedAt: now.Format(time.RFC3339),
		Payload:   []byte(`{"project_id":"proj-alpha","drill_id":"bd-1","passed":true}`),
	}
	if err := svc.ConsumeEnvelope(ctx, env); err != nil {
		t.Fatal(err)
	}
	if got := sec.listCalls.Load(); got != 0 {
		t.Fatalf("expected 0 Vault ListKeys calls during ConsumeEnvelope, got %d", got)
	}
	if got := sec.getCalls.Load(); got != 0 {
		t.Fatalf("expected 0 Vault Get calls during ConsumeEnvelope, got %d", got)
	}
	reps, err := svc.ListReports(ctx, "tenant-1", "proj-alpha", "", 10)
	if err != nil || len(reps) != 1 {
		t.Fatalf("expected 1 report created and audited, got len=%d err=%v", len(reps), err)
	}
	entries, err := aud.List(ctx, 10)
	if err != nil || len(entries) != 1 || entries[0].Action != "archive.report.generated" {
		t.Fatalf("expected archive.report.generated audit entry, got %+v (%v)", entries, err)
	}
}

func TestSealSnapshotNonDestructiveConflictAndLatestLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	svc, st, aud, _, _, dataDir := newIntegrationEnv(t, now)

	if _, err := aud.Append(ctx, audit.EntryInput{
		Timestamp: now.Add(-time.Minute), Actor: "admin", Action: "init", Target: "sys", Status: "success", Summary: "init",
	}); err != nil {
		t.Fatal(err)
	}
	dg1, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-one", TenantID: "tenant-1", ProjectID: "proj-a", Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	snap1Path := filepath.Join(dataDir, dg1.ArtifactRelPath)
	latestPath := filepath.Join(dataDir, "archive", "tenant-1", "AuditSnapshot.json")
	origBytes, err := os.ReadFile(snap1Path)
	if err != nil {
		t.Fatal(err)
	}

	// Duplicate snapshot ID returns ErrConflict WITHOUT touching existing disk file or AuditSnapshot.json.
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-one", TenantID: "tenant-1", ProjectID: "proj-a", Actor: "admin",
	}); !errors.Is(err, archivesvc.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate snapshot ID, got %v", err)
	}
	afterBytes, err := os.ReadFile(snap1Path)
	if err != nil || string(afterBytes) != string(origBytes) {
		t.Fatal("duplicate SealAuditSnapshot altered existing snapshot artifact")
	}

	// Pre-existing file with no DB row returns ErrConflict (O_EXCL) without overwriting.
	orphanPath := filepath.Join(dataDir, "archive", "tenant-1", "snap-orphan.AuditSnapshot.json")
	if err := os.WriteFile(orphanPath, []byte(`{"keep":"me"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-orphan", TenantID: "tenant-1", ProjectID: "proj-a", Actor: "admin",
	}); !errors.Is(err, archivesvc.ErrConflict) {
		t.Fatalf("expected ErrConflict on pre-existing orphan file, got %v", err)
	}
	orphanAfter, _ := os.ReadFile(orphanPath)
	if string(orphanAfter) != `{"keep":"me"}` {
		t.Fatal("pre-existing orphan file was overwritten")
	}
	latestBytes, _ := os.ReadFile(latestPath)
	if !strings.Contains(string(latestBytes), `"snap-one"`) {
		t.Fatalf("AuditSnapshot.json should still point to snap-one, got %s", string(latestBytes))
	}

	// DB commit failure removes only the newly written file and leaves AuditSnapshot.json untouched.
	if _, err := st.WriterDB().Exec(`
		CREATE TRIGGER fail_digest_insert BEFORE INSERT ON archive_signed_digests
		WHEN NEW.id = 'snap-dbfail'
		BEGIN SELECT RAISE(ABORT, 'forced failure'); END;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-dbfail", TenantID: "tenant-1", ProjectID: "proj-a", Actor: "admin",
	}); err == nil {
		t.Fatal("expected error from forced DB trigger failure")
	}
	if _, err := os.Lstat(filepath.Join(dataDir, "archive", "tenant-1", "snap-dbfail.AuditSnapshot.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected failed snapshot file cleaned up")
	}
	latestAfterFail, _ := os.ReadFile(latestPath)
	if !strings.Contains(string(latestAfterFail), `"snap-one"`) {
		t.Fatalf("AuditSnapshot.json must stay intact on DB commit failure, got %s", string(latestAfterFail))
	}

	// Seal snap-two -> latest points to snap-two; deleting snap-two refreshes latest back to snap-one.
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-two", TenantID: "tenant-1", ProjectID: "proj-a", Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteSnapshot(ctx, "snap-two", "admin"); err != nil {
		t.Fatal(err)
	}
	latestRefreshed, err := os.ReadFile(latestPath)
	if err != nil || !strings.Contains(string(latestRefreshed), `"snap-one"`) {
		t.Fatalf("expected AuditSnapshot.json refreshed to snap-one, got %q (%v)", string(latestRefreshed), err)
	}

	// Deleting the last snapshot unlinks AuditSnapshot.json.
	if err := svc.DeleteSnapshot(ctx, "snap-one", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(latestPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected AuditSnapshot.json unlinked after last snapshot deleted, err=%v", err)
	}
}

func TestVerifyPinningStrictJSONAndTamperedNonHexAuditReport(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	svc, st, aud, _, _, dataDir := newIntegrationEnv(t, now)

	if _, err := aud.Append(ctx, audit.EntryInput{
		Timestamp: now.Add(-time.Minute), Actor: "admin", Action: "cfg.ok", Target: "proj-a", Status: "success", Summary: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	dg, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-pin", TenantID: "tenant-1", ProjectID: "proj-a", Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mark verified initially.
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-pin"}); err != nil {
		t.Fatal(err)
	}

	// Mismatched ExpectedSnapshotSHA256 / ExpectedPrevSnapshotSHA256 return ErrSignatureInvalid without clearing verified.
	wrongSHA := strings.Repeat("0", 64)
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-pin", ExpectedSnapshotSHA256: &wrongSHA}); !errors.Is(err, archivesvc.ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid on wrong expected snapshot SHA, got %v", err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-pin", ExpectedPrevSnapshotSHA256: &wrongSHA}); !errors.Is(err, archivesvc.ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid on wrong expected prev SHA, got %v", err)
	}
	if got, _ := svc.GetSnapshot(ctx, "snap-pin"); !got.Verified {
		t.Fatal("caller digest mismatch must not clear verified flag")
	}

	// Cross-tenant verify on caller-supplied snapshot rejected before key derivation.
	var snapObj archivesvc.SealedAuditSnapshot
	rawBytes, _ := svc.ExportAuditSnapshot(ctx, "snap-pin")
	_ = json.Unmarshal(rawBytes, &snapObj)
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{TenantID: "other", Snapshot: &snapObj}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for caller snapshot cross-tenant mismatch, got %v", err)
	}

	// Trailing JSON token rejected by strict decode and clears verified flag.
	snapPath := filepath.Join(dataDir, dg.ArtifactRelPath)
	if err := os.WriteFile(snapPath, append(append([]byte{}, rawBytes...), []byte(" {}")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-pin"}); !errors.Is(err, archivesvc.ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for trailing JSON token, got %v", err)
	}
	if got, _ := svc.GetSnapshot(ctx, "snap-pin"); got.Verified {
		t.Fatal("expected verified=false after strict decode failure")
	}

	// Metadata mismatch (project_id altered on disk) rejected.
	snapObj.ProjectID = "tampered-proj"
	badMeta, _ := json.Marshal(snapObj)
	if err := os.WriteFile(snapPath, badMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-pin"}); !errors.Is(err, archivesvc.ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for metadata mismatch, got %v", err)
	}

	// Drift #2: tampered non-hex audit_logs.entry_hash still yields a non_compliant report (not 422 invalid_digest).
	if _, err := st.WriterDB().Exec(`UPDATE audit_logs SET entry_hash='NOT-A-VALID-HEX-HASH!' WHERE seq=1`); err != nil {
		t.Fatal(err)
	}
	rep, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{
		ReportID: "rep-tampered", TenantID: "tenant-1", ProjectID: "proj-a", PeriodLabel: "2026-12", Actor: "admin",
	})
	if err != nil {
		t.Fatalf("expected non_compliant report on tampered non-hex entry_hash, got error: %v", err)
	}
	if rep.OverallStatus != "non_compliant" {
		t.Fatalf("expected non_compliant status, got %s", rep.OverallStatus)
	}
}

func TestIPCSizePrecheckResponseMismatchAndKeyMax(t *testing.T) {
	ctx := context.Background()
	st, aud, ob := newTestDeps(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	validKey := []byte(strings.Repeat("k", 32))

	// Oversized signing key (> 4096 bytes) rejected.
	svcBigKey, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob,
		ModuleCaller: &fakeCaller{status: "healthy", circuitState: "closed"},
		Subkeys:      &fakeSubkeys{key: make([]byte, archivesvc.MaxSigningKeyBytes+1)},
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcBigKey.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		Entries: []archivesvc.AuditEntry{{Seq: 1, Timestamp: now.Format(time.RFC3339), Actor: "a", Action: "b", Status: "ok"}},
	}); !errors.Is(err, archivesvc.ErrSubkeyUnavailable) {
		t.Fatalf("expected ErrSubkeyUnavailable for oversized key, got %v", err)
	}

	// IPC request > 1 MiB rejected before calling module.
	var called atomic.Bool
	c := &fakeCaller{
		status: "healthy", circuitState: "closed",
		callFn: func(path string, req, resp any) error {
			called.Store(true)
			switch path {
			case "/v1/compact-rollup":
				out := resp.(*archivesvc.CompactRollupResponse)
				out.OK = true
				out.Rollup = archivesvc.CompactRollup{TenantID: "wrong-tenant"}
			case "/v1/seal-audit-snapshot":
				out := resp.(*archivesvc.SealAuditSnapshotResponse)
				out.OK = true
				out.Snapshot = archivesvc.SealedAuditSnapshot{SnapshotID: "wrong-id"}
			case "/v1/render-compliance-report":
				out := resp.(*archivesvc.RenderComplianceReportResponse)
				out.OK = true
				out.Report = archivesvc.ComplianceReport{ReportID: "wrong-rep"}
			}
			return nil
		},
	}
	svc, err := archivesvc.New(archivesvc.Config{
		Store: st, Audit: aud, Outbox: ob, ModuleCaller: c, Subkeys: &fakeSubkeys{key: validKey},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	hugeEntry := archivesvc.AuditEntry{
		Seq: 1, Timestamp: now.Format(time.RFC3339), Actor: "a", Action: "b", Status: "ok",
		Summary: strings.Repeat("x", archivesvc.MaxModuleRequestBytes+64),
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{Entries: []archivesvc.AuditEntry{hugeEntry}}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for oversized seal request, got %v", err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{Snapshot: &archivesvc.SealedAuditSnapshot{SnapshotID: "s1", TenantID: "default", Entries: []archivesvc.AuditEntry{hugeEntry}}}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for oversized verify request, got %v", err)
	}
	if called.Load() {
		t.Fatal("module should not be called when request exceeds MaxModuleRequestBytes")
	}

	// Response identifier mismatches rejected before persisting.
	if _, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{
		ProjectID: "proj-a", MetricKind: "cpu_pct", WindowKind: "hourly",
		BucketStart: now.Format(time.RFC3339), BucketEnd: now.Add(time.Hour).Format(time.RFC3339),
		Samples: []archivesvc.RollupSample{{Value: 1}},
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for mismatched rollup response, got %v", err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-check", Entries: []archivesvc.AuditEntry{{Seq: 1, Timestamp: now.Format(time.RFC3339), Actor: "a", Action: "b", Status: "ok"}},
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for mismatched snapshot response, got %v", err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{
		ReportID: "rep-check", ProjectID: "proj-a", PeriodLabel: "2026-12",
	}); !errors.Is(err, archivesvc.ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for mismatched report response, got %v", err)
	}
}
