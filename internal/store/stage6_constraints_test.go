package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigration0017Stage6SchemaForbiddenColumnsAndIndexes(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	applied, err := st.AppliedMigrations(ctx)
	if err != nil {
		t.Fatalf("AppliedMigrations: %v", err)
	}
	if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 17 {
		t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 17", len(applied), LatestSchemaVersion)
	}
	if applied[16].Version != 17 || applied[16].Name != "p7c_stage6" {
		t.Fatalf("unexpected v17 migration metadata: %+v", applied[16])
	}

	forbiddenSubstrings := []string{
		"secret", "token", "password", "key", "url", "ip",
		"rollback_cmd", "deploy_cmd", "start_command", "command", "shell",
	}
	tables := []string{
		"blueprint_deployments",
		"playbooks",
		"playbook_runs",
		"project_node_assignments",
		"system_update_plans",
		"project_governance",
	}
	for _, tbl := range tables {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
		}
		rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var cid, notnull, pk int
			var name, colType string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			low := strings.ToLower(name)
			for _, sub := range forbiddenSubstrings {
				if strings.Contains(low, sub) {
					_ = rows.Close()
					t.Fatalf("table %s contains forbidden column %q (matched %q)", tbl, name, sub)
				}
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		_ = rows.Close()
	}

	indexes := []string{
		"idx_blueprint_deployments_project_node",
		"idx_playbooks_project_id",
		"idx_playbook_runs_playbook_created",
		"idx_project_nodes_node_id",
		"idx_system_update_plans_project_created",
		"idx_project_governance_visibility",
	}
	for _, idx := range indexes {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
		}
	}
}

func TestMigration0017Stage6CheckConstraintsAndCascade(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	db := st.WriterDB()
	validHex := strings.Repeat("a", 64)
	upperHex := strings.Repeat("A", 64)
	ts := "2026-12-25T12:00:00Z"

	badStmts := []struct {
		name string
		sql  string
		args []any
	}{
		{"bp port 22", `INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,autonomy_tier,current_status,created_at,updated_at) VALUES ('b1','p1','n1','bp',22,'TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{ts, ts}},
		{"bp port 51820", `INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,autonomy_tier,current_status,created_at,updated_at) VALUES ('b2','p1','n1','bp',51820,'TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{ts, ts}},
		{"bp port 8443", `INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,autonomy_tier,current_status,created_at,updated_at) VALUES ('b3','p1','n1','bp',8443,'TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{ts, ts}},
		{"bp port 1023", `INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,autonomy_tier,current_status,created_at,updated_at) VALUES ('b4','p1','n1','bp',1023,'TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{ts, ts}},
		{"bp bad bind", `INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,bind_address,autonomy_tier,current_status,created_at,updated_at) VALUES ('b5','p1','n1','bp',4060,'192.0.2.10','TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{ts, ts}},
		{"bp cors wildcard", `INSERT INTO blueprint_deployments (id,project_id,node_id,blueprint_id,port,cors_policy,autonomy_tier,current_status,created_at,updated_at) VALUES ('b6','p1','n1','bp',4060,'*','TIER_2_WORKSPACE_JAIL','deployed',?,?)`, []any{ts, ts}},
		{"pb invalid json", `INSERT INTO playbooks (id,project_id,name,steps_json,created_at,updated_at) VALUES ('pb1','p1','Bad','not-json',?,?)`, []any{ts, ts}},
		{"upd bad hex", `INSERT INTO system_update_plans (id,project_id,target_kind,target_version,artifact_sha256,plan_sha256,created_at,updated_at) VALUES ('u1','p1','core','2.6.0',?,?,?,?)`, []any{upperHex, validHex, ts, ts}},
		{"upd bad plan hex", `INSERT INTO system_update_plans (id,project_id,target_kind,target_version,artifact_sha256,plan_sha256,created_at,updated_at) VALUES ('u2','p1','core','2.6.0',?,'short',?,?)`, []any{validHex, ts, ts}},
		{"upd bad json", `INSERT INTO system_update_plans (id,project_id,target_kind,target_version,target_nodes_json,artifact_sha256,plan_sha256,created_at,updated_at) VALUES ('u3','p1','fleet','2.6.0','{bad',?,?,?,?)`, []any{validHex, validHex, ts, ts}},
		{"upd fleet applied without canary", `INSERT INTO system_update_plans (id,project_id,target_kind,target_version,canary_verified,artifact_sha256,plan_sha256,current_status,created_at,updated_at) VALUES ('u4','p1','fleet','2.6.0',0,?,?,'applied',?,?)`, []any{validHex, validHex, ts, ts}},
		{"upd bad tier", `INSERT INTO system_update_plans (id,project_id,target_kind,target_version,artifact_sha256,plan_sha256,autonomy_tier,created_at,updated_at) VALUES ('u5','p1','core','2.6.0',?,?,'TIER_1_UNLEASHED',?,?)`, []any{validHex, validHex, ts, ts}},
		{"gov bad vis", `INSERT INTO project_governance (project_id,visibility,created_at,updated_at) VALUES ('p1','internal',?,?)`, []any{ts, ts}},
		{"gov bad json", `INSERT INTO project_governance (project_id,active_cartridges_json,created_at,updated_at) VALUES ('p1','bad',?,?)`, []any{ts, ts}},
	}
	for _, tc := range badStmts {
		if _, err := db.ExecContext(ctx, tc.sql, tc.args...); err == nil {
			t.Errorf("expected CHECK failure for %s", tc.name)
		}
	}

	// Verify ON DELETE CASCADE from playbooks to playbook_runs.
	if _, err := db.ExecContext(ctx, `INSERT INTO playbooks (id,project_id,name,steps_json,created_at,updated_at) VALUES ('pb-cas','p1','Cas','[{"id":"s1","action":"audit_note"}]',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO playbook_runs (id,playbook_id,project_id,trigger_kind,status,started_at,finished_at,created_at) VALUES ('run-cas','pb-cas','p1','manual','succeeded',?,?,?)`, ts, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM playbooks WHERE id='pb-cas'`); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM playbook_runs WHERE id='run-cas'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected cascade delete of playbook_runs, got count=%d err=%v", cnt, err)
	}
}

func TestMigration0017UpgradeFromV16AndChecksumTamper(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDBFilename)

	raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
	if err != nil {
		t.Fatal(err)
	}
	allMigs, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	var upTo16 []Migration
	for _, m := range allMigs {
		if m.Version <= 16 {
			upTo16 = append(upTo16, m)
		}
	}
	if len(upTo16) != 16 {
		_ = raw.Close()
		t.Fatalf("expected 16 migrations <= v16, got %d", len(upTo16))
	}
	if err := ApplyMigrations(ctx, raw, upTo16); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO security_lapi_targets (id, name, created_at, updated_at)
		VALUES ('lapi-keep', 'Keep LAPI', '2026-12-25T00:00:00Z', '2026-12-25T00:00:00Z')
	`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade v16->v17: %v", err)
	}
	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[16].Version != 17 || applied[16].Name != "p7c_stage6" {
		t.Fatalf("expected v17..v%d after upgrade, got len=%d err=%v", LatestSchemaVersion, len(applied), err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM security_lapi_targets WHERE id='lapi-keep'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("v16 row lost after upgrade: %d %v", cnt, err)
	}

	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=17`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v17 checksum, got %v", err)
	}
}
