package panicsvc

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTransitionGuardsRateLimitAndFirewallCoordinator(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	sec := newMemSecrets()
	fw := &fakeFirewall{}

	var forceErrClass string
	var forceRPCFail bool
	caller := newHealthyCaller(func(_ context.Context, _, path string, in, out any) error {
		if forceRPCFail {
			return errors.New("rpc down")
		}
		switch path {
		case "/v1/verify-totp":
			req := in.(TOTPVerifyRequest)
			resp := out.(*TOTPVerifyResponse)
			resp.OK = true
			resp.CheckedAt = stamp(clk.Now())
			step := clk.Now().Unix() / TOTPStepSeconds
			if req.Code == totpCodeAt(t, req.SecretBase32, clk.Now()) && step > req.LastAcceptedStep {
				resp.Verified = true
				resp.MatchedStep = step
				return nil
			}
			resp.ErrorClass = ErrClassInvalidCode
			return nil
		case "/v1/evaluate-transition":
			req := in.(EvaluateTransitionRequest)
			resp := out.(*EvaluateTransitionResponse)
			resp.OK = true
			resp.PreviousLevel = req.CurrentLevel
			resp.TargetLevel = req.TargetLevel
			resp.EvaluatedAt = stamp(clk.Now())
			if forceErrClass != "" {
				resp.ErrorClass = forceErrClass
				return nil
			}
			if req.TOTPCode == "" {
				resp.ErrorClass = ErrClassTOTPRequired
				return nil
			}
			step := clk.Now().Unix() / TOTPStepSeconds
			if req.TOTPCode != totpCodeAt(t, req.SecretBase32, clk.Now()) {
				resp.ErrorClass = ErrClassInvalidCode
				return nil
			}
			if step <= req.LastAcceptedStep {
				resp.ErrorClass = ErrClassReplayedCode
				return nil
			}
			for _, p := range req.ExtraShieldPorts {
				if p == req.SSHPort || p == req.WireGuardPort || p == req.CoreTunnelPort {
					resp.ErrorClass = ErrClassProtectedPortViolation
					return nil
				}
			}
			resp.Allowed = true
			resp.MatchedStep = step
			resp.ProtectedPorts = []int{req.SSHPort, req.CoreTunnelPort, req.WireGuardPort}
			resp.LoopbackPreserved = true
			switch req.TargetLevel {
			case LevelDEFCON3:
				resp.LockdownActive = true
				resp.RecommendedFirewallProfile = FirewallProfileWebStandard
				resp.ShieldPorts = []int{3000, 8080}
			case LevelDEFCON1:
				resp.LockdownActive = true
				resp.RecommendedFirewallProfile = FirewallProfileSynapseStealth
				resp.PauseNonessentialJobs = true
				resp.FreezeAIMutations = true
				resp.ShieldPorts = []int{80, 443, 3000, 8080}
			default:
				resp.LockdownActive = false
				resp.RecommendedFirewallProfile = FirewallProfileWebStandard
				resp.ShieldPorts = []int{}
			}
			return nil
		default:
			return errors.New("unexpected path " + path)
		}
	})

	svc, st, _, _ := newTestService(t, caller, sec, fw, clk)

	// 1. R3 AI/MCP actor blocked before any Vault/module call, logged in ledger.
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "ai attempt",
		Actor: "ai:planner", Source: "ai_orchestrator",
	}); !errors.Is(err, ErrAIActorForbidden) {
		t.Fatalf("AI TransitionLevel = %v, want ErrAIActorForbidden", err)
	}
	if sec.getCall.Load() != 0 || caller.calls.Load() != 0 {
		t.Fatal("AI rejection must run before Vault/module calls")
	}

	// 2. Invalid input validation.
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: "DEFCON_9", Reason: "bad", Actor: "user:admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid level = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", ProjectID: "../bad", TargetLevel: LevelDEFCON1, Reason: "bad", Actor: "user:admin",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid project = %v, want ErrInvalidInput", err)
	}

	// 3. Z5 module unavailable before TOTP not configured.
	caller.status = "stopped"
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "offline check", Actor: "user:admin",
	}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("module stopped = %v, want ErrModuleUnavailable", err)
	}
	caller.status = "healthy"

	// 4. TOTP not configured.
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "no totp", Actor: "user:admin",
	}); !errors.Is(err, ErrTOTPNotConfigured) {
		t.Fatalf("no active totp = %v, want ErrTOTPNotConfigured", err)
	}

	// Enroll & activate TOTP.
	enr, err := svc.EnrollTOTP(ctx, "user:admin", "human", "edge-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ActivateTOTP(ctx, "user:admin", "human", "edge-1", totpCodeAt(t, enr.SecretBase32, clk.Now())); err != nil {
		t.Fatal(err)
	}

	// Protected port violation records transition_rejected without corrupting TOTP verification CHECK constraints.
	clk.Advance(30 * time.Second)
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "block ssh",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
		ExtraShieldPorts: []int{22},
	}); !errors.Is(err, ErrProtectedPortViolation) {
		t.Fatalf("protected port = %v, want ErrProtectedPortViolation", err)
	}

	// Escalate DEFCON_5 -> DEFCON_3 -> DEFCON_1; verify original pre_lockdown_checkpoint_id preserved.
	st3, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON3, Reason: "elevate 3",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	})
	if err != nil || !st3.LockdownActive || st3.PreLockdownCheckpointID != "chk-fw-1" {
		t.Fatalf("DEFCON_3 = %+v (%v)", st3, err)
	}
	// Replay fails.
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "replay",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	}); !errors.Is(err, ErrTOTPReplayedCode) {
		t.Fatalf("replay = %v, want ErrTOTPReplayedCode", err)
	}
	// Advance +30s and escalate DEFCON_3 -> DEFCON_1.
	clk.Advance(30 * time.Second)
	st1, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "elevate 1",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	})
	if err != nil || st1.PreLockdownCheckpointID != "chk-fw-1" || !st1.FreezeAIMutations || !st1.PauseNonessentialJobs {
		t.Fatalf("DEFCON_1 = %+v (%v)", st1, err)
	}

	// Verify firewall ApplyLockdown failure aborts transition.
	clk.Advance(30 * time.Second)
	fw.applyErr = errors.New("fw apply failed")
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON1, Reason: "fw fail",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	}); err == nil {
		t.Fatal("expected error on firewall apply failure")
	}
	fw.applyErr = nil

	// Verify firewall ReleaseLockdown failure aborts transition.
	fw.releaseErr = errors.New("fw release failed")
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON5, Reason: "release fail",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	}); err == nil {
		t.Fatal("expected error on firewall release failure")
	}
	fw.releaseErr = nil

	// Release DEFCON_1 -> DEFCON_5 clears checkpoint and rolls back firewall.
	st5, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON5, Reason: "all clear",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	})
	if err != nil || st5.LockdownActive || st5.PreLockdownCheckpointID != "" || fw.lastChk != "chk-fw-1" {
		t.Fatalf("DEFCON_5 release = %+v fwChk=%q (%v)", st5, fw.lastChk, err)
	}

	// Confirm outbox events emitted.
	var levelEvents, lockdownEvents int
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicPanicLevelChanged).Scan(&levelEvents)
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicPanicLockdownTriggered).Scan(&lockdownEvents)
	if levelEvents != 3 || lockdownEvents != 2 {
		t.Fatalf("events: level=%d lockdown=%d, want 3 and 2", levelEvents, lockdownEvents)
	}

	// RPC error path.
	forceRPCFail = true
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON4, Reason: "rpc down",
		Actor: "user:admin", TOTPCode: "000000",
	}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("rpc fail = %v, want ErrModuleUnavailable", err)
	}
	forceRPCFail = false

	// 5 failures within 300s trigger ErrTOTPRateLimited; advancing +301s recovers.
	clk.Advance(301 * time.Second)
	for range MaxFailedTOTPAttempts {
		if _, err := svc.TransitionLevel(ctx, TransitionInput{
			NodeID: "edge-1", TargetLevel: LevelDEFCON4, Reason: "bad code",
			Actor: "user:admin", TOTPCode: "000000",
		}); !errors.Is(err, ErrTOTPInvalidCode) {
			t.Fatalf("expected ErrTOTPInvalidCode, got %v", err)
		}
	}
	if _, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON4, Reason: "blocked by rate limit",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	}); !errors.Is(err, ErrTOTPRateLimited) {
		t.Fatalf("expected ErrTOTPRateLimited on 6th attempt, got %v", err)
	}
	clk.Advance(301 * time.Second)
	st4, err := svc.TransitionLevel(ctx, TransitionInput{
		NodeID: "edge-1", TargetLevel: LevelDEFCON4, Reason: "recovered",
		Actor: "user:admin", TOTPCode: totpCodeAt(t, enr.SecretBase32, clk.Now()),
	})
	if err != nil || st4.CurrentLevel != LevelDEFCON4 {
		t.Fatalf("expected recovery after window expiry, got %+v (%v)", st4, err)
	}
	_ = forceErrClass

	// Verify panic action hash chain intact.
	if ok, cnt, err := svc.VerifyActionChain(ctx); err != nil || !ok || cnt < 8 {
		t.Fatalf("action chain = (%v, %d, %v)", ok, cnt, err)
	}
}
