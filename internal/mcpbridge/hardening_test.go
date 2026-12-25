package mcpbridge

import (
	"context"
	"errors"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestMCPBridgeSecurityHardeningAndErrorPropagation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. All 10 typed-nil Config fields fail closed cleanly.
	var (
		nilBk  *fakeBackup
		nilOG  *fakeOpsGuard
		nilStk *fakeStacks
		nilDep *fakeDeploy
		nilEd  *fakeEdge
		nilSec *fakeSecurity
		nilS6  *fakeStage6
		nilRem *fakeRemote
		nilTok *fakeTokens
	)
	typedNil := New(Config{
		Backups: nilBk, OpsGuard: nilOG, Stacks: nilStk, Deploy: nilDep,
		Edge: nilEd, Security: nilSec, Stage6: nilS6, Tokens: nilTok, RemoteBridge: nilRem,
	})
	for _, tc := range []struct {
		tool string
		args map[string]any
		want error
	}{
		{"core_manage_backup", map[string]any{"action": "list"}, errServiceUnavailable},
		{"core_manage_firewall", map[string]any{"action": "inspect"}, errServiceUnavailable},
		{"core_deploy_git_stack", map[string]any{"name": "x"}, errServiceUnavailable},
		{"core_manage_domain_tls", map[string]any{"action": "list"}, errServiceUnavailable},
		{"core_intrusion_scan", map[string]any{"action": "scan"}, errServiceUnavailable},
		{"core_manage_blueprint", map[string]any{"action": "list"}, errServiceUnavailable},
		{"core_manage_topology_bundle", map[string]any{"action": "export"}, errServiceUnavailable},
		{"synapse_create_join_token", map[string]any{}, errServiceUnavailable},
		{"node_pty_exec", nil, mcp.ErrBridgeUnavailable},
	} {
		if _, err := typedNil.Invoke(ctx, req(tc.tool, tc.args)); !errors.Is(err, tc.want) {
			t.Fatalf("typedNil %s: got %v, want %v", tc.tool, err, tc.want)
		}
	}

	// 2. Panic tools are blocked even when RemoteBridge is configured.
	rem := &fakeRemote{}
	bRem := New(Config{RemoteBridge: rem})
	if _, err := bRem.Invoke(ctx, req("core_panic_lockdown", nil)); !errors.Is(err, mcp.ErrBridgeUnavailable) || rem.called != "" {
		t.Fatalf("panic tool must never delegate to RemoteBridge, err=%v called=%q", err, rem.called)
	}

	// 3. Cross-project ownership checks across stacks, edge, playbooks, and canary pipelines.
	stk := &fakeStacks{def: store.StackDefinitionRecord{ID: "s1", ProjectID: "other-proj", NodeID: "n1", CurrentStatus: "deployed"}}
	ed := &fakeEdge{route: store.EdgeRouteRecord{ID: "r1", ProjectID: "other-proj"}}
	s6 := &fakeStage6{pbProjID: "other-proj"}
	dep := &fakeDeploy{pipeProjID: "other-proj", key: []byte("01234567890123456789012345678901")}
	b := New(Config{Stacks: stk, Edge: ed, Stage6: s6, Deploy: dep})

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"core_deploy_git_stack", map[string]any{"stack_id": "s1", "name": "x"}},
		{"core_delete_git_stack", map[string]any{"stack_id": "s1"}},
		{"core_manage_domain_tls", map[string]any{"action": "unbind", "route_id": "r1"}},
		{"core_manage_playbooks", map[string]any{"action": "delete", "id": "pb-1"}},
		{"core_manage_playbooks", map[string]any{"action": "run_dag", "id": "pb-1"}},
		{"core_cluster_canary_exec", map[string]any{"action": "canary_rollout", "pipeline_id": "p1", "artifact_ref": "ghcr.io/e/a:1", "artifact_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
	} {
		if _, err := b.Invoke(ctx, req(tc.tool, tc.args)); !errors.Is(err, errProjectMismatch) {
			t.Fatalf("cross-project %s %v: got %v, want errProjectMismatch", tc.tool, tc.args, err)
		}
	}

	// 4. Active stack delete fails closed when runtime is unavailable.
	stk.def.ProjectID = "demo-proj"
	stk.modAvail = false
	stk.dockAvail = false
	if _, err := b.Invoke(ctx, req("core_delete_git_stack", map[string]any{"stack_id": "s1"})); !errors.Is(err, errRuntimeUnavailable) {
		t.Fatalf("active stack delete offline: got %v, want errRuntimeUnavailable", err)
	}

	// 5. Non-string start_command and command arrays are stripped / rejected.
	stk.getErr = store.ErrNotFound
	out, err := b.Invoke(ctx, req("core_deploy_git_stack", map[string]any{"name": "arr-app", "start_command": []string{"sh", "-c", "id"}}))
	if err != nil || out.(map[string]any)["start_command_stripped"] != true {
		t.Fatalf("non-string start_command must strip cleanly, out=%+v err=%v", out, err)
	}
	if _, err := b.Invoke(ctx, req("core_cluster_canary_exec", map[string]any{"action": "canary_rollout", "command": []string{"id"}})); !errors.Is(err, errRawShellRejected) {
		t.Fatalf("non-string command array must fail with errRawShellRejected, got %v", err)
	}

	// 6. Strict bool/string arg rejection and invalid stack port.
	og := &fakeOpsGuard{}
	bk := &fakeBackup{}
	bStrict := New(Config{Backups: bk, OpsGuard: og, Stacks: stk, Edge: ed, Stage6: s6, Deploy: dep})
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"core_manage_backup", map[string]any{"action": "create", "name": "b", "enabled": "yes"}},
		{"core_manage_firewall", map[string]any{"action": "toggle_port_shield", "port": 8080, "enabled": "no"}},
		{"core_manage_firewall", map[string]any{"action": "add_ip_rule", "ip_or_cidr": 1234}},
		{"core_deploy_git_stack", map[string]any{"name": "bad-port", "port": 70000}},
		{"core_deploy_git_stack", map[string]any{"name": "bad-apr", "approval_id": 42}},
		{"core_manage_domain_tls", map[string]any{"action": "bind", "domain": "a.example.invalid", "strip_prefix": "yes"}},
	} {
		if _, err := bStrict.Invoke(ctx, req(tc.tool, tc.args)); !errors.Is(err, errInvalidArgs) {
			t.Fatalf("strict %s %v: got %v, want errInvalidArgs", tc.tool, tc.args, err)
		}
	}

	// 7. Read error propagation on backup list, firewall toggle, fleet health, and topology export.
	bk.err = errors.New("db err")
	if _, err := bStrict.Invoke(ctx, req("core_manage_backup", map[string]any{"action": "list"})); err == nil {
		t.Fatal("expected backup list error propagated")
	}
	og.err = errors.New("fw err")
	if _, err := bStrict.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "toggle_port_shield", "port": 8080})); err == nil {
		t.Fatal("expected GetFirewall error propagated on toggle_port_shield")
	}
	s6.listNodeErr = errors.New("node err")
	if _, err := bStrict.Invoke(ctx, req("core_cluster_canary_exec", map[string]any{"action": "verify_fleet_health"})); err == nil {
		t.Fatal("expected ListProjectNodes error propagated")
	}
	stk.err = errors.New("stack list err")
	stk.getErr = nil
	if _, err := bStrict.Invoke(ctx, req("core_manage_topology_bundle", map[string]any{"action": "export"})); err == nil {
		t.Fatal("expected ListStacks error propagated on topology export")
	}

	// 8. Additional sanitizeDomainErr mappings.
	if !errors.Is(sanitizeDomainErr(edgesvc.ErrApplierUnavailable, errEdgeFailed), errRuntimeUnavailable) {
		t.Fatal("expected edgesvc.ErrApplierUnavailable mapped to errRuntimeUnavailable")
	}
	if !errors.Is(sanitizeDomainErr(securitysvc.ErrApplierUnavailable, errSecurityFailed), errRuntimeUnavailable) {
		t.Fatal("expected securitysvc.ErrApplierUnavailable mapped to errRuntimeUnavailable")
	}
	if !errors.Is(sanitizeDomainErr(errors.Join(securitysvc.ErrValidationFailed, errors.New("anti_lockout_ssh")), errSecurityFailed), errSelfLockout) {
		t.Fatal("expected anti_lockout_ mapped to errSelfLockout")
	}
	if !errors.Is(sanitizeDomainErr(stage6svc.ErrSignatureInvalid, errStage6Failed), errInvalidSignature) {
		t.Fatal("expected stage6svc.ErrSignatureInvalid mapped to errInvalidSignature")
	}
}
