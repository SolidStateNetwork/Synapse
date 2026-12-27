package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestRunUsageSubcommandValidationAndExports(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// Seed deterministic AI usage & host metrics rows.
	st, err := store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	_, err = st.WriterDB().ExecContext(ctx,
		`INSERT INTO ai_provider_usage(scope,provider_id,provider_kind,model,total_tokens,estimated_cost_usd,recorded_at)
		 VALUES (?,?,?,?,?,?,?)`,
		"chat", "prov-a", "openai_compat", "gpt-mini", 150, 0.25, ts.Format(time.RFC3339),
	)
	if err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	_ = st.Close()

	// Validation errors.
	for _, args := range [][]string{
		{},
		{"list"},
		{"export", "--from", "2026-12-01T00:00:00Z"},
		{"export", "--from", "2026-12-01T00:00:00Z", "--period-start", "2026-12-02T00:00:00Z", "--to", "2026-12-31T00:00:00Z"},
		{"export", "--from", "bad", "--to", "2026-12-31T00:00:00Z"},
		{"export", "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z", "--format", "xml"},
		{"export", "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z", "extra"},
	} {
		var out, errBuf bytes.Buffer
		if err := runUsageSubcommand(ctx, args, &out, &errBuf); err == nil {
			t.Fatalf("args %v: expected error", args)
		}
	}

	// Read-only JSON export via --from/--to.
	var jsonOut, errBuf bytes.Buffer
	if err := runUsageSubcommand(ctx, []string{
		"export", "--data-dir", dir, "--tenant-id", "acme",
		"--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z", "--json",
	}, &jsonOut, &errBuf); err != nil {
		t.Fatalf("json export failed: %v stderr=%s", err, errBuf.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonOut.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json stdout: %v (%s)", err, jsonOut.String())
	}
	if doc["tenant_id"] != "acme" || doc["total_ai_units"].(float64) != 150 {
		t.Fatalf("unexpected json export doc: %+v", doc)
	}

	// Persisted CSV export via --period-start/--period-end.
	var csvOut bytes.Buffer
	if err := runUsageSubcommand(ctx, []string{
		"export", "--data-dir", dir, "--tenant-id", "acme",
		"--period-start", "2026-12-01T00:00:00Z", "--period-end", "2026-12-31T00:00:00Z",
		"--format", "csv", "--persist",
	}, &csvOut, &errBuf); err != nil {
		t.Fatalf("csv persist export failed: %v stderr=%s", err, errBuf.String())
	}
	if !strings.HasPrefix(csvOut.String(), "tenant_id,period_start,period_end,") || !strings.Contains(csvOut.String(), "0.250000") {
		t.Fatalf("unexpected csv stdout: %s", csvOut.String())
	}

	st2, err := store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	rows, err := st2.ListERPUsageExports(ctx, "acme", 10)
	if err != nil || len(rows) != 1 || rows[0].Format != "csv" || rows[0].Actor != "cli:local" {
		t.Fatalf("expected 1 persisted csv export row, got %+v err=%v", rows, err)
	}
	if _, err := parseUsageCLITimestamp(""); err == nil {
		t.Fatal("expected empty timestamp error")
	}
	if _, err := parseUsageCLITimestamp("2026-12-10T12:00:00.123456Z"); err != nil {
		t.Fatalf("expected RFC3339Nano parsed, got %v", err)
	}
	if err := run(ctx, []string{"usage", "export", "--data-dir", dir, "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z", "--format", "json"}, &jsonOut, &errBuf); err != nil {
		t.Fatalf("run(usage export) failed: %v", err)
	}
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", dir, "--from", "2026-12-01T00:00:00Z"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected missing --to error")
	}
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", dir, "--tenant-id", "BAD ID", "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected invalid tenant error")
	}
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", dir, "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z", "--format", "csv", "--json"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected conflicting --format csv --json error")
	}
	missingDir := t.TempDir()
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", missingDir, "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected missing DB error on read-only export")
	}
	t.Setenv("SYNAPSE_DATA_DIR", dir)
	if err := runUsageSubcommand(ctx, []string{"export", "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z"}, &jsonOut, &errBuf); err != nil {
		t.Fatalf("expected SYNAPSE_DATA_DIR read-only export ok, got %v", err)
	}
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", dir, "--from", "2026-12-31T00:00:00Z", "--to", "2026-12-01T00:00:00Z"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected reversed period error")
	}
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", dir, "--from", "2026-12-01T00:00:00Z", "--to", "bad"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected invalid --to error")
	}
	if err := runUsageSubcommand(ctx, []string{"export", "--data-dir", dir, "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-31T00:00:00Z", "--bad-flag"}, &jsonOut, &errBuf); err == nil {
		t.Fatal("expected flag parse error")
	}
}
