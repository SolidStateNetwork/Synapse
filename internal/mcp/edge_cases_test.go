package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type stubGWOffline struct{ conf bool }

func (g stubGWOffline) ProbeCoreGateway(context.Context) (bool, bool, int, string) {
	return g.conf, false, 0, "timeout"
}

func TestEdgePathsAndHighCoverage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Protocol edge cases
	if _, _, _, errResp := parseRequest([]byte("   ")); errResp == nil || errResp.Error.Code != CodeInvalidRequest {
		t.Fatalf("expected invalid request for blank payload")
	}
	if _, _, _, errResp := parseRequest([]byte(`{"jsonrpc":"2.0","id":null,"method":"ping"}`)); errResp != nil {
		t.Fatalf("expected null id valid, got %+v", errResp)
	}
	if _, _, _, errResp := parseRequest([]byte(`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`)); errResp == nil || errResp.Error.Code != CodeInvalidRequest {
		t.Fatalf("expected object id rejected")
	}
	if err := decodeStrictJSON([]byte("null"), &struct{}{}); err == nil {
		t.Fatalf("expected null rejected by decodeStrictJSON")
	}
	if err := decodeStrictJSON([]byte(`{} {}`), &struct{}{}); err == nil {
		t.Fatalf("expected trailing token rejected")
	}

	// Rate limiter defaults and clamping
	rl := NewRateLimiter(nil)
	if d := rl.Allow("", 0); !d.Allowed || d.Limit != DefaultRateLimitPerMin {
		t.Fatalf("unexpected default rate limit decision: %+v", d)
	}
	if d := rl.Allow("big", 5000); !d.Allowed || d.Limit != 1200 {
		t.Fatalf("expected limit clamped to 1200, got %+v", d)
	}

	// ScrubValue on typed struct and non-ASCII/control strings
	type sampleStruct struct {
		Password string `json:"password"`
		Note     string `json:"note"`
		Count    int    `json:"count"`
	}
	cleaned := ScrubValue(sampleStruct{Password: "pw123456", Note: "ok\x00\x07\x1b[32mhi\x1b[0m\r\n", Count: 3}, []string{"short", "LongSecretVal123"})
	m := cleaned.(map[string]any)
	if m["password"] != RedactedPlaceholder || strings.Contains(m["note"].(string), "\x00") || strings.Contains(m["note"].(string), "\x1b") {
		t.Fatalf("unexpected scrubbed struct: %#v", m)
	}

	// Resources: bad scopes, invalid project_id, missing params, and store-absent fallbacks
	srv, err := New(Config{Audit: nil})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterTool(ToolDefinition{}, ScopeRead, nil); err == nil {
		t.Fatalf("expected invalid RegisterTool error")
	}
	if resp := srv.HandleBytes(ctx, Caller{}, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`)); resp.Error == nil || resp.Error.Code != CodeForbidden {
		t.Fatalf("expected -32001 on resources/list without read scope")
	}
	if resp := srv.HandleBytes(ctx, Caller{Scopes: []string{ScopeRead}}, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"project_id":"BAD"}}`)); resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 on bad project_id")
	}
	if resp := srv.HandleBytes(ctx, Caller{Scopes: []string{ScopeRead}}, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":""}}`)); resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 on empty uri")
	}
	if resp := srv.HandleBytes(ctx, Caller{Scopes: []string{ScopeRead}}, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"synapse://demo-proj/Architecture.md"}}`)); resp.Error != nil {
		t.Fatalf("expected empty fallback for missing Architecture.md, got %+v", resp.Error)
	}
	if resp := srv.HandleBytes(ctx, Caller{Scopes: []string{ScopeRead}}, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"core_run_platform_self_test","arguments":{"action":"bad"}}}`)); resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 on invalid self_test action")
	}
	if resp := srv.HandleBytes(ctx, Caller{Scopes: []string{ScopeRead}}, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"core_run_platform_self_test","arguments":{"action":"self_test"}}}`)); resp.Error != nil {
		t.Fatalf("expected WARN self_test when deps nil, got %+v", resp.Error)
	}

	// Gateway offline & standalone self-test branches + logs module live query branch
	dataDir := t.TempDir()
	wsDir := filepath.Join(dataDir, "workspaces", "demo-proj")
	cartDir := filepath.Join(dataDir, "cartridges")
	_ = os.MkdirAll(wsDir, 0o700)
	_ = os.MkdirAll(cartDir, 0o700)
	_ = os.WriteFile(filepath.Join(cartDir, "custom-rule.md"), []byte("# rule"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "notes.txt"), []byte("hello alpha\nworld"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "sub.log"), []byte("ERROR boom\n"), 0o600)

	srv2, _ := New(Config{
		DataDir: dataDir,
		Gateway: stubGWOffline{conf: true},
		Logs: stubLogs{
			available: true,
			res: logsvc.QueryResult{
				OK:      true,
				Entries: []logsvc.QueryEntry{{TS: time.Now().UTC().Format(time.RFC3339), Level: "error", Message: "ERROR live"}},
			},
		},
	})
	readCaller := Caller{Actor: strings.Repeat("a", 95), Scopes: []string{ScopeRead}, ProjectID: "demo-proj"}
	// Live logs via docker container and journald unit
	for _, args := range []map[string]any{
		{"container_name": "app", "lines": 10},
		{"unit_name": "nginx.service", "lines": json.Number("15")},
	} {
		out, isErr, execErr := srv2.toolCoreTailServiceLogs(ctx, readCaller, args)
		if execErr != nil || isErr {
			t.Fatalf("live log query failed: err=%v isErr=%v out=%v", execErr, isErr, out)
		}
	}
	// Invalid lines argument
	if _, _, err := srv2.toolCoreTailServiceLogs(ctx, readCaller, map[string]any{"lines": 999}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid params for lines=999")
	}
	if _, _, err := srv2.toolCoreTailServiceLogs(ctx, readCaller, map[string]any{"lines": 1.5}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid params for float lines")
	}
	// OTA without nodes + self_test with offline gateway
	if _, _, err := srv2.toolCoreSystemOTAStatus(ctx, readCaller, map[string]any{"inspect_nodes": "bad"}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid params for non-bool inspect_nodes")
	}
	if _, _, err := srv2.toolCorePlatformSelfTest(ctx, readCaller, map[string]any{"action": "self_test"}); err != nil {
		t.Fatalf("self_test with offline gateway failed: %v", err)
	}
	// Search with file glob, invalid regex, cartridges, and empty scopes
	for _, args := range []map[string]any{
		{"node_id": "n1", "search_mode": "content_grep", "query": "[unclosed", "file_glob": "*.txt"},
		{"node_id": "n1", "search_mode": "file_find", "query": "notes", "file_glob": "*.txt"},
		{"node_id": "n1", "search_mode": "log_scan"},
	} {
		if _, _, err := srv2.toolNodeDeepSearch(ctx, readCaller, args); err != nil {
			t.Fatalf("node_deep_search %v failed: %v", args, err)
		}
	}
	if _, _, err := srv2.toolCoreVaultSearch(ctx, readCaller, map[string]any{"scope": "bad"}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid scope error")
	}
	if _, _, err := srv2.toolCoreVaultSearch(ctx, readCaller, map[string]any{"scope": "cartridges"}); err != nil {
		t.Fatalf("cartridges vault search failed: %v", err)
	}
	if _, _, err := srv2.toolCoreGetNodeTelemetryHistory(ctx, readCaller, map[string]any{"node_id": "../bad"}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid node_id error")
	}

	// Store-backed fallback for OTA and telemetry without HealthReader
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv3, _ := New(Config{
		Store:   st,
		DataDir: dataDir,
		Nodes:   stubNodes{nodes: []hub.NodeSummary{{NodeID: "n1", Online: true}}},
		Gateway: stubGWOffline{conf: false},
	})
	if _, _, err := srv3.toolCoreGetNodeTelemetryHistory(ctx, readCaller, map[string]any{"node_id": "n1"}); err != nil {
		t.Fatalf("telemetry store fallback failed: %v", err)
	}
	if _, _, err := srv3.toolCoreSystemOTAStatus(ctx, readCaller, map[string]any{"inspect_nodes": true}); err != nil {
		t.Fatalf("OTA store fallback failed: %v", err)
	}
	if _, _, err := srv3.toolCorePlatformSelfTest(ctx, readCaller, map[string]any{"action": "self_test"}); err != nil {
		t.Fatalf("standalone self_test failed: %v", err)
	}

	// ServeStdio nil validation
	if err := ServeStdio(ctx, nil, nil, nil, nil, readCaller); err == nil {
		t.Fatalf("expected ServeStdio nil error")
	}
	// Cancel context inside ServeStdio
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := ServeStdio(cancelCtx, srv3, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &strings.Builder{}, nil, readCaller); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context canceled, got %v", err)
	}
}

type stubProjectLister struct{ list []projects.Project }

func (p stubProjectLister) List(context.Context) ([]projects.Project, error) { return p.list, nil }

type stubModuleLister struct{ mods []store.ModuleStateRecord }

func (m stubModuleLister) ListModules(context.Context) []store.ModuleStateRecord { return m.mods }

type stubJobStats struct{ st jobs.Stats }

func (j stubJobStats) Stats(context.Context) (jobs.Stats, error) { return j.st, nil }

func TestAdditionalBranchesForHighCoverage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.UpsertNode(ctx, store.NodeRecord{NodeID: "store-node-1", Tier: "TIER_2_WORKSPACE_JAIL", Online: true}); err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(dataDir, "projects", "dir-proj")
	if err := os.MkdirAll(filepath.Join(projDir, "Architecture.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	wsDir := filepath.Join(dataDir, "workspaces", "ws-sub")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "app.log"), []byte("INFO ok\nFATAL disk\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{
		Store:    st,
		Audit:    &stubAudit{},
		Secrets:  &stubSecrets{values: map[string]map[string][]byte{"proj-a": {"KEY_A": []byte("ValueSecret12345")}}},
		Health:   stubHealth{hosts: []store.HostMetric{{NodeID: "health-node-1", Online: true, CPUPercent: 5.5}}},
		Projects: stubProjectLister{list: []projects.Project{{ID: "fallback-proj", Name: "Fallback", Description: "Desc", Source: "native"}}},
		Modules:  stubModuleLister{mods: []store.ModuleStateRecord{{Name: "echo", Status: "failed", CircuitState: "open"}}},
		Jobs:     stubJobStats{st: jobs.Stats{Failed: 1, DeadLetter: 1}},
		DataDir:  dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	caller := Caller{Actor: "reader", Scopes: []string{ScopeRead}, ProjectID: "fallback-proj"}

	// buildSanitizedStateJSON from Projects.List fallback
	stJSON := srv.buildSanitizedStateJSON(ctx, "fallback-proj", nil, false, nil)
	if !strings.Contains(stJSON, `"Fallback"`) {
		t.Fatalf("expected project fallback metadata, got %s", stJSON)
	}

	// Non-regular directory target rejected in readJailedProjectFile
	if _, _, err := readJailedProjectFile(dataDir, "dir-proj", "Architecture.md"); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected directory resource rejected, got %v", err)
	}

	// Invalid resources/read & resources/list JSON
	if resp := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"bad":1}}`)); resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 for unknown resources/list param")
	}
	if resp := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"bad":1}}`)); resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 for unknown resources/read param")
	}

	// Unknown arg rejected on read-only tools
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"synapse_list_peers", map[string]any{"unknown": 1}},
		{"synapse_get_project_state", map[string]any{"unknown": 1}},
		{"core_vault_search", map[string]any{"unknown": 1}},
		{"core_tail_service_logs", map[string]any{"unknown": 1}},
		{"core_get_node_telemetry_history", map[string]any{"unknown": 1}},
		{"core_system_ota_status", map[string]any{"unknown": 1}},
		{"core_run_platform_self_test", map[string]any{"action": "self_test", "unknown": 1}},
		{"node_deep_search", map[string]any{"node_id": "n1", "search_mode": "file_find", "unknown": 1}},
	} {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tc.name, "arguments": tc.args}})
		resp := srv.HandleBytes(ctx, caller, raw)
		if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
			t.Errorf("%s unknown arg: got %+v, want -32602", tc.name, resp)
		}
	}

	// list_peers merges Store.ListNodes + Health.LatestHosts
	peersOut, _, err := srv.toolSynapseListPeers(ctx, caller, map[string]any{})
	if err != nil {
		t.Fatalf("toolSynapseListPeers: %v", err)
	}
	pb, _ := json.Marshal(peersOut)
	if !strings.Contains(string(pb), "store-node-1") || !strings.Contains(string(pb), "health-node-1") {
		t.Fatalf("expected merged peers, got %s", pb)
	}

	// telemetry without node_id picks first LatestHosts node
	telOut, _, err := srv.toolCoreGetNodeTelemetryHistory(ctx, caller, map[string]any{})
	if err != nil || !strings.Contains(mustJSON(telOut), "health-node-1") {
		t.Fatalf("expected default node telemetry, got %v %v", telOut, err)
	}

	// OTA status, self_test with unhealthy module and failed jobs, process map with modules
	otaOut, _, err := srv.toolCoreSystemOTAStatus(ctx, caller, map[string]any{"inspect_nodes": true})
	if err != nil || !strings.Contains(mustJSON(otaOut), "echo") {
		t.Fatalf("expected modules in OTA status, got %v %v", otaOut, err)
	}
	stOut, _, err := srv.toolCorePlatformSelfTest(ctx, caller, map[string]any{"action": "self_test"})
	if err != nil || !strings.Contains(mustJSON(stOut), "WARN") {
		t.Fatalf("expected WARN in self_test with unhealthy module/jobs, got %v %v", stOut, err)
	}
	pmOut := srv.deepSearchProcessMap(ctx, "health-node-1")
	if !strings.Contains(mustJSON(pmOut), "echo") {
		t.Fatalf("expected modules in process map, got %v", pmOut)
	}

	// readWorkspaceLogTail ignores blank lines and flags FATAL; ServeStdio trims CRLF/tabs
	entries, det := readWorkspaceLogTail(dataDir, "ws-sub/app.log", 10)
	if len(entries) != 2 || len(det) != 1 {
		t.Fatalf("unexpected log tail: entries=%v det=%v", entries, det)
	}
	var outBuf strings.Builder
	if err := ServeStdio(ctx, srv, strings.NewReader(" \t\r\n{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\r\n"), &outBuf, nil, caller); err != nil {
		t.Fatalf("ServeStdio CRLF: %v", err)
	}
	if !strings.Contains(outBuf.String(), `"result":{}`) {
		t.Fatalf("expected ping result, got %s", outBuf.String())
	}

	// resolveKnownSecrets error path when secret store fails
	errSrv, _ := New(Config{Store: st, Secrets: &stubSecrets{err: errors.New("vault locked")}})
	if err := st.PutVaultEntry(ctx, store.VaultRecord{Scope: "p1", SecretKey: "K", Purpose: PurposeProjectSecrets, Nonce: []byte("n"), Ciphertext: []byte("c")}); err == nil {
		if resp := errSrv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"synapse://p1/State.json"}}`)); resp.Error == nil || resp.Error.Code != CodeInternalError {
			t.Fatalf("expected -32603 on vault error, got %+v", resp)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestFinalCoverageBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDir := filepath.Join(dataDir, "workspaces", "p1")
	_ = os.MkdirAll(filepath.Join(wsDir, ".git"), 0o700)
	_ = os.WriteFile(filepath.Join(wsDir, ".git", "config"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "Secrets.enc"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "alpha.txt"), []byte(strings.Repeat("line\n", 80)), 0o600)
	outside := filepath.Join(t.TempDir(), "out.txt")
	_ = os.WriteFile(outside, []byte("secret"), 0o600)
	_ = os.Symlink(outside, filepath.Join(wsDir, "link.txt"))

	srv, _ := New(Config{DataDir: dataDir, Audit: &stubAudit{}})
	caller := Caller{Actor: "", Scopes: []string{ScopeRead}, ProjectID: "p1"}

	// Register a tool returning a generic error and a huge output to test error & truncation paths.
	_ = srv.RegisterTool(ToolDefinition{Name: "test_err_tool"}, ScopeRead, func(context.Context, Caller, map[string]any) (any, bool, error) {
		return nil, true, errors.New("boom")
	})
	_ = srv.RegisterTool(ToolDefinition{Name: "test_big_tool"}, ScopeRead, func(context.Context, Caller, map[string]any) (any, bool, error) {
		return map[string]any{"data": strings.Repeat("Z", MaxToolOutputBytes+128)}, false, nil
	})
	if r := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test_err_tool","arguments":{}}}`)); r.Error != nil || !r.Result.(CallToolResult).IsError {
		t.Fatalf("expected isError result, got %+v", r)
	}
	if r := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"test_big_tool","arguments":{}}}`)); r.Error != nil || !strings.Contains(r.Result.(CallToolResult).Content[0].Text, "[truncated]") {
		t.Fatalf("expected truncated output, got %+v", r)
	}

	// Protocol MarshalJSON nil Result -> {}
	b, _ := json.Marshal(Response{JSONRPC: "2.0", ID: 1})
	if !strings.Contains(string(b), `"result":{}`) {
		t.Fatalf("expected empty result object, got %s", b)
	}
	// ScrubValue nil and func fallback
	if ScrubValue(nil, nil) != nil || ScrubValue(func() {}, nil) != "redacted-non-json" {
		t.Fatalf("unexpected ScrubValue nil/func result")
	}

	// Search helpers edge branches (empty query, >60 lines, symlink skip, non-matching glob, empty wsRoot)
	if lines := filterDocLines("", "x"); len(lines) != 0 {
		t.Fatalf("expected empty doc lines")
	}
	if lines := filterDocLines(strings.Repeat("a\n", 70), ""); len(lines) != 60 {
		t.Fatalf("expected capped 60 lines, got %d", len(lines))
	}
	if res := filterJSONSlice([]any{map[string]any{"k": "v"}}, ""); len(res) != 1 {
		t.Fatalf("expected unfiltered slice")
	}
	if res := filterJSONSlice("not-a-slice", "x"); len(res) != 0 {
		t.Fatalf("expected empty slice for non-slice input")
	}
	if got := searchWorkspaceLines("", "", "x", "", false, 1, nil); len(got) != 0 {
		t.Fatalf("expected empty matches when scanRoot empty")
	}
	if got := findWorkspaceFiles("", "", "", ""); len(got) != 0 {
		t.Fatalf("expected empty files when scanRoot empty")
	}
	_ = searchWorkspaceLines(filepath.Join(dataDir, "workspaces"), wsDir, "line", "*.nomatch", false, 1, nil)
	_ = findWorkspaceFiles(filepath.Join(dataDir, "workspaces"), wsDir, "nomatch", "*.txt")
	_ = findWorkspaceFiles(filepath.Join(dataDir, "workspaces"), wsDir, "", "*.nomatch")
	_ = findWorkspaceFiles(filepath.Join(dataDir, "workspaces"), wsDir, "alpha", "*.txt")
	if _, ok := resolveContainedWorkspacePath(dataDir, "p1/link.txt"); ok {
		t.Fatalf("expected symlink rejected by resolveContainedWorkspacePath")
	}
	if _, ok := resolveContainedWorkspacePath(dataDir, "../escape"); ok {
		t.Fatalf("expected traversal rejected by resolveContainedWorkspacePath")
	}
	if entries, _ := readWorkspaceLogTail(dataDir, "p1/link.txt", 10); len(entries) != 0 {
		t.Fatalf("expected symlink rejected by readWorkspaceLogTail")
	}
	if entries, _ := readWorkspaceLogTail(dataDir, "", 10); len(entries) != 0 {
		t.Fatalf("expected empty target handled cleanly")
	}
	if _, err := readBoundedFile(filepath.Join(wsDir, "missing.txt"), 100); err == nil {
		t.Fatalf("expected error on missing bounded file")
	}
	if _, _, err := srv.toolCoreVaultSearch(ctx, caller, map[string]any{"query": strings.Repeat("q", 257)}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid params on >256 rune query")
	}
	if _, _, err := srv.toolNodeDeepSearch(ctx, caller, map[string]any{"node_id": "n1", "search_mode": "bad"}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid params on bad search_mode")
	}
	// Rate limiter eviction with live unexpired buckets
	now := time.Date(2026, 12, 19, 2, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(func() time.Time { return now })
	for i := 0; i < MaxRateLimitBuckets+3; i++ {
		rl.Allow("live-"+jsonInt(i), 10)
		now = now.Add(time.Millisecond)
	}
	if len(rl.buckets) > MaxRateLimitBuckets {
		t.Fatalf("live eviction failed: %d", len(rl.buckets))
	}
	// Evict with empty bucket map check + project_id validation errors
	if _, _, err := srv.toolSynapseListPeers(ctx, caller, map[string]any{"project_id": "BAD"}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid project_id error")
	}
	if _, _, err := srv.toolSynapseGetProjectState(ctx, caller, map[string]any{"project_id": "BAD"}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid project_id error")
	}
	// Remove empty dataDir guard check
	if _, exists, err := readJailedProjectFile("", "p1", "State.json"); err != nil || exists {
		t.Fatalf("expected empty dataDir noop")
	}
	// Invalid tool name in parse/dispatch
	if _, _, err := srv.toolCoreTailServiceLogs(ctx, caller, map[string]any{"port": 99999}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid port error")
	}
	if _, _, err := srv.toolNodeDeepSearch(ctx, caller, map[string]any{"node_id": "n1", "search_mode": "file_find", "context_lines": 99}); !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("expected invalid context_lines error")
	}
	// Check non-regular symlink in readJailedProjectFile + invalid JSON in State.json
	pDir := filepath.Join(dataDir, "projects", "bad-json")
	_ = os.MkdirAll(pDir, 0o700)
	_ = os.WriteFile(filepath.Join(pDir, "State.json"), []byte("{not-json"), 0o600)
	_ = os.WriteFile(filepath.Join(pDir, "Audit.jsonl"), []byte("\n{bad\n{\"msg\":\"ok\"}\n"), 0o600)
	if r := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"synapse://bad-json/State.json"}}`)); r.Error != nil {
		t.Fatalf("expected fallback on invalid State.json")
	}
	if r := srv.HandleBytes(ctx, caller, []byte(`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"synapse://bad-json/Audit.jsonl"}}`)); r.Error != nil {
		t.Fatalf("expected valid line parsed from Audit.jsonl")
	}
}
