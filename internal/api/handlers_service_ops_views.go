package api

import (
	"encoding/json"
	"net/url"
	"strings"
)

// ServiceLinkView represents one sanitized service-mesh topology link capped to 100 items.
type ServiceLinkView struct {
	ID            string `json:"id"`
	FromServiceID string `json:"from_service_id"`
	ToServiceID   string `json:"to_service_id"`
	FromPort      int    `json:"from_port"`
	ToPort        int    `json:"to_port"`
	Protocol      string `json:"protocol"`
	Status        string `json:"status"`
	LastLatencyMS int64  `json:"last_latency_ms"`
	LastCheckedAt string `json:"last_checked_at"`
}

// CronJobView exposes sanitized cron-runbook metadata without raw shell command strings.
type CronJobView struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	CronExpression    string `json:"cron_expression"`
	NodeID            string `json:"node_id"`
	Enabled           bool   `json:"enabled"`
	CommandConfigured bool   `json:"command_configured"`
	LastRunAt         string `json:"last_run_at"`
	LastExitCode      int    `json:"last_exit_code"`
	LastDurationMS    int64  `json:"last_duration_ms"`
	LastOutput        string `json:"last_output"`
}

// GitStackView exposes sanitized GitOps stack metadata without credentials, start_command, or webhook hashes.
type GitStackView struct {
	StackID                string   `json:"stack_id"`
	Name                   string   `json:"name"`
	RepoURL                string   `json:"repo_url"`
	Branch                 string   `json:"branch"`
	NodeID                 string   `json:"node_id"`
	Port                   int      `json:"port"`
	Category               string   `json:"category"`
	ComposePath            string   `json:"compose_path"`
	InjectedSecretKeys     []string `json:"injected_secret_keys"`
	WebhookTokenConfigured bool     `json:"webhook_token_configured"`
	LastCommit             string   `json:"last_commit"`
	LastDeployedAt         string   `json:"last_deployed_at"`
	Status                 string   `json:"status"`
}

func parseSelfHealingBytes(trimmed []byte) (ServiceSelfHealingView, bool) {
	if trimmed[0] != '{' {
		return ServiceSelfHealingView{}, false
	}
	var raw struct {
		Policy struct {
			Enabled             *bool `json:"enabled"`
			MaxLatencyMS        *int  `json:"max_latency_ms"`
			FailureThreshold    *int  `json:"failure_threshold"`
			CooldownSeconds     *int  `json:"cooldown_seconds"`
			CaptureForensicLogs *bool `json:"capture_forensic_logs"`
			NotifyWatchdog      *bool `json:"notify_watchdog"`
		} `json:"policy"`
		Events []struct {
			ID           string   `json:"id"`
			ProjectID    string   `json:"project_id"`
			NodeID       string   `json:"node_id"`
			ServiceID    string   `json:"service_id"`
			ServiceName  string   `json:"service_name"`
			Port         int      `json:"port"`
			Trigger      string   `json:"trigger"`
			Status       string   `json:"status"`
			MTTRMS       int64    `json:"mttr_ms"`
			HTTPStatus   int      `json:"http_status"`
			LatencyMS    int64    `json:"latency_ms"`
			LogSnapshot  []string `json:"log_snapshot"`
			RunbookSteps []struct {
				Step      string `json:"step"`
				Detail    string `json:"detail"`
				ElapsedMS int64  `json:"elapsed_ms"`
			} `json:"runbook_steps"`
			Timestamp string `json:"timestamp"`
		} `json:"events"`
	}
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return ServiceSelfHealingView{}, false
	}

	view := defaultSelfHealingView()
	view.Policy.Enabled = boolOrDefault(raw.Policy.Enabled, true)
	view.Policy.CaptureForensicLogs = boolOrDefault(raw.Policy.CaptureForensicLogs, true)
	view.Policy.NotifyWatchdog = boolOrDefault(raw.Policy.NotifyWatchdog, true)
	if raw.Policy.MaxLatencyMS != nil && *raw.Policy.MaxLatencyMS > 0 {
		view.Policy.MaxLatencyMS = *raw.Policy.MaxLatencyMS
	}
	if raw.Policy.FailureThreshold != nil && *raw.Policy.FailureThreshold > 0 {
		view.Policy.FailureThreshold = *raw.Policy.FailureThreshold
	}
	if raw.Policy.CooldownSeconds != nil && *raw.Policy.CooldownSeconds >= 0 {
		view.Policy.CooldownSeconds = *raw.Policy.CooldownSeconds
	}

	limit := minInt(len(raw.Events), maxServiceOpsSelfHealEvents)
	view.Events = make([]SelfHealingEventView, 0, limit)
	for i := range limit {
		ev := raw.Events[i]
		logCap := minInt(len(ev.LogSnapshot), maxServiceOpsLogSnapshotLines)
		logs := make([]string, 0, logCap)
		for j := range logCap {
			logs = append(logs, scrubStage3Secrets(strings.TrimSpace(ev.LogSnapshot[j])))
		}
		steps := make([]SelfHealingStepView, 0, len(ev.RunbookSteps))
		for _, st := range ev.RunbookSteps {
			steps = append(steps, SelfHealingStepView{
				Step:      scrubStage3Secrets(strings.TrimSpace(st.Step)),
				Detail:    scrubStage3Secrets(strings.TrimSpace(st.Detail)),
				ElapsedMS: clampNonNegInt64(st.ElapsedMS),
			})
		}
		view.Events = append(view.Events, SelfHealingEventView{
			ID: strings.TrimSpace(ev.ID), ProjectID: strings.TrimSpace(ev.ProjectID),
			NodeID: strings.TrimSpace(ev.NodeID), ServiceID: strings.TrimSpace(ev.ServiceID),
			ServiceName: scrubStage3Secrets(strings.TrimSpace(ev.ServiceName)),
			Port:        clampPortOrZero(ev.Port), Trigger: strings.TrimSpace(ev.Trigger),
			Status: strings.TrimSpace(ev.Status), MTTRMS: clampNonNegInt64(ev.MTTRMS),
			HTTPStatus: ev.HTTPStatus, LatencyMS: clampNonNegInt64(ev.LatencyMS),
			LogSnapshot: logs, RunbookSteps: steps, Timestamp: strings.TrimSpace(ev.Timestamp),
		})
	}
	return view, true
}

func loadSanitizedServiceLinks(projDir string, okDir bool) (string, []ServiceLinkView) {
	return loadWithBackup(projDir, okDir, "ServiceLinks.json", func(trimmed []byte) ([]ServiceLinkView, bool) {
		if trimmed[0] != '[' {
			return nil, false
		}
		var raw []struct {
			ID            string `json:"id"`
			FromServiceID string `json:"from_service_id"`
			FromCamel     string `json:"fromServiceId"`
			ToServiceID   string `json:"to_service_id"`
			ToCamel       string `json:"toServiceId"`
			FromPort      int    `json:"from_port"`
			ToPort        int    `json:"to_port"`
			Protocol      string `json:"protocol"`
			Status        string `json:"status"`
			Healthy       *bool  `json:"healthy"`
			LastLatencyMS *int64 `json:"last_latency_ms"`
			LatencyMS     *int64 `json:"latency_ms"`
			LastCheckedAt string `json:"last_checked_at"`
			LastProbedAt  string `json:"last_probed_at"`
		}
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, false
		}
		limit := minInt(len(raw), maxServiceOpsCollectionItems)
		out := make([]ServiceLinkView, 0, limit)
		for i := range limit {
			it := raw[i]
			status := strings.TrimSpace(it.Status)
			if status == "" && it.Healthy != nil {
				if *it.Healthy {
					status = "healthy"
				} else {
					status = "unhealthy"
				}
			}
			var lat int64
			if it.LastLatencyMS != nil {
				lat = clampNonNegInt64(*it.LastLatencyMS)
			} else if it.LatencyMS != nil {
				lat = clampNonNegInt64(*it.LatencyMS)
			}
			out = append(out, ServiceLinkView{
				ID:            strings.TrimSpace(it.ID),
				FromServiceID: firstTrimmed(it.FromServiceID, it.FromCamel),
				ToServiceID:   firstTrimmed(it.ToServiceID, it.ToCamel),
				FromPort:      clampPortOrZero(it.FromPort),
				ToPort:        clampPortOrZero(it.ToPort),
				Protocol:      scrubStage3Secrets(strings.TrimSpace(it.Protocol)),
				Status:        status,
				LastLatencyMS: lat,
				LastCheckedAt: firstTrimmed(it.LastCheckedAt, it.LastProbedAt),
			})
		}
		return out, true
	}, []ServiceLinkView{})
}

func loadSanitizedCronJobs(projDir string, okDir bool) (string, []CronJobView) {
	return loadWithBackup(projDir, okDir, "CronJobs.json", func(trimmed []byte) ([]CronJobView, bool) {
		if trimmed[0] != '[' {
			return nil, false
		}
		var raw []struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			CronExpression string `json:"cron_expression"`
			NodeID         string `json:"node_id"`
			Command        string `json:"command"`
			Enabled        *bool  `json:"enabled"`
			LastRunAt      string `json:"last_run_at"`
			LastExitCode   int    `json:"last_exit_code"`
			LastDurationMS int64  `json:"last_duration_ms"`
			LastOutput     string `json:"last_output"`
		}
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, false
		}
		limit := minInt(len(raw), maxServiceOpsCollectionItems)
		out := make([]CronJobView, 0, limit)
		for i := range limit {
			it := raw[i]
			scrubbedOut := truncateRunes(scrubStage3Secrets(strings.TrimSpace(it.LastOutput)), maxCronLastOutputRunes)
			out = append(out, CronJobView{
				ID:                strings.TrimSpace(it.ID),
				Name:              scrubStage3Secrets(strings.TrimSpace(it.Name)),
				CronExpression:    strings.TrimSpace(it.CronExpression),
				NodeID:            strings.TrimSpace(it.NodeID),
				Enabled:           boolOrDefault(it.Enabled, true),
				CommandConfigured: strings.TrimSpace(it.Command) != "",
				LastRunAt:         strings.TrimSpace(it.LastRunAt),
				LastExitCode:      it.LastExitCode,
				LastDurationMS:    clampNonNegInt64(it.LastDurationMS),
				LastOutput:        scrubbedOut,
			})
		}
		return out, true
	}, []CronJobView{})
}

func loadSanitizedGitStacks(projDir string, okDir bool) (string, []GitStackView) {
	return loadWithBackup(projDir, okDir, "GitStacks.json", func(trimmed []byte) ([]GitStackView, bool) {
		if trimmed[0] != '[' {
			return nil, false
		}
		var raw []struct {
			StackID             string   `json:"stack_id"`
			Name                string   `json:"name"`
			RepoURL             string   `json:"repo_url"`
			Branch              string   `json:"branch"`
			NodeID              string   `json:"node_id"`
			Port                int      `json:"port"`
			Category            string   `json:"category"`
			ComposePath         string   `json:"compose_path"`
			InjectedSecretKeys  []string `json:"injected_secret_keys"`
			WebhookTokenSHA256  string   `json:"webhook_token_sha256"`
			WebhookTokenPreview string   `json:"webhook_token_preview"`
			LastCommit          string   `json:"last_commit"`
			LastDeployedAt      string   `json:"last_deployed_at"`
			Status              string   `json:"status"`
		}
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return nil, false
		}
		limit := minInt(len(raw), maxServiceOpsCollectionItems)
		out := make([]GitStackView, 0, limit)
		for i := range limit {
			it := raw[i]
			keys := make([]string, 0, len(it.InjectedSecretKeys))
			for _, k := range it.InjectedSecretKeys {
				cleanK := strings.TrimSpace(k)
				if cleanK != "" && !strings.ContainsAny(cleanK, "=\r\n ") {
					keys = append(keys, cleanK)
				}
			}
			out = append(out, GitStackView{
				StackID:                strings.TrimSpace(it.StackID),
				Name:                   scrubStage3Secrets(strings.TrimSpace(it.Name)),
				RepoURL:                sanitizeGitRepoURL(it.RepoURL),
				Branch:                 strings.TrimSpace(it.Branch),
				NodeID:                 strings.TrimSpace(it.NodeID),
				Port:                   clampPortOrZero(it.Port),
				Category:               strings.TrimSpace(it.Category),
				ComposePath:            strings.TrimSpace(it.ComposePath),
				InjectedSecretKeys:     keys,
				WebhookTokenConfigured: strings.TrimSpace(it.WebhookTokenSHA256) != "" || strings.TrimSpace(it.WebhookTokenPreview) != "",
				LastCommit:             strings.TrimSpace(it.LastCommit),
				LastDeployedAt:         strings.TrimSpace(it.LastDeployedAt),
				Status:                 strings.TrimSpace(it.Status),
			})
		}
		return out, true
	}, []GitStackView{})
}

func sanitizeGitRepoURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Host == "" {
			if scheme, rest, ok := strings.Cut(trimmed, "://"); ok {
				if _, afterAt, hasAt := strings.Cut(rest, "@"); hasAt {
					return scrubStage3Secrets(scheme + "://" + afterAt)
				}
			}
			return scrubStage3Secrets(trimmed)
		}
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.Fragment = ""
		return scrubStage3Secrets(parsed.String())
	}
	if beforeAt, afterAt, hasAt := strings.Cut(trimmed, "@"); hasAt && strings.Contains(beforeAt, ":") {
		return scrubStage3Secrets(afterAt)
	}
	return scrubStage3Secrets(trimmed)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func clampPortOrZero(p int) int {
	if p < 1 || p > 65535 {
		return 0
	}
	return p
}

func clampNonNegInt64(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func firstTrimmed(a, b string) string {
	if t := strings.TrimSpace(a); t != "" {
		return t
	}
	return strings.TrimSpace(b)
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}
