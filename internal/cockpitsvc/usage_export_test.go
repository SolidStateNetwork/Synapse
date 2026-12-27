package cockpitsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBuildUsageExportJSONAndCSVDeterminism(t *testing.T) {
	pStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pEnd := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	in := UsageExportInput{
		TenantID:          "tenant-alpha",
		PeriodStart:       pStart,
		PeriodEnd:         pEnd,
		Format:            FormatJSON,
		HostMetricSamples: 120,
		ProbeSamples:      240,
		ArchiveRollups:    12,
		GeneratedAt:       pEnd,
		AIRows: []UsageAIInput{
			{Scope: "chat", ProviderID: "p2", ProviderKind: "anthropic", Model: "claude-x", TotalTokens: 500, EstimatedCostUSD: 0.0025},
			{Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "gpt-x", TotalTokens: 100, EstimatedCostUSD: 0.1, ErrorClass: "timeout"},
			{Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "gpt-x", TotalTokens: 200, EstimatedCostUSD: 0.2},
		},
	}

	r1, err := BuildUsageExport(in)
	if err != nil {
		t.Fatalf("BuildUsageExport json: %v", err)
	}
	r2, err := BuildUsageExport(in)
	if err != nil {
		t.Fatalf("BuildUsageExport json 2: %v", err)
	}
	if r1.ContentHash != r2.ContentHash || string(r1.Payload) != string(r2.Payload) {
		t.Fatal("expected deterministic JSON output and content_hash")
	}
	sum := sha256.Sum256(r1.Payload)
	if r1.ContentHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("content_hash mismatch: %s", r1.ContentHash)
	}
	if r1.TotalAIUnits != 800 || r1.TotalCostMicroUSD != 302500 || r1.TotalCostUSD != "0.302500" || r1.RowCount != 2 {
		t.Fatalf("unexpected totals: %+v", r1)
	}
	var doc UsageExportDocument
	if err := json.Unmarshal(r1.Payload, &doc); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if doc.SchemaVersion != UsageExportSchemaVersion || doc.Rows[0].ProviderID != "p1" || doc.Rows[0].ErrorRows != 1 || doc.Rows[0].RequestCount != 2 {
		t.Fatalf("unexpected doc rows: %+v", doc)
	}

	// CSV export uses exact header, LF endings, formula neutralization, and matching totals.
	in.Format = FormatCSV
	in.AIRows = append(in.AIRows, UsageAIInput{
		Scope: "=SUM(1,1)", ProviderID: " +cmd", ProviderKind: "openai_compat", Model: "@evil", TotalTokens: 1, EstimatedCostUSD: 0,
	})
	rc, err := BuildUsageExport(in)
	if err != nil {
		t.Fatalf("BuildUsageExport csv: %v", err)
	}
	csvText := string(rc.Payload)
	if strings.Contains(csvText, "\r\n") {
		t.Fatal("expected LF line endings")
	}
	lines := strings.Split(strings.TrimSuffix(csvText, "\n"), "\n")
	if lines[0] != "tenant_id,period_start,period_end,scope,provider_id,provider_kind,model,request_count,error_rows,total_ai_units,estimated_cost_micro_usd,estimated_cost_usd" {
		t.Fatalf("unexpected csv header: %q", lines[0])
	}
	if !strings.Contains(csvText, "'=SUM(1,1)") || !strings.Contains(csvText, "'+cmd") || !strings.Contains(csvText, "'@evil") {
		t.Fatalf("expected formula-injection neutralization in csv:\n%s", csvText)
	}
	if csvSafeText(" +cmd") != "' +cmd" || csvSafeText("\u00a0=SUM(1,1)") != "'\u00a0=SUM(1,1)" || csvSafeText("") != "" || csvSafeText("ok") != "ok" {
		t.Fatalf("unexpected csvSafeText behavior")
	}
	csvSum := sha256.Sum256(rc.Payload)
	if rc.ContentHash != hex.EncodeToString(csvSum[:]) {
		t.Fatalf("csv content_hash mismatch")
	}
}

func TestBuildUsageExportValidationCleanRoomAndOverflow(t *testing.T) {
	pStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pEnd := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	base := UsageExportInput{TenantID: "default", PeriodStart: pStart, PeriodEnd: pEnd, Format: FormatJSON}

	// Sub-second windows are preserved via RFC3339Nano rather than truncated to identical strings.
	subRes, err := BuildUsageExport(UsageExportInput{
		TenantID:    "default",
		PeriodStart: pStart.Add(250 * time.Millisecond),
		PeriodEnd:   pStart.Add(750 * time.Millisecond),
		Format:      FormatJSON,
	})
	if err != nil || subRes.PeriodStart == subRes.PeriodEnd || !strings.Contains(subRes.PeriodStart, ".25Z") {
		t.Fatalf("expected RFC3339Nano sub-second preservation, got err=%v start=%s end=%s", err, subRes.PeriodStart, subRes.PeriodEnd)
	}

	badInputs := []UsageExportInput{
		{TenantID: "../bad", PeriodStart: pStart, PeriodEnd: pEnd},
		{TenantID: "default", PeriodStart: pStart, PeriodEnd: pEnd, Format: "xml"},
		{TenantID: "default", PeriodStart: pEnd, PeriodEnd: pStart},
		{TenantID: "default", PeriodStart: pStart, PeriodEnd: pStart.Add(MaxExportWindow + time.Second)},
		{TenantID: "default", PeriodStart: pStart, PeriodEnd: pEnd, HostMetricSamples: -1},
		{TenantID: "default", PeriodStart: pStart, PeriodEnd: pEnd, AIRows: []UsageAIInput{{Scope: "s", TotalTokens: -1}}},
		{TenantID: "default", PeriodStart: pStart, PeriodEnd: pEnd, AIRows: []UsageAIInput{{Scope: "s", EstimatedCostUSD: MaxSafeUSD + 10}}},
	}
	for i, in := range badInputs {
		if _, err := BuildUsageExport(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("case %d: want ErrInvalidInput, got %v", i, err)
		}
	}

	dirtyLabels := []string{
		"https://internal.example.invalid",
		"postgres://db.example.invalid/app",
		"192.0.2.10",
		"ip_192.0.2.10",
		"2001:db8::1",
		"host=2001:db8::1",
		"2001:db8::1/64",
		"/etc/passwd",
		"/home/operator",
		"/opt/synapse/data",
		"sk-test-1234567890abcdef",
		"foo_sk-test-1234567890abcdef",
		"Bearer some-token",
		"api-key: abc123",
		"bad\nline",
	}
	for _, lbl := range dirtyLabels {
		in := base
		in.AIRows = []UsageAIInput{{Scope: lbl, ProviderID: "p1", Model: "m1"}}
		if _, err := BuildUsageExport(in); !errors.Is(err, ErrCleanRoomViolation) {
			t.Errorf("label %q: want ErrCleanRoomViolation, got %v", lbl, err)
		}
	}

	overflowIn := base
	overflowIn.AIRows = []UsageAIInput{
		{Scope: "a", ProviderID: "p1", Model: "m1", EstimatedCostUSD: MaxSafeUSD},
		{Scope: "a", ProviderID: "p1", Model: "m1", EstimatedCostUSD: MaxSafeUSD},
	}
	if _, err := BuildUsageExport(overflowIn); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow for micro-USD sum, got %v", err)
	}
}
