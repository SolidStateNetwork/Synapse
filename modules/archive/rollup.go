package archive

import (
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

// RollupSample represents a single timestamp-optional metric observation.
type RollupSample struct {
	TS    string  `json:"ts,omitempty"`
	Value float64 `json:"value"`
}

// CompactRollupRequest is the wire payload for POST /v1/compact-rollup.
type CompactRollupRequest struct {
	TenantID    string         `json:"tenant_id,omitempty"`
	ProjectID   string         `json:"project_id"`
	NodeID      string         `json:"node_id,omitempty"`
	MetricKind  string         `json:"metric_kind"`
	WindowKind  string         `json:"window_kind"`
	BucketStart string         `json:"bucket_start"`
	BucketEnd   string         `json:"bucket_end"`
	Samples     []RollupSample `json:"samples"`
}

type canonicalRollupPayload struct {
	SchemaVersion string  `json:"schema_version"`
	TenantID      string  `json:"tenant_id"`
	ProjectID     string  `json:"project_id"`
	NodeID        string  `json:"node_id"`
	MetricKind    string  `json:"metric_kind"`
	WindowKind    string  `json:"window_kind"`
	BucketStart   string  `json:"bucket_start"`
	BucketEnd     string  `json:"bucket_end"`
	SampleCount   int     `json:"sample_count"`
	MinValue      float64 `json:"min_value"`
	MaxValue      float64 `json:"max_value"`
	AvgValue      float64 `json:"avg_value"`
	P95Value      float64 `json:"p95_value"`
}

// CompactRollup is the deterministic canonical rollup returned by POST /v1/compact-rollup.
type CompactRollup struct {
	SchemaVersion string  `json:"schema_version"`
	TenantID      string  `json:"tenant_id"`
	ProjectID     string  `json:"project_id"`
	NodeID        string  `json:"node_id"`
	MetricKind    string  `json:"metric_kind"`
	WindowKind    string  `json:"window_kind"`
	BucketStart   string  `json:"bucket_start"`
	BucketEnd     string  `json:"bucket_end"`
	SampleCount   int     `json:"sample_count"`
	MinValue      float64 `json:"min_value"`
	MaxValue      float64 `json:"max_value"`
	AvgValue      float64 `json:"avg_value"`
	P95Value      float64 `json:"p95_value"`
	RollupSHA256  string  `json:"rollup_sha256"`
}

func isValidMetricKind(kind string) bool {
	switch kind {
	case "cpu_pct", "ram_pct", "disk_pct", "availability_pct", "latency_ms":
		return true
	default:
		return false
	}
}

func isValidWindowKind(kind string) bool {
	switch kind {
	case "hourly", "daily", "monthly":
		return true
	default:
		return false
	}
}

func round4(v float64) float64 {
	scaled := v * 1e4
	if math.IsNaN(v) || math.IsInf(v, 0) || math.IsInf(scaled, 0) {
		return v
	}
	r := math.Round(scaled) / 1e4
	if r == 0 {
		return 0
	}
	return r
}

func (e *Engine) handleCompactRollup(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req CompactRollupRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}

	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	if cls, ok := validateCleanSlug(tenantID, nil); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid tenant_id")
		return
	}
	projectID := strings.TrimSpace(req.ProjectID)
	if cls, ok := validateCleanSlug(projectID, nil); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid project_id")
		return
	}
	nodeID := strings.TrimSpace(req.NodeID)
	if nodeID == "" {
		nodeID = DefaultNodeID
	}
	if cls, ok := validateCleanSlug(nodeID, nil); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid node_id")
		return
	}

	metricKind := strings.TrimSpace(req.MetricKind)
	if !isValidMetricKind(metricKind) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidMetric, "invalid metric_kind")
		return
	}
	windowKind := strings.TrimSpace(req.WindowKind)
	if !isValidWindowKind(windowKind) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidWindow, "invalid window_kind")
		return
	}

	start, err := parseUTCTimestamp(req.BucketStart)
	if err != nil {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid bucket_start")
		return
	}
	end, err := parseUTCTimestamp(req.BucketEnd)
	if err != nil {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid bucket_end")
		return
	}
	if !start.Before(end) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidBounds, "bucket_start must be before bucket_end")
		return
	}
	normStart := start.UTC().Format(time.RFC3339)
	normEnd := end.UTC().Format(time.RFC3339)
	if normStart == normEnd {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidBounds, "bucket bounds collapse at second precision")
		return
	}

	n := len(req.Samples)
	if n < 1 || n > MaxRollupSamples {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidSample, "samples count out of bounds")
		return
	}
	isPct := strings.HasSuffix(metricKind, "_pct")
	values := make([]float64, n)
	var sum float64
	for i, s := range req.Samples {
		if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) || s.Value < 0 || (isPct && s.Value > 100) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidSample, "invalid sample value")
			return
		}
		sum += s.Value
		if math.IsNaN(sum) || math.IsInf(sum, 0) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidSample, "sample sum overflow")
			return
		}
		if strings.TrimSpace(s.TS) != "" {
			ts, tsErr := parseUTCTimestamp(s.TS)
			if tsErr != nil {
				writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid sample timestamp")
				return
			}
			if ts.Before(start) || !ts.Before(end) {
				writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidBounds, "sample timestamp outside bucket")
				return
			}
		}
		values[i] = s.Value
	}

	slices.Sort(values)
	p95Idx := ((95*n + 99) / 100) - 1
	minVal := round4(values[0])
	maxVal := round4(values[n-1])
	avgVal := round4(sum / float64(n))
	p95Val := round4(values[p95Idx])

	payload := canonicalRollupPayload{
		SchemaVersion: SchemaVersionRollup,
		TenantID:      tenantID,
		ProjectID:     projectID,
		NodeID:        nodeID,
		MetricKind:    metricKind,
		WindowKind:    windowKind,
		BucketStart:   normStart,
		BucketEnd:     normEnd,
		SampleCount:   n,
		MinValue:      minVal,
		MaxValue:      maxVal,
		AvgValue:      avgVal,
		P95Value:      p95Val,
	}
	rollup := CompactRollup{
		SchemaVersion: payload.SchemaVersion,
		TenantID:      payload.TenantID,
		ProjectID:     payload.ProjectID,
		NodeID:        payload.NodeID,
		MetricKind:    payload.MetricKind,
		WindowKind:    payload.WindowKind,
		BucketStart:   payload.BucketStart,
		BucketEnd:     payload.BucketEnd,
		SampleCount:   payload.SampleCount,
		MinValue:      payload.MinValue,
		MaxValue:      payload.MaxValue,
		AvgValue:      payload.AvgValue,
		P95Value:      payload.P95Value,
		RollupSHA256:  canonicalSHA256(payload),
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"rollup": rollup,
	})
}
