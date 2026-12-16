package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
)

// HostMetric represents one sanitized node and container telemetry snapshot persisted in SQLite.
// Raw remote_addr, secrets, and container environment/command details are never stored.
type HostMetric struct {
	ID                int64   `json:"id"`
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

const hostMetricColumns = `id, node_id, ts, online, cpu_percent, ram_percent, ram_used_bytes, ram_total_bytes,
	disk_percent, disk_used_bytes, disk_total_bytes, services_total, services_healthy,
	containers_total, containers_healthy, os_arch, hostname`

func parseStrictUTCRFC3339(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasSuffix(trimmed, "-00:00") {
		return "", errors.New("store: timestamp must be non-empty UTC RFC3339")
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return "", fmt.Errorf("store: invalid RFC3339 timestamp: %w", err)
	}
	if _, offset := parsed.Zone(); offset != 0 {
		return "", errors.New("store: timestamp must use UTC (Z or +00:00)")
	}
	return parsed.UTC().Format(time.RFC3339Nano), nil
}

func validatePercent(v float64) (float64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return 0, errors.New("store: percentage must be finite between 0 and 100")
	}
	if v == 0 {
		return 0, nil
	}
	return v, nil
}

// InsertHostMetric idempotently inserts a validated host metric row keyed by (node_id, ts).
// It returns (true, nil) when a new row is inserted and (false, nil) when (node_id, ts) already exists.
func (s *Store) InsertHostMetric(ctx context.Context, m HostMetric) (bool, error) {
	if strings.ContainsFunc(m.NodeID, unicode.IsControl) {
		return false, errors.New("store: node_id must not contain control characters")
	}
	nodeID := strings.TrimSpace(m.NodeID)
	if nodeID == "" {
		return false, errors.New("store: valid non-empty node_id is required")
	}
	ts, err := parseStrictUTCRFC3339(m.TS)
	if err != nil {
		return false, err
	}
	cpu, err := validatePercent(m.CPUPercent)
	if err != nil {
		return false, err
	}
	ram, err := validatePercent(m.RAMPercent)
	if err != nil {
		return false, err
	}
	disk, err := validatePercent(m.DiskPercent)
	if err != nil {
		return false, err
	}
	hasNegBytes := m.RAMUsedBytes < 0 || m.RAMTotalBytes < 0 || m.DiskUsedBytes < 0 || m.DiskTotalBytes < 0
	hasNegCounts := m.ServicesTotal < 0 || m.ServicesHealthy < 0 || m.ContainersTotal < 0 || m.ContainersHealthy < 0
	if hasNegBytes || hasNegCounts {
		return false, errors.New("store: byte and service/container counts must be non-negative")
	}
	if strings.ContainsFunc(m.OSArch, unicode.IsControl) || strings.ContainsFunc(m.Hostname, unicode.IsControl) {
		return false, errors.New("store: os_arch and hostname must not contain control characters")
	}
	osArch := strings.TrimSpace(m.OSArch)
	hostname := strings.TrimSpace(m.Hostname)
	onlineInt := 0
	if m.Online {
		onlineInt = 1
	}

	res, err := s.writer.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO health_host_metrics (
			node_id, ts, online, cpu_percent, ram_percent, ram_used_bytes, ram_total_bytes,
			disk_percent, disk_used_bytes, disk_total_bytes, services_total, services_healthy,
			containers_total, containers_healthy, os_arch, hostname
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nodeID,
		ts,
		onlineInt,
		cpu,
		ram,
		m.RAMUsedBytes,
		m.RAMTotalBytes,
		disk,
		m.DiskUsedBytes,
		m.DiskTotalBytes,
		m.ServicesTotal,
		m.ServicesHealthy,
		m.ContainersTotal,
		m.ContainersHealthy,
		osArch,
		hostname,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func scanHostMetric(row rowScanner) (HostMetric, error) {
	var m HostMetric
	var onlineInt int
	if err := row.Scan(
		&m.ID,
		&m.NodeID,
		&m.TS,
		&onlineInt,
		&m.CPUPercent,
		&m.RAMPercent,
		&m.RAMUsedBytes,
		&m.RAMTotalBytes,
		&m.DiskPercent,
		&m.DiskUsedBytes,
		&m.DiskTotalBytes,
		&m.ServicesTotal,
		&m.ServicesHealthy,
		&m.ContainersTotal,
		&m.ContainersHealthy,
		&m.OSArch,
		&m.Hostname,
	); err != nil {
		return HostMetric{}, err
	}
	m.Online = onlineInt != 0
	return m, nil
}

// ListLatestHostMetrics returns the single newest metric row per node_id by (ts DESC, id DESC),
// ordered deterministically by node_id ASC.
func (s *Store) ListLatestHostMetrics(ctx context.Context) ([]HostMetric, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`WITH ranked AS (
			SELECT `+hostMetricColumns+`,
			       ROW_NUMBER() OVER (PARTITION BY node_id ORDER BY julianday(ts) DESC, ts DESC, id DESC) AS rn
			FROM health_host_metrics
		)
		SELECT `+hostMetricColumns+`
		FROM ranked
		WHERE rn = 1
		ORDER BY node_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []HostMetric{}
	for rows.Next() {
		m, scanErr := scanHostMetric(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListHostMetrics returns up to limit (bounded to 1..500) host metric rows for nodeID ordered newest-first,
// matching the health_probe_samples convention in ListHealthSamples.
func (s *Store) ListHostMetrics(ctx context.Context, nodeID string, limit int) ([]HostMetric, error) {
	cleanNodeID := strings.TrimSpace(nodeID)
	if cleanNodeID == "" {
		return nil, errors.New("store: node_id is required")
	}
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+hostMetricColumns+`
		 FROM health_host_metrics
		 WHERE node_id = ?
		 ORDER BY julianday(ts) DESC, ts DESC, id DESC
		 LIMIT ?`,
		cleanNodeID,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []HostMetric{}
	for rows.Next() {
		m, scanErr := scanHostMetric(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PruneHostMetricsBefore deletes host metric rows strictly older than cutoffUTC, retaining the exact cutoff row.
func (s *Store) PruneHostMetricsBefore(ctx context.Context, cutoffUTC string) (int64, error) {
	cutoff, err := parseStrictUTCRFC3339(cutoffUTC)
	if err != nil {
		return 0, err
	}
	res, err := s.writer.ExecContext(
		ctx,
		`DELETE FROM health_host_metrics WHERE julianday(ts) < julianday(?)`,
		cutoff,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
