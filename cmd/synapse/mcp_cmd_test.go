package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func seedMCPCLIDataDir(t *testing.T) (string, string, string) {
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
	if err := v.Set(ctx, "project-secrets", "demo-proj", "APP_SECRET", []byte("HiddenStdioSecret42")); err != nil {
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
	active, err := aiSvc.CreateMCPKey(ctx, "admin", "StdioReader", []string{"read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := aiSvc.CreateMCPKey(ctx, "admin", "StdioRevoked", []string{"read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := aiSvc.RevokeMCPKey(ctx, "admin", revoked.Key.ID); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(dataDir, "projects", "demo-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte("# Demo\nsecret=HiddenStdioSecret42"), 0o600)
	return dataDir, active.PlaintextKey, revoked.PlaintextKey
}

func TestRunMCPSubcommandInProcess(t *testing.T) {
	dataDir, activeKey, revokedKey := seedMCPCLIDataDir(t)
	ctx := context.Background()

	// Invalid subcommand and conflicting flags
	for _, badArgs := range [][]string{
		{},
		{"http"},
		{"stdio", "--data-dir", dataDir, "--mcp-key", activeKey, "--mcp-key-env", "MY_KEY"},
		{"stdio", "--data-dir", dataDir, "extra-pos"},
		{"stdio", "--data-dir", dataDir, "--project-id", "BAD_PROJ"},
		{"stdio", "--data-dir", dataDir, "--scope", "invalid"},
		{"stdio", "--data-dir", dataDir, "--mcp-key", activeKey, "--scope", "admin"},
		{"stdio", "--data-dir", dataDir, "--mcp-key", revokedKey},
		{"stdio", "--data-dir", dataDir, "--mcp-key-env", "UNSET_SYNAPSE_MCP_KEY_TEST"},
	} {
		var out, errBuf bytes.Buffer
		if err := runMCPSubcommand(ctx, badArgs, strings.NewReader(""), &out, &errBuf); err == nil {
			t.Errorf("expected error for args %v", badArgs)
		}
		if out.Len() != 0 {
			t.Errorf("expected zero stdout on failure for %v, got %q", badArgs, out.String())
		}
	}

	// Valid key via env var + full stdio pipe
	t.Setenv("SYNAPSE_TEST_MCP_KEY", activeKey)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"synapse://demo-proj/Architecture.md"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"synapse_get_project_state","arguments":{"project_id":"demo-proj"}}}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	err := runMCPSubcommand(ctx, []string{"stdio", "--data-dir", dataDir, "--project-id", "demo-proj", "--mcp-key-env", "SYNAPSE_TEST_MCP_KEY"}, strings.NewReader(in), &stdout, &stderr)
	if err != nil {
		t.Fatalf("runMCPSubcommand failed: %v (stderr=%s)", err, stderr.String())
	}
	if strings.Contains(stdout.String(), "HiddenStdioSecret42") {
		t.Fatalf("stdout leaked secret!")
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses, got %d:\n%s", len(lines), stdout.String())
	}
	for _, line := range lines {
		var env map[string]any
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("non-JSON line on stdout: %q (%v)", line, err)
		}
	}

	// Audit chain must still verify cleanly via --verify-audit
	var verOut, verErr bytes.Buffer
	if err := run(ctx, []string{"--data-dir", dataDir, "--verify-audit"}, &verOut, &verErr); err != nil {
		t.Fatalf("--verify-audit failed: %v (%s)", err, verErr.String())
	}

	// --mcp-key emits argv exposure warning on stderr.
	var keyOut, keyErr bytes.Buffer
	if err := runMCPSubcommand(ctx, []string{"stdio", "--data-dir", dataDir, "--project-id", "demo-proj", "--mcp-key", activeKey}, strings.NewReader(""), &keyOut, &keyErr); err != nil {
		t.Fatalf("--mcp-key stdio failed: %v", err)
	}
	if !strings.Contains(keyErr.String(), "prefer --mcp-key-env") {
		t.Fatalf("expected --mcp-key warning on stderr, got %q", keyErr.String())
	}

	// Invalid SYNAPSE_MCP_AUTONOMY_TIER must fail closed before serving stdio.
	t.Setenv("SYNAPSE_MCP_AUTONOMY_TIER", "TIER_99_BYPASS")
	var badTierOut, badTierErr bytes.Buffer
	if err := runMCPSubcommand(ctx, []string{"stdio", "--data-dir", dataDir, "--project-id", "demo-proj", "--mcp-key-env", "SYNAPSE_TEST_MCP_KEY"}, strings.NewReader(""), &badTierOut, &badTierErr); err == nil {
		t.Fatal("expected error for invalid SYNAPSE_MCP_AUTONOMY_TIER")
	}
}

func TestCompiledBinaryMCPStdioSmoke(t *testing.T) {
	dataDir, activeKey, _ := seedMCPCLIDataDir(t)
	binPath := filepath.Join(t.TempDir(), "synapse-test")
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build synapse binary: %v\n%s", err, out)
	}

	cmd := exec.Command(binPath, "mcp", "stdio", "--data-dir", dataDir, "--project-id", "demo-proj", "--mcp-key-env", "SYNAPSE_MCP_KEY_BIN")
	cmd.Env = append(os.Environ(), "SYNAPSE_MCP_KEY_BIN="+activeKey)
	cmd.Stdin = strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"core_run_platform_self_test","arguments":{"action":"self_test"}}}`,
	}, "\n") + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("synapse mcp stdio failed: %v\nstderr=%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[2], "all_passed") {
		t.Fatalf("unexpected binary stdio output:\n%s\nstderr=%s", stdout.String(), stderr.String())
	}
}
