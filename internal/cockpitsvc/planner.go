package cockpitsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	slugRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	unitNameRe    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,127}\.service$`)
	bareAliasRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@:-]{0,127}$`)
	packageNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.+_-]{0,63}$`)
)

func isValidSlug(raw string) bool {
	if raw == "" || strings.Contains(raw, "..") || !utf8.ValidString(raw) {
		return false
	}
	return slugRe.MatchString(raw)
}

func hasControlOrInvalidUTF8(raw string) bool {
	if !utf8.ValidString(raw) {
		return true
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

// ValidateUnitName validates a systemd .service unit name without allowing paths,
// whitespace, control characters, traversal segments, or leading flags.
func ValidateUnitName(raw string) (string, error) {
	if hasControlOrInvalidUTF8(raw) {
		return "", fmt.Errorf("%w: invalid unit_name", ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return "", fmt.Errorf("%w: invalid unit_name", ErrInvalidInput)
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\`) {
		return "", fmt.Errorf("%w: invalid unit_name", ErrInvalidInput)
	}
	if !unitNameRe.MatchString(trimmed) {
		// Allow explicit, character-validated bare life-support aliases (e.g. "sshd",
		// "SSHD.SERVICE", "wg-quick@wg0") so callers receive ErrAntiLockout instead of ErrInvalidInput.
		if bareAliasRe.MatchString(trimmed) && IsLifeSupportUnit(trimmed) {
			lower := strings.ToLower(trimmed)
			if strings.HasSuffix(lower, ".service") {
				return lower, nil
			}
			return lower + ".service", nil
		}
		return "", fmt.Errorf("%w: unit_name must end with .service", ErrInvalidInput)
	}
	return trimmed, nil
}

// IsLifeSupportUnit enforces the deterministic ADR-002 life-support deny-list.
// Callers must always validate syntax via ValidateUnitName first; false does not
// imply a unit name is syntactically safe to execute.
func IsLifeSupportUnit(unitName string) bool {
	if hasControlOrInvalidUTF8(unitName) {
		return false
	}
	base := strings.ToLower(strings.TrimSpace(unitName))
	if base == "" {
		return false
	}
	for strings.HasSuffix(base, ".service") {
		base = strings.TrimSuffix(base, ".service")
	}
	switch base {
	case "ssh", "sshd", "dropbear", "axon", "synapse", "proxmox-backup-proxy":
		return true
	}
	for _, prefix := range []string{"ssh@", "sshd@", "dropbear@", "openssh", "axon", "synapse", "wg-quick@", "proxmox-backup"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

// PlanServiceAction validates a declarative reload/restart request and applies the
// non-bypassable ADR-002 anti-lockout floor, autonomy tiering, and ADR-004 checkpoint gate.
func PlanServiceAction(req ServiceActionPlanRequest) (*ServiceActionPlan, error) {
	if !isValidSlug(req.ProjectID) || !isValidSlug(req.NodeID) {
		return nil, fmt.Errorf("%w: invalid project_id or node_id", ErrInvalidInput)
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != ActionReload && action != ActionRestart {
		return nil, fmt.Errorf("%w: action must be reload or restart", ErrInvalidInput)
	}
	unit, err := ValidateUnitName(req.UnitName)
	if err != nil {
		return nil, err
	}
	if IsLifeSupportUnit(unit) {
		return nil, fmt.Errorf("%w: %s", ErrAntiLockout, unit)
	}

	tier := AutonomyTier2
	requiresApproval := false
	if action == ActionRestart {
		tier = AutonomyTier3
		requiresApproval = true
	}
	plan := &ServiceActionPlan{
		ProjectID:          req.ProjectID,
		NodeID:             req.NodeID,
		UnitName:           unit,
		Action:             action,
		LifeSupport:        false,
		AutonomyTier:       tier,
		RequiresApproval:   requiresApproval,
		RequiresCheckpoint: true,
	}
	digest, err := canonicalPlanSHA256(map[string]any{
		"kind":          "service_action",
		"project_id":    plan.ProjectID,
		"node_id":       plan.NodeID,
		"unit_name":     plan.UnitName,
		"action":        plan.Action,
		"autonomy_tier": plan.AutonomyTier,
	})
	if err != nil {
		return nil, err
	}
	plan.PlanSHA256 = digest
	return plan, nil
}

// PlanPackageUpgrade validates a declarative OS package upgrade plan.
// Every upgrade plan mandates TIER_3_SUPERVISED approval and a Pre-Flight Checkpoint.
func PlanPackageUpgrade(req UpgradePlanRequest) (*UpgradePlan, error) {
	if !isValidSlug(req.ProjectID) || !isValidSlug(req.NodeID) {
		return nil, fmt.Errorf("%w: invalid project_id or node_id", ErrInvalidInput)
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != UpgradeModeSecurityOnly && mode != UpgradeModeFullMinor {
		return nil, fmt.Errorf("%w: mode must be security_only or full_minor", ErrInvalidInput)
	}
	reboot := strings.ToLower(strings.TrimSpace(req.RebootPolicy))
	if reboot == "" {
		reboot = RebootNever
	}
	if reboot != RebootNever && reboot != RebootMaintenanceWindow {
		return nil, fmt.Errorf("%w: invalid reboot_policy", ErrInvalidInput)
	}
	if len(req.Packages) > MaxUpgradePackages {
		return nil, fmt.Errorf("%w: too many packages (max %d)", ErrInvalidInput, MaxUpgradePackages)
	}
	seen := make(map[string]struct{}, len(req.Packages))
	pkgs := make([]string, 0, len(req.Packages))
	for _, rawPkg := range req.Packages {
		if hasControlOrInvalidUTF8(rawPkg) {
			return nil, fmt.Errorf("%w: invalid package name", ErrInvalidInput)
		}
		p := strings.TrimSpace(rawPkg)
		if p == "" || p != rawPkg || strings.Contains(p, "..") || !packageNameRe.MatchString(p) {
			return nil, fmt.Errorf("%w: invalid package name", ErrInvalidInput)
		}
		if _, dup := seen[p]; dup {
			return nil, fmt.Errorf("%w: duplicate package name", ErrInvalidInput)
		}
		seen[p] = struct{}{}
		pkgs = append(pkgs, p)
	}
	slices.Sort(pkgs)

	plan := &UpgradePlan{
		ProjectID:          req.ProjectID,
		NodeID:             req.NodeID,
		Mode:               mode,
		RebootPolicy:       reboot,
		Packages:           pkgs,
		PackageCount:       len(pkgs),
		AutonomyTier:       AutonomyTier3,
		RequiresApproval:   true,
		RequiresCheckpoint: true,
	}
	digest, err := canonicalPlanSHA256(map[string]any{
		"kind":          "package_upgrade",
		"project_id":    plan.ProjectID,
		"node_id":       plan.NodeID,
		"mode":          plan.Mode,
		"reboot_policy": plan.RebootPolicy,
		"packages":      plan.Packages,
		"autonomy_tier": plan.AutonomyTier,
	})
	if err != nil {
		return nil, err
	}
	plan.PlanSHA256 = digest
	return plan, nil
}

func canonicalPlanSHA256(doc map[string]any) (string, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("cockpit: marshal plan: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
