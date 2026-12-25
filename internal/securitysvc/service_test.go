package securitysvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/security"
)

type fakeModuleCaller struct {
	mu      sync.Mutex
	server  *httptest.Server
	token   string
	status  string
	circuit string
	getErr  error
	callErr error
	handler func(path string, req, resp any) error
	calls   []string
	client  *http.Client
}

func newRealSecurityCaller(t *testing.T, eng *security.Engine, token string) *fakeModuleCaller {
	t.Helper()
	srv := httptest.NewServer(eng.Handler())
	t.Cleanup(srv.Close)
	return &fakeModuleCaller{
		server:  srv,
		token:   token,
		status:  "healthy",
		circuit: "closed",
		client:  srv.Client(),
	}
}

func (f *fakeModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return store.ModuleStateRecord{}, f.getErr
	}
	return store.ModuleStateRecord{Name: name, Status: f.status, CircuitState: f.circuit}, nil
}

func (f *fakeModuleCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, req, resp any, timeout time.Duration) error {
	f.mu.Lock()
	f.calls = append(f.calls, method+" "+path)
	errOverride := f.callErr
	custom := f.handler
	srv := f.server
	tok := f.token
	cli := f.client
	f.mu.Unlock()
	if errOverride != nil {
		return errOverride
	}
	if custom != nil {
		return custom(path, req, resp)
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if req != nil {
		raw, err := json.Marshal(req)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	hreq, err := http.NewRequestWithContext(cctx, method, srv.URL+path, body)
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if tok != "" {
		hreq.Header.Set(modulecontract.ModuleTokenHeader, tok)
	}
	hresp, err := cli.Do(hreq)
	if err != nil {
		return err
	}
	defer hresp.Body.Close()
	if hresp.StatusCode < 200 || hresp.StatusCode >= 300 {
		b, _ := io.ReadAll(hresp.Body)
		return fmt.Errorf("status %d: %s", hresp.StatusCode, string(b))
	}
	if resp != nil {
		return json.NewDecoder(hresp.Body).Decode(resp)
	}
	return nil
}

type fakeCheckpoints struct {
	mu    sync.Mutex
	retID string
	err   error
	calls int
}

func (c *fakeCheckpoints) CreatePreFlightCheckpoint(_ context.Context, _, _, _, _ string, _ []string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return "", c.err
	}
	return c.retID, nil
}

type fakeApplier struct {
	mu        sync.Mutex
	available bool
	applyErr  error
	removeErr error
	applied   []string
	removed   []string
}

func (a *fakeApplier) ApplierAvailable(_ context.Context, _ string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.available
}

func (a *fakeApplier) ApplyBlocklistEntry(_ context.Context, _ string, e NormalizedBlocklistEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.applyErr != nil {
		return a.applyErr
	}
	a.applied = append(a.applied, e.EntryID)
	return nil
}

func (a *fakeApplier) RemoveBlocklistEntry(_ context.Context, _ string, e NormalizedBlocklistEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.removeErr != nil {
		return a.removeErr
	}
	a.removed = append(a.removed, e.EntryID)
	return nil
}

type testEnv struct {
	st          *store.Store
	aud         *audit.Logger
	outbox      *events.Outbox
	vlt         *vault.Vault
	caller      *fakeModuleCaller
	checkpoints *fakeCheckpoints
	applier     *fakeApplier
	svc         *Service
	now         time.Time
}

func newTestEnv(t *testing.T, allowLoopback bool) *testEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("new audit: %v", err)
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("new outbox: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	vlt, err := vault.New(hex.EncodeToString(key), st)
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}
	const modTok = "mod_tok_security_unit_test_001"
	eng, err := security.New(security.Config{
		ModuleToken: modTok,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new security engine: %v", err)
	}
	caller := newRealSecurityCaller(t, eng, modTok)
	chks := &fakeCheckpoints{retID: "chk-sec-001"}
	applier := &fakeApplier{available: true}

	svc, err := New(Config{
		Store:                 st,
		Audit:                 aud,
		Outbox:                ob,
		ModuleCaller:          caller,
		Secrets:               vlt,
		Checkpoints:           chks,
		Applier:               applier,
		AllowLoopbackLAPIHTTP: allowLoopback,
		Now:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("new securitysvc: %v", err)
	}
	return &testEnv{
		st: st, aud: aud, outbox: ob, vlt: vlt, caller: caller,
		checkpoints: chks, applier: applier, svc: svc, now: now,
	}
}

func TestNewTypedNilAndAvailabilityAndStatus(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)

	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for missing required deps")
	}
	var nilAud *audit.Logger
	if _, err := New(Config{Store: env.st, Audit: nilAud, Outbox: env.outbox}); err == nil {
		t.Fatal("expected error for typed-nil audit")
	}
	var nilCaller *fakeModuleCaller
	var nilVault *vault.Vault
	var nilChks *fakeCheckpoints
	var nilApp *fakeApplier
	minimal, err := New(Config{
		Store: env.st, Audit: env.aud, Outbox: env.outbox,
		ModuleCaller: nilCaller, Secrets: nilVault, Checkpoints: nilChks, Applier: nilApp,
	})
	if err != nil {
		t.Fatalf("minimal service: %v", err)
	}
	if minimal.ModuleAvailable(ctx) || minimal.ApplierAvailable(ctx, "node-a") {
		t.Fatal("expected typed-nil caller and applier treated as unavailable")
	}
	if _, err := minimal.requireCheckpoint(ctx, "p", "n", "t", "s", nil); err != ErrCheckpointUnavailable {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}

	// ModuleAvailable matrix.
	for _, tc := range []struct {
		status  string
		circuit string
		err     error
		want    bool
	}{
		{"healthy", "closed", nil, true},
		{"degraded", "half_open", nil, true},
		{"healthy", "open", nil, false},
		{"unhealthy", "closed", nil, false},
		{"healthy", "closed", fmt.Errorf("down"), false},
	} {
		env.caller.mu.Lock()
		env.caller.status, env.caller.circuit, env.caller.getErr = tc.status, tc.circuit, tc.err
		env.caller.mu.Unlock()
		if got := env.svc.ModuleAvailable(ctx); got != tc.want {
			t.Fatalf("ModuleAvailable(%+v) = %v, want %v", tc, got, tc.want)
		}
	}
	env.caller.mu.Lock()
	env.caller.status, env.caller.circuit, env.caller.getErr = "healthy", "closed", nil
	env.caller.mu.Unlock()

	ov, err := env.svc.Status(ctx, "node-a")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !ov.ModuleAvailable || !ov.ApplierAvailable || ov.LAPITargetCount != 0 || ov.OpenFindingCount != 0 {
		t.Fatalf("unexpected status overview: %+v", ov)
	}
}

func TestScrubSecretsAndSafeAlertSummary(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)
	if err := env.vlt.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "DB_PASS", []byte("SuperCustomVaultValue1234")); err != nil {
		t.Fatal(err)
	}
	if err := env.vlt.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "DB_PASS_LONG", []byte("SuperCustomVaultValue123456789")); err != nil {
		t.Fatal(err)
	}

	samples := []string{
		`json {"api_key":"my-json-secret-999","password":"pw-value-123"}`,
		`auth Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9`,
		`hdr Basic dXNlcjpwYXNz`,
		`hdr Token tok_scheme_val_9988`,
		`hdr Digest dig_scheme_val_7766`,
		`hdr ApiKey key_scheme_val_5544`,
		`syn syn_mcp_abcdefgh123456`,
		`gh ` + "ghp_" + `ABCDEFGHIJKLMNOPQRSTUVWXYZ012345`,
		`gl glpat-abcdef0123456789`,
		`slack xoxb-1234567890-abcdef`,
		`sk sk-proj-0123456789abcdef`,
		`aws AKIA0123456789ABCDEF`,
		`gcp AIzaSyA0123456789abcdefghijkl`,
		`url https://admin:topsecret@example.test/api`,
		`vault SuperCustomVaultValue123456789 and SuperCustomVaultValue1234`,
		"pem -----BEGIN RSA PRIVATE " + "KEY-----\nMIIE\n-----END RSA PRIVATE " + "KEY-----",
	}
	forbidden := []string{
		"my-json-secret-999", "pw-value-123", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"dXNlcjpwYXNz", "tok_scheme_val_9988", "dig_scheme_val_7766", "key_scheme_val_5544",
		"syn_mcp_abcdefgh123456", "ghp_" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ012345",
		"glpat-abcdef0123456789", "xoxb-1234567890-abcdef", "sk-proj-0123456789abcdef",
		"AKIA0123456789ABCDEF", "AIzaSyA0123456789abcdefghijkl", "topsecret",
		"SuperCustomVaultValue1234", "MIIE",
	}
	for _, s := range samples {
		out := env.svc.scrubSecrets(ctx, "proj-1", s)
		for _, f := range forbidden {
			if strings.Contains(out, f) {
				t.Fatalf("leaked %q in scrubbed %q", f, out)
			}
		}
	}

	// safeAlertSummary strips IPs/URLs, preserves timestamp, caps at 160 runes, blocks markers.
	sum := env.svc.safeAlertSummary(ctx, "proj-1", "alert at 12:34:56 from 198.51.100.10 and [2001:db8::1] and 2001:db8::2 via https://lapi.example.test/v1", "fallback")
	if !strings.Contains(sum, "12:34:56") {
		t.Fatalf("expected timestamp preserved: %q", sum)
	}
	for _, bad := range []string{"198.51.100.10", "2001:db8::1", "2001:db8::2", "://"} {
		if strings.Contains(sum, bad) {
			t.Fatalf("expected %q stripped from summary: %q", bad, sum)
		}
	}
	longSum := env.svc.safeAlertSummary(ctx, "", strings.Repeat("a", 250), "fb")
	if len([]rune(longSum)) != 160 {
		t.Fatalf("expected summary truncated to 160 runes, got %d", len([]rune(longSum)))
	}
	if fb := env.svc.safeAlertSummary(ctx, "", "-----BEGIN PRIVATE "+"KEY", "safe-fb"); fb != "safe-fb" {
		t.Fatalf("expected marker fallback, got %q", fb)
	}
	if env.svc.scrubSecrets(ctx, "", "") != "" {
		t.Fatal("expected empty string scrubbed to empty")
	}
	if _, err := validateSlug("bad..slug"); err != ErrInvalidInput {
		t.Fatalf("expected .. rejected, got %v", err)
	}
	if got := sanitizeSlug("$$$", 8); got != "item" {
		t.Fatalf("expected sanitizeSlug fallback 'item', got %q", got)
	}
	if _, err := validateActor("bad\x00actor"); err != ErrInvalidInput {
		t.Fatalf("expected control char actor rejected, got %v", err)
	}
	if _, err := validateActor(strings.Repeat("a", 130)); err != ErrInvalidInput {
		t.Fatalf("expected long actor rejected, got %v", err)
	}
	if _, _, err := validateApprovalAndNode(strings.Repeat("x", 130), "node-a"); err != ErrInvalidInput {
		t.Fatalf("expected long approval rejected, got %v", err)
	}
	if _, _, err := validateApprovalAndNode("apr-1", "bad node"); err != ErrInvalidInput {
		t.Fatalf("expected invalid node rejected, got %v", err)
	}
	if got := shaPrefix("abc"); got != "abc" {
		t.Fatalf("expected short shaPrefix 'abc', got %q", got)
	}
	if got := validationErr(nil); got != ErrValidationFailed {
		t.Fatalf("expected ErrValidationFailed for empty violations, got %v", got)
	}
	if got := alertSeverityForFinding("low"); got != "info" {
		t.Fatalf("expected info for low severity, got %q", got)
	}
	if got := stripControlChars("a\tb\nc\rd\x00e"); got != "a b c de" {
		t.Fatalf("unexpected stripControlChars: %q", got)
	}
	if got := env.svc.safeAlertSummary(ctx, "", "", "empty-fb"); got != "empty-fb" {
		t.Fatalf("expected empty summary fallback, got %q", got)
	}
	if isNilInterface(42) {
		t.Fatal("expected value type not nil interface")
	}
	if got := truncateRunes("abc", 0); got != "" {
		t.Fatalf("expected empty truncate for max 0, got %q", got)
	}
	if _, err := env.svc.EvaluateIntrusion(ctx, IntrusionEvalInput{Actor: "bad\x00"}); err != ErrInvalidInput {
		t.Fatalf("expected invalid actor err, got %v", err)
	}
	if _, err := env.svc.EvaluateIntrusion(ctx, IntrusionEvalInput{NodeID: "bad node"}); err != ErrInvalidInput {
		t.Fatalf("expected invalid node err, got %v", err)
	}
	if _, err := env.svc.EvaluateIntrusion(ctx, IntrusionEvalInput{ProjectID: "bad project"}); err != ErrInvalidInput {
		t.Fatalf("expected invalid project err, got %v", err)
	}
	if err := env.svc.PublishNodeAnomaly(ctx, TopicCoreNodeAnomaly, "bad proj", "node-a", "c", "low", "m"); err != ErrInvalidInput {
		t.Fatalf("expected invalid project on PublishNodeAnomaly, got %v", err)
	}
	if err := env.svc.PublishNodeAnomaly(ctx, TopicCoreNodeAnomaly, "proj-1", "bad node", "c", "low", "m"); err != ErrInvalidInput {
		t.Fatalf("expected invalid node on PublishNodeAnomaly, got %v", err)
	}
	env.caller.status = "unhealthy"
	if _, err := env.svc.EvaluateIntrusion(ctx, IntrusionEvalInput{NodeID: "node-a"}); err != ErrModuleUnavailable {
		t.Fatalf("expected ErrModuleUnavailable on EvaluateIntrusion, got %v", err)
	}
	env.caller.status = "healthy"
	if _, err := env.svc.GetFinding(ctx, "bad id"); err != ErrInvalidInput {
		t.Fatalf("expected ErrInvalidInput on GetFinding, got %v", err)
	}
	if err := env.svc.ResolveFinding(ctx, "bad id", "alice"); err != ErrInvalidInput {
		t.Fatalf("expected ErrInvalidInput on ResolveFinding, got %v", err)
	}
	if err := env.svc.ResolveFinding(ctx, "missing-finding", "alice"); err == nil {
		t.Fatal("expected not found on ResolveFinding")
	}
}

func TestDeleteFindingAndDeleteScore(t *testing.T) {
	env := newTestEnv(t, true)
	ctx := context.Background()

	if err := env.svc.DeleteFinding(ctx, "bad id", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteFinding bad id = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteFinding(ctx, "f-1", "bad\x00actor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteFinding bad actor = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteFinding(ctx, "missing-finding", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteFinding missing = %v, want ErrNotFound", err)
	}
	if _, err := env.st.CommitSecurityFindingsTx(ctx, []store.SecurityFindingRecord{{
		ID: "f-del-1", TenantID: "default", ProjectID: "proj-1", NodeID: "node-a",
		Category: "intrusion", Code: "burst", Severity: "high", Status: "open",
		Summary: "burst", EventCount: 2, Source: "manual", FirstSeenAt: env.now.Format(time.RFC3339), LastSeenAt: env.now.Format(time.RFC3339),
	}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeleteFinding(ctx, "f-del-1", "alice"); err != nil {
		t.Fatalf("DeleteFinding happy path = %v", err)
	}
	if _, err := env.svc.GetFinding(ctx, "f-del-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetFinding after delete = %v, want ErrNotFound", err)
	}

	if err := env.svc.DeleteScore(ctx, "bad id", "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteScore bad id = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteScore(ctx, "s-1", "bad\x00actor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteScore bad actor = %v, want ErrInvalidInput", err)
	}
	if err := env.svc.DeleteScore(ctx, "missing-score", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteScore missing = %v, want ErrNotFound", err)
	}
	if _, err := env.st.CommitSecurityScoreTx(ctx, store.SecurityAuditScoreRecord{
		ID: "score-del-1", TenantID: "default", ProjectID: "proj-1", NodeID: "node-a",
		Score: 95, Grade: "A", AntiLockoutActive: true, PenaltiesJSON: "{}", EvaluatedAt: env.now.Format(time.RFC3339),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeleteScore(ctx, "score-del-1", "alice"); err != nil {
		t.Fatalf("DeleteScore happy path = %v", err)
	}
	if _, err := env.svc.GetScore(ctx, "score-del-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetScore after delete = %v, want ErrNotFound", err)
	}
}
