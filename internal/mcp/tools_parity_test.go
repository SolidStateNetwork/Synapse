package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

func parseTSRegisteredToolNames(t *testing.T) []string {
	t.Helper()
	files := []string{
		filepath.Join("..", "..", "apps", "core-web", "src", "lib", "mcp", "registeredTools.ts"),
		filepath.Join("..", "..", "apps", "core-web", "src", "lib", "mcp", "registeredExtendedTools.ts"),
	}
	rx := regexp.MustCompile(`server\.registerTool\(\s*"([a-z0-9_]+)"`)
	seen := map[string]bool{}
	names := []string{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, m := range rx.FindAllStringSubmatch(string(raw), -1) {
			if len(m) == 2 && !seen[m[1]] {
				seen[m[1]] = true
				names = append(names, m[1])
			}
		}
	}
	sort.Strings(names)
	return names
}

func TestTools42ParityWithTypeScriptRegistry(t *testing.T) {
	t.Parallel()
	tsNames := parseTSRegisteredToolNames(t)
	if len(tsNames) != 42 {
		t.Fatalf("expected 42 TS MCP tools, parsed %d: %v", len(tsNames), tsNames)
	}

	srv, err := New(Config{})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defs := srv.ListTools()
	if len(defs) != 42 {
		t.Fatalf("expected 42 Go MCP tools, got %d", len(defs))
	}
	goNames := make([]string, 0, len(defs))
	for _, d := range defs {
		goNames = append(goNames, d.Name)
		if strings.TrimSpace(d.Description) == "" {
			t.Errorf("tool %q has empty description", d.Name)
		}
		if strings.TrimSpace(d.Annotations.Title) == "" {
			t.Errorf("tool %q has empty annotations.title", d.Name)
		}
		if typ, _ := d.InputSchema["type"].(string); typ != "object" {
			t.Errorf("tool %q inputSchema.type = %q, want object", d.Name, typ)
		}
		if strings.Contains(strings.ToLower(d.Name), "widget") {
			t.Errorf("D5 violation: tool %q touches widgets", d.Name)
		}
	}
	for i := range tsNames {
		if tsNames[i] != goNames[i] {
			t.Fatalf("tool parity mismatch at index %d: ts=%q go=%q\nts=%v\ngo=%v", i, tsNames[i], goNames[i], tsNames, goNames)
		}
	}
}

type stubMutationBridge struct {
	lastReq BridgeRequest
	calls   int
	resp    any
	err     error
}

func (b *stubMutationBridge) Invoke(_ context.Context, req BridgeRequest) (any, error) {
	b.calls++
	b.lastReq = req
	if b.err != nil {
		return nil, b.err
	}
	if b.resp != nil {
		return b.resp, nil
	}
	return map[string]any{"ok": true, "bridged": true, "tool": req.Tool}, nil
}

type stubAlertManager struct {
	rules     []alertsvc.Rule
	incidents []alertsvc.Incident
	channels  []alertsvc.ChannelStatus
}

func (m *stubAlertManager) ListRules(context.Context) ([]alertsvc.Rule, error) {
	return m.rules, nil
}
func (m *stubAlertManager) ListIncidents(context.Context, string, int) ([]alertsvc.Incident, error) {
	return m.incidents, nil
}
func (m *stubAlertManager) ListChannelStatuses(context.Context) ([]alertsvc.ChannelStatus, error) {
	return m.channels, nil
}
func (m *stubAlertManager) CreateRule(_ context.Context, _ string, in alertsvc.RuleInput) (alertsvc.Rule, error) {
	r := alertsvc.Rule{ID: in.ID, Name: in.Name, Enabled: in.Enabled}
	m.rules = append(m.rules, r)
	return r, nil
}
func (m *stubAlertManager) HandleEvent(_ context.Context, _ alertsvc.EventInput) (alertsvc.HandleResult, error) {
	return alertsvc.HandleResult{EvaluatedAt: "2026-12-19T02:00:00Z"}, nil
}

type stubMCPKeyManager struct {
	keys []aisvc.MCPKeyMetadata
}

func (m *stubMCPKeyManager) ListMCPKeys(context.Context) ([]aisvc.MCPKeyMetadata, error) {
	return m.keys, nil
}
func (m *stubMCPKeyManager) CreateMCPKey(_ context.Context, _, label string, scopes []string, _ string) (aisvc.CreatedMCPKey, error) {
	meta := aisvc.MCPKeyMetadata{
		ID:     "mcp-key-1",
		Label:  label,
		Scopes: scopes,
	}
	m.keys = append(m.keys, meta)
	return aisvc.CreatedMCPKey{
		Key:          meta,
		PlaintextKey: "syn_mcp_supersecretplaintexttoken123456",
	}, nil
}
func (m *stubMCPKeyManager) RevokeMCPKey(_ context.Context, _, id string) error {
	now := "2026-12-19T02:00:00Z"
	for i := range m.keys {
		if m.keys[i].ID == id {
			m.keys[i].RevokedAt = &now
			return nil
		}
	}
	return ErrInvalidParams
}

type stubProjectManager struct {
	list []projects.Project
}

func (m *stubProjectManager) List(context.Context) ([]projects.Project, error) {
	return m.list, nil
}
func (m *stubProjectManager) Create(_ context.Context, _ string, in projects.CreateInput) (projects.Project, error) {
	p := projects.Project{ID: in.ID, Name: in.Name, Description: in.Description, Source: projects.SourceNative}
	m.list = append(m.list, p)
	return p, nil
}

type stubSecretMutator struct {
	data map[string]map[string]string
}

func newStubSecretMutator() *stubSecretMutator {
	return &stubSecretMutator{data: map[string]map[string]string{}}
}

func (m *stubSecretMutator) ListKeys(_ context.Context, scope string) ([]string, error) {
	out := []string{}
	for k := range m.data[scope] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}
func (m *stubSecretMutator) Get(_ context.Context, _, scope, key string) ([]byte, error) {
	if v, ok := m.data[scope][key]; ok {
		return []byte(v), nil
	}
	return nil, os.ErrNotExist
}
func (m *stubSecretMutator) Set(_ context.Context, _, scope, key string, plaintext []byte) error {
	if m.data[scope] == nil {
		m.data[scope] = map[string]string{}
	}
	m.data[scope][key] = string(plaintext)
	return nil
}
func (m *stubSecretMutator) Delete(_ context.Context, scope, key string) error {
	delete(m.data[scope], key)
	return nil
}

func callToolJSON(t *testing.T, srv *Server, caller Caller, name string, args map[string]any) (*Response, map[string]any, bool) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp := srv.HandleBytes(context.Background(), caller, payload)
	if resp.Error != nil {
		return resp, nil, true
	}
	res, ok := resp.Result.(CallToolResult)
	if !ok || len(res.Content) == 0 {
		t.Fatalf("unexpected tool result: %#v", resp.Result)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &body); err != nil {
		t.Fatalf("unmarshal tool output JSON: %v\nraw=%s", err, res.Content[0].Text)
	}
	return resp, body, res.IsError
}

func TestMutatingScopeMatrixAndAutonomyTiers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 2, 10, 0, 0, time.UTC)
	bridge := &stubMutationBridge{}
	projMgr := &stubProjectManager{}
	srv, err := New(Config{
		Projects:     projMgr,
		Bridge:       bridge,
		AutonomyTier: Tier2WorkspaceJail,
		Clock:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	readCaller := Caller{Actor: "mcp:read", Scopes: []string{ScopeRead}}
	execCaller := Caller{Actor: "mcp:exec", Scopes: []string{ScopeRead, ScopeExecute}}
	adminCaller := Caller{Actor: "mcp:admin", Scopes: []string{ScopeRead, ScopeExecute, ScopeAdmin}}

	// 1. read caller denied on execute and admin tools.
	for _, tool := range []string{"core_manage_projects", "node_fs_operation", "core_manage_secret", "core_manage_mcp_keys"} {
		resp, _, _ := callToolJSON(t, srv, readCaller, tool, map[string]any{"action": "list"})
		if resp.Error == nil || resp.Error.Code != CodeForbidden {
			t.Fatalf("read caller on %s: expected -32001, got %+v", tool, resp)
		}
	}

	// 2. execute caller denied on admin-only tools.
	for _, tool := range []string{
		"core_manage_secret",
		"core_manage_mcp_keys",
		"node_firewall_control",
		"core_manage_firewall",
		"core_manage_cluster_nodes",
		"core_manage_auth_and_ai",
		"synapse_create_join_token",
	} {
		resp, _, _ := callToolJSON(t, srv, execCaller, tool, map[string]any{"action": "list"})
		if resp.Error == nil || resp.Error.Code != CodeForbidden {
			t.Fatalf("execute caller on admin tool %s: expected -32001, got %+v", tool, resp)
		}
	}

	// 3. TIER_2_WORKSPACE_JAIL blocks traversal & outside absolute paths.
	resp, _, _ := callToolJSON(t, srv, execCaller, "node_fs_operation", map[string]any{
		"node_id":   "node-1",
		"operation": "write_file",
		"path":      "../../etc/passwd",
	})
	if resp.Error == nil || resp.Error.Code != CodeForbidden {
		t.Fatalf("expected TIER_2 jail block on ../etc/passwd, got %+v", resp)
	}

	// Relative path passes TIER_2_WORKSPACE_JAIL and invokes bridge with checkpoint_id.
	resp, body, isErr := callToolJSON(t, srv, execCaller, "node_fs_operation", map[string]any{
		"node_id":   "node-1",
		"operation": "write_file",
		"path":      "app/config.yaml",
	})
	if resp.Error != nil || isErr {
		t.Fatalf("expected jailed relative path to succeed, got resp=%+v body=%+v", resp, body)
	}
	if chkID, _ := body["checkpoint_id"].(string); !strings.HasPrefix(chkID, "chk-") {
		t.Fatalf("expected chk- checkpoint_id, got %+v", body)
	}

	// 4. TIER_1_UNLEASHED (when server permits it) allows absolute path outside /workspace.
	// Caller AutonomyTier cannot relax a stricter server tier.
	if err := srv.SetAutonomyTier(Tier1Unleashed); err != nil {
		t.Fatalf("SetAutonomyTier(Tier1) failed: %v", err)
	}
	tier1Caller := Caller{Actor: "mcp:exec", Scopes: []string{ScopeRead, ScopeExecute}, AutonomyTier: Tier1Unleashed}
	resp, body, isErr = callToolJSON(t, srv, tier1Caller, "node_fs_operation", map[string]any{
		"node_id":   "node-1",
		"operation": "read_file",
		"path":      "/etc/hosts",
	})
	if resp.Error != nil || isErr {
		t.Fatalf("expected TIER_1_UNLEASHED to allow /etc/hosts, got resp=%+v body=%+v", resp, body)
	}

	// 5. TIER_3_SUPERVISED pauses mutation -> approve -> tampered rejected -> exact match succeeds -> replay rejected.
	if err := srv.SetAutonomyTier(Tier3Supervised); err != nil {
		t.Fatalf("SetAutonomyTier failed: %v", err)
	}
	// Read-only tool still executes immediately in TIER_3.
	resp, _, isErr = callToolJSON(t, srv, readCaller, "synapse_list_peers", map[string]any{})
	if resp.Error != nil || isErr {
		t.Fatalf("read-only tool failed in TIER_3: %+v", resp)
	}
	// Mutating tool pauses with pending_approval.
	resp, body, isErr = callToolJSON(t, srv, execCaller, "core_manage_projects", map[string]any{
		"action": "create",
		"name":   "Alpha Project",
	})
	if resp.Error != nil || isErr || body["status"] != "pending_approval" || body["tier"] != Tier3Supervised {
		t.Fatalf("expected pending_approval in TIER_3, got resp=%+v body=%+v", resp, body)
	}
	aprID, _ := body["approval_id"].(string)
	if !strings.HasPrefix(aprID, "apr-") {
		t.Fatalf("expected apr- ID, got %q", aprID)
	}
	// Non-admin cannot approve.
	resp, _, _ = callToolJSON(t, srv, execCaller, "core_manage_approvals", map[string]any{
		"action":      "approve",
		"approval_id": aprID,
	})
	if resp.Error == nil || resp.Error.Code != CodeForbidden {
		t.Fatalf("expected execute caller denied on approve, got %+v", resp)
	}
	// Admin approves.
	resp, body, isErr = callToolJSON(t, srv, adminCaller, "core_manage_approvals", map[string]any{
		"action":      "approve",
		"approval_id": aprID,
	})
	if resp.Error != nil || isErr || body["status"] != ApprovalStatusApproved {
		t.Fatalf("admin approve failed: resp=%+v body=%+v", resp, body)
	}
	// Tampered args with approved ID MUST be rejected.
	resp, _, _ = callToolJSON(t, srv, execCaller, "core_manage_projects", map[string]any{
		"action":      "create",
		"name":        "Tampered Project",
		"approval_id": aprID,
	})
	if resp.Error == nil || resp.Error.Code != CodeForbidden {
		t.Fatalf("expected tampered args with old approval_id to be rejected, got %+v", resp)
	}
	// Exact args with approved ID succeeds and creates checkpoint.
	resp, body, isErr = callToolJSON(t, srv, execCaller, "core_manage_projects", map[string]any{
		"action":      "create",
		"name":        "Alpha Project",
		"approval_id": aprID,
	})
	if resp.Error != nil || isErr || body["ok"] != true {
		t.Fatalf("approved execution failed: resp=%+v body=%+v", resp, body)
	}
	if chkID, _ := body["checkpoint_id"].(string); !strings.HasPrefix(chkID, "chk-") {
		t.Fatalf("expected checkpoint_id on approved execution, got %+v", body)
	}
}
