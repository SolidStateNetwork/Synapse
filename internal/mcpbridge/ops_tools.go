package mcpbridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (b *Bridge) handleBackup(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.backups == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	switch action {
	case "list":
		policies, err := b.backups.ListPolicies(ctx)
		if err != nil {
			return nil, sanitizeDomainErr(err, errBackupFailed)
		}
		runs, err := b.backups.ListRuns(ctx, "", defaultListLimit)
		if err != nil {
			return nil, sanitizeDomainErr(err, errBackupFailed)
		}
		if runs == nil {
			runs = []store.BackupRunRecord{}
		}
		return map[string]any{"ok": true, "action": "list", "policies": policies, "runs": runs}, nil
	case "create":
		name := defaultStr(argString(req.Arguments, "name"), "MCP Core Backup")
		id := defaultStr(argString(req.Arguments, "policy_id"), argString(req.Arguments, "backup_id"))
		if id == "" {
			id = argString(req.Arguments, "id")
		}
		if id == "" {
			base := slugify(name)
			if len(base) < 2 {
				sum := sha256.Sum256([]byte(req.ProjectID + ":" + name))
				base = "pol-" + hex.EncodeToString(sum[:4])
			}
			id = base
		}
		intervalS := defaultIntervalS
		if p, ok := argIntPtr(req.Arguments, "interval_s"); !ok {
			return nil, errInvalidArgs
		} else if p != nil {
			intervalS = int64(*p)
		}
		drillS := int64(0)
		if p, ok := argIntPtr(req.Arguments, "drill_interval_s"); !ok {
			return nil, errInvalidArgs
		} else if p != nil {
			drillS = int64(*p)
		}
		retain := defaultRetainCnt
		if p, ok := argIntPtr(req.Arguments, "retain_count"); !ok {
			return nil, errInvalidArgs
		} else if p != nil {
			retain = *p
		}
		enabled := true
		ep, ok := argBoolPtrStrict(req.Arguments, "enabled")
		if !ok {
			return nil, errInvalidArgs
		}
		if ep != nil {
			enabled = *ep
		}
		includeLexicon := false
		lp, ok := argBoolPtrStrict(req.Arguments, "include_lexicon")
		if !ok {
			return nil, errInvalidArgs
		}
		if lp != nil {
			includeLexicon = *lp
		}
		pol, err := b.backups.CreatePolicy(ctx, req.Actor, backupsvc.PolicyInput{
			ID:             id,
			Name:           name,
			Kind:           backupsvc.KindCoreArchive,
			Enabled:        enabled,
			IntervalS:      intervalS,
			DrillIntervalS: drillS,
			RetainCount:    retain,
			IncludeLexicon: includeLexicon,
		})
		if err != nil {
			return nil, sanitizeDomainErr(err, errBackupFailed)
		}
		return map[string]any{"ok": true, "action": "create", "policy": pol}, nil
	case "restore":
		runID := defaultStr(argString(req.Arguments, "run_id"), argString(req.Arguments, "backup_id"))
		if runID == "" {
			runID = argString(req.Arguments, "id")
		}
		if runID == "" {
			return nil, errInvalidArgs
		}
		drill, err := b.backups.RunRestoreDrill(ctx, req.Actor, runID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errBackupFailed)
		}
		return map[string]any{"ok": true, "action": "restore", "mode": "non_destructive_drill", "drill": drill}, nil
	case "delete":
		polID := defaultStr(argString(req.Arguments, "policy_id"), argString(req.Arguments, "backup_id"))
		if polID == "" {
			polID = argString(req.Arguments, "id")
		}
		if polID == "" {
			return nil, errInvalidArgs
		}
		if err := b.backups.DeletePolicy(ctx, req.Actor, polID); err != nil {
			return nil, sanitizeDomainErr(err, errBackupFailed)
		}
		return map[string]any{"ok": true, "action": "delete", "deleted": true, "policy_id": polID}, nil
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handleCoreFirewall(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.opsGuard == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	nodeID := defaultStr(argString(req.Arguments, "node_id"), defaultNodeID)
	switch action {
	case "inspect":
		state, err := b.opsGuard.GetFirewall(ctx, req.ProjectID, nodeID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errFirewallFailed)
		}
		return map[string]any{"ok": true, "action": "inspect", "firewall": state}, nil
	case "apply_profile":
		return b.applyFirewall(ctx, req, nodeID, "set_profile")
	case "toggle_port_shield":
		portPtr, ok := argIntPtr(req.Arguments, "port")
		if !ok || portPtr == nil {
			return nil, errInvalidArgs
		}
		enabledPtr, ok := argBoolPtrStrict(req.Arguments, "enabled")
		if !ok {
			return nil, errInvalidArgs
		}
		shieldedPtr, ok := argBoolPtrStrict(req.Arguments, "shielded")
		if !ok {
			return nil, errInvalidArgs
		}
		fwAction := "shield_port"
		if enabledPtr != nil {
			if !*enabledPtr {
				fwAction = "unshield_port"
			}
		} else if shieldedPtr != nil {
			if !*shieldedPtr {
				fwAction = "unshield_port"
			}
		} else {
			cur, err := b.opsGuard.GetFirewall(ctx, req.ProjectID, nodeID)
			if err != nil {
				return nil, sanitizeDomainErr(err, errFirewallFailed)
			}
			if slices.Contains(cur.Policy.ShieldedPorts, *portPtr) {
				fwAction = "unshield_port"
			}
		}
		return b.applyFirewall(ctx, req, nodeID, fwAction)
	case "add_ip_rule", "remove_ip_rule":
		return b.applyFirewall(ctx, req, nodeID, action)
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) handleNodeFirewall(ctx context.Context, req mcp.BridgeRequest) (any, error) {
	if b.opsGuard == nil {
		return nil, errServiceUnavailable
	}
	action := argString(req.Arguments, "action")
	nodeID := defaultStr(argString(req.Arguments, "node_id"), defaultNodeID)
	switch action {
	case "inspect":
		state, err := b.opsGuard.GetFirewall(ctx, req.ProjectID, nodeID)
		if err != nil {
			return nil, sanitizeDomainErr(err, errFirewallFailed)
		}
		return map[string]any{"ok": true, "action": "inspect", "firewall": state}, nil
	case "set_profile", "shield_port", "unshield_port", "add_ip_rule", "remove_ip_rule":
		return b.applyFirewall(ctx, req, nodeID, action)
	default:
		return nil, errUnsupportedAction
	}
}

func (b *Bridge) applyFirewall(ctx context.Context, req mcp.BridgeRequest, nodeID, fwAction string) (any, error) {
	sshPort, ok := argIntPtr(req.Arguments, "ssh_port")
	if !ok {
		return nil, errInvalidArgs
	}
	guardS, ok := argIntPtr(req.Arguments, "rollback_guard_s")
	if !ok {
		return nil, errInvalidArgs
	}
	portPtr, ok := argIntPtr(req.Arguments, "port")
	if !ok {
		return nil, errInvalidArgs
	}
	ipOrCIDR, ok := argStringStrict(req.Arguments, "ip_or_cidr")
	if !ok {
		return nil, errInvalidArgs
	}
	if ipOrCIDR == "" {
		ipOrCIDR, ok = argStringStrict(req.Arguments, "ip")
		if !ok {
			return nil, errInvalidArgs
		}
	}
	antiLockout, ok := argBoolPtrStrict(req.Arguments, "anti_lockout_active")
	if !ok {
		return nil, errInvalidArgs
	}
	in := opsguard.FirewallActionInput{
		ProjectID:         req.ProjectID,
		NodeID:            nodeID,
		Action:            fwAction,
		Profile:           argString(req.Arguments, "profile"),
		SSHPort:           sshPort,
		AntiLockoutActive: antiLockout,
		RollbackGuardS:    guardS,
		Port:              portPtr,
		IPOrCIDR:          ipOrCIDR,
		RuleAction:        argString(req.Arguments, "rule_action"),
		Protocol:          argString(req.Arguments, "protocol"),
		Note:              argString(req.Arguments, "note"),
		RuleID:            argString(req.Arguments, "rule_id"),
	}
	state, err := b.opsGuard.ApplyFirewallAction(ctx, req.Actor, in)
	if err != nil {
		return nil, sanitizeDomainErr(err, errFirewallFailed)
	}
	return map[string]any{"ok": true, "action": fwAction, "firewall": state}, nil
}
