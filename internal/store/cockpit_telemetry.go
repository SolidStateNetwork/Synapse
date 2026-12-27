package store

import (
	"context"
	"time"
)

// CockpitHostMetricRow holds raw host telemetry read for chart aggregation.
type CockpitHostMetricRow struct {
	Timestamp         time.Time
	CPUPercent        float64
	RAMPercent        float64
	DiskPercent       float64
	ContainersHealthy int
	ContainersTotal   int
}

// CockpitProbeLatencyRow holds raw health probe latency read for chart aggregation.
type CockpitProbeLatencyRow struct {
	Timestamp time.Time
	LatencyMS float64
}

// CockpitAIUsageRow holds raw AI usage rows read for chart rollup and N2 export.
type CockpitAIUsageRow struct {
	Timestamp        time.Time
	Scope            string
	ProviderID       string
	ProviderKind     string
	Model            string
	TotalTokens      int64
	EstimatedCostUSD float64
	ErrorClass       string
}

// CockpitUsageTelemetry aggregates raw telemetry rows and sample counts for N2 usage export.
type CockpitUsageTelemetry struct {
	AIRows            []CockpitAIUsageRow
	HostMetricSamples int
	ProbeSamples      int
	ArchiveRollups    int
}

func parseAnyUTCTime(raw string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func inHalfOpenWindow(ts, start, end time.Time) bool {
	return !ts.Before(start) && ts.Before(end)
}

// QueryCockpitHostMetrics reads health_host_metrics inside [start, end) UTC (optional nodeID filter).
// Per ADR-041 §2 / ADR-008, health_host_metrics is single-tenant instance-scoped.
func (s *Store) QueryCockpitHostMetrics(ctx context.Context, nodeID string, start, end time.Time) ([]CockpitHostMetricRow, error) {
	startUTC := start.UTC()
	endUTC := end.UTC()
	startStr := startUTC.Format(time.RFC3339Nano)
	endStr := endUTC.Format(time.RFC3339Nano)
	q := `SELECT ts, cpu_percent, ram_percent, disk_percent, containers_healthy, containers_total
		FROM health_host_metrics
		WHERE julianday(ts) >= julianday(?) - 0.01 AND julianday(ts) <= julianday(?) + 0.01`
	args := []any{startStr, endStr}
	if nodeID != "" {
		q += ` AND node_id=?`
		args = append(args, nodeID)
	}
	q += ` ORDER BY julianday(ts) ASC`
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CockpitHostMetricRow, 0)
	for rows.Next() {
		var rawTS string
		var r CockpitHostMetricRow
		if err := rows.Scan(&rawTS, &r.CPUPercent, &r.RAMPercent, &r.DiskPercent, &r.ContainersHealthy, &r.ContainersTotal); err != nil {
			return nil, err
		}
		ts, ok := parseAnyUTCTime(rawTS)
		if !ok || !inHalfOpenWindow(ts, startUTC, endUTC) {
			continue
		}
		r.Timestamp = ts
		out = append(out, r)
	}
	return out, rows.Err()
}

// QueryCockpitProbeLatencies reads health_probe_samples joined to health_monitors for tenant scoping.
func (s *Store) QueryCockpitProbeLatencies(ctx context.Context, tenantID string, start, end time.Time) ([]CockpitProbeLatencyRow, error) {
	startUTC := start.UTC()
	endUTC := end.UTC()
	startStr := startUTC.Format(time.RFC3339Nano)
	endStr := endUTC.Format(time.RFC3339Nano)
	q := `SELECT p.ts, p.latency_ms
		FROM health_probe_samples p
		JOIN health_monitors m ON m.id = p.monitor_id
		WHERE julianday(p.ts) >= julianday(?) - 0.01 AND julianday(p.ts) <= julianday(?) + 0.01`
	args := []any{startStr, endStr}
	if tenantID != "" {
		q += ` AND m.tenant_id=?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY julianday(p.ts) ASC`
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CockpitProbeLatencyRow, 0)
	for rows.Next() {
		var rawTS string
		var lat int64
		if err := rows.Scan(&rawTS, &lat); err != nil {
			return nil, err
		}
		ts, ok := parseAnyUTCTime(rawTS)
		if !ok || !inHalfOpenWindow(ts, startUTC, endUTC) {
			continue
		}
		out = append(out, CockpitProbeLatencyRow{Timestamp: ts, LatencyMS: float64(lat)})
	}
	return out, rows.Err()
}

// QueryCockpitAIUsage reads ai_provider_usage inside [start, end) UTC (single-tenant instance-scoped per ADR-041 §2).
func (s *Store) QueryCockpitAIUsage(ctx context.Context, start, end time.Time) ([]CockpitAIUsageRow, error) {
	startUTC := start.UTC()
	endUTC := end.UTC()
	startStr := startUTC.Format(time.RFC3339Nano)
	endStr := endUTC.Format(time.RFC3339Nano)
	rows, err := s.reader.QueryContext(ctx, `SELECT recorded_at, scope, provider_id, provider_kind, model, total_tokens, estimated_cost_usd, error_class
		FROM ai_provider_usage
		WHERE julianday(recorded_at) >= julianday(?) - 0.01 AND julianday(recorded_at) <= julianday(?) + 0.01
		ORDER BY julianday(recorded_at) ASC`, startStr, endStr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CockpitAIUsageRow, 0)
	for rows.Next() {
		var rawTS string
		var r CockpitAIUsageRow
		if err := rows.Scan(&rawTS, &r.Scope, &r.ProviderID, &r.ProviderKind, &r.Model, &r.TotalTokens, &r.EstimatedCostUSD, &r.ErrorClass); err != nil {
			return nil, err
		}
		ts, ok := parseAnyUTCTime(rawTS)
		if !ok || !inHalfOpenWindow(ts, startUTC, endUTC) {
			continue
		}
		r.Timestamp = ts
		out = append(out, r)
	}
	return out, rows.Err()
}

// QueryCockpitUsageTelemetry gathers all inputs needed for N2 tenant ERP usage export.
// Per ADR-041 §2: archive_rollups and health_probe_samples (via health_monitors join) filter by tenantID;
// ai_provider_usage and health_host_metrics aggregate all instance rows inside [start, end) UTC.
func (s *Store) QueryCockpitUsageTelemetry(ctx context.Context, tenantID string, start, end time.Time) (CockpitUsageTelemetry, error) {
	if tenantID == "" {
		tenantID = "default"
	}
	startUTC := start.UTC()
	endUTC := end.UTC()
	aiRows, err := s.QueryCockpitAIUsage(ctx, startUTC, endUTC)
	if err != nil {
		return CockpitUsageTelemetry{}, err
	}
	hostRows, err := s.QueryCockpitHostMetrics(ctx, "", startUTC, endUTC)
	if err != nil {
		return CockpitUsageTelemetry{}, err
	}
	probeRows, err := s.QueryCockpitProbeLatencies(ctx, tenantID, startUTC, endUTC)
	if err != nil {
		return CockpitUsageTelemetry{}, err
	}
	rollups := 0
	startStr := startUTC.Format(time.RFC3339Nano)
	endStr := endUTC.Format(time.RFC3339Nano)
	rRows, err := s.reader.QueryContext(ctx, `SELECT bucket_start FROM archive_rollups
		WHERE tenant_id=? AND julianday(bucket_start) >= julianday(?) - 0.01 AND julianday(bucket_start) <= julianday(?) + 0.01`,
		tenantID, startStr, endStr)
	if err != nil {
		return CockpitUsageTelemetry{}, err
	}
	defer rRows.Close()
	for rRows.Next() {
		var rawTS string
		if err := rRows.Scan(&rawTS); err != nil {
			return CockpitUsageTelemetry{}, err
		}
		ts, ok := parseAnyUTCTime(rawTS)
		if ok && inHalfOpenWindow(ts, startUTC, endUTC) {
			rollups++
		}
	}
	if err := rRows.Err(); err != nil {
		return CockpitUsageTelemetry{}, err
	}
	return CockpitUsageTelemetry{
		AIRows:            aiRows,
		HostMetricSamples: len(hostRows),
		ProbeSamples:      len(probeRows),
		ArchiveRollups:    rollups,
	}, nil
}
