package main

import (
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/mcpbridge"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
)

func buildMCPBridge(
	nodeHub *hub.Hub,
	domain *domainServices,
	tokIssuer *projects.TokenIssuer,
	remoteBridge mcp.MutationBridge,
) *mcpbridge.Bridge {
	cfg := mcpbridge.Config{
		Nodes:        nodeHub,
		Tokens:       tokIssuer,
		RemoteBridge: remoteBridge,
	}
	if domain != nil {
		cfg.Backups = domain.backups
		cfg.OpsGuard = domain.opsGuard
		cfg.Stacks = domain.stacks
		cfg.Deploy = domain.deploy
		cfg.Edge = domain.edge
		cfg.Security = domain.security
		cfg.Stage6 = domain.stage6
	}
	return mcpbridge.New(cfg)
}

func hasOptInModules(rawEnabled string) bool {
	for name := range parseEnabledModules(rawEnabled) {
		if name != echo.ModuleName {
			return true
		}
	}
	return false
}
