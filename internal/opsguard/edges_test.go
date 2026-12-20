package opsguard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
)

type failingAudit struct{}

func (failingAudit) Append(context.Context, audit.EntryInput) (*audit.Entry, error) {
	return nil, errors.New("audit failure")
}

type failingOutbox struct{}

func (failingOutbox) Publish(context.Context, events.PublishInput) (*events.Event, bool, error) {
	return nil, false, errors.New("outbox failure")
}

func TestOpsGuardCoverageEdgesAndErrorPaths(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	// GetCheckpoint success + not found.
	cp, err := env.svc.CreateCheckpoint(ctx, "", CreateCheckpointInput{
		ID: "chk-get-1", ProjectID: "proj-e", NodeID: "node-1", Title: "Get test",
		Summary: "sum", Kind: KindMCPPreflight,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := env.svc.GetCheckpoint(ctx, cp.ID)
	if err != nil || got.ID != cp.ID || got.Kind != KindMCPPreflight || got.Actor != "system" {
		t.Fatalf("GetCheckpoint = (%+v, %v)", got, err)
	}
	if _, err := env.svc.GetCheckpoint(ctx, "chk-absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent GetCheckpoint = %v, want ErrNotFound", err)
	}

	// Secret sorting (different lengths and equal lengths) + multiple secrets.
	_ = env.vault.Set(ctx, PurposeProjectSecrets, "proj-e", "S1", []byte("shortsecret"))
	_ = env.vault.Set(ctx, PurposeProjectSecrets, "proj-e", "S2", []byte("muchlongersecretvalue"))
	_ = env.vault.Set(ctx, PurposeProjectSecrets, "proj-e", "S3", []byte("alpha123456"))
	_ = env.vault.Set(ctx, PurposeProjectSecrets, "proj-e", "S4", []byte("bravo123456"))
	if ks := env.svc.resolveKnownSecrets(ctx); len(ks) < 4 {
		t.Fatalf("expected >=4 known secrets, got %v", ks)
	}

	// Helper edges: truncateRunes, validateActor, normalizeOptionalSlug, addUniqueSortedPort duplicate.
	if out := truncateRunes("abcdef", 3); out != "abc" {
		t.Fatalf("truncateRunes = %q, want abc", out)
	}
	if out := truncateRunes("abc", 0); out != "" {
		t.Fatalf("truncateRunes(0) = %q, want empty", out)
	}
	if _, err := validateActor(strings.Repeat("a", maxActorLen+1)); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for overlong actor")
	}
	if _, err := validateActor("bad\nactor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for control char actor")
	}
	if _, err := normalizeOptionalSlug("bad\n", "def"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for control char slug")
	}
	if _, err := normalizeOptionalSlug("bad/slug", "def"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid slug")
	}
	if p := addUniqueSortedPort([]int{80, 443}, 80); len(p) != 2 {
		t.Fatalf("addUniqueSortedPort duplicate mutated slice: %v", p)
	}

	// Validation edges on CreateCheckpoint & ListCheckpoints.
	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "ok", ID: "bad"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for bad ID")
	}
	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "bad\n"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for control title")
	}
	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "ok", Files: []string{""}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for empty file entry")
	}
	if _, err := env.svc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "ok", Summary: strings.Repeat("s", maxCheckpointSummaryRunes+1)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for overlong summary")
	}
	if _, _, err := env.svc.ListCheckpoints(ctx, "../bad", "", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for bad project_id")
	}
	if _, _, err := env.svc.ListCheckpoints(ctx, "proj-e", "bad\nnode", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for control node_id")
	}
	if _, _, err := env.svc.ListCheckpoints(ctx, "proj-e", "BAD", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid node_id")
	}

	// Firewall validation edges.
	if _, err := env.svc.GetFirewall(ctx, "BAD", "node-1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for bad GetFirewall project_id")
	}
	if _, err := env.svc.GetFirewall(ctx, "proj-e", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for bad GetFirewall node_id")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for empty action")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "shield_port"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for missing shield port")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "unshield_port"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for missing unshield port")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "remove_ip_rule", RuleID: ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for empty rule_id")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "set_profile", Profile: ProfileCustom, SSHPort: intPtr(0)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for ssh_port=0")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "add_ip_rule", IPOrCIDR: "192.0.2.1", RuleAction: "drop"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for bad rule_action")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "add_ip_rule", IPOrCIDR: "192.0.2.1", RuleAction: "allow", Port: intPtr(70000)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for port>65535")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "add_ip_rule", IPOrCIDR: "192.0.2.1", RuleAction: "allow", Note: strings.Repeat("n", maxRuleNoteRunes+1)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for overlong note")
	}
	if _, err := env.svc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{Action: "add_ip_rule", IPOrCIDR: "192.0.2.1", RuleAction: "allow", RuleID: "BAD"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid custom rule_id")
	}

	// validateAndBuildSnapshotRecords error matrix.
	basePol := FirewallPolicyView{ProjectID: "p1", NodeID: "n1", Profile: ProfileWebStandard, SSHPort: 22, AntiLockoutActive: true, RollbackGuardS: 15, ShieldedPorts: []int{3000}}
	badSnaps := []FirewallPolicySnapshot{
		{Policy: FirewallPolicyView{ProjectID: "p1", NodeID: "n1", Profile: "bad", SSHPort: 22, AntiLockoutActive: true, RollbackGuardS: 15}},
		{Policy: FirewallPolicyView{ProjectID: "p1", NodeID: "n1", Profile: ProfileCustom, SSHPort: 0, AntiLockoutActive: true, RollbackGuardS: 15}},
		{Policy: FirewallPolicyView{ProjectID: "p1", NodeID: "n1", Profile: ProfileCustom, SSHPort: 22, AntiLockoutActive: true, RollbackGuardS: 1}},
		{Policy: FirewallPolicyView{ProjectID: "p1", NodeID: "n1", Profile: ProfileCustom, SSHPort: 22, AntiLockoutActive: true, RollbackGuardS: 15, ShieldedPorts: []int{70000}}},
		{Policy: FirewallPolicyView{ProjectID: "p1", NodeID: "n1", Profile: ProfileCustom, SSHPort: 22, AntiLockoutActive: true, RollbackGuardS: 15, ShieldedPorts: []int{22}}},
		{Policy: basePol, IPRules: []FirewallIPRuleView{{ID: "r1", IPOrCIDR: "192.0.2.1", RuleAction: "bad", Protocol: "tcp", Port: 80}}},
		{Policy: basePol, IPRules: []FirewallIPRuleView{{ID: "r1", IPOrCIDR: "bad", RuleAction: "allow", Protocol: "tcp", Port: 80}}},
		{Policy: basePol, IPRules: []FirewallIPRuleView{{ID: "r1", IPOrCIDR: "192.0.2.1", RuleAction: "allow", Protocol: "icmp", Port: 80}}},
		{Policy: basePol, IPRules: []FirewallIPRuleView{{ID: "r1", IPOrCIDR: "192.0.2.1", RuleAction: "allow", Protocol: "tcp", Port: 70000}}},
		{Policy: basePol, IPRules: []FirewallIPRuleView{{ID: "r1", IPOrCIDR: "192.0.2.1", RuleAction: "block", Protocol: "tcp", Port: 22}}},
		{Policy: basePol, IPRules: []FirewallIPRuleView{{ID: "", IPOrCIDR: "192.0.2.1", RuleAction: "allow", Protocol: "tcp", Port: 80}}},
	}
	for i, s := range badSnaps {
		if _, _, err := validateAndBuildSnapshotRecords("p1", "n1", s, "2026-12-20T00:00:00Z"); err == nil {
			t.Fatalf("badSnap[%d] unexpectedly passed", i)
		}
	}

	// Failing audit and outbox propagate cleanly.
	failAudSvc, err := New(Config{Store: env.store, Audit: failingAudit{}, Outbox: env.outbox})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := failAudSvc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "audit fail"}); err == nil {
		t.Fatal("expected audit failure error")
	}
	if _, err := failAudSvc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{ProjectID: "fa", NodeID: "n1", Action: "shield_port", Port: intPtr(8080)}); err == nil {
		t.Fatal("expected firewall audit failure error")
	}
	failOBSvc, err := New(Config{Store: env.store, Audit: env.audit, Outbox: failingOutbox{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := failOBSvc.CreateCheckpoint(ctx, "admin", CreateCheckpointInput{Title: "ob fail"}); err == nil {
		t.Fatal("expected outbox failure error")
	}
	if _, err := failOBSvc.ApplyFirewallAction(ctx, "admin", FirewallActionInput{ProjectID: "fo", NodeID: "n1", Action: "shield_port", Port: intPtr(8080)}); err == nil {
		t.Fatal("expected firewall outbox failure error")
	}

	// Legacy import edge: empty title, missing node_id, missing timestamps, missing node key in State.json.
	legDir := filepath.Join(env.dataDir, "projects", "proj-edge")
	_ = os.MkdirAll(legDir, 0o700)
	edgeCP, _ := json.Marshal([]map[string]any{
		{"id": "chk-edge-1", "node_id": "BAD", "title": "", "actor": "", "files_backed_up": []string{"a.txt"}, "services_snapshot": []map[string]any{{"service_id": "s", "name": "", "port": 80}}},
	})
	_ = os.WriteFile(filepath.Join(legDir, "Checkpoints.json"), edgeCP, 0o600)
	if _, cps, err := env.svc.ListCheckpoints(ctx, "proj-edge", "", 50); err != nil || len(cps) != 1 || cps[0].Title != "Imported Checkpoint" {
		t.Fatalf("edge legacy checkpoint import = %+v (%v)", cps, err)
	}
	edgeState, _ := json.Marshal(map[string]any{"firewall_policies": map[string]any{"other-node": map[string]any{}}})
	_ = os.WriteFile(filepath.Join(legDir, "State.json"), edgeState, 0o600)
	if st, err := env.svc.GetFirewall(ctx, "proj-edge", "missing-node"); err != nil || st.Policy.Profile != ProfileWebStandard {
		t.Fatalf("edge missing firewall node = %+v (%v)", st, err)
	}
	// Rollback with empty/bad policy JSON or missing ID.
	if _, _, err := env.svc.RollbackCheckpoint(ctx, "admin", "bad-id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput for invalid rollback id")
	}
	if _, _, err := env.svc.RollbackCheckpoint(ctx, "admin", "chk-nope-99"); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected ErrNotFound for missing rollback id")
	}
	if err := env.store.Close(); err == nil {
		if _, err := env.svc.GetFirewall(ctx, "p-closed", "n1"); err == nil {
			t.Fatal("expected error on closed store GetFirewall")
		}
	}
}
