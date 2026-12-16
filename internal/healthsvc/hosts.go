package healthsvc

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// HostPollInterval sets the periodic gateway host snapshot cadence inside Start.
	HostPollInterval = 30 * time.Second
	// DefaultHostMetricsLimit is the default row limit for per-host metric history queries.
	DefaultHostMetricsLimit = 100
	// MaxHostMetricsLimit is the hard upper bound for per-host metric history queries.
	MaxHostMetricsLimit = 500
)

var nodeIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// HostMetric aliases store.HostMetric so callers do not need to import internal/store directly.
type HostMetric = store.HostMetric

// HostSnapshot represents one sanitized host and container telemetry observation collected from a source.
type HostSnapshot struct {
	NodeID            string  `json:"node_id"`
	TS                string  `json:"ts"`
	Online            bool    `json:"online"`
	CPUPercent        float64 `json:"cpu_percent"`
	RAMPercent        float64 `json:"ram_percent"`
	RAMUsedBytes      int64   `json:"ram_used_bytes"`
	RAMTotalBytes     int64   `json:"ram_total_bytes"`
	DiskPercent       float64 `json:"disk_percent"`
	DiskUsedBytes     int64   `json:"disk_used_bytes"`
	DiskTotalBytes    int64   `json:"disk_total_bytes"`
	ServicesTotal     int     `json:"services_total"`
	ServicesHealthy   int     `json:"services_healthy"`
	ContainersTotal   int     `json:"containers_total"`
	ContainersHealthy int     `json:"containers_healthy"`
	OSArch            string  `json:"os_arch"`
	Hostname          string  `json:"hostname"`
}

// HostSnapshotSource supplies sanitized host telemetry snapshots without coupling unit tests to a live gateway.
type HostSnapshotSource interface {
	FetchHostSnapshots(ctx context.Context) ([]HostSnapshot, error)
}

// ValidNodeID validates that nodeID is a safe 1..128-character identifier without path traversal segments.
func ValidNodeID(nodeID string) bool {
	return nodeIDPattern.MatchString(nodeID) && !strings.Contains(nodeID, "..")
}

// RunHostPoll fetches current host snapshots when HostSource is configured, persists new rows idempotently,
// executes daily 30-day UTC retention, and returns the number of newly inserted rows.
func (s *Service) RunHostPoll(ctx context.Context) (int, error) {
	if s.hostSource == nil {
		return 0, nil
	}
	s.hostMu.Lock()
	defer s.hostMu.Unlock()

	snapshots, err := s.hostSource.FetchHostSnapshots(ctx)
	if err != nil {
		return 0, err
	}

	inserted := 0
	for _, snap := range snapshots {
		if !ValidNodeID(snap.NodeID) {
			continue
		}
		added, insErr := s.store.InsertHostMetric(ctx, store.HostMetric{
			NodeID:            snap.NodeID,
			TS:                snap.TS,
			Online:            snap.Online,
			CPUPercent:        snap.CPUPercent,
			RAMPercent:        snap.RAMPercent,
			RAMUsedBytes:      snap.RAMUsedBytes,
			RAMTotalBytes:     snap.RAMTotalBytes,
			DiskPercent:       snap.DiskPercent,
			DiskUsedBytes:     snap.DiskUsedBytes,
			DiskTotalBytes:    snap.DiskTotalBytes,
			ServicesTotal:     snap.ServicesTotal,
			ServicesHealthy:   snap.ServicesHealthy,
			ContainersTotal:   snap.ContainersTotal,
			ContainersHealthy: snap.ContainersHealthy,
			OSArch:            snap.OSArch,
			Hostname:          snap.Hostname,
		})
		if insErr != nil {
			return inserted, insErr
		}
		if added {
			inserted++
		}
	}

	now := s.clock().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if s.lastHostRetention.IsZero() || !day.Equal(s.lastHostRetention) {
		if _, pruneErr := s.store.PruneHostMetricsBefore(ctx, stamp(now.Add(-30*24*time.Hour))); pruneErr != nil {
			return inserted, pruneErr
		}
		s.lastHostRetention = day
	}

	return inserted, nil
}

// LatestHosts returns the newest persisted telemetry row per node_id directly from SQLite,
// remaining readable even when HostSource is nil or the health module is disabled.
func (s *Service) LatestHosts(ctx context.Context) ([]HostMetric, error) {
	return s.store.ListLatestHostMetrics(ctx)
}

// HostMetrics returns up to limit (1..500) persisted telemetry rows for nodeID ordered newest-first.
func (s *Service) HostMetrics(ctx context.Context, nodeID string, limit int) ([]HostMetric, error) {
	if !ValidNodeID(nodeID) || limit < 1 || limit > MaxHostMetricsLimit {
		return nil, ErrInvalidInput
	}
	return s.store.ListHostMetrics(ctx, nodeID, limit)
}
