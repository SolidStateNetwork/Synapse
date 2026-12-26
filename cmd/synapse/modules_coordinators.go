package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/statussvc"
	"github.com/SolidStateNetwork/Synapse/modules/ai"
	"github.com/SolidStateNetwork/Synapse/modules/alerts"
	"github.com/SolidStateNetwork/Synapse/modules/archive"
	"github.com/SolidStateNetwork/Synapse/modules/edge"
	"github.com/SolidStateNetwork/Synapse/modules/security"
	"github.com/SolidStateNetwork/Synapse/modules/status"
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

func initArchiveService(cfg domainServicesConfig, enabledSet map[string]bool) (*archivesvc.Service, error) {
	var caller archivesvc.ModuleCaller
	if enabledSet[archive.ModuleName] && cfg.sup != nil {
		caller = cfg.sup
	}
	return archivesvc.New(archivesvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: caller,
		Secrets:      cfg.vault,
		Subkeys:      cfg.vault,
		DataDir:      cfg.dataDir,
	})
}

func registerDomainOutboxConsumers(
	ctx context.Context,
	cfg domainServicesConfig,
	enabledSet map[string]bool,
	ssvc *statussvc.Service,
	asvc *alertsvc.Service,
	aisvcInst *aisvc.Service,
	edgeSvc *edgesvc.Service,
	secSvc *securitysvc.Service,
	archSvc *archivesvc.Service,
) error {
	if enabledSet[status.ModuleName] {
		if err := cfg.outbox.RegisterConsumer(ctx, "module:"+status.ModuleName, ssvc.HandleEvent); err != nil {
			return fmt.Errorf("register status consumer: %w", err)
		}
	}
	if enabledSet[alerts.ModuleName] {
		if err := cfg.outbox.RegisterConsumer(ctx, "module:"+alerts.ModuleName, func(c context.Context, env modulecontract.EventEnvelope) error {
			_, err := asvc.ConsumeEnvelope(c, env)
			return err
		}); err != nil {
			return fmt.Errorf("register alerts consumer: %w", err)
		}
	}
	if enabledSet[ai.ModuleName] {
		if err := cfg.outbox.RegisterConsumer(ctx, "module:"+ai.ModuleName, func(c context.Context, env modulecontract.EventEnvelope) error {
			_, err := aisvcInst.ConsumeEnvelope(c, env)
			return err
		}); err != nil {
			return fmt.Errorf("register ai consumer: %w", err)
		}
	}
	if enabledSet[edge.ModuleName] {
		if err := cfg.outbox.RegisterConsumer(ctx, "module:"+edge.ModuleName, edgeSvc.ConsumeEnvelope); err != nil {
			return fmt.Errorf("register edge consumer: %w", err)
		}
	}
	if enabledSet[security.ModuleName] {
		if err := cfg.outbox.RegisterConsumer(ctx, "module:"+security.ModuleName, secSvc.ConsumeEnvelope); err != nil {
			return fmt.Errorf("register security consumer: %w", err)
		}
	}
	if enabledSet[archive.ModuleName] {
		if err := cfg.outbox.RegisterConsumer(ctx, "module:"+archive.ModuleName, archSvc.ConsumeEnvelope); err != nil {
			return fmt.Errorf("register archive consumer: %w", err)
		}
	}
	return nil
}
