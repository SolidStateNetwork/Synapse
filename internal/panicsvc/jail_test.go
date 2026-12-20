package panicsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHelpersAndErrorMappingCoverage(t *testing.T) {
	cases := []struct {
		errClass string
		want     error
	}{
		{ErrClassAIActorForbidden, ErrAIActorForbidden},
		{ErrClassTOTPRequired, ErrTOTPRequired},
		{ErrClassReplayedCode, ErrTOTPReplayedCode},
		{ErrClassInvalidCode, ErrTOTPInvalidCode},
		{ErrClassRateLimited, ErrTOTPRateLimited},
		{ErrClassTOTPNotConfigured, ErrTOTPNotConfigured},
		{ErrClassProtectedPortViolation, ErrProtectedPortViolation},
		{"unknown", ErrInvalidInput},
	}
	for _, tc := range cases {
		if got := mapTOTPError(tc.errClass); !errors.Is(got, tc.want) {
			t.Fatalf("mapTOTPError(%q) = %v, want %v", tc.errClass, got, tc.want)
		}
	}
	if got := firstPositive(0, -1, 0); got != 0 {
		t.Fatalf("firstPositive all non-positive = %d, want 0", got)
	}
	if _, err := normalizeProjectID("BAD!"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("normalizeProjectID invalid = %v", err)
	}
	if _, err := normalizeProjectID("bad\x00id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("normalizeProjectID control = %v", err)
	}
	if _, err := normalizeProjectID(""); err != nil {
		t.Fatalf("normalizeProjectID empty = %v", err)
	}
	if _, err := NormalizeNodeID("node..1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("NormalizeNodeID dotdot = %v", err)
	}
	if _, err := NormalizeNodeID("node\n1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("NormalizeNodeID control = %v", err)
	}
	if _, _, err := normalizeActorSource("user:a", "bad\nsrc"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("normalizeActorSource control = %v", err)
	}
	if _, _, err := normalizeActorSource(strings.Repeat("a", maxActorRunes+1), "human"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("normalizeActorSource long = %v", err)
	}
	if !isNilInterface(nil) {
		t.Fatal("expected nil interface true")
	}
	if isNilInterface("non-nil") {
		t.Fatal("expected non-nil string false")
	}

	clk := newFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	svc, _, _, _ := newTestService(t, nil, nil, nil, clk)
	svc.auditAction(context.Background(), "", "panic.test", "global", "ok", "empty actor fallback", nil)

	// Invalid bundle trailing token, oversized write, and regular-file panicDir/DataDir.
	panicDir := filepath.Join(svc.dataDir, "panic")
	if err := os.MkdirAll(panicDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(panicDir, "global.breakglass.json")
	if err := os.WriteFile(bundlePath, []byte(`{"format":"synapse-panic-breakglass-v1"} trailing`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found, err := svc.readJailedBreakGlassBundle("global"); !found || !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("trailing token read = (found=%v err=%v)", found, err)
	}
	if _, err := svc.writeJailedBreakGlassBundle("global", SealedBreakGlassBundle{
		CiphertextBase64: strings.Repeat("A", MaxBreakGlassBundleBytes+10),
	}); !errors.Is(err, ErrBundleTooLarge) {
		t.Fatalf("oversized write = %v, want ErrBundleTooLarge", err)
	}
	if _, err := svc.writeJailedBreakGlassBundle("../bad", SealedBreakGlassBundle{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("bad node write = %v", err)
	}
	if _, _, err := svc.readJailedBreakGlassBundle("../bad"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("bad node read = %v", err)
	}
	_ = os.RemoveAll(panicDir)
	if err := os.WriteFile(panicDir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.writeJailedBreakGlassBundle("global", SealedBreakGlassBundle{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("regular file panicDir write = %v", err)
	}
	if _, _, err := svc.readJailedBreakGlassBundle("global"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("regular file panicDir read = %v", err)
	}
	regFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.dataDir = regFile
	if _, err := svc.writeJailedBreakGlassBundle("global", SealedBreakGlassBundle{}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("regular file dataDir write = %v", err)
	}
	if _, _, err := svc.readJailedBreakGlassBundle("global"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("regular file dataDir read = %v", err)
	}
	svc.dataDir = filepath.Join(t.TempDir(), "missing-dir")
	if _, err := svc.writeJailedBreakGlassBundle("global", SealedBreakGlassBundle{}); err == nil {
		t.Fatal("expected error for missing dataDir write")
	}

	// Missing actor/bad nodeID on ExportBreakGlassBundle & RunBreakGlassDrill.
	if _, err := svc.ExportBreakGlassBundle(context.Background(), "", "human", "node-1", 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor export = %v", err)
	}
	if _, err := svc.ExportBreakGlassBundle(context.Background(), "user:admin", "human", "../bad", 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad node export = %v", err)
	}
	if _, err := svc.RunBreakGlassDrill(context.Background(), "", "human", "node-1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor drill = %v", err)
	}
	if _, err := svc.RunBreakGlassDrill(context.Background(), "user:admin", "human", "../bad"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad node drill = %v", err)
	}
	// Missing secrets/subkeys on export & drill.
	caller := newHealthyCaller(nil)
	noSubSvc, _, _, _ := newTestService(t, caller, nil, nil, clk)
	if _, err := noSubSvc.ExportBreakGlassBundle(context.Background(), "user:admin", "human", "node-1", 0); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil secrets export = %v", err)
	}
	if _, err := noSubSvc.RunBreakGlassDrill(context.Background(), "user:admin", "human", "node-1"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil secrets drill = %v", err)
	}
}

func TestVaultStoreAndEmptyFieldFallbackPaths(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	sec := newMemSecrets()

	mode := "ok"
	caller := newHealthyCaller(func(_ context.Context, _, path string, in, out any) error {
		switch path {
		case "/v1/verify-totp":
			resp := out.(*TOTPVerifyResponse)
			switch mode {
			case "rpc-err":
				return errors.New("boom")
			case "empty-fail":
				resp.OK, resp.Verified = true, false
				return nil
			default:
				resp.OK, resp.Verified, resp.MatchedStep = true, true, clk.Now().Unix()/TOTPStepSeconds
				return nil
			}
		case "/v1/evaluate-transition":
			resp := out.(*EvaluateTransitionResponse)
			req := in.(EvaluateTransitionRequest)
			switch mode {
			case "empty-deny":
				resp.OK, resp.Allowed = true, false
				return nil
			default:
				resp.OK, resp.Allowed = true, true
				resp.PreviousLevel, resp.TargetLevel = req.CurrentLevel, req.TargetLevel
				resp.MatchedStep = clk.Now().Unix() / TOTPStepSeconds
				resp.LockdownActive = req.TargetLevel == LevelDEFCON1
				resp.RecommendedFirewallProfile = FirewallProfileWebStandard
				return nil
			}
		case "/v1/seal-breakglass-bundle":
			req := in.(SealBreakGlassBundleRequest)
			resp := out.(*SealBreakGlassBundleResponse)
			resp.OK = true
			resp.SealedBreakGlassBundle = SealedBreakGlassBundle{
				Format: BreakGlassBundleFormat, NodeID: req.NodeID, KeyID: req.KeyID,
				IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
				NonceBase64: "AAAAAAAAAAAAAAAA", CiphertextBase64: "BBBB", CiphertextSHA256: strings.Repeat("e", 64),
			}
			return nil
		case "/v1/verify-breakglass-drill":
			resp := out.(*VerifyBreakGlassDrillResponse)
			resp.OK, resp.Verified = true, true
			return nil
		default:
			return errors.New("unexpected")
		}
	})

	svc, st, _, _ := newTestService(t, caller, sec, nil, clk)

	// Enroll & cover activate empty-fail, setErr, getErr, and ok with empty CheckedAt.
	enr, err := svc.EnrollTOTP(ctx, "user:admin", "human", "n-cov", "")
	if err != nil {
		t.Fatal(err)
	}
	sec.getErr = errors.New("sealed")
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "n-cov", "123456"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("activate getErr = %v", err)
	}
	if _, err := svc.TransitionLevel(ctx, TransitionInput{NodeID: "n-cov", TargetLevel: LevelDEFCON4, Reason: "r", Actor: "user:admin"}); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("transition getErr = %v", err)
	}
	if _, err := svc.ExportBreakGlassBundle(ctx, "user:admin", "human", "n-cov", 0); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("export getErr = %v", err)
	}
	sec.getErr = nil
	mode = "empty-fail"
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "n-cov", "123456"); !errors.Is(err, ErrTOTPInvalidCode) {
		t.Fatalf("activate empty-fail = %v", err)
	}
	mode = "ok"
	sec.setErr = errors.New("ro")
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "n-cov", totpCodeAt(t, enr.SecretBase32, clk.Now())); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("activate setErr = %v", err)
	}
	sec.setErr = nil
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "n-cov", totpCodeAt(t, enr.SecretBase32, clk.Now())); err != nil {
		t.Fatalf("activate ok = %v", err)
	}

	// Rotation empty-fail & rpc-err.
	mode = "empty-fail"
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "n-cov", "123456"); !errors.Is(err, ErrTOTPInvalidCode) {
		t.Fatalf("rotate empty-fail = %v", err)
	}
	mode = "rpc-err"
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "n-cov", "123456"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("rotate rpc-err = %v", err)
	}

	// Transition empty-deny, nil ShieldPorts/ProtectedPorts/EvaluatedAt, and nil-firewall release.
	mode = "empty-deny"
	if _, err := svc.TransitionLevel(ctx, TransitionInput{NodeID: "n-cov", TargetLevel: LevelDEFCON1, Reason: "r", Actor: "user:admin", TOTPCode: "123456"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty-deny = %v", err)
	}
	mode = "ok"
	clk.Advance(30 * time.Second)
	if _, err := svc.TransitionLevel(ctx, TransitionInput{NodeID: "n-cov", TargetLevel: LevelDEFCON1, Reason: "lock", Actor: "user:admin", TOTPCode: "123456"}); err != nil {
		t.Fatalf("transition nil slices lock = %v", err)
	}
	clk.Advance(30 * time.Second)
	if _, err := svc.TransitionLevel(ctx, TransitionInput{NodeID: "n-cov", TargetLevel: LevelDEFCON5, Reason: "rel", Actor: "user:admin", TOTPCode: "123456"}); err != nil {
		t.Fatalf("transition nil firewall release = %v", err)
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "n-cov"); err != nil {
		t.Fatalf("drill empty evaluatedAt = %v", err)
	}

	// Nil secrets on TransitionLevel.
	noSecSvc, _, _, _ := newTestService(t, caller, nil, nil, clk)
	if _, err := noSecSvc.TransitionLevel(ctx, TransitionInput{NodeID: "n-cov", TargetLevel: LevelDEFCON4, Reason: "r", Actor: "user:admin"}); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil secrets transition = %v", err)
	}

	// Closed store error paths.
	_ = st.Close()
	if _, err := svc.GetState(ctx, "n-cov"); err == nil {
		t.Fatal("expected closed GetState error")
	}
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "n-cov", "123456"); err == nil {
		t.Fatal("expected closed ActivateTOTP error")
	}
	if _, err := svc.TransitionLevel(ctx, TransitionInput{NodeID: "n-cov", TargetLevel: LevelDEFCON4, Reason: "r", Actor: "user:admin"}); err == nil {
		t.Fatal("expected closed TransitionLevel error")
	}
	if _, err := svc.RunBreakGlassDrill(ctx, "user:admin", "human", "n-cov"); err == nil {
		t.Fatal("expected closed RunBreakGlassDrill error")
	}
}
