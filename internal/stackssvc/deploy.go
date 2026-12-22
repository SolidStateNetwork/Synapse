package stackssvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// DeployStackInput defines inputs for DeployStack.
type DeployStackInput struct {
	StackID      string `json:"stack_id"`
	Actor        string `json:"actor"`
	AutonomyTier string `json:"autonomy_tier,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
	Compose      string `json:"compose"`
}

// DeployStack executes the strict fail-closed deployment guard order (ADR-002, ADR-004, ADR-010, INFO-01).
func (s *Service) DeployStack(ctx context.Context, in DeployStackInput) (store.CommitStackDeploymentResult, error) {
	return s.applyComposeRevision(ctx, in, "deploy", "", TopicStackDeployed)
}

// RedeployStack re-validates and re-applies the active revision (e.g. after Vault secret rotation).
func (s *Service) RedeployStack(ctx context.Context, stackID, actor, callerTier, approvalID string) (store.CommitStackDeploymentResult, error) {
	return s.redeployWithAction(ctx, stackID, actor, callerTier, approvalID, "redeploy")
}

func (s *Service) redeployWithAction(ctx context.Context, stackID, actor, callerTier, approvalID, action string) (store.CommitStackDeploymentResult, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	def, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	if def.ActiveRevisionID == "" {
		return store.CommitStackDeploymentResult{}, ErrNotFound
	}
	rev, err := s.store.GetStackRevision(ctx, cleanID, def.ActiveRevisionID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	return s.applyComposeRevision(ctx, DeployStackInput{
		StackID:      cleanID,
		Actor:        actor,
		AutonomyTier: callerTier,
		ApprovalID:   approvalID,
		Compose:      rev.ComposeText,
	}, action, "", TopicStackRedeployed)
}

// RollbackStack re-applies a historical revision atomically through the full fail-closed guard order.
func (s *Service) RollbackStack(ctx context.Context, stackID, revisionID, actor, callerTier, approvalID string) (store.CommitStackDeploymentResult, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	cleanRevID, err := validateSlug(revisionID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	rev, err := s.store.GetStackRevision(ctx, cleanID, cleanRevID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	return s.applyComposeRevision(ctx, DeployStackInput{
		StackID:      cleanID,
		Actor:        actor,
		AutonomyTier: callerTier,
		ApprovalID:   approvalID,
		Compose:      rev.ComposeText,
	}, "rollback", cleanRevID, TopicStackDeployed)
}

func (s *Service) applyComposeRevision(
	ctx context.Context,
	in DeployStackInput,
	requestedAction, targetRevisionID, outboxTopic string,
) (store.CommitStackDeploymentResult, error) {
	// 1. Validate inputs before touching Vault, module, or disk.
	stackID, err := validateSlug(in.StackID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	callerTier, err := normalizeCallerTier(in.AutonomyTier)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	if hasControl(in.ApprovalID) || strings.TrimSpace(in.Compose) == "" {
		return store.CommitStackDeploymentResult{}, ErrInvalidInput
	}
	approvalID := strings.TrimSpace(in.ApprovalID)

	// 2. Z5 module availability check.
	if !s.ModuleAvailable(ctx) {
		return store.CommitStackDeploymentResult{}, ErrModuleUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	def, err := s.store.GetStackDefinition(ctx, stackID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	policy := decodePolicy(def.PolicyJSON)

	var currentCompose, currentEnvSHA string
	if def.ActiveRevisionID != "" {
		if curRev, rerr := s.store.GetStackRevision(ctx, stackID, def.ActiveRevisionID); rerr == nil {
			currentCompose = curRev.ComposeText
			currentEnvSHA = curRev.EnvSHA256
		}
	}

	// 3. Stateless Compose validation and pre-Vault autonomy-tier check.
	var valResp ValidateComposeResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointValidateCompose, ValidateComposeRequest{
		Compose:  in.Compose,
		Filename: def.Filename,
		Policy:   policy,
	}, &valResp, s.callTimeout); err != nil {
		return store.CommitStackDeploymentResult{}, ErrModuleUnavailable
	}
	if !valResp.Valid {
		summary := summarizeValidationIssues(valResp.Issues)
		s.recordSimpleDeployment(ctx, def, resolveDeployAction(requestedAction, currentCompose), "failed", actor, callerTier, approvalID, "", summary, "validation_failed", nil, nil)
		return store.CommitStackDeploymentResult{}, fmt.Errorf("%w: %s", ErrValidationFailed, summary)
	}

	action := resolveDeployAction(requestedAction, currentCompose)
	var prePlanResp PlanRevisionResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointPlanRevision, PlanRevisionRequest{
		StackID:        stackID,
		Action:         "deploy",
		DesiredCompose: in.Compose,
		CurrentCompose: currentCompose,
		Filename:       def.Filename,
		Policy:         policy,
	}, &prePlanResp, s.callTimeout); err != nil {
		return store.CommitStackDeploymentResult{}, ErrModuleUnavailable
	}
	if !prePlanResp.Valid {
		summary := summarizeValidationIssues(prePlanResp.Issues)
		return store.CommitStackDeploymentResult{}, fmt.Errorf("%w: %s", ErrValidationFailed, summary)
	}
	preTier := prePlanResp.RequiredAutonomyTier
	if preTier == "" {
		preTier = AutonomyTier2WorkspaceJail
	}
	if valResp.HasBindMounts || valResp.HasHostPorts {
		preTier = AutonomyTier3Supervised
	}
	// Pre-Vault ADR-002 gate: block TIER_3_SUPERVISED without decrypting Vault secrets.
	if (callerTier == AutonomyTier3Supervised || preTier == AutonomyTier3Supervised) && approvalID == "" {
		s.recordSimpleDeployment(ctx, def, action, "blocked", actor, preTier, "", "", "approval required", "approval_required", nil, nil)
		return store.CommitStackDeploymentResult{}, ErrApprovalRequired
	}

	mergedEnv, secretKeys, secretBufs, err := s.resolveMergedEnv(ctx, def, valResp.ReferencedVars)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	defer func() {
		for _, b := range secretBufs {
			clear(b)
		}
	}()

	var renderResp RenderEnvResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointRenderEnv, RenderEnvRequest{
		StackID:    stackID,
		Env:        mergedEnv,
		SecretKeys: secretKeys,
	}, &renderResp, s.callTimeout); err != nil {
		return store.CommitStackDeploymentResult{}, ErrModuleUnavailable
	}

	var planResp PlanRevisionResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointPlanRevision, PlanRevisionRequest{
		StackID:          stackID,
		Action:           "deploy",
		DesiredCompose:   in.Compose,
		CurrentCompose:   currentCompose,
		DesiredEnvSHA256: renderResp.EnvSHA256,
		CurrentEnvSHA256: currentEnvSHA,
		Filename:         def.Filename,
		Policy:           policy,
	}, &planResp, s.callTimeout); err != nil {
		return store.CommitStackDeploymentResult{}, ErrModuleUnavailable
	}
	if !planResp.Valid {
		summary := summarizeValidationIssues(planResp.Issues)
		return store.CommitStackDeploymentResult{}, fmt.Errorf("%w: %s", ErrValidationFailed, summary)
	}

	requiredTier := planResp.RequiredAutonomyTier
	if requiredTier == "" {
		requiredTier = AutonomyTier2WorkspaceJail
	}
	if valResp.HasBindMounts || valResp.HasHostPorts {
		requiredTier = AutonomyTier3Supervised
	}

	// 4. Re-check ADR-002 autonomy-tier gate after env-hash diff (e.g. .env-only secret rotation).
	if (callerTier == AutonomyTier3Supervised || requiredTier == AutonomyTier3Supervised) && approvalID == "" {
		s.recordSimpleDeployment(ctx, def, action, "blocked", actor, requiredTier, "", "", "approval required", "approval_required", nil, nil)
		return store.CommitStackDeploymentResult{}, ErrApprovalRequired
	}

	// 5. Optional external Docker Engine availability check (ADR-010, N7).
	if isNilInterface(s.runtime) || !s.runtime.DockerAvailable(ctx, def.NodeID) {
		disabled, reason := "disabled", "docker_engine_unavailable"
		s.recordSimpleDeployment(ctx, def, action, "disabled", actor, requiredTier, approvalID, "", reason, "docker_engine_unavailable", &disabled, &reason)
		return store.CommitStackDeploymentResult{}, ErrDockerUnavailable
	}

	// 6. Mandatory Pre-Flight Checkpoint BEFORE any .env write or runtime apply (ADR-004).
	if isNilInterface(s.checkpoints) {
		return store.CommitStackDeploymentResult{}, ErrCheckpointFailed
	}
	envPath := filepath.Join(s.dataDir, "stacks", stackID, ".env")
	checkpointID, err := s.checkpoints.CreatePreFlightCheckpoint(
		ctx,
		def.ProjectID,
		def.NodeID,
		fmt.Sprintf("Pre-Flight Stack %s: %s", action, def.ID),
		fmt.Sprintf("Pre-flight checkpoint before %s on stack %s (%s)", action, def.ID, def.NodeID),
		[]string{def.ComposePath, envPath},
	)
	if err != nil || strings.TrimSpace(checkpointID) == "" {
		return store.CommitStackDeploymentResult{}, ErrCheckpointFailed
	}

	// 7. INFO-01: NEVER persist or log rendered_env. Stage atomically as 0600 inside 0700 jailed dir.
	stagedEnvPath, err := s.stageEnvFileAtomic(stackID, []byte(renderResp.RenderedEnv))
	renderResp.RenderedEnv = ""
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}

	// 8. Invoke injectable RuntimeRunner; fixed error_class prevents raw stdout/secret echoes.
	if err := s.runtime.ApplyStack(ctx, StackApplyRequest{
		StackID:     stackID,
		ProjectID:   def.ProjectID,
		NodeID:      def.NodeID,
		Filename:    def.Filename,
		ComposeText: in.Compose,
		EnvFilePath: stagedEnvPath,
		Action:      action,
	}); err != nil {
		s.recordSimpleDeployment(ctx, def, action, "failed", actor, requiredTier, approvalID, checkpointID, "runtime apply failed", "runtime_apply_failed", nil, nil)
		s.auditAction(ctx, actor, "stacks."+action, stackID, "error", "Stack runtime apply failed", map[string]any{
			"stack_id": stackID, "error_class": "runtime_apply_failed", "checkpoint_id": checkpointID,
		})
		return store.CommitStackDeploymentResult{}, errors.New("stacks: runtime apply failed")
	}

	// 9. Atomic SQLite commit + hash-chained audit + durable outbox event.
	depID, err := generateID("dep")
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	nowStr := stamp(s.clock())
	statusDeployed, reasonOK := "deployed", "ok"
	commitIn := store.CommitStackDeploymentInput{
		StackID:       stackID,
		CurrentStatus: &statusDeployed,
		StatusReason:  &reasonOK,
		Deployment: store.StackDeploymentRecord{
			ID:           depID,
			RevisionID:   def.ActiveRevisionID,
			Action:       action,
			Status:       "succeeded",
			Actor:        actor,
			AutonomyTier: requiredTier,
			ApprovalID:   approvalID,
			CheckpointID: checkpointID,
			EnvChanged:   planResp.EnvChanged,
			Summary:      scrubText(planResp.Summary, s.knownSecretsForScrub(ctx, def.ProjectID, stackID)),
			CreatedAt:    nowStr,
		},
		UpdatedAt: nowStr,
	}
	switch {
	case requestedAction == "deploy":
		revID, rerr := generateID("rev")
		if rerr != nil {
			return store.CommitStackDeploymentResult{}, rerr
		}
		commitIn.InsertRevision = &store.StackRevisionRecord{
			ID:                   revID,
			ComposeText:          in.Compose,
			NormalizedSHA256:     valResp.NormalizedSHA256,
			EnvSHA256:            renderResp.EnvSHA256,
			EnvScrubbedPreview:   renderResp.ScrubbedPreview,
			InjectedSecretKeys:   renderResp.InjectedSecretKeys,
			RequiredAutonomyTier: requiredTier,
			CreatedBy:            actor,
			CreatedAt:            nowStr,
		}
		commitIn.ActiveRevisionID = &revID
	case requestedAction == "rollback" && targetRevisionID != "":
		commitIn.ActiveRevisionID = &targetRevisionID
		commitIn.Deployment.RevisionID = targetRevisionID
	}

	res, err := s.store.CommitStackDeploymentTx(ctx, commitIn)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	s.auditAction(ctx, actor, "stacks."+action, stackID, "ok", "Stack "+action+" succeeded", map[string]any{
		"stack_id": stackID, "revision_id": res.Deployment.RevisionID, "checkpoint_id": checkpointID, "env_changed": planResp.EnvChanged,
	})
	s.publishEvent(ctx, outboxTopic, "stacks:"+stackID+":"+depID, map[string]any{
		"stack_id": stackID, "project_id": def.ProjectID, "node_id": def.NodeID, "action": action, "revision_id": res.Deployment.RevisionID, "checkpoint_id": checkpointID,
	})
	return res, nil
}

// RemoveStack removes a stack after TIER_3 approval, checkpoint, runtime removal, and .env unlink.
func (s *Service) RemoveStack(ctx context.Context, stackID, actor, callerTier, approvalID string) (store.CommitStackDeploymentResult, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	if _, err := normalizeCallerTier(callerTier); err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	if hasControl(approvalID) {
		return store.CommitStackDeploymentResult{}, ErrInvalidInput
	}
	cleanApproval := strings.TrimSpace(approvalID)
	if !s.ModuleAvailable(ctx) {
		return store.CommitStackDeploymentResult{}, ErrModuleUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	def, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	if cleanApproval == "" {
		s.recordSimpleDeployment(ctx, def, "remove", "blocked", cleanActor, AutonomyTier3Supervised, "", "", "approval required", "approval_required", nil, nil)
		return store.CommitStackDeploymentResult{}, ErrApprovalRequired
	}
	if isNilInterface(s.runtime) || !s.runtime.DockerAvailable(ctx, def.NodeID) {
		disabled, reason := "disabled", "docker_engine_unavailable"
		s.recordSimpleDeployment(ctx, def, "remove", "disabled", cleanActor, AutonomyTier3Supervised, cleanApproval, "", reason, "docker_engine_unavailable", &disabled, &reason)
		return store.CommitStackDeploymentResult{}, ErrDockerUnavailable
	}
	if isNilInterface(s.checkpoints) {
		return store.CommitStackDeploymentResult{}, ErrCheckpointFailed
	}
	checkpointID, err := s.checkpoints.CreatePreFlightCheckpoint(
		ctx,
		def.ProjectID,
		def.NodeID,
		fmt.Sprintf("Pre-Flight Stack remove: %s", def.ID),
		fmt.Sprintf("Pre-flight checkpoint before removing stack %s", def.ID),
		[]string{def.ComposePath},
	)
	if err != nil || strings.TrimSpace(checkpointID) == "" {
		return store.CommitStackDeploymentResult{}, ErrCheckpointFailed
	}
	if err := s.runtime.RemoveStack(ctx, def.NodeID, cleanID); err != nil {
		s.recordSimpleDeployment(ctx, def, "remove", "failed", cleanActor, AutonomyTier3Supervised, cleanApproval, checkpointID, "runtime remove failed", "runtime_remove_failed", nil, nil)
		return store.CommitStackDeploymentResult{}, errors.New("stacks: runtime remove failed")
	}
	_ = s.unlinkEnvFileJailed(cleanID)

	depID, err := generateID("dep")
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	nowStr := stamp(s.clock())
	emptyRev, statusRemoved, reasonRemoved := "", "removed", "removed"
	res, err := s.store.CommitStackDeploymentTx(ctx, store.CommitStackDeploymentInput{
		StackID:          cleanID,
		ActiveRevisionID: &emptyRev,
		CurrentStatus:    &statusRemoved,
		StatusReason:     &reasonRemoved,
		Deployment: store.StackDeploymentRecord{
			ID:           depID,
			RevisionID:   def.ActiveRevisionID,
			Action:       "remove",
			Status:       "succeeded",
			Actor:        cleanActor,
			AutonomyTier: AutonomyTier3Supervised,
			ApprovalID:   cleanApproval,
			CheckpointID: checkpointID,
			Summary:      "stack removed",
			CreatedAt:    nowStr,
		},
		UpdatedAt: nowStr,
	})
	if err != nil {
		return store.CommitStackDeploymentResult{}, err
	}
	s.auditAction(ctx, cleanActor, "stacks.removed", cleanID, "ok", "Stack removed", map[string]any{
		"stack_id": cleanID, "checkpoint_id": checkpointID,
	})
	s.publishEvent(ctx, TopicStackRemoved, "stacks:"+cleanID+":"+depID, map[string]any{
		"stack_id": cleanID, "project_id": def.ProjectID, "node_id": def.NodeID, "checkpoint_id": checkpointID,
	})
	return res, nil
}
