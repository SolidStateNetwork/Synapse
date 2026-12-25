package mcpbridge

import (
	"context"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/mcp"
)

// Invoke dispatches the 13 native Go domain tools and delegates all other
// unported Muscle/daemon tools to RemoteBridge (or fails closed with mcp.ErrBridgeUnavailable).
// Panic operations deliberately have zero tools or routes in this bridge.
func (b *Bridge) Invoke(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b == nil {
		return nil, mcp.ErrBridgeUnavailable
	}
	if strings.Contains(strings.ToLower(req.Tool), "panic") {
		return nil, mcp.ErrBridgeUnavailable
	}
	switch req.Tool {
	case "core_manage_backup":
		return b.handleBackup(ctx, req)
	case "core_manage_firewall":
		return b.handleCoreFirewall(ctx, req)
	case "node_firewall_control":
		return b.handleNodeFirewall(ctx, req)
	case "core_deploy_git_stack":
		return b.handleDeployGitStack(ctx, req)
	case "core_delete_git_stack":
		return b.handleDeleteGitStack(ctx, req)
	case "core_manage_domain_tls":
		return b.handleDomainTLS(ctx, req)
	case "core_intrusion_scan":
		return b.handleIntrusionScan(ctx, req)
	case "core_manage_blueprint":
		return b.handleBlueprint(ctx, req)
	case "core_manage_playbooks":
		return b.handlePlaybooks(ctx, req)
	case "core_manage_topology_bundle":
		return b.handleTopologyBundle(ctx, req)
	case "core_cluster_canary_exec":
		return b.handleClusterCanaryExec(ctx, req)
	case "core_manage_cluster_nodes":
		return b.handleClusterNodes(ctx, req)
	case "synapse_create_join_token":
		return b.handleCreateJoinToken(ctx, req)
	default:
		if b.remote != nil {
			return b.remote.Invoke(ctx, req)
		}
		return nil, mcp.ErrBridgeUnavailable
	}
}
