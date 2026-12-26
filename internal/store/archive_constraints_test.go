package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigration0018ArchiveSchemaForbiddenColumnsAndIndexes(t *testing.T) {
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
	if len(applied) != LatestSchemaVersion || LatestSchemaVersion != 19 {
		t.Fatalf("applied=%d LatestSchemaVersion=%d, want 19", len(applied), LatestSchemaVersion)
	}
	if applied[17].Version != 18 || applied[17].Name != "p8_archive" {
		t.Fatalf("unexpected v18 migration metadata: %+v", applied[17])
	}

	forbiddenSubstrings := []string{
		"secret", "token", "password", "key", "url", "ip", "command", "shell",
	}
	tables := []string{
		"archive_policies",
		"archive_rollups",
		"archive_signed_digests",
		"archive_compliance_reports",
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
				if sub == "ip" && tbl == "archive_signed_digests" && low == "tip_hash" {
					continue
				}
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
		"idx_archive_policies_tenant_project",
		"idx_archive_rollups_policy_id",
		"idx_archive_rollups_metric_window_bucket",
		"idx_archive_digests_sealed_at",
		"idx_archive_reports_status_generated",
	}
	for _, idx := range indexes {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
		}
	}
}

func TestMigration0018ArchiveCheckConstraintsAndCascade(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	db := st.WriterDB()
	validHex := strings.Repeat("a", 64)
	upperHex := strings.Repeat("A", 64)
	validFP := "sha256:" + strings.Repeat("b", 16)
	ts := "2026-12-26T09:00:00Z"
	tooLongMD := strings.Repeat("x", 65537)

	badStmts := []struct {
		name string
		sql  string
		args []any
	}{
		{"policy bad metric", `INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,created_at,updated_at) VALUES ('p1','proj','Bad','gpu_pct','daily',?,?)`, []any{ts, ts}},
		{"policy bad window", `INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,created_at,updated_at) VALUES ('p2','proj','Bad','cpu_pct','weekly',?,?)`, []any{ts, ts}},
		{"policy retention 0", `INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,retention_days,created_at,updated_at) VALUES ('p3','proj','Bad','cpu_pct','daily',0,?,?)`, []any{ts, ts}},
		{"policy retention 3651", `INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,retention_days,created_at,updated_at) VALUES ('p4','proj','Bad','cpu_pct','daily',3651,?,?)`, []any{ts, ts}},
		{"policy bad enabled", `INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,enabled,created_at,updated_at) VALUES ('p5','proj','Bad','cpu_pct','daily',2,?,?)`, []any{ts, ts}},
		{"rollup bad metric", `INSERT INTO archive_rollups (id,project_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r1','proj','net_bps','hourly',?,?,1,1,1,1,1,?,?)`, []any{ts, ts, validHex, ts}},
		{"rollup bad window", `INSERT INTO archive_rollups (id,project_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r2','proj','cpu_pct','yearly',?,?,1,1,1,1,1,?,?)`, []any{ts, ts, validHex, ts}},
		{"rollup sample 0", `INSERT INTO archive_rollups (id,project_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r3','proj','cpu_pct','hourly',?,?,0,1,1,1,1,?,?)`, []any{ts, ts, validHex, ts}},
		{"rollup upper hex", `INSERT INTO archive_rollups (id,project_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r4','proj','cpu_pct','hourly',?,?,1,1,1,1,1,?,?)`, []any{ts, ts, upperHex, ts}},
		{"digest last_seq < first_seq", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,sealed_at) VALUES ('d1',5,4,1,?,?,?,?,?,?)`, []any{validHex, validHex, validHex, validFP, validHex, ts}},
		{"digest bad head hex", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,sealed_at) VALUES ('d2',1,1,1,?,?,?,?,?,?)`, []any{upperHex, validHex, validHex, validFP, validHex, ts}},
		{"digest bad prev hex", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,prev_snapshot_sha256,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,sealed_at) VALUES ('d3',1,1,1,?,?, 'short', ?,?,?,?)`, []any{validHex, validHex, validHex, validFP, validHex, ts}},
		{"digest bad fingerprint prefix", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,sealed_at) VALUES ('d4',1,1,1,?,?,?,?,?,?)`, []any{validHex, validHex, validHex, "sha512:" + strings.Repeat("b", 16), validHex, ts}},
		{"digest bad fingerprint upper", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,sealed_at) VALUES ('d5',1,1,1,?,?,?,?,?,?)`, []any{validHex, validHex, validHex, "sha256:" + strings.Repeat("B", 16), validHex, ts}},
		{"digest rel_path dotdot", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,artifact_rel_path,sealed_at) VALUES ('d6',1,1,1,?,?,?,?,?,'archive/../evil.json',?)`, []any{validHex, validHex, validHex, validFP, validHex, ts}},
		{"digest rel_path leading slash", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,artifact_rel_path,sealed_at) VALUES ('d7',1,1,1,?,?,?,?,?,'/etc/passwd',?)`, []any{validHex, validHex, validHex, validFP, validHex, ts}},
		{"digest bad verified", `INSERT INTO archive_signed_digests (id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,verified,sealed_at) VALUES ('d8',1,1,1,?,?,?,?,?,2,?)`, []any{validHex, validHex, validHex, validFP, validHex, ts}},
		{"report bad status", `INSERT INTO archive_compliance_reports (id,project_id,period_label,overall_status,summary_json,markdown,content_sha256,generated_at) VALUES ('rp1','proj','2026-12','unknown','{}','# ok',?,?)`, []any{validHex, ts}},
		{"report bad json", `INSERT INTO archive_compliance_reports (id,project_id,period_label,overall_status,summary_json,markdown,content_sha256,generated_at) VALUES ('rp2','proj','2026-12','compliant','{bad','# ok',?,?)`, []any{validHex, ts}},
		{"report markdown too large", `INSERT INTO archive_compliance_reports (id,project_id,period_label,overall_status,summary_json,markdown,content_sha256,generated_at) VALUES ('rp3','proj','2026-12','compliant','{}',?,?,?)`, []any{tooLongMD, validHex, ts}},
		{"report negative redactions", `INSERT INTO archive_compliance_reports (id,project_id,period_label,overall_status,summary_json,markdown,redactions_applied,content_sha256,generated_at) VALUES ('rp4','proj','2026-12','compliant','{}','# ok',-1,?,?)`, []any{validHex, ts}},
		{"report bad hex", `INSERT INTO archive_compliance_reports (id,project_id,period_label,overall_status,summary_json,markdown,content_sha256,generated_at) VALUES ('rp5','proj','2026-12','compliant','{}','# ok',?,?)`, []any{upperHex, ts}},
	}
	for _, tc := range badStmts {
		if _, err := db.ExecContext(ctx, tc.sql, tc.args...); err == nil {
			t.Errorf("expected CHECK failure for %s", tc.name)
		}
	}

	// Verify ON DELETE CASCADE from archive_policies to rollups, digests, and reports.
	if _, err := db.ExecContext(ctx, `INSERT INTO archive_policies (id,project_id,name,metric_kind,window_kind,created_at,updated_at) VALUES ('pol-cas','proj','Cas','cpu_pct','hourly',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO archive_rollups (id,project_id,policy_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('rl-cas','proj','pol-cas','cpu_pct','hourly',?,?,1,10,20,15,20,?,?)`, ts, ts, validHex, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO archive_signed_digests (id,project_id,policy_id,first_seq,last_seq,entry_count,head_hash,tip_hash,snapshot_sha256,signer_fingerprint,signature_hmac_sha256,artifact_rel_path,sealed_at) VALUES ('dg-cas','proj','pol-cas',1,1,1,?,?,?,?,'`+validHex+`','archive/default/dg-cas.AuditSnapshot.json',?)`, validHex, validHex, validHex, validFP, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO archive_compliance_reports (id,project_id,policy_id,period_label,overall_status,summary_json,markdown,content_sha256,generated_at) VALUES ('rp-cas','proj','pol-cas','2026-12','compliant','{}','# ok',?,?)`, validHex, ts); err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM archive_policies WHERE id='pol-cas'`); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"archive_rollups", "archive_signed_digests", "archive_compliance_reports"} {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM `+tbl+` WHERE policy_id='pol-cas'`).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("expected cascade delete on %s, got count=%d err=%v", tbl, cnt, err)
		}
	}
}

func TestMigration0018UpgradeFromV17AndChecksumTamper(t *testing.T) {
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
	var upTo17 []Migration
	for _, m := range allMigs {
		if m.Version <= 17 {
			upTo17 = append(upTo17, m)
		}
	}
	if len(upTo17) != 17 {
		_ = raw.Close()
		t.Fatalf("expected 17 migrations <= v17, got %d", len(upTo17))
	}
	if err := ApplyMigrations(ctx, raw, upTo17); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO project_governance (project_id, visibility, created_at, updated_at)
		VALUES ('proj-keep', 'private', '2026-12-26T00:00:00Z', '2026-12-26T00:00:00Z')
	`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade v17->v18: %v", err)
	}
	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[17].Version != 18 || applied[17].Name != "p8_archive" {
		t.Fatalf("expected v18..v%d after upgrade, got len=%d err=%v", LatestSchemaVersion, len(applied), err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM project_governance WHERE project_id='proj-keep'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("v17 row lost after upgrade: %d %v", cnt, err)
	}

	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=18`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v18 checksum, got %v", err)
	}
}
