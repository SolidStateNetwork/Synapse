package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

type stubNodes struct {
	nodes []hub.NodeSummary
}

func (n stubNodes) SnapshotNodes() []hub.NodeSummary { return n.nodes }

type stubHealth struct {
	hosts   []store.HostMetric
	history map[string][]store.HostMetric
}

func (h stubHealth) LatestHosts(context.Context) ([]store.HostMetric, error) { return h.hosts, nil }
func (h stubHealth) HostMetrics(_ context.Context, nodeID string, limit int) ([]store.HostMetric, error) {
	items := h.history[nodeID]
	if limit < len(items) {
		items = items[:limit]
	}
	return items, nil
}

type stubLogs struct {
	available bool
	res       logsvc.QueryResult
	err       error
}

func (l stubLogs) ModuleAvailable(context.Context) bool { return l.available }
func (l stubLogs) Query(context.Context, logsvc.QueryInput) (logsvc.QueryResult, error) {
	return l.res, l.err
}

type stubGateway struct{}

func (stubGateway) ProbeCoreGateway(context.Context) (bool, bool, int, string) {
	return true, true, 1, ""
}

func TestReadOnlyToolsWithRealStoreVaultAndAudit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	const secretVal = "TopSecretVaultValue777"
	if err := v.Set(ctx, PurposeProjectSecrets, "demo-proj", "DB_PASSWORD", []byte(secretVal)); err != nil {
		t.Fatal(err)
	}
	projSvc, err := projects.NewService(st, aud)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projSvc.Create(ctx, "admin", projects.CreateInput{ID: "demo-proj", Name: "Demo Project", Description: "Test"}); err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(dataDir, "projects", "demo-proj")
	wsDir := filepath.Join(dataDir, "workspaces", "demo-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte("# Arch\nService alpha port 8080\n"+secretVal), 0o600)
	_ = os.WriteFile(filepath.Join(projDir, "State.json"), []byte(`{"project_id":"demo-proj","visibility":"private","assigned_nodes":["node-1"],"registered_services":[{"service_id":"svc-a","port":8080}],"active_cartridges":["docker-first"]}`), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "app.log"), []byte("INFO start\nERROR failed with "+secretVal+"\n"), 0o600)

	nowStr := time.Now().UTC().Format(time.RFC3339)
	healthStub := stubHealth{
		hosts: []store.HostMetric{{NodeID: "node-1", TS: nowStr, Online: true, CPUPercent: 12.5}},
		history: map[string][]store.HostMetric{
			"node-1": {{NodeID: "node-1", TS: nowStr, Online: true, CPUPercent: 12.5, RAMPercent: 30.0}},
		},
	}
	srv, err := New(Config{
		Store:    st,
		Audit:    aud,
		Secrets:  v,
		Nodes:    stubNodes{nodes: []hub.NodeSummary{{NodeID: "node-1", Tier: tunnelv1.Tier2WorkspaceJail, Online: true, RemoteAddr: "127.0.0.1:50000"}}},
		Health:   healthStub,
		Logs:     stubLogs{available: false},
		Projects: projSvc,
		Gateway:  stubGateway{},
		DataDir:  dataDir,
		Version:  "v2.5.1",
	})
	if err != nil {
		t.Fatal(err)
	}

	caller := Caller{Actor: "mcp:key:read1", KeyID: "read1", Scopes: []string{ScopeRead}, ProjectID: "demo-proj"}
	callTool := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		resp := srv.HandleBytes(ctx, caller, raw)
		if resp.Error != nil {
			t.Fatalf("tool %s returned RPC error: %+v", name, resp.Error)
		}
		res := resp.Result.(CallToolResult)
		text := res.Content[0].Text
		if strings.Contains(text, secretVal) {
			t.Fatalf("tool %s leaked Vault secret!", name)
		}
		return text, res.IsError
	}

	// 1. synapse_list_peers
	txt, isErr := callTool("synapse_list_peers", map[string]any{"project_id": "demo-proj"})
	if isErr || !strings.Contains(txt, "node-1") {
		t.Fatalf("synapse_list_peers unexpected: err=%v %s", isErr, txt)
	}

	// 2. synapse_get_project_state (keeps key names, scrubs value)
	txt, isErr = callTool("synapse_get_project_state", map[string]any{"project_id": "demo-proj"})
	if isErr || !strings.Contains(txt, "DB_PASSWORD") || !strings.Contains(txt, RedactedPlaceholder) {
		t.Fatalf("synapse_get_project_state unexpected: err=%v %s", isErr, txt)
	}

	// 3. core_vault_search
	txt, isErr = callTool("core_vault_search", map[string]any{"query": "alpha", "scope": "all"})
	if isErr || !strings.Contains(txt, "Service alpha") {
		t.Fatalf("core_vault_search unexpected: err=%v %s", isErr, txt)
	}

	// 4. core_tail_service_logs (offline workspace fallback)
	txt, isErr = callTool("core_tail_service_logs", map[string]any{"service_id": "demo-proj/app.log", "lines": 10})
	if isErr || !strings.Contains(txt, "ERROR failed") || !strings.Contains(txt, `"module_available": false`) {
		t.Fatalf("core_tail_service_logs fallback unexpected: err=%v %s", isErr, txt)
	}

	// 5. core_get_node_telemetry_history
	txt, isErr = callTool("core_get_node_telemetry_history", map[string]any{"node_id": "node-1"})
	if isErr || !strings.Contains(txt, "12.5") {
		t.Fatalf("core_get_node_telemetry_history unexpected: err=%v %s", isErr, txt)
	}

	// 6. core_system_ota_status
	txt, isErr = callTool("core_system_ota_status", map[string]any{"inspect_nodes": true})
	if isErr || !strings.Contains(txt, "v2.5.1") || !strings.Contains(txt, "node-1") {
		t.Fatalf("core_system_ota_status unexpected: err=%v %s", isErr, txt)
	}

	// 7. core_run_platform_self_test (6 stages) & toggle_debug denied
	txt, isErr = callTool("core_run_platform_self_test", map[string]any{"action": "self_test"})
	if isErr || !strings.Contains(txt, `"all_passed": true`) || !strings.Contains(txt, "sqlite_store") || !strings.Contains(txt, "vault_metadata") {
		t.Fatalf("core_run_platform_self_test unexpected: err=%v %s", isErr, txt)
	}
	denyRaw := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"core_run_platform_self_test","arguments":{"action":"toggle_debug"}}}`)
	denyResp := srv.HandleBytes(ctx, caller, denyRaw)
	if denyResp.Error == nil || denyResp.Error.Code != CodeForbidden {
		t.Fatalf("expected -32001 for toggle_debug, got %+v", denyResp)
	}

	// 8. node_deep_search across all 6 modes
	for _, mode := range []string{"content_grep", "file_find", "log_scan", "process_and_port_map", "sqlite_inspect", "security_forensics"} {
		txt, isErr = callTool("node_deep_search", map[string]any{"node_id": "node-1", "search_mode": mode, "query": "ERROR", "target_dir": "demo-proj"})
		if isErr {
			t.Fatalf("node_deep_search mode=%s failed: %s", mode, txt)
		}
	}

	// Traversal rejection in node_deep_search
	travResp := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"node_deep_search","arguments":{"node_id":"node-1","search_mode":"file_find","target_dir":"../../etc"}}}`))
	if travResp.Error == nil || travResp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 for target_dir traversal, got %+v", travResp)
	}

	// Audit chain must remain intact
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid || rep.TotalEntries < 10 {
		t.Fatalf("audit chain invalid or incomplete: rep=%+v err=%v", rep, err)
	}
}
