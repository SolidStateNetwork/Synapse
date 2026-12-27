package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigration0020CockpitUsageSchemaForbiddenColumnsAndIndexes(t *testing.T) {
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
	if len(applied) != LatestSchemaVersion || LatestSchemaVersion != 20 {
		t.Fatalf("applied=%d LatestSchemaVersion=%d, want 20", len(applied), LatestSchemaVersion)
	}
	if applied[19].Version != 20 || applied[19].Name != "p8_cockpit_usage" {
		t.Fatalf("unexpected v20 migration metadata: %+v", applied[19])
	}

	forbiddenSubstrings := []string{
		"secret", "token", "password", "key", "url", "ip", "command", "shell",
		"skip_", "pipeline_", "script_", "tip_",
	}
	tables := []string{
		"cockpit_service_units",
		"cockpit_upgrade_plans",
		"cockpit_gateway_checks",
		"erp_usage_exports",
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
		"idx_cockpit_service_units_proj_node_updated",
		"idx_cockpit_upgrade_plans_proj_created",
		"idx_cockpit_gateway_checks_gw_checked",
		"idx_erp_usage_exports_tenant_created",
	}
	for _, idx := range indexes {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
		}
	}
}

func TestMigration0020CheckConstraintsAndUpgradeFromV19(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	badSHA := "NOTHEX"
	goodSHA := strings.Repeat("a", 64)
	cases := []struct {
		name string
		sql  string
	}{
		{"unit_bad_tier", `INSERT INTO cockpit_service_units (id,project_id,node_id,unit_name,autonomy_tier,updated_at) VALUES ('u1','p','n','a.service','TIER_1_UNLEASHED','2026-12-27T00:00:00Z')`},
		{"unit_bad_action", `INSERT INTO cockpit_service_units (id,project_id,node_id,unit_name,last_action,updated_at) VALUES ('u2','p','n','b.service','stop','2026-12-27T00:00:00Z')`},
		{"unit_bad_sha", `INSERT INTO cockpit_service_units (id,project_id,node_id,unit_name,last_plan_sha256,updated_at) VALUES ('u3','p','n','c.service','` + badSHA + `','2026-12-27T00:00:00Z')`},
		{"plan_bad_mode", `INSERT INTO cockpit_upgrade_plans (id,project_id,node_id,mode,plan_sha256,created_at) VALUES ('p1','p','n','major','` + goodSHA + `','2026-12-27T00:00:00Z')`},
		{"plan_non_array", `INSERT INTO cockpit_upgrade_plans (id,project_id,node_id,mode,packages_json,plan_sha256,created_at) VALUES ('p2','p','n','security_only','{}','` + goodSHA + `','2026-12-27T00:00:00Z')`},
		{"plan_bad_tier", `INSERT INTO cockpit_upgrade_plans (id,project_id,node_id,mode,autonomy_tier,plan_sha256,created_at) VALUES ('p3','p','n','security_only','TIER_2_WORKSPACE_JAIL','` + goodSHA + `','2026-12-27T00:00:00Z')`},
		{"gw_bad_kind", `INSERT INTO cockpit_gateway_checks (id,gateway_id,gateway_kind,checked_at) VALUES ('g1','gw','other','2026-12-27T00:00:00Z')`},
		{"gw_bad_status", `INSERT INTO cockpit_gateway_checks (id,gateway_id,gateway_kind,health_status,checked_at) VALUES ('g2','gw','litellm',600,'2026-12-27T00:00:00Z')`},
		{"gw_bad_err_class", `INSERT INTO cockpit_gateway_checks (id,gateway_id,gateway_kind,error_class,checked_at) VALUES ('g3','gw','litellm','arbitrary','2026-12-27T00:00:00Z')`},
		{"exp_bad_format", `INSERT INTO erp_usage_exports (id,tenant_id,period_start,period_end,format,content_hash,created_at) VALUES ('e1','default','2026-12-01T00:00:00Z','2026-12-02T00:00:00Z','xml','` + goodSHA + `','2026-12-27T00:00:00Z')`},
		{"exp_bad_hash", `INSERT INTO erp_usage_exports (id,tenant_id,period_start,period_end,format,content_hash,created_at) VALUES ('e2','default','2026-12-01T00:00:00Z','2026-12-02T00:00:00Z','json','short','2026-12-27T00:00:00Z')`},
		{"exp_neg_cost", `INSERT INTO erp_usage_exports (id,tenant_id,period_start,period_end,format,total_cost_micro_usd,content_hash,created_at) VALUES ('e3','default','2026-12-01T00:00:00Z','2026-12-02T00:00:00Z','csv',-1,'` + goodSHA + `','2026-12-27T00:00:00Z')`},
	}
	for _, tc := range cases {
		if _, err := st.WriterDB().ExecContext(ctx, tc.sql); err == nil {
			t.Errorf("case %s: expected CHECK violation, got nil", tc.name)
		}
	}

	// Forward upgrade from v19 -> v20 and tampered checksum rejection.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDBFilename)
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	var upTo19 []Migration
	for _, m := range all {
		if m.Version <= 19 {
			upTo19 = append(upTo19, m)
		}
	}
	if err := ApplyMigrations(ctx, raw, upTo19); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO core_update_events (id,action,outcome,created_at)
		VALUES ('ev-keep','check','noop','2026-12-26T00:00:00Z')
	`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	up, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade v19->v20: %v", err)
	}
	applied, err := up.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[19].Version != 20 {
		t.Fatalf("expected v20 after upgrade, got len=%d err=%v", len(applied), err)
	}
	var kept int
	if err := up.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM core_update_events WHERE id='ev-keep'`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("v19 row lost after upgrade: %d %v", kept, err)
	}
	if _, err := up.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=20`); err != nil {
		t.Fatal(err)
	}
	_ = up.Close()
	if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v20 checksum, got %v", err)
	}
}
