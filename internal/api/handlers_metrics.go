package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
)

const maxMetricsTokenBytes = 4096

// MetricsCounts holds sanitized aggregate Go Core operational counters without secrets, targets, or IPs.
type MetricsCounts struct {
	ProjectsTotal          int `json:"projects_total"`
	NodesTotal             int `json:"nodes_total"`
	NodesOnline            int `json:"nodes_online"`
	ModulesTotal           int `json:"modules_total"`
	ModulesRunning         int `json:"modules_running"`
	JobsQueued             int `json:"jobs_queued"`
	JobsRunning            int `json:"jobs_running"`
	JobsFailed             int `json:"jobs_failed"`
	HealthMonitorsTotal    int `json:"health_monitors_total"`
	HealthMonitorsUp       int `json:"health_monitors_up"`
	HealthMonitorsDown     int `json:"health_monitors_down"`
	HealthMonitorsDegraded int `json:"health_monitors_degraded"`
	HealthIncidentsOpen    int `json:"health_incidents_open"`
	HealthHostsTotal       int `json:"health_hosts_total"`
	HealthHostsOnline      int `json:"health_hosts_online"`
	AuditEntriesTotal      int `json:"audit_entries_total"`
}

type metricsJSONResponse struct {
	OK          bool          `json:"ok"`
	Version     string        `json:"version"`
	GeneratedAt string        `json:"generated_at"`
	Counts      MetricsCounts `json:"counts"`
}

func (s *Server) resolveMetricsToken() string {
	if tok := strings.TrimSpace(s.deps.Config.MetricsToken); tok != "" {
		return tok
	}
	return strings.TrimSpace(s.deps.MetricsToken)
}

func (s *Server) handleMetricsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	expectedToken := s.resolveMetricsToken()
	if expectedToken == "" {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	candidate := extractMetricsTokenCandidate(r)
	hasValidToken := constantTimeMetricsTokenEqual(expectedToken, candidate)
	hasAdminSession := false
	if !hasValidToken && s.deps.Auth != nil {
		if sess, err := s.authenticateRequest(r); err == nil && sess != nil {
			hasAdminSession = auth.RequireRole(sess, auth.RoleAdmin) == nil
		}
	}
	if !hasValidToken && !hasAdminSession {
		writeError(w, http.StatusUnauthorized, "unauthorized metrics scrape")
		return
	}

	ver := strings.TrimSpace(s.deps.Version)
	if ver == "" {
		ver = CoreVersion
	}
	counts := s.collectMetricsCounts(r.Context())

	if wantsJSONMetrics(r) {
		writeJSON(w, http.StatusOK, metricsJSONResponse{
			OK:          true,
			Version:     ver,
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Counts:      counts,
		})
		return
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(formatPrometheusMetrics(ver, counts)))
}

func extractMetricsTokenCandidate(r *http.Request) string {
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) >= 7 && strings.EqualFold(authHdr[:7], "Bearer ") {
		bearer := strings.TrimSpace(authHdr[7:])
		if bearer != "" && !strings.HasPrefix(bearer, "syn_sess_") {
			return bearer
		}
	}
	if hdrTok := strings.TrimSpace(r.Header.Get("X-Synapse-Metrics-Token")); hdrTok != "" {
		return hdrTok
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func constantTimeMetricsTokenEqual(expected, candidate string) bool {
	if expected == "" || candidate == "" {
		return false
	}
	if len(expected) > maxMetricsTokenBytes || len(candidate) > maxMetricsTokenBytes {
		return false
	}
	expHash := sha256.Sum256([]byte(expected))
	candHash := sha256.Sum256([]byte(candidate))
	hashEq := subtle.ConstantTimeCompare(expHash[:], candHash[:])
	lenEq := subtle.ConstantTimeEq(int32(len(expected)), int32(len(candidate)))
	return (hashEq & lenEq) == 1
}

func wantsJSONMetrics(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "json") {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
}

func (s *Server) collectMetricsCounts(ctx context.Context) MetricsCounts {
	var c MetricsCounts

	// 1. Projects
	if s.deps.Projects != nil {
		if list, err := s.deps.Projects.List(ctx); err == nil {
			c.ProjectsTotal = len(list)
		}
	} else if s.deps.Store != nil {
		_ = s.deps.Store.ReaderDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM projects`).Scan(&c.ProjectsTotal)
	}

	// 2. Nodes (merge live NodeHub sessions with persisted SQLite inventory without double-counting)
	seenNodes := map[string]bool{}
	if s.deps.NodeHub != nil {
		for _, n := range s.deps.NodeHub.SnapshotNodes() {
			seenNodes[n.NodeID] = true
			c.NodesTotal++
			if n.Online {
				c.NodesOnline++
			}
		}
	}
	if s.deps.Store != nil {
		if stored, err := s.deps.Store.ListNodes(ctx); err == nil {
			for _, sn := range stored {
				if seenNodes[sn.NodeID] {
					continue
				}
				c.NodesTotal++
				if sn.Online {
					c.NodesOnline++
				}
			}
		}
	}

	// 3. Modules
	if s.deps.Modules != nil {
		mods := s.deps.Modules.ListModules(ctx)
		c.ModulesTotal = len(mods)
		for _, m := range mods {
			if isModuleRunningStatus(m.Status) {
				c.ModulesRunning++
			}
		}
	} else if s.deps.Store != nil {
		if mods, err := s.deps.Store.ListModuleStates(ctx); err == nil {
			c.ModulesTotal = len(mods)
			for _, m := range mods {
				if isModuleRunningStatus(m.Status) {
					c.ModulesRunning++
				}
			}
		}
	}

	// 4. Jobs
	if s.deps.Jobs != nil {
		if st, err := s.deps.Jobs.Stats(ctx); err == nil {
			c.JobsQueued = st.Queued
			c.JobsRunning = st.Leased
			c.JobsFailed = st.Failed + st.DeadLetter
		}
	}

	// 5. Health monitors, open incidents, and host telemetry
	if s.deps.Health != nil {
		if monitors, err := s.deps.Health.List(ctx); err == nil {
			c.HealthMonitorsTotal = len(monitors)
			for _, m := range monitors {
				switch m.State {
				case "up":
					c.HealthMonitorsUp++
				case "down":
					c.HealthMonitorsDown++
				case "degraded":
					c.HealthMonitorsDegraded++
				}
			}
		}
		if incidents, err := s.deps.Health.Incidents(ctx); err == nil {
			for _, inc := range incidents {
				if strings.TrimSpace(inc.ResolvedAt) == "" {
					c.HealthIncidentsOpen++
				}
			}
		}
		if hosts, err := s.deps.Health.LatestHosts(ctx); err == nil {
			c.HealthHostsTotal = len(hosts)
			for _, h := range hosts {
				if h.Online {
					c.HealthHostsOnline++
				}
			}
		}
	}

	// 6. Audit log entries
	if s.deps.Store != nil {
		_ = s.deps.Store.ReaderDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&c.AuditEntriesTotal)
	}

	return c
}

func isModuleRunningStatus(status string) bool {
	return status == modules.StatusHealthy || status == modules.StatusDegraded || status == "running"
}

func escapePrometheusLabelValue(v string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return replacer.Replace(v)
}

func formatPrometheusMetrics(version string, c MetricsCounts) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# HELP synapse_core_info Synapse Go Core build and version metadata\n")
	fmt.Fprintf(&sb, "# TYPE synapse_core_info gauge\n")
	fmt.Fprintf(&sb, "synapse_core_info{version=\"%s\"} 1\n", escapePrometheusLabelValue(version))

	type metricSpec struct {
		name string
		kind string
		help string
		val  int
	}
	specs := []metricSpec{
		{"synapse_projects_total", "gauge", "Number of registered projects in Go Core", c.ProjectsTotal},
		{"synapse_nodes_total", "gauge", "Total number of registered Axon nodes", c.NodesTotal},
		{"synapse_nodes_online", "gauge", "Number of currently online Axon nodes", c.NodesOnline},
		{"synapse_modules_total", "gauge", "Total number of registered module.v1 modules", c.ModulesTotal},
		{"synapse_modules_running", "gauge", "Number of currently running healthy or degraded module.v1 modules", c.ModulesRunning},
		{"synapse_jobs_queued", "gauge", "Number of queued background jobs awaiting execution", c.JobsQueued},
		{"synapse_jobs_running", "gauge", "Number of currently leased running background jobs", c.JobsRunning},
		{"synapse_jobs_failed", "gauge", "Number of failed or dead-lettered background jobs", c.JobsFailed},
		{"synapse_health_monitors_total", "gauge", "Total number of configured health monitors", c.HealthMonitorsTotal},
		{"synapse_health_monitors_up", "gauge", "Number of health monitors currently in up state", c.HealthMonitorsUp},
		{"synapse_health_monitors_down", "gauge", "Number of health monitors currently in down state", c.HealthMonitorsDown},
		{"synapse_health_monitors_degraded", "gauge", "Number of health monitors currently in degraded state", c.HealthMonitorsDegraded},
		{"synapse_health_incidents_open", "gauge", "Number of currently open unresolved health incidents", c.HealthIncidentsOpen},
		{"synapse_health_hosts_total", "gauge", "Total number of hosts with persisted telemetry snapshots", c.HealthHostsTotal},
		{"synapse_health_hosts_online", "gauge", "Number of hosts marked online in their latest telemetry snapshot", c.HealthHostsOnline},
		{"synapse_audit_entries_total", "counter", "Total number of hash-chained entries in SQLite audit_logs", c.AuditEntriesTotal},
	}
	for _, sp := range specs {
		fmt.Fprintf(&sb, "# HELP %s %s\n", sp.name, sp.help)
		fmt.Fprintf(&sb, "# TYPE %s %s\n", sp.name, sp.kind)
		fmt.Fprintf(&sb, "%s %d\n", sp.name, sp.val)
	}
	return sb.String()
}
