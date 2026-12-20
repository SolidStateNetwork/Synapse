package panicsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// TransitionLevel evaluates and commits a human-verified DEFCON level transition.
// Guard order:
//  1. R3 AI/MCP actor rejection (logged before any Vault/module call)
//  2. Input validation
//  3. Z5 module availability check
//  4. Sliding-window brute-force rate limit (5 failures / 300 s)
//  5. Active TOTP seed lookup from Vault
//  6. POST /v1/evaluate-transition -> optional FirewallCoordinator -> atomic CommitPanicTransitionTx
func (s *Service) TransitionLevel(ctx context.Context, in TransitionInput) (store.PanicStateRecord, error) {
	cleanNode, err := NormalizeNodeID(in.NodeID)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	cleanProject, err := normalizeProjectID(in.ProjectID)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	cleanActor, cleanSource, err := normalizeActorSource(in.Actor, in.Source)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	if hasControl(in.Reason) || hasControl(in.TargetLevel) {
		return store.PanicStateRecord{}, ErrInvalidInput
	}
	targetLevel := strings.TrimSpace(in.TargetLevel)
	reason := strings.TrimSpace(in.Reason)
	nowStr := stamp(s.clock().UTC())

	// 1. Deterministic R3 AI/MCP actor block before any module/Vault access.
	if IsAIOrMCPActor(cleanActor, cleanSource) {
		s.recordRejectedTransition(ctx, cleanNode, cleanActor, cleanSource, "", targetLevel, reason, ErrClassAIActorForbidden, nowStr, true)
		return store.PanicStateRecord{}, ErrAIActorForbidden
	}

	// 2. Validate required human fields.
	if cleanActor == "" || reason == "" || utf8.RuneCountInString(reason) > maxReasonRunes || !isValidDefconLevel(targetLevel) {
		return store.PanicStateRecord{}, ErrInvalidInput
	}

	// 3. Z5 fail-isolation check.
	if !s.ModuleAvailable(ctx) {
		return store.PanicStateRecord{}, ErrModuleUnavailable
	}
	if isNilInterface(s.secrets) {
		return store.PanicStateRecord{}, ErrSecretsUnavailable
	}

	s.transitionMu.Lock()
	defer s.transitionMu.Unlock()

	curState, err := s.loadCurrentStateOrDefault(ctx, cleanNode)
	if err != nil {
		return store.PanicStateRecord{}, err
	}

	// 4. Sliding-window brute-force rate limit.
	limited, err := s.checkTOTPRateLimit(ctx, cleanNode)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	if limited {
		s.recordRejectedTransition(ctx, cleanNode, cleanActor, cleanSource, curState.CurrentLevel, targetLevel, reason, ErrClassRateLimited, nowStr, true)
		return store.PanicStateRecord{}, ErrTOTPRateLimited
	}

	// 5. Load active TOTP seed from Vault.
	seed, getErr := s.secrets.Get(ctx, PurposePanicTOTP, ScopePanic, activeTOTPKey(cleanNode))
	if errors.Is(getErr, store.ErrNotFound) {
		s.recordRejectedTransition(ctx, cleanNode, cleanActor, cleanSource, curState.CurrentLevel, targetLevel, reason, ErrClassTOTPNotConfigured, nowStr, true)
		return store.PanicStateRecord{}, ErrTOTPNotConfigured
	}
	if getErr != nil {
		return store.PanicStateRecord{}, ErrSecretsUnavailable
	}
	defer clear(seed)

	sshPort := firstPositive(in.SSHPort, curState.SSHPort, DefaultSSHPort)
	wgPort := firstPositive(in.WireGuardPort, curState.WireGuardPort, DefaultWireGuardPort)
	tunnelPort := firstPositive(in.CoreTunnelPort, curState.CoreTunnelPort, DefaultCoreTunnelPort)

	var resp EvaluateTransitionResponse
	if callErr := s.caller.CallJSONWithTimeout(
		ctx,
		ModuleName,
		http.MethodPost,
		"/v1/evaluate-transition",
		EvaluateTransitionRequest{
			NodeID:            cleanNode,
			CurrentLevel:      curState.CurrentLevel,
			TargetLevel:       targetLevel,
			Reason:            reason,
			Actor:             cleanActor,
			Source:            cleanSource,
			Now:               nowStr,
			SecretBase32:      string(seed),
			TOTPCode:          strings.TrimSpace(in.TOTPCode),
			LastAcceptedStep:  curState.LastAcceptedStep,
			SSHPort:           sshPort,
			WireGuardPort:     wgPort,
			CoreTunnelPort:    tunnelPort,
			CandidateAppPorts: in.CandidateAppPorts,
			ExtraShieldPorts:  in.ExtraShieldPorts,
		},
		&resp,
		s.callTimeout,
	); callErr != nil {
		return store.PanicStateRecord{}, ErrModuleUnavailable
	}

	evaluatedAt := resp.EvaluatedAt
	if evaluatedAt == "" {
		evaluatedAt = nowStr
	}

	if !resp.Allowed {
		errClass := resp.ErrorClass
		if errClass == "" {
			errClass = ErrClassInvalidInput
		}
		recordVerify := errClass != ErrClassProtectedPortViolation
		s.recordRejectedTransition(ctx, cleanNode, cleanActor, cleanSource, curState.CurrentLevel, targetLevel, reason, errClass, evaluatedAt, recordVerify)
		return store.PanicStateRecord{}, mapTOTPError(errClass)
	}

	shieldPorts := resp.ShieldPorts
	if shieldPorts == nil {
		shieldPorts = []int{}
	}
	protectedPorts := resp.ProtectedPorts
	if protectedPorts == nil {
		protectedPorts = []int{sshPort, tunnelPort, wgPort}
	}

	checkpointID := curState.PreLockdownCheckpointID
	if !isNilInterface(s.firewall) {
		switch {
		case resp.LockdownActive:
			chkID, fwErr := s.firewall.ApplyLockdown(ctx, cleanActor, cleanProject, cleanNode, resp.RecommendedFirewallProfile, shieldPorts, sshPort)
			if fwErr != nil {
				return store.PanicStateRecord{}, fmt.Errorf("panic: firewall apply lockdown failed: %w", fwErr)
			}
			// Preserve the original pre-lockdown checkpoint across multi-step escalations (e.g. DEFCON_3 -> DEFCON_1).
			if checkpointID == "" {
				checkpointID = chkID
			}
		case curState.LockdownActive || curState.PreLockdownCheckpointID != "":
			if fwErr := s.firewall.ReleaseLockdown(ctx, cleanActor, cleanProject, cleanNode, curState.PreLockdownCheckpointID, sshPort); fwErr != nil {
				return store.PanicStateRecord{}, fmt.Errorf("panic: firewall release lockdown failed: %w", fwErr)
			}
			checkpointID = ""
		}
	} else if !resp.LockdownActive {
		checkpointID = ""
	}

	actionName := ActionLevelChanged
	switch {
	case resp.LockdownActive:
		actionName = ActionLockdownTriggered
	case curState.LockdownActive && !resp.LockdownActive:
		actionName = ActionLockdownReleased
	}

	nextState := store.PanicStateRecord{
		NodeID:                     cleanNode,
		CurrentLevel:               resp.TargetLevel,
		LockdownActive:             resp.LockdownActive,
		RecommendedFirewallProfile: resp.RecommendedFirewallProfile,
		PauseNonessentialJobs:      resp.PauseNonessentialJobs,
		FreezeAIMutations:          resp.FreezeAIMutations,
		ShieldPorts:                shieldPorts,
		ProtectedPorts:             protectedPorts,
		SSHPort:                    sshPort,
		WireGuardPort:              wgPort,
		CoreTunnelPort:             tunnelPort,
		TOTPConfigured:             true,
		LastAcceptedStep:           resp.MatchedStep,
		PreLockdownCheckpointID:    checkpointID,
		Reason:                     reason,
		UpdatedBy:                  cleanActor,
		UpdatedAt:                  evaluatedAt,
	}

	if _, err := s.store.CommitPanicTransitionTx(ctx, store.CommitPanicTransitionInput{
		State: nextState,
		Verification: store.PanicTOTPVerificationRecord{
			NodeID:      cleanNode,
			Actor:       cleanActor,
			Source:      cleanSource,
			Purpose:     PurposeVerifyTransition,
			Verified:    true,
			MatchedStep: resp.MatchedStep,
			CheckedAt:   evaluatedAt,
		},
		Action: store.PanicActionInput{
			NodeID:        cleanNode,
			Actor:         cleanActor,
			Source:        cleanSource,
			Action:        actionName,
			PreviousLevel: curState.CurrentLevel,
			TargetLevel:   resp.TargetLevel,
			Reason:        reason,
			CheckpointID:  checkpointID,
			CreatedAt:     evaluatedAt,
		},
	}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.PanicStateRecord{}, ErrTOTPReplayedCode
		}
		return store.PanicStateRecord{}, err
	}

	s.auditAction(
		ctx,
		cleanActor,
		"panic."+actionName,
		cleanNode,
		"ok",
		fmt.Sprintf("Transitioned %s from %s to %s", cleanNode, curState.CurrentLevel, resp.TargetLevel),
		map[string]any{
			"node_id":          cleanNode,
			"previous_level":   curState.CurrentLevel,
			"target_level":     resp.TargetLevel,
			"lockdown_active":  resp.LockdownActive,
			"firewall_profile": resp.RecommendedFirewallProfile,
			"checkpoint_id":    checkpointID,
		},
	)

	s.publishEvent(ctx, TopicPanicLevelChanged, fmt.Sprintf("panic:level:%s:%d", cleanNode, resp.MatchedStep), map[string]any{
		"node_id":                    cleanNode,
		"previous_level":             curState.CurrentLevel,
		"target_level":               resp.TargetLevel,
		"lockdown_active":            resp.LockdownActive,
		"recommended_firewall":       resp.RecommendedFirewallProfile,
		"pause_nonessential_jobs":    resp.PauseNonessentialJobs,
		"freeze_ai_mutations":        resp.FreezeAIMutations,
		"protected_ports":            protectedPorts,
		"pre_lockdown_checkpoint_id": checkpointID,
		"evaluated_at":               evaluatedAt,
	})
	if resp.LockdownActive {
		s.publishEvent(ctx, TopicPanicLockdownTriggered, fmt.Sprintf("panic:lockdown:%s:%d", cleanNode, resp.MatchedStep), map[string]any{
			"node_id":                    cleanNode,
			"target_level":               resp.TargetLevel,
			"recommended_firewall":       resp.RecommendedFirewallProfile,
			"shield_ports":               shieldPorts,
			"protected_ports":            protectedPorts,
			"pre_lockdown_checkpoint_id": checkpointID,
			"evaluated_at":               evaluatedAt,
		})
	}
	return nextState, nil
}

func (s *Service) recordRejectedTransition(
	ctx context.Context,
	nodeID, actor, source, prevLevel, targetLevel, reason, errClass, checkedAt string,
	insertVerification bool,
) {
	if insertVerification {
		_, _ = s.store.InsertPanicTOTPVerification(ctx, store.PanicTOTPVerificationRecord{
			NodeID:     nodeID,
			Actor:      actor,
			Source:     source,
			Purpose:    PurposeVerifyTransition,
			Verified:   false,
			ErrorClass: errClass,
			CheckedAt:  checkedAt,
		})
	}
	_, _ = s.store.AppendPanicAction(ctx, store.PanicActionInput{
		NodeID:        nodeID,
		Actor:         actor,
		Source:        source,
		Action:        ActionTransitionRejected,
		PreviousLevel: prevLevel,
		TargetLevel:   targetLevel,
		Reason:        errClass,
		CreatedAt:     checkedAt,
	})
	s.auditAction(ctx, actor, "panic.transition_rejected", nodeID, "denied", fmt.Sprintf("Rejected panic transition on %s (%s)", nodeID, errClass), map[string]any{
		"node_id":        nodeID,
		"previous_level": prevLevel,
		"target_level":   targetLevel,
		"error_class":    errClass,
	})
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}
