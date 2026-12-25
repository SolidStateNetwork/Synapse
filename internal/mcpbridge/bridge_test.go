package mcpbridge

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeBackup struct {
	err      error
	policies []backupsvc.PolicyView
	runs     []store.BackupRunRecord
	lastIn   backupsvc.PolicyInput
	lastRun  string
	deleted  string
}

func (f *fakeBackup) ListPolicies(context.Context) ([]backupsvc.PolicyView, error) {
	return f.policies, f.err
}
func (f *fakeBackup) ListRuns(context.Context, string, int) ([]store.BackupRunRecord, error) {
	return f.runs, f.err
}
func (f *fakeBackup) CreatePolicy(_ context.Context, _ string, in backupsvc.PolicyInput) (backupsvc.PolicyView, error) {
	f.lastIn = in
	if f.err != nil {
		return backupsvc.PolicyView{}, f.err
	}
	return backupsvc.PolicyView{BackupPolicyRecord: store.BackupPolicyRecord{ID: in.ID, Name: in.Name, Kind: in.Kind}}, nil
}
func (f *fakeBackup) RunRestoreDrill(_ context.Context, _, runID string) (store.BackupRestoreDrillRecord, error) {
	f.lastRun = runID
	if f.err != nil {
		return store.BackupRestoreDrillRecord{}, f.err
	}
	return store.BackupRestoreDrillRecord{RunID: runID, Verified: true}, nil
}
func (f *fakeBackup) DeletePolicy(_ context.Context, _, id string) error {
	f.deleted = id
	return f.err
}

type fakeOpsGuard struct {
	err    error
	state  opsguard.FirewallStateView
	lastIn opsguard.FirewallActionInput
}

func (f *fakeOpsGuard) GetFirewall(context.Context, string, string) (opsguard.FirewallStateView, error) {
	return f.state, f.err
}
func (f *fakeOpsGuard) ApplyFirewallAction(_ context.Context, _ string, in opsguard.FirewallActionInput) (opsguard.FirewallStateView, error) {
	f.lastIn = in
	if f.err != nil {
		return opsguard.FirewallStateView{}, f.err
	}
	return f.state, nil
}

type fakeStacks struct {
	getErr     error
	err        error
	modAvail   bool
	dockAvail  bool
	def        store.StackDefinitionRecord
	list       []store.StackDefinitionRecord
	lastCreate stackssvc.CreateStackInput
	lastUpdate stackssvc.UpdateStackInput
	lastDeploy stackssvc.DeployStackInput
	removed    bool
	deleted    string
}

func (f *fakeStacks) ListStacks(context.Context, string, string, int) ([]store.StackDefinitionRecord, error) {
	return f.list, f.err
}
func (f *fakeStacks) GetStack(context.Context, string) (store.StackDefinitionRecord, error) {
	if f.getErr != nil {
		return store.StackDefinitionRecord{}, f.getErr
	}
	return f.def, f.err
}
func (f *fakeStacks) CreateStack(_ context.Context, _ string, in stackssvc.CreateStackInput) (store.StackDefinitionRecord, error) {
	f.lastCreate = in
	if f.err != nil {
		return store.StackDefinitionRecord{}, f.err
	}
	return store.StackDefinitionRecord{ID: in.ID, NodeID: in.NodeID, Name: in.Name}, nil
}
func (f *fakeStacks) UpdateStack(_ context.Context, _, id string, in stackssvc.UpdateStackInput) (store.StackDefinitionRecord, error) {
	f.lastUpdate = in
	if f.err != nil {
		return store.StackDefinitionRecord{}, f.err
	}
	return store.StackDefinitionRecord{ID: id, NodeID: f.def.NodeID, Name: *in.Name}, nil
}
func (f *fakeStacks) DeployStack(_ context.Context, in stackssvc.DeployStackInput) (store.CommitStackDeploymentResult, error) {
	f.lastDeploy = in
	return store.CommitStackDeploymentResult{}, f.err
}
func (f *fakeStacks) RemoveStack(context.Context, string, string, string, string) (store.CommitStackDeploymentResult, error) {
	f.removed = true
	return store.CommitStackDeploymentResult{}, f.err
}
func (f *fakeStacks) DeleteStack(_ context.Context, _, id string) error {
	f.deleted = id
	return f.err
}
func (f *fakeStacks) ModuleAvailable(context.Context) bool         { return f.modAvail }
func (f *fakeStacks) DockerAvailable(context.Context, string) bool { return f.dockAvail }

type fakeEdge struct {
	err     error
	getErr  error
	route   store.EdgeRouteRecord
	routes  []store.EdgeRouteRecord
	lastIn  edgesvc.RouteUpsertInput
	deleted string
	lastApr string
}

func (f *fakeEdge) GetRoute(context.Context, string) (store.EdgeRouteRecord, error) {
	if f.getErr != nil {
		return store.EdgeRouteRecord{}, f.getErr
	}
	return f.route, f.err
}
func (f *fakeEdge) ListRoutes(context.Context, string, int) ([]store.EdgeRouteRecord, error) {
	return f.routes, f.err
}
func (f *fakeEdge) UpsertRoute(_ context.Context, in edgesvc.RouteUpsertInput) (store.EdgeRouteRecord, error) {
	f.lastIn = in
	if f.err != nil {
		return store.EdgeRouteRecord{}, f.err
	}
	return store.EdgeRouteRecord{ID: in.RouteID, Domain: in.Domain}, nil
}
func (f *fakeEdge) DeleteRoute(_ context.Context, id, apr, _ string) error {
	f.deleted = id
	f.lastApr = apr
	return f.err
}

type fakeSecurity struct {
	err       error
	findings  []store.SecurityFindingRecord
	lastEval  securitysvc.IntrusionEvalInput
	lastBlock securitysvc.BlocklistUpsertInput
}

func (f *fakeSecurity) EvaluateIntrusion(_ context.Context, in securitysvc.IntrusionEvalInput) (securitysvc.EvaluateIntrusionResponse, error) {
	f.lastEval = in
	if f.err != nil {
		return securitysvc.EvaluateIntrusionResponse{}, f.err
	}
	return securitysvc.EvaluateIntrusionResponse{OK: true, IntrusionDetected: true, Severity: "high"}, nil
}
func (f *fakeSecurity) ListFindings(context.Context, string, string, string, string, int) ([]store.SecurityFindingRecord, error) {
	return f.findings, f.err
}
func (f *fakeSecurity) UpsertBlocklistEntry(_ context.Context, in securitysvc.BlocklistUpsertInput) (store.SecurityBlocklistRecord, error) {
	f.lastBlock = in
	if f.err != nil {
		return store.SecurityBlocklistRecord{}, f.err
	}
	return store.SecurityBlocklistRecord{ID: in.EntryID, CIDROrIP: in.CIDROrIP}, nil
}

type fakeRemote struct {
	called string
	err    error
}

func (r *fakeRemote) Invoke(_ context.Context, req mcp.BridgeRequest) (any, error) {
	r.called = req.Tool
	if r.err != nil {
		return nil, r.err
	}
	return map[string]any{"ok": true, "remote": req.Tool}, nil
}

func req(tool string, args map[string]any) mcp.BridgeRequest {
	return mcp.BridgeRequest{Tool: tool, ProjectID: "demo-proj", Actor: "mcp:admin", Arguments: args}
}

func TestNilBridgeAndUnportedToolsFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var nilBridge *Bridge
	if _, err := nilBridge.Invoke(ctx, req("core_manage_backup", nil)); !errors.Is(err, mcp.ErrBridgeUnavailable) {
		t.Fatalf("expected ErrBridgeUnavailable on nil bridge, got %v", err)
	}

	var typedNilBk *fakeBackup
	b := New(Config{Backups: typedNilBk})
	if _, err := b.Invoke(ctx, req("core_manage_backup", map[string]any{"action": "list"})); !errors.Is(err, errServiceUnavailable) {
		t.Fatalf("expected typed nil Backups to fail closed, got %v", err)
	}

	unported := []string{
		"node_pty_exec", "node_fs_operation", "core_sqlite_studio", "core_invoke_service_action",
		"core_register_service", "core_link_peers", "core_run_due_cron_jobs",
		"core_hot_reload_service_code", "core_manage_cron_jobs", "core_manage_self_healing",
		"core_probe_service_mesh", "core_manage_auth_and_ai", "synapse_rollback_snapshot",
		"core_panic_lockdown", "panic_status",
	}
	for _, tool := range unported {
		if _, err := b.Invoke(ctx, req(tool, nil)); !errors.Is(err, mcp.ErrBridgeUnavailable) {
			t.Fatalf("unported tool %s: got %v, want ErrBridgeUnavailable", tool, err)
		}
	}

	rem := &fakeRemote{}
	bRem := New(Config{RemoteBridge: rem})
	out, err := bRem.Invoke(ctx, req("node_pty_exec", nil))
	if err != nil || rem.called != "node_pty_exec" || out == nil {
		t.Fatalf("expected RemoteBridge delegation, got out=%v err=%v called=%q", out, err, rem.called)
	}
}

func TestBackupAndFirewallTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bk := &fakeBackup{}
	og := &fakeOpsGuard{state: opsguard.FirewallStateView{Policy: opsguard.FirewallPolicyView{ShieldedPorts: []int{5432}}}}
	b := New(Config{Backups: bk, OpsGuard: og})

	if _, err := b.Invoke(ctx, req("core_manage_backup", map[string]any{"action": "list"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_backup", map[string]any{"action": "create", "name": "!", "interval_s": float64(120), "drill_interval_s": 3600, "retain_count": 3, "enabled": false, "include_lexicon": true})); err != nil {
		t.Fatal(err)
	}
	if bk.lastIn.Kind != backupsvc.KindCoreArchive || !strings.HasPrefix(bk.lastIn.ID, "pol-") || bk.lastIn.Enabled {
		t.Fatalf("unexpected backup policy input: %+v", bk.lastIn)
	}
	if _, err := b.Invoke(ctx, req("core_manage_backup", map[string]any{"action": "restore", "id": "run-1"})); err != nil || bk.lastRun != "run-1" {
		t.Fatalf("restore failed: err=%v run=%q", err, bk.lastRun)
	}
	if _, err := b.Invoke(ctx, req("core_manage_backup", map[string]any{"action": "delete", "id": "pol-1"})); err != nil || bk.deleted != "pol-1" {
		t.Fatalf("delete failed: err=%v del=%q", err, bk.deleted)
	}
	for _, bad := range []map[string]any{
		{"action": "bogus"},
		{"action": "create", "interval_s": "bad"},
		{"action": "create", "drill_interval_s": 1.5},
		{"action": "create", "retain_count": "x"},
		{"action": "restore"},
		{"action": "delete"},
	} {
		if _, err := b.Invoke(ctx, req("core_manage_backup", bad)); err == nil {
			t.Fatalf("expected error for backup args %v", bad)
		}
	}

	if _, err := b.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "inspect"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "apply_profile", "profile": "web_standard"})); err != nil || og.lastIn.Action != "set_profile" {
		t.Fatalf("apply_profile failed: %v %+v", err, og.lastIn)
	}
	if _, err := b.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "toggle_port_shield", "port": 5432})); err != nil || og.lastIn.Action != "unshield_port" {
		t.Fatalf("toggle_port_shield auto-unshield failed: %v %+v", err, og.lastIn)
	}
	if _, err := b.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "toggle_port_shield", "port": 8080, "enabled": false})); err != nil || og.lastIn.Action != "unshield_port" {
		t.Fatalf("toggle_port_shield enabled=false failed: %v %+v", err, og.lastIn)
	}
	if _, err := b.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "toggle_port_shield", "port": 8080, "shielded": false})); err != nil || og.lastIn.Action != "unshield_port" {
		t.Fatalf("toggle_port_shield shielded=false failed: %v %+v", err, og.lastIn)
	}
	if _, err := b.Invoke(ctx, req("core_manage_firewall", map[string]any{"action": "add_ip_rule", "ip": "192.0.2.10"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("node_firewall_control", map[string]any{"action": "inspect"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("node_firewall_control", map[string]any{"action": "shield_port", "port": 9000, "ssh_port": 22, "rollback_guard_s": 30})); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"core_manage_firewall", map[string]any{"action": "bogus"}},
		{"core_manage_firewall", map[string]any{"action": "toggle_port_shield"}},
		{"node_firewall_control", map[string]any{"action": "bogus"}},
		{"node_firewall_control", map[string]any{"action": "shield_port", "ssh_port": "bad"}},
		{"node_firewall_control", map[string]any{"action": "shield_port", "rollback_guard_s": "bad"}},
		{"node_firewall_control", map[string]any{"action": "shield_port", "port": "bad"}},
	} {
		if _, err := b.Invoke(ctx, req(tc.tool, tc.args)); err == nil {
			t.Fatalf("expected error for %s %v", tc.tool, tc.args)
		}
	}
	og.err = opsguard.ErrSelfLockout
	if _, err := b.Invoke(ctx, req("node_firewall_control", map[string]any{"action": "shield_port", "port": 22})); !errors.Is(err, errSelfLockout) {
		t.Fatalf("expected errSelfLockout, got %v", err)
	}
}

func TestStacksEdgeAndSecurityTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stk := &fakeStacks{getErr: store.ErrNotFound, modAvail: true, dockAvail: true}
	ed := &fakeEdge{}
	sec := &fakeSecurity{}
	b := New(Config{Stacks: stk, Edge: ed, Security: sec})

	// Create + deploy stripping start_command.
	out, err := b.Invoke(ctx, req("core_deploy_git_stack", map[string]any{
		"name": "Demo App", "repo_url": "https://example.invalid/repo.git", "port": 8080,
		"compose": "services: {}", "approval_id": "apr-123", "start_command": "rm -rf /",
	}))
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["start_command_stripped"] != true || m["deployed"] != true || stk.lastDeploy.ApprovalID != "apr-123" {
		t.Fatalf("unexpected stack deploy result: %+v %+v", m, stk.lastDeploy)
	}

	// Update existing stack and delete active stack.
	stk.getErr = nil
	stk.def = store.StackDefinitionRecord{ID: "demo-app", ProjectID: "demo-proj", NodeID: "node-1", CurrentStatus: "deployed"}
	if _, err := b.Invoke(ctx, req("core_deploy_git_stack", map[string]any{"name": "Demo App", "repo_url": "https://example.invalid/r", "branch": "dev", "compose_path": "c.yml", "filename": "c.yml"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_delete_git_stack", map[string]any{"stack_id": "demo-app", "approval_id": "apr-del"})); err != nil || !stk.removed || stk.deleted != "demo-app" {
		t.Fatalf("delete stack failed: err=%v removed=%v del=%q", err, stk.removed, stk.deleted)
	}
	if _, err := b.Invoke(ctx, req("core_deploy_git_stack", map[string]any{})); !errors.Is(err, errInvalidArgs) {
		t.Fatalf("expected invalid args, got %v", err)
	}
	if _, err := b.Invoke(ctx, req("core_delete_git_stack", map[string]any{})); !errors.Is(err, errInvalidArgs) {
		t.Fatalf("expected invalid args, got %v", err)
	}

	// Edge bind/list/unbind.
	ed.route = store.EdgeRouteRecord{ID: "app-example-invalid", ProjectID: "demo-proj"}
	if _, err := b.Invoke(ctx, req("core_manage_domain_tls", map[string]any{"action": "list"})); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ctx, req("core_manage_domain_tls", map[string]any{"action": "bind", "domain": "app.example.invalid", "port": 8080, "strip_prefix": true, "approval_id": "apr-e1"})); err != nil || ed.lastIn.ApprovalID != "apr-e1" || ed.lastIn.UpstreamPort != 8080 {
		t.Fatalf("edge bind failed: err=%v in=%+v", err, ed.lastIn)
	}
	if _, err := b.Invoke(ctx, req("core_manage_domain_tls", map[string]any{"action": "unbind", "domain": "app.example.invalid", "approval_id": "apr-e2"})); err != nil || ed.lastApr != "apr-e2" {
		t.Fatalf("edge unbind failed: err=%v apr=%q", err, ed.lastApr)
	}
	for _, bad := range []map[string]any{
		{"action": "bogus"}, {"action": "bind"}, {"action": "bind", "domain": "x.example.invalid", "upstream_port": "bad"}, {"action": "bind", "domain": "x.example.invalid", "port": "bad"}, {"action": "unbind"},
	} {
		if _, err := b.Invoke(ctx, req("core_manage_domain_tls", bad)); err == nil {
			t.Fatalf("expected error for edge args %v", bad)
		}
	}

	// Security scan + block_ip.
	if _, err := b.Invoke(ctx, req("core_intrusion_scan", map[string]any{
		"action": "scan", "window_seconds": 60, "burst_threshold": 3, "critical_threshold": 10,
		"events": []map[string]any{{"kind": "ssh_failed", "message": "failed"}},
	})); err != nil || len(sec.lastEval.Events) != 1 {
		t.Fatalf("scan failed: %v %+v", err, sec.lastEval)
	}
	if _, err := b.Invoke(ctx, req("core_intrusion_scan", map[string]any{"action": "block_ip", "ip": "203.0.113.5", "port": 22, "ssh_port": 22, "approval_id": "apr-s1"})); err != nil || sec.lastBlock.ApprovalID != "apr-s1" {
		t.Fatalf("block_ip failed: %v %+v", err, sec.lastBlock)
	}
	for _, bad := range []map[string]any{
		{"action": "bogus"}, {"action": "scan", "events": "bad"}, {"action": "scan", "events": []any{}, "window_seconds": "bad"}, {"action": "block_ip"}, {"action": "block_ip", "ip": "203.0.113.5", "port": "bad"},
	} {
		if _, err := b.Invoke(ctx, req("core_intrusion_scan", bad)); err == nil {
			t.Fatalf("expected error for security args %v", bad)
		}
	}

	// Static error sanitization ensures raw upstream tokens/URLs never leak.
	ed.err = errors.New("failed calling https://secret.example.invalid token=syn_mcp_rawleak")
	_, err = b.Invoke(ctx, req("core_manage_domain_tls", map[string]any{"action": "list"}))
	if err == nil || strings.Contains(err.Error(), "secret.example.invalid") || strings.Contains(err.Error(), "syn_mcp_rawleak") {
		t.Fatalf("unsanitized error leaked: %v", err)
	}
	if !errors.Is(sanitizeDomainErr(stage6svc.ErrCleanRoomViolation, errStage6Failed), errCleanRoomRejected) {
		t.Fatal("expected clean-room error mapping")
	}
	if !errors.Is(sanitizeDomainErr(stackssvc.ErrApprovalRequired, errStackFailed), errApprovalRequired) {
		t.Fatal("expected approval error mapping")
	}
	if !errors.Is(sanitizeDomainErr(stackssvc.ErrDockerUnavailable, errStackFailed), errRuntimeUnavailable) {
		t.Fatal("expected runtime unavailable mapping")
	}
	if !errors.Is(sanitizeDomainErr(backupsvc.ErrModuleUnavailable, errBackupFailed), errModuleUnavailable) {
		t.Fatal("expected module unavailable mapping")
	}
	if !errors.Is(sanitizeDomainErr(store.ErrConflict, errStackFailed), errConflict) {
		t.Fatal("expected conflict mapping")
	}
	stk.err = store.ErrNotFound
	if _, err := b.Invoke(ctx, req("core_delete_git_stack", map[string]any{"stack_id": "missing"})); !errors.Is(err, errNotFound) {
		t.Fatalf("expected errNotFound on delete missing stack, got %v", err)
	}
	stk.def = store.StackDefinitionRecord{ID: "stk-fail", ProjectID: "demo-proj", NodeID: "n1", CurrentStatus: "deployed"}
	stk.err = errors.New("boom")
	if _, err := b.Invoke(ctx, req("core_delete_git_stack", map[string]any{"stack_id": "stk-fail"})); err == nil {
		t.Fatal("expected error when RemoveStack fails")
	}
}
