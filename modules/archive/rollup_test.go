package archive

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"
)

func TestCompactRollupValidAndP95EdgeCases(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()

	// N=20 -> p95 index = ((95*20+99)/100)-1 = 18 -> value 19.
	samples20 := make([]RollupSample, 20)
	for i := range 20 {
		samples20[i] = RollupSample{Value: float64(20 - i)}
	}
	rr := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
		"project_id":   "proj-a",
		"metric_kind":  "cpu_pct",
		"window_kind":  "hourly",
		"bucket_start": "2026-12-26T00:00:00.123Z",
		"bucket_end":   "2026-12-26T01:00:00.456Z",
		"samples":      samples20,
	})
	assertNoStore(t, rr)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var resp1 struct {
		OK     bool          `json:"ok"`
		Rollup CompactRollup `json:"rollup"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	r := resp1.Rollup
	if !resp1.OK || r.SchemaVersion != SchemaVersionRollup || r.TenantID != DefaultTenantID || r.NodeID != DefaultNodeID {
		t.Fatalf("unexpected defaults: %+v", r)
	}
	if r.BucketStart != "2026-12-26T00:00:00Z" || r.BucketEnd != "2026-12-26T01:00:00Z" {
		t.Fatalf("buckets not normalized to RFC3339: %+v", r)
	}
	if r.SampleCount != 20 || r.MinValue != 1 || r.MaxValue != 20 || r.AvgValue != 10.5 || r.P95Value != 19 {
		t.Fatalf("unexpected stats for N=20: %+v", r)
	}
	if !isLowerHex64(r.RollupSHA256) {
		t.Fatalf("invalid rollup_sha256: %q", r.RollupSHA256)
	}

	// N=100 -> p95 index = 94 (value 95). N=101 -> p95 index = 95 (value 96).
	for _, tc := range []struct {
		n    int
		want float64
	}{
		{100, 95},
		{101, 96},
	} {
		samples := make([]RollupSample, tc.n)
		for i := range tc.n {
			samples[i] = RollupSample{Value: float64(i + 1)}
		}
		rr2 := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
			"tenant_id":    "tenant-1",
			"project_id":   "proj-1",
			"node_id":      "node-1",
			"metric_kind":  "latency_ms",
			"window_kind":  "daily",
			"bucket_start": "2026-12-25T00:00:00Z",
			"bucket_end":   "2026-12-26T00:00:00Z",
			"samples":      samples,
		})
		if rr2.Code != http.StatusOK {
			t.Fatalf("N=%d status = %d body = %s", tc.n, rr2.Code, rr2.Body.String())
		}
		var resp struct {
			Rollup CompactRollup `json:"rollup"`
		}
		_ = json.Unmarshal(rr2.Body.Bytes(), &resp)
		if resp.Rollup.P95Value != tc.want {
			t.Fatalf("N=%d p95 = %v, want %v", tc.n, resp.Rollup.P95Value, tc.want)
		}
	}

	// Rounding & determinism + sample ts inside [start, end).
	rr3 := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
		"project_id":   "proj-r",
		"metric_kind":  "availability_pct",
		"window_kind":  "monthly",
		"bucket_start": "2026-11-01T00:00:00Z",
		"bucket_end":   "2026-12-01T00:00:00Z",
		"samples": []RollupSample{
			{TS: "2026-11-01T00:00:00Z", Value: 99.12344},
			{TS: "2026-11-30T23:59:59Z", Value: 99.12346},
			{Value: 100},
		},
	})
	if rr3.Code != http.StatusOK {
		t.Fatalf("rounding status = %d body = %s", rr3.Code, rr3.Body.String())
	}
	var resp3 struct {
		Rollup CompactRollup `json:"rollup"`
	}
	_ = json.Unmarshal(rr3.Body.Bytes(), &resp3)
	if resp3.Rollup.AvgValue != 99.4156 {
		t.Fatalf("avg = %v, want 99.4156", resp3.Rollup.AvgValue)
	}
	// Repeat request gives identical digest.
	rr4 := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", map[string]any{
		"project_id":   "proj-r",
		"metric_kind":  "availability_pct",
		"window_kind":  "monthly",
		"bucket_start": "2026-11-01T00:00:00Z",
		"bucket_end":   "2026-12-01T00:00:00Z",
		"samples": []RollupSample{
			{TS: "2026-11-01T00:00:00Z", Value: 99.12344},
			{TS: "2026-11-30T23:59:59Z", Value: 99.12346},
			{Value: 100},
		},
	})
	var resp4 struct {
		Rollup CompactRollup `json:"rollup"`
	}
	_ = json.Unmarshal(rr4.Body.Bytes(), &resp4)
	if resp4.Rollup.RollupSHA256 != resp3.Rollup.RollupSHA256 {
		t.Fatalf("non-deterministic rollup_sha256: %s != %s", resp4.Rollup.RollupSHA256, resp3.Rollup.RollupSHA256)
	}

	// Negative zero normalized to +0.
	if math.Signbit(round4(math.Copysign(0, -1))) {
		t.Fatal("round4(-0.0) preserved negative sign bit")
	}
}

func TestCompactRollupValidationErrors(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()

	cases := []struct {
		name      string
		body      any
		wantClass string
	}{
		{"missing project_id", map[string]any{"metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidSlug},
		{"bad tenant_id", map[string]any{"tenant_id": "bad..id", "project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidSlug},
		{"bad node_id", map[string]any{"node_id": "-bad", "project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidSlug},
		{"bad metric", map[string]any{"project_id": "p", "metric_kind": "gpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidMetric},
		{"bad window", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "weekly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidWindow},
		{"bad timestamp", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "not-a-time", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidTimestamp},
		{"start >= end", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T01:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidBounds},
		{"sub-second collapse", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T01:00:00.100Z", "bucket_end": "2026-12-26T01:00:00.900Z", "samples": []RollupSample{{Value: 1}}}, ErrClassInvalidBounds},
		{"empty samples", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{}}, ErrClassInvalidSample},
		{"too many samples", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": make([]RollupSample, MaxRollupSamples+1)}, ErrClassInvalidSample},
		{"negative sample", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: -0.1}}}, ErrClassInvalidSample},
		{"pct over 100", map[string]any{"project_id": "p", "metric_kind": "ram_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 100.1}}}, ErrClassInvalidSample},
		{"sum overflow", map[string]any{"project_id": "p", "metric_kind": "latency_ms", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{Value: 1e308}, {Value: 1e308}}}, ErrClassInvalidSample},
		{"sample ts bad", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{TS: "bad", Value: 1}}}, ErrClassInvalidTimestamp},
		{"sample ts before start", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{TS: "2026-12-25T23:59:59Z", Value: 1}}}, ErrClassInvalidBounds},
		{"sample ts equal end", map[string]any{"project_id": "p", "metric_kind": "cpu_pct", "window_kind": "hourly", "bucket_start": "2026-12-26T00:00:00Z", "bucket_end": "2026-12-26T01:00:00Z", "samples": []RollupSample{{TS: "2026-12-26T01:00:00Z", Value: 1}}}, ErrClassInvalidBounds},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", "tok", tc.body)
			assertErrorClass(t, rr, http.StatusUnprocessableEntity, tc.wantClass)
		})
	}
}
