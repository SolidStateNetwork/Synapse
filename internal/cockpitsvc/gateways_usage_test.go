package cockpitsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGatewaysVaultCRUDProbeAndZeroLeaks(t *testing.T) {
	ctx := context.Background()
	const synthKey = "sk-test-vault-synthetic-001"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+synthKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "gpt-4o-mini"}}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	svc, _, _, _, _, _, ob, _ := newTestService(t, nil)
	allow := true
	gw, err := svc.CreateGateway(ctx, "admin", GatewayInput{
		ID: "gw-1", Kind: GatewayKindLiteLLM, DisplayName: "Primary LiteLLM",
		BaseURL: srv.URL, APIKey: synthKey, AllowLoopbackHTTP: &allow,
	})
	if err != nil || !gw.HasAPIKey || gw.ID != "gw-1" {
		t.Fatalf("CreateGateway: %+v err=%v", gw, err)
	}
	// Public view must never leak BaseURL or APIKey.
	rawView, _ := json.Marshal(gw)
	if strings.Contains(string(rawView), srv.URL) || strings.Contains(string(rawView), synthKey) {
		t.Fatalf("GatewayView leaked secret or URL: %s", rawView)
	}
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{
		ID: "gw-1", Kind: GatewayKindLiteLLM, DisplayName: "Dup", BaseURL: srv.URL, AllowLoopbackHTTP: &allow,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict duplicate gw, got %v", err)
	}
	// Clean-room violation on display_name.
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{
		Kind: GatewayKindBifrost, DisplayName: "Bad 192.0.2.10", BaseURL: "https://gw.example.invalid",
	}); !errors.Is(err, ErrCleanRoomViolation) {
		t.Fatalf("expected ErrCleanRoomViolation, got %v", err)
	}

	// Blank-preserving PATCH keeps BaseURL and APIKey intact.
	patched, err := svc.PatchGateway(ctx, "admin", "gw-1", GatewayInput{DisplayName: "Renamed LiteLLM"})
	if err != nil || patched.DisplayName != "Renamed LiteLLM" || !patched.HasAPIKey {
		t.Fatalf("PatchGateway: %+v err=%v", patched, err)
	}

	// Probe succeeds using preserved Vault credentials and persists clean check row.
	outcome, err := svc.ProbeRegisteredGateway(ctx, "admin", "gw-1")
	if err != nil || !outcome.Result.OK || !outcome.Check.Reachable || outcome.Check.ModelCount != 1 {
		t.Fatalf("ProbeRegisteredGateway: %+v err=%v", outcome, err)
	}
	if list, err := svc.ListGateways(ctx); err != nil || len(list) != 1 || list[0].LastCheck == nil {
		t.Fatalf("ListGateways: %+v err=%v", list, err)
	}
	if checks, err := svc.ListGatewayChecks(ctx, "gw-1", 10); err != nil || len(checks) != 1 {
		t.Fatalf("ListGatewayChecks: %+v err=%v", checks, err)
	}
	disabled := false
	if _, err := svc.PatchGateway(ctx, "admin", "gw-1", GatewayInput{Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProbeRegisteredGateway(ctx, "admin", "gw-1"); !errors.Is(err, ErrGatewayDisabled) {
		t.Fatalf("expected ErrGatewayDisabled on disabled gateway, got %v", err)
	}
	if err := svc.DeleteGateway(ctx, "admin", "gw-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProbeRegisteredGateway(ctx, "admin", "gw-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	if len(ob.topics) == 0 {
		t.Fatal("expected cockpit.gateway.checked outbox topic")
	}

	// Vault unavailable returns ErrVaultUnavailable.
	noVault, _, _, _, _, _, _, _ := newTestService(t, func(c *Config) { c.Secrets = nil })
	if _, err := noVault.CreateGateway(ctx, "admin", GatewayInput{Kind: GatewayKindLiteLLM, DisplayName: "X", BaseURL: "https://gw.example.invalid"}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable, got %v", err)
	}
	if gws, err := noVault.ListGateways(ctx); err != nil || len(gws) != 0 {
		t.Fatalf("ListGateways without vault: %+v err=%v", gws, err)
	}
}

func TestChartsQueryAndUsageExportService(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _, _, _, ob, _ := newTestService(t, nil)

	stmts := []string{
		`INSERT INTO health_host_metrics (node_id,ts,online,cpu_percent,ram_percent,disk_percent,containers_total,containers_healthy) VALUES ('node-1','2026-12-27T09:50:00Z',1,25.0,60.0,45.0,4,3)`,
		`INSERT INTO health_monitors (id,tenant_id,name,kind,target,created_at,updated_at) VALUES ('mon-1','tenant-a','M1','http','https://m1.example.invalid','2026-12-27T00:00:00Z','2026-12-27T00:00:00Z')`,
		`INSERT INTO health_probe_samples (monitor_id,ts,state,latency_ms) VALUES ('mon-1','2026-12-27T09:55:00Z','up',18)`,
		`INSERT INTO ai_provider_usage (scope,provider_id,provider_kind,model,total_tokens,estimated_cost_usd,recorded_at) VALUES ('chat','p1','openai_compat','gpt-x',400,0.05,'2026-12-27T09:52:00Z')`,
		`INSERT INTO archive_rollups (id,tenant_id,project_id,node_id,metric_kind,window_kind,bucket_start,bucket_end,sample_count,min_value,max_value,avg_value,p95_value,rollup_sha256,created_at) VALUES ('r1','tenant-a','p','n','cpu_pct','hourly','2026-12-27T09:00:00Z','2026-12-27T10:00:00Z',1,10,10,10,10,'` + strings.Repeat("f", 64) + `','2026-12-27T10:00:00Z')`,
	}
	for _, q := range stmts {
		if _, err := st.WriterDB().ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		metric string
		want   float64
	}{
		{MetricCPUPercent, 25},
		{MetricMemPercent, 60},
		{MetricDiskPercent, 45},
		{MetricContainersHealthyRatio, 0.75},
		{MetricProbeLatencyMS, 18},
		{MetricAICostUSD, 0.05},
	} {
		series, err := svc.QueryChartSeries(ctx, tc.metric, Window1h, "node-1", "tenant-a")
		if err != nil || series.Summary.Count != 1 || *series.Summary.Latest != tc.want {
			t.Fatalf("metric %s: got err=%v summary=%+v want=%v", tc.metric, err, series.Summary, tc.want)
		}
	}
	if _, err := svc.QueryChartSeries(ctx, "bad", Window1h, "", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput bad metric, got %v", err)
	}

	start := svc.now().Add(-24 * time.Hour)
	end := svc.now().Add(time.Hour)
	dl, err := svc.DownloadUsageExport(ctx, UsageExportRequest{TenantID: "tenant-a", PeriodStart: start, PeriodEnd: end, Format: FormatJSON})
	if err != nil || dl.TotalAIUnits != 400 || dl.ArchiveRollups != 1 || dl.ProbeSamples != 1 {
		t.Fatalf("DownloadUsageExport: %+v err=%v", dl, err)
	}
	// Download must not persist metadata rows.
	if rows, _ := svc.ListUsageExports(ctx, "tenant-a", 10); len(rows) != 0 {
		t.Fatalf("expected read-only download not to persist, got %d", len(rows))
	}
	gen, err := svc.GenerateUsageExport(ctx, "admin", UsageExportRequest{TenantID: "tenant-a", PeriodStart: start, PeriodEnd: end, Format: FormatJSON})
	if err != nil || gen.Result.ContentHash != dl.ContentHash || gen.Export.ContentHash != dl.ContentHash {
		t.Fatalf("GenerateUsageExport hash parity failed: %+v err=%v", gen, err)
	}
	if rows, err := svc.ListUsageExports(ctx, "tenant-a", 10); err != nil || len(rows) != 1 {
		t.Fatalf("ListUsageExports: len=%d err=%v", len(rows), err)
	}
	if len(ob.topics) == 0 || ob.topics[0] != "cockpit.usage.exported" {
		t.Fatalf("expected cockpit.usage.exported outbox event, got %v", ob.topics)
	}
	// Invalid usage export requests.
	if _, err := svc.DownloadUsageExport(ctx, UsageExportRequest{TenantID: "BAD ID", PeriodStart: start, PeriodEnd: end}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput bad tenant_id")
	}
	if _, err := svc.DownloadUsageExport(ctx, UsageExportRequest{TenantID: "default", PeriodStart: end, PeriodEnd: start}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput reversed period")
	}
	if _, err := svc.DownloadUsageExport(ctx, UsageExportRequest{TenantID: "default", PeriodStart: start, PeriodEnd: start.Add(MaxExportWindow + time.Hour)}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput oversized window")
	}
	if _, err := svc.QueryChartSeries(ctx, MetricCPUPercent, "bad", "", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput bad window")
	}
	if _, err := svc.QueryChartSeries(ctx, MetricCPUPercent, Window1h, "BAD ID", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput bad node_id")
	}
	if _, err := svc.QueryChartSeries(ctx, MetricProbeLatencyMS, Window1h, "", "BAD ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected ErrInvalidInput bad tenant_id")
	}
}

func TestGatewayPatchImmutabilityAndErrorBranches(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, _, _, _, _ := newTestService(t, nil)
	disabled := false
	enabled := true
	gw, err := svc.CreateGateway(ctx, "admin", GatewayInput{
		ID: "gw-p", Kind: GatewayKindBifrost, DisplayName: "Bifrost",
		BaseURL: "https://bifrost.example.invalid", Enabled: &enabled,
	})
	if err != nil || gw.Kind != GatewayKindBifrost {
		t.Fatalf("CreateGateway: %+v err=%v", gw, err)
	}
	badPatches := []GatewayInput{
		{ID: "other"},
		{Kind: GatewayKindLiteLLM},
		{DisplayName: "   "},
		{BaseURL: "   "},
		{APIKey: "   "},
		{BaseURL: "ftp://bad"},
		{APIKey: "bad\nkey"},
		{DisplayName: "192.0.2.1"},
	}
	for i, bp := range badPatches {
		if _, err := svc.PatchGateway(ctx, "admin", "gw-p", bp); err == nil {
			t.Errorf("bad patch %d (%+v): expected error", i, bp)
		}
	}
	if _, err := svc.PatchGateway(ctx, "admin", "gw-p", GatewayInput{
		BaseURL: "https://bifrost2.example.invalid", APIKey: "sk-test-new-key-0001", Enabled: &disabled,
	}); err != nil {
		t.Fatalf("valid patch: %v", err)
	}
	if _, err := svc.PatchGateway(ctx, "admin", "missing", GatewayInput{DisplayName: "X"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound patch, got %v", err)
	}
	if _, err := svc.PatchGateway(ctx, "admin", "BAD ID", GatewayInput{DisplayName: "X"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput patch id, got %v", err)
	}
	if err := svc.DeleteGateway(ctx, "admin", "BAD ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput delete id, got %v", err)
	}
	if err := svc.DeleteGateway(ctx, "admin", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound delete missing, got %v", err)
	}
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{Kind: "other", DisplayName: "X", BaseURL: "https://gw.example.invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected invalid kind")
	}
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{Kind: GatewayKindLiteLLM, DisplayName: "", BaseURL: "https://gw.example.invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected empty display_name error")
	}
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{ID: "BAD ID", Kind: GatewayKindLiteLLM, DisplayName: "X", BaseURL: "https://gw.example.invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected invalid id error")
	}
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{Kind: GatewayKindLiteLLM, DisplayName: "X", BaseURL: "https://gw.example.invalid", APIKey: "bad\rkey"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected invalid api key error")
	}
	// Downgrading allow_loopback_http on a loopback http:// gateway must fail.
	allow := true
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{
		ID: "gw-lb", Kind: GatewayKindLiteLLM, DisplayName: "LB",
		BaseURL: "http://127.0.0.1:4000", AllowLoopbackHTTP: &allow,
	}); err != nil {
		t.Fatalf("create gw-lb: %v", err)
	}
	if _, err := svc.PatchGateway(ctx, "admin", "gw-lb", GatewayInput{AllowLoopbackHTTP: &disabled}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on loopback downgrade, got %v", err)
	}
	noLB, _, _, _, _, _, _, _ := newTestService(t, func(c *Config) { c.AllowLoopbackHTTP = false })
	if _, err := noLB.CreateGateway(ctx, "admin", GatewayInput{Kind: GatewayKindLiteLLM, DisplayName: "X", BaseURL: "http://127.0.0.1:4000", AllowLoopbackHTTP: &allow}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected loopback HTTP opt-in disabled error")
	}
	if _, err := noLB.CreateGateway(ctx, "admin", GatewayInput{ID: "gw-nolb", Kind: GatewayKindLiteLLM, DisplayName: "NoLB", BaseURL: "https://gw.example.invalid"}); err != nil {
		t.Fatal(err)
	}
	if _, err := noLB.PatchGateway(ctx, "admin", "gw-nolb", GatewayInput{AllowLoopbackHTTP: &allow}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("expected loopback HTTP opt-in disabled error on patch")
	}
	if st, err := svc.Status(ctx); err != nil || st.GatewaysCount != 2 {
		t.Fatalf("expected GatewaysCount=2, got %+v err=%v", st, err)
	}
	// Trigger ErrCapExceeded at MaxGateways=50.
	for i := 2; i < MaxGateways; i++ {
		if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{
			Kind: GatewayKindLiteLLM, DisplayName: "GW", BaseURL: "https://gw.example.invalid",
		}); err != nil {
			t.Fatalf("fill gw %d: %v", i, err)
		}
	}
	if _, err := svc.CreateGateway(ctx, "admin", GatewayInput{
		Kind: GatewayKindLiteLLM, DisplayName: "Overflow", BaseURL: "https://gw.example.invalid",
	}); !errors.Is(err, ErrCapExceeded) {
		t.Fatalf("expected ErrCapExceeded, got %v", err)
	}
}
