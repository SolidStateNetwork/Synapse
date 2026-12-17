package api

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
)

const (
	defaultAlertsProjectID  = "default-project"
	defaultAlertThreshold   = 85
	maxAlertsFileBytes      = 2 << 20 // 2 MiB hard cap on legacy Alerts.json / Alerts.json.bak reads
	maxReturnedAlertEvents  = 100
	alertsMutationDeferNote = "method not allowed: mutating alert endpoints remain deferred to P4 (TS-to-Go Stage 3)"
)

var alertsProjectIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

// AlertsConfigView exposes strictly secret-redacted alert configuration flags and thresholds.
// Plaintext telegram_bot_token, telegram_chat_id, discord_webhook_url, and webhook_url are never serialized.
type AlertsConfigView struct {
	Enabled                     bool    `json:"enabled"`
	TelegramEnabled             bool    `json:"telegram_enabled"`
	TelegramBotTokenConfigured  bool    `json:"telegram_bot_token_configured"`
	TelegramChatIDConfigured    bool    `json:"telegram_chat_id_configured"`
	DiscordEnabled              bool    `json:"discord_enabled"`
	DiscordWebhookURLConfigured bool    `json:"discord_webhook_url_configured"`
	WebhookEnabled              bool    `json:"webhook_enabled"`
	WebhookURLConfigured        bool    `json:"webhook_url_configured"`
	CPUThreshold                float64 `json:"cpu_threshold"`
	RAMThreshold                float64 `json:"ram_threshold"`
	DiskThreshold               float64 `json:"disk_threshold"`
	AlertOnServiceDown          bool    `json:"alert_on_service_down"`
	AlertOnPeerOffline          bool    `json:"alert_on_peer_offline"`
	AutoHealServices            bool    `json:"auto_heal_services"`
	UpdatedAt                   string  `json:"updated_at"`
}

// AlertEventView represents one sanitized alert history entry capped to the latest 100 events.
type AlertEventView struct {
	ID           string   `json:"id"`
	Timestamp    string   `json:"timestamp"`
	Severity     string   `json:"severity"`
	Title        string   `json:"title"`
	Message      string   `json:"message"`
	NodeID       string   `json:"node_id"`
	ServiceID    string   `json:"service_id"`
	DispatchedTo []string `json:"dispatched_to"`
	AutoHealed   bool     `json:"auto_healed"`
}

type alertsReadOnlyResponse struct {
	OK              bool                 `json:"ok"`
	Mode            string               `json:"mode"`
	ProjectID       string               `json:"project_id"`
	Source          string               `json:"source"`
	Config          AlertsConfigView     `json:"config"`
	Events          []AlertEventView     `json:"events"`
	HealthIncidents []healthsvc.Incident `json:"health_incidents"`
}

type rawLegacyAlertEvent struct {
	ID           string   `json:"id"`
	Timestamp    string   `json:"timestamp"`
	Severity     string   `json:"severity"`
	Title        string   `json:"title"`
	Message      string   `json:"message"`
	NodeID       string   `json:"node_id"`
	ServiceID    string   `json:"service_id"`
	DispatchedTo []string `json:"dispatched_to"`
	AutoHealed   bool     `json:"auto_healed"`
}

type rawLegacyAlertsFile struct {
	Enabled            *bool                 `json:"enabled"`
	TelegramEnabled    bool                  `json:"telegram_enabled"`
	TelegramBotToken   string                `json:"telegram_bot_token"`
	TelegramChatID     string                `json:"telegram_chat_id"`
	DiscordEnabled     bool                  `json:"discord_enabled"`
	DiscordWebhookURL  string                `json:"discord_webhook_url"`
	WebhookEnabled     bool                  `json:"webhook_enabled"`
	WebhookURL         string                `json:"webhook_url"`
	CPUThreshold       *float64              `json:"cpu_threshold"`
	RAMThreshold       *float64              `json:"ram_threshold"`
	DiskThreshold      *float64              `json:"disk_threshold"`
	AlertOnServiceDown *bool                 `json:"alert_on_service_down"`
	AlertOnPeerOffline *bool                 `json:"alert_on_peer_offline"`
	AutoHealServices   *bool                 `json:"auto_heal_services"`
	Events             []rawLegacyAlertEvent `json:"events"`
	UpdatedAt          string                `json:"updated_at"`
}

func (s *Server) resolveDataDir() string {
	if dir := strings.TrimSpace(s.deps.Config.DataDir); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(s.deps.DataDir); dir != "" {
		return dir
	}
	if s.deps.Store != nil && s.deps.Store.DBPath() != ":memory:" {
		return strings.TrimSpace(s.deps.Store.DataDir())
	}
	return ""
}

func (s *Server) handleAlertsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.requireAuthenticated(w, r, "", s.handleAlertsReadOnly)
		return
	}
	if _, err := s.authenticateRequest(r); err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, alertsMutationDeferNote)
}

func (s *Server) handleAlertsReadOnly(w http.ResponseWriter, r *http.Request, _ *auth.AuthenticatedSession) {
	projectID := defaultAlertsProjectID
	if rawProj := r.URL.Query().Get("project_id"); rawProj != "" {
		if !alertsProjectIDPattern.MatchString(rawProj) || strings.Contains(rawProj, "..") {
			writeError(w, http.StatusBadRequest, "invalid project_id (expected ^[a-z0-9][a-z0-9-]{1,63}$)")
			return
		}
		projectID = rawProj
	}

	source, cfgView, eventsView := loadSanitizedProjectAlerts(s.resolveDataDir(), projectID)

	healthIncidents := []healthsvc.Incident{}
	if s.deps.Health != nil {
		inc, err := s.deps.Health.Incidents(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query health incidents")
			return
		}
		if len(inc) > 0 {
			healthIncidents = inc
		}
	}

	writeJSON(w, http.StatusOK, alertsReadOnlyResponse{
		OK:              true,
		Mode:            "read-only",
		ProjectID:       projectID,
		Source:          source,
		Config:          cfgView,
		Events:          eventsView,
		HealthIncidents: healthIncidents,
	})
}

func defaultAlertsConfigView() AlertsConfigView {
	return AlertsConfigView{
		Enabled:            true,
		CPUThreshold:       defaultAlertThreshold,
		RAMThreshold:       defaultAlertThreshold,
		DiskThreshold:      defaultAlertThreshold,
		AlertOnServiceDown: true,
		AlertOnPeerOffline: true,
		AutoHealServices:   true,
	}
}

func loadSanitizedProjectAlerts(dataDir, projectID string) (string, AlertsConfigView, []AlertEventView) {
	cleanBase := strings.TrimSpace(dataDir)
	if cleanBase == "" {
		return "default", defaultAlertsConfigView(), []AlertEventView{}
	}

	projectsRoot := filepath.Clean(filepath.Join(cleanBase, "projects"))
	projDir := filepath.Clean(filepath.Join(projectsRoot, projectID))
	rel, relErr := filepath.Rel(projectsRoot, projDir)
	if relErr != nil || rel != projectID || isSymlinkPath(projectsRoot) || isSymlinkPath(projDir) {
		return "default", defaultAlertsConfigView(), []AlertEventView{}
	}

	primaryPath := filepath.Join(projDir, "Alerts.json")
	if parsed, ok := readBoundedAlertsJSON(primaryPath); ok {
		cfg, evts := sanitizeLegacyAlerts(parsed)
		return "file", cfg, evts
	}

	backupPath := primaryPath + ".bak"
	if parsed, ok := readBoundedAlertsJSON(backupPath); ok {
		cfg, evts := sanitizeLegacyAlerts(parsed)
		return "backup", cfg, evts
	}

	return "default", defaultAlertsConfigView(), []AlertEventView{}
}

func isSymlinkPath(p string) bool {
	info, err := os.Lstat(p)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func readBoundedAlertsJSON(filePath string) (*rawLegacyAlertsFile, bool) {
	info, err := os.Lstat(filePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxAlertsFileBytes {
		return nil, false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	openInfo, err := f.Stat()
	if err != nil || !openInfo.Mode().IsRegular() || openInfo.Size() <= 0 || openInfo.Size() > maxAlertsFileBytes {
		return nil, false
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxAlertsFileBytes+1))
	if err != nil || len(raw) > maxAlertsFileBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}

	var parsed rawLegacyAlertsFile
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return nil, false
	}
	return &parsed, true
}

func sanitizeLegacyAlerts(raw *rawLegacyAlertsFile) (AlertsConfigView, []AlertEventView) {
	botToken := strings.TrimSpace(raw.TelegramBotToken)
	chatID := strings.TrimSpace(raw.TelegramChatID)
	discordURL := strings.TrimSpace(raw.DiscordWebhookURL)
	webhookURL := strings.TrimSpace(raw.WebhookURL)

	cfg := AlertsConfigView{
		Enabled:                     boolOrDefault(raw.Enabled, true),
		TelegramEnabled:             raw.TelegramEnabled,
		TelegramBotTokenConfigured:  botToken != "",
		TelegramChatIDConfigured:    chatID != "",
		DiscordEnabled:              raw.DiscordEnabled,
		DiscordWebhookURLConfigured: discordURL != "",
		WebhookEnabled:              raw.WebhookEnabled,
		WebhookURLConfigured:        webhookURL != "",
		CPUThreshold:                thresholdOrDefault(raw.CPUThreshold),
		RAMThreshold:                thresholdOrDefault(raw.RAMThreshold),
		DiskThreshold:               thresholdOrDefault(raw.DiskThreshold),
		AlertOnServiceDown:          boolOrDefault(raw.AlertOnServiceDown, true),
		AlertOnPeerOffline:          boolOrDefault(raw.AlertOnPeerOffline, true),
		AutoHealServices:            boolOrDefault(raw.AutoHealServices, true),
		UpdatedAt:                   strings.TrimSpace(raw.UpdatedAt),
	}

	var secrets []string
	for _, candidate := range []string{botToken, chatID, discordURL, webhookURL} {
		if candidate != "" {
			secrets = append(secrets, candidate)
		}
	}

	limit := len(raw.Events)
	if limit > maxReturnedAlertEvents {
		limit = maxReturnedAlertEvents
	}
	events := make([]AlertEventView, 0, limit)
	for i := range limit {
		ev := raw.Events[i]
		dispatched := make([]string, 0, len(ev.DispatchedTo))
		for _, target := range ev.DispatchedTo {
			dispatched = append(dispatched, scrubSecretSubstrings(strings.TrimSpace(target), secrets))
		}
		events = append(events, AlertEventView{
			ID:           strings.TrimSpace(ev.ID),
			Timestamp:    strings.TrimSpace(ev.Timestamp),
			Severity:     strings.TrimSpace(ev.Severity),
			Title:        scrubSecretSubstrings(strings.TrimSpace(ev.Title), secrets),
			Message:      scrubSecretSubstrings(strings.TrimSpace(ev.Message), secrets),
			NodeID:       strings.TrimSpace(ev.NodeID),
			ServiceID:    strings.TrimSpace(ev.ServiceID),
			DispatchedTo: dispatched,
			AutoHealed:   ev.AutoHealed,
		})
	}
	return cfg, events
}

func scrubSecretSubstrings(val string, secrets []string) string {
	if val == "" || len(secrets) == 0 {
		return val
	}
	out := val
	for _, sec := range secrets {
		if sec != "" && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}

func boolOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}

func thresholdOrDefault(ptr *float64) float64 {
	if ptr == nil {
		return defaultAlertThreshold
	}
	v := *ptr
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return defaultAlertThreshold
	}
	return v
}
