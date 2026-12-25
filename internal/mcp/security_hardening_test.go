package mcp

import (
	"slices"
	"testing"
)

func TestMCPSecurityHardeningMatrix(t *testing.T) {
	t.Parallel()
	bridge := &stubMutationBridge{}
	admin := Caller{Actor: "user:admin", Scopes: []string{ScopeRead, ScopeExecute, ScopeAdmin}, ProjectID: "proj-a"}
	execCaller := Caller{Actor: "user:op", Scopes: []string{ScopeRead, ScopeExecute}, ProjectID: "proj-a"}
	adminB := Caller{Actor: "user:admin-b", Scopes: []string{ScopeRead, ScopeExecute, ScopeAdmin}, ProjectID: "proj-b"}

	// 1. TIER_2 rejects spoofed/unverified approval_id before invoking bridge.
	srvT2, err := New(Config{Bridge: bridge, AutonomyTier: Tier2WorkspaceJail})
	if err != nil {
		t.Fatal(err)
	}
	resp, _, _ := callToolJSON(t, srvT2, admin, "core_deploy_git_stack", map[string]any{
		"name": "web", "repo_url": "https://example.invalid/r.git", "port": 8080, "approval_id": "apr-spoofed",
	})
	if resp.Error == nil || resp.Error.Code != CodeForbidden {
		t.Fatalf("expected spoofed approval_id rejected with -32001 under TIER_2, got %+v", resp)
	}
	if bridge.calls != 0 {
		t.Fatalf("bridge must not run on spoofed approval_id, calls=%d", bridge.calls)
	}

	// 2. Full RBAC matrix across tightened bridged tools (execute caller).
	deniedForExec := []struct {
		tool string
		args map[string]any
	}{
		{"core_deploy_git_stack", map[string]any{"name": "w", "repo_url": "https://example.invalid/r", "port": 8080}},
		{"core_delete_git_stack", map[string]any{"stack_id": "s1"}},
		{"core_manage_topology_bundle", map[string]any{"action": "export"}},
		{"core_manage_topology_bundle", map[string]any{"action": "import"}},
		{"core_manage_backup", map[string]any{"action": "create"}},
		{"core_manage_backup", map[string]any{"action": "restore", "backup_id": "r1"}},
		{"core_manage_backup", map[string]any{"action": "delete", "backup_id": "p1"}},
		{"core_intrusion_scan", map[string]any{"action": "block_ip", "ip": "203.0.113.9"}},
		{"core_manage_blueprint", map[string]any{"action": "deploy", "blueprint_id": "health-beacon-4060"}},
		{"core_manage_blueprint", map[string]any{"action": "undeploy", "blueprint_id": "health-beacon-4060"}},
		{"core_manage_domain_tls", map[string]any{"action": "bind", "domain": "app.example.invalid"}},
		{"core_manage_domain_tls", map[string]any{"action": "unbind", "domain": "app.example.invalid"}},
		{"core_manage_playbooks", map[string]any{"action": "upsert"}},
		{"core_manage_playbooks", map[string]any{"action": "delete"}},
		{"core_manage_playbooks", map[string]any{"action": "run_dag"}},
		{"core_manage_playbooks", map[string]any{"action": "create_custom_cartridge"}},
		{"core_manage_playbooks", map[string]any{"action": "delete_custom_cartridge"}},
		{"core_cluster_canary_exec", map[string]any{"action": "canary_rollout"}},
	}
	for _, tc := range deniedForExec {
		r, _, _ := callToolJSON(t, srvT2, execCaller, tc.tool, tc.args)
		if r.Error == nil || r.Error.Code != CodeForbidden {
			t.Fatalf("execCaller %s %v: want -32001, got %+v", tc.tool, tc.args["action"], r)
		}
	}
	// Non-admin list/scan/verify actions stay allowed for execute callers.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"core_manage_backup", map[string]any{"action": "list"}},
		{"core_intrusion_scan", map[string]any{"action": "scan"}},
		{"core_manage_blueprint", map[string]any{"action": "list"}},
		{"core_manage_domain_tls", map[string]any{"action": "list"}},
		{"core_manage_playbooks", map[string]any{"action": "list"}},
		{"core_cluster_canary_exec", map[string]any{"action": "verify_fleet_health"}},
	} {
		r, _, isErr := callToolJSON(t, srvT2, execCaller, tc.tool, tc.args)
		if r.Error != nil || isErr {
			t.Fatalf("execCaller %s %v should be allowed, got resp=%+v isErr=%v", tc.tool, tc.args["action"], r, isErr)
		}
	}

	// Non-string action must return InvalidParams.
	if r, _, _ := callToolJSON(t, srvT2, execCaller, "core_manage_backup", map[string]any{"action": 123}); r.Error == nil || r.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 for non-string action, got %+v", r)
	}

	// 3. TIER_3_SUPERVISED: unauthorized adminAction denied BEFORE creating pending ApprovalRecord.
	srvT3, err := New(Config{Bridge: bridge, AutonomyTier: Tier3Supervised})
	if err != nil {
		t.Fatal(err)
	}
	r, _, _ := callToolJSON(t, srvT3, execCaller, "core_manage_backup", map[string]any{"action": "create"})
	if r.Error == nil || r.Error.Code != CodeForbidden {
		t.Fatalf("expected -32001 on TIER_3 unauthorized adminAction, got %+v", r)
	}
	if got := srvT3.approvals.List("proj-a"); len(got) != 0 {
		t.Fatalf("unauthorized adminAction must not enqueue pending approval, got %d", len(got))
	}

	// 4. caller.AutonomyTier cannot relax server TIER_3_SUPERVISED to TIER_1 or TIER_2.
	relaxCaller := Caller{Actor: "user:admin", Scopes: []string{ScopeAdmin}, ProjectID: "proj-a", AutonomyTier: Tier1Unleashed}
	_, pendBody, isErr := callToolJSON(t, srvT3, relaxCaller, "core_manage_backup", map[string]any{"action": "list"})
	if isErr || pendBody["status"] != "pending_approval" {
		t.Fatalf("caller AutonomyTier must not relax TIER_3, got isErr=%v body=%+v", isErr, pendBody)
	}
	aprID, _ := pendBody["approval_id"].(string)

	// 5. Cross-project approve, reject, and consume MUST fail.
	_, crossBody, crossErr := callToolJSON(t, srvT3, adminB, "core_manage_approvals", map[string]any{"action": "approve", "approval_id": aprID})
	if !crossErr || crossBody["ok"] != false {
		t.Fatalf("cross-project approve must fail, got isErr=%v body=%+v", crossErr, crossBody)
	}
	_, okApr, okErr := callToolJSON(t, srvT3, admin, "core_manage_approvals", map[string]any{"action": "approve", "approval_id": aprID})
	if okErr || okApr["ok"] != true {
		t.Fatalf("same-project approve failed: %+v", okApr)
	}
	rCross, _, _ := callToolJSON(t, srvT3, adminB, "core_manage_backup", map[string]any{"action": "list", "approval_id": aprID})
	if rCross.Error == nil || rCross.Error.Code != CodeForbidden {
		t.Fatalf("cross-project approval replay must fail with -32001, got %+v", rCross)
	}

	// 6. core_manage_playbooks schema includes run_dag.
	foundRunDAG := false
	for _, def := range srvT3.ListTools() {
		if def.Name != "core_manage_playbooks" {
			continue
		}
		props := def.InputSchema["properties"].(map[string]any)
		act := props["action"].(map[string]any)
		enum := act["enum"].([]string)
		foundRunDAG = slices.Contains(enum, "run_dag")
	}
	if !foundRunDAG {
		t.Fatal("core_manage_playbooks InputSchema action enum missing run_dag")
	}
}
