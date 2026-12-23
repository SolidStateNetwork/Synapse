package deploysvc

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// ManualRollbackInput defines parameters for ManualRollback (1-click rollback).
type ManualRollbackInput struct {
	PipelineID      string `json:"pipeline_id"`
	TargetReleaseID string `json:"target_release_id,omitempty"`
	Actor           string `json:"actor"`
	AutonomyTier    string `json:"autonomy_tier,omitempty"`
	ApprovalID      string `json:"approval_id,omitempty"`
	Reason          string `json:"reason,omitempty"`
	VerifyCanary    bool   `json:"verify_canary,omitempty"`
}

func (s *Service) finishFailedOrRollback(
	ctx context.Context,
	pipe store.DeployPipelineRecord,
	rel store.DeployReleaseRecord,
	canaryRec *store.DeployCanaryCheckRecord,
	prevBaseline *ReleaseBaseline,
	rollbackNodes []string,
	triggerKind, reason, approvalID, checkpointID, actor string,
) (store.CommitDeployOutcomeResult, error) {
	nowStr := stamp(s.clock())
	rel.UpdatedAt = nowStr
	if !pipe.AutoRollback || prevBaseline == nil {
		rel.Status, rel.ErrorClass = "failed", reason
		statusFail := "failed"
		res, cerr := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID, InsertRelease: &rel, InsertCanaryCheck: canaryRec,
			CurrentStatus: &statusFail, StatusReason: &reason, UpdatedAt: nowStr,
		})
		if cerr != nil {
			return store.CommitDeployOutcomeResult{}, cerr
		}
		s.publishEvent(ctx, TopicDeployFailed, "deploy:"+pipe.ID+":"+rel.ID+":failed", map[string]any{
			"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "release_id": rel.ID, "error_class": reason,
		})
		return res, nil
	}

	rbID, _ := generateID("rb")
	rbErr := s.applier.ApplyRelease(ctx, TargetApplyRequest{
		PipelineID: pipe.ID, ProjectID: pipe.ProjectID, Environment: pipe.Environment,
		ReleaseID: prevBaseline.ReleaseID, Stage: "rollback", ArtifactRef: prevBaseline.ArtifactRef,
		ArtifactSHA256: prevBaseline.ArtifactSHA256, TargetNodes: rollbackNodes, IsRollback: true,
	})
	if rbErr != nil {
		rel.Status, rel.ErrorClass = "failed", "rollback_apply_failed"
		statusFail, reasonFail := "failed", "rollback_apply_failed"
		rbRec := &store.DeployRollbackRecord{
			ID: rbID, PipelineID: pipe.ID, FromReleaseID: rel.ID, ToReleaseID: prevBaseline.ReleaseID,
			ToArtifactSHA256: prevBaseline.ArtifactSHA256, TriggerKind: triggerKind, Reason: reason,
			CheckpointID: checkpointID, ApprovalID: approvalID, Actor: actor, Status: "failed",
			ErrorClass: "rollback_apply_failed", CreatedAt: nowStr,
		}
		res, _ := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID, InsertRelease: &rel, InsertCanaryCheck: canaryRec, InsertRollback: rbRec,
			CurrentStatus: &statusFail, StatusReason: &reasonFail, UpdatedAt: nowStr,
		})
		s.auditAction(ctx, actor, TopicDeployFailed, pipe.ID, "error", "Automatic rollback failed", map[string]any{
			"pipeline_id": pipe.ID, "release_id": rel.ID, "error_class": "rollback_apply_failed",
		})
		s.publishEvent(ctx, TopicDeployFailed, "deploy:"+pipe.ID+":"+rel.ID+":rb_failed", map[string]any{
			"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "release_id": rel.ID, "error_class": "rollback_apply_failed",
		})
		return res, ErrRollbackFailed
	}

	rel.Status, rel.ErrorClass = "rolled_back", reason
	statusRB := "rolled_back"
	lkgID := prevBaseline.ReleaseID
	rbRec := &store.DeployRollbackRecord{
		ID: rbID, PipelineID: pipe.ID, FromReleaseID: rel.ID, ToReleaseID: lkgID,
		ToArtifactSHA256: prevBaseline.ArtifactSHA256, TriggerKind: triggerKind, Reason: reason,
		CheckpointID: checkpointID, ApprovalID: approvalID, Actor: actor, Status: "succeeded", CreatedAt: nowStr,
	}
	res, cerr := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
		PipelineID: pipe.ID, InsertRelease: &rel, InsertCanaryCheck: canaryRec, InsertRollback: rbRec,
		ActiveReleaseID: &lkgID, LastKnownGoodReleaseID: &lkgID, CurrentStatus: &statusRB, StatusReason: &reason, UpdatedAt: nowStr,
	})
	if cerr != nil {
		return store.CommitDeployOutcomeResult{}, cerr
	}
	s.auditAction(ctx, actor, TopicDeployRolledBack, pipe.ID, "ok", "Automatic rollback succeeded", map[string]any{
		"pipeline_id": pipe.ID, "from_release_id": rel.ID, "to_release_id": lkgID, "trigger_kind": triggerKind,
	})
	s.publishEvent(ctx, TopicDeployRolledBack, "deploy:"+pipe.ID+":"+rbID, map[string]any{
		"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "from_release_id": rel.ID, "to_release_id": lkgID, "trigger_kind": triggerKind,
	})
	return res, nil
}

// ManualRollback performs a 1-click rollback to TargetReleaseID or the pipeline's last_known_good_release_id.
func (s *Service) ManualRollback(ctx context.Context, in ManualRollbackInput) (store.CommitDeployOutcomeResult, error) {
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
	if hasControl(in.ApprovalID) || hasControl(in.Reason) || utf8.RuneCountInString(in.Reason) > maxReasonRunes {
		return store.CommitDeployOutcomeResult{}, ErrInvalidInput
	}
	approvalID := strings.TrimSpace(in.ApprovalID)
	if in.TargetReleaseID != "" {
		if _, err := validateSlug(in.TargetReleaseID); err != nil {
			return store.CommitDeployOutcomeResult{}, err
		}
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
	targetID := in.TargetReleaseID
	if targetID == "" {
		targetID = pipe.LastKnownGoodReleaseID
	}
	if targetID == "" {
		return store.CommitDeployOutcomeResult{}, ErrNoRollbackBaseline
	}
	targetRel, err := s.store.GetDeployRelease(ctx, pipe.ID, targetID)
	if err != nil {
		if in.TargetReleaseID == "" {
			return store.CommitDeployOutcomeResult{}, ErrNoRollbackBaseline
		}
		return store.CommitDeployOutcomeResult{}, err
	}

	requireApproval := callerTier == AutonomyTier3Supervised || pipe.Environment == "prod" || len(pipe.TargetNodes) > 1 || pipe.Strategy == "all_at_once"
	if requireApproval && approvalID == "" {
		return store.CommitDeployOutcomeResult{}, ErrApprovalRequired
	}
	if isNilInterface(s.applier) || !s.applier.TargetsAvailable(ctx, pipe.TargetNodes) {
		return store.CommitDeployOutcomeResult{}, ErrTargetsUnavailable
	}
	if isNilInterface(s.checkpoints) {
		return store.CommitDeployOutcomeResult{}, ErrCheckpointFailed
	}
	checkpointID, err := s.checkpoints.CreatePreFlightCheckpoint(
		ctx, pipe.ProjectID, pipe.TargetNodes[0],
		fmt.Sprintf("Pre-Flight Manual Rollback: %s", pipe.ID),
		fmt.Sprintf("Pre-flight checkpoint before rollback to %s on %s", targetRel.ID, pipe.ID),
		[]string{"deploy/" + pipe.ID + "/" + targetRel.ID},
	)
	if err != nil || strings.TrimSpace(checkpointID) == "" {
		return store.CommitDeployOutcomeResult{}, ErrCheckpointFailed
	}

	knownSecrets := s.resolveKnownProjectSecrets(ctx, pipe.ProjectID)
	cleanReason := scrubText(strings.TrimSpace(in.Reason), knownSecrets)
	if cleanReason == "" {
		cleanReason = "manual_rollback"
	}
	nowStr := stamp(s.clock())
	rbID, _ := generateID("rb")
	rbRec := &store.DeployRollbackRecord{
		ID: rbID, PipelineID: pipe.ID, FromReleaseID: pipe.ActiveReleaseID, ToReleaseID: targetRel.ID,
		ToArtifactSHA256: targetRel.ArtifactSHA256, TriggerKind: "manual", Reason: cleanReason,
		CheckpointID: checkpointID, ApprovalID: approvalID, Actor: actor, CreatedAt: nowStr,
	}

	if err := s.applier.ApplyRelease(ctx, TargetApplyRequest{
		PipelineID: pipe.ID, ProjectID: pipe.ProjectID, Environment: pipe.Environment,
		ReleaseID: targetRel.ID, Stage: "rollback", ArtifactRef: targetRel.ArtifactRef,
		ArtifactSHA256: targetRel.ArtifactSHA256, TargetNodes: pipe.TargetNodes, IsRollback: true,
	}); err != nil {
		rbRec.Status, rbRec.ErrorClass = "failed", "rollback_apply_failed"
		statusFail, reasonFail := "failed", "rollback_apply_failed"
		res, _ := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
			PipelineID: pipe.ID, InsertRollback: rbRec, CurrentStatus: &statusFail, StatusReason: &reasonFail, UpdatedAt: nowStr,
		})
		s.publishEvent(ctx, TopicDeployFailed, "deploy:"+pipe.ID+":"+rbID+":failed", map[string]any{
			"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "to_release_id": targetRel.ID, "error_class": "rollback_apply_failed",
		})
		return res, ErrRollbackFailed
	}

	var canaryRec *store.DeployCanaryCheckRecord
	if in.VerifyCanary {
		var probeResp ProbeCanaryResponse
		if perr := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointProbeCanary, ProbeCanaryRequest(decodeCanaryProbe(pipe.CanaryProbeJSON)), &probeResp, s.callTimeout); perr != nil || !probeResp.Passed {
			if perr == nil {
				chkID, _ := generateID("chk")
				canaryRec = canaryRecordFromProbe(chkID, pipe.ID, targetRel.ID, probeResp, stamp(s.clock()))
			}
			rbRec.Status, rbRec.ErrorClass = "failed", "rollback_canary_failed"
			statusFail, reasonFail := "failed", "rollback_canary_failed"
			res, _ := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
				PipelineID: pipe.ID, InsertCanaryCheck: canaryRec, InsertRollback: rbRec,
				CurrentStatus: &statusFail, StatusReason: &reasonFail, UpdatedAt: nowStr,
			})
			s.publishEvent(ctx, TopicDeployFailed, "deploy:"+pipe.ID+":"+rbID+":canary_failed", map[string]any{
				"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "to_release_id": targetRel.ID, "error_class": "rollback_canary_failed",
			})
			return res, ErrRollbackFailed
		}
		chkID, _ := generateID("chk")
		canaryRec = canaryRecordFromProbe(chkID, pipe.ID, targetRel.ID, probeResp, stamp(s.clock()))
	}

	rbRec.Status = "succeeded"
	statusRB, reasonRB := "rolled_back", "manual_rollback"
	res, err := s.store.CommitDeployOutcomeTx(ctx, store.CommitDeployOutcomeInput{
		PipelineID: pipe.ID, InsertCanaryCheck: canaryRec, InsertRollback: rbRec,
		ActiveReleaseID: &targetRel.ID, LastKnownGoodReleaseID: &targetRel.ID,
		CurrentStatus: &statusRB, StatusReason: &reasonRB, UpdatedAt: nowStr,
	})
	if err != nil {
		return store.CommitDeployOutcomeResult{}, err
	}
	s.auditAction(ctx, actor, TopicDeployRolledBack, pipe.ID, "ok", "Manual rollback succeeded", map[string]any{
		"pipeline_id": pipe.ID, "from_release_id": pipe.ActiveReleaseID, "to_release_id": targetRel.ID, "checkpoint_id": checkpointID,
	})
	s.publishEvent(ctx, TopicDeployRolledBack, "deploy:"+pipe.ID+":"+rbID, map[string]any{
		"pipeline_id": pipe.ID, "project_id": pipe.ProjectID, "from_release_id": pipe.ActiveReleaseID, "to_release_id": targetRel.ID, "trigger_kind": "manual",
	})
	return res, nil
}
