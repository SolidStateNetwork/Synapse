package deploysvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// ExecuteRolloutInput defines parameters for ExecuteRollout.
type ExecuteRolloutInput struct {
	PipelineID        string            `json:"pipeline_id"`
	Actor             string            `json:"actor"`
	AutonomyTier      string            `json:"autonomy_tier,omitempty"`
	ApprovalID        string            `json:"approval_id,omitempty"`
	ArtifactRef       string            `json:"artifact_ref"`
	ArtifactSHA256    string            `json:"artifact_sha256"`
	AllowSameDigest   bool              `json:"allow_same_digest,omitempty"`
	Summary           string            `json:"summary,omitempty"`
	DesiredTopology   *TopologyBundle   `json:"desired_topology,omitempty"`
	CurrentServices   []TopologyService `json:"current_services,omitempty"`
	CurrentCartridges []string          `json:"current_cartridges,omitempty"`
	CurrentRoutes     []TopologyRoute   `json:"current_routes,omitempty"`
}

func decodeCanaryProbe(raw string) CanaryProbeSpec {
	var spec CanaryProbeSpec
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &spec)
	}
	return spec
}

func summarizeValidationIssues(issues []ValidationIssue) string {
	codes := make([]string, 0, len(issues))
	seen := map[string]bool{}
	for _, iss := range issues {
		if iss.Severity == "error" && !seen[iss.Code] {
			seen[iss.Code] = true
			codes = append(codes, iss.Code)
		}
	}
	if len(codes) == 0 {
		return "validation_failed"
	}
	sort.Strings(codes)
	return strings.Join(codes, ",")
}

func canaryRecordFromProbe(chkID, pipelineID, releaseID string, p ProbeCanaryResponse, checkedAt string) *store.DeployCanaryCheckRecord {
	return &store.DeployCanaryCheckRecord{
		ID:                   chkID,
		PipelineID:           pipelineID,
		ReleaseID:            releaseID,
		Passed:               p.Passed,
		SamplesAttempted:     p.SamplesAttempted,
		SamplesPassed:        p.SamplesPassed,
		LastStatusCode:       p.LastStatusCode,
		MaxObservedLatencyMS: p.MaxObservedLatencyMS,
		ErrorClass:           p.ErrorClass,
		RecommendRollback:    p.RecommendRollback,
		CheckedAt:            checkedAt,
	}
}

func (s *Service) evaluateRollbackWithFallback(ctx context.Context, req EvaluateRollbackRequest) EvaluateRollbackResponse {
	var resp EvaluateRollbackResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointEvaluateRollback, req, &resp, s.callTimeout); err == nil && resp.Decision != "" {
		return resp
	}
	if req.CanaryPassed && req.StageErrorClass == "" {
		return EvaluateRollbackResponse{OK: true, Decision: "promote", EmitEvent: TopicDeployCanaryPassed, Reason: "canary_healthy"}
	}
	autoRB := req.AutoRollback == nil || *req.AutoRollback
	if autoRB && req.PreviousRelease != nil && req.PreviousRelease.ReleaseID != "" && req.PreviousRelease.ReleaseID != req.ReleaseID {
		reason := req.StageErrorClass
		if reason == "" {
			reason = "auto_rollback_triggered"
		}
		return EvaluateRollbackResponse{
			OK: true, Decision: "rollback", EmitEvent: TopicDeployRolledBack, Reason: reason,
			TargetReleaseID: req.PreviousRelease.ReleaseID, TargetArtifactRef: req.PreviousRelease.ArtifactRef, TargetArtifactSHA256: req.PreviousRelease.ArtifactSHA256,
		}
	}
	return EvaluateRollbackResponse{OK: true, Decision: "fail_no_rollback", EmitEvent: TopicDeployFailed, Reason: "rollback_eval_unavailable"}
}

func (s *Service) loadBaseline(ctx context.Context, pipe store.DeployPipelineRecord) *ReleaseBaseline {
	if pipe.LastKnownGoodReleaseID == "" {
		return nil
	}
	prev, err := s.store.GetDeployRelease(ctx, pipe.ID, pipe.LastKnownGoodReleaseID)
	if err != nil {
		return nil
	}
	return &ReleaseBaseline{ReleaseID: prev.ID, ArtifactRef: prev.ArtifactRef, ArtifactSHA256: prev.ArtifactSHA256}
}

// ExecuteRollout executes the strict fail-closed canary rollout orchestration guard order.
func (s *Service) ExecuteRollout(ctx context.Context, in ExecuteRolloutInput) (store.CommitDeployOutcomeResult, error) {
	pipeID, err := validateSlug(in.PipelineID)
	if err != nil {
		return store.CommitDeployOutcomeResult{}, err
	}
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.CommitDeployOutcomeResult{}, err
	}
	callerTier, err := normalizeCallerTier(in.AutonomyTier)
	if err != nil {
		return store.CommitDeployOutcomeResult{}, err
	}
	if hasControl(in.ApprovalID) || hasControl(in.ArtifactRef) || hasControl(in.Summary) {
		return store.CommitDeployOutcomeResult{}, ErrInvalidInput
	}
	approvalID := strings.TrimSpace(in.ApprovalID)
	artifactRef := strings.TrimSpace(in.ArtifactRef)
	if artifactRef == "" || utf8.RuneCountInString(artifactRef) > maxArtifactRefLen || !sha256HexPattern.MatchString(in.ArtifactSHA256) || utf8.RuneCountInString(in.Summary) > maxSummaryRunes {
		return store.CommitDeployOutcomeResult{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return store.CommitDeployOutcomeResult{}, ErrModuleUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pipe, err := s.store.GetDeployPipeline(ctx, pipeID)
	if err != nil {
		return store.CommitDeployOutcomeResult{}, err
	}
	if pipe.CurrentStatus == "deploying" {
		return store.CommitDeployOutcomeResult{}, ErrConflict
	}
	probeSpec := decodeCanaryProbe(pipe.CanaryProbeJSON)
	prevBaseline := s.loadBaseline(ctx, pipe)
	relID, err := generateID("rel")
	if err != nil {
		return store.CommitDeployOutcomeResult{}, err
	}

	// Pass nil CanaryNodes when empty so modules/deploy auto-selects instead of rejecting empty_canary_nodes.
	var planCanary []string
	if len(pipe.CanaryNodes) > 0 {
		planCanary = pipe.CanaryNodes
	}
	var planResp PlanRolloutResponse
	if err := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointPlanRollout, PlanRolloutRequest{
		PipelineID: pipe.ID, ReleaseID: relID, Environment: pipe.Environment, Strategy: pipe.Strategy,
		ArtifactRef: artifactRef, ArtifactSHA256: in.ArtifactSHA256, TargetNodes: pipe.TargetNodes,
		CanaryNodes: planCanary, CanaryCount: pipe.CanaryCount, CanaryProbe: probeSpec,
		PreviousRelease: prevBaseline, AllowSameDigest: in.AllowSameDigest,
	}, &planResp, s.callTimeout); err != nil {
		return store.CommitDeployOutcomeResult{}, ErrModuleUnavailable
	}
	if !planResp.Valid {
		return store.CommitDeployOutcomeResult{}, fmt.Errorf("%w: %s", ErrValidationFailed, summarizeValidationIssues(planResp.Issues))
	}

	requiredTier := planResp.RequiredAutonomyTier
	if requiredTier == "" {
		requiredTier = AutonomyTier3Supervised
	}
	knownSecrets := s.resolveKnownProjectSecrets(ctx, pipe.ProjectID)
	cleanSummary := scrubText(strings.TrimSpace(in.Summary), knownSecrets)
	nowStr := stamp(s.clock())

	// Pre-subkey / pre-checkpoint ADR-002 approval gate.
	if (callerTier == AutonomyTier3Supervised || requiredTier == AutonomyTier3Supervised) && approvalID == "" {
		res, _ := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID,
			InsertRelease: &store.DeployReleaseRecord{
				ID: relID, ArtifactRef: artifactRef, ArtifactSHA256: in.ArtifactSHA256, PlanSHA256: planResp.PlanSHA256,
				Status: "blocked", AutonomyTier: AutonomyTier3Supervised, Actor: actor,
				Summary: cleanSummary, ErrorClass: "approval_required", CreatedAt: nowStr, UpdatedAt: nowStr,
			},
			UpdatedAt: nowStr,
		})
		s.auditAction(ctx, actor, "deploy.rollout.blocked", pipe.ID, "denied", "Blocked rollout lacking TIER_3 approval", map[string]any{
			"pipeline_id": pipe.ID, "release_id": relID, "error_class": "approval_required",
		})
		return res, ErrApprovalRequired
	}

	// Topology drift signature verification (fail-closed before touching targets or checkpoints).
	var topoFP string
	if pipe.RequireTopologyVerify || in.DesiredTopology != nil {
		if in.DesiredTopology == nil {
			return store.CommitDeployOutcomeResult{}, ErrTopologySignatureInvalid
		}
		drift, derr := s.VerifyTopologyDrift(ctx, pipe.ProjectID, VerifyTopologyDriftInput{
			DesiredBundle:     *in.DesiredTopology,
			CurrentServices:   in.CurrentServices,
			CurrentCartridges: in.CurrentCartridges,
			CurrentRoutes:     in.CurrentRoutes,
		})
		if derr != nil {
			return store.CommitDeployOutcomeResult{}, derr
		}
		topoFP = drift.SignerFingerprint
	}

	// Target node availability check.
	if isNilInterface(s.applier) || !s.applier.TargetsAvailable(ctx, pipe.TargetNodes) {
		statusDis, reasonDis := "disabled", "targets_unavailable"
		res, _ := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID, CurrentStatus: &statusDis, StatusReason: &reasonDis,
			InsertRelease: &store.DeployReleaseRecord{
				ID: relID, ArtifactRef: artifactRef, ArtifactSHA256: in.ArtifactSHA256, PlanSHA256: planResp.PlanSHA256,
				TopologyFingerprint: topoFP, Status: "disabled", AutonomyTier: requiredTier, ApprovalID: approvalID,
				Actor: actor, Summary: cleanSummary, ErrorClass: reasonDis, CreatedAt: nowStr, UpdatedAt: nowStr,
			},
			UpdatedAt: nowStr,
		})
		s.auditAction(ctx, actor, "deploy.rollout.disabled", pipe.ID, "error", "Target nodes unavailable", map[string]any{
			"pipeline_id": pipe.ID, "release_id": relID, "error_class": reasonDis,
		})
		return res, ErrTargetsUnavailable
	}

	// Mandatory ADR-004 Pre-Flight Checkpoint.
	if isNilInterface(s.checkpoints) {
		return store.CommitDeployOutcomeResult{}, ErrCheckpointFailed
	}
	checkpointID, err := s.checkpoints.CreatePreFlightCheckpoint(
		ctx, pipe.ProjectID, pipe.TargetNodes[0],
		fmt.Sprintf("Pre-Flight Deploy: %s", pipe.ID),
		fmt.Sprintf("Pre-flight checkpoint before release %s on pipeline %s", relID, pipe.ID),
		[]string{"deploy/" + pipe.ID + "/" + relID},
	)
	if err != nil || strings.TrimSpace(checkpointID) == "" {
		return store.CommitDeployOutcomeResult{}, ErrCheckpointFailed
	}

	_ = s.store.UpdateDeployPipelineStatus(ctx, pipe.ID, "deploying", "canary_running", nowStr)
	s.auditAction(ctx, actor, TopicDeployStarted, pipe.ID, "ok", "Canary rollout started", map[string]any{
		"pipeline_id": pipe.ID, "release_id": relID, "checkpoint_id": checkpointID, "artifact_sha256": in.ArtifactSHA256,
	})
	s.publishEvent(ctx, TopicDeployStarted, "deploy:"+pipe.ID+":"+relID+":started", map[string]any{
		"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "release_id": relID, "environment": pipe.Environment, "checkpoint_id": checkpointID,
	})

	canaryApplyErr := s.applier.ApplyRelease(ctx, TargetApplyRequest{
		PipelineID: pipe.ID, ProjectID: pipe.ProjectID, Environment: pipe.Environment,
		ReleaseID: relID, Stage: "canary_deploy", ArtifactRef: artifactRef, ArtifactSHA256: in.ArtifactSHA256,
		TargetNodes: planResp.CanaryNodes,
	})

	var canaryRec *store.DeployCanaryCheckRecord
	canaryPassed := false
	stageErrClass := ""
	if canaryApplyErr != nil {
		stageErrClass = "canary_apply_failed"
	} else {
		var probeResp ProbeCanaryResponse
		probeErr := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointProbeCanary, ProbeCanaryRequest(probeSpec), &probeResp, s.callTimeout)
		if probeErr != nil {
			stageErrClass = "canary_probe_rpc_failed"
		} else {
			chkID, _ := generateID("chk")
			canaryRec = canaryRecordFromProbe(chkID, pipe.ID, relID, probeResp, stamp(s.clock()))
			canaryPassed = probeResp.Passed
			if !probeResp.Passed {
				stageErrClass = probeResp.ErrorClass
			}
		}
	}

	autoRB := pipe.AutoRollback
	decision := s.evaluateRollbackWithFallback(ctx, EvaluateRollbackRequest{
		PipelineID: pipe.ID, ReleaseID: relID, CanaryPassed: canaryPassed,
		StageErrorClass: stageErrClass, AutoRollback: &autoRB, PreviousRelease: prevBaseline,
	})
	baseRel := store.DeployReleaseRecord{
		ID: relID, ArtifactRef: artifactRef, ArtifactSHA256: in.ArtifactSHA256, PlanSHA256: planResp.PlanSHA256,
		TopologyFingerprint: topoFP, AutonomyTier: requiredTier, ApprovalID: approvalID,
		CheckpointID: checkpointID, Actor: actor, Summary: cleanSummary, CreatedAt: nowStr, UpdatedAt: stamp(s.clock()),
	}

	switch decision.Decision {
	case "promote":
		s.publishEvent(ctx, TopicDeployCanaryPassed, "deploy:"+pipe.ID+":"+relID+":canary_passed", map[string]any{
			"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "release_id": relID, "checkpoint_id": checkpointID,
		})
		if len(planResp.RemainingNodes) > 0 {
			if ferr := s.applier.ApplyRelease(ctx, TargetApplyRequest{
				PipelineID: pipe.ID, ProjectID: pipe.ProjectID, Environment: pipe.Environment,
				ReleaseID: relID, Stage: "fleet_promote", ArtifactRef: artifactRef, ArtifactSHA256: in.ArtifactSHA256,
				TargetNodes: planResp.RemainingNodes,
			}); ferr != nil {
				return s.finishFailedOrRollback(ctx, pipe, baseRel, canaryRec, prevBaseline, pipe.TargetNodes, "auto_stage_error", "fleet_promote_failed", approvalID, checkpointID, actor)
			}
		}
		baseRel.Status = "promoted"
		statusHealthy, reasonHealthy := "healthy", "canary_healthy"
		res, cerr := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID, InsertRelease: &baseRel, InsertCanaryCheck: canaryRec,
			ActiveReleaseID: &relID, LastKnownGoodReleaseID: &relID, CurrentStatus: &statusHealthy, StatusReason: &reasonHealthy, UpdatedAt: baseRel.UpdatedAt,
		})
		if cerr != nil {
			return store.CommitDeployOutcomeResult{}, cerr
		}
		s.auditAction(ctx, actor, "deploy.rollout.promoted", pipe.ID, "ok", "Release promoted", map[string]any{
			"pipeline_id": pipe.ID, "release_id": relID, "checkpoint_id": checkpointID,
		})
		return res, nil
	case "rollback":
		triggerKind := "auto_canary"
		if canaryApplyErr != nil {
			triggerKind = "auto_stage_error"
		}
		return s.finishFailedOrRollback(ctx, pipe, baseRel, canaryRec, prevBaseline, planResp.CanaryNodes, triggerKind, decision.Reason, approvalID, checkpointID, actor)
	default:
		baseRel.Status, baseRel.ErrorClass = "failed", decision.Reason
		statusFail, reasonFail := "failed", decision.Reason
		res, cerr := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID, InsertRelease: &baseRel, InsertCanaryCheck: canaryRec,
			CurrentStatus: &statusFail, StatusReason: &reasonFail, UpdatedAt: baseRel.UpdatedAt,
		})
		if cerr != nil {
			return store.CommitDeployOutcomeResult{}, cerr
		}
		s.auditAction(ctx, actor, TopicDeployFailed, pipe.ID, "error", "Release failed without rollback", map[string]any{
			"pipeline_id": pipe.ID, "release_id": relID, "error_class": decision.Reason,
		})
		s.publishEvent(ctx, TopicDeployFailed, "deploy:"+pipe.ID+":"+relID+":failed", map[string]any{
			"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "release_id": relID, "error_class": decision.Reason,
		})
		return res, nil
	}
}
