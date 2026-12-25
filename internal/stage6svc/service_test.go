package stage6svc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeSecrets struct {
	mu      sync.Mutex
	data    map[string][]byte
	getErr  error
	setErr  error
	delErr  error
	listErr error
}

func newFakeSecrets() *fakeSecrets {
	return &fakeSecrets{data: make(map[string][]byte)}
}

func (f *fakeSecrets) key(scope, k string) string { return scope + "\x00" + k }

func (f *fakeSecrets) ListKeys(_ context.Context, scope string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	prefix := scope + "\x00"
	out := make([]string, 0)
	for k := range f.data {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out, nil
}

func (f *fakeSecrets) Get(_ context.Context, _, scope, k string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	v, ok := f.data[f.key(scope, k)]
	if !ok {
		return nil, ErrNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (f *fakeSecrets) Set(_ context.Context, _, scope, k string, plaintext []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	cp := make([]byte, len(plaintext))
	copy(cp, plaintext)
	f.data[f.key(scope, k)] = cp
	return nil
}

func (f *fakeSecrets) Delete(_ context.Context, scope, k string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.data, f.key(scope, k))
	return nil
}

type fakeCheckpoints struct {
	err    error
	nextID string
	calls  int
}

func (f *fakeCheckpoints) CreatePreFlightCheckpoint(_ context.Context, _, _, _, _ string, _ []string) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if f.nextID == "" {
		return "chk-test-001", nil
	}
	return f.nextID, nil
}

type fakeApplier struct {
	applyBPErr    error
	undeployBPErr error
	applyUpdErr   error
	bpApplied     int
	bpUndeployed  int
	updApplied    int
}

func (f *fakeApplier) ApplyBlueprint(_ context.Context, _ BlueprintApplySpec) error {
	f.bpApplied++
	return f.applyBPErr
}

func (f *fakeApplier) UndeployBlueprint(_ context.Context, _ BlueprintApplySpec) error {
	f.bpUndeployed++
	return f.undeployBPErr
}

func (f *fakeApplier) ApplyUpdate(_ context.Context, _ UpdateApplySpec) error {
	f.updApplied++
	return f.applyUpdErr
}

type fakeVerifier struct {
	alg string
	err error
}

func (f *fakeVerifier) VerifyDetached(_, _ []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if f.alg == "" {
		return "Ed", nil
	}
	return f.alg, nil
}

type fakeApprovals struct {
	err   error
	calls int
}

func (f *fakeApprovals) VerifyApproval(_ context.Context, _ ApprovalCheck) error {
	f.calls++
	return f.err
}

type testHarness struct {
	st          *store.Store
	aud         *audit.Logger
	outbox      *events.Outbox
	secrets     *fakeSecrets
	checkpoints *fakeCheckpoints
	applier     *fakeApplier
	verifier    *fakeVerifier
	approvals   *fakeApprovals
	dataDir     string
	now         time.Time
	svc         *Service
}

func newHarness(t *testing.T) *testHarness {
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
	outbox, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	h := &testHarness{
		st:          st,
		aud:         aud,
		outbox:      outbox,
		secrets:     newFakeSecrets(),
		checkpoints: &fakeCheckpoints{},
		applier:     &fakeApplier{},
		verifier:    &fakeVerifier{alg: "Ed"},
		approvals:   &fakeApprovals{},
		dataDir:     dataDir,
		now:         time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
	}
	svc, err := New(Config{
		Store:       st,
		Audit:       aud,
		Outbox:      outbox,
		Secrets:     h.secrets,
		Checkpoints: h.checkpoints,
		Applier:     h.applier,
		Verifier:    h.verifier,
		Approvals:   h.approvals,
		DataDir:     dataDir,
		Now:         func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.svc = svc
	return h
}

func TestNewValidationAndTypedNilGuards(t *testing.T) {
	h := newHarness(t)
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for missing required deps")
	}
	var nilSecrets *fakeSecrets
	var nilChk *fakeCheckpoints
	var nilApp *fakeApplier
	var nilVer *fakeVerifier
	var nilAppr *fakeApprovals
	svc, err := New(Config{
		Store:       h.st,
		Audit:       h.aud,
		Outbox:      h.outbox,
		Secrets:     nilSecrets,
		Checkpoints: nilChk,
		Applier:     nilApp,
		Verifier:    nilVer,
		Approvals:   nilAppr,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	st, err := svc.Status(context.Background(), "", "")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.ApplierAvailable || st.VaultAvailable || st.CheckpointAvailable || st.VerifierAvailable || st.ApprovalVerifierAvailable {
		t.Fatalf("expected all optional capabilities false for typed nils: %+v", st)
	}
	if _, err := svc.Status(context.Background(), "../bad", "n1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad projectID, got %v", err)
	}
	if _, err := svc.Status(context.Background(), "proj-1", "bad/node"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad nodeID, got %v", err)
	}
	if isNilInterface("not-nil") {
		t.Fatal("expected string not nil")
	}
	// H-02: nil ApprovalVerifier must fail closed with ErrApprovalRequired.
	if err := svc.verifyTier3Approval(context.Background(), "p1", "act", "t1", "sha", "appr-valid"); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired when approvals verifier is nil, got %v", err)
	}
}

func TestScrubTwoLayerAndAlertSummary(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	projSecret := "customProjectSecretValue99"
	hookSecret := "customWebhookSecretValue88"
	if err := h.secrets.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "k1", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	if err := h.secrets.Set(ctx, VaultPurposePlaybookWebhooks, VaultScopeStage6, "webhook:pb1", []byte(hookSecret)); err != nil {
		t.Fatal(err)
	}
	dynSyn := "syn_" + "bp_" + strings.Repeat("a", 24)
	dynGH := "gh" + "p_" + strings.Repeat("b", 20)
	dynSK := "sk-" + strings.Repeat("c", 20)
	dynAWS := "AKIA" + strings.Repeat("D", 16)
	pemText := "-----BEGIN " + "PRIVATE KEY-----\nabc\n-----END " + "PRIVATE KEY-----"
	input := strings.Join([]string{
		"proj=" + projSecret,
		"hook=" + hookSecret,
		dynSyn, dynGH, dynSK, dynAWS,
		"Authorization: Bearer " + strings.Repeat("z", 12),
		"https://admin:pass123@example.test/path",
		"password=\"hunter2\"",
		"token='abc12345'",
		"api_key=xyz98765",
		pemText,
	}, " ")
	scrubbed := h.svc.scrubSecrets(ctx, "proj-1", input)
	for _, needle := range []string{projSecret, hookSecret, dynSyn, dynGH, dynSK, dynAWS, "pass123", "hunter2", "abc12345", "xyz98765", "BEGIN " + "PRIVATE KEY"} {
		if strings.Contains(scrubbed, needle) {
			t.Fatalf("scrub leaked %q in %q", needle, scrubbed)
		}
	}
	if got := h.svc.scrubSecrets(ctx, "proj-1", ""); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}

	// safeAlertSummary strips URLs, IPv4, IPv6, secrets, and caps at 160 runes.
	msg := "error from https://example.test/x at 192.0.2.10 and [2001:db8::1] and 2001:db8::2 " + strings.Repeat("w", 200)
	sum := safeAlertSummary(msg, 0)
	if len([]rune(sum)) > maxAlertSummaryRunes {
		t.Fatalf("summary exceeded max runes: %d", len([]rune(sum)))
	}
	for _, bad := range []string{"https://", "192.0.2.10", "2001:db8::1", "2001:db8::2"} {
		if strings.Contains(sum, bad) {
			t.Fatalf("safeAlertSummary leaked %q in %q", bad, sum)
		}
	}
	// L-06: secret straddling rune 160 must be scrubbed BEFORE truncation.
	straddle := "straddleSecretTokenValueXYZ"
	longMsg := strings.Repeat("x", 150) + " " + straddle + " tail"
	straddleOut := safeAlertSummaryWithSecrets(longMsg, []string{straddle}, 160)
	if strings.Contains(straddleOut, "straddle") {
		t.Fatalf("secret prefix leaked across truncation boundary: %q", straddleOut)
	}
}

func TestCleanRoomGuardAllowedAndRejected(t *testing.T) {
	allowed := []string{
		"bind 127.0.0.1:4060",
		"listen 0.0.0.0:4060",
		"loopback ::1 and localhost",
		"doc 192.0.2.10 198.51.100.20 203.0.113.30",
		"ipv6 doc 2001:db8::1 and [2001:db8::42]/64",
		"version v2.5.1",
	}
	for _, s := range allowed {
		if err := checkCleanRoomContent(s); err != nil {
			t.Errorf("expected allowed %q, got %v", s, err)
		}
	}
	// Construct RFC1918, CGNAT, link-local, public, ULA, and home paths dynamically.
	privA := "10" + ".0.0.5"
	privB := "172" + ".16.5.1"
	privC := "192" + ".168.1.10"
	cgnat := "100" + ".64.1.2"
	ll4 := "169" + ".254.169.254"
	pub4 := "198" + ".18.0.1"
	ula6 := "fd00" + "::1"
	ll6 := "fe80" + "::1"
	pub6 := "2606" + ":4700:4700::1111"
	homeLinux := "`/ho" + "me/alice/repo`"
	homeMac := "[/Us" + "ers/bob/repo]"
	homeCase := "/HOME/carol/repo"
	for _, bad := range []string{privA, privB, privC, cgnat, ll4, pub4, ula6, ll6, pub6, homeLinux, homeMac, homeCase, "192.0.2.0/8", "2001:db8::/16"} {
		if err := checkCleanRoomContent("see " + bad); !errors.Is(err, ErrCleanRoomViolation) {
			t.Errorf("expected ErrCleanRoomViolation for %q, got %v", bad, err)
		}
	}
	// Valid narrow doc CIDRs remain allowed.
	for _, okCIDR := range []string{"192.0.2.0/24", "198.51.100.0/25", "2001:db8::/32", "2001:db8:1::/48"} {
		if err := checkCleanRoomContent("doc " + okCIDR); err != nil {
			t.Errorf("expected allowed CIDR %q, got %v", okCIDR, err)
		}
	}
	// M-11: expanded private/reserved IPs rejected.
	for _, badIP := range []string{"0.1.2.3", "192.0.0.1", "198.18.0.1", "240.0.0.1", "64:ff9b::1", "64:ff9b:1::1", "2002:c000:0201::1", "::192.0.2.1"} {
		if !isPrivateOrReservedExternalIP(net.ParseIP(badIP)) {
			t.Errorf("expected %s blocked by isPrivateOrReservedExternalIP", badIP)
		}
	}
}

func TestSymlinkGuardRejectsSymlinkDirsAndFiles(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	linkDir := filepath.Join(base, "projects")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureSafeDir(base, "projects", "p1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for symlink dir, got %v", err)
	}
	linkFile := filepath.Join(outside, "Memory.md")
	realFile := filepath.Join(outside, "target.md")
	_ = os.WriteFile(realFile, []byte("x"), 0o600)
	if err := os.Symlink(realFile, linkFile); err != nil {
		t.Fatal(err)
	}
	if err := checkSafeFileNoSymlink(linkFile); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for symlink file, got %v", err)
	}
	if _, err := ensureSafeDir(""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty dir, got %v", err)
	}
	if _, err := ensureSafeDir(base, ".."); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for dotdot segment, got %v", err)
	}
}
