package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const (
	smokeVaultSecret = "SmokeVaultSecret987654"
	smokeInternalTok = "smoke-internal-token-0123456789abcdef"
	smokeJoinToken   = "syn_join_smoke_one_time_token_12345"
)

func seedSmokeDataDir(t *testing.T) (string, string, string) {
	t.Helper()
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
	if err := v.Set(ctx, "project-secrets", "demo-proj", "SMOKE_SECRET", []byte(smokeVaultSecret)); err != nil {
		t.Fatal(err)
	}
	outbox, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	aiSvc, err := aisvc.New(aisvc.Config{Store: st, Audit: aud, Outbox: outbox, Secrets: v})
	if err != nil {
		t.Fatal(err)
	}
	adminKeyA, err := aiSvc.CreateMCPKey(ctx, "admin", "SmokeAdminA", []string{"read", "execute", "admin"}, "")
	if err != nil {
		t.Fatal(err)
	}
	adminKeyB, err := aiSvc.CreateMCPKey(ctx, "admin", "SmokeAdminB", []string{"read", "execute", "admin"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, ".synapse-internal.token"), []byte(smokeInternalTok), 0o600); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(dataDir, "projects", "demo-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte("# Smoke\nsecret="+smokeVaultSecret+"\n"), 0o600)
	return dataDir, adminKeyA.PlaintextKey, adminKeyB.PlaintextKey
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func mcpHTTPPost(t *testing.T, url, bearer string, id int, method string, params any) (map[string]any, string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", method, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s status=%d body=%s", method, resp.StatusCode, string(raw))
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("invalid JSON response: %v body=%s", err, string(raw))
	}
	return env, string(raw)
}

func parseToolResult(t *testing.T, env map[string]any) (map[string]any, bool) {
	t.Helper()
	if errObj, hasErr := env["error"]; hasErr && errObj != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", errObj)
	}
	res := env["result"].(map[string]any)
	isErr, _ := res["isError"].(bool)
	content := res["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	var body map[string]any
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatalf("tool text not JSON: %v (%s)", err, text)
	}
	return body, isErr
}

func callTier3Approved(t *testing.T, url, key string, seq *int, tool string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	*seq++
	env1, raw1 := mcpHTTPPost(t, url, key, *seq, "tools/call", map[string]any{"name": tool, "arguments": args})
	body1, isErr1 := parseToolResult(t, env1)
	if isErr1 || body1["status"] != "pending_approval" {
		t.Fatalf("%s expected pending_approval, got isErr=%v body=%+v", tool, isErr1, body1)
	}
	aprID, _ := body1["approval_id"].(string)
	if !strings.HasPrefix(aprID, "apr-") {
		t.Fatalf("%s missing apr- prefix: %q", tool, aprID)
	}

	*seq++
	approveArgs := map[string]any{"action": "approve", "approval_id": aprID}
	if pid, ok := args["project_id"].(string); ok && pid != "" {
		approveArgs["project_id"] = pid
	}
	aprEnv, raw2 := mcpHTTPPost(t, url, key, *seq, "tools/call", map[string]any{
		"name":      "core_manage_approvals",
		"arguments": approveArgs,
	})
	aprBody, aprErr := parseToolResult(t, aprEnv)
	if aprErr || aprBody["ok"] != true {
		t.Fatalf("approve %s failed: %+v", aprID, aprBody)
	}

	argsWithApr := make(map[string]any, len(args)+1)
	for k, v := range args {
		argsWithApr[k] = v
	}
	argsWithApr["approval_id"] = aprID
	*seq++
	env2, raw3 := mcpHTTPPost(t, url, key, *seq, "tools/call", map[string]any{"name": tool, "arguments": argsWithApr})
	body2, isErr2 := parseToolResult(t, env2)
	if chk, _ := body2["checkpoint_id"].(string); !strings.HasPrefix(chk, "chk-") {
		t.Fatalf("%s expected chk- checkpoint_id, got %+v", tool, body2)
	}
	return body2, isErr2, raw1 + "\n" + raw2 + "\n" + raw3
}

func TestCompiledBinaryMCPBridgeSmokeHTTPAndStdio(t *testing.T) {
	dataDir, adminKey, adminKeyB := seedSmokeDataDir(t)
	binPath := filepath.Join(t.TempDir(), "synapse-smoke")
	build := exec.Command("go", "build", "-o", binPath, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 build failed: %v\n%s", err, out)
	}

	// Fake loopback core-gateway token endpoint.
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tokens" || r.Header.Get("X-Synapse-Internal-Token") != smokeInternalTok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      smokeJoinToken,
			"project_id": "demo-proj",
			"tier":       "TIER_2_WORKSPACE_JAIL",
			"expires_at": "2027-01-01T00:00:00Z",
		})
	}))
	defer gw.Close()

	// --- HTTP Mode under TIER_3_SUPERVISED ---
	listenAddr := freeLoopbackAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srvCmd := exec.CommandContext(ctx, binPath,
		"--listen", listenAddr,
		"--data-dir", dataDir,
		"--gateway-control-url", gw.URL,
	)
	srvCmd.Env = append(os.Environ(), "SYNAPSE_MCP_AUTONOMY_TIER=TIER_3_SUPERVISED")
	var srvStderr safeBuffer
	srvCmd.Stderr = &srvStderr
	srvCmd.WaitDelay = 2 * time.Second
	if err := srvCmd.Start(); err != nil {
		cancel()
		t.Fatalf("start synapse HTTP: %v", err)
	}
	stopped := false
	stopServer := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		_ = srvCmd.Wait()
	}
	t.Cleanup(stopServer)

	baseURL := "http://" + listenAddr
	healthClient := &http.Client{Timeout: 5 * time.Second}
	ready := false
	for i := 0; i < 150; i++ {
		resp, err := healthClient.Get(baseURL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		stopServer()
		t.Fatalf("synapse HTTP did not become ready; stderr=%s", srvStderr.String())
	}

	mcpURL := baseURL + "/api/v2/mcp"
	var allHTTP strings.Builder
	seq := 0

	// 1. tools/list: 42 tools, 0 panic tools.
	seq++
	listEnv, rawList := mcpHTTPPost(t, mcpURL, adminKey, seq, "tools/list", map[string]any{})
	allHTTP.WriteString(rawList)
	tools := listEnv["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 42 {
		t.Fatalf("expected 42 tools, got %d", len(tools))
	}
	for _, item := range tools {
		name := item.(map[string]any)["name"].(string)
		if strings.Contains(strings.ToLower(name), "panic") {
			t.Fatalf("forbidden panic tool exposed: %s", name)
		}
	}

	// 2. Exercise wired tools under TIER_3_SUPERVISED (apr-... -> approve -> chk-...).
	pickKey := func() string {
		if (seq/3)%2 == 1 {
			return adminKeyB
		}
		return adminKey
	}
	checkOK := func(tool string, args map[string]any) map[string]any {
		body, isErr, raw := callTier3Approved(t, mcpURL, pickKey(), &seq, tool, args)
		allHTTP.WriteString(raw)
		if isErr || body["ok"] != true {
			t.Fatalf("%s expected ok=true, got isErr=%v body=%+v", tool, isErr, body)
		}
		return body
	}
	checkOK("core_manage_backup", map[string]any{"action": "create", "policy_id": "smoke-bk", "name": "Smoke Backup"})
	checkOK("core_manage_backup", map[string]any{"action": "list"})
	checkOK("core_manage_backup", map[string]any{"action": "delete", "policy_id": "smoke-bk"})
	checkOK("core_manage_firewall", map[string]any{"action": "inspect", "project_id": "demo-proj"})
	checkOK("core_manage_firewall", map[string]any{"action": "apply_profile", "project_id": "demo-proj", "profile": "web_standard"})
	checkOK("node_firewall_control", map[string]any{"action": "inspect", "project_id": "demo-proj"})
	stkOut := checkOK("core_deploy_git_stack", map[string]any{"project_id": "demo-proj", "name": "Smoke Stack", "repo_url": "https://example.invalid/r.git", "port": 8080, "start_command": "echo nope"})
	if stkOut["start_command_stripped"] != true {
		t.Fatalf("expected start_command_stripped=true, got %+v", stkOut)
	}
	checkOK("core_delete_git_stack", map[string]any{"project_id": "demo-proj", "stack_id": "smoke-stack"})
	checkOK("core_manage_domain_tls", map[string]any{"action": "list", "project_id": "demo-proj"})
	checkOK("core_intrusion_scan", map[string]any{"action": "scan", "project_id": "demo-proj"})
	checkOK("core_manage_blueprint", map[string]any{"action": "list", "project_id": "demo-proj"})
	checkOK("core_manage_blueprint", map[string]any{"action": "deploy", "project_id": "demo-proj", "blueprint_id": "health-beacon-4060"})
	checkOK("core_manage_playbooks", map[string]any{"action": "upsert", "project_id": "demo-proj", "id": "pb-smoke", "name": "Smoke PB", "steps": []map[string]any{{"id": "s1", "action": "noop_gate"}}})
	checkOK("core_manage_playbooks", map[string]any{"action": "run_dag", "project_id": "demo-proj", "id": "pb-smoke"})
	checkOK("core_manage_playbooks", map[string]any{"action": "delete", "project_id": "demo-proj", "id": "pb-smoke"})
	expBody := checkOK("core_manage_topology_bundle", map[string]any{"action": "export", "project_id": "demo-proj"})
	impBody := checkOK("core_manage_topology_bundle", map[string]any{"action": "import", "project_id": "demo-proj", "bundle": expBody["bundle"]})
	if impBody["bundle_signature_verified"] != true {
		t.Fatalf("expected bundle_signature_verified=true, got %+v", impBody)
	}
	unsBody, unsErr, unsRaw := callTier3Approved(t, mcpURL, pickKey(), &seq, "core_manage_topology_bundle", map[string]any{
		"action":       "import",
		"project_id":   "demo-proj",
		"bundle":       expBody["bundle"],
		"lexicon_docs": map[string]string{"Architecture.md": "# Unsigned"},
	})
	allHTTP.WriteString(unsRaw)
	if !unsErr || unsBody["status"] != "bridge_error" {
		t.Fatalf("expected unsigned side-payload rejected, got isErr=%v body=%+v", unsErr, unsBody)
	}
	checkOK("core_cluster_canary_exec", map[string]any{"action": "verify_fleet_health", "project_id": "demo-proj"})
	cmdBody, cmdErr, cmdRaw := callTier3Approved(t, mcpURL, pickKey(), &seq, "core_cluster_canary_exec", map[string]any{"action": "canary_rollout", "command": "id"})
	allHTTP.WriteString(cmdRaw)
	if !cmdErr || cmdBody["status"] != "bridge_error" {
		t.Fatalf("expected raw shell command rejected, got isErr=%v body=%+v", cmdErr, cmdBody)
	}
	checkOK("core_manage_cluster_nodes", map[string]any{"action": "list", "project_id": "demo-proj"})
	tokBody := checkOK("synapse_create_join_token", map[string]any{"project_id": "demo-proj", "tier": "TIER_2_WORKSPACE_JAIL", "ttl_minutes": 10})
	notice, _ := tokBody["enrollment_notice"].(string)
	const wantNotice = "Set SYNAPSE_JOIN_TOKEN in the environment and enroll exclusively over https:// (never pass tokens in CLI args or plaintext http:// URLs)."
	if notice != wantNotice {
		t.Fatalf("bad join token notice: %q", notice)
	}
	// Empirically verify mcp.Server ScrubValue redacts syn_join_... token field in responses.
	if tokBody["token"] != "[REDACTED_SECRET]" {
		t.Fatalf("expected mcp.Server ScrubValue to redact token field, got %q", tokBody["token"])
	}

	// 3. Unported Muscle/daemon tools must fail closed with bridge_unavailable.
	for _, unported := range []struct {
		tool string
		args map[string]any
	}{
		{"node_pty_exec", map[string]any{"node_id": "n1", "session_id": "s1", "command": "echo hi"}},
		{"node_fs_operation", map[string]any{"node_id": "n1", "operation": "list_dir", "path": "."}},
		{"core_sqlite_studio", map[string]any{"node_id": "n1", "db_path": "app.db"}},
		{"core_invoke_service_action", map[string]any{"port": 8080, "method": "GET", "path": "/"}},
	} {
		body, isErr, raw := callTier3Approved(t, mcpURL, pickKey(), &seq, unported.tool, unported.args)
		allHTTP.WriteString(raw)
		if !isErr || body["status"] != "bridge_unavailable" {
			t.Fatalf("%s expected bridge_unavailable, got isErr=%v body=%+v", unported.tool, isErr, body)
		}
	}

	// Stop HTTP server cleanly before stdio / audit checks.
	stopServer()

	// --- Stdio Mode ---
	stdioCmd := exec.Command(binPath, "mcp", "stdio", "--data-dir", dataDir, "--project-id", "demo-proj", "--mcp-key-env", "SYNAPSE_SMOKE_MCP_KEY")
	stdioCmd.Env = append(os.Environ(), "SYNAPSE_SMOKE_MCP_KEY="+adminKey)
	stdioCmd.Stdin = strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"core_manage_backup","arguments":{"action":"list"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"core_manage_firewall","arguments":{"action":"inspect"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"core_manage_topology_bundle","arguments":{"action":"export"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"node_pty_exec","arguments":{"node_id":"n1","session_id":"s1","command":"id"}}}`,
	}, "\n") + "\n")
	var stdioOut, stdioErr bytes.Buffer
	stdioCmd.Stdout = &stdioOut
	stdioCmd.Stderr = &stdioErr
	if err := stdioCmd.Run(); err != nil {
		t.Fatalf("synapse mcp stdio failed: %v\nstderr=%s", err, stdioErr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdioOut.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 pure JSON-RPC lines, got %d:\n%s", len(lines), stdioOut.String())
	}
	for i, line := range lines {
		var env map[string]any
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("stdio line %d not JSON: %q", i, line)
		}
		if i == 4 {
			body, isErr := parseToolResult(t, env)
			if !isErr || body["status"] != "bridge_unavailable" {
				t.Fatalf("stdio node_pty_exec expected bridge_unavailable, got %+v", body)
			}
		}
	}

	// Secret leak check across HTTP responses, stdio output, and SQLite DB file.
	combined := allHTTP.String() + "\n" + stdioOut.String()
	for _, secret := range []string{smokeVaultSecret, smokeInternalTok, adminKey, adminKeyB} {
		if strings.Contains(combined, secret) {
			t.Fatalf("secret leaked in MCP output!")
		}
	}
	dbBytes, err := os.ReadFile(filepath.Join(dataDir, "synapse.db"))
	if err != nil {
		dbBytes, _ = os.ReadFile(filepath.Join(dataDir, "core.db"))
	}
	for _, secret := range []string{smokeVaultSecret, smokeInternalTok, adminKey, adminKeyB} {
		if len(dbBytes) > 0 && bytes.Contains(dbBytes, []byte(secret)) {
			t.Fatalf("plaintext secret leaked in SQLite DB!")
		}
	}

	// Audit chain verification.
	verCmd := exec.Command(binPath, "--verify-audit", "--data-dir", dataDir)
	verOut, err := verCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), `"valid":true`) {
		t.Fatalf("--verify-audit failed: %v out=%s", err, fmt.Sprintf("%s", verOut))
	}
}
