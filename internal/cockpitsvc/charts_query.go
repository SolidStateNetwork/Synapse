package cockpitsvc

import (
	"context"
	"fmt"
	"strings"
)

// QueryChartSeries reads telemetry from Core SQLite tables and buckets it into one of the
// six fixed Grafana Class (b) standard metric series across a fixed UTC window.
func (s *Service) QueryChartSeries(ctx context.Context, metric, window, nodeID, tenantID string) (*ChartSeries, error) {
	m := strings.TrimSpace(metric)
	w := strings.TrimSpace(window)
	n := strings.TrimSpace(nodeID)
	tID := strings.TrimSpace(tenantID)
	if !IsValidMetric(m) {
		return nil, fmt.Errorf("%w: unsupported metric", ErrInvalidInput)
	}
	now := s.now().UTC()
	start, end, _, _, err := WindowBounds(w, now)
	if err != nil {
		return nil, err
	}
	if n != "" && !isValidSlug(n) {
		return nil, fmt.Errorf("%w: invalid node_id", ErrInvalidInput)
	}
	if tID != "" && !isValidSlug(tID) {
		return nil, fmt.Errorf("%w: invalid tenant_id", ErrInvalidInput)
	}

	var samples []ChartSample
	switch m {
	case MetricCPUPercent, MetricMemPercent, MetricDiskPercent, MetricContainersHealthyRatio:
		rows, qErr := s.store.QueryCockpitHostMetrics(ctx, n, start, end)
		if qErr != nil {
			return nil, qErr
		}
		samples = make([]ChartSample, 0, len(rows))
		for _, r := range rows {
			switch m {
			case MetricCPUPercent:
				samples = append(samples, ChartSample{Timestamp: r.Timestamp, Value: r.CPUPercent})
			case MetricMemPercent:
				samples = append(samples, ChartSample{Timestamp: r.Timestamp, Value: r.RAMPercent})
			case MetricDiskPercent:
				samples = append(samples, ChartSample{Timestamp: r.Timestamp, Value: r.DiskPercent})
			case MetricContainersHealthyRatio:
				samples = append(samples, ChartSample{Timestamp: r.Timestamp, Healthy: int64(r.ContainersHealthy), Total: int64(r.ContainersTotal)})
			}
		}
	case MetricProbeLatencyMS:
		rows, qErr := s.store.QueryCockpitProbeLatencies(ctx, tID, start, end)
		if qErr != nil {
			return nil, qErr
		}
		samples = make([]ChartSample, 0, len(rows))
		for _, r := range rows {
			samples = append(samples, ChartSample{Timestamp: r.Timestamp, Value: r.LatencyMS})
		}
	case MetricAICostUSD:
		rows, qErr := s.store.QueryCockpitAIUsage(ctx, start, end)
		if qErr != nil {
			return nil, qErr
		}
		samples = make([]ChartSample, 0, len(rows))
		for _, r := range rows {
			samples = append(samples, ChartSample{Timestamp: r.Timestamp, Value: r.EstimatedCostUSD})
		}
	}
	return BuildChartSeries(m, w, n, now, samples)
}
