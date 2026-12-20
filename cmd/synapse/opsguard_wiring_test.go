package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestOpsGuardEndToEndFirewallPreflightRollbackAndVerifyAudit(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "")
	t.Setenv(ListenAddrEnvVar, "")
	t.Setenv(EnabledModulesEnvVar, "")
	dataDir := t.TempDir()

	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir})

	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		lc.stop()
		t.Fatal(err)
	}
	lc.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})

	// 1. Default echo-only core exposes /api/v2/firewall and /api/v2/checkpoints unconditionally.
	code, fwInitBody := lc.call(http.MethodGet, "/api/v2/firewall?project_id=smoke-p6c&node_id=node-1", nil)
	if code != http.StatusOK || !strings.Contains(fwInitBody, `"profile":"web_standard"`) {
		lc.stop()
		t.Fatalf("initial GET /api/v2/firewall = %d %s", code, fwInitBody)
	}

	// 2. Reject rollback_cmd on POST /api/v2/checkpoints (400).
	if code, body := lc.call(http.MethodPost, "/api/v2/checkpoints", map[string]any{
		"project_id": "smoke-p6c", "node_id": "node-1", "title": "Bad", "rollback_cmd": "iptables -F",
	}); code != http.StatusBadRequest {
		lc.stop()
		t.Fatalf("POST rollback_cmd = %d %s, want 400", code, body)
	}

	// 3. Apply synapse_stealth profile -> creates automatic pre-flight checkpoint #1.
	code, s1Body := lc.call(http.MethodPost, "/api/v2/firewall", map[string]any{
		"project_id": "smoke-p6c", "node_id": "node-1", "action": "set_profile", "profile": "synapse_stealth",
	})
	if code != http.StatusOK {
		lc.stop()
		t.Fatalf("set_profile = %d %s", code, s1Body)
	}
	var s1 opsguard.FirewallStateView
	if err := json.Unmarshal([]byte(s1Body), &s1); err != nil {
		lc.stop()
		t.Fatal(err)
	}

	// 4. Add allow IP rule -> creates automatic pre-flight checkpoint #2 (capturing stealth + 0 rules).
	code, s2Body := lc.call(http.MethodPost, "/api/v2/firewall", map[string]any{
		"project_id": "smoke-p6c", "node_id": "node-1", "action": "add_ip_rule",
		"ip_or_cidr": "198.51.100.8/24", "rule_action": "allow", "protocol": "tcp", "port": 443,
	})
	if code != http.StatusOK {
		lc.stop()
		t.Fatalf("add_ip_rule = %d %s", code, s2Body)
	}
	var s2 opsguard.FirewallStateView
	if err := json.Unmarshal([]byte(s2Body), &s2); err != nil {
		lc.stop()
		t.Fatal(err)
	}
	if s2.CheckpointID == "" || len(s2.IPRules) != 1 || s2.IPRules[0].IPOrCIDR != "198.51.100.0/24" {
		lc.stop()
		t.Fatalf("unexpected s2: %+v", s2)
	}

	// 5. Rollback to checkpoint #2 -> restores stealth with 0 IP rules.
	code, rbBody := lc.call(http.MethodPost, "/api/v2/checkpoints/"+s2.CheckpointID+"/rollback", nil)
	if code != http.StatusOK || !strings.Contains(rbBody, `"firewall_restored":true`) {
		lc.stop()
		t.Fatalf("rollback = %d %s", code, rbBody)
	}
	code, afterBody := lc.call(http.MethodGet, "/api/v2/firewall?project_id=smoke-p6c&node_id=node-1", nil)
	if code != http.StatusOK || !strings.Contains(afterBody, `"profile":"synapse_stealth"`) || !strings.Contains(afterBody, `"ip_rules":[]`) {
		lc.stop()
		t.Fatalf("after rollback = %d %s", code, afterBody)
	}

	// 6. Rollback to checkpoint #1 -> restores initial web_standard with empty shielded_ports.
	code, rb1Body := lc.call(http.MethodPost, "/api/v2/checkpoints/"+s1.CheckpointID+"/rollback", nil)
	if code != http.StatusOK || !strings.Contains(rb1Body, `"firewall_restored":true`) {
		lc.stop()
		t.Fatalf("rollback #1 = %d %s", code, rb1Body)
	}
	code, finalBody := lc.call(http.MethodGet, "/api/v2/firewall?project_id=smoke-p6c&node_id=node-1", nil)
	if code != http.StatusOK || !strings.Contains(finalBody, `"profile":"web_standard"`) || !strings.Contains(finalBody, `"shielded_ports":[]`) {
		lc.stop()
		t.Fatalf("after rollback #1 = %d %s", code, finalBody)
	}

	lc.stop()

	// 7. Verify SQLite SHA-256 audit chain integrity via --verify-audit.
	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"--data-dir", dataDir, "--verify-audit"}, &out, &errBuf); err != nil {
		t.Fatalf("--verify-audit failed: %v (stderr=%s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), `"valid":true`) {
		t.Fatalf("--verify-audit output missing valid:true: %s", out.String())
	}
}
