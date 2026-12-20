package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func sampleCheckpointRec(id, projectID, nodeID, createdAt string) CheckpointRecord {
	return CheckpointRecord{
		ID:           id,
		ProjectID:    projectID,
		NodeID:       nodeID,
		Title:        "Checkpoint " + id,
		Actor:        "user:admin",
		Kind:         "manual",
		Summary:      "Snapshot summary",
		FilesJSON:    "[]",
		ServicesJSON: "[]",
		CreatedAt:    createdAt,
	}
}

func samplePolicyRec(projectID, nodeID, updatedAt string) FirewallPolicyRecord {
	return FirewallPolicyRecord{
		ProjectID:         projectID,
		NodeID:            nodeID,
		Profile:           "web_standard",
		SSHPort:           22,
		AntiLockoutActive: true,
		RollbackGuardS:    15,
		ShieldedPortsJSON: "[3000,8080]",
		UpdatedAt:         updatedAt,
	}
}

func sampleRuleRec(id, projectID, nodeID, cidr, action, createdAt string) FirewallIPRuleRecord {
	return FirewallIPRuleRecord{
		ID:         id,
		ProjectID:  projectID,
		NodeID:     nodeID,
		IPOrCIDR:   cidr,
		RuleAction: action,
		Protocol:   "tcp",
		Port:       443,
		Note:       "test rule",
		CreatedAt:  createdAt,
	}
}

func TestMigration0011FreshUpgradeAndChecksums(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v11-schema-and-forbidden-columns", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v11 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 11 {
			t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 11", len(applied), LatestSchemaVersion)
		}
		if applied[10].Version != 11 || applied[10].Name != "p6c_checkpoints_firewall" {
			t.Fatalf("unexpected v11 migration metadata: %+v", applied[10])
		}

		forbidden := map[string]bool{
			"rollback_cmd": true, "secret": true, "token": true,
			"password": true, "api_key": true, "auth_secret": true,
		}
		for _, tbl := range []string{"checkpoints", "firewall_policies", "firewall_ip_rules"} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`,
				tbl,
			).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
			}
			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatalf("PRAGMA table_info(%s): %v", tbl, err)
			}
			for rows.Next() {
				var cid, notnull, pk int
				var name, colType string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
					_ = rows.Close()
					t.Fatal(err)
				}
				if forbidden[strings.ToLower(name)] {
					_ = rows.Close()
					t.Fatalf("forbidden column %s.%s present", tbl, name)
				}
			}
			_ = rows.Close()
		}

		for _, idx := range []string{
			"idx_checkpoints_project_created",
			"idx_checkpoints_node_created",
			"idx_firewall_rules_node_created",
		} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`,
				idx,
			).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
			}
		}
	})

	t.Run("upgrade-v10-to-v11-and-checksum-guard", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := dir + "/" + DefaultDBFilename
		all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		var v10 []Migration
		for _, m := range all {
			if m.Version <= 10 {
				v10 = append(v10, m)
			}
		}
		raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyMigrations(ctx, raw, v10); err != nil {
			t.Fatalf("apply v1..v10: %v", err)
		}
		if _, err := raw.ExecContext(
			ctx,
			`INSERT INTO backup_policies (id, name, kind, enabled, interval_s, created_at, updated_at) VALUES ('bp-v10', 'V10 Policy', 'core_archive', 1, 3600, '2026-12-19T10:00:00Z', '2026-12-19T10:00:00Z')`,
		); err != nil {
			t.Fatalf("seed v10 row: %v", err)
		}
		_ = raw.Close()

		st, err := OpenDataDir(ctx, dir)
		if err != nil {
			t.Fatalf("upgrade v10 -> v11: %v", err)
		}
		defer st.Close()

		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM backup_policies WHERE id='bp-v10'`).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected v10 backup_policies row preserved, cnt=%d err=%v", cnt, err)
		}

		tampered := append([]Migration{}, all...)
		tampered[10].Checksum = strings.Repeat("0", 64)
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch for tampered v11, got %v", err)
		}
	})
}

func TestMigration0011CheckConstraints(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	badQueries := []struct {
		name string
		sql  string
	}{
		{"checkpoint bad kind", `INSERT INTO checkpoints (id, project_id, node_id, title, actor, kind, created_at) VALUES ('chk-bad', 'proj-1', 'node-1', 'Bad', 'admin', 'shell', '2026-12-20T00:00:00Z')`},
		{"checkpoint bad restore_status", `INSERT INTO checkpoints (id, project_id, node_id, title, actor, restore_status, created_at) VALUES ('chk-bad2', 'proj-1', 'node-1', 'Bad', 'admin', 'failed', '2026-12-20T00:00:00Z')`},
		{"policy bad profile", `INSERT INTO firewall_policies (project_id, node_id, profile, updated_at) VALUES ('proj-1', 'node-1', 'open_all', '2026-12-20T00:00:00Z')`},
		{"policy bad ssh_port", `INSERT INTO firewall_policies (project_id, node_id, ssh_port, updated_at) VALUES ('proj-1', 'node-1', 0, '2026-12-20T00:00:00Z')`},
		{"policy bad anti_lockout", `INSERT INTO firewall_policies (project_id, node_id, anti_lockout_active, updated_at) VALUES ('proj-1', 'node-1', 2, '2026-12-20T00:00:00Z')`},
		{"policy bad rollback_guard_s", `INSERT INTO firewall_policies (project_id, node_id, rollback_guard_s, updated_at) VALUES ('proj-1', 'node-1', 2, '2026-12-20T00:00:00Z')`},
	}
	for _, tc := range badQueries {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := st.WriterDB().ExecContext(ctx, tc.sql); err == nil {
				t.Fatalf("expected CHECK violation for %s", tc.name)
			}
		})
	}

	if err := st.ReplaceFirewallPolicyAndRulesTx(ctx, nil, samplePolicyRec("proj-1", "node-1", "2026-12-20T00:00:00Z"), nil); err != nil {
		t.Fatal(err)
	}
	badRuleQueries := []struct {
		name string
		sql  string
	}{
		{"rule bad action", `INSERT INTO firewall_ip_rules (id, project_id, node_id, ip_or_cidr, rule_action, created_at) VALUES ('r1', 'proj-1', 'node-1', '192.0.2.10', 'drop', '2026-12-20T00:00:00Z')`},
		{"rule bad protocol", `INSERT INTO firewall_ip_rules (id, project_id, node_id, ip_or_cidr, rule_action, protocol, created_at) VALUES ('r2', 'proj-1', 'node-1', '192.0.2.10', 'allow', 'icmp', '2026-12-20T00:00:00Z')`},
		{"rule bad port", `INSERT INTO firewall_ip_rules (id, project_id, node_id, ip_or_cidr, rule_action, port, created_at) VALUES ('r3', 'proj-1', 'node-1', '192.0.2.10', 'allow', 70000, '2026-12-20T00:00:00Z')`},
		{"rule missing policy fk", `INSERT INTO firewall_ip_rules (id, project_id, node_id, ip_or_cidr, rule_action, created_at) VALUES ('r4', 'proj-x', 'node-x', '192.0.2.10', 'allow', '2026-12-20T00:00:00Z')`},
	}
	for _, tc := range badRuleQueries {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := st.WriterDB().ExecContext(ctx, tc.sql); err == nil {
				t.Fatalf("expected constraint violation for %s", tc.name)
			}
		})
	}
}

func TestCheckpointsCRUDAndFIFORetention(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Empty list returns non-nil empty slice.
	empty, err := st.ListCheckpoints(ctx, "proj-a", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListCheckpoints = (%v, %v), want non-nil empty slice", empty, err)
	}

	if _, err := st.GetCheckpoint(ctx, "chk-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing GetCheckpoint = %v, want ErrNotFound", err)
	}

	// Duplicate ID conflict.
	first := sampleCheckpointRec("chk-001", "proj-a", "node-1", "2026-12-20T01:00:00Z")
	if err := st.InsertCheckpoint(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertCheckpoint(ctx, first); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate InsertCheckpoint = %v, want ErrConflict", err)
	}

	// Node filter and other project isolation.
	if err := st.InsertCheckpoint(ctx, sampleCheckpointRec("chk-002", "proj-a", "node-2", "2026-12-20T01:01:00Z")); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertCheckpoint(ctx, sampleCheckpointRec("chk-other", "proj-b", "node-1", "2026-12-20T01:02:00Z")); err != nil {
		t.Fatal(err)
	}
	byNode, err := st.ListCheckpoints(ctx, "proj-a", "node-2", 999)
	if err != nil || len(byNode) != 1 || byNode[0].ID != "chk-002" {
		t.Fatalf("node-filtered ListCheckpoints = %+v (%v)", byNode, err)
	}

	// Insert 205 checkpoints into proj-fifo -> FIFO retains newest 200.
	for i := 1; i <= MaxCheckpointsPerProject+5; i++ {
		rec := sampleCheckpointRec(
			fmt.Sprintf("chk-fifo-%03d", i),
			"proj-fifo",
			"node-1",
			fmt.Sprintf("2026-12-20T02:%02d:%02dZ", i/60, i%60),
		)
		if err := st.InsertCheckpoint(ctx, rec); err != nil {
			t.Fatalf("insert fifo #%d: %v", i, err)
		}
	}
	cnt, err := st.CountCheckpointsByProject(ctx, "proj-fifo")
	if err != nil || cnt != MaxCheckpointsPerProject {
		t.Fatalf("fifo count = %d (%v), want %d", cnt, err, MaxCheckpointsPerProject)
	}
	for i := 1; i <= 5; i++ {
		if _, err := st.GetCheckpoint(ctx, fmt.Sprintf("chk-fifo-%03d", i)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected evicted checkpoint %d to be gone, got %v", i, err)
		}
	}
	newest, err := st.ListCheckpoints(ctx, "proj-fifo", "", MaxCheckpointsPerProject)
	if err != nil || len(newest) != MaxCheckpointsPerProject || newest[0].ID != "chk-fifo-205" || newest[len(newest)-1].ID != "chk-fifo-006" {
		t.Fatalf("unexpected fifo bounds: len=%d first=%s last=%s err=%v", len(newest), newest[0].ID, newest[len(newest)-1].ID, err)
	}
}

func TestFirewallPolicyRulesAtomicReplaceRollbackAndCascade(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, _, err := st.GetFirewallPolicyAndRules(ctx, "proj-1", "node-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing policy = %v, want ErrNotFound", err)
	}

	// Capacity cap enforced before mutation.
	overRules := make([]FirewallIPRuleRecord, MaxFirewallIPRulesPerNode+1)
	for i := range overRules {
		overRules[i] = sampleRuleRec(fmt.Sprintf("fwr-%03d", i), "proj-1", "node-1", "192.0.2.10", "allow", "2026-12-20T00:00:00Z")
	}
	if err := st.ReplaceFirewallPolicyAndRulesTx(ctx, nil, samplePolicyRec("proj-1", "node-1", "2026-12-20T00:00:00Z"), overRules); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("over-capacity replace = %v, want ErrCapacityExceeded", err)
	}

	// Mismatched project/node in rules rejected.
	badScopeRule := sampleRuleRec("fwr-bad-scope", "proj-2", "node-1", "192.0.2.10", "allow", "2026-12-20T00:00:00Z")
	if err := st.ReplaceFirewallPolicyAndRulesTx(ctx, nil, samplePolicyRec("proj-1", "node-1", "2026-12-20T00:00:00Z"), []FirewallIPRuleRecord{badScopeRule}); err == nil {
		t.Fatal("expected error for mismatched rule project/node")
	}

	// Atomic preflight + policy + rules insert.
	preflight := sampleCheckpointRec("chk-fw-1", "proj-1", "node-1", "2026-12-20T03:00:00Z")
	preflight.Kind = "firewall_preflight"
	preflight.PolicySnapshotJSON = `{"policy":{"profile":"web_standard"}}`
	rules := []FirewallIPRuleRecord{
		sampleRuleRec("fwr-1", "proj-1", "node-1", "198.51.100.10", "allow", "2026-12-20T03:00:00Z"),
		sampleRuleRec("fwr-2", "proj-1", "node-1", "203.0.113.0/24", "block", "2026-12-20T03:00:01Z"),
	}
	pol := samplePolicyRec("proj-1", "node-1", "2026-12-20T03:00:01Z")
	if err := st.ReplaceFirewallPolicyAndRulesTx(ctx, &preflight, pol, rules); err != nil {
		t.Fatalf("ReplaceFirewallPolicyAndRulesTx: %v", err)
	}

	gotPol, gotRules, err := st.GetFirewallPolicyAndRules(ctx, "proj-1", "node-1")
	if err != nil || gotPol.Profile != "web_standard" || len(gotRules) != 2 || gotRules[0].ID != "fwr-1" {
		t.Fatalf("GetFirewallPolicyAndRules = (%+v, %+v, %v)", gotPol, gotRules, err)
	}

	// Duplicate rule ID inside batch rolls back cleanly.
	dupRules := []FirewallIPRuleRecord{
		sampleRuleRec("fwr-dup", "proj-1", "node-1", "192.0.2.1", "allow", "2026-12-20T03:01:00Z"),
		sampleRuleRec("fwr-dup", "proj-1", "node-1", "192.0.2.2", "allow", "2026-12-20T03:01:00Z"),
	}
	if err := st.ReplaceFirewallPolicyAndRulesTx(ctx, nil, pol, dupRules); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate rule batch = %v, want ErrConflict", err)
	}

	// RollbackCheckpointTx missing checkpoint -> ErrNotFound.
	if _, err := st.RollbackCheckpointTx(ctx, "chk-nope", "2026-12-20T04:00:00Z", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing rollback = %v, want ErrNotFound", err)
	}

	// Atomic rollback replaces policy and marks checkpoint restored.
	restoredPol := samplePolicyRec("proj-1", "node-1", "2026-12-20T04:00:00Z")
	restoredPol.Profile = "synapse_stealth"
	restoredRules := []FirewallIPRuleRecord{
		sampleRuleRec("fwr-r1", "proj-1", "node-1", "2001:db8::1", "allow", "2026-12-20T04:00:00Z"),
	}
	updatedCP, err := st.RollbackCheckpointTx(ctx, "chk-fw-1", "2026-12-20T04:00:00Z", &restoredPol, restoredRules)
	if err != nil || updatedCP.RestoreStatus != "restored" || updatedCP.RestoredAt != "2026-12-20T04:00:00Z" {
		t.Fatalf("RollbackCheckpointTx = (%+v, %v)", updatedCP, err)
	}
	afterPol, afterRules, err := st.GetFirewallPolicyAndRules(ctx, "proj-1", "node-1")
	if err != nil || afterPol.Profile != "synapse_stealth" || len(afterRules) != 1 || afterRules[0].ID != "fwr-r1" {
		t.Fatalf("after rollback = (%+v, %+v, %v)", afterPol, afterRules, err)
	}

	// Delete policy cascades to firewall_ip_rules.
	if err := st.DeleteFirewallPolicy(ctx, "proj-1", "node-1"); err != nil {
		t.Fatalf("DeleteFirewallPolicy: %v", err)
	}
	var ruleCnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM firewall_ip_rules WHERE project_id='proj-1' AND node_id='node-1'`).Scan(&ruleCnt); err != nil || ruleCnt != 0 {
		t.Fatalf("expected cascade delete of firewall_ip_rules, got %d (%v)", ruleCnt, err)
	}
	if err := st.DeleteFirewallPolicy(ctx, "proj-1", "node-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteFirewallPolicy = %v, want ErrNotFound", err)
	}
}

func TestCheckpointsAndFirewallFailOnClosedDB(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	if err := st.InsertCheckpoint(ctx, sampleCheckpointRec("chk-1", "p1", "n1", "2026-12-20T00:00:00Z")); err == nil {
		t.Fatal("expected error on closed InsertCheckpoint")
	}
	if _, err := st.CountCheckpointsByProject(ctx, "p1"); err == nil {
		t.Fatal("expected error on closed CountCheckpointsByProject")
	}
	if _, err := st.GetCheckpoint(ctx, "chk-1"); err == nil {
		t.Fatal("expected error on closed GetCheckpoint")
	}
	if _, err := st.ListCheckpoints(ctx, "p1", "", 10); err == nil {
		t.Fatal("expected error on closed ListCheckpoints")
	}
	if _, _, err := st.GetFirewallPolicyAndRules(ctx, "p1", "n1"); err == nil {
		t.Fatal("expected error on closed GetFirewallPolicyAndRules")
	}
	if err := st.ReplaceFirewallPolicyAndRulesTx(ctx, nil, samplePolicyRec("p1", "n1", "2026-12-20T00:00:00Z"), nil); err == nil {
		t.Fatal("expected error on closed ReplaceFirewallPolicyAndRulesTx")
	}
	if _, err := st.RollbackCheckpointTx(ctx, "chk-1", "2026-12-20T00:00:00Z", nil, nil); err == nil {
		t.Fatal("expected error on closed RollbackCheckpointTx")
	}
	if err := st.DeleteFirewallPolicy(ctx, "p1", "n1"); err == nil {
		t.Fatal("expected error on closed DeleteFirewallPolicy")
	}
}
