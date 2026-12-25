package mcpbridge

import (
	"context"
	"errors"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

func (b *Bridge) handleClusterCanaryExec(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if rawCmd, hasCmd := req.Arguments["command"]; hasCmd && rawCmd != nil {
		return nil, errRawShellRejected
	}
	action := argString(req.Arguments, "action")
	switch action {
	case "verify_fleet_health":
		if b.deploy == nil && b.stage6 == nil && b.nodes == nil {
			return nil, errServiceUnavailable
		}
		out := map[string]any{"ok": true, "action": "verify_fleet_health"}
		if b.nodes != nil {
			snaps := b.nodes.SnapshotNodes()
			out["live_nodes"] = snaps
			out["live_node_count"] = len(snaps)
		}
		if b.stage6 != nil {
			assigned, err := b.stage6.ListProjectNodes(ctx, req.ProjectID, defaultListLimit)
			if err != nil {
				return nil, sanitizeDomainErr(err, errStage6Failed)
			}
			out["assigned_nodes"] = assigned
		}
		if b.deploy != nil {
			pipes, err := b.deploy.ListPipelines(ctx, req.ProjectID, "", defaultListLimit)
			if err != nil {
				return nil, sanitizeDomainErr(err, errDeployFailed)
			}
			out["deploy_module_available"] = b.deploy.ModuleAvailable(ctx)
			out["pipelines"] = pipes
		}
		return out, nil
	case "canary_rollout":
		if b.deploy == nil {
			return nil, errServiceUnavailable
		}
		pipeID := argString(req.Arguments, "pipeline_id")
		artifactRef := argString(req.Arguments, "artifact_ref")
		artifactSHA := argString(req.Arguments, "artifact_sha256")
		if pipeID == "" || artifactRef == "" || artifactSHA == "" {
			return nil, errInvalidArgs
		}
		pipe, err := b.deploy.GetPipeline(ctx, pipeID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errDeployFailed)
		}
		if pipe.ProjectID != req.ProjectID {
			return nil, errProjectMismatch
		}
		approvalID, ok := argStringStrict(req.Arguments, "approval_id")
		if !ok {
			return nil, errInvalidArgs
		}
		allowSame := false
		if p, ok := argBoolPtrStrict(req.Arguments, "allow_same_digest"); !ok {
			return nil, errInvalidArgs
		} else if p != nil {
			allowSame = *p
		}
		res, err := b.deploy.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
			PipelineID:      pipeID,
			Actor:           req.Actor,
			ApprovalID:      approvalID,
			ArtifactRef:     artifactRef,
			ArtifactSHA256:  artifactSHA,
			AllowSameDigest: allowSame,
			Summary:         argString(req.Arguments, "summary"),
		})
		if err != nil {
			return nil, sanitizeDomainErr(err, errDeployFailed)
		}
		return map[string]any{"ok": true, "action": "canary_rollout", "result": res}, nil
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handleClusterNodes(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	action := argString(req.Arguments, "action")
	switch action {
	case "list":
		if b.nodes == nil && b.stage6 == nil {
			return nil, errServiceUnavailable
		}
		live := []hub.NodeSummary{}
		if b.nodes != nil {
			live = b.nodes.SnapshotNodes()
		}
		assigned := []stage6svc.ProjectNodeView{}
		if b.stage6 != nil {
			rows, err := b.stage6.ListProjectNodes(ctx, req.ProjectID, defaultListLimit)
			if err != nil {
				return nil, sanitizeDomainErr(err, errStage6Failed)
			}
			assigned = rows
		}
		return map[string]any{"ok": true, "action": "list", "live_nodes": live, "assigned_nodes": assigned}, nil
	case "assign_node":
		if b.stage6 == nil {
			return nil, errServiceUnavailable
		}
		nodeID := argString(req.Arguments, "node_id")
		if nodeID == "" {
			return nil, errInvalidArgs
		}
		approvalID, ok := argStringStrict(req.Arguments, "approval_id")
		if !ok {
			return nil, errInvalidArgs
		}
		view, err := b.stage6.AssignProjectNode(ctx, req.Actor, stage6svc.ProjectNodeInput{
			ProjectID:    req.ProjectID,
			NodeID:       nodeID,
			AutonomyTier: argString(req.Arguments, "autonomy_tier"),
			ApprovalID:   approvalID,
		})
		if err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "assign_node", "assignment": view}, nil
	case "unassign_node":
		if b.stage6 == nil {
			return nil, errServiceUnavailable
		}
		nodeID := argString(req.Arguments, "node_id")
		if nodeID == "" {
			return nil, errInvalidArgs
		}
		if err := b.stage6.UnassignProjectNode(ctx, req.Actor, req.ProjectID, nodeID); err != nil {
			return nil, sanitizeDomainErr(err, errStage6Failed)
		}
		return map[string]any{"ok": true, "action": "unassign_node", "unassigned": true, "node_id": nodeID}, nil
	case "create_join_token":
		return b.handleCreateJoinToken(ctx, req)
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handleCreateJoinToken(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.tokens == nil {
		return nil, errServiceUnavailable
	}
	ttl := 0
	if p, ok := argIntPtr(req.Arguments, "ttl_minutes"); !ok {
		return nil, errInvalidArgs
	} else if p != nil {
		ttl = *p
	}
	issued, err := b.tokens.Issue(ctx, req.Actor, projects.IssueTokenRequest{
		ProjectID:  req.ProjectID,
		Tier:       argString(req.Arguments, "tier"),
		TTLMinutes: ttl,
	})
	if err != nil {
		if errors.Is(err, projects.ErrInvalidTokenTier) || errors.Is(err, projects.ErrInvalidTokenTTL) {
			return nil, errInvalidArgs
		}
		return nil, errJoinTokenFailed
	}
	if strings.Contains(strings.ToLower(issued.EnrollmentNotice), "http://") {
		return nil, errJoinTokenFailed
	}
	return map[string]any{
		"ok":                true,
		"token":             issued.Token,
		"project_id":        issued.ProjectID,
		"tier":              issued.Tier,
		"expires_at":        issued.ExpiresAt,
		"enrollment_notice": httpsEnrollNotice,
	}, nil
}
