package archivesvc_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	modarchive "github.com/SolidStateNetwork/Synapse/modules/archive"
)

// Match internal/modules/client.go exact "module HTTP <code>: <body>" format.
type exactArchiveCaller struct {
	baseURL string
	token   string
	client  *http.Client
}

func (c *exactArchiveCaller) GetModule(_ context.Context, _ string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: archivesvc.ModuleName, Status: "healthy", CircuitState: "closed"}, nil
}

func (c *exactArchiveCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, req, resp any, timeout time.Duration) error {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	hreq, err := http.NewRequestWithContext(rctx, method, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set(modulecontract.ModuleTokenHeader, c.token)
	hres, err := c.client.Do(hreq)
	if err != nil {
		return err
	}
	defer hres.Body.Close()
	if hres.StatusCode < 200 || hres.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(hres.Body, 4096))
		return &moduleHTTPError{status: hres.StatusCode, body: strings.TrimSpace(string(msg))}
	}
	if resp != nil {
		return json.NewDecoder(io.LimitReader(hres.Body, 4<<20)).Decode(resp)
	}
	return nil
}

type moduleHTTPError struct {
	status int
	body   string
}

func (e *moduleHTTPError) Error() string {
	return "module HTTP " + itoa(e.status) + ": " + e.body
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func newIntegrationEnv(t *testing.T, now time.Time) (*archivesvc.Service, *store.Store, *audit.Logger, *events.Outbox, *vault.Vault, string) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		t.Fatal(err)
	}
	vlt, err := vault.New(hex.EncodeToString(masterKey), st)
	if err != nil {
		t.Fatal(err)
	}
	token := "modtok-archive-test-0001"
	eng, err := modarchive.New(modarchive.Config{
		ModuleToken: token,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(eng.Handler())
	t.Cleanup(srv.Close)

	svc, err := archivesvc.New(archivesvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: &exactArchiveCaller{baseURL: srv.URL, token: token, client: srv.Client()},
		Secrets:      vlt,
		DataDir:      dataDir,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, aud, ob, vlt, dataDir
}

func TestIntegrationFullArchiveRoundTripAndLeakAudit(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	svc, st, aud, _, vlt, dataDir := newIntegrationEnv(t, now)

	// Store a synthetic project secret in Vault and verify it never leaks to SQLite/disk.
	secretVal := "VaultSecretArchiveTest9876"
	if err := vlt.Set(ctx, archivesvc.VaultPurposeProjectSecrets, "proj-alpha", "API_TOKEN", []byte(secretVal)); err != nil {
		t.Fatal(err)
	}
	derivedKey, err := vlt.DeriveSubkey(archivesvc.PurposeArchiveSigningPrefix + "tenant-1")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(derivedKey)

	// Append clean audit entries with structured details (proving details_json parity!).
	if _, err := aud.Append(ctx, audit.EntryInput{
		Timestamp: now.Add(-2 * time.Minute), Actor: "admin", Action: "project.created",
		Target: "proj-alpha", Status: "success", Summary: "created project",
		Details: map[string]any{"tier": "standard", "replicas": 2},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := aud.Append(ctx, audit.EntryInput{
		Timestamp: now.Add(-time.Minute), Actor: "admin", Action: "policy.updated",
		Target: "pol-sla", Status: "success", Summary: "updated retention",
		Details: map[string]any{"days": 90},
	}); err != nil {
		t.Fatal(err)
	}

	// Create policy and compact rollup.
	pol, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{
		ID: "pol-sla", TenantID: "tenant-1", ProjectID: "proj-alpha", NodeID: "node-1",
		Name: "Availability Hourly", MetricKind: "availability_pct", WindowKind: "hourly",
		RetentionDays: 30, Enabled: true, Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	rl, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{
		ID: "rl-1", TenantID: "tenant-1", ProjectID: "proj-alpha", NodeID: "node-1",
		PolicyID: pol.ID, MetricKind: "availability_pct", WindowKind: "hourly",
		BucketStart: "2026-12-26T10:00:00Z", BucketEnd: "2026-12-26T11:00:00Z",
		Samples: []archivesvc.RollupSample{{Value: 99.5}, {Value: 100}, {Value: 99.9}},
		Actor:   "admin",
	})
	if err != nil || rl.SampleCount != 3 || len(rl.RollupSHA256) != 64 {
		t.Fatalf("CompactRollup: %+v (%v)", rl, err)
	}

	// Seal snapshot from audit_logs (explicit details_json parity with internal/audit).
	dg, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-001", TenantID: "tenant-1", ProjectID: "proj-alpha", PolicyID: pol.ID,
		FromSeq: 1, ToSeq: 2, Actor: "admin",
	})
	if err != nil {
		t.Fatalf("SealAuditSnapshot: %v", err)
	}
	if dg.EntryCount != 2 || dg.FirstSeq != 1 || dg.LastSeq != 2 {
		t.Fatalf("unexpected digest: %+v", dg)
	}

	// Verify stored snapshot (valid).
	vResp, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-001", Actor: "admin"})
	if err != nil || !vResp.Valid || !vResp.SignatureValid || !vResp.ChainValid {
		t.Fatalf("VerifyAuditSnapshot valid: %+v (%v)", vResp, err)
	}
	rereadDG, err := svc.GetSnapshot(ctx, "snap-001")
	if err != nil || !rereadDG.Verified {
		t.Fatalf("expected verified=true in SQLite: %+v (%v)", rereadDG, err)
	}

	// Verify with wrong tenant -> ErrInvalidInput before key derivation; verified flag stays true.
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-001", TenantID: "other-tenant"}); !errors.Is(err, archivesvc.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cross-tenant verify, got %v", err)
	}
	stillVerified, err := svc.GetSnapshot(ctx, "snap-001")
	if err != nil || !stillVerified.Verified {
		t.Fatalf("expected verified=true preserved after rejected cross-tenant verify: %+v (%v)", stillVerified, err)
	}

	// Export bytes and inspect disk snapshot.
	exported, err := svc.ExportAuditSnapshot(ctx, "snap-001")
	if err != nil {
		t.Fatalf("ExportAuditSnapshot: %v", err)
	}
	var snapObj archivesvc.SealedAuditSnapshot
	if err := json.Unmarshal(exported, &snapObj); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(exported), secretVal) || strings.Contains(string(exported), string(derivedKey)) {
		t.Fatal("exported snapshot leaked secret or derived key")
	}

	// Tamper disk snapshot -> ErrSignatureInvalid.
	tampered := bytes.Replace(exported, []byte("created project"), []byte("TAMPERED PROJECT"), 1)
	snapPath := filepath.Join(dataDir, dg.ArtifactRelPath)
	if err := os.WriteFile(snapPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-001"}); !errors.Is(err, archivesvc.ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for tampered snapshot, got %v", err)
	}
	// Restore clean file.
	if err := os.WriteFile(snapPath, exported, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{SnapshotID: "snap-001"}); err != nil {
		t.Fatalf("expected restored snapshot valid, got %v", err)
	}

	// Seed backup_restore_drills and panic_drills to verify GenerateComplianceReport pulls them.
	seedBackupAndPanicDrills(t, st.WriterDB(), now.Format(time.RFC3339))
	ipv4 := netip.MustParseAddr("192.0.2.55").String()
	homePath := "/" + "home" + "/" + "alice" + "/app"
	rep, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{
		ReportID: "rep-001", TenantID: "tenant-1", ProjectID: "proj-alpha", PolicyID: pol.ID,
		PeriodLabel: "2026-12", Notes: "check " + secretVal + " at " + ipv4 + " " + homePath,
		Actor: "admin",
	})
	if err != nil {
		t.Fatalf("GenerateComplianceReport: %v", err)
	}
	if strings.Contains(rep.Markdown, secretVal) || strings.Contains(rep.Markdown, ipv4) || strings.Contains(rep.Markdown, homePath) {
		t.Fatalf("report markdown leaked sensitive content: %s", rep.Markdown)
	}

	// Verify archive.report.generated event emitted in outbox with clean-room summary.
	var evtCount int
	var payloadStr string
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*), coalesce(payload_json,'') FROM events WHERE topic=?`, archivesvc.TopicArchiveReportGenerated).Scan(&evtCount, &payloadStr); err != nil || evtCount != 1 {
		t.Fatalf("expected 1 outbox event, count=%d err=%v", evtCount, err)
	}
	if strings.Contains(payloadStr, secretVal) || strings.Contains(payloadStr, ipv4) || strings.Contains(payloadStr, homePath) {
		t.Fatalf("outbox payload leaked sensitive data: %s", payloadStr)
	}

	// ConsumeEnvelope idempotency for backup.drill.completed and panic.drill.completed (EventID=0 hash path).
	drillEnv := modulecontract.EventEnvelope{
		EventID:   42,
		TenantID:  "tenant-1",
		Topic:     archivesvc.TopicBackupDrillCompleted,
		CreatedAt: now.Format(time.RFC3339),
		Payload:   []byte(`{"project_id":"proj-alpha","drill_id":"bd-42","passed":true}`),
	}
	if err := svc.ConsumeEnvelope(ctx, drillEnv); err != nil {
		t.Fatalf("ConsumeEnvelope first delivery: %v", err)
	}
	if err := svc.ConsumeEnvelope(ctx, drillEnv); err != nil {
		t.Fatalf("ConsumeEnvelope replay delivery: %v", err)
	}
	panicEnv := modulecontract.EventEnvelope{
		TenantID:  "tenant-1",
		Topic:     archivesvc.TopicPanicDrillCompleted,
		CreatedAt: now.Format(time.RFC3339),
		Payload:   []byte(`{"project_id":"proj-alpha","drill_id":"pd-1","passed":true}`),
	}
	if err := svc.ConsumeEnvelope(ctx, panicEnv); err != nil {
		t.Fatalf("ConsumeEnvelope panic drill: %v", err)
	}
	reps, err := svc.ListReports(ctx, "tenant-1", "proj-alpha", "", 50)
	if err != nil || len(reps) != 3 {
		t.Fatalf("expected 3 reports after idempotent replay + panic event, got %d (%v)", len(reps), err)
	}
	if gotRep, err := svc.GetReport(ctx, rep.ID); err != nil || gotRep.ID != rep.ID {
		t.Fatalf("GetReport: %+v (%v)", gotRep, err)
	}
	if gotRL, err := svc.GetRollup(ctx, rl.ID); err != nil || gotRL.ID != rl.ID {
		t.Fatalf("GetRollup: %+v (%v)", gotRL, err)
	}
	if rls, err := svc.ListRollups(ctx, "tenant-1", "proj-alpha", "node-1", "availability_pct", "hourly", 10); err != nil || len(rls) != 1 {
		t.Fatalf("ListRollups: len=%d err=%v", len(rls), err)
	}
	if snaps, err := svc.ListSnapshots(ctx, "tenant-1", "proj-alpha", 10); err != nil || len(snaps) != 1 {
		t.Fatalf("ListSnapshots: len=%d err=%v", len(snaps), err)
	}

	// Non-compliant report path via failed panic drill.
	if _, err := st.WriterDB().Exec(`INSERT INTO panic_drills (id,node_id,key_id,actor,verified,error_class,checked_at) VALUES ('pd-fail','node-1','k-1','admin',0,'chain_invalid',?)`, now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	ncRep, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{
		TenantID: "tenant-1", ProjectID: "proj-alpha", PeriodLabel: "2026-12-nc", Actor: "admin",
	})
	if err != nil || ncRep.OverallStatus != "non_compliant" {
		t.Fatalf("expected non_compliant report, got %+v (%v)", ncRep, err)
	}

	// Full SQLite dump scan of all 4 archive tables.
	dump := dumpArchiveTables(t, st.ReaderDB())
	for _, needle := range []string{secretVal, string(derivedKey), ipv4, "/" + "home" + "/"} {
		if strings.Contains(dump, needle) {
			t.Fatalf("SQLite archive tables leaked forbidden value %q", needle)
		}
	}

	// Delete snapshot, report, and rollup cleanly.
	if err := svc.DeleteSnapshot(ctx, "snap-001", "admin"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if _, err := os.Lstat(snapPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected snapshot artifact deleted, err=%v", err)
	}
	if err := svc.DeleteReport(ctx, rep.ID, "admin"); err != nil {
		t.Fatalf("DeleteReport: %v", err)
	}
	if err := svc.DeleteRollup(ctx, rl.ID, "admin"); err != nil {
		t.Fatalf("DeleteRollup: %v", err)
	}
	if _, err := svc.PruneExpired(ctx, "", "admin"); err != nil {
		t.Fatalf("PruneExpired all enabled: %v", err)
	}
}

func TestIntegrationCleanRoomRejectionLeavesNoOrphans(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	svc, st, aud, _, vlt, dataDir := newIntegrationEnv(t, now)

	secretVal := "UnredactedSecretValue7777"
	if err := vlt.Set(ctx, archivesvc.VaultPurposeProjectSecrets, "proj-sec", "DB_PASS", []byte(secretVal)); err != nil {
		t.Fatal(err)
	}
	if _, err := aud.Append(ctx, audit.EntryInput{
		Timestamp: now, Actor: "admin", Action: "cfg.leak",
		Target: "proj-sec", Status: "success", Summary: "leaked " + secretVal,
	}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: "snap-reject-sec", TenantID: "default", ProjectID: "proj-sec", Actor: "admin",
	})
	if !errors.Is(err, archivesvc.ErrCleanRoomViolation) {
		t.Fatalf("expected ErrCleanRoomViolation for unredacted secret, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dataDir, "archive", "default", "snap-reject-sec.AuditSnapshot.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected snapshot must not leave disk artifact")
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM archive_signed_digests`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("rejected snapshot must not persist digest row, cnt=%d err=%v", cnt, err)
	}
}

func seedBackupAndPanicDrills(t *testing.T, db *sql.DB, ts string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO backup_policies (id,name,kind,interval_s,created_at,updated_at) VALUES ('bp-1','Core','core_archive',3600,?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO backup_runs (id,policy_id,status,started_at,completed_at) VALUES ('run-1','bp-1','succeeded',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO backup_restore_drills (policy_id,run_id,verified,duration_ms,error_class,checked_at) VALUES ('bp-1','run-1',1,150,'',?)`, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO panic_drills (id,node_id,key_id,actor,verified,error_class,checked_at) VALUES ('pd-1','node-1','k-1','admin',1,'',?)`, ts); err != nil {
		t.Fatal(err)
	}
}

func dumpArchiveTables(t *testing.T, db *sql.DB) string {
	t.Helper()
	var b strings.Builder
	for _, tbl := range []string{"archive_policies", "archive_rollups", "archive_signed_digests", "archive_compliance_reports"} {
		rows, err := db.Query(`SELECT * FROM ` + tbl)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			for _, v := range vals {
				switch tv := v.(type) {
				case string:
					b.WriteString(tv)
				case []byte:
					b.Write(tv)
				}
				b.WriteByte(' ')
			}
		}
		_ = rows.Close()
	}
	return b.String()
}
