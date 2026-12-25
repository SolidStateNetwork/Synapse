package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigration0016SecuritySchemaForbiddenColumnsAndIndexes(t *testing.T) {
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
	if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 16 {
		t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 16", len(applied), LatestSchemaVersion)
	}
	if applied[15].Version != 16 || applied[15].Name != "p7_security" {
		t.Fatalf("unexpected v16 migration metadata: %+v", applied[15])
	}

	forbidden := map[string]bool{
		"url": true, "base_url": true, "ip": true, "host": true,
		"token": true, "auth_token": true, "password": true, "auth_password": true,
		"user": true, "auth_user": true, "username": true,
		"secret": true, "key": true, "private_key": true,
	}
	tables := []string{
		"security_lapi_targets",
		"security_fim_baselines",
		"security_findings",
		"security_blocklist_entries",
		"security_audit_scores",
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
			if forbidden[strings.ToLower(name)] {
				_ = rows.Close()
				t.Fatalf("forbidden column %q found in %s", name, tbl)
			}
		}
		_ = rows.Close()
	}

	expectedIndexes := []string{
		"idx_security_lapi_node_id",
		"idx_security_fim_project_node",
		"idx_security_findings_cat_status_seen",
		"idx_security_findings_baseline_id",
		"idx_security_findings_lapi_target_id",
		"idx_security_blocklist_project_node",
		"idx_security_scores_project_node",
	}
	for _, idx := range expectedIndexes {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
		}
	}
}

func TestSecurityConstraintsAndCascades(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// LAPI CHECK constraints.
	badLAPI := sampleSecurityLAPI("bad-lapi", "node-a")
	badLAPI.EndpointMode = "all"
	if err := st.CreateSecurityLAPITarget(ctx, badLAPI); err == nil {
		t.Fatal("expected CHECK error on bad endpoint_mode")
	}
	badLAPI = sampleSecurityLAPI("bad-scheme", "node-a")
	badLAPI.AuthScheme = "basic"
	if err := st.CreateSecurityLAPITarget(ctx, badLAPI); err == nil {
		t.Fatal("expected CHECK error on bad auth_scheme")
	}
	goodLAPI := sampleSecurityLAPI("lapi-ok", "node-a")
	if err := st.CreateSecurityLAPITarget(ctx, goodLAPI); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateSecurityLAPIProbeResult(ctx, "lapi-ok", false, "not_allowed", "{}", "2026-12-25T10:00:00Z"); err == nil {
		t.Fatal("expected CHECK error on bad last_error_class")
	}

	// FIM CHECK constraints.
	badFIM := sampleSecurityFIM("bad-fim", "proj-1", "node-a")
	badFIM.BaselineSHA256 = strings.Repeat("A", 64)
	if _, err := st.UpsertSecurityFIMBaseline(ctx, badFIM); err == nil {
		t.Fatal("expected CHECK error on uppercase baseline_sha256")
	}
	badFIM.BaselineSHA256 = strings.Repeat("g", 64)
	if _, err := st.UpsertSecurityFIMBaseline(ctx, badFIM); err == nil {
		t.Fatal("expected CHECK error on non-hex baseline_sha256")
	}
	goodFIM := sampleSecurityFIM("fim-ok", "proj-1", "node-a")
	if _, err := st.UpsertSecurityFIMBaseline(ctx, goodFIM); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateSecurityFIMEvaluation(ctx, "fim-ok", "broken", 0, 0, 0, "2026-12-25T10:00:00Z"); err == nil {
		t.Fatal("expected CHECK error on bad FIM last_status")
	}

	// Finding CHECK constraints + ON DELETE CASCADE for both baseline_id and lapi_target_id.
	if _, err := st.CommitSecurityFindingsTx(ctx, []SecurityFindingRecord{{
		ID: "bad-sev", Category: "intrusion", Severity: "warning", Summary: "x", LastSeenAt: "2026-12-25T10:00:00Z",
	}}, nil); err == nil {
		t.Fatal("expected CHECK error on bad finding severity")
	}
	if _, err := st.WriterDB().ExecContext(ctx, `
		INSERT INTO security_findings (id, category, severity, status, summary, event_count, source, first_seen_at, last_seen_at)
		VALUES ('bad-cnt', 'intrusion', 'low', 'open', 'x', 0, 'manual', '2026-12-25T10:00:00Z', '2026-12-25T10:00:00Z')
	`); err == nil {
		t.Fatal("expected CHECK error on event_count < 1")
	}
	if _, err := st.CommitSecurityFindingsTx(ctx, []SecurityFindingRecord{
		{ID: "f-fim", ProjectID: "proj-1", NodeID: "node-a", Category: "fim", BaselineID: "fim-ok", Severity: "high", Summary: "drift", Source: "fim_eval", LastSeenAt: "2026-12-25T10:00:00Z"},
		{ID: "f-lapi", ProjectID: "proj-1", NodeID: "node-a", Category: "lapi", LAPITargetID: "lapi-ok", Severity: "medium", Summary: "down", Source: "lapi_probe", LastSeenAt: "2026-12-25T10:00:00Z"},
	}, nil); err != nil {
		t.Fatalf("insert cascade findings: %v", err)
	}
	if err := st.DeleteSecurityFIMBaseline(ctx, "fim-ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSecurityFinding(ctx, "f-fim"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected f-fim cascaded on baseline delete, got %v", err)
	}
	if err := st.DeleteSecurityLAPITarget(ctx, "lapi-ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSecurityFinding(ctx, "f-lapi"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected f-lapi cascaded on lapi target delete, got %v", err)
	}

	// Blocklist protected ports, bad SHA, and UNIQUE(node_id, cidr_or_ip, protocol, port).
	for _, port := range []int{22, 51820, 8443} {
		bl := sampleSecurityBlocklist("bad-port", "proj-1", "node-a", "198.51.100.1")
		bl.Port = port
		if _, err := st.CommitSecurityBlocklistTx(ctx, bl, nil); err == nil {
			t.Fatalf("expected CHECK error on protected port %d", port)
		}
	}
	badBL := sampleSecurityBlocklist("bad-sha", "proj-1", "node-a", "198.51.100.2")
	badBL.PlanSHA256 = strings.Repeat("Z", 64)
	if _, err := st.CommitSecurityBlocklistTx(ctx, badBL, nil); err == nil {
		t.Fatal("expected CHECK error on bad blocklist plan_sha256")
	}
	bl1 := sampleSecurityBlocklist("bl-uniq-1", "proj-1", "node-a", "198.51.100.3")
	if _, err := st.CommitSecurityBlocklistTx(ctx, bl1, nil); err != nil {
		t.Fatal(err)
	}
	bl2 := sampleSecurityBlocklist("bl-uniq-2", "proj-1", "node-a", "198.51.100.3")
	if _, err := st.CommitSecurityBlocklistTx(ctx, bl2, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate (node_id, cidr_or_ip, protocol, port), got %v", err)
	}

	// Score CHECK constraints and UNIQUE(project_id, node_id).
	if _, err := st.CommitSecurityScoreTx(ctx, sampleSecurityScore("bad-score", "p", "n", 101, "A"), nil); err == nil {
		t.Fatal("expected CHECK error on score > 100")
	}
	if _, err := st.CommitSecurityScoreTx(ctx, sampleSecurityScore("bad-grade", "p", "n", 90, "Z"), nil); err == nil {
		t.Fatal("expected CHECK error on bad grade")
	}
	if _, err := st.WriterDB().ExecContext(ctx, `
		INSERT INTO security_audit_scores (id, project_id, node_id, score, grade, evaluated_at)
		VALUES ('sc-dup-1', 'p-u', 'n-u', 90, 'A', '2026-12-25T10:00:00Z'),
		       ('sc-dup-2', 'p-u', 'n-u', 80, 'B', '2026-12-25T10:01:00Z')
	`); err == nil {
		t.Fatal("expected UNIQUE error on duplicate (project_id, node_id)")
	}
}

func TestMigration0016UpgradeFromV15AndChecksumTamper(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDBFilename)

	all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var upToV15 []Migration
	for _, m := range all {
		if m.Version <= 15 {
			upToV15 = append(upToV15, m)
		}
	}
	raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyMigrations(ctx, raw, upToV15); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO edge_adapter_targets (id, name, kind, created_at, updated_at)
		VALUES ('edge-keep', 'Keep Edge', 'traefik', '2026-12-25T00:00:00Z', '2026-12-25T00:00:00Z')
	`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade v15->v16: %v", err)
	}
	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[15].Version != 16 || applied[15].Name != "p7_security" {
		t.Fatalf("expected v16..v%d after upgrade, got len=%d err=%v", LatestSchemaVersion, len(applied), err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM edge_adapter_targets WHERE id='edge-keep'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("v15 edge row lost after upgrade: %d %v", cnt, err)
	}

	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=16`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v16 checksum, got %v", err)
	}
}

func TestSecurityStoreMethodsFailCleanlyOnClosedDatabase(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSecurityLAPITarget(ctx, sampleSecurityLAPI("a", "n")); err == nil {
		t.Fatal("expected closed error on CreateSecurityLAPITarget")
	}
	if _, err := st.GetSecurityLAPITarget(ctx, "a"); err == nil {
		t.Fatal("expected closed error on GetSecurityLAPITarget")
	}
	if _, err := st.ListSecurityLAPITargets(ctx, "", 10); err == nil {
		t.Fatal("expected closed error on ListSecurityLAPITargets")
	}
	if _, err := st.UpsertSecurityFIMBaseline(ctx, sampleSecurityFIM("f", "p", "n")); err == nil {
		t.Fatal("expected closed error on UpsertSecurityFIMBaseline")
	}
	if err := st.UpdateSecurityFIMEvaluation(ctx, "f", "clean", 0, 0, 0, "2026-12-25T10:00:00Z"); err == nil {
		t.Fatal("expected closed error on UpdateSecurityFIMEvaluation")
	}
	if _, err := st.ListSecurityFIMBaselines(ctx, "", "", 10); err == nil {
		t.Fatal("expected closed error on ListSecurityFIMBaselines")
	}
	if _, err := st.CommitSecurityFindingsTx(ctx, nil, nil); err == nil {
		t.Fatal("expected closed error on CommitSecurityFindingsTx")
	}
	if _, err := st.ListSecurityFindings(ctx, "", "", "", "", 10); err == nil {
		t.Fatal("expected closed error on ListSecurityFindings")
	}
	if err := st.DeleteSecurityFindingsByBaseline(ctx, "f"); err == nil {
		t.Fatal("expected closed error on DeleteSecurityFindingsByBaseline")
	}
	if _, err := st.CommitSecurityBlocklistTx(ctx, sampleSecurityBlocklist("b", "p", "n", "198.51.100.1"), nil); err == nil {
		t.Fatal("expected closed error on CommitSecurityBlocklistTx")
	}
	if _, err := st.CommitSecurityBlocklistDeleteTx(ctx, "b", nil); err == nil {
		t.Fatal("expected closed error on CommitSecurityBlocklistDeleteTx")
	}
	if _, err := st.ListSecurityBlocklistEntries(ctx, "", "", "", 10); err == nil {
		t.Fatal("expected closed error on ListSecurityBlocklistEntries")
	}
	if _, err := st.CommitSecurityScoreTx(ctx, sampleSecurityScore("s", "p", "n", 90, "A"), nil); err == nil {
		t.Fatal("expected closed error on CommitSecurityScoreTx")
	}
	if _, err := st.GetSecurityAuditScoreByScope(ctx, "p", "n"); err == nil {
		t.Fatal("expected closed error on GetSecurityAuditScoreByScope")
	}
	if _, err := st.ListSecurityAuditScores(ctx, "", "", 10); err == nil {
		t.Fatal("expected closed error on ListSecurityAuditScores")
	}
}
