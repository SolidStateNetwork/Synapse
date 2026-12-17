// Package alertsvc owns Core persistence, Vault channel credentials, durable outbox
// transitions, and stateless modules/alerts IPC orchestration (ADR-028).
package alertsvc

import "time"

const (
	// ModuleName is the canonical module.v1 name for the alerts engine.
	ModuleName = "alerts"
	// ScopeAlerts is the dedicated Vault scope for encrypted alert channel configurations.
	ScopeAlerts = "alerts"
	// PurposeAlertChannels is the domain-separated HKDF-SHA256 Vault purpose for alert channels.
	PurposeAlertChannels = "module:alerts:channels"

	// MaxRules caps total persisted alert rules in SQLite.
	MaxRules = 200
	// MaxActiveSilences caps active/pending silences in SQLite.
	MaxActiveSilences = 100

	// DefaultCallTimeout bounds /v1/evaluate and /v1/briefing module IPC calls.
	DefaultCallTimeout = 5 * time.Second
	// DeliverTimeoutPad adds IPC headroom above the per-channel network timeout.
	DeliverTimeoutPad = 2 * time.Second

	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"

	BriefingSeverityOK       = "ok"
	BriefingSeverityWarning  = "warning"
	BriefingSeverityCritical = "critical"

	ChannelNtfy    = "ntfy"
	ChannelWebhook = "webhook"
	ChannelSMTP    = "smtp"

	EventHealthCheckDown           = "health.check.down"
	EventHealthCheckRecovered      = "health.check.recovered"
	EventHealthCertExpiring        = "health.cert.expiring"
	EventHealthNodeAnomaly         = "health.node.anomaly"
	EventBackupRunFailed           = "backup.run.failed"
	EventSecurityIntrusionDetected = "security.intrusion.detected"
	EventPanicLockdownTriggered    = "panic.lockdown.triggered"

	TopicIncidentOpened     = "alerts.incident.opened"
	TopicIncidentResolved   = "alerts.incident.resolved"
	TopicNotificationQueued = "alerts.notification.queued"

	ActionFire             = "fire"
	ActionResolve          = "resolve"
	ActionSuppressQuiet    = "suppress_quiet"
	ActionSuppressSilenced = "suppress_silenced"
	ActionEscalate         = "escalate"
	ActionNoop             = "noop"
)

// IncidentEventPayload is the clean-room outbox payload for alerts.incident.opened and alerts.incident.resolved.
type IncidentEventPayload struct {
	IncidentID int64  `json:"incident_id"`
	DedupKey   string `json:"dedup_key"`
	RuleID     string `json:"rule_id"`
	EventType  string `json:"event_type"`
	EntityID   string `json:"entity_id"`
	Severity   string `json:"severity"`
	State      string `json:"state"`
	Step       int    `json:"step"`
	Summary    string `json:"summary"`
	OccurredAt string `json:"occurred_at"`
}

// NotificationQueuedPayload is the clean-room outbox payload for alerts.notification.queued.
type NotificationQueuedPayload struct {
	IncidentID int64    `json:"incident_id"`
	DedupKey   string   `json:"dedup_key"`
	RuleID     string   `json:"rule_id"`
	Severity   string   `json:"severity"`
	Step       int      `json:"step"`
	Channels   []string `json:"channels"`
	QueuedAt   string   `json:"queued_at"`
}

// Local JSON wire DTOs mirror modules/alerts without cross-module Go package imports (N4, module.v1).

type wireEvalEvent struct {
	Type      string   `json:"type"`
	Severity  string   `json:"severity"`
	EntityID  string   `json:"entity_id,omitempty"`
	MonitorID string   `json:"monitor_id,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Resolved  bool     `json:"resolved,omitempty"`
}

type wireQuietHours struct {
	Start            string   `json:"start"`
	End              string   `json:"end"`
	BypassSeverities []string `json:"bypass_severities,omitempty"`
}

type wireEscalationStep struct {
	Step           int      `json:"step"`
	EscalateAfterS int64    `json:"escalate_after_s"`
	Channels       []string `json:"channels"`
}

type wireEvalRule struct {
	ID         string               `json:"id"`
	Enabled    *bool                `json:"enabled,omitempty"`
	EventTypes []string             `json:"event_types"`
	Severities []string             `json:"severities,omitempty"`
	MonitorIDs []string             `json:"monitor_ids,omitempty"`
	NodeIDs    []string             `json:"node_ids,omitempty"`
	Tags       []string             `json:"tags,omitempty"`
	Channels   []string             `json:"channels,omitempty"`
	QuietHours *wireQuietHours      `json:"quiet_hours,omitempty"`
	Escalation []wireEscalationStep `json:"escalation,omitempty"`
}

type wireSilenceMatcher struct {
	RuleID    string   `json:"rule_id,omitempty"`
	EventType string   `json:"event_type,omitempty"`
	EntityID  string   `json:"entity_id,omitempty"`
	MonitorID string   `json:"monitor_id,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Severity  string   `json:"severity,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

type wireSilence struct {
	ID       string             `json:"id"`
	StartsAt string             `json:"starts_at"`
	EndsAt   string             `json:"ends_at"`
	Matcher  wireSilenceMatcher `json:"matcher"`
}

type wireActiveIncident struct {
	RuleID       string `json:"rule_id"`
	DedupKey     string `json:"dedup_key"`
	OpenedAt     string `json:"opened_at"`
	Acknowledged bool   `json:"acknowledged,omitempty"`
	CurrentStep  int    `json:"current_step"`
}

type wireEvaluateRequest struct {
	Now             string               `json:"now,omitempty"`
	Event           wireEvalEvent        `json:"event"`
	Rules           []wireEvalRule       `json:"rules"`
	Silences        []wireSilence        `json:"silences,omitempty"`
	ActiveIncidents []wireActiveIncident `json:"active_incidents,omitempty"`
}

type wireDecision struct {
	RuleID   string   `json:"rule_id"`
	Action   string   `json:"action"`
	DedupKey string   `json:"dedup_key"`
	Severity string   `json:"severity"`
	Step     int      `json:"step"`
	Channels []string `json:"channels"`
	Reason   string   `json:"reason"`
}

type wireEvaluateResponse struct {
	OK        bool           `json:"ok"`
	Decisions []wireDecision `json:"decisions"`
}

type wireBriefingIncident struct {
	ID       string `json:"id"`
	RuleID   string `json:"rule_id,omitempty"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	OpenedAt string `json:"opened_at"`
}

type wireBriefingExpiringCert struct {
	MonitorID string `json:"monitor_id"`
	Name      string `json:"name,omitempty"`
	DaysLeft  int    `json:"days_left"`
	NotAfter  string `json:"not_after,omitempty"`
}

type wireBriefingSummaryInput struct {
	NodesTotal       int                        `json:"nodes_total"`
	NodesOnline      int                        `json:"nodes_online"`
	MonitorsTotal    int                        `json:"monitors_total"`
	MonitorsDown     int                        `json:"monitors_down"`
	MonitorsDegraded int                        `json:"monitors_degraded"`
	OpenIncidents    []wireBriefingIncident     `json:"open_incidents"`
	ExpiringCerts    []wireBriefingExpiringCert `json:"expiring_certs"`
	BackupFailures   int                        `json:"backup_failures"`
}

type wireBriefingRequest struct {
	GeneratedAt string                   `json:"generated_at,omitempty"`
	WindowHours int                      `json:"window_hours"`
	Summary     wireBriefingSummaryInput `json:"summary"`
}

type wireBriefingResponse struct {
	OK          bool   `json:"ok"`
	GeneratedAt string `json:"generated_at"`
	WindowHours int    `json:"window_hours"`
	Severity    string `json:"severity"`
	Subject     string `json:"subject"`
	TextBody    string `json:"text_body"`
	ContentHash string `json:"content_hash"`
}

type wireDeliverMessage struct {
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Severity string   `json:"severity"`
	DedupKey string   `json:"dedup_key,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

type wireDeliverRequest struct {
	Channel string             `json:"channel"`
	Message wireDeliverMessage `json:"message"`
	Ntfy    *NtfyConfig        `json:"ntfy,omitempty"`
	Webhook *WebhookConfig     `json:"webhook,omitempty"`
	SMTP    *SMTPConfig        `json:"smtp,omitempty"`
}

type wireDeliverResponse struct {
	OK         bool   `json:"ok"`
	Delivered  bool   `json:"delivered"`
	Channel    string `json:"channel"`
	StatusCode int    `json:"status_code"`
	ErrorClass string `json:"error_class"`
}
