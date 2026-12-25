package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeMutatingToolsAndEdgeCases(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	cartDir := filepath.Join(dataDir, "cartridges")
	if err := os.MkdirAll(cartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cartDir, "docker-first.md"), []byte("# Docker First\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	alerts := &stubAlertManager{}
	keyMgr := &stubMCPKeyManager{}
	projMgr := &stubProjectManager{}
	secMgr := newStubSecretMutator()
	aud := &stubAudit{}

	srv, err := New(Config{
		DataDir:      dataDir,
		Audit:        aud,
		Alerts:       alerts,
		MCPKeys:      keyMgr,
		Projects:     projMgr,
		Secrets:      secMgr,
		AutonomyTier: Tier2WorkspaceJail,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	admin := Caller{Actor: "user:admin", Scopes: []string{ScopeRead, ScopeExecute, ScopeAdmin}, ProjectID: "demo-proj"}
	execCaller := Caller{Actor: "user:op", Scopes: []string{ScopeRead, ScopeExecute}, ProjectID: "demo-proj"}

	// 1. core_manage_secret: set, list, generate_random, delete, invalid action/value.
	_, body, isErr := callToolJSON(t, srv, admin, "core_manage_secret", map[string]any{
		"action": "set", "key": "DB_PASSWORD", "value": "my-ultra-secret-password-42",
	})
	if isErr || body["ok"] != true {
		t.Fatalf("secret set failed: %+v", body)
	}
	rawBody, _ := json.Marshal(body)
	if strings.Contains(string(rawBody), "my-ultra-secret-password-42") {
		t.Fatalf("plaintext secret leaked in set response: %s", string(rawBody))
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_secret", map[string]any{"action": "list", "key": "DB_PASSWORD"})
	if isErr || body["ok"] != true {
		t.Fatalf("secret list failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_secret", map[string]any{"action": "generate_random", "key": "API_TOKEN", "length": 24})
	if isErr || body["ok"] != true {
		t.Fatalf("secret generate_random failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_secret", map[string]any{"action": "delete", "key": "API_TOKEN"})
	if isErr || body["ok"] != true {
		t.Fatalf("secret delete failed: %+v", body)
	}
	if resp, _, _ := callToolJSON(t, srv, admin, "core_manage_secret", map[string]any{"action": "set", "key": "BAD", "value": ""}); resp.Error == nil {
		t.Fatal("expected error for empty secret value")
	}
	if resp, _, _ := callToolJSON(t, srv, admin, "core_manage_secret", map[string]any{"action": "bogus", "key": "DB_PASSWORD"}); resp.Error == nil {
		t.Fatal("expected error for bogus secret action")
	}

	// 2. core_manage_mcp_keys: create, list (zero plaintext), revoke, invalid.
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_mcp_keys", map[string]any{"action": "create", "name": "CI Key", "scopes": []string{"read"}})
	if isErr || body["ok"] != true {
		t.Fatalf("mcp key create failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_mcp_keys", map[string]any{"action": "list"})
	if isErr || body["ok"] != true {
		t.Fatalf("mcp key list failed: %+v", body)
	}
	rawKeys, _ := json.Marshal(body)
	if strings.Contains(string(rawKeys), "syn_mcp_supersecretplaintexttoken123456") {
		t.Fatalf("plaintext MCP key leaked on list: %s", string(rawKeys))
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_mcp_keys", map[string]any{"action": "revoke", "key_id": "mcp-key-1"})
	if isErr || body["ok"] != true {
		t.Fatalf("mcp key revoke failed: %+v", body)
	}
	_, _, isErr = callToolJSON(t, srv, admin, "core_manage_mcp_keys", map[string]any{"action": "revoke", "key_id": "missing"})
	if !isErr {
		t.Fatal("expected error revoking missing key")
	}

	// 3. core_manage_alerts: configure, inspect, test_alert, evaluate.
	for _, args := range []map[string]any{
		{"action": "configure", "enabled": true, "cpu_threshold": 85},
		{"action": "inspect"},
		{"action": "test_alert", "severity": "WARNING"},
		{"action": "evaluate"},
	} {
		_, body, isErr = callToolJSON(t, srv, admin, "core_manage_alerts", args)
		if isErr || body["ok"] != true {
			t.Fatalf("alerts %v failed: %+v", args["action"], body)
		}
	}

	// 4. core_manage_projects: list, create, set_planning_only, audit_trail.
	for _, args := range []map[string]any{
		{"action": "list"},
		{"action": "create", "name": "X"},
		{"action": "set_planning_only", "planning_only": true},
		{"action": "audit_trail", "limit": 5},
	} {
		_, body, isErr = callToolJSON(t, srv, admin, "core_manage_projects", args)
		if isErr || body["ok"] != true {
			t.Fatalf("projects %v failed: %+v", args["action"], body)
		}
	}

	// 5. core_update_brain_doc: overwrite, append, replace_section, sync_lexicon_to_node (bridge fail-closed).
	_, body, isErr = callToolJSON(t, srv, admin, "core_update_brain_doc", map[string]any{
		"document": "Memory.md", "mode": "overwrite", "content": "# Memory\nToken: syn_mcp_leakshouldbescrubbed\n",
	})
	if isErr || body["ok"] != true {
		t.Fatalf("brain doc overwrite failed: %+v", body)
	}
	written, _ := os.ReadFile(filepath.Join(dataDir, "projects", "demo-proj", "Memory.md"))
	if strings.Contains(string(written), "syn_mcp_leakshouldbescrubbed") {
		t.Fatalf("secret not scrubbed before writing Memory.md")
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_update_brain_doc", map[string]any{
		"document": "Memory.md", "mode": "append", "content": "## Next\nAdded line\n",
	})
	if isErr || body["ok"] != true {
		t.Fatalf("brain doc append failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_update_brain_doc", map[string]any{
		"document": "Memory.md", "mode": "replace_section", "section_header": "## Next", "content": "Updated line",
	})
	if isErr || body["ok"] != true {
		t.Fatalf("brain doc replace_section failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_update_brain_doc", map[string]any{"mode": "sync_lexicon_to_node"})
	if !isErr || body["status"] != "bridge_unavailable" {
		t.Fatalf("expected sync_lexicon_to_node bridge_unavailable, got %+v", body)
	}

	// 6. core_manage_cartridges: list, activate, toggle, deactivate.
	for _, args := range []map[string]any{
		{"action": "list"},
		{"action": "activate", "cartridge_id": "docker-first"},
		{"action": "toggle", "cartridge_id": "docker-first"},
		{"action": "toggle", "cartridge_id": "docker-first"},
		{"action": "deactivate", "cartridge_id": "docker-first"},
	} {
		_, body, isErr = callToolJSON(t, srv, admin, "core_manage_cartridges", args)
		if isErr || body["ok"] != true {
			t.Fatalf("cartridges %v failed: %+v", args["action"], body)
		}
	}

	// 7. core_manage_checkpoint: list, create, inspect, rollback, not-found.
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_checkpoint", map[string]any{"action": "list"})
	if isErr || body["ok"] != true {
		t.Fatalf("checkpoint list failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_checkpoint", map[string]any{"action": "create", "title": "Manual", "summary": "Pre-release"})
	if isErr || body["ok"] != true {
		t.Fatalf("checkpoint create failed: %+v", body)
	}
	chkID, _ := body["checkpoint_id"].(string)
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_checkpoint", map[string]any{"action": "inspect", "checkpoint_id": chkID})
	if isErr || body["ok"] != true {
		t.Fatalf("checkpoint inspect failed: %+v", body)
	}
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_checkpoint", map[string]any{"action": "rollback", "checkpoint_id": chkID})
	if isErr || body["ok"] != true || body["rolled_back"] != true {
		t.Fatalf("checkpoint rollback failed: %+v", body)
	}
	_, _, isErr = callToolJSON(t, srv, admin, "core_manage_checkpoint", map[string]any{"action": "inspect", "checkpoint_id": "chk-missing"})
	if !isErr {
		t.Fatal("expected error inspecting missing checkpoint")
	}

	// 8. core_manage_approvals: list + reject + admin sub-action enforcement on core_manage_backup.
	_, body, isErr = callToolJSON(t, srv, admin, "core_manage_approvals", map[string]any{"action": "list"})
	if isErr || body["ok"] != true {
		t.Fatalf("approvals list failed: %+v", body)
	}
	resp, _, _ := callToolJSON(t, srv, execCaller, "core_manage_backup", map[string]any{"action": "restore", "backup_id": "b1"})
	if resp.Error == nil || resp.Error.Code != CodeForbidden {
		t.Fatalf("expected execute caller denied on backup restore, got %+v", resp)
	}

	// 9. Fail-closed bridge_unavailable and bridge_error.
	_, body, isErr = callToolJSON(t, srv, admin, "core_deploy_git_stack", map[string]any{"name": "web", "repo_url": "https://example.invalid/r", "port": 8080})
	if !isErr || body["status"] != "bridge_unavailable" {
		t.Fatalf("expected bridge_unavailable, got %+v", body)
	}

	errBridge := &stubMutationBridge{err: errors.New("muscle offline")}
	srvErrBridge, _ := New(Config{Bridge: errBridge})
	_, body, isErr = callToolJSON(t, srvErrBridge, admin, "core_deploy_git_stack", map[string]any{"name": "web", "repo_url": "https://example.invalid/r", "port": 8080})
	if !isErr || body["status"] != "bridge_error" {
		t.Fatalf("expected bridge_error, got %+v", body)
	}

	unavailBridge := &stubMutationBridge{err: ErrBridgeUnavailable}
	srvUnavailBridge, _ := New(Config{Bridge: unavailBridge})
	_, body, isErr = callToolJSON(t, srvUnavailBridge, admin, "node_pty_exec", map[string]any{"node_id": "n1", "session_id": "s1", "command": "echo hi"})
	if !isErr || body["status"] != "bridge_unavailable" || body["deferred_phase"] != "P6" || body["tool"] != "node_pty_exec" {
		t.Fatalf("expected bridge_unavailable for ErrBridgeUnavailable, got isErr=%v body=%+v", isErr, body)
	}

	// 10. Unavailable optional services return structured errors.
	bareSrv, _ := New(Config{})
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"core_manage_alerts", map[string]any{"action": "inspect"}},
		{"core_manage_mcp_keys", map[string]any{"action": "list"}},
		{"core_manage_secret", map[string]any{"action": "set", "key": "K", "value": "V"}},
		{"core_manage_projects", map[string]any{"action": "create", "name": "Demo"}},
	} {
		_, _, isErr = callToolJSON(t, bareSrv, admin, call.tool, call.args)
		if !isErr {
			t.Fatalf("expected unavailable error on bare server for %s", call.tool)
		}
	}

	// 11. Invalid actions and missing required params across core mutating tools.
	invalidCalls := []struct {
		tool string
		args map[string]any
	}{
		{"core_manage_approvals", map[string]any{"action": "bogus"}},
		{"core_manage_approvals", map[string]any{"action": "approve"}},
		{"core_manage_checkpoint", map[string]any{"action": "bogus"}},
		{"core_manage_checkpoint", map[string]any{"action": "inspect"}},
		{"core_manage_checkpoint", map[string]any{"action": "rollback"}},
		{"core_manage_alerts", map[string]any{"action": "bogus"}},
		{"core_manage_mcp_keys", map[string]any{"action": "bogus"}},
		{"core_manage_mcp_keys", map[string]any{"action": "revoke"}},
		{"core_manage_projects", map[string]any{"action": "bogus"}},
		{"core_manage_projects", map[string]any{"action": "create"}},
		{"core_update_brain_doc", map[string]any{"mode": "overwrite", "document": "Secrets.enc"}},
		{"core_update_brain_doc", map[string]any{"mode": "bogus", "document": "Memory.md"}},
		{"core_manage_cartridges", map[string]any{"action": "activate", "cartridge_id": "../bad"}},
	}
	for _, tc := range invalidCalls {
		resp, _, _ := callToolJSON(t, srv, admin, tc.tool, tc.args)
		if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
			t.Fatalf("%s(%v): expected -32602, got %+v", tc.tool, tc.args, resp)
		}
	}

	// 12. Approval reject via tool + missing checkpoint rollback + symlink guard in writeJailedProjectFile.
	_, _, isErr = callToolJSON(t, srv, admin, "core_manage_approvals", map[string]any{"action": "reject", "approval_id": "apr-missing"})
	if !isErr {
		t.Fatal("expected error rejecting missing approval")
	}
	_, _, isErr = callToolJSON(t, srv, admin, "core_manage_checkpoint", map[string]any{"action": "rollback", "checkpoint_id": "chk-missing"})
	if !isErr {
		t.Fatal("expected error rolling back missing checkpoint")
	}
	symTarget := filepath.Join(dataDir, "outside.txt")
	_ = os.WriteFile(symTarget, []byte("x"), 0o600)
	symPath := filepath.Join(dataDir, "projects", "demo-proj", "Architecture.md")
	_ = os.Symlink(symTarget, symPath)
	if err := writeJailedProjectFile(dataDir, "demo-proj", "Architecture.md", []byte("blocked")); err == nil {
		t.Fatal("expected symlink write to be rejected")
	}
	if err := writeJailedProjectFile("", "demo-proj", "Memory.md", []byte("x")); err == nil {
		t.Fatal("expected empty dataDir to be rejected")
	}
}
