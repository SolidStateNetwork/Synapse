package cockpitsvc

import (
	"fmt"
	"math"
	"time"
)

type metricSpec struct {
	unit        string
	aggregation string
	minVal      float64
	maxVal      float64
	hasMax      bool
}

type windowSpec struct {
	buckets int
	step    time.Duration
}

var fixedMetrics = map[string]metricSpec{
	MetricCPUPercent:             {unit: "%", aggregation: "avg", minVal: 0, maxVal: 100, hasMax: true},
	MetricMemPercent:             {unit: "%", aggregation: "avg", minVal: 0, maxVal: 100, hasMax: true},
	MetricDiskPercent:            {unit: "%", aggregation: "avg", minVal: 0, maxVal: 100, hasMax: true},
	MetricContainersHealthyRatio: {unit: "ratio", aggregation: "avg", minVal: 0, maxVal: 1, hasMax: true},
	MetricProbeLatencyMS:         {unit: "ms", aggregation: "avg", minVal: 0, hasMax: false},
	MetricAICostUSD:              {unit: "usd", aggregation: "sum", minVal: 0, hasMax: false},
}

var fixedWindows = map[string]windowSpec{
	Window1h:  {buckets: 12, step: 5 * time.Minute},
	Window6h:  {buckets: 24, step: 15 * time.Minute},
	Window24h: {buckets: 24, step: time.Hour},
	Window7d:  {buckets: 28, step: 6 * time.Hour},
	Window30d: {buckets: 30, step: 24 * time.Hour},
}

// IsValidMetric reports whether metric is one of the six fixed Grafana Class (b) metrics.
func IsValidMetric(metric string) bool {
	_, ok := fixedMetrics[metric]
	return ok
}

// IsValidWindow reports whether window is one of the five fixed UTC rollup windows.
func IsValidWindow(window string) bool {
	_, ok := fixedWindows[window]
	return ok
}

// WindowBounds returns the aligned half-open UTC interval [start, end) ending at
// floor(now, step) + step so the active UTC bucket containing now is always included.
func WindowBounds(window string, now time.Time) (start, end time.Time, step time.Duration, count int, err error) {
	ws, ok := fixedWindows[window]
	if !ok {
		return time.Time{}, time.Time{}, 0, 0, fmt.Errorf("%w: unsupported window", ErrInvalidInput)
	}
	nowUTC := now.UTC()
	end = nowUTC.Truncate(ws.step).Add(ws.step)
	start = end.Add(-time.Duration(ws.buckets) * ws.step)
	return start, end, ws.step, ws.buckets, nil
}

// BuildChartSeries deterministically buckets samples into one of the six fixed standard
// metric series across a fixed UTC window. Non-finite or out-of-range values are dropped.
func BuildChartSeries(metric, window, nodeID string, now time.Time, samples []ChartSample) (*ChartSeries, error) {
	if now.IsZero() {
		return nil, fmt.Errorf("%w: now must be set", ErrInvalidInput)
	}
	ms, ok := fixedMetrics[metric]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported metric", ErrInvalidInput)
	}
	start, end, step, count, err := WindowBounds(window, now)
	if err != nil {
		return nil, err
	}
	if nodeID != "" && !isValidSlug(nodeID) {
		return nil, fmt.Errorf("%w: invalid node_id", ErrInvalidInput)
	}

	buckets := make([]ChartBucket, count)
	sums := make([]float64, count)
	microSums := make([]int64, count)
	for i := range count {
		bStart := start.Add(time.Duration(i) * step)
		bEnd := bStart.Add(step)
		buckets[i] = ChartBucket{
			BucketStart: bStart.Format(time.RFC3339),
			BucketEnd:   bEnd.Format(time.RFC3339),
		}
	}

	for _, s := range samples {
		ts := s.Timestamp.UTC()
		if ts.Before(start) || !ts.Before(end) {
			continue
		}
		val, valid := normalizeSampleValue(metric, ms, s)
		if !valid {
			continue
		}
		idx := int(ts.Sub(start) / step)
		if idx < 0 || idx >= count {
			continue
		}
		if metric == MetricAICostUSD {
			micro, ok := usdToMicro(val)
			if !ok {
				continue
			}
			if microSums[idx] > math.MaxInt64-micro {
				return nil, fmt.Errorf("%w: bucket cost overflow", ErrOverflow)
			}
			microSums[idx] += micro
		} else {
			sums[idx] += val
			if math.IsInf(sums[idx], 0) {
				return nil, fmt.Errorf("%w: bucket metric overflow", ErrOverflow)
			}
		}
		buckets[idx].SampleCount++
	}

	var summary ChartSummary
	var aggSum float64
	var aggMicroSum int64
	for i := range count {
		if buckets[i].SampleCount == 0 {
			continue
		}
		var v float64
		if metric == MetricAICostUSD {
			v = float64(microSums[i]) / 1e6
			if aggMicroSum > math.MaxInt64-microSums[i] {
				return nil, fmt.Errorf("%w: total cost overflow", ErrOverflow)
			}
			aggMicroSum += microSums[i]
		} else {
			v = round4(sums[i] / float64(buckets[i].SampleCount))
		}
		valCopy := v
		buckets[i].Value = &valCopy

		if summary.Min == nil || v < *summary.Min {
			m := v
			summary.Min = &m
		}
		if summary.Max == nil || v > *summary.Max {
			m := v
			summary.Max = &m
		}
		l := v
		summary.Latest = &l
		aggSum += v
		if math.IsInf(aggSum, 0) {
			return nil, fmt.Errorf("%w: total metric overflow", ErrOverflow)
		}
		summary.Count++
	}

	if summary.Count > 0 {
		if metric == MetricAICostUSD {
			summary.Sum = float64(aggMicroSum) / 1e6
			avg := round6(summary.Sum / float64(summary.Count))
			summary.Avg = &avg
		} else {
			summary.Sum = round4(aggSum)
			avg := round4(aggSum / float64(summary.Count))
			summary.Avg = &avg
		}
	}

	return &ChartSeries{
		Metric:      metric,
		Unit:        ms.unit,
		Window:      window,
		Aggregation: ms.aggregation,
		NodeID:      nodeID,
		Buckets:     buckets,
		Summary:     summary,
		GeneratedAt: now.UTC().Format(time.RFC3339),
	}, nil
}

func normalizeSampleValue(metric string, ms metricSpec, s ChartSample) (float64, bool) {
	if metric == MetricContainersHealthyRatio {
		if s.Total <= 0 {
			return 0, false
		}
		healthy := s.Healthy
		if healthy < 0 {
			healthy = 0
		}
		if healthy > s.Total {
			healthy = s.Total
		}
		return float64(healthy) / float64(s.Total), true
	}
	v := s.Value
	if math.IsNaN(v) || math.IsInf(v, 0) || v < ms.minVal {
		return 0, false
	}
	if ms.hasMax && v > ms.maxVal {
		v = ms.maxVal
	}
	if metric == MetricAICostUSD && v > MaxSafeUSD {
		return 0, false
	}
	if metric == MetricProbeLatencyMS && v > MaxLatencyMS {
		return 0, false
	}
	return v, true
}

func usdToMicro(v float64) (int64, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > MaxSafeUSD {
		return 0, false
	}
	return int64(math.Round(v * 1e6)), true
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
