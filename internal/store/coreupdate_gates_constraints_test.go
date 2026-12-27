package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigration0019CoreUpdateGatesSchemaForbiddenColumnsAndIndexes(t *testing.T) {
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
	if applied[18].Version != 19 || applied[18].Name != "p8_coreupdate_gates" {
		t.Fatalf("unexpected v19 migration metadata: %+v", applied[18])
	}

	forbiddenSubstrings := []string{
		"secret", "token", "password", "key", "url", "ip", "command", "shell",
		"skip_", "pipeline_", "script_", "tip_",
	}
	tables := []string{
		"core_update_events",
		"replacement_gate_evaluations",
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
		"idx_core_update_events_created_at",
		"idx_core_update_events_action_outcome",
		"idx_replacement_gate_evals_evaluated_at",
		"idx_replacement_gate_evals_verdict_evaluated",
	}
	for _, idx := range indexes {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
		}
	}

	var totalIndexes int
	if err := st.ReaderDB().QueryRowContext(
		ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name IN ('core_update_events','replacement_gate_evaluations') AND name LIKE 'idx_%'`,
	).Scan(&totalIndexes); err != nil || totalIndexes != 4 {
		t.Fatalf("expected exactly 4 explicit indexes on v19 tables, got %d (err=%v)", totalIndexes, err)
	}
}

func TestMigration0019CoreUpdateGatesCheckConstraints(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	db := st.WriterDB()
	validHex := strings.Repeat("a", 64)
	upperHex := strings.Repeat("A", 64)
	validSigner := strings.Repeat("F", 16)
	lowerSigner := strings.Repeat("f", 16)
	ts := "2026-12-26T12:00:00Z"
	tooLongTracks := `"` + strings.Repeat("x", 65536) + `"`

	badStmts := []struct {
		name string
		sql  string
		args []any
	}{
		{"event bad id empty", `INSERT INTO core_update_events (id,action,outcome,created_at) VALUES ('','check','ok',?)`, []any{ts}},
		{"event bad action", `INSERT INTO core_update_events (id,action,outcome,created_at) VALUES ('e1','deploy','ok',?)`, []any{ts}},
		{"event bad channel", `INSERT INTO core_update_events (id,action,channel,outcome,created_at) VALUES ('e2','check','nightly','ok',?)`, []any{ts}},
		{"event bad outcome", `INSERT INTO core_update_events (id,action,outcome,created_at) VALUES ('e3','check','pending',?)`, []any{ts}},
		{"event bad active_slot", `INSERT INTO core_update_events (id,action,outcome,active_slot,created_at) VALUES ('e4','stage','ok','c',?)`, []any{ts}},
		{"event bad target_slot", `INSERT INTO core_update_events (id,action,outcome,target_slot,created_at) VALUES ('e5','stage','ok','z',?)`, []any{ts}},
		{"event upper artifact sha256", `INSERT INTO core_update_events (id,action,outcome,artifact_sha256,created_at) VALUES ('e6','stage','ok',?,?)`, []any{upperHex, ts}},
		{"event short artifact sha256", `INSERT INTO core_update_events (id,action,outcome,artifact_sha256,created_at) VALUES ('e7','stage','ok','abcd',?)`, []any{ts}},
		{"event lower signer_id", `INSERT INTO core_update_events (id,action,outcome,signer_id,created_at) VALUES ('e8','stage','ok',?,?)`, []any{lowerSigner, ts}},
		{"event short signer_id", `INSERT INTO core_update_events (id,action,outcome,signer_id,created_at) VALUES ('e9','stage','ok','ABCD',?)`, []any{ts}},
		{"event version too long", `INSERT INTO core_update_events (id,action,outcome,from_version,created_at) VALUES ('e10','check','ok',?,?)`, []any{strings.Repeat("1", 65), ts}},
		{"event checkpoint too long", `INSERT INTO core_update_events (id,action,outcome,checkpoint_id,created_at) VALUES ('e11','stage','ok',?,?)`, []any{strings.Repeat("c", 129), ts}},
		{"event actor too long", `INSERT INTO core_update_events (id,action,outcome,actor,created_at) VALUES ('e12','check','ok',?,?)`, []any{strings.Repeat("a", 97), ts}},
		{"event reason too long", `INSERT INTO core_update_events (id,action,outcome,reason_class,created_at) VALUES ('e13','check','rejected',?,?)`, []any{strings.Repeat("r", 65), ts}},
		{"event empty created_at", `INSERT INTO core_update_events (id,action,outcome,created_at) VALUES ('e14','check','ok','')`, nil},
		{"eval bad verdict", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g1','cutover_approved',8,0,14,28,30,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval tracks sum != 8", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g2','blocked',7,0,14,28,30,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval shadow_days 0", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g3','blocked',0,8,0,28,30,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval panic_shadow_days 0", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g4','blocked',0,8,14,0,30,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval standby_days 0", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g5','blocked',0,8,14,28,0,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval advisory_estimate_e16 0", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,advisory_estimate_e16,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g6','blocked',0,8,14,28,30,0,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval owner_signoff_required 0", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,owner_signoff_required,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g7','blocked',0,8,14,28,30,0,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval bad audit_chain_valid", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g8','blocked',0,8,14,28,30,2,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval negative audit_entry_count", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g9','blocked',0,8,14,28,30,1,-1,'[]',?,?)`, []any{validHex, ts}},
		{"eval bad json", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g10','blocked',0,8,14,28,30,1,0,'{bad',?,?)`, []any{validHex, ts}},
		{"eval tracks_json too large", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11','blocked',0,8,14,28,30,1,0,?,?,?)`, []any{tooLongTracks, validHex, ts}},
		{"eval tracks_json non-array object", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11b','blocked',0,8,14,28,30,1,0,'{}',?,?)`, []any{validHex, ts}},
		{"eval tracks_json multibyte overflow", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11c','blocked',0,8,14,28,30,1,0,?,?,?)`, []any{`["` + strings.Repeat("é", 40000) + `"]`, validHex, ts}},
		{"eval shadow_days > 3650", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11d','blocked',0,8,3651,28,30,1,0,'[]',?,?)`, []any{validHex, ts}},
		{"eval panic_shadow_days > 3650", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11e','blocked',0,8,14,3651,30,1,0,'[]',?,?)`, []any{validHex, ts}},
		{"eval standby_days > 3650", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11f','blocked',0,8,14,28,3651,1,0,'[]',?,?)`, []any{validHex, ts}},
		{"eval forged ready blocked tracks", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11g','ready_for_owner_review',7,1,14,28,30,1,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval forged ready invalid audit", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11h','ready_for_owner_review',8,0,14,28,30,0,1,'[]',?,?)`, []any{validHex, ts}},
		{"eval forged ready empty audit", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g11i','ready_for_owner_review',8,0,14,28,30,1,0,'[]',?,?)`, []any{validHex, ts}},
		{"eval upper report_sha256", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g12','blocked',0,8,14,28,30,1,0,'[]',?,?)`, []any{upperHex, ts}},
		{"eval empty evaluated_at", `INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,evaluated_at) VALUES ('g13','blocked',0,8,14,28,30,1,0,'[]',?,'')`, []any{validHex}},
	}
	for _, tc := range badStmts {
		if _, err := db.ExecContext(ctx, tc.sql, tc.args...); err == nil {
			t.Errorf("expected CHECK failure for %s", tc.name)
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO core_update_events (id,action,channel,outcome,active_slot,target_slot,from_version,to_version,artifact_sha256,signer_id,checkpoint_id,actor,reason_class,created_at) VALUES ('ok-ev','stage','stable','ok','a','b','v2.5.1','v2.5.2',?,?,'chk-core-1','operator','none',?)`,
		validHex, validSigner, ts,
	); err != nil {
		t.Fatalf("expected valid core_update_events insert to pass: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO replacement_gate_evaluations (id,overall_verdict,ready_tracks,blocked_tracks,shadow_days_target,panic_shadow_days_target,standby_days_target,audit_chain_valid,audit_entry_count,tracks_json,report_sha256,actor,evaluated_at) VALUES ('ok-evl','blocked',0,8,14,28,30,1,2,'[]',?,'operator',?)`,
		validHex, ts,
	); err != nil {
		t.Fatalf("expected valid replacement_gate_evaluations insert to pass: %v", err)
	}
}

func TestMigration0019UpgradeFromV18AndChecksumTamper(t *testing.T) {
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
	var upTo18 []Migration
	for _, m := range allMigs {
		if m.Version <= 18 {
			upTo18 = append(upTo18, m)
		}
	}
	if len(upTo18) != 18 {
		_ = raw.Close()
		t.Fatalf("expected 18 migrations <= v18, got %d", len(upTo18))
	}
	if err := ApplyMigrations(ctx, raw, upTo18); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,created_at,updated_at)
		VALUES ('pol-keep','proj','Keep','cpu_pct','daily','2026-12-26T00:00:00Z','2026-12-26T00:00:00Z')
	`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade v18->v19: %v", err)
	}
	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[18].Version != 19 || applied[18].Name != "p8_coreupdate_gates" {
		t.Fatalf("expected v19..v%d after upgrade, got len=%d err=%v", LatestSchemaVersion, len(applied), err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM archive_policies WHERE id='pol-keep'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("v18 row lost after upgrade: %d %v", cnt, err)
	}

	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=19`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v19 checksum, got %v", err)
	}
}
