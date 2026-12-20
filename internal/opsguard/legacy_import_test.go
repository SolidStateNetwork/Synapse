package opsguard

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sha256File(t *testing.T, p string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestLegacyCheckpointsImportStripsRollbackCmdScrubsAndNeverWrites(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	vaultSecret := "LegacyImportSecretValue77"
	if err := env.vault.Set(ctx, PurposeProjectSecrets, "proj-leg", "API_TOKEN", []byte(vaultSecret)); err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(env.dataDir, "projects", "proj-leg")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]map[string]any{
		{
			"id":              "chk-legacy-01",
			"node_id":         "node-alpha",
			"timestamp":       "2026-12-18T10:00:00Z",
			"title":           "Legacy snapshot " + vaultSecret,
			"actor":           "Synapse AI",
			"summary":         "Contains password=SuperSecretPassword123",
			"files_backed_up": []string{"/etc/app/state.json"},
			"services_snapshot": []map[string]any{
				{"service_id": "svc-1", "name": "api", "port": 8080, "healthy": true},
				{"service_id": "svc-bad", "name": "bad", "port": 0, "healthy": false},
			},
			"rollback_cmd": "rm -rf /tmp/dangerous && iptables-restore < /tmp/x",
		},
		{
			"id":    "invalid-no-prefix",
			"title": "Should be skipped",
		},
	})
	cpPath := filepath.Join(projDir, "Checkpoints.json")
	if err := os.WriteFile(cpPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	beforeHash := sha256File(t, cpPath)

	projID, cps, err := env.svc.ListCheckpoints(ctx, "proj-leg", "", 50)
	if err != nil {
		t.Fatalf("ListCheckpoints: %v", err)
	}
	if projID != "proj-leg" || len(cps) != 1 {
		t.Fatalf("expected 1 valid imported checkpoint, got proj=%q len=%d (%+v)", projID, len(cps), cps)
	}
	cp := cps[0]
	if cp.Kind != KindLegacyImport || cp.RestoreStatus != "imported" || cp.HasPolicySnap {
		t.Fatalf("unexpected imported checkpoint metadata: %+v", cp)
	}
	if strings.Contains(cp.Title, vaultSecret) || strings.Contains(cp.Summary, "SuperSecretPassword123") {
		t.Fatalf("secret leaked during legacy import: %+v", cp)
	}
	if len(cp.Services) != 1 || cp.Services[0].Name != "api" {
		t.Fatalf("expected only valid service imported, got %+v", cp.Services)
	}

	// Verify rollback_cmd was NOT persisted in SQLite.
	var dump string
	if err := env.store.ReaderDB().QueryRowContext(ctx, `SELECT policy_snapshot_json || ' ' || summary || ' ' || title FROM checkpoints WHERE id='chk-legacy-01'`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dump, "rm -rf") || strings.Contains(dump, "iptables-restore") {
		t.Fatalf("legacy rollback_cmd persisted in SQLite: %q", dump)
	}

	// Verify legacy file is byte-for-byte unchanged.
	if afterHash := sha256File(t, cpPath); afterHash != beforeHash {
		t.Fatal("legacy Checkpoints.json was modified during read-only import")
	}

	// Re-listing is idempotent (does not duplicate or re-import).
	if _, cps2, err := env.svc.ListCheckpoints(ctx, "proj-leg", "", 50); err != nil || len(cps2) != 1 {
		t.Fatalf("second ListCheckpoints = (%d, %v), want 1", len(cps2), err)
	}
}

func TestLegacyImportBackupFallbackSymlinkRejectionAndOversize(t *testing.T) {
	env := newOpsguardTestEnv(t)
	ctx := context.Background()

	// 1. Corrupt primary Checkpoints.json falls back cleanly to Checkpoints.json.bak.
	bakProjDir := filepath.Join(env.dataDir, "projects", "proj-bak")
	if err := os.MkdirAll(bakProjDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bakProjDir, "Checkpoints.json"), []byte("[{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	bakRaw, _ := json.Marshal([]map[string]any{
		{"id": "chk-from-bak", "node_id": "node-b", "title": "From backup", "timestamp": "2026-12-18T11:00:00Z", "restored_at": "2026-12-18T12:00:00Z"},
	})
	if err := os.WriteFile(filepath.Join(bakProjDir, "Checkpoints.json.bak"), bakRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, cps, err := env.svc.ListCheckpoints(ctx, "proj-bak", "", 50)
	if err != nil || len(cps) != 1 || cps[0].ID != "chk-from-bak" || cps[0].RestoreStatus != "restored" {
		t.Fatalf(".bak fallback failed: %+v (%v)", cps, err)
	}

	// 2. Legacy State.json firewall import drops lockout/malformed rules, forces anti_lockout_active, scrubs notes.
	fwProjDir := filepath.Join(env.dataDir, "projects", "proj-fw-leg")
	if err := os.MkdirAll(fwProjDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stateRaw, _ := json.Marshal(map[string]any{
		"firewall_policies": map[string]any{
			"node-web": map[string]any{
				"profile":                "synapse_stealth",
				"ssh_port":               2222,
				"anti_lockout_active":    false,
				"rollback_guard_seconds": 45,
				"shielded_ports":         []int{80, 443, 2222, 3000, 99999},
				"ip_rules": []map[string]any{
					{"rule_id": "rule-ok", "ip_or_cidr": "198.51.100.12/24", "action": "allow", "protocol": "tcp", "port": 443, "note": "token=SecretInNote999"},
					{"rule_id": "rule-lockout-all", "ip_or_cidr": "0.0.0.0/0", "action": "block", "protocol": "tcp", "port": 0},
					{"rule_id": "rule-lockout-ssh", "ip_or_cidr": "203.0.113.5", "action": "block", "protocol": "tcp", "port": 2222},
					{"rule_id": "rule-bad-ip", "ip_or_cidr": "not-an-ip", "action": "allow", "protocol": "tcp", "port": 80},
				},
			},
		},
	})
	statePath := filepath.Join(fwProjDir, "State.json")
	if err := os.WriteFile(statePath, stateRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	beforeStateHash := sha256File(t, statePath)

	fwState, err := env.svc.GetFirewall(ctx, "proj-fw-leg", "node-web")
	if err != nil {
		t.Fatalf("GetFirewall legacy import: %v", err)
	}
	if fwState.Policy.Profile != ProfileSynapseStealth || fwState.Policy.SSHPort != 2222 || !fwState.Policy.AntiLockoutActive || fwState.Policy.RollbackGuardS != 45 {
		t.Fatalf("unexpected imported policy: %+v", fwState.Policy)
	}
	for _, p := range fwState.Policy.ShieldedPorts {
		if p == 2222 || p == 99999 {
			t.Fatalf("invalid/ssh port leaked into imported shielded_ports: %v", fwState.Policy.ShieldedPorts)
		}
	}
	if len(fwState.IPRules) != 1 || fwState.IPRules[0].IPOrCIDR != "198.51.100.0/24" || strings.Contains(fwState.IPRules[0].Note, "SecretInNote999") {
		t.Fatalf("unexpected imported IP rules: %+v", fwState.IPRules)
	}
	if afterStateHash := sha256File(t, statePath); afterStateHash != beforeStateHash {
		t.Fatal("legacy State.json was modified during read-only import")
	}

	// 3. Symlinked project directory & symlinked Checkpoints.json are rejected.
	outsideDir := t.TempDir()
	outsideCP := filepath.Join(outsideDir, "Checkpoints.json")
	if err := os.WriteFile(outsideCP, bakRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	symProjDir := filepath.Join(env.dataDir, "projects", "proj-symdir")
	if err := os.Symlink(outsideDir, symProjDir); err == nil {
		_, symList, err := env.svc.ListCheckpoints(ctx, "proj-symdir", "", 50)
		if err != nil || len(symList) != 0 {
			t.Fatalf("symlinked project dir must not be imported, got %+v (%v)", symList, err)
		}
	}
	symFileDir := filepath.Join(env.dataDir, "projects", "proj-symfile")
	if err := os.MkdirAll(symFileDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideCP, filepath.Join(symFileDir, "Checkpoints.json")); err == nil {
		_, symFileList, err := env.svc.ListCheckpoints(ctx, "proj-symfile", "", 50)
		if err != nil || len(symFileList) != 0 {
			t.Fatalf("symlinked Checkpoints.json must not be imported, got %+v (%v)", symFileList, err)
		}
	}

	// 4. Oversize (> 2 MiB) Checkpoints.json is ignored cleanly.
	bigDir := filepath.Join(env.dataDir, "projects", "proj-big")
	if err := os.MkdirAll(bigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bigBuf := make([]byte, maxLegacyJSONBytes+10)
	for i := range bigBuf {
		bigBuf[i] = ' '
	}
	if err := os.WriteFile(filepath.Join(bigDir, "Checkpoints.json"), bigBuf, 0o600); err != nil {
		t.Fatal(err)
	}
	_, bigList, err := env.svc.ListCheckpoints(ctx, "proj-big", "", 50)
	if err != nil || len(bigList) != 0 {
		t.Fatalf("oversize Checkpoints.json must be ignored, got %+v (%v)", bigList, err)
	}
}
