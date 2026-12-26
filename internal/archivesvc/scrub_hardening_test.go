package archivesvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestScrubParityMapErrorAndExactSegments(t *testing.T) {
	// unicode.Cf format controls caught by hasControl and stripped by stripControlChars.
	bidi := "\u202e"
	zwsp := "\u200b"
	if !hasControl("hello" + bidi) {
		t.Fatal("expected hasControl true for bidi override")
	}
	if got := stripControlChars("a" + zwsp + "b" + bidi + "c"); got != "abc" {
		t.Fatalf("expected Cf chars stripped, got %q", got)
	}

	// Unbracketed IPv6 with trailing :port redacts IP while preserving clean output.
	v6Port := "2001:0db8:0000:0000:0000:0000:0000:0001:8443"
	if out := stripCleanRoom("peer=" + v6Port); strings.Contains(out, "2001:0db8") || !strings.Contains(out, redactIPLiteral+":8443") {
		t.Fatalf("unexpected IPv6:port redaction: %q", out)
	}

	// Unclosed KV quote, URL userinfo with query, and placeholder preservation.
	for _, in := range []string{
		`password="unclosed-pass-val`,
		`token='unclosed-tok-val`,
		`https://user:urlpass@example.invalid?x=1`,
	} {
		out := scrubWithKnownSecrets(in, nil)
		for _, leak := range []string{"unclosed-pass-val", "unclosed-tok-val", "urlpass"} {
			if strings.Contains(out, leak) {
				t.Fatalf("scrub leaked %q in %q", leak, out)
			}
		}
	}
	if out := scrubWithKnownSecrets(`password="[REDACTED_SECRET]"`, nil); out != `password="[REDACTED_SECRET]"` {
		t.Fatalf("expected placeholder preserved, got %q", out)
	}

	// mapModuleError: 413, HasPrefix (not Index), closed 19-value allowlist.
	if err := mapModuleError(errors.New("module HTTP 413: body too large")); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for HTTP 413, got %v", err)
	}
	if err := mapModuleError(errors.New("wrapped module HTTP 422: {\"error_class\":\"chain_broken\"}")); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable when 422 prefix is not at start, got %v", err)
	}
	if err := mapModuleError(errors.New("module HTTP 422: {\"error_class\":\"unknown_custom\"}")); err == nil || err.Error() != ErrValidationFailed.Error() {
		t.Fatalf("expected bare ErrValidationFailed for unknown error_class, got %v", err)
	}
	if err := mapModuleError(errors.New("module HTTP 422: {\"error_class\":\"invalid_digest\"}")); !errors.Is(err, ErrValidationFailed) || !strings.Contains(err.Error(), "invalid_digest") {
		t.Fatalf("expected allowlisted invalid_digest wrapped, got %v", err)
	}

	// parseArchiveRelPath rejects whitespace-padded segments.
	for _, bad := range []string{
		"archive/ default/snap-1.AuditSnapshot.json",
		"archive/default /snap-1.AuditSnapshot.json",
		"archive/default/ snap-1.AuditSnapshot.json",
	} {
		if _, _, err := parseArchiveRelPath(bad); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("parseArchiveRelPath(%q) expected ErrPathViolation, got %v", bad, err)
		}
	}

	// deterministicEventID includes TenantID when EventID == 0.
	e1 := modulecontract.EventEnvelope{TenantID: "tenant-a", Topic: TopicBackupDrillCompleted, CreatedAt: "2026-12-26T00:00:00Z", Payload: []byte(`{}`)}
	e2 := e1
	e2.TenantID = "tenant-b"
	if deterministicEventID(e1, "rep-ev") == deterministicEventID(e2, "rep-ev") {
		t.Fatal("deterministicEventID must differ across tenants when EventID == 0")
	}

	// collectProjectSecrets trims whitespace, skips placeholders/short/dups, and raises cap to 128.
	sec := &mapSecrets{items: make(map[string][]byte)}
	for i := 0; i < 135; i++ {
		sec.items[fmt.Sprintf("k%03d", i)] = []byte(fmt.Sprintf("  secret-value-%03d  ", i))
	}
	sec.items["ph"] = []byte(redactLiteral)
	sec.items["short"] = []byte("ab")
	sec.items["dup"] = []byte("secret-value-000")
	svc := newInternalSvc(t, t.TempDir())
	svc.secrets = sec
	vals, cleanup := svc.collectProjectSecrets(context.Background(), "proj")
	defer cleanup()
	if len(vals) != 128 {
		t.Fatalf("expected 128 collected secrets, got %d", len(vals))
	}
	for _, v := range vals {
		if strings.HasPrefix(v, " ") || strings.HasSuffix(v, " ") || isRedactedPlaceholder(v) {
			t.Fatalf("unexpected collected secret value: %q", v)
		}
	}
}

type mapSecrets struct {
	items map[string][]byte
}

func (m *mapSecrets) Set(context.Context, string, string, string, []byte) error { return nil }
func (m *mapSecrets) Delete(context.Context, string, string) error              { return nil }
func (m *mapSecrets) ListKeys(context.Context, string) ([]string, error) {
	keys := make([]string, 0, len(m.items))
	for k := range m.items {
		keys = append(keys, k)
	}
	return keys, nil
}
func (m *mapSecrets) Get(_ context.Context, _, _, key string) ([]byte, error) {
	v, ok := m.items[key]
	if !ok {
		return nil, ErrNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func TestJailAndScrubCoverageBranches(t *testing.T) {
	ctx := context.Background()

	// sameRFC3339Instant: equal with timezone offset, different instants, invalid string.
	if !sameRFC3339Instant("2026-12-26T14:00:00+02:00", "2026-12-26T12:00:00Z") {
		t.Fatal("expected equivalent RFC3339 instants with offset to match")
	}
	if sameRFC3339Instant("2026-12-26T12:00:00Z", "2026-12-26T13:00:00Z") {
		t.Fatal("expected distinct instants not to match")
	}
	if sameRFC3339Instant("not-a-time", "2026-12-26T12:00:00Z") {
		t.Fatal("expected invalid timestamp not to match")
	}

	// isLowerHex64 with non-hex character of length 64.
	if isLowerHex64(strings.Repeat("g", 64)) || isLowerHex64("short") {
		t.Fatal("expected invalid hex rejected")
	}

	// redactKVSecrets placeholder preservation across quote styles & unclosed quotes.
	for _, in := range []string{
		`password='[REDACTED_SECRET]'`,
		`password="[REDACTED_SECRET]`,
		`password='[REDACTED_SECRET]`,
		`password=[REDACTED_SECRET]`,
	} {
		if out := redactKVSecrets(in); out != in {
			t.Fatalf("expected placeholder %q unchanged, got %q", in, out)
		}
	}

	// matchBracketedIPv6 & matchUnbracketedIPv6 edge cases.
	for _, in := range []string{
		`[not-a-v6] [:::] [192.0.2.1]`,
		`:::g 2001:db8::1foo 2001:0db8:0000:0000:0000:0000:0000:0001:99a`,
		`zone=fe80::1%eth0`,
	} {
		out := stripCleanRoom(in)
		if strings.Contains(in, "fe80::1%eth0") && strings.Contains(out, "fe80::1%eth0") {
			t.Fatalf("expected zone IPv6 redacted, got %q", out)
		}
	}

	// Jail edge cases: missing/symlink dataDir, invalid slugs, oversized payload, existing dir/file, cleanupArtifactsLocked failure.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := openDataDirRoot(missingDir); err == nil {
		t.Fatal("expected error for missing dataDir")
	}
	symTarget := t.TempDir()
	symDataDir := filepath.Join(t.TempDir(), "sym-data")
	if err := os.Symlink(symTarget, symDataDir); err == nil {
		if _, err := openDataDirRoot(symDataDir); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation for symlink dataDir, got %v", err)
		}
	}

	dataDir := t.TempDir()
	svc := newInternalSvc(t, dataDir)
	if _, err := svc.writeSnapshotExclusive("../bad", "s1", []byte("{}")); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if _, err := svc.writeSnapshotExclusive("default", "../bad", []byte("{}")); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if _, err := svc.writeSnapshotExclusive("default", "s1", make([]byte, MaxSnapshotFileBytes+1)); !errors.Is(err, ErrValidationFailed) {
		t.Fatal(err)
	}
	if err := svc.writeLatestSnapshot("../bad", []byte("{}")); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if err := svc.writeLatestSnapshot("default", make([]byte, MaxSnapshotFileBytes+1)); !errors.Is(err, ErrValidationFailed) {
		t.Fatal(err)
	}
	if _, err := svc.writeSnapshotExclusive("default", "s-ok", []byte(`{"snapshot_id":"s-ok","tenant_id":"default"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.writeSnapshotExclusive("default", "s-ok", []byte(`{}`)); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate exclusive write, got %v", err)
	}
	// Directory in place of snapshot file -> ErrPathViolation.
	tDir := filepath.Join(dataDir, "archive", "default")
	if err := os.Mkdir(filepath.Join(tDir, "s-dir.AuditSnapshot.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.writeSnapshotExclusive("default", "s-dir", []byte(`{}`)); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for dir target, got %v", err)
	}
	// cleanupArtifactsLocked tracks unlink failures on non-regular targets.
	removed, failed := svc.cleanupArtifactsLocked(ctx, []string{"archive/default/s-dir.AuditSnapshot.json"})
	if removed != 0 || failed != 1 {
		t.Fatalf("expected removed=0 failed=1, got %d/%d", removed, failed)
	}

	// reconcileLatestSnapshotLocked: corrupt regular AuditSnapshot.json unlinked cleanly; symlink returns ErrPathViolation.
	latestPath := filepath.Join(tDir, latestSnapshotName)
	if err := os.WriteFile(latestPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.reconcileLatestSnapshotLocked(ctx, "default", map[string]struct{}{}); err != nil {
		t.Fatalf("reconcileLatestSnapshotLocked corrupt: %v", err)
	}
	if _, err := os.Lstat(latestPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected corrupt AuditSnapshot.json unlinked, err=%v", err)
	}
	if err := svc.reconcileLatestSnapshotLocked(ctx, "default", map[string]struct{}{}); err != nil {
		t.Fatalf("reconcileLatestSnapshotLocked missing: %v", err)
	}
	if err := svc.reconcileLatestSnapshotLocked(ctx, "../bad", map[string]struct{}{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for bad tenant, got %v", err)
	}
	outside := filepath.Join(t.TempDir(), "ext.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, latestPath); err == nil {
		if err := svc.reconcileLatestSnapshotLocked(ctx, "default", map[string]struct{}{}); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation reconciling symlink latest, got %v", err)
		}
		_ = os.Remove(latestPath)
	}

	// Closed DB errors for PruneExpired.
	_ = svc.store.Close()
	if _, err := svc.PruneExpired(ctx, "", "admin"); err == nil {
		t.Fatal("expected error from PruneExpired on closed DB")
	}
}

func TestValidatePolicyTenantConsistency(t *testing.T) {
	ctx := context.Background()
	svc := newInternalSvc(t, t.TempDir())
	if _, err := svc.CreatePolicy(ctx, PolicyInput{
		ID: "pol-tenant-a", TenantID: "tenant-a", ProjectID: "proj-1",
		Name: "Tenant A Policy", MetricKind: "cpu_pct", WindowKind: "hourly", RetentionDays: 30, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.validatePolicyTenant(ctx, "pol-missing", "tenant-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing policy, got %v", err)
	}
	if err := svc.validatePolicyTenant(ctx, "pol-tenant-a", "tenant-b"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cross-tenant policy, got %v", err)
	}
	if err := svc.validatePolicyTenant(ctx, "pol-tenant-a", "tenant-a"); err != nil {
		t.Fatalf("expected nil for matching tenant, got %v", err)
	}
	if _, err := svc.CompactRollup(ctx, CompactRollupInput{
		TenantID: "tenant-b", ProjectID: "proj-1", PolicyID: "pol-tenant-a",
		MetricKind: "cpu_pct", WindowKind: "hourly",
		BucketStart: "2026-12-26T00:00:00Z", BucketEnd: "2026-12-26T01:00:00Z",
		Samples: []RollupSample{{Value: 1}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CompactRollup cross-tenant policy_id got %v, want ErrInvalidInput", err)
	}
	if _, err := svc.SealAuditSnapshot(ctx, SealSnapshotInput{
		TenantID: "tenant-b", ProjectID: "proj-1", PolicyID: "pol-tenant-a",
		Entries: []AuditEntry{{Seq: 1, Timestamp: "2026-12-26T00:00:00Z", Actor: "a", Action: "b", Status: "ok"}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SealAuditSnapshot cross-tenant policy_id got %v, want ErrInvalidInput", err)
	}
	if _, err := svc.GenerateComplianceReport(ctx, GenerateReportInput{
		TenantID: "tenant-b", ProjectID: "proj-1", PolicyID: "pol-tenant-a", PeriodLabel: "2026-Q4",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GenerateComplianceReport cross-tenant policy_id got %v, want ErrInvalidInput", err)
	}
}
