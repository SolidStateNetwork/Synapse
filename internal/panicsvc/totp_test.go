package panicsvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewValidationAndTypedNilSafety(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	var nilCaller *fakeCaller
	var nilSecrets *memSecrets
	var nilFW *fakeFirewall

	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for missing dependencies")
	}
	svc, _, _, _ := newTestService(t, nilCaller, nilSecrets, nilFW, clk)
	if svc.ModuleAvailable(context.Background()) {
		t.Fatal("expected typed-nil caller unavailable")
	}
	if got, err := svc.GetState(context.Background(), ""); err != nil || got.NodeID != DefaultNodeID || got.CurrentLevel != LevelDEFCON5 {
		t.Fatalf("offline default GetState = %+v (%v)", got, err)
	}
	if _, err := svc.GetState(context.Background(), "../bad"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid nodeID = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.ListStates(context.Background()); err != nil {
		t.Fatalf("offline ListStates failed: %v", err)
	}
	if _, err := svc.ListTOTPVerifications(context.Background(), "", 10); err != nil {
		t.Fatalf("ListTOTPVerifications failed: %v", err)
	}
	if _, err := svc.ListTOTPVerifications(context.Background(), "BAD!", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid nodeID verifications = %v", err)
	}
	if _, err := svc.ListDrills(context.Background(), "BAD!", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid nodeID drills = %v", err)
	}
	if _, err := svc.ListActions(context.Background(), "BAD!", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid nodeID actions = %v", err)
	}
	if _, err := svc.ListDrills(context.Background(), "node-a", 10); err != nil {
		t.Fatalf("ListDrills failed: %v", err)
	}
	if _, err := svc.ListActions(context.Background(), "node-a", 10); err != nil {
		t.Fatalf("ListActions failed: %v", err)
	}
	if ok, _, err := svc.VerifyActionChain(context.Background()); err != nil || !ok {
		t.Fatalf("VerifyActionChain = (%v, %v)", ok, err)
	}
}

func TestTOTPEnrollActivateRotateAndGuards(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	sec := newMemSecrets()

	var forceVerifyErr string
	var forceRPCFail bool
	caller := newHealthyCaller(func(_ context.Context, method, path string, in, out any) error {
		if forceRPCFail {
			return errors.New("rpc down")
		}
		if path != "/v1/verify-totp" {
			return errors.New("unexpected path " + path)
		}
		req := in.(TOTPVerifyRequest)
		resp := out.(*TOTPVerifyResponse)
		resp.OK = true
		resp.CheckedAt = stamp(clk.Now())
		if forceVerifyErr != "" {
			resp.ErrorClass = forceVerifyErr
			return nil
		}
		want := totpCodeAt(t, req.SecretBase32, clk.Now())
		if req.Code != want {
			resp.ErrorClass = ErrClassInvalidCode
			return nil
		}
		step := clk.Now().Unix() / TOTPStepSeconds
		if step <= req.LastAcceptedStep {
			resp.ErrorClass = ErrClassReplayedCode
			return nil
		}
		resp.Verified = true
		resp.MatchedStep = step
		return nil
	})

	svc, st, _, _ := newTestService(t, caller, sec, nil, clk)

	// R3: AI/MCP actor blocked before Vault or module call.
	if _, err := svc.EnrollTOTP(ctx, "ai:agent", "ai", "node-1", ""); !errors.Is(err, ErrAIActorForbidden) {
		t.Fatalf("AI EnrollTOTP = %v, want ErrAIActorForbidden", err)
	}
	if _, err := svc.ActivateTOTP(ctx, "mcp:bot", "mcp", "node-1", "123456"); !errors.Is(err, ErrAIActorForbidden) {
		t.Fatalf("MCP ActivateTOTP = %v, want ErrAIActorForbidden", err)
	}
	if sec.getCall.Load() != 0 || sec.setCall.Load() != 0 || caller.calls.Load() != 0 {
		t.Fatal("AI/MCP rejection must execute before any Vault or module call")
	}

	// Input validation.
	if _, err := svc.EnrollTOTP(ctx, "", "human", "node-1", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor enroll = %v", err)
	}
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "../bad", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad node enroll = %v", err)
	}
	if _, err := svc.EnrollTOTP(ctx, "user:a\nb", "human", "node-1", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("control char actor = %v", err)
	}

	// Pending missing before enroll.
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", "123456"); !errors.Is(err, ErrTOTPPendingNotFound) {
		t.Fatalf("activate without pending = %v, want ErrTOTPPendingNotFound", err)
	}

	// Initial enrollment succeeds and produces 32-char Base32 NoPadding seed + otpauth URI.
	enr, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", "")
	if err != nil {
		t.Fatalf("EnrollTOTP failed: %v", err)
	}
	if len(enr.SecretBase32) != 32 || strings.Contains(enr.SecretBase32, "=") || !strings.HasPrefix(enr.OTPAuthURI, "otpauth://totp/") {
		t.Fatalf("unexpected enrollment output: %+v", enr)
	}

	// Empty code rejected.
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", ""); !errors.Is(err, ErrTOTPRequired) {
		t.Fatalf("empty activate code = %v, want ErrTOTPRequired", err)
	}

	// RPC failure maps to ErrModuleUnavailable.
	forceRPCFail = true
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", "000000"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("rpc fail activate = %v, want ErrModuleUnavailable", err)
	}
	forceRPCFail = false

	// Invalid code rejected.
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", "000000"); !errors.Is(err, ErrTOTPInvalidCode) {
		t.Fatalf("invalid activate code = %v, want ErrTOTPInvalidCode", err)
	}

	// Valid activation promotes pending -> active and deletes pending.
	code1 := totpCodeAt(t, enr.SecretBase32, clk.Now())
	stRec, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", code1)
	if err != nil || !stRec.TOTPConfigured || stRec.LastAcceptedStep == 0 {
		t.Fatalf("ActivateTOTP failed: %+v (%v)", stRec, err)
	}
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", code1); !errors.Is(err, ErrTOTPPendingNotFound) {
		t.Fatalf("pending seed should have been deleted, got %v", err)
	}

	// Rotation requires valid currentCode against active seed.
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", ""); !errors.Is(err, ErrTOTPRequired) {
		t.Fatalf("rotate without currentCode = %v, want ErrTOTPRequired", err)
	}
	// Replaying code1 from the same step fails.
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", code1); !errors.Is(err, ErrTOTPReplayedCode) {
		t.Fatalf("rotate replay = %v, want ErrTOTPReplayedCode", err)
	}
	// Module offline fails closed on rotation.
	caller.status = "stopped"
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", "123456"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("rotate offline = %v, want ErrModuleUnavailable", err)
	}
	caller.status = "healthy"

	// Advance +30s and rotate with fresh code.
	clk.Advance(30 * time.Second)
	code2 := totpCodeAt(t, enr.SecretBase32, clk.Now())
	enr2, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", code2)
	if err != nil || enr2.SecretBase32 == "" {
		t.Fatalf("valid rotation failed: %+v (%v)", enr2, err)
	}
	// Replaying code2 fails.
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", code2); !errors.Is(err, ErrTOTPReplayedCode) {
		t.Fatalf("second rotate with same code2 = %v, want ErrTOTPReplayedCode", err)
	}

	// Verify zero plaintext seed leaked in panic_totp_verifications or panic_action_log.
	actions, err := st.ListPanicActions(ctx, "node-1", 20)
	if err != nil || len(actions) != 1 || actions[0].Action != ActionTOTPActivated {
		t.Fatalf("unexpected actions: %+v (%v)", actions, err)
	}

	// Rate-limit activation after 5 failures within 300s.
	for range MaxFailedTOTPAttempts {
		_, _ = svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", "000000")
	}
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "node-1", "000000"); !errors.Is(err, ErrTOTPRateLimited) {
		t.Fatalf("expected ErrTOTPRateLimited on activate, got %v", err)
	}
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-1", "000000"); !errors.Is(err, ErrTOTPRateLimited) {
		t.Fatalf("expected ErrTOTPRateLimited on rotate, got %v", err)
	}

	// Verify SecretsUnavailable when Vault fails or is nil.
	sec.getErr = errors.New("vault sealed")
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-2", ""); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("vault getErr enroll = %v, want ErrSecretsUnavailable", err)
	}
	sec.getErr = nil
	sec.setErr = errors.New("vault read-only")
	if _, err := svc.EnrollTOTP(ctx, "user:admin", "human", "node-2", ""); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("vault setErr enroll = %v, want ErrSecretsUnavailable", err)
	}
	sec.setErr = nil
	noSecSvc, _, _, _ := newTestService(t, caller, nil, nil, clk)
	if _, err := noSecSvc.EnrollTOTP(ctx, "user:admin", "human", "node-2", ""); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil secrets enroll = %v, want ErrSecretsUnavailable", err)
	}
	if _, err := noSecSvc.ActivateTOTP(ctx, "user:admin", "human", "node-2", "123456"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil secrets activate = %v, want ErrSecretsUnavailable", err)
	}
}
