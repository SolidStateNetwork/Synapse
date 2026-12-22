package main

import (
	"context"
	"slices"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
)

type opsguardFirewallCoordinator struct {
	og *opsguard.Service
}

func (c *opsguardFirewallCoordinator) ApplyLockdown(
	ctx context.Context,
	actor, projectID, nodeID, profile string,
	shieldPorts []int,
	sshPort int,
) (string, error) {
	ssh := sshPort
	if ssh <= 0 {
		ssh = panicsvc.DefaultSSHPort
	}
	view, err := c.og.ApplyFirewallAction(ctx, actor, opsguard.FirewallActionInput{
		ProjectID: projectID,
		NodeID:    nodeID,
		Action:    "set_profile",
		Profile:   profile,
		SSHPort:   &ssh,
	})
	if err != nil {
		return "", err
	}
	preLockdownCheckpointID := view.CheckpointID
	for _, p := range shieldPorts {
		if p < 1 || p > 65535 || p == ssh || slices.Contains(view.Policy.ShieldedPorts, p) {
			continue
		}
		port := p
		updated, sErr := c.og.ApplyFirewallAction(ctx, actor, opsguard.FirewallActionInput{
			ProjectID: projectID,
			NodeID:    nodeID,
			Action:    "shield_port",
			Port:      &port,
		})
		if sErr != nil {
			return "", sErr
		}
		view = updated
	}
	return preLockdownCheckpointID, nil
}

func (c *opsguardFirewallCoordinator) ReleaseLockdown(
	ctx context.Context,
	actor, projectID, nodeID, checkpointID string,
	sshPort int,
) error {
	if trimmed := strings.TrimSpace(checkpointID); trimmed != "" {
		_, _, err := c.og.RollbackCheckpoint(ctx, actor, trimmed)
		return err
	}
	ssh := sshPort
	if ssh <= 0 {
		ssh = panicsvc.DefaultSSHPort
	}
	_, err := c.og.ApplyFirewallAction(ctx, actor, opsguard.FirewallActionInput{
		ProjectID: projectID,
		NodeID:    nodeID,
		Action:    "set_profile",
		Profile:   opsguard.ProfileWebStandard,
		SSHPort:   &ssh,
	})
	return err
}

// opsguardCheckpointCoordinator records declarative Pre-Flight Checkpoints for stack
// mutations using opsguard.KindManual (matching 0011_p6c_checkpoints_firewall.sql; zero rollback_cmd).
type opsguardCheckpointCoordinator struct {
	og *opsguard.Service
}

func (c *opsguardCheckpointCoordinator) CreatePreFlightCheckpoint(
	ctx context.Context,
	projectID, nodeID, title, summary string,
	files []string,
) (string, error) {
	if c == nil || c.og == nil {
		return "", stackssvc.ErrCheckpointFailed
	}
	cp, err := c.og.CreateCheckpoint(ctx, "stackssvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID,
		NodeID:    nodeID,
		Title:     title,
		Kind:      opsguard.KindManual,
		Summary:   summary,
		Files:     files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}
