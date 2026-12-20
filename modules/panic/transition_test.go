package panicmod

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEvaluateTransitionLevelsAndProtectedPorts(t *testing.T) {
	t.Parallel()

	baseTime := time.Unix(1700000400, 0).UTC()
	baseStep := baseTime.Unix() / TOTPStepSeconds
	rawSecret, _ := decodeTOTPSecret(rfc6238SecretBase32)
	code := computeTOTPCode(rawSecret, baseStep)

	eng, err := New(Config{Clock: func() time.Time { return baseTime }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	cases := []struct {
		name            string
		current         string
		target          string
		sshPort         int
		wgPort          int
		tunnelPort      int
		candidatePorts  []int
		extraPorts      []int
		wantLockdown    bool
		wantProfile     string
		wantPauseJobs   bool
		wantFreezeAI    bool
		wantShieldPorts []int
		wantProtected   []int
		wantTopics      []string
	}{
		{
			name:            "DEFCON_5 release clears shield ports",
			current:         LevelDEFCON1,
			target:          LevelDEFCON5,
			candidatePorts:  []int{9090, 80, 443},
			extraPorts:      []int{9100},
			wantLockdown:    false,
			wantProfile:     FirewallProfileWebStandard,
			wantPauseJobs:   false,
			wantFreezeAI:    false,
			wantShieldPorts: []int{},
			wantProtected:   []int{22, 8443, 51820},
			wantTopics:      []string{TopicPanicLevelChanged},
		},
		{
			name:            "DEFCON_4 elevated watch keeps normal posture",
			current:         LevelDEFCON5,
			target:          LevelDEFCON4,
			candidatePorts:  []int{9090},
			wantLockdown:    false,
			wantProfile:     FirewallProfileWebStandard,
			wantShieldPorts: []int{},
			wantProtected:   []int{22, 8443, 51820},
			wantTopics:      []string{TopicPanicLevelChanged},
		},
		{
			name:            "DEFCON_3 shields internal and non-80/443 candidate ports and strips protected",
			current:         LevelDEFCON5,
			target:          LevelDEFCON3,
			candidatePorts:  []int{80, 443, 22, 8443, 51820, 9090, 8080},
			extraPorts:      []int{9200, 9090},
			wantLockdown:    true,
			wantProfile:     FirewallProfileWebStandard,
			wantShieldPorts: []int{3000, 4050, 4070, 4085, 4090, 5432, 6379, 8080, 9090, 9200},
			wantProtected:   []int{22, 8443, 51820},
			wantTopics:      []string{TopicPanicLevelChanged, TopicPanicLockdownTriggered},
		},
		{
			name:            "DEFCON_2 stealth freezes AI and shields 80/443",
			current:         LevelDEFCON3,
			target:          LevelDEFCON2,
			candidatePorts:  []int{9090, 22},
			extraPorts:      []int{9300},
			wantLockdown:    true,
			wantProfile:     FirewallProfileSynapseStealth,
			wantFreezeAI:    true,
			wantShieldPorts: []int{80, 443, 3000, 4050, 4070, 4085, 4090, 5432, 6379, 8080, 9090, 9300},
			wantProtected:   []int{22, 8443, 51820},
			wantTopics:      []string{TopicPanicLevelChanged, TopicPanicLockdownTriggered},
		},
		{
			name:            "DEFCON_1 custom protected ports stripped from defaults and candidates",
			current:         LevelDEFCON5,
			target:          LevelDEFCON1,
			sshPort:         2222,
			wgPort:          51821,
			tunnelPort:      8080, // collides with default internal port 8080 -> must be stripped
			candidatePorts:  []int{2222, 51821, 8080, 9001},
			extraPorts:      []int{9400},
			wantLockdown:    true,
			wantProfile:     FirewallProfileSynapseStealth,
			wantPauseJobs:   true,
			wantFreezeAI:    true,
			wantShieldPorts: []int{80, 443, 3000, 4050, 4070, 4085, 4090, 5432, 6379, 9001, 9400},
			wantProtected:   []int{2222, 8080, 51821},
			wantTopics:      []string{TopicPanicLevelChanged, TopicPanicLockdownTriggered},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := eng.EvaluateTransition(EvaluateTransitionRequest{
				NodeID:            "edge-node-1",
				CurrentLevel:      tc.current,
				TargetLevel:       tc.target,
				Reason:            "drill evaluation",
				Actor:             "operator-alice",
				Source:            "cli",
				SecretBase32:      rfc6238SecretBase32,
				TOTPCode:          code,
				LastAcceptedStep:  baseStep - 1,
				SSHPort:           tc.sshPort,
				WireGuardPort:     tc.wgPort,
				CoreTunnelPort:    tc.tunnelPort,
				CandidateAppPorts: tc.candidatePorts,
				ExtraShieldPorts:  tc.extraPorts,
			})
			if !resp.OK || !resp.Allowed || resp.ErrorClass != TransitionErrNone {
				t.Fatalf("unexpected denied response: %+v", resp)
			}
			if !resp.LoopbackPreserved {
				t.Fatal("expected LoopbackPreserved=true")
			}
			if resp.LockdownActive != tc.wantLockdown || resp.RecommendedFirewallProfile != tc.wantProfile {
				t.Fatalf("posture mismatch: %+v", resp)
			}
			if resp.PauseNonessentialJobs != tc.wantPauseJobs || resp.FreezeAIMutations != tc.wantFreezeAI {
				t.Fatalf("flags mismatch: %+v", resp)
			}
			if !slices.Equal(resp.ShieldPorts, tc.wantShieldPorts) {
				t.Fatalf("ShieldPorts = %v, want %v", resp.ShieldPorts, tc.wantShieldPorts)
			}
			if !slices.Equal(resp.ProtectedPorts, tc.wantProtected) {
				t.Fatalf("ProtectedPorts = %v, want %v", resp.ProtectedPorts, tc.wantProtected)
			}
			if !slices.Equal(resp.EmittedTopics, tc.wantTopics) {
				t.Fatalf("EmittedTopics = %v, want %v", resp.EmittedTopics, tc.wantTopics)
			}
			if resp.MatchedStep != baseStep {
				t.Fatalf("MatchedStep = %d, want %d", resp.MatchedStep, baseStep)
			}
		})
	}
}

func TestEvaluateTransitionRejections(t *testing.T) {
	t.Parallel()

	baseTime := time.Unix(1700000400, 0).UTC()
	baseStep := baseTime.Unix() / TOTPStepSeconds
	rawSecret, _ := decodeTOTPSecret(rfc6238SecretBase32)
	code := computeTOTPCode(rawSecret, baseStep)

	eng, err := New(Config{Clock: func() time.Time { return baseTime }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	cases := []struct {
		name         string
		req          EvaluateTransitionRequest
		wantErrClass string
	}{
		{
			name: "AI actor blocked before empty TOTP check",
			req: EvaluateTransitionRequest{
				TargetLevel: LevelDEFCON1,
				Reason:      "auto lockdown",
				Actor:       "ai:watcher",
				Source:      "ai",
			},
			wantErrClass: TransitionErrAIActorForbidden,
		},
		{
			name: "MCP source blocked even with valid TOTP",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Reason:       "mcp lockdown",
				Actor:        "human",
				Source:       "mcp",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrAIActorForbidden,
		},
		{
			name: "empty TOTP rejected on escalation",
			req: EvaluateTransitionRequest{
				CurrentLevel: LevelDEFCON5,
				TargetLevel:  LevelDEFCON2,
				Reason:       "emergency",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
			},
			wantErrClass: TransitionErrTOTPRequired,
		},
		{
			name: "empty TOTP rejected on release to DEFCON_5",
			req: EvaluateTransitionRequest{
				CurrentLevel: LevelDEFCON1,
				TargetLevel:  LevelDEFCON5,
				Reason:       "all clear",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
			},
			wantErrClass: TransitionErrTOTPRequired,
		},
		{
			name: "invalid TOTP code rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Reason:       "emergency",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     "000000",
			},
			wantErrClass: TransitionErrInvalidCode,
		},
		{
			name: "replayed TOTP code rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:      LevelDEFCON1,
				Reason:           "emergency",
				Actor:            "ops",
				SecretBase32:     rfc6238SecretBase32,
				TOTPCode:         code,
				LastAcceptedStep: baseStep,
			},
			wantErrClass: TransitionErrReplayedCode,
		},
		{
			name: "extra_shield_ports containing ssh port fails closed",
			req: EvaluateTransitionRequest{
				TargetLevel:      LevelDEFCON1,
				Reason:           "emergency",
				Actor:            "ops",
				SecretBase32:     rfc6238SecretBase32,
				TOTPCode:         code,
				ExtraShieldPorts: []int{9000, 22},
			},
			wantErrClass: TransitionErrProtectedPortViolation,
		},
		{
			name: "extra_shield_ports containing wireguard port fails closed",
			req: EvaluateTransitionRequest{
				TargetLevel:      LevelDEFCON3,
				Reason:           "emergency",
				Actor:            "ops",
				SecretBase32:     rfc6238SecretBase32,
				TOTPCode:         code,
				ExtraShieldPorts: []int{51820},
			},
			wantErrClass: TransitionErrProtectedPortViolation,
		},
		{
			name: "extra_shield_ports containing core tunnel port fails closed",
			req: EvaluateTransitionRequest{
				TargetLevel:      LevelDEFCON2,
				Reason:           "emergency",
				Actor:            "ops",
				SecretBase32:     rfc6238SecretBase32,
				TOTPCode:         code,
				ExtraShieldPorts: []int{8443},
			},
			wantErrClass: TransitionErrProtectedPortViolation,
		},
		{
			name: "missing reason rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "missing actor rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Reason:       "emergency",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "invalid node_id rejected",
			req: EvaluateTransitionRequest{
				NodeID:       "../bad",
				TargetLevel:  LevelDEFCON1,
				Reason:       "emergency",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "invalid target level rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  "DEFCON_9",
				Reason:       "emergency",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "invalid current level rejected",
			req: EvaluateTransitionRequest{
				CurrentLevel: "DEFCON_0",
				TargetLevel:  LevelDEFCON1,
				Reason:       "emergency",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "protected port out of range rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Reason:       "emergency",
				Actor:        "ops",
				SSHPort:      70000,
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "candidate port out of range rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:       LevelDEFCON1,
				Reason:            "emergency",
				Actor:             "ops",
				CandidateAppPorts: []int{0},
				SecretBase32:      rfc6238SecretBase32,
				TOTPCode:          code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "extra port list exceeding cap rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:      LevelDEFCON1,
				Reason:           "emergency",
				Actor:            "ops",
				ExtraShieldPorts: make([]int, MaxPortListEntries+1),
				SecretBase32:     rfc6238SecretBase32,
				TOTPCode:         code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "control char in reason rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Reason:       "bad\nreason",
				Actor:        "ops",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
		{
			name: "invalid timestamp rejected",
			req: EvaluateTransitionRequest{
				TargetLevel:  LevelDEFCON1,
				Reason:       "emergency",
				Actor:        "ops",
				Now:          "invalid",
				SecretBase32: rfc6238SecretBase32,
				TOTPCode:     code,
			},
			wantErrClass: TransitionErrInvalidInput,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := eng.EvaluateTransition(tc.req)
			if !resp.OK || resp.Allowed || resp.MatchedStep != 0 {
				t.Fatalf("expected denied OK response, got %+v", resp)
			}
			if resp.ErrorClass != tc.wantErrClass {
				t.Fatalf("ErrorClass = %q, want %q", resp.ErrorClass, tc.wantErrClass)
			}
			if resp.ShieldPorts == nil || resp.ProtectedPorts == nil || resp.EmittedTopics == nil {
				t.Fatalf("expected non-nil slices in response: %+v", resp)
			}
		})
	}
}

func TestEvaluateTransitionHTTPNoSecretEcho(t *testing.T) {
	t.Parallel()

	fixedNow := time.Unix(1700000400, 0).UTC()
	rawSecret, _ := decodeTOTPSecret(rfc6238SecretBase32)
	code := computeTOTPCode(rawSecret, fixedNow.Unix()/TOTPStepSeconds)

	eng, err := New(Config{
		ModuleToken: "tok",
		Clock:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	bodyBytes, _ := json.Marshal(EvaluateTransitionRequest{
		TargetLevel:  LevelDEFCON1,
		Reason:       "http test",
		Actor:        "ops",
		SecretBase32: rfc6238SecretBase32,
		TOTPCode:     code,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/evaluate-transition", bytes.NewReader(bodyBytes))
	req.Header.Set("X-Synapse-Module-Token", "tok")
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	raw := rec.Body.String()
	if strings.Contains(raw, rfc6238SecretBase32) || strings.Contains(raw, code) {
		t.Fatalf("transition response leaked secret or code: %s", raw)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing Cache-Control: no-store")
	}

	// Smoke package-level helper.
	pkgResp := EvaluateTransition(EvaluateTransitionRequest{
		TargetLevel:  LevelDEFCON5,
		Reason:       "pkg helper",
		Actor:        "ops",
		Now:          fixedNow.Format(time.RFC3339),
		SecretBase32: rfc6238SecretBase32,
		TOTPCode:     code,
	})
	if !pkgResp.Allowed {
		t.Fatalf("EvaluateTransition package helper denied: %+v", pkgResp)
	}
}
