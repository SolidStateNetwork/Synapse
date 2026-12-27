package cockpitsvc

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestChartsValidationAndWindowBounds(t *testing.T) {
	if !IsValidMetric(MetricCPUPercent) || !IsValidMetric(MetricMemPercent) || !IsValidMetric(MetricAICostUSD) {
		t.Fatal("expected core metrics valid")
	}
	if IsValidMetric("arbitrary_sql") || IsValidWindow("99d") {
		t.Fatal("expected invalid metric/window rejected")
	}
	now := time.Date(2026, 12, 27, 10, 17, 42, 0, time.UTC)
	cases := []struct {
		window    string
		wantCount int
		wantStep  time.Duration
	}{
		{Window1h, 12, 5 * time.Minute},
		{Window6h, 24, 15 * time.Minute},
		{Window24h, 24, time.Hour},
		{Window7d, 28, 6 * time.Hour},
		{Window30d, 30, 24 * time.Hour},
	}
	for _, tc := range cases {
		start, end, step, count, err := WindowBounds(tc.window, now)
		if err != nil {
			t.Fatalf("WindowBounds(%s): %v", tc.window, err)
		}
		if count != tc.wantCount || step != tc.wantStep {
			t.Fatalf("WindowBounds(%s): got count=%d step=%v", tc.window, count, step)
		}
		if !end.After(now) || end.Sub(start) != time.Duration(tc.wantCount)*tc.wantStep {
			t.Fatalf("WindowBounds(%s): bad interval [%s, %s)", tc.window, start, end)
		}
	}
	if _, err := BuildChartSeries("bad", Window1h, "", now, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad metric: got %v", err)
	}
	if _, err := BuildChartSeries(MetricCPUPercent, "bad", "", now, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad window: got %v", err)
	}
	if _, err := BuildChartSeries(MetricCPUPercent, Window1h, "../bad", now, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad node_id: got %v", err)
	}
}

func TestChartsBucketingAndEdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 3, 0, 0, time.UTC)
	samples := []ChartSample{
		{Timestamp: now.Add(-10 * time.Minute), Value: 20},
		{Timestamp: now.Add(-9 * time.Minute), Value: 40},
		{Timestamp: now.Add(-1 * time.Minute), Value: 150}, // clamped to 100
		{Timestamp: now.Add(-1 * time.Minute), Value: math.NaN()},
		{Timestamp: now.Add(-1 * time.Minute), Value: math.Inf(1)},
		{Timestamp: now.Add(-1 * time.Minute), Value: -5},
		{Timestamp: now.Add(-2 * time.Hour), Value: 99}, // out of window
		{Timestamp: now.Add(1 * time.Hour), Value: 99},  // future out of window
	}
	series, err := BuildChartSeries(MetricCPUPercent, Window1h, "node-1", now, samples)
	if err != nil {
		t.Fatalf("BuildChartSeries cpu: %v", err)
	}
	if len(series.Buckets) != 12 || series.Unit != "%" || series.Aggregation != "avg" {
		t.Fatalf("unexpected metadata: %+v", series)
	}
	if series.Summary.Count != 2 || *series.Summary.Min != 30 || *series.Summary.Max != 100 || *series.Summary.Avg != 65 || *series.Summary.Latest != 100 {
		t.Fatalf("unexpected cpu summary: %+v", series.Summary)
	}
	if series.Buckets[0].Value != nil || series.Buckets[0].SampleCount != 0 {
		t.Fatalf("expected empty bucket nil value: %+v", series.Buckets[0])
	}

	// containers_healthy_ratio omits Total <= 0 and clamps Healthy > Total and Healthy < 0.
	ratioSeries, err := BuildChartSeries(MetricContainersHealthyRatio, Window1h, "", now, []ChartSample{
		{Timestamp: now.Add(-1 * time.Minute), Healthy: 0, Total: 0},
		{Timestamp: now.Add(-1 * time.Minute), Healthy: 5, Total: 2},
		{Timestamp: now.Add(-1 * time.Minute), Healthy: -1, Total: 2},
	})
	if err != nil {
		t.Fatalf("ratio series: %v", err)
	}
	if ratioSeries.Summary.Count != 1 || *ratioSeries.Summary.Latest != 0.5 {
		t.Fatalf("expected ratio 0.5 from clamped (1+0)/2, got %+v", ratioSeries.Summary)
	}

	// ai_cost_usd sums per bucket using integer micro-USD math.
	costSeries, err := BuildChartSeries(MetricAICostUSD, Window1h, "", now, []ChartSample{
		{Timestamp: now.Add(-1 * time.Minute), Value: 0.100001},
		{Timestamp: now.Add(-1 * time.Minute), Value: 0.200002},
		{Timestamp: now.Add(-6 * time.Minute), Value: 0.5},
		{Timestamp: now.Add(-6 * time.Minute), Value: MaxSafeUSD + 1}, // dropped
	})
	if err != nil {
		t.Fatalf("cost series: %v", err)
	}
	if costSeries.Summary.Count != 2 || costSeries.Summary.Sum != 0.800003 || *costSeries.Summary.Latest != 0.300003 {
		t.Fatalf("unexpected cost summary: %+v", costSeries.Summary)
	}
	if costSeries.Aggregation != "sum" || costSeries.Unit != "usd" {
		t.Fatalf("unexpected cost metadata: %+v", costSeries)
	}

	// Cost overflow within a bucket returns ErrOverflow.
	if _, err := BuildChartSeries(MetricAICostUSD, Window1h, "", now, []ChartSample{
		{Timestamp: now.Add(-1 * time.Minute), Value: MaxSafeUSD},
		{Timestamp: now.Add(-1 * time.Minute), Value: MaxSafeUSD},
	}); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow, got %v", err)
	}
	// Zero now time rejected.
	if _, err := BuildChartSeries(MetricCPUPercent, Window1h, "", time.Time{}, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for zero now, got %v", err)
	}
	// Absurd finite probe_latency_ms values exceeding MaxLatencyMS are dropped cleanly.
	latSeries, err := BuildChartSeries(MetricProbeLatencyMS, Window1h, "", now, []ChartSample{
		{Timestamp: now.Add(-1 * time.Minute), Value: math.MaxFloat64},
		{Timestamp: now.Add(-1 * time.Minute), Value: 42.5},
	})
	if err != nil || latSeries.Summary.Count != 1 || *latSeries.Summary.Latest != 42.5 {
		t.Fatalf("expected MaxLatencyMS drop keeping 42.5, got err=%v summary=%+v", err, latSeries.Summary)
	}
}
