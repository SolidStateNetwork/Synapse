package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

const (
	defaultServiceOpsProjectID    = "default-project"
	maxServiceOpsFileBytes        = 2 << 20 // 2 MiB hard cap per legacy JSON / .bak file
	maxServiceOpsCollectionItems  = 100
	maxServiceOpsSelfHealEvents   = 50
	maxServiceOpsLogSnapshotLines = 100
	maxCronLastOutputRunes        = 240
	serviceOpsMutationDeferNote   = "method not allowed: mutating stack, deployment, and domain/edge operations remain deferred to P7 (stacks, deploy, edge); declarative firewall and pre-flight checkpoints run on /api/v2/firewall and /api/v2/checkpoints*, live log queries and host telemetry run on /api/v2/logs/* and /api/v2/health/hosts*"
)

// ServiceDomainView exposes sanitized read-only custom domain bindings from Domains.json.
type ServiceDomainView struct {
	ServiceID string `json:"service_id"`
	Port      int    `json:"port"`
	Domain    string `json:"domain"`
	AutoTLS   bool   `json:"auto_tls"`
	TLSStatus string `json:"tls_status"`
	UpdatedAt string `json:"updated_at"`
}

// SelfHealingPolicyView exposes read-only watchdog thresholds with safe defaults.
type SelfHealingPolicyView struct {
	Enabled             bool `json:"enabled"`
	MaxLatencyMS        int  `json:"max_latency_ms"`
	FailureThreshold    int  `json:"failure_threshold"`
	CooldownSeconds     int  `json:"cooldown_seconds"`
	CaptureForensicLogs bool `json:"capture_forensic_logs"`
	NotifyWatchdog      bool `json:"notify_watchdog"`
}

// SelfHealingStepView represents one secret-scrubbed runbook step inside a SelfHealingEventView.
type SelfHealingStepView struct {
	Step      string `json:"step"`
	Detail    string `json:"detail"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

// SelfHealingEventView represents one secret-scrubbed watchdog recovery event capped to 50 items.
type SelfHealingEventView struct {
	ID           string                `json:"id"`
	ProjectID    string                `json:"project_id"`
	NodeID       string                `json:"node_id"`
	ServiceID    string                `json:"service_id"`
	ServiceName  string                `json:"service_name"`
	Port         int                   `json:"port"`
	Trigger      string                `json:"trigger"`
	Status       string                `json:"status"`
	MTTRMS       int64                 `json:"mttr_ms"`
	HTTPStatus   int                   `json:"http_status"`
	LatencyMS    int64                 `json:"latency_ms"`
	LogSnapshot  []string              `json:"log_snapshot"`
	RunbookSteps []SelfHealingStepView `json:"runbook_steps"`
	Timestamp    string                `json:"timestamp"`
}

// ServiceSelfHealingView groups sanitized watchdog policy and scrubbed historical events.
type ServiceSelfHealingView struct {
	Policy SelfHealingPolicyView  `json:"policy"`
	Events []SelfHealingEventView `json:"events"`
}

// ServiceOpsSources reports whether each legacy state section came from "file", "backup", or "default".
type ServiceOpsSources struct {
	Domains      string `json:"domains"`
	SelfHealing  string `json:"self_healing"`
	ServiceLinks string `json:"service_links"`
	CronJobs     string `json:"cron_jobs"`
	GitStacks    string `json:"git_stacks"`
}

// ServiceOpsNativeEndpoints points callers to native Go Core Stage 2/3 live telemetry and log endpoints.
type ServiceOpsNativeEndpoints struct {
	LogsQuery      string `json:"logs_query"`
	HostMetrics    string `json:"host_metrics"`
	HealthMonitors string `json:"health_monitors"`
}

type serviceOpsReadOnlyResponse struct {
	OK              bool                         `json:"ok"`
	Mode            string                       `json:"mode"`
	ProjectID       string                       `json:"project_id"`
	Sources         ServiceOpsSources            `json:"sources"`
	Domains         map[string]ServiceDomainView `json:"domains"`
	SelfHealing     ServiceSelfHealingView       `json:"self_healing"`
	ServiceLinks    []ServiceLinkView            `json:"service_links"`
	CronJobs        []CronJobView                `json:"cron_jobs"`
	GitStacks       []GitStackView               `json:"git_stacks"`
	NativeEndpoints ServiceOpsNativeEndpoints    `json:"native_endpoints"`
}

func (s *Server) handleServiceOpsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.requireAuthenticated(w, r, "", s.handleServiceOpsReadOnly)
		return
	}
	if _, err := s.authenticateRequest(r); err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, serviceOpsMutationDeferNote)
}

func (s *Server) handleServiceOpsReadOnly(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	projectID := defaultServiceOpsProjectID
	if rawProj := r.URL.Query().Get("project_id"); rawProj != "" {
		if !alertsProjectIDPattern.MatchString(rawProj) || strings.Contains(rawProj, "..") {
			writeError(w, http.StatusBadRequest, "invalid project_id (expected ^[a-z0-9][a-z0-9-]{1,63}$)")
			return
		}
		projectID = rawProj
	}

	projDir, okDir := resolveContainedProjectDir(s.resolveDataDir(), projectID)
	domSrc, domains := loadSanitizedDomains(projDir, okDir)
	shSrc, selfHeal := loadSanitizedSelfHealing(projDir, okDir)
	lnkSrc, links := loadSanitizedServiceLinks(projDir, okDir)
	cronSrc, crons := loadSanitizedCronJobs(projDir, okDir)
	gitSrc, stacks := loadSanitizedGitStacks(projDir, okDir)

	writeJSON(w, http.StatusOK, serviceOpsReadOnlyResponse{
		OK:           true,
		Mode:         "read-only",
		ProjectID:    projectID,
		Sources:      ServiceOpsSources{Domains: domSrc, SelfHealing: shSrc, ServiceLinks: lnkSrc, CronJobs: cronSrc, GitStacks: gitSrc},
		Domains:      domains,
		SelfHealing:  selfHeal,
		ServiceLinks: links,
		CronJobs:     crons,
		GitStacks:    stacks,
		NativeEndpoints: ServiceOpsNativeEndpoints{
			LogsQuery:      "/api/v2/logs/query",
			HostMetrics:    "/api/v2/health/hosts",
			HealthMonitors: "/api/v2/health",
		},
	})
}

func resolveContainedProjectDir(dataDir, projectID string) (string, bool) {
	cleanBase := strings.TrimSpace(dataDir)
	if cleanBase == "" {
		return "", false
	}
	projectsRoot := filepath.Clean(filepath.Join(cleanBase, "projects"))
	projDir := filepath.Clean(filepath.Join(projectsRoot, projectID))
	rel, err := filepath.Rel(projectsRoot, projDir)
	if err != nil || rel != projectID || isSymlinkPath(projectsRoot) || isSymlinkPath(projDir) {
		return "", false
	}
	return projDir, true
}

func readBoundedRegularJSONBytes(filePath string) ([]byte, bool) {
	info, err := os.Lstat(filePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxServiceOpsFileBytes {
		return nil, false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	openInfo, err := f.Stat()
	if err != nil || !openInfo.Mode().IsRegular() || openInfo.Size() <= 0 || openInfo.Size() > maxServiceOpsFileBytes {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxServiceOpsFileBytes+1))
	if err != nil || len(raw) > maxServiceOpsFileBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, false
	}
	return trimmed, true
}

func loadWithBackup[T any](projDir string, okDir bool, fileName string, parse func([]byte) (T, bool), def T) (string, T) {
	if !okDir {
		return "default", def
	}
	primary := filepath.Join(projDir, fileName)
	if raw, ok := readBoundedRegularJSONBytes(primary); ok {
		if val, okParse := parse(raw); okParse {
			return "file", val
		}
	}
	if raw, ok := readBoundedRegularJSONBytes(primary + ".bak"); ok {
		if val, okParse := parse(raw); okParse {
			return "backup", val
		}
	}
	return "default", def
}

type rawDomainEntry struct {
	ServiceID string `json:"service_id"`
	Port      int    `json:"port"`
	Domain    string `json:"domain"`
	AutoTLS   bool   `json:"auto_tls"`
	TLSStatus string `json:"tls_status"`
	UpdatedAt string `json:"updated_at"`
}

func loadSanitizedDomains(projDir string, okDir bool) (string, map[string]ServiceDomainView) {
	return loadWithBackup(projDir, okDir, "Domains.json", parseDomainsBytes, map[string]ServiceDomainView{})
}

func parseDomainsBytes(trimmed []byte) (map[string]ServiceDomainView, bool) {
	var list []rawDomainEntry
	switch trimmed[0] {
	case '{':
		var m map[string]rawDomainEntry
		if err := json.Unmarshal(trimmed, &m); err != nil {
			return nil, false
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			entry := m[k]
			if strings.TrimSpace(entry.ServiceID) == "" {
				entry.ServiceID = k
			}
			list = append(list, entry)
		}
	case '[':
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, false
		}
	default:
		return nil, false
	}

	out := map[string]ServiceDomainView{}
	for _, d := range list {
		if len(out) >= maxServiceOpsCollectionItems {
			break
		}
		svcID := strings.TrimSpace(d.ServiceID)
		dom := strings.ToLower(strings.TrimSpace(scrubStage3Secrets(d.Domain)))
		if svcID == "" || dom == "" || d.Port < 1 || d.Port > 65535 {
			continue
		}
		tlsStatus := "LOCAL_PROXY"
		if strings.TrimSpace(d.TLSStatus) == "ISSUED_AUTO_TLS" || (strings.TrimSpace(d.TLSStatus) == "" && d.AutoTLS) {
			tlsStatus = "ISSUED_AUTO_TLS"
		}
		out[svcID] = ServiceDomainView{
			ServiceID: svcID,
			Port:      d.Port,
			Domain:    dom,
			AutoTLS:   d.AutoTLS,
			TLSStatus: tlsStatus,
			UpdatedAt: strings.TrimSpace(d.UpdatedAt),
		}
	}
	return out, true
}

func defaultSelfHealingView() ServiceSelfHealingView {
	return ServiceSelfHealingView{
		Policy: SelfHealingPolicyView{
			Enabled: true, MaxLatencyMS: 1500, FailureThreshold: 2, CooldownSeconds: 10,
			CaptureForensicLogs: true, NotifyWatchdog: true,
		},
		Events: []SelfHealingEventView{},
	}
}

func loadSanitizedSelfHealing(projDir string, okDir bool) (string, ServiceSelfHealingView) {
	return loadWithBackup(projDir, okDir, "SelfHealing.json", parseSelfHealingBytes, defaultSelfHealingView())
}
