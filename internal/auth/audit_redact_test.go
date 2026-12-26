package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	modarchive "github.com/SolidStateNetwork/Synapse/modules/archive"
)

var ipTagPattern = regexp.MustCompile(`^ip-[0-9a-f]{32}$`)

func TestCanonicalizeClientIPAndRedactAuditIP(t *testing.T) {
	ipV4 := strings.Join([]string{"198", "51", "100", "44"}, ".")
	ipV6 := strings.Join([]string{"2001", "db8", "", "44"}, ":")
	ipV6Mapped := "::ffff:" + ipV4

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"whitespace", "   \t ", ""},
		{"ipv4", ipV4, ipV4},
		{"ipv4 with port", ipV4 + ":51234", ipV4},
		{"ipv4 mapped ipv6", ipV6Mapped, ipV4},
		{"ipv6", ipV6, ipV6},
		{"ipv6 bracketed", "[" + ipV6 + "]", ipV6},
		{"ipv6 bracketed with port", "[" + ipV6 + "]:8443", ipV6},
		{"ipv6 zoned", "fe80::1%eth0", "fe80::1"},
		{"non-ip string", "forwarded-proxy", "forwarded-proxy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canonicalizeClientIP(tc.raw); got != tc.want {
				t.Fatalf("canonicalizeClientIP(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	svc1, _, _, _, _ := newTestAuthHarness(t, nil)
	svc2, _, _, _, _ := newTestAuthHarness(t, nil)

	if got := svc1.redactAuditIP("   "); got != "none" {
		t.Fatalf("blank redactAuditIP = %q, want none", got)
	}
	tagV4 := svc1.redactAuditIP(ipV4)
	tagV4Port := svc1.redactAuditIP(ipV4 + ":443")
	tagMapped := svc1.redactAuditIP(ipV6Mapped)
	if !ipTagPattern.MatchString(tagV4) {
		t.Fatalf("tag %q does not match %s", tagV4, ipTagPattern.String())
	}
	if tagV4 != tagV4Port || tagV4 != tagMapped {
		t.Fatalf("canonical variants diverged: %q vs %q vs %q", tagV4, tagV4Port, tagMapped)
	}
	if strings.Contains(tagV4, ipV4) || strings.Contains(tagV4, ".") || strings.Contains(tagV4, ":") {
		t.Fatalf("redacted tag leaked raw IP syntax: %q", tagV4)
	}

	tagV6 := svc1.redactAuditIP(ipV6)
	tagV6Bracket := svc1.redactAuditIP("[" + ipV6 + "]:8090")
	if !ipTagPattern.MatchString(tagV6) || tagV6 != tagV6Bracket {
		t.Fatalf("IPv6 variants mismatch: %q vs %q", tagV6, tagV6Bracket)
	}
	if tagV4 == tagV6 {
		t.Fatalf("distinct IPs collided on tag %q", tagV4)
	}

	// Distinct Vault master keys must produce distinct keyed tags (non-invertible across instances).
	if other := svc2.redactAuditIP(ipV4); other == tagV4 {
		t.Fatalf("expected distinct Vault-keyed tags across harnesses, both got %q", tagV4)
	}

	// Nil-service / missing-vault fails closed to the explicit ip-unavailable sentinel (F-2).
	var nilSvc *Service
	if nilTag := nilSvc.redactAuditIP(ipV4); nilTag != auditIPUnavailableTag {
		t.Fatalf("nil-service redactAuditIP = %q, want %q", nilTag, auditIPUnavailableTag)
	}
	// Malformed or secret-bearing rawIP values are hashed safely and never echoed.
	for _, raw := range []string{
		ipV4 + ", " + ipV6,
		strings.Join([]string{"", "home", "alice", "secret.key"}, "/"),
		"password=" + strings.Join([]string{"fake", "pw", "123"}, "_"),
		"Bearer " + strings.Join([]string{"fake", "bearer", "tok"}, "_"),
	} {
		tag := svc1.redactAuditIP(raw)
		if !ipTagPattern.MatchString(tag) {
			t.Fatalf("malformed rawIP produced invalid tag %q", tag)
		}
	}
}

func TestAuditUserTarget(t *testing.T) {
	ipV4 := strings.Join([]string{"198", "51", "100", "99"}, ".")
	synTok := strings.Join([]string{"syn", "mcp", "secret12345"}, "_")
	ghTok := strings.Join([]string{"ghp", "abcdef123456"}, "_")
	glTok := strings.Join([]string{"glpat", "abcdef123456"}, "-")
	xoxTok := strings.Join([]string{"xoxb", "1234567890"}, "-")
	skTok := strings.Join([]string{"sk", "proj-abcdef123"}, "-")
	awsAkia := strings.Join([]string{"AKIA", "1234567890ABCDEF"}, "")
	awsAsia := strings.Join([]string{"ASIA", "1234567890ABCDEF"}, "")
	aizaTok := strings.Join([]string{"AIza", "12345678901234567890"}, "")
	jwtTok := strings.Join([]string{"eyJaaaaaaaa", "eyJbbbbbbbb", "cccccccc"}, ".")

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"normal admin", "admin", "users/admin"},
		{"operator dotted", "ops.reader_1", "users/ops.reader_1"},
		{"empty", "", "users/redacted"},
		{"too short", "ab", "users/redacted"},
		{"path traversal", "../etc/passwd", "users/redacted"},
		{"raw ipv4", ipV4, "users/redacted"},
		{"embedded ipv4", "user-" + ipV4, "users/redacted"},
		{"syn prefix", synTok, "users/redacted"},
		{"embedded syn token", "u-" + synTok, "users/redacted"},
		{"embedded github token", "a." + ghTok, "users/redacted"},
		{"github prefix", ghTok, "users/redacted"},
		{"gitlab token", "u-" + glTok, "users/redacted"},
		{"slack token", "u-" + xoxTok, "users/redacted"},
		{"sk prefix", skTok, "users/redacted"},
		{"embedded sk token", "u-" + skTok, "users/redacted"},
		{"aws akia", "u-" + awsAkia, "users/redacted"},
		{"aws asia", "u-" + awsAsia, "users/redacted"},
		{"google api key", "u-" + aizaTok, "users/redacted"},
		{"jwt token", "u-" + jwtTok, "users/redacted"},
		{"uppercase syn prefix", strings.ToUpper(synTok), "users/redacted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := auditUserTarget(tc.raw); got != tc.want {
				t.Fatalf("auditUserTarget(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

type authInProcArchiveCaller struct {
	token   string
	handler http.Handler
}

func (c *authInProcArchiveCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (c *authInProcArchiveCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://archive.local"+path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return errors.New(strings.TrimSpace(rec.Body.String()))
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

func TestAuthAuditIPRedactionPreservesSessionsLimiterAndSealsArchive(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	svc, st, v, aud, dataDir := newTestAuthHarness(t, func() time.Time { return now })

	ipSetup := strings.Join([]string{"192", "0", "2", "10"}, ".")
	ipRL := strings.Join([]string{"203", "0", "113", "55"}, ".")

	setupTok, _, err := svc.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Invalid setup token, valid setup, and replay.
	_, _ = svc.SetupInitialAdmin(ctx, SetupRequest{SetupToken: "bad-tok", AdminPassword: "StrongAdminPassword!2026", IPAddress: ipSetup})
	res, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:    setupTok,
		AdminPassword: "StrongAdminPassword!2026",
		IPAddress:     ipSetup,
		UserAgent:     "SynapseUnit/1.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.SetupInitialAdmin(ctx, SetupRequest{SetupToken: setupTok, AdminPassword: "StrongAdminPassword!2026", IPAddress: ipSetup})

	// Session table must still preserve the original IPAddress.
	sess, err := svc.AuthenticateSession(ctx, res.RawSessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Session.IPAddress != ipSetup {
		t.Fatalf("session IPAddress = %q, want %q", sess.Session.IPAddress, ipSetup)
	}

	// Rate limiter must still throttle by raw IPAddress.
	for i := 0; i < 3; i++ {
		_, _ = svc.Login(ctx, LoginRequest{Username: "missing-user", Password: "WrongPassword!2026", IPAddress: ipRL})
	}
	if _, err := svc.Login(ctx, LoginRequest{Username: "admin", Password: "StrongAdminPassword!2026", IPAddress: ipRL}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited for %s, got %v", ipRL, err)
	}

	// Seal directly via archivesvc + real modules/archive engine from seq=1.
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	const modTok = "auth-archive-test-token"
	eng, err := modarchive.New(modarchive.Config{Version: modarchive.ModuleVersion, ModuleToken: modTok, Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	archSvc, err := archivesvc.New(archivesvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: &authInProcArchiveCaller{token: modTok, handler: eng.Handler()},
		Secrets:      v,
		Subkeys:      v,
		DataDir:      dataDir,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := archSvc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		Actor:      "user:admin",
		SnapshotID: "snap-unit-seq1",
		ProjectID:  "proj-unit",
		FromSeq:    1,
	})
	if err != nil {
		t.Fatalf("SealAuditSnapshot from seq=1 failed: %v", err)
	}
	if rec.FirstSeq != 1 || rec.EntryCount < 6 {
		t.Fatalf("unexpected sealed snapshot record: %+v", rec)
	}
	if _, err := archSvc.VerifyAuditSnapshot(ctx, archivesvc.VerifySnapshotInput{Actor: "user:admin", SnapshotID: rec.ID}); err != nil {
		t.Fatalf("VerifyAuditSnapshot failed: %v", err)
	}
}
