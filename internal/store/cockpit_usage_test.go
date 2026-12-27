package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCockpitServiceUnitsAndUpgradePlansCRUDAndCaps(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sha := strings.Repeat("b", 64)
	tx, err := st.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{
		ID: "unit-1", ProjectID: "proj-a", NodeID: "node-1", UnitName: "nginx.service",
		DisplayName: "Nginx", AutonomyTier: "TIER_2_WORKSPACE_JAIL", LastStatus: "registered",
		UpdatedAt: "2026-12-27T01:00:00Z",
	})
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert unit: %v", err)
	}
	// Duplicate (node_id, unit_name) yields ErrConflict.
	if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{
		ID: "unit-dup", ProjectID: "proj-a", NodeID: "node-1", UnitName: "nginx.service",
		AutonomyTier: "TIER_2_WORKSPACE_JAIL", LastStatus: "registered",
	}); !errors.Is(err, ErrConflict) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if err := st.UpdateCockpitServiceUnitStatusTx(ctx, tx, u.ID, "reload", "reloaded", "chk-1", sha, "2026-12-27T02:00:00Z"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetCockpitServiceUnit(ctx, "unit-1")
	if err != nil || got.LastStatus != "reloaded" || got.LastCheckpointID != "chk-1" {
		t.Fatalf("GetCockpitServiceUnit: %+v err=%v", got, err)
	}
	list, err := st.ListCockpitServiceUnits(ctx, "proj-a", "node-1", 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListCockpitServiceUnits: len=%d err=%v", len(list), err)
	}
	if _, err := st.GetCockpitServiceUnit(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Fill service units to 200 cap and verify 201st returns ErrCockpitCapExceeded.
	tx, err = st.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < MaxCockpitServiceUnits; i++ {
		if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{
			ID: fmt.Sprintf("u-%03d", i), ProjectID: "proj-a", NodeID: "node-cap",
			UnitName: fmt.Sprintf("svc-%03d.service", i), AutonomyTier: "TIER_2_WORKSPACE_JAIL", LastStatus: "registered",
		}); err != nil {
			_ = tx.Rollback()
			t.Fatalf("fill unit %d: %v", i, err)
		}
	}
	if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{
		ID: "u-overflow", ProjectID: "proj-a", NodeID: "node-cap",
		UnitName: "overflow.service", AutonomyTier: "TIER_2_WORKSPACE_JAIL", LastStatus: "registered",
	}); !errors.Is(err, ErrCockpitCapExceeded) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrCockpitCapExceeded, got %v", err)
	}
	if err := st.DeleteCockpitServiceUnitTx(ctx, tx, "u-001"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := st.DeleteCockpitServiceUnitTx(ctx, tx, "nonexistent"); !errors.Is(err, ErrNotFound) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrNotFound delete, got %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Upgrade plans CRUD, applied delete conflict, and FIFO 200 pruning.
	tx, err = st.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{
		ID: "plan-applied", ProjectID: "proj-a", NodeID: "node-1", Mode: "security_only",
		RebootPolicy: "never", PackagesJSON: `["curl"]`, PackageCount: 1,
		AutonomyTier: "TIER_3_SUPERVISED", PlanSHA256: sha, Status: "planned", Actor: "admin",
		CreatedAt: "2026-12-27T01:00:00Z",
	}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{ID: "u-chk-ctrl", ProjectID: "p", NodeID: "n", UnitName: "x.service", LastCheckpointID: "bad\nchk"}); err == nil {
		_ = tx.Rollback()
		t.Fatal("expected control char rejection on last_checkpoint_id")
	}
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{
		ID: "plan-applied", ProjectID: "proj-a", NodeID: "node-1", Mode: "security_only",
		RebootPolicy: "never", PackagesJSON: `["curl"]`, PackageCount: 1,
		AutonomyTier: "TIER_3_SUPERVISED", PlanSHA256: sha, Status: "planned", Actor: "admin",
		CreatedAt: "2026-12-27T01:00:00Z",
	}); !errors.Is(err, ErrConflict) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrConflict duplicate plan, got %v", err)
	}
	if err := st.UpdateCockpitUpgradePlanStatusTx(ctx, tx, "plan-applied", "applied", "apr-1", "chk-2", "2026-12-27T01:05:00Z"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := st.DeleteCockpitUpgradePlanTx(ctx, tx, "plan-applied"); !errors.Is(err, ErrConflict) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrConflict deleting applied plan, got %v", err)
	}
	for i := 0; i < MaxCockpitUpgradePlans; i++ {
		if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{
			ID: fmt.Sprintf("plan-%03d", i), ProjectID: "proj-a", NodeID: "node-1", Mode: "security_only",
			RebootPolicy: "never", PackagesJSON: `[]`, PackageCount: 0,
			AutonomyTier: "TIER_3_SUPERVISED", PlanSHA256: sha, Status: "planned", Actor: "admin",
			CreatedAt: time.Date(2026, 12, 27, 2, 0, i, 0, time.UTC).Format(time.RFC3339),
		}); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert plan %d: %v", i, err)
		}
	}
	// 201st planned row when all 200 are active planned fails closed with ErrCockpitCapExceeded.
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{
		ID: "plan-overflow", ProjectID: "proj-a", NodeID: "node-1", Mode: "security_only",
		RebootPolicy: "never", PackagesJSON: `[]`, PackageCount: 0,
		AutonomyTier: "TIER_3_SUPERVISED", PlanSHA256: sha, Status: "planned", Actor: "admin",
		CreatedAt: time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}); !errors.Is(err, ErrCockpitCapExceeded) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrCockpitCapExceeded protecting active planned rows, got %v", err)
	}
	// CAS rejects overwriting an already-applied row (before pruning).
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM cockpit_upgrade_plans`).Scan(&cnt); err != nil || cnt != MaxCockpitUpgradePlans {
		t.Fatalf("expected %d plans after FIFO prune, got %d err=%v", MaxCockpitUpgradePlans, cnt, err)
	}
	if _, err := st.GetCockpitUpgradePlan(ctx, "plan-applied"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest applied plan pruned first, got %v", err)
	}
	plans, err := st.ListCockpitUpgradePlans(ctx, "proj-a", 10)
	if err != nil || len(plans) != 10 {
		t.Fatalf("ListCockpitUpgradePlans: len=%d err=%v", len(plans), err)
	}
	// Test CAS conflict on applied plan.
	tx, _ = st.WriterDB().BeginTx(ctx, nil)
	if err := st.UpdateCockpitUpgradePlanStatusTx(ctx, tx, plans[0].ID, "applied", "apr-cas", "chk-cas", "2026-12-27T04:00:00Z"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := st.UpdateCockpitUpgradePlanStatusTx(ctx, tx, plans[0].ID, "failed", "apr-cas2", "chk-cas2", ""); !errors.Is(err, ErrConflict) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrConflict overwriting applied plan, got %v", err)
	}
	if err := st.DeleteCockpitUpgradePlanTx(ctx, tx, plans[1].ID); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	_ = tx.Commit()
}

func TestCockpitGatewayChecksExportsFIFOAndTelemetryQueries(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sha := strings.Repeat("c", 64)
	tx, err := st.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxCockpitGatewayChecks+5; i++ {
		if _, err := st.InsertCockpitGatewayCheckTx(ctx, tx, CockpitGatewayCheck{
			ID: fmt.Sprintf("gwc-%03d", i), GatewayID: "gw-1", GatewayKind: "litellm",
			DisplayName: "GW", Reachable: true, HealthStatus: 200, ModelsStatus: 200,
			LatencyMS: int64(i), ModelCount: 2, CheckedAt: time.Date(2026, 12, 27, 1, 0, i%60, i, time.UTC).Format(time.RFC3339Nano),
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	for i := 0; i < MaxERPUsageExports+3; i++ {
		if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{
			ID: fmt.Sprintf("exp-%03d", i), TenantID: "tenant-a",
			PeriodStart: "2026-12-01T00:00:00Z", PeriodEnd: "2026-12-27T00:00:00Z",
			Format: "json", TotalAIUnits: int64(i), TotalCostMicroUSD: int64(i * 10),
			ContentHash: sha, Actor: "admin", CreatedAt: time.Date(2026, 12, 27, 2, 0, i%60, i, time.UTC).Format(time.RFC3339Nano),
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	gws, err := st.ListCockpitGatewayChecks(ctx, "gw-1", 5)
	if err != nil || len(gws) != 5 {
		t.Fatalf("ListCockpitGatewayChecks: len=%d err=%v", len(gws), err)
	}
	exps, err := st.ListERPUsageExports(ctx, "tenant-a", 5)
	if err != nil || len(exps) != 5 {
		t.Fatalf("ListERPUsageExports: len=%d err=%v", len(exps), err)
	}
	var gc, ec int
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM cockpit_gateway_checks`).Scan(&gc)
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM erp_usage_exports`).Scan(&ec)
	if gc != MaxCockpitGatewayChecks || ec != MaxERPUsageExports {
		t.Fatalf("FIFO caps violated: gw=%d exp=%d", gc, ec)
	}

	// Seed telemetry across two tenants to verify per-table tenant_id scoping (ADR-041 §2).
	seedTelemetry(t, ctx, st.WriterDB())
	start := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	tel, err := st.QueryCockpitUsageTelemetry(ctx, "tenant-a", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(tel.AIRows) != 1 || tel.HostMetricSamples != 1 || tel.ProbeSamples != 1 || tel.ArchiveRollups != 1 {
		t.Fatalf("unexpected scoped telemetry for tenant-a: %+v", tel)
	}
	hosts, err := st.QueryCockpitHostMetrics(ctx, "node-1", start, end)
	if err != nil || len(hosts) != 1 || hosts[0].RAMPercent != 55.5 {
		t.Fatalf("QueryCockpitHostMetrics: %+v err=%v", hosts, err)
	}
	// Control-char rejections on writers.
	tx, _ = st.WriterDB().BeginTx(ctx, nil)
	if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{ID: "bad\nid"}); err == nil {
		t.Fatal("expected control char rejection on unit")
	}
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{ID: "ok", Actor: "bad\x00"}); err == nil {
		t.Fatal("expected control char rejection on plan")
	}
	if _, err := st.InsertCockpitGatewayCheckTx(ctx, tx, CockpitGatewayCheck{ID: "ok", DisplayName: "bad\n"}); err == nil {
		t.Fatal("expected control char rejection on gw check")
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "ok", Actor: "bad\r"}); err == nil {
		t.Fatal("expected control char rejection on export")
	}
	// Additional branch coverage: empty filters, not-found updates/deletes, invalid timestamps, out-of-window rows.
	if _, err := st.ListCockpitServiceUnits(ctx, "", "", 999); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListCockpitUpgradePlans(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListCockpitGatewayChecks(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListERPUsageExports(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.QueryCockpitHostMetrics(ctx, "", start.Add(-48*time.Hour), start.Add(-24*time.Hour)); err != nil || len(rows) != 0 {
		t.Fatalf("expected empty out-of-window host rows, got %d %v", len(rows), err)
	}
	if rows, err := st.QueryCockpitProbeLatencies(ctx, "", start, end); err != nil || len(rows) != 2 {
		t.Fatalf("expected 2 unfiltered probe rows, got %d %v", len(rows), err)
	}
	if _, ok := parseAnyUTCTime("not-a-timestamp"); ok {
		t.Fatal("expected parseAnyUTCTime to reject invalid timestamp")
	}
	if err := st.UpdateCockpitServiceUnitStatusTx(ctx, tx, "missing", "reload", "reloaded", "chk", strings.Repeat("a", 64), "2026-12-27T01:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound update unit, got %v", err)
	}
	if err := st.UpdateCockpitServiceUnitStatusTx(ctx, tx, "missing", "reload", "reloaded", "chk", strings.Repeat("a", 64), "bad-ts"); err == nil {
		t.Fatal("expected invalid timestamp error on unit update")
	}
	if err := st.UpdateCockpitUpgradePlanStatusTx(ctx, tx, "missing", "applied", "apr", "chk", "2026-12-27T01:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound update plan, got %v", err)
	}
	if err := st.UpdateCockpitUpgradePlanStatusTx(ctx, tx, "missing", "applied", "apr", "chk", "bad-ts"); err == nil {
		t.Fatal("expected invalid timestamp error on plan update")
	}
	if err := st.DeleteCockpitUpgradePlanTx(ctx, tx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound delete plan, got %v", err)
	}
	if _, err := st.GetCockpitUpgradePlan(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound get plan, got %v", err)
	}
	if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{ID: "u-bad-ts", UpdatedAt: "bad"}); err == nil {
		t.Fatal("expected bad timestamp error")
	}
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{ID: "p-bad-ts", CreatedAt: "bad"}); err == nil {
		t.Fatal("expected bad created_at error")
	}
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{ID: "p-bad-ats", AppliedAt: "bad"}); err == nil {
		t.Fatal("expected bad applied_at error")
	}
	if _, err := st.InsertCockpitGatewayCheckTx(ctx, tx, CockpitGatewayCheck{ID: "g-bad-ts", CheckedAt: "bad"}); err == nil {
		t.Fatal("expected bad checked_at error")
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "e-bad-ps", PeriodStart: "bad"}); err == nil {
		t.Fatal("expected bad period_start error")
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "e-bad-pe", PeriodStart: "2026-12-01T00:00:00Z", PeriodEnd: "bad"}); err == nil {
		t.Fatal("expected bad period_end error")
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "e-bad-ca", PeriodStart: "2026-12-01T00:00:00Z", PeriodEnd: "2026-12-02T00:00:00Z", CreatedAt: "bad"}); err == nil {
		t.Fatal("expected bad created_at error")
	}
	// Trigger CHECK failure branches on insert.
	if _, err := st.InsertCockpitServiceUnitTx(ctx, tx, CockpitServiceUnit{ID: "u-chk", ProjectID: "p", NodeID: "n", UnitName: "x.service", AutonomyTier: "BAD"}); err == nil {
		t.Fatal("expected CHECK failure on unit insert")
	}
	if _, err := st.InsertCockpitUpgradePlanTx(ctx, tx, CockpitUpgradePlan{ID: "p-chk", ProjectID: "p", NodeID: "n", Mode: "BAD"}); err == nil {
		t.Fatal("expected CHECK failure on plan insert")
	}
	if _, err := st.InsertCockpitGatewayCheckTx(ctx, tx, CockpitGatewayCheck{ID: "g-chk", GatewayID: "gw", GatewayKind: "BAD"}); err == nil {
		t.Fatal("expected CHECK failure on gw insert")
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "e-chk", TenantID: "t", PeriodStart: "2026-12-01T00:00:00Z", PeriodEnd: "2026-12-02T00:00:00Z", Format: "BAD"}); err == nil {
		t.Fatal("expected CHECK failure on export insert")
	}
	_ = tx.Rollback()
	if clampCockpitLimit(10) != 10 || clampCockpitLimit(-1) != 50 || clampCockpitLimit(250) != 50 {
		t.Fatal("unexpected clampCockpitLimit")
	}
	// Verify empty tenantID defaults to "default" in QueryCockpitUsageTelemetry, and offset timestamps sort/filter accurately.
	_, _ = st.WriterDB().ExecContext(ctx, `INSERT INTO health_host_metrics (node_id,ts,online,cpu_percent,ram_percent,disk_percent) VALUES ('node-tz','2026-12-27T02:00:00+02:00',1,10,20,30)`)
	if telDef, err := st.QueryCockpitUsageTelemetry(ctx, "", start, end); err != nil || telDef.HostMetricSamples != 2 {
		t.Fatalf("expected default tenant telemetry with 2 host rows (incl +02:00), got %+v err=%v", telDef, err)
	}
	// Duplicate gateway check and export IDs map to ErrConflict.
	tx, _ = st.WriterDB().BeginTx(ctx, nil)
	if _, err := st.InsertCockpitGatewayCheckTx(ctx, tx, CockpitGatewayCheck{ID: "gw-dup", GatewayID: "gw", GatewayKind: "litellm", CheckedAt: "2026-12-27T00:00:00Z"}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if _, err := st.InsertCockpitGatewayCheckTx(ctx, tx, CockpitGatewayCheck{ID: "gw-dup", GatewayID: "gw", GatewayKind: "litellm", CheckedAt: "2026-12-27T00:00:00Z"}); !errors.Is(err, ErrConflict) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrConflict duplicate gw check, got %v", err)
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "exp-dup", TenantID: "t", PeriodStart: "2026-12-01T00:00:00Z", PeriodEnd: "2026-12-02T00:00:00Z", Format: "json", ContentHash: strings.Repeat("a", 64), CreatedAt: "2026-12-27T00:00:00Z"}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if _, err := st.InsertERPUsageExportTx(ctx, tx, ERPUsageExport{ID: "exp-dup", TenantID: "t", PeriodStart: "2026-12-01T00:00:00Z", PeriodEnd: "2026-12-02T00:00:00Z", Format: "json", ContentHash: strings.Repeat("a", 64), CreatedAt: "2026-12-27T00:00:00Z"}); !errors.Is(err, ErrConflict) {
		_ = tx.Rollback()
		t.Fatalf("expected ErrConflict duplicate export, got %v", err)
	}
	_ = tx.Rollback()
}

func seedTelemetry(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO health_host_metrics (node_id,ts,online,cpu_percent,ram_percent,disk_percent,containers_total,containers_healthy) VALUES ('node-1','2026-12-27T01:00:00Z',1,33.3,55.5,40.0,4,3)`,
		`INSERT INTO health_monitors (id,tenant_id,name,kind,target,created_at,updated_at) VALUES ('m-a','tenant-a','Mon A','http','https://a.example.invalid','2026-12-27T00:00:00Z','2026-12-27T00:00:00Z')`,
		`INSERT INTO health_monitors (id,tenant_id,name,kind,target,created_at,updated_at) VALUES ('m-b','tenant-b','Mon B','http','https://b.example.invalid','2026-12-27T00:00:00Z','2026-12-27T00:00:00Z')`,
		`INSERT INTO health_probe_samples (monitor_id,ts,state,latency_ms) VALUES ('m-a','2026-12-27T01:00:00Z','up',42)`,
		`INSERT INTO health_probe_samples (monitor_id,ts,state,latency_ms) VALUES ('m-b','2026-12-27T01:00:00Z','up',99)`,
		`INSERT INTO ai_provider_usage (scope,provider_id,provider_kind,model,total_tokens,estimated_cost_usd,recorded_at) VALUES ('chat','p1','openai_compat','gpt-x',250,0.025,'2026-12-27T01:00:00Z')`,
		`INSERT INTO archive_rollups (id,tenant_id,project_id,node_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r-a','tenant-a','p','n','cpu_pct','hourly','2026-12-27T01:00:00Z','2026-12-27T02:00:00Z',1,10,10,10,10,'` + strings.Repeat("d", 64) + `','2026-12-27T02:00:00Z')`,
		`INSERT INTO archive_rollups (id,tenant_id,project_id,node_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r-b','tenant-b','p','n','cpu_pct','hourly','2026-12-27T01:00:00Z','2026-12-27T02:00:00Z',1,10,10,10,10,'` + strings.Repeat("e", 64) + `','2026-12-27T02:00:00Z')`,
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatalf("seed %s: %v", s, err)
		}
	}
}
