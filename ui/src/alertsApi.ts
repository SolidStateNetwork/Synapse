// Strict TypeScript wire contracts for /api/v2/alerts/* (ADR-028, BB-075; 0 any).

export type AlertSeverity = "info" | "warning" | "critical";
export type AlertChannelName = "ntfy" | "webhook" | "smtp";
export type AlertIncidentState = "open" | "acknowledged" | "resolved";
export type AlertDeliveryStatus = "queued" | "delivered" | "failed";
export type AlertBriefingSeverity = "ok" | "warning" | "critical";

export const ALERT_CHANNELS: readonly AlertChannelName[] = ["ntfy", "webhook", "smtp"] as const;
export const ALERT_SEVERITIES: readonly AlertSeverity[] = ["info", "warning", "critical"] as const;

export const CANONICAL_ALERT_EVENTS: readonly string[] = [
  "health.check.down",
  "health.check.recovered",
  "health.cert.expiring",
  "health.node.anomaly",
  "backup.run.failed",
  "security.intrusion.detected",
  "panic.lockdown.triggered",
] as const;

export interface AlertQuietHours {
  start: string;
  end: string;
  bypass_severities?: AlertSeverity[];
}

export interface AlertEscalationStep {
  step: number;
  escalate_after_s: number;
  channels: AlertChannelName[];
}

/** Sanitized rule representation returned by /api/v2/alerts/rules (never holds channel secrets). */
export interface AlertRule {
  id: string;
  name: string;
  enabled: boolean;
  event_types: string[];
  severities: AlertSeverity[];
  entity_filter: string;
  channels: AlertChannelName[];
  quiet_hours?: AlertQuietHours;
  escalation: AlertEscalationStep[];
  created_at: string;
  updated_at: string;
}

export interface AlertSilenceMatcher {
  rule_id?: string;
  event_type?: string;
  entity_id?: string;
  monitor_id?: string;
  node_id?: string;
  severity?: AlertSeverity;
  tags?: string[];
}

export interface AlertSilence {
  id: string;
  reason: string;
  matcher: AlertSilenceMatcher;
  starts_at: string;
  ends_at: string;
  created_by: string;
  created_at: string;
}

/** Secret-free channel status returned by GET/PUT /api/v2/alerts/channels* (credentials never echoed). */
export interface ChannelStatus {
  channel: AlertChannelName;
  configured: boolean;
  updated_at?: string;
}

export interface AlertIncident {
  id: number;
  dedup_key: string;
  rule_id: string;
  event_type: string;
  entity_id: string;
  severity: AlertSeverity;
  state: AlertIncidentState;
  step: number;
  summary: string;
  opened_at: string;
  acknowledged_at?: string;
  resolved_at?: string;
  updated_at: string;
}

export interface AlertDelivery {
  id: number;
  incident_id?: number;
  dedup_key: string;
  channel: AlertChannelName;
  status: AlertDeliveryStatus;
  status_code: number;
  error_class: string;
  attempted_at: string;
}

export interface AlertBriefing {
  id: number;
  generated_at: string;
  window_hours: number;
  severity: AlertBriefingSeverity;
  subject: string;
  text_body: string;
  content_hash: string;
  delivered: boolean;
}

export interface AlertRulesResponse {
  ok: boolean;
  mode: "shadow";
  rules: AlertRule[];
  module_available: boolean;
}

export interface AlertSilencesResponse {
  ok: boolean;
  mode: "shadow";
  silences: AlertSilence[];
}

export interface AlertChannelsResponse {
  ok: boolean;
  mode: "shadow";
  channels: ChannelStatus[];
}

export interface AlertIncidentsResponse {
  ok: boolean;
  mode: "shadow";
  incidents: AlertIncident[];
}

export interface AlertDeliveriesResponse {
  ok: boolean;
  mode: "shadow";
  deliveries: AlertDelivery[];
}

export interface AlertBriefingsResponse {
  ok: boolean;
  mode: "shadow";
  briefings: AlertBriefing[];
}

export interface AlertBriefingCreateResponse {
  ok: boolean;
  mode: "shadow";
  briefing: AlertBriefing;
}
