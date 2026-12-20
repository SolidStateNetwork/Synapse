package opsguard

import (
	"context"
	"encoding/json"
	"net/netip"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func applyProfileMutation(nextPol *FirewallPolicyView, rules []FirewallIPRuleView, in FirewallActionInput) error {
	profile := strings.TrimSpace(in.Profile)
	if profile != ProfileWebStandard && profile != ProfileSynapseStealth && profile != ProfileCustom {
		return ErrInvalidInput
	}
	if in.SSHPort != nil {
		if *in.SSHPort < 1 || *in.SSHPort > 65535 {
			return ErrInvalidInput
		}
		for _, r := range rules {
			if r.RuleAction == "block" && r.Port == *in.SSHPort {
				return ErrSelfLockout
			}
		}
		nextPol.SSHPort = *in.SSHPort
	}
	if in.RollbackGuardS != nil {
		if *in.RollbackGuardS < minRollbackGuardS || *in.RollbackGuardS > maxRollbackGuardS {
			return ErrInvalidInput
		}
		nextPol.RollbackGuardS = *in.RollbackGuardS
	}
	nextPol.Profile = profile
	switch profile {
	case ProfileSynapseStealth:
		nextPol.ShieldedPorts = removePort(append([]int{}, stealthProfilePorts...), nextPol.SSHPort)
	case ProfileWebStandard:
		nextPol.ShieldedPorts = removePort(append([]int{}, webStdProfilePorts...), nextPol.SSHPort)
	case ProfileCustom:
		nextPol.ShieldedPorts = sanitizePortsExcluding(nextPol.ShieldedPorts, nextPol.SSHPort)
	}
	sort.Ints(nextPol.ShieldedPorts)
	return nil
}

func (s *Service) buildValidatedIPRule(
	ctx context.Context,
	in FirewallActionInput,
	sshPort int,
	nowStr string,
) (FirewallIPRuleView, error) {
	ruleAction := strings.TrimSpace(in.RuleAction)
	if ruleAction != "allow" && ruleAction != "block" {
		return FirewallIPRuleView{}, ErrInvalidInput
	}
	canonicalIP, err := parseAndValidateIPOrCIDR(in.IPOrCIDR, ruleAction)
	if err != nil {
		return FirewallIPRuleView{}, err
	}
	protocol := strings.TrimSpace(in.Protocol)
	if protocol == "" {
		protocol = "tcp"
	}
	if protocol != "tcp" && protocol != "udp" && protocol != "any" {
		return FirewallIPRuleView{}, ErrInvalidInput
	}
	port := 0
	if in.Port != nil {
		if *in.Port < 0 || *in.Port > 65535 {
			return FirewallIPRuleView{}, ErrInvalidInput
		}
		port = *in.Port
	}
	if ruleAction == "block" && port == sshPort {
		return FirewallIPRuleView{}, ErrSelfLockout
	}
	if !utf8.ValidString(in.Note) || utf8.RuneCountInString(in.Note) > maxRuleNoteRunes {
		return FirewallIPRuleView{}, ErrInvalidInput
	}
	note := scrubText(strings.TrimSpace(in.Note), s.resolveKnownSecrets(ctx))
	ruleID := strings.TrimSpace(in.RuleID)
	if ruleID == "" {
		ruleID = generateID("fwr", s.clock())
	} else if err := ValidateSlugID(ruleID); err != nil {
		return FirewallIPRuleView{}, err
	}
	return FirewallIPRuleView{
		ID:         ruleID,
		IPOrCIDR:   canonicalIP,
		RuleAction: ruleAction,
		Protocol:   protocol,
		Port:       port,
		Note:       note,
		CreatedAt:  nowStr,
	}, nil
}

// parseAndValidateIPOrCIDR validates IPv4/IPv6 addresses or CIDR prefixes using net/netip,
// canonicalizes prefixes via Masked(), and deterministically blocks self-lockout targets (ADR-002).
func parseAndValidateIPOrCIDR(raw, ruleAction string) (string, error) {
	if hasControlOrInvalidUTF8(raw) {
		return "", ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "%") {
		return "", ErrInvalidInput
	}
	if strings.Contains(trimmed, "/") {
		prefix, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return "", ErrInvalidInput
		}
		masked := prefix.Masked()
		if ruleAction == "block" && isLockoutPrefix(masked) {
			return "", ErrSelfLockout
		}
		return masked.String(), nil
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || addr.Zone() != "" {
		return "", ErrInvalidInput
	}
	if ruleAction == "block" && isLockoutAddr(addr) {
		return "", ErrSelfLockout
	}
	return addr.String(), nil
}

func isLockoutAddr(addr netip.Addr) bool {
	unmapped := addr.Unmap()
	return addr.IsUnspecified() || unmapped.IsUnspecified() || addr.IsLoopback() || unmapped.IsLoopback()
}

func isLockoutPrefix(prefix netip.Prefix) bool {
	if prefix.Bits() == 0 {
		return true
	}
	addr := prefix.Addr()
	if isLockoutAddr(addr) {
		return true
	}
	return prefix.Overlaps(loopbackV4Prefix) ||
		prefix.Overlaps(loopbackV4MappedPrefix) ||
		prefix.Contains(loopbackV4Addr) ||
		prefix.Contains(loopbackV6Addr)
}

func validateAndBuildSnapshotRecords(
	projectID, nodeID string,
	snap FirewallPolicySnapshot,
	updatedAt string,
) (store.FirewallPolicyRecord, []store.FirewallIPRuleRecord, error) {
	pol := snap.Policy
	if !pol.AntiLockoutActive {
		return store.FirewallPolicyRecord{}, nil, ErrSelfLockout
	}
	if pol.Profile != ProfileWebStandard && pol.Profile != ProfileSynapseStealth && pol.Profile != ProfileCustom {
		return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
	}
	if pol.SSHPort < 1 || pol.SSHPort > 65535 {
		return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
	}
	if pol.RollbackGuardS < minRollbackGuardS || pol.RollbackGuardS > maxRollbackGuardS {
		return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
	}
	for _, p := range pol.ShieldedPorts {
		if p < 1 || p > 65535 {
			return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
		}
		if p == pol.SSHPort {
			return store.FirewallPolicyRecord{}, nil, ErrSelfLockout
		}
	}
	if len(snap.IPRules) > store.MaxFirewallIPRulesPerNode {
		return store.FirewallPolicyRecord{}, nil, ErrCapacity
	}
	cleanPol := FirewallPolicyView{
		ProjectID:         projectID,
		NodeID:            nodeID,
		Profile:           pol.Profile,
		SSHPort:           pol.SSHPort,
		AntiLockoutActive: true,
		RollbackGuardS:    pol.RollbackGuardS,
		ShieldedPorts:     sanitizePortsExcluding(pol.ShieldedPorts, pol.SSHPort),
		UpdatedAt:         updatedAt,
	}
	cleanRules := make([]FirewallIPRuleView, 0, len(snap.IPRules))
	for _, r := range snap.IPRules {
		if r.RuleAction != "allow" && r.RuleAction != "block" {
			return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
		}
		canonical, err := parseAndValidateIPOrCIDR(r.IPOrCIDR, r.RuleAction)
		if err != nil {
			return store.FirewallPolicyRecord{}, nil, err
		}
		if r.Protocol != "tcp" && r.Protocol != "udp" && r.Protocol != "any" {
			return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
		}
		if r.Port < 0 || r.Port > 65535 {
			return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
		}
		if r.RuleAction == "block" && r.Port == pol.SSHPort {
			return store.FirewallPolicyRecord{}, nil, ErrSelfLockout
		}
		if strings.TrimSpace(r.ID) == "" {
			return store.FirewallPolicyRecord{}, nil, ErrInvalidInput
		}
		cleanRules = append(cleanRules, FirewallIPRuleView{
			ID:         r.ID,
			IPOrCIDR:   canonical,
			RuleAction: r.RuleAction,
			Protocol:   r.Protocol,
			Port:       r.Port,
			Note:       r.Note,
			CreatedAt:  r.CreatedAt,
		})
	}
	return policyViewToRecords(cleanPol, cleanRules)
}

func policyViewToRecords(
	pol FirewallPolicyView,
	rules []FirewallIPRuleView,
) (store.FirewallPolicyRecord, []store.FirewallIPRuleRecord, error) {
	ports := pol.ShieldedPorts
	if ports == nil {
		ports = []int{}
	}
	portsBytes, err := json.Marshal(ports)
	if err != nil {
		return store.FirewallPolicyRecord{}, nil, err
	}
	polRec := store.FirewallPolicyRecord{
		ProjectID:         pol.ProjectID,
		NodeID:            pol.NodeID,
		Profile:           pol.Profile,
		SSHPort:           pol.SSHPort,
		AntiLockoutActive: true,
		RollbackGuardS:    pol.RollbackGuardS,
		ShieldedPortsJSON: string(portsBytes),
		UpdatedAt:         pol.UpdatedAt,
	}
	ruleRecs := make([]store.FirewallIPRuleRecord, 0, len(rules))
	for _, r := range rules {
		ruleRecs = append(ruleRecs, store.FirewallIPRuleRecord{
			ID:         r.ID,
			ProjectID:  pol.ProjectID,
			NodeID:     pol.NodeID,
			IPOrCIDR:   r.IPOrCIDR,
			RuleAction: r.RuleAction,
			Protocol:   r.Protocol,
			Port:       r.Port,
			Note:       r.Note,
			CreatedAt:  r.CreatedAt,
		})
	}
	return polRec, ruleRecs, nil
}

func defaultFirewallState(projectID, nodeID, checkpointID string) FirewallStateView {
	pol := FirewallPolicyView{
		ProjectID:         projectID,
		NodeID:            nodeID,
		Profile:           ProfileWebStandard,
		SSHPort:           defaultSSHPort,
		AntiLockoutActive: true,
		RollbackGuardS:    defaultRollbackGuardS,
		ShieldedPorts:     []int{},
		UpdatedAt:         "",
	}
	return FirewallStateView{
		CheckpointID: checkpointID,
		ProjectID:    projectID,
		NodeID:       nodeID,
		Policy:       pol,
		IPRules:      []FirewallIPRuleView{},
		Summary:      FirewallSummary{},
	}
}

func buildFirewallStateView(
	polRec store.FirewallPolicyRecord,
	ruleRecs []store.FirewallIPRuleRecord,
	checkpointID string,
) FirewallStateView {
	ports := []int{}
	if strings.TrimSpace(polRec.ShieldedPortsJSON) != "" {
		var decoded []int
		if json.Unmarshal([]byte(polRec.ShieldedPortsJSON), &decoded) == nil && decoded != nil {
			ports = decoded
		}
	}
	rules := make([]FirewallIPRuleView, 0, len(ruleRecs))
	allowCnt, blockCnt := 0, 0
	for _, r := range ruleRecs {
		rules = append(rules, FirewallIPRuleView{
			ID:         r.ID,
			IPOrCIDR:   r.IPOrCIDR,
			RuleAction: r.RuleAction,
			Protocol:   r.Protocol,
			Port:       r.Port,
			Note:       r.Note,
			CreatedAt:  r.CreatedAt,
		})
		if r.RuleAction == "allow" {
			allowCnt++
		} else if r.RuleAction == "block" {
			blockCnt++
		}
	}
	return FirewallStateView{
		CheckpointID: checkpointID,
		ProjectID:    polRec.ProjectID,
		NodeID:       polRec.NodeID,
		Policy: FirewallPolicyView{
			ProjectID:         polRec.ProjectID,
			NodeID:            polRec.NodeID,
			Profile:           polRec.Profile,
			SSHPort:           polRec.SSHPort,
			AntiLockoutActive: polRec.AntiLockoutActive,
			RollbackGuardS:    polRec.RollbackGuardS,
			ShieldedPorts:     ports,
			UpdatedAt:         polRec.UpdatedAt,
		},
		IPRules: rules,
		Summary: FirewallSummary{
			ShieldedPortsCount: len(ports),
			IPRulesCount:       len(rules),
			AllowRulesCount:    allowCnt,
			BlockRulesCount:    blockCnt,
		},
	}
}

func addUniqueSortedPort(ports []int, port int) []int {
	for _, p := range ports {
		if p == port {
			return ports
		}
	}
	out := append(append([]int{}, ports...), port)
	sort.Ints(out)
	return out
}

func removePort(ports []int, target int) []int {
	out := make([]int, 0, len(ports))
	for _, p := range ports {
		if p != target {
			out = append(out, p)
		}
	}
	return out
}

func sanitizePortsExcluding(ports []int, exclude int) []int {
	seen := make(map[int]bool, len(ports))
	out := make([]int, 0, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 || p == exclude || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}
