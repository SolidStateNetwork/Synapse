package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigration0015EdgeSchemaForbiddenColumnsAndIndexes(t *testing.T) {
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
	if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 15 {
		t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 15", len(applied), LatestSchemaVersion)
	}
	if applied[14].Version != 15 || applied[14].Name != "p7_edge" {
		t.Fatalf("unexpected v15 migration metadata: %+v", applied[14])
	}

	forbidden := map[string]bool{
		"url": true, "base_url": true, "ip": true, "host": true,
		"token": true, "auth_token": true, "password": true, "auth_password": true,
		"user": true, "auth_user": true, "username": true,
		"secret": true, "key": true, "private_key": true,
	}
	for _, tbl := range []string{"edge_adapter_targets", "edge_routes", "edge_dns_records", "edge_certificates"} {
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

	indexes := []string{
		"idx_edge_adapters_kind_id",
		"idx_edge_routes_project_id",
		"idx_edge_dns_project_zone",
		"idx_edge_certs_state_not_after",
		"idx_edge_certs_monitor_id",
	}
	for _, idx := range indexes {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
		}
	}
}

func TestEdgeCheckConstraints(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Adapter target CHECK constraints.
	t.Run("adapter-constraints", func(t *testing.T) {
		badKind := sampleEdgeAdapter("bad-kind", "nginx")
		if err := st.CreateEdgeAdapterTarget(ctx, badKind); err == nil {
			t.Fatal("expected CHECK error on bad kind")
		}
		badAuth := sampleEdgeAdapter("bad-auth", "traefik")
		badAuth.AuthScheme = "oauth"
		if err := st.CreateEdgeAdapterTarget(ctx, badAuth); err == nil {
			t.Fatal("expected CHECK error on bad auth_scheme")
		}
		badErr := sampleEdgeAdapter("bad-err", "traefik")
		badErr.LastErrorClass = "unclassified"
		if err := st.CreateEdgeAdapterTarget(ctx, badErr); err == nil {
			t.Fatal("expected CHECK error on bad last_error_class")
		}
		badSummary := sampleEdgeAdapter("bad-sum", "traefik")
		badSummary.LastSummaryJSON = strings.Repeat("x", 4097)
		if err := st.CreateEdgeAdapterTarget(ctx, badSummary); err == nil {
			t.Fatal("expected CHECK error on oversized last_summary_json")
		}
	})

	// Route CHECK constraints (including protected ports 22, 51820, 8443).
	t.Run("route-constraints", func(t *testing.T) {
		for _, port := range []int{0, 22, 51820, 8443, 65536} {
			rt := sampleEdgeRoute("bad-port", "proj-1", "p.example.test", "/")
			rt.UpstreamPort = port
			if _, err := st.CommitEdgeRouteTx(ctx, rt, nil); err == nil {
				t.Fatalf("expected CHECK error on upstream_port=%d", port)
			}
		}
		badSHA := sampleEdgeRoute("bad-sha", "proj-1", "sha.example.test", "/")
		badSHA.PlanSHA256 = strings.Repeat("A", 64)
		if _, err := st.CommitEdgeRouteTx(ctx, badSHA, nil); err == nil {
			t.Fatal("expected CHECK error on uppercase plan_sha256")
		}
		shortSHA := sampleEdgeRoute("short-sha", "proj-1", "sha2.example.test", "/")
		shortSHA.PlanSHA256 = "abcd"
		if _, err := st.CommitEdgeRouteTx(ctx, shortSHA, nil); err == nil {
			t.Fatal("expected CHECK error on short plan_sha256")
		}
		badTLS := sampleEdgeRoute("bad-tls", "proj-1", "tls.example.test", "/")
		badTLS.TLSMode = "none"
		if _, err := st.CommitEdgeRouteTx(ctx, badTLS, nil); err == nil {
			t.Fatal("expected CHECK error on bad tls_mode")
		}
		badTier := sampleEdgeRoute("bad-tier", "proj-1", "tier.example.test", "/")
		badTier.AutonomyTier = "TIER_0"
		if _, err := st.CommitEdgeRouteTx(ctx, badTier, nil); err == nil {
			t.Fatal("expected CHECK error on bad autonomy_tier")
		}
		badStatus := sampleEdgeRoute("bad-status", "proj-1", "st.example.test", "/")
		badStatus.CurrentStatus = "pending"
		if _, err := st.CommitEdgeRouteTx(ctx, badStatus, nil); err == nil {
			t.Fatal("expected CHECK error on bad current_status")
		}
		badSrc := sampleEdgeRoute("bad-src", "proj-1", "src.example.test", "/")
		badSrc.Source = "manual"
		if _, err := st.CommitEdgeRouteTx(ctx, badSrc, nil); err == nil {
			t.Fatal("expected CHECK error on bad source")
		}
	})

	// DNS CHECK constraints.
	t.Run("dns-constraints", func(t *testing.T) {
		badTXT := sampleEdgeDNS("bad-txt", "proj-1", "example.test", "txt", "TXT", "v=test")
		badTXT.Proxied = true
		if _, err := st.CommitEdgeDNSRecordTx(ctx, badTXT, nil); err == nil {
			t.Fatal("expected CHECK error on TXT with proxied=1")
		}
		badType := sampleEdgeDNS("bad-type", "proj-1", "example.test", "mx", "MX", "mail.example.test")
		if _, err := st.CommitEdgeDNSRecordTx(ctx, badType, nil); err == nil {
			t.Fatal("expected CHECK error on bad record_type")
		}
		badTTL := sampleEdgeDNS("bad-ttl", "proj-1", "example.test", "ttl", "A", "192.0.2.1")
		badTTL.TTLSeconds = 30
		if _, err := st.CommitEdgeDNSRecordTx(ctx, badTTL, nil); err == nil {
			t.Fatal("expected CHECK error on ttl_seconds < 60")
		}
		badTTLHigh := sampleEdgeDNS("bad-ttl-hi", "proj-1", "example.test", "ttl2", "A", "192.0.2.1")
		badTTLHigh.TTLSeconds = 86401
		if _, err := st.CommitEdgeDNSRecordTx(ctx, badTTLHigh, nil); err == nil {
			t.Fatal("expected CHECK error on ttl_seconds > 86400")
		}
		badSHA := sampleEdgeDNS("bad-sha", "proj-1", "example.test", "s", "A", "192.0.2.1")
		badSHA.PlanSHA256 = strings.Repeat("Z", 64)
		if _, err := st.CommitEdgeDNSRecordTx(ctx, badSHA, nil); err == nil {
			t.Fatal("expected CHECK error on bad DNS plan_sha256")
		}
		badTier := sampleEdgeDNS("bad-tier", "proj-1", "example.test", "t", "A", "192.0.2.1")
		badTier.AutonomyTier = "INVALID"
		if _, err := st.CommitEdgeDNSRecordTx(ctx, badTier, nil); err == nil {
			t.Fatal("expected CHECK error on bad DNS autonomy_tier")
		}
	})

	// Certificate CHECK constraints.
	t.Run("certificate-constraints", func(t *testing.T) {
		badState := sampleEdgeCert("bad-state", "proj-1", "c.example.test", "")
		badState.State = "unknown"
		if _, err := st.UpsertEdgeCertificate(ctx, badState); err == nil {
			t.Fatal("expected CHECK error on bad certificate state")
		}
		badSource := sampleEdgeCert("bad-source", "proj-1", "c.example.test", "")
		badSource.Source = "cron"
		if _, err := st.UpsertEdgeCertificate(ctx, badSource); err == nil {
			t.Fatal("expected CHECK error on bad certificate source")
		}
		badExpiry := sampleEdgeCert("bad-exp", "proj-1", "c.example.test", "")
		badExpiry.NotAfter = "2027"
		if _, err := st.UpsertEdgeCertificate(ctx, badExpiry); err == nil {
			t.Fatal("expected CHECK error on short not_after")
		}
	})
}

func TestEdgeStoreMethodsFailCleanlyOnClosedDatabase(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	if err := st.CreateEdgeAdapterTarget(ctx, sampleEdgeAdapter("a", "traefik")); err == nil {
		t.Fatal("expected closed error on CreateEdgeAdapterTarget")
	}
	if _, err := st.GetEdgeAdapterTarget(ctx, "a"); err == nil {
		t.Fatal("expected closed error on GetEdgeAdapterTarget")
	}
	if _, err := st.ListEdgeAdapterTargets(ctx, "", 10); err == nil {
		t.Fatal("expected closed error on ListEdgeAdapterTargets")
	}
	if _, err := st.CommitEdgeRouteTx(ctx, sampleEdgeRoute("r", "p", "a.example.test", "/"), nil); err == nil {
		t.Fatal("expected closed error on CommitEdgeRouteTx")
	}
	if _, err := st.DeleteEdgeRouteTx(ctx, "r", nil); err == nil {
		t.Fatal("expected closed error on DeleteEdgeRouteTx")
	}
	if _, err := st.ListEdgeRoutes(ctx, "", 10); err == nil {
		t.Fatal("expected closed error on ListEdgeRoutes")
	}
	if _, err := st.CommitEdgeDNSRecordTx(ctx, sampleEdgeDNS("d", "p", "example.test", "a", "A", "192.0.2.1"), nil); err == nil {
		t.Fatal("expected closed error on CommitEdgeDNSRecordTx")
	}
	if _, err := st.DeleteEdgeDNSRecordTx(ctx, "d", nil); err == nil {
		t.Fatal("expected closed error on DeleteEdgeDNSRecordTx")
	}
	if _, err := st.ListEdgeDNSRecords(ctx, "", "", 10); err == nil {
		t.Fatal("expected closed error on ListEdgeDNSRecords")
	}
	if _, err := st.UpsertEdgeCertificate(ctx, sampleEdgeCert("c", "p", "a.example.test", "")); err == nil {
		t.Fatal("expected closed error on UpsertEdgeCertificate")
	}
	if _, err := st.ListEdgeCertificates(ctx, "", "", 10); err == nil {
		t.Fatal("expected closed error on ListEdgeCertificates")
	}
	if err := st.UpdateEdgeCertificateEvaluationsTx(ctx, nil); err == nil {
		t.Fatal("expected closed error on UpdateEdgeCertificateEvaluationsTx")
	}
	if _, err := st.CommitEdgeCertificateRenewalTx(ctx, sampleEdgeCert("c", "p", "a.example.test", ""), nil); err == nil {
		t.Fatal("expected closed error on CommitEdgeCertificateRenewalTx")
	}
}

func TestMigration0015UpgradeAndNonHexSHA(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DefaultDBFilename)

	all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var upToV14 []Migration
	for _, m := range all {
		if m.Version <= 14 {
			upToV14 = append(upToV14, m)
		}
	}
	raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyMigrations(ctx, raw, upToV14); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO projects (id, name, description, source, created_at, updated_at) VALUES ('p-keep', 'Keep', '', 'native', '2026-12-25T00:00:00Z', '2026-12-25T00:00:00Z')`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("upgrade v14->v15: %v", err)
	}
	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[14].Version != 15 {
		t.Fatalf("expected v15 after upgrade, got len=%d err=%v", len(applied), err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id='p-keep'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("v14 row lost after upgrade: %d %v", cnt, err)
	}

	// Non-hex lowercase 'g' in plan_sha256 rejected by both tables.
	rt := sampleEdgeRoute("bad-g", "p-keep", "g.example.test", "/")
	rt.PlanSHA256 = strings.Repeat("g", 64)
	if _, err := st.CommitEdgeRouteTx(ctx, rt, nil); err == nil {
		t.Fatal("expected CHECK error on route plan_sha256 with 'g'")
	}
	dns := sampleEdgeDNS("bad-g-dns", "p-keep", "example.test", "g", "A", "192.0.2.1")
	dns.PlanSHA256 = strings.Repeat("g", 64)
	if _, err := st.CommitEdgeDNSRecordTx(ctx, dns, nil); err == nil {
		t.Fatal("expected CHECK error on dns plan_sha256 with 'g'")
	}

	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=15`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v15 checksum, got %v", err)
	}
}
