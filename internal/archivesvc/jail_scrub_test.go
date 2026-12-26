package archivesvc

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func newInternalSvc(t *testing.T, dataDir string) *Service {
	t.Helper()
	st, err := store.OpenDataDir(context.Background(), t.TempDir())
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
	svc, err := New(Config{
		Store:   st,
		Audit:   aud,
		Outbox:  ob,
		DataDir: dataDir,
		Now:     func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestScrubTwoLayerCleanRoomAndTruncate(t *testing.T) {
	pemHeader := "-----" + "BEGIN " + "RSA " + "PRIVATE " + "KEY" + "-----"
	pemFooter := "-----" + "END " + "RSA " + "PRIVATE " + "KEY" + "-----"
	homePath := "/" + "home" + "/" + "operator" + "/secret.conf"
	usersPath := "/" + "Users" + "/" + "operator" + "/key.pem"
	ipv4 := netip.MustParseAddr("192.0.2.42").String()
	ipv6 := netip.MustParseAddr("2001:db8::7").String()
	synTok := "syn_" + "sess_" + "abcdef123456"
	ghTok := "gh" + "p_" + "1234567890abcdef"
	skTok := "sk-" + "proj-" + "1234567890abcdef"
	vaultSecret := "SuperSecretValue99"

	input := strings.Join([]string{
		pemHeader + " body " + pemFooter,
		"Authorization: Digest username=\"alice\", nonce=\"n123\", response=\"r456\"",
		"Bearer " + synTok,
		"token=" + ghTok,
		"api_key=" + skTok,
		"https://admin:pass123@example.invalid/path",
		"host=" + ipv4 + " v6=[" + ipv6 + "]",
		"file=" + homePath + " mac=" + usersPath,
		"raw=" + vaultSecret,
	}, " | ")

	got := scrubWithKnownSecrets(input, []string{vaultSecret, "tiny"})
	got = stripCleanRoom(got)
	for _, forbidden := range []string{pemHeader, pemFooter, "n123", "r456", synTok, ghTok, skTok, "pass123", ipv4, ipv6, homePath, usersPath, vaultSecret} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("scrub leaked %q in %q", forbidden, got)
		}
	}
	if !strings.Contains(got, redactLiteral) || !strings.Contains(got, redactPathLiteral) || !strings.Contains(got, redactIPLiteral) {
		t.Fatalf("expected redaction placeholders in %q", got)
	}

	// Safe placeholder truncation never splits [REDACTED_SECRET].
	pref := strings.Repeat("a", 10) + redactLiteral + " tail"
	trunc := truncateRunesPlaceholderSafe(pref, 18)
	if !utf8.ValidString(trunc) || strings.Contains(trunc, "[REDACTED_SE") && !strings.Contains(trunc, redactLiteral) {
		t.Fatalf("truncation split placeholder: %q", trunc)
	}
	if trunc != strings.Repeat("a", 10) {
		t.Fatalf("expected clean cut before placeholder, got %q", trunc)
	}

	// Alert summary strips URLs, IPs, and residual auth markers.
	alert := safeAlertSummaryWithKnown("fail https://example.invalid/x "+ipv4, "fallback", []string{vaultSecret})
	if strings.Contains(alert, ipv4) || strings.Contains(alert, "https://") {
		t.Fatalf("unsafe alert summary: %q", alert)
	}
	if safeAlertSummaryWithKnown("Bearer "+vaultSecret, "fallback", nil) == "" {
		t.Fatal("expected non-empty alert summary")
	}
	if safeAlertSummaryWithKnown("   ", "fallback", nil) != "fallback" {
		t.Fatal("expected fallback for blank alert summary")
	}
}

func TestJailedSnapshotWriteReadDeleteAndSymlinkEscape(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	svc := newInternalSvc(t, dataDir)

	snap := SealedAuditSnapshot{
		SchemaVersion: "synapse.archive.audit-snapshot.v1",
		SnapshotID:    "snap-1",
		TenantID:      "tenant-a",
	}
	rel, err := svc.writeJailedSnapshotAndLatest("tenant-a", "snap-1", snap)
	if err != nil {
		t.Fatalf("writeJailedSnapshotAndLatest: %v", err)
	}
	if rel != "archive/tenant-a/snap-1.AuditSnapshot.json" {
		t.Fatalf("unexpected rel path: %q", rel)
	}

	// Check 0700 dir and 0600 file permissions.
	if st, err := os.Stat(filepath.Join(dataDir, "archive", "tenant-a")); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 tenant dir, got mode=%v err=%v", st.Mode().Perm(), err)
	}
	for _, fname := range []string{"snap-1.AuditSnapshot.json", "AuditSnapshot.json"} {
		if st, err := os.Stat(filepath.Join(dataDir, "archive", "tenant-a", fname)); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 on %s, got mode=%v err=%v", fname, st.Mode().Perm(), err)
		}
	}

	raw, err := svc.readArtifactByRelPath(rel)
	if err != nil || !strings.Contains(string(raw), `"snap-1"`) {
		t.Fatalf("readArtifactByRelPath: %q (%v)", string(raw), err)
	}

	// Reject traversal/invalid rel paths.
	for _, bad := range []string{
		"",
		"../outside.json",
		"/etc/passwd",
		"archive/../tenant-a/snap-1.AuditSnapshot.json",
		"archive/tenant-a/evil.json",
		"archive/tenant-a/sub/snap-1.AuditSnapshot.json",
		"other/tenant-a/snap-1.AuditSnapshot.json",
	} {
		if _, err := svc.readArtifactByRelPath(bad); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("readArtifactByRelPath(%q) expected ErrPathViolation, got %v", bad, err)
		}
		if err := svc.removeArtifactByRelPath(bad); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("removeArtifactByRelPath(%q) expected ErrPathViolation, got %v", bad, err)
		}
	}

	// Symlink escape on target file rejected for read, write, and delete.
	targetPath := filepath.Join(dataDir, "archive", "tenant-a", "sym-snap.AuditSnapshot.json")
	outsideFile := filepath.Join(outside, "target.json")
	if err := os.WriteFile(outsideFile, []byte(`{"evil":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, targetPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	symRel := "archive/tenant-a/sym-snap.AuditSnapshot.json"
	if _, err := svc.readArtifactByRelPath(symRel); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink read expected ErrPathViolation, got %v", err)
	}
	if _, err := svc.writeJailedSnapshotAndLatest("tenant-a", "sym-snap", snap); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink write expected ErrPathViolation, got %v", err)
	}
	if err := svc.removeArtifactByRelPath(symRel); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink delete expected ErrPathViolation, got %v", err)
	}

	// Symlink escape on tenant directory rejected.
	symTenantDir := filepath.Join(dataDir, "archive", "tenant-sym")
	if err := os.Symlink(outside, symTenantDir); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.writeJailedSnapshotAndLatest("tenant-sym", "snap-x", snap); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink tenant dir write expected ErrPathViolation, got %v", err)
	}
	if _, err := svc.readArtifactByRelPath("archive/tenant-sym/snap-x.AuditSnapshot.json"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink tenant dir read expected ErrPathViolation, got %v", err)
	}
	if err := svc.removeArtifactByRelPath("archive/tenant-sym/snap-x.AuditSnapshot.json"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("symlink tenant dir delete expected ErrPathViolation, got %v", err)
	}

	// Normal delete removes file cleanly.
	if err := svc.removeArtifactByRelPath(rel); err != nil {
		t.Fatalf("removeArtifactByRelPath: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dataDir, rel)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected snapshot file removed, err=%v", err)
	}
	// Deleting already-missing file is idempotent nil.
	if err := svc.removeArtifactByRelPath(rel); err != nil {
		t.Fatalf("idempotent removeArtifactByRelPath: %v", err)
	}
}

func TestScrubEdgeCasesAndJailErrors(t *testing.T) {
	// Repeated auth schemes, quoted tokens, unclosed quote, KV quoted/single-quoted, control chars.
	cases := []string{
		`basic Basic dXNlcjpwYXNz`,
		`Authorization: Bearer "quoted-secret-value"`,
		`Authorization: Token 'single-secret-value'`,
		`Authorization: Bearer "unclosed-secret`,
		`Digest plain-non-kv-token`,
		`password="doubleQuotedPassword"`,
		`secret='singleQuotedSecret'`,
		"line1\twith\x01ctrl\nline2",
		`prefix ` + redactLiteral + ` ok`,
	}
	for _, in := range cases {
		out := scrubWithKnownSecrets(in, nil)
		for _, leak := range []string{"dXNlcjpwYXNz", "quoted-secret-value", "single-secret-value", "unclosed-secret", "doubleQuotedPassword", "singleQuotedSecret"} {
			if strings.Contains(out, leak) {
				t.Fatalf("scrub leaked %q in %q", leak, out)
			}
		}
	}

	// scrubDetailValue covers string, []string, map[string]any, and scalar default.
	res := scrubDetailValue(map[string]any{
		"s":    "token=abcSecret123",
		"list": []string{"/" + "home" + "/u/f"},
		"num":  42,
	}, []string{"abcSecret123"}).(map[string]any)
	if strings.Contains(res["s"].(string), "abcSecret123") || !strings.Contains(res["list"].([]string)[0], redactPathLiteral) || res["num"].(int) != 42 {
		t.Fatalf("unexpected scrubDetailValue output: %#v", res)
	}

	// sanitizeSlug handles empty, double-dots, and overlong strings.
	if sanitizeSlug("!!!", 64) != "item" || strings.Contains(sanitizeSlug("a..b..c", 64), "..") || len(sanitizeSlug(strings.Repeat("x", 80), 20)) != 20 {
		t.Fatal("sanitizeSlug edge case failed")
	}

	// Jail rejects missing archive dir on read, oversized files, and non-regular file target.
	emptyDir := t.TempDir()
	svc := newInternalSvc(t, emptyDir)
	if _, err := svc.readArtifactByRelPath("archive/default/snap-1.AuditSnapshot.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing archive dir, got %v", err)
	}
	if err := svc.removeArtifactByRelPath("archive/default/snap-1.AuditSnapshot.json"); err != nil {
		t.Fatalf("expected nil removing from missing dir, got %v", err)
	}
	bigTenant := filepath.Join(emptyDir, "archive", "default")
	if err := os.MkdirAll(bigTenant, 0o700); err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(bigTenant, "big-snap.AuditSnapshot.json")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxSnapshotFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := svc.readArtifactByRelPath("archive/default/big-snap.AuditSnapshot.json"); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("expected ErrValidationFailed for oversized snapshot, got %v", err)
	}
	if _, err := svc.readArtifactByRelPath("archive/default/missing.AuditSnapshot.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing file, got %v", err)
	}
	// Directory in place of snapshot file -> ErrPathViolation.
	dirAsFile := filepath.Join(bigTenant, "dir-snap.AuditSnapshot.json")
	if err := os.Mkdir(dirAsFile, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.readArtifactByRelPath("archive/default/dir-snap.AuditSnapshot.json"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for dir target, got %v", err)
	}
	if err := svc.removeArtifactByRelPath("archive/default/dir-snap.AuditSnapshot.json"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation deleting dir target, got %v", err)
	}
	// Invalid slugs rejected by writeJailedSnapshotAndLatest.
	if _, err := svc.writeJailedSnapshotAndLatest("../bad", "s1", SealedAuditSnapshot{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for bad tenant slug, got %v", err)
	}
	if _, err := svc.writeJailedSnapshotAndLatest("default", "../bad", SealedAuditSnapshot{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for bad snap slug, got %v", err)
	}
	// Unbracketed IPv6, CIDR, zone ID, escaped Digest quotes, and trailing semicolon.
	v6 := "2001:db8::1"
	cidr := "192.0.2.0/24"
	if out := stripCleanRoom("peer=" + v6 + " net=" + cidr + " tok=abc:def:ghi"); strings.Contains(out, v6) || strings.Contains(out, cidr) {
		t.Fatalf("stripCleanRoom leaked IP: %q", out)
	}
	dig := `Digest username="a\"b", nonce="xyz"; Bearer secret999`
	if out := scrubWithKnownSecrets(dig, nil); strings.Contains(out, "xyz") || strings.Contains(out, "secret999") {
		t.Fatalf("Digest scrub leaked: %q", out)
	}
	// Empty Bearer token and KV without match.
	if out := scrubWithKnownSecrets("Bearer ", nil); out == "" {
		t.Fatal("expected non-empty output")
	}
	// Regular file in place of dataDir and symlink in place of AuditSnapshot.json.
	fileDataDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileDataDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badSvc := newInternalSvc(t, fileDataDir)
	if _, err := badSvc.writeJailedSnapshotAndLatest("default", "s1", SealedAuditSnapshot{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for file dataDir, got %v", err)
	}
	if _, err := badSvc.readArtifactByRelPath("archive/default/s1.AuditSnapshot.json"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation reading file dataDir, got %v", err)
	}
	latestSymDir := t.TempDir()
	symSvc := newInternalSvc(t, latestSymDir)
	tDir := filepath.Join(latestSymDir, "archive", "default")
	if err := os.MkdirAll(tDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(tDir, "AuditSnapshot.json")); err == nil {
		if _, err := symSvc.writeJailedSnapshotAndLatest("default", "clean-up", SealedAuditSnapshot{SnapshotID: "clean-up"}); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation for symlink AuditSnapshot.json, got %v", err)
		}
		if _, err := os.Lstat(filepath.Join(tDir, "clean-up.AuditSnapshot.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expected snap file cleaned up when latest symlink rejected")
		}
	}
	if err := os.Remove(filepath.Join(tDir, "AuditSnapshot.json")); err == nil {
		_ = os.RemoveAll(filepath.Join(latestSymDir, "archive"))
	}
}
