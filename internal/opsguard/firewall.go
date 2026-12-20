package opsguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const maxRuleNoteRunes = 240

var (
	stealthProfilePorts = []int{80, 443, 3000, 4050, 4070, 4085, 4090, 5432, 6379, 8080}
	webStdProfilePorts  = []int{3000, 4050, 4070, 4085, 4090, 5432, 6379, 8080}

	loopbackV4Prefix       = netip.MustParsePrefix("127.0.0.0/8")
	loopbackV4MappedPrefix = netip.MustParsePrefix("::ffff:127.0.0.0/104")
	loopbackV4Addr         = netip.MustParseAddr("127.0.0.1")
	loopbackV6Addr         = netip.MustParseAddr("::1")
)

// FirewallPolicyView represents the declarative firewall policy for one (project_id, node_id).
type FirewallPolicyView struct {
	ProjectID         string `json:"project_id"`
	NodeID            string `json:"node_id"`
	Profile           string `json:"profile"`
	SSHPort           int    `json:"ssh_port"`
	AntiLockoutActive bool   `json:"anti_lockout_active"`
	RollbackGuardS    int    `json:"rollback_guard_s"`
	ShieldedPorts     []int  `json:"shielded_ports"`
	UpdatedAt         string `json:"updated_at"`
}

// FirewallIPRuleView represents one validated allow/block IP or CIDR rule.
type FirewallIPRuleView struct {
	ID         string `json:"id"`
	IPOrCIDR   string `json:"ip_or_cidr"`
	RuleAction string `json:"rule_action"`
	Protocol   string `json:"protocol"`
	Port       int    `json:"port"`
	Note       string `json:"note"`
	CreatedAt  string `json:"created_at"`
}

// FirewallSummary exposes deterministic counts for a node firewall state.
type FirewallSummary struct {
	ShieldedPortsCount int `json:"shielded_ports_count"`
	IPRulesCount       int `json:"ip_rules_count"`
	AllowRulesCount    int `json:"allow_rules_count"`
	BlockRulesCount    int `json:"block_rules_count"`
}

// FirewallStateView bundles policy, IP rules, counts, and (after mutations) the pre-flight checkpoint ID.
type FirewallStateView struct {
	CheckpointID string               `json:"checkpoint_id,omitempty"`
	ProjectID    string               `json:"project_id"`
	NodeID       string               `json:"node_id"`
	Policy       FirewallPolicyView   `json:"policy"`
	IPRules      []FirewallIPRuleView `json:"ip_rules"`
	Summary      FirewallSummary      `json:"summary"`
}

// FirewallActionInput defines accepted fields for POST /api/v2/firewall.
type FirewallActionInput struct {
	ProjectID         string `json:"project_id,omitempty"`
	NodeID            string `json:"node_id,omitempty"`
	Action            string `json:"action"`
	Profile           string `json:"profile,omitempty"`
	SSHPort           *int   `json:"ssh_port,omitempty"`
	AntiLockoutActive *bool  `json:"anti_lockout_active,omitempty"`
	RollbackGuardS    *int   `json:"rollback_guard_s,omitempty"`
	Port              *int   `json:"port,omitempty"`
	IPOrCIDR          string `json:"ip_or_cidr,omitempty"`
	RuleAction        string `json:"rule_action,omitempty"`
	Protocol          string `json:"protocol,omitempty"`
	Note              string `json:"note,omitempty"`
	RuleID            string `json:"rule_id,omitempty"`
}

// GetFirewall returns the declarative firewall policy and IP rules for (projectID, nodeID).
// When SQLite has no row yet, it runs a one-time read-only legacy State.json import before returning defaults.
func (s *Service) GetFirewall(ctx context.Context, projectID, nodeID string) (FirewallStateView, error) {
	cleanProj, err := normalizeOptionalSlug(projectID, DefaultProjectID)
	if err != nil {
		return FirewallStateView{}, err
	}
	cleanNode, err := normalizeOptionalSlug(nodeID, DefaultNodeID)
	if err != nil {
		return FirewallStateView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadFirewallStateLocked(ctx, cleanProj, cleanNode)
}

func (s *Service) loadFirewallStateLocked(ctx context.Context, projectID, nodeID string) (FirewallStateView, error) {
	polRec, ruleRecs, err := s.store.GetFirewallPolicyAndRules(ctx, projectID, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		if impErr := s.importLegacyFirewallLocked(ctx, projectID, nodeID); impErr == nil {
			polRec, ruleRecs, err = s.store.GetFirewallPolicyAndRules(ctx, projectID, nodeID)
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return defaultFirewallState(projectID, nodeID, ""), nil
	}
	if err != nil {
		return FirewallStateView{}, err
	}
	return buildFirewallStateView(polRec, ruleRecs, ""), nil
}

// ApplyFirewallAction validates Anti-Lockout invariants, captures an automatic Pre-Flight Checkpoint,
// and atomically persists the updated declarative firewall policy and rules.
func (s *Service) ApplyFirewallAction(
	ctx context.Context,
	actor string,
	in FirewallActionInput,
) (FirewallStateView, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return FirewallStateView{}, err
	}
	projectID, err := normalizeOptionalSlug(in.ProjectID, DefaultProjectID)
	if err != nil {
		return FirewallStateView{}, err
	}
	nodeID, err := normalizeOptionalSlug(in.NodeID, DefaultNodeID)
	if err != nil {
		return FirewallStateView{}, err
	}
	if in.AntiLockoutActive != nil && !*in.AntiLockoutActive {
		return FirewallStateView{}, ErrSelfLockout
	}
	action := strings.TrimSpace(in.Action)
	if action == "" {
		return FirewallStateView{}, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	current, err := s.loadFirewallStateLocked(ctx, projectID, nodeID)
	if err != nil {
		return FirewallStateView{}, err
	}

	now := s.clock().UTC()
	nowStr := stamp(now)
	nextPol := current.Policy
	nextPol.ProjectID = projectID
	nextPol.NodeID = nodeID
	nextPol.AntiLockoutActive = true
	nextPol.ShieldedPorts = append([]int{}, current.Policy.ShieldedPorts...)
	nextRules := append([]FirewallIPRuleView{}, current.IPRules...)

	switch action {
	case "set_profile":
		if err := applyProfileMutation(&nextPol, nextRules, in); err != nil {
			return FirewallStateView{}, err
		}
	case "shield_port":
		if in.Port == nil || *in.Port < 1 || *in.Port > 65535 {
			return FirewallStateView{}, ErrInvalidInput
		}
		port := *in.Port
		if port == nextPol.SSHPort {
			return FirewallStateView{}, ErrSelfLockout
		}
		nextPol.ShieldedPorts = addUniqueSortedPort(nextPol.ShieldedPorts, port)
		nextPol.Profile = ProfileCustom
	case "unshield_port":
		if in.Port == nil || *in.Port < 1 || *in.Port > 65535 {
			return FirewallStateView{}, ErrInvalidInput
		}
		nextPol.ShieldedPorts = removePort(nextPol.ShieldedPorts, *in.Port)
		nextPol.Profile = ProfileCustom
	case "add_ip_rule":
		rule, rErr := s.buildValidatedIPRule(ctx, in, nextPol.SSHPort, nowStr)
		if rErr != nil {
			return FirewallStateView{}, rErr
		}
		if len(nextRules) >= store.MaxFirewallIPRulesPerNode {
			return FirewallStateView{}, ErrCapacity
		}
		nextRules = append(nextRules, rule)
	case "remove_ip_rule":
		targetID := strings.TrimSpace(in.RuleID)
		if targetID == "" || hasControlOrInvalidUTF8(in.RuleID) {
			return FirewallStateView{}, ErrInvalidInput
		}
		idx := -1
		for i, r := range nextRules {
			if r.ID == targetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return FirewallStateView{}, ErrNotFound
		}
		nextRules = append(nextRules[:idx], nextRules[idx+1:]...)
	default:
		return FirewallStateView{}, ErrInvalidInput
	}

	nextPol.UpdatedAt = nowStr
	snapBytes, err := json.Marshal(FirewallPolicySnapshot{
		Policy:  current.Policy,
		IPRules: current.IPRules,
	})
	if err != nil {
		return FirewallStateView{}, err
	}
	chkID := generateID("chk", now)
	preflight := store.CheckpointRecord{
		ID:                 chkID,
		ProjectID:          projectID,
		NodeID:             nodeID,
		Title:              "Pre-Flight Firewall Policy (" + action + ")",
		Actor:              cleanActor,
		Kind:               KindFirewallPreflight,
		Summary:            fmt.Sprintf("Declarative firewall snapshot before %s on %s/%s.", action, projectID, nodeID),
		FilesJSON:          "[]",
		ServicesJSON:       "[]",
		PolicySnapshotJSON: string(snapBytes),
		CreatedAt:          nowStr,
	}

	polRec, ruleRecs, err := policyViewToRecords(nextPol, nextRules)
	if err != nil {
		return FirewallStateView{}, err
	}
	if err := s.store.ReplaceFirewallPolicyAndRulesTx(ctx, &preflight, polRec, ruleRecs); err != nil {
		return FirewallStateView{}, err
	}
	if err := s.auditAction(
		ctx,
		cleanActor,
		"firewall."+action,
		projectID+"/"+nodeID,
		fmt.Sprintf("Applied firewall action %s on %s/%s (checkpoint %s)", action, projectID, nodeID, chkID),
		map[string]any{
			"checkpoint_id":  chkID,
			"project_id":     projectID,
			"node_id":        nodeID,
			"action":         action,
			"profile":        nextPol.Profile,
			"shielded_count": len(nextPol.ShieldedPorts),
			"ip_rules_count": len(nextRules),
		},
	); err != nil {
		return FirewallStateView{}, err
	}
	if err := s.publishEvent(
		ctx,
		TopicCheckpointCreated,
		"opsguard:checkpoint:"+chkID+":created",
		map[string]any{
			"checkpoint_id": chkID,
			"project_id":    projectID,
			"node_id":       nodeID,
			"kind":          KindFirewallPreflight,
			"created_at":    nowStr,
		},
	); err != nil {
		return FirewallStateView{}, err
	}
	if err := s.publishEvent(
		ctx,
		TopicFirewallUpdated,
		fmt.Sprintf("opsguard:firewall:%s:%s:%s", projectID, nodeID, chkID),
		map[string]any{
			"checkpoint_id":  chkID,
			"project_id":     projectID,
			"node_id":        nodeID,
			"action":         action,
			"profile":        nextPol.Profile,
			"shielded_count": len(nextPol.ShieldedPorts),
			"ip_rules_count": len(nextRules),
			"updated_at":     nowStr,
		},
	); err != nil {
		return FirewallStateView{}, err
	}
	return buildFirewallStateView(polRec, ruleRecs, chkID), nil
}
