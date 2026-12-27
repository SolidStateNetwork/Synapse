package cockpitsvc

import (
	"errors"
	"strings"
	"testing"
)

func TestLifeSupportAntiLockoutDenyList(t *testing.T) {
	protected := []string{
		"sshd", "SSHD.SERVICE", "ssh.service", "ssh@22.service",
		"sshd@127.0.0.1:22.service", "openssh-server.service", "dropbear.service",
		"dropbear@22.service", "sshd.service.service",
		"axon", "axon.service", "axon-edge.service",
		"synapse", "synapse.service", "synapse-core.service",
		"wg-quick@wg0", "wg-quick@wg0.service", "wg-quick@wg1.service",
		"proxmox-backup-proxy.service", "proxmox-backup-banner.service",
	}
	for _, unit := range protected {
		if !IsLifeSupportUnit(unit) {
			t.Errorf("expected %q to be protected by anti-lockout deny-list", unit)
		}
		for _, action := range []string{ActionReload, ActionRestart} {
			_, err := PlanServiceAction(ServiceActionPlanRequest{
				ProjectID: "default",
				NodeID:    "node-1",
				UnitName:  unit,
				Action:    action,
			})
			if !errors.Is(err, ErrAntiLockout) {
				t.Errorf("unit %q action %q: want ErrAntiLockout, got %v", unit, action, err)
			}
		}
	}
	for _, badAlias := range []string{"sshd;id", "axon$(whoami)", "synapse|cat"} {
		if _, err := ValidateUnitName(badAlias); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("expected ValidateUnitName(%q) to fail with ErrInvalidInput, got %v", badAlias, err)
		}
	}
	if IsLifeSupportUnit("nginx.service") || IsLifeSupportUnit("caddy.service") || IsLifeSupportUnit("") || IsLifeSupportUnit("bad\nunit") {
		t.Fatal("unexpected false positive in IsLifeSupportUnit")
	}
}

func TestPlanServiceActionAndValidation(t *testing.T) {
	reloadPlan, err := PlanServiceAction(ServiceActionPlanRequest{
		ProjectID: "edge-lab",
		NodeID:    "node-1",
		UnitName:  "nginx.service",
		Action:    ActionReload,
	})
	if err != nil {
		t.Fatalf("reload plan: %v", err)
	}
	if reloadPlan.AutonomyTier != AutonomyTier2 || reloadPlan.RequiresApproval || !reloadPlan.RequiresCheckpoint || len(reloadPlan.PlanSHA256) != 64 {
		t.Fatalf("unexpected reload plan: %+v", reloadPlan)
	}
	restartPlan, err := PlanServiceAction(ServiceActionPlanRequest{
		ProjectID: "edge-lab",
		NodeID:    "node-1",
		UnitName:  "nginx.service",
		Action:    ActionRestart,
	})
	if err != nil {
		t.Fatalf("restart plan: %v", err)
	}
	if restartPlan.AutonomyTier != AutonomyTier3 || !restartPlan.RequiresApproval || !restartPlan.RequiresCheckpoint {
		t.Fatalf("unexpected restart plan: %+v", restartPlan)
	}
	if reloadPlan.PlanSHA256 == restartPlan.PlanSHA256 {
		t.Fatal("expected distinct plan_sha256 for reload vs restart")
	}

	invalid := []ServiceActionPlanRequest{
		{ProjectID: "", NodeID: "node-1", UnitName: "nginx.service", Action: ActionReload},
		{ProjectID: "p1", NodeID: "../bad", UnitName: "nginx.service", Action: ActionReload},
		{ProjectID: "p1", NodeID: "node-1", UnitName: "nginx.service", Action: "stop"},
		{ProjectID: "p1", NodeID: "node-1", UnitName: "nginx", Action: ActionReload},
		{ProjectID: "p1", NodeID: "node-1", UnitName: " nginx.service", Action: ActionReload},
		{ProjectID: "p1", NodeID: "node-1", UnitName: "../nginx.service", Action: ActionReload},
		{ProjectID: "p1", NodeID: "node-1", UnitName: "-flag.service", Action: ActionReload},
		{ProjectID: "p1", NodeID: "node-1", UnitName: "nginx\x00.service", Action: ActionReload},
	}
	for _, req := range invalid {
		if _, err := PlanServiceAction(req); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("req %+v: want ErrInvalidInput, got %v", req, err)
		}
	}
}

func TestPlanPackageUpgrade(t *testing.T) {
	p1, err := PlanPackageUpgrade(UpgradePlanRequest{
		ProjectID: "edge-lab",
		NodeID:    "node-1",
		Mode:      UpgradeModeSecurityOnly,
		Packages:  []string{"openssl", "curl"},
	})
	if err != nil {
		t.Fatalf("PlanPackageUpgrade: %v", err)
	}
	if p1.RebootPolicy != RebootNever || p1.AutonomyTier != AutonomyTier3 || !p1.RequiresApproval || !p1.RequiresCheckpoint || p1.PackageCount != 2 {
		t.Fatalf("unexpected upgrade plan: %+v", p1)
	}
	// Deterministic package sorting produces identical digest.
	p2, err := PlanPackageUpgrade(UpgradePlanRequest{
		ProjectID:    "edge-lab",
		NodeID:       "node-1",
		Mode:         UpgradeModeSecurityOnly,
		RebootPolicy: RebootNever,
		Packages:     []string{"curl", "openssl"},
	})
	if err != nil || p1.PlanSHA256 != p2.PlanSHA256 {
		t.Fatalf("expected deterministic plan_sha256: %v %s vs %s", err, p1.PlanSHA256, p2.PlanSHA256)
	}
	if _, err := PlanPackageUpgrade(UpgradePlanRequest{
		ProjectID: "edge-lab", NodeID: "node-1", Mode: UpgradeModeFullMinor, RebootPolicy: RebootMaintenanceWindow,
	}); err != nil {
		t.Fatalf("full_minor maintenance_window: %v", err)
	}

	tooMany := make([]string, MaxUpgradePackages+1)
	for i := range tooMany {
		tooMany[i] = "pkg" + strings.Repeat("a", i%5+1)
	}
	badReqs := []UpgradePlanRequest{
		{ProjectID: "bad id", NodeID: "n1", Mode: UpgradeModeSecurityOnly},
		{ProjectID: "p1", NodeID: "n1", Mode: "dist_upgrade"},
		{ProjectID: "p1", NodeID: "n1", Mode: UpgradeModeSecurityOnly, RebootPolicy: "immediate"},
		{ProjectID: "p1", NodeID: "n1", Mode: UpgradeModeSecurityOnly, Packages: []string{"curl", "curl"}},
		{ProjectID: "p1", NodeID: "n1", Mode: UpgradeModeSecurityOnly, Packages: []string{"BAD;rm"}},
		{ProjectID: "p1", NodeID: "n1", Mode: UpgradeModeSecurityOnly, Packages: []string{"pkg\n"}},
		{ProjectID: "p1", NodeID: "n1", Mode: UpgradeModeSecurityOnly, Packages: tooMany},
	}
	for _, req := range badReqs {
		if _, err := PlanPackageUpgrade(req); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("bad upgrade req %+v: want ErrInvalidInput, got %v", req.Mode, err)
		}
	}
}
