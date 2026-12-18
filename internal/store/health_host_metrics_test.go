package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"testing"
)

func TestMigration0006FreshUpgradeAndChecksumImmutability(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v6", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v6 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 6 {
			t.Fatalf("applied migrations = %d (LatestSchemaVersion=%d)", len(applied), LatestSchemaVersion)
		}
		if applied[5].Version != 6 || applied[5].Name != "p3b_host_metrics" {
			t.Fatalf("unexpected v6 migration metadata: %+v", applied[5])
		}

		var idxCount int
		if err := st.ReaderDB().QueryRowContext(
			ctx,
			`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name='health_host_metrics' AND name='idx_health_host_metrics_node_ts'`,
		).Scan(&idxCount); err != nil || idxCount != 1 {
			t.Fatalf("expected idx_health_host_metrics_node_ts index, count=%d err=%v", idxCount, err)
		}

		// Verify schema does not contain remote_addr or secret/env columns.
		rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(health_host_metrics)`)
		if err != nil {
			t.Fatalf("pragma table_info: %v", err)
		}
		defer rows.Close()
		forbiddenCols := map[string]bool{"remote_addr": true, "env": true, "command": true, "secrets": true}
		colCount := 0
		for rows.Next() {
			var cid, notNull, pk int
			var name, colType string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				t.Fatalf("scan column: %v", err)
			}
			if forbiddenCols[name] {
				t.Fatalf("forbidden column %q found in health_host_metrics", name)
			}
			colCount++
		}
		if colCount != 17 {
			t.Fatalf("expected 17 columns in health_host_metrics, got %d", colCount)
		}
	})

	t.Run("upgrade-v5-to-v6-preserves-health-data-and-verifies-checksum", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), DefaultDBFilename)
		migs, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatalf("load migrations: %v", err)
		}
		if len(migs) != LatestSchemaVersion {
			t.Fatalf("loaded %d migrations, want %d", len(migs), LatestSchemaVersion)
		}

		rawDB, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatalf("open raw v5 db: %v", err)
		}
		if err := ApplyMigrations(ctx, rawDB, migs[:5]); err != nil {
			_ = rawDB.Close()
			t.Fatalf("apply v1..v5: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO health_monitors(id,name,kind,target,created_at,updated_at) VALUES ('mon-v5','Legacy V5','tcp','127.0.0.1:443','2026-12-15T00:00:00Z','2026-12-15T00:00:00Z')`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v5 monitor: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO health_probe_samples(monitor_id,ts,state,latency_ms) VALUES ('mon-v5','2026-12-15T00:01:00Z','up',7)`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v5 sample: %v", err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatalf("close raw v5 db: %v", err)
		}

		st, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("upgrade v5 -> v6 failed: %v", err)
		}
		defer st.Close()

		mon, err := st.GetHealthMonitor(ctx, "mon-v5")
		if err != nil || mon.Name != "Legacy V5" {
			t.Fatalf("v5 monitor not preserved: %+v (%v)", mon, err)
		}
		samples, err := st.ListHealthSamples(ctx, "mon-v5", 10)
		if err != nil || len(samples) != 1 || samples[0].LatencyMS != 7 {
			t.Fatalf("v5 probe samples not preserved: %+v (%v)", samples, err)
		}

		inserted, err := st.InsertHostMetric(ctx, HostMetric{
			NodeID:     "node-after-v6",
			TS:         "2026-12-16T12:00:00Z",
			Online:     true,
			CPUPercent: 15.5,
			RAMPercent: 42.0,
		})
		if err != nil || !inserted {
			t.Fatalf("InsertHostMetric after v6 upgrade = %v, %v", inserted, err)
		}

		tampered := append([]Migration{}, migs...)
		tampered[5].Checksum = "tampered-v6-checksum"
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on v6 tamper, got %v", err)
		}
	})
}

func TestHostMetricsInsertDedupeListLatestHistoryAndRetention(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Empty state returns non-nil empty slices.
	latest, err := st.ListLatestHostMetrics(ctx)
	if err != nil || latest == nil || len(latest) != 0 {
		t.Fatalf("empty ListLatestHostMetrics = %#v, %v", latest, err)
	}
	hist, err := st.ListHostMetrics(ctx, "node-a", 10)
	if err != nil || hist == nil || len(hist) != 0 {
		t.Fatalf("empty ListHostMetrics = %#v, %v", hist, err)
	}

	m1 := HostMetric{
		NodeID:            "node-b",
		TS:                "2026-12-16T10:00:00Z",
		Online:            true,
		CPUPercent:        22.5,
		RAMPercent:        55.25,
		RAMUsedBytes:      4294967296,
		RAMTotalBytes:     8589934592,
		DiskPercent:       31.0,
		DiskUsedBytes:     31000000000,
		DiskTotalBytes:    100000000000,
		ServicesTotal:     4,
		ServicesHealthy:   3,
		ContainersTotal:   2,
		ContainersHealthy: 2,
		OSArch:            "linux/amd64",
		Hostname:          "host-b",
	}
	ok, err := st.InsertHostMetric(ctx, m1)
	if err != nil || !ok {
		t.Fatalf("first InsertHostMetric = %v, %v; want true, nil", ok, err)
	}

	// Idempotent duplicate on (node_id, ts) returns (false, nil) without overwriting existing row.
	dup := m1
	dup.CPUPercent = 99.0
	ok, err = st.InsertHostMetric(ctx, dup)
	if err != nil || ok {
		t.Fatalf("duplicate InsertHostMetric = %v, %v; want false, nil", ok, err)
	}

	// Insert newer timestamp for node-b and two timestamps for node-a.
	m2 := m1
	m2.TS = "2026-12-16T10:00:30Z"
	m2.CPUPercent = 35.0
	if ok, err := st.InsertHostMetric(ctx, m2); err != nil || !ok {
		t.Fatalf("insert m2: %v, %v", ok, err)
	}

	aOld := HostMetric{
		NodeID:      "node-a",
		TS:          "2026-11-16T09:59:59Z", // strictly before 30-day cutoff 2026-11-16T10:00:00Z
		Online:      true,
		CPUPercent:  10.0,
		RAMPercent:  20.0,
		DiskPercent: 30.0,
		OSArch:      "linux/arm64",
		Hostname:    "host-a",
	}
	aCutoff := aOld
	aCutoff.TS = "2026-11-16T10:00:00Z" // exact cutoff must be retained
	aCutoff.CPUPercent = 11.0

	aLatest := aOld
	aLatest.TS = "2026-12-16T10:01:00Z"
	aLatest.CPUPercent = 12.5
	aLatest.Online = false

	for _, item := range []HostMetric{aOld, aCutoff, aLatest} {
		if ok, err := st.InsertHostMetric(ctx, item); err != nil || !ok {
			t.Fatalf("insert %s@%s: %v, %v", item.NodeID, item.TS, ok, err)
		}
	}

	// ListLatestHostMetrics returns one latest row per node_id ordered by node_id ASC.
	latest, err = st.ListLatestHostMetrics(ctx)
	if err != nil || len(latest) != 2 {
		t.Fatalf("ListLatestHostMetrics = %+v, %v", latest, err)
	}
	if latest[0].NodeID != "node-a" || latest[0].TS != "2026-12-16T10:01:00Z" || latest[0].Online || latest[0].CPUPercent != 12.5 {
		t.Fatalf("unexpected latest[0]: %+v", latest[0])
	}
	if latest[1].NodeID != "node-b" || latest[1].TS != "2026-12-16T10:00:30Z" || !latest[1].Online || latest[1].CPUPercent != 35.0 || latest[1].ContainersTotal != 2 {
		t.Fatalf("unexpected latest[1]: %+v", latest[1])
	}

	// ListHostMetrics returns newest-first (matching ListHealthSamples) and bounds limit to 1..500.
	bMetrics, err := st.ListHostMetrics(ctx, "node-b", 500)
	if err != nil || len(bMetrics) != 2 {
		t.Fatalf("ListHostMetrics node-b = %+v, %v", bMetrics, err)
	}
	if bMetrics[0].TS != "2026-12-16T10:00:30Z" || bMetrics[1].TS != "2026-12-16T10:00:00Z" || bMetrics[1].CPUPercent != 22.5 {
		t.Fatalf("expected newest-first order with preserved original row, got %+v", bMetrics)
	}
	aLimited, err := st.ListHostMetrics(ctx, "node-a", 2)
	if err != nil || len(aLimited) != 2 || aLimited[0].TS != "2026-12-16T10:01:00Z" || aLimited[1].TS != "2026-11-16T10:00:00Z" {
		t.Fatalf("limited ListHostMetrics node-a = %+v, %v", aLimited, err)
	}
	aDefaultBound, err := st.ListHostMetrics(ctx, "node-a", 0)
	if err != nil || len(aDefaultBound) != 3 {
		t.Fatalf("out-of-range limit=0 should clamp to 500, got len=%d err=%v", len(aDefaultBound), err)
	}
	aOverBound, err := st.ListHostMetrics(ctx, "node-a", 501)
	if err != nil || len(aOverBound) != 3 {
		t.Fatalf("out-of-range limit=501 should clamp to 500, got len=%d err=%v", len(aOverBound), err)
	}

	// PruneHostMetricsBefore deletes strictly < cutoffUTC and retains exact cutoff row.
	deleted, err := st.PruneHostMetricsBefore(ctx, "2026-11-16T10:00:00Z")
	if err != nil || deleted != 1 {
		t.Fatalf("PruneHostMetricsBefore = %d, %v; want 1, nil", deleted, err)
	}
	aRemaining, err := st.ListHostMetrics(ctx, "node-a", 10)
	if err != nil || len(aRemaining) != 2 || aRemaining[1].TS != "2026-11-16T10:00:00Z" {
		t.Fatalf("expected exact cutoff retained, got %+v (%v)", aRemaining, err)
	}
}

func TestHostMetricsValidationAndClosedDB(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	valid := HostMetric{
		NodeID:      "node-valid",
		TS:          "2026-12-16T12:00:00Z",
		Online:      true,
		CPUPercent:  0,
		RAMPercent:  100,
		DiskPercent: 50,
	}

	cases := []struct {
		name   string
		mutate func(*HostMetric)
	}{
		{"empty-node-id", func(m *HostMetric) { m.NodeID = "   " }},
		{"control-in-node-id", func(m *HostMetric) { m.NodeID = "node\n1" }},
		{"empty-ts", func(m *HostMetric) { m.TS = "" }},
		{"malformed-ts", func(m *HostMetric) { m.TS = "not-a-timestamp" }},
		{"non-utc-ts", func(m *HostMetric) { m.TS = "2026-12-16T13:00:00+01:00" }},
		{"unknown-local-offset-ts", func(m *HostMetric) { m.TS = "2026-12-16T12:00:00-00:00" }},
		{"cpu-negative", func(m *HostMetric) { m.CPUPercent = -0.01 }},
		{"cpu-over-100", func(m *HostMetric) { m.CPUPercent = 100.01 }},
		{"cpu-nan", func(m *HostMetric) { m.CPUPercent = math.NaN() }},
		{"ram-inf", func(m *HostMetric) { m.RAMPercent = math.Inf(1) }},
		{"disk-neg-inf", func(m *HostMetric) { m.DiskPercent = math.Inf(-1) }},
		{"negative-ram-used", func(m *HostMetric) { m.RAMUsedBytes = -1 }},
		{"negative-ram-total", func(m *HostMetric) { m.RAMTotalBytes = -1 }},
		{"negative-disk-used", func(m *HostMetric) { m.DiskUsedBytes = -1 }},
		{"negative-disk-total", func(m *HostMetric) { m.DiskTotalBytes = -1 }},
		{"negative-services-total", func(m *HostMetric) { m.ServicesTotal = -1 }},
		{"negative-services-healthy", func(m *HostMetric) { m.ServicesHealthy = -1 }},
		{"negative-containers-total", func(m *HostMetric) { m.ContainersTotal = -1 }},
		{"negative-containers-healthy", func(m *HostMetric) { m.ContainersHealthy = -1 }},
		{"control-in-os-arch", func(m *HostMetric) { m.OSArch = "linux\x00amd64" }},
		{"control-in-hostname", func(m *HostMetric) { m.Hostname = "host\r\n" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := valid
			tc.mutate(&in)
			if ok, err := st.InsertHostMetric(ctx, in); err == nil || ok {
				t.Fatalf("expected error for %s, got ok=%v err=%v", tc.name, ok, err)
			}
		})
	}

	if _, err := st.ListHostMetrics(ctx, "   ", 10); err == nil {
		t.Fatal("expected error for empty nodeID in ListHostMetrics")
	}
	if _, err := st.PruneHostMetricsBefore(ctx, "2026-12-16T12:00:00+02:00"); err == nil {
		t.Fatal("expected error for non-UTC cutoff in PruneHostMetricsBefore")
	}

	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if _, err := st.InsertHostMetric(ctx, valid); err == nil {
		t.Fatal("expected error on closed InsertHostMetric")
	}
	if _, err := st.ListLatestHostMetrics(ctx); err == nil {
		t.Fatal("expected error on closed ListLatestHostMetrics")
	}
	if _, err := st.ListHostMetrics(ctx, "node-valid", 10); err == nil {
		t.Fatal("expected error on closed ListHostMetrics")
	}
	if _, err := st.PruneHostMetricsBefore(ctx, "2026-12-16T12:00:00Z"); err == nil {
		t.Fatal("expected error on closed PruneHostMetricsBefore")
	}
}
