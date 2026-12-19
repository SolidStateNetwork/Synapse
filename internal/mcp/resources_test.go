package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
)

func TestResourcesListAndReadAllSix(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	projDir := filepath.Join(dataDir, "projects", "demo-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}

	secretVal := "VaultOnlySecretXYZ123"
	files := map[string]string{
		"Architecture.md": "# Arch\nsecret=" + secretVal,
		"Memory.md":       "# Memory\n[BB-001] initial",
		"Milestones.md":   "# Milestones\n- M1",
		"AGENTS.md":       "# AGENTS\nRules",
		"State.json":      `{"project_id":"demo-proj","visibility":"private","mcp_api_keys":[{"key_id":"k1","token_hash":"deadbeef"}],"note":"Bearer abcdef123456"}`,
		"Audit.jsonl":     `{"actor":"user","summary":"ok","token":"syn_mcp_1234567890abcd"}` + "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(projDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projDir, "Secrets.enc"), []byte("top-secret-blob"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{DataDir: dataDir, Audit: &stubAudit{}})
	if err != nil {
		t.Fatal(err)
	}
	caller := Caller{Actor: "mcp:reader", Scopes: []string{ScopeRead}}

	// resources/list
	listResp := srv.HandleBytes(context.Background(), caller, []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"project_id":"demo-proj"}}`))
	if listResp.Error != nil {
		t.Fatalf("resources/list failed: %+v", listResp.Error)
	}
	defs := listResp.Result.(map[string]any)["resources"].([]ResourceDefinition)
	if len(defs) != 6 {
		t.Fatalf("expected 6 resources, got %d", len(defs))
	}
	for _, d := range defs {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/read", "params": map[string]any{"uri": d.URI}})
		resp := srv.HandleBytes(context.Background(), caller, raw)
		if resp.Error != nil {
			t.Fatalf("resources/read %s failed: %+v", d.URI, resp.Error)
		}
		contents := resp.Result.(map[string]any)["contents"].([]ResourceContents)
		if len(contents) != 1 || contents[0].MimeType != d.MimeType {
			t.Fatalf("unexpected contents for %s: %+v", d.URI, contents)
		}
		for _, leaked := range []string{secretVal, "abcdef123456", "syn_mcp_1234567890abcd", "deadbeef", "mcp_api_keys"} {
			if strings.Contains(contents[0].Text, leaked) {
				t.Errorf("resource %s leaked %q: %s", d.URI, leaked, contents[0].Text)
			}
		}
	}

	// Fallback when project files are absent
	fallbackResp := srv.HandleBytes(context.Background(), caller, []byte(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"synapse://empty-proj/State.json"}}`))
	if fallbackResp.Error != nil {
		t.Fatalf("expected fallback State.json, got %+v", fallbackResp.Error)
	}
	auditResp := srv.HandleBytes(context.Background(), caller, []byte(`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"synapse://empty-proj/Audit.jsonl"}}`))
	if auditResp.Error != nil {
		t.Fatalf("expected fallback Audit.jsonl, got %+v", auditResp.Error)
	}
}

func TestResourcesRejectTraversalSymlinkAndSecrets(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	projDir := filepath.Join(dataDir, "projects", "safe-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("secret-outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(projDir, "Architecture.md")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	big := make([]byte, MaxResourceBytes+10)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(filepath.Join(projDir, "Memory.md"), big, 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{DataDir: dataDir, Audit: &stubAudit{entries: []audit.Entry{{Seq: 1, Summary: "hi"}}}})
	if err != nil {
		t.Fatal(err)
	}
	caller := Caller{Actor: "mcp:reader", Scopes: []string{ScopeRead}}

	for _, uri := range []string{
		"http://safe-proj/Architecture.md",
		"synapse://../etc/passwd",
		"synapse://BAD_PROJ/Architecture.md",
		"synapse://safe-proj/Secrets.enc",
		"synapse://safe-proj/.synapse-master.key",
		"synapse://safe-proj/sub/Architecture.md",
		"synapse://safe-proj/Architecture.md?x=1",
		"synapse://safe-proj/Architecture.md", // symlink
		"synapse://safe-proj/Memory.md",       // > 2 MiB
	} {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/read", "params": map[string]any{"uri": uri}})
		resp := srv.HandleBytes(context.Background(), caller, raw)
		if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
			t.Errorf("expected -32602 for uri %q, got %+v", uri, resp)
		}
	}

	// Symlinked project directory itself
	linkProj := filepath.Join(dataDir, "projects", "link-proj")
	if err := os.Symlink(t.TempDir(), linkProj); err == nil {
		resp := srv.HandleBytes(context.Background(), caller, []byte(`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"synapse://link-proj/AGENTS.md"}}`))
		if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
			t.Errorf("expected -32602 for symlinked project dir, got %+v", resp)
		}
	}
}
