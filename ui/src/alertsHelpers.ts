import type {
  AlertChannelName,
  AlertIncident,
  AlertRule,
  AlertSeverity,
  AlertSilenceMatcher,
} from "./alertsApi.ts";
import type { TranslationKey } from "./i18n/en.ts";

export interface AlertRuleFormState {
  id: string;
  name: string;
  enabled: boolean;
  eventTypes: string;
  severities: AlertSeverity[];
  entityFilter: string;
  channels: AlertChannelName[];
  quietHoursEnabled: boolean;
  quietStart: string;
  quietEnd: string;
  quietBypassCritical: boolean;
}

export const EMPTY_ALERT_RULE_FORM: AlertRuleFormState = {
  id: "",
  name: "",
  enabled: true,
  eventTypes: "health.check.down, health.check.recovered",
  severities: ["critical", "warning"],
  entityFilter: "",
  channels: ["webhook"],
  quietHoursEnabled: false,
  quietStart: "22:00",
  quietEnd: "07:00",
  quietBypassCritical: true,
};

export interface AlertSilenceFormState {
  id: string;
  reason: string;
  startsAt: string;
  endsAt: string;
  ruleId: string;
  eventType: string;
  nodeId: string;
  monitorId: string;
  severity: "" | AlertSeverity;
}

export function defaultSilenceWindow(
  anchor: Date,
  hours = 2
): { startsAt: string; endsAt: string } {
  const startMs = anchor.getTime();
  return {
    startsAt: new Date(startMs).toISOString(),
    endsAt: new Date(startMs + hours * 3600_000).toISOString(),
  };
}

export const EMPTY_ALERT_SILENCE_FORM: AlertSilenceFormState = {
  id: "",
  reason: "",
  startsAt: "2026-12-17T12:00:00.000Z",
  endsAt: "2026-12-17T14:00:00.000Z",
  ruleId: "",
  eventType: "",
  nodeId: "",
  monitorId: "",
  severity: "",
};

export interface NtfyChannelFormState {
  url: string;
  topic: string;
  bearerToken: string;
  timeoutMs: string;
}

export interface WebhookChannelFormState {
  url: string;
  signingSecret: string;
  timeoutMs: string;
}

export interface SmtpChannelFormState {
  host: string;
  port: string;
  implicitTls: boolean;
  username: string;
  password: string;
  from: string;
  to: string;
  subject: string;
  timeoutMs: string;
}

export const EMPTY_NTFY_CHANNEL_FORM: NtfyChannelFormState = {
  url: "",
  topic: "",
  bearerToken: "",
  timeoutMs: "3000",
};

export const EMPTY_WEBHOOK_CHANNEL_FORM: WebhookChannelFormState = {
  url: "",
  signingSecret: "",
  timeoutMs: "3000",
};

export const EMPTY_SMTP_CHANNEL_FORM: SmtpChannelFormState = {
  host: "",
  port: "587",
  implicitTls: false,
  username: "",
  password: "",
  from: "",
  to: "",
  subject: "",
  timeoutMs: "5000",
};

export type PayloadResult =
  | { ok: true; payload: Record<string, unknown> }
  | { ok: false; errorKey: TranslationKey };

const SLUG_ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/;
const EVENT_TYPE_RE = /^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$/;
const ENTITY_SLUG_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const HHMM_RE = /^([01][0-9]|2[0-3]):([0-5][0-9])$/;
const HTTP_URL_RE = /^https?:\/\/[^\s]+$/;

function dedup<T>(items: readonly T[]): T[] {
  const seen = new Set<T>();
  const out: T[] = [];
  for (const item of items) {
    if (!seen.has(item)) {
      seen.add(item);
      out.push(item);
    }
  }
  return out;
}

function parseTimeoutMs(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const n = Number.parseInt(trimmed, 10);
  return n >= 1000 && n <= 10_000 ? n : null;
}

function isValidEntityFilter(raw: string): boolean {
  if (raw === "") return true;
  const colonIdx = raw.indexOf(":");
  if (colonIdx !== -1) {
    const kind = raw.slice(0, colonIdx);
    const val = raw.slice(colonIdx + 1);
    return (
      (kind === "monitor" || kind === "node" || kind === "tag") &&
      !val.includes(":") &&
      ENTITY_SLUG_RE.test(val)
    );
  }
  return ENTITY_SLUG_RE.test(raw);
}

/** Parses and validates comma/whitespace-separated event types, rejecting alerts.* loop topics (BB-075). */
export function parseAlertEventTypes(
  raw: string
): { ok: true; events: string[] } | { ok: false; errorKey: TranslationKey } {
  const tokens = dedup(raw.trim().split(/[\s,]+/).filter(Boolean));
  if (tokens.length === 0 || tokens.length > 32) {
    return { ok: false, errorKey: "alerts.err_invalid_events" };
  }
  for (const token of tokens) {
    if (token.startsWith("alerts.")) {
      return { ok: false, errorKey: "alerts.err_self_event_forbidden" };
    }
    if (token.length > 64 || !EVENT_TYPE_RE.test(token)) {
      return { ok: false, errorKey: "alerts.err_invalid_events" };
    }
  }
  return { ok: true, events: tokens };
}

/** Builds the POST or ID-immutable PATCH payload for /api/v2/alerts/rules. */
export function buildAlertRulePayload(
  form: AlertRuleFormState,
  mode: "create" | "edit"
): PayloadResult {
  const id = form.id.trim();
  if (mode === "create" && !SLUG_ID_RE.test(id)) {
    return { ok: false, errorKey: "alerts.err_invalid_id" };
  }
  const name = form.name.trim();
  if (name.length === 0 || name.length > 80) {
    return { ok: false, errorKey: "alerts.err_invalid_name" };
  }
  const parsedEvents = parseAlertEventTypes(form.eventTypes);
  if (!parsedEvents.ok) {
    return parsedEvents;
  }
  const entityFilter = form.entityFilter.trim();
  if (!isValidEntityFilter(entityFilter)) {
    return { ok: false, errorKey: "alerts.err_invalid_entity_filter" };
  }
  const payload: Record<string, unknown> = {
    name,
    enabled: form.enabled,
    event_types: parsedEvents.events,
    severities: dedup(form.severities),
    entity_filter: entityFilter,
    channels: dedup(form.channels),
  };
  if (mode === "create") {
    payload.id = id;
  }
  if (form.quietHoursEnabled) {
    const start = form.quietStart.trim();
    const end = form.quietEnd.trim();
    if (!HHMM_RE.test(start) || !HHMM_RE.test(end) || start === end) {
      return { ok: false, errorKey: "alerts.err_invalid_quiet_hours" };
    }
    const qh: Record<string, unknown> = { start, end };
    if (form.quietBypassCritical) {
      qh.bypass_severities = ["critical"];
    }
    payload.quiet_hours = qh;
  } else if (mode === "edit") {
    payload.quiet_hours = null;
  }
  return { ok: true, payload };
}

/** Maps a persisted AlertRule into editable form state. */
export function alertRuleToForm(rule: AlertRule): AlertRuleFormState {
  return {
    id: rule.id,
    name: rule.name,
    enabled: rule.enabled,
    eventTypes: rule.event_types.join(", "),
    severities: [...rule.severities],
    entityFilter: rule.entity_filter,
    channels: [...rule.channels],
    quietHoursEnabled: Boolean(rule.quiet_hours),
    quietStart: rule.quiet_hours?.start ?? "22:00",
    quietEnd: rule.quiet_hours?.end ?? "07:00",
    quietBypassCritical: rule.quiet_hours
      ? Boolean(rule.quiet_hours.bypass_severities?.includes("critical"))
      : true,
  };
}

/** Validates starts_at < ends_at and matcher scope and builds POST /api/v2/alerts/silences payload. */
export function buildAlertSilencePayload(form: AlertSilenceFormState): PayloadResult {
  const id = form.id.trim();
  if (!SLUG_ID_RE.test(id)) {
    return { ok: false, errorKey: "alerts.err_invalid_id" };
  }
  const reason = form.reason.trim();
  if (reason.length === 0 || reason.length > 160) {
    return { ok: false, errorKey: "alerts.err_invalid_reason" };
  }
  const startsDate = new Date(form.startsAt.trim());
  const endsDate = new Date(form.endsAt.trim());
  if (
    Number.isNaN(startsDate.getTime()) ||
    Number.isNaN(endsDate.getTime()) ||
    startsDate.getTime() >= endsDate.getTime()
  ) {
    return { ok: false, errorKey: "alerts.err_invalid_window" };
  }

  const ruleId = form.ruleId.trim();
  if (ruleId !== "" && !SLUG_ID_RE.test(ruleId)) {
    return { ok: false, errorKey: "alerts.err_invalid_id" };
  }
  const eventType = form.eventType.trim();
  if (eventType !== "") {
    if (eventType.startsWith("alerts.")) {
      return { ok: false, errorKey: "alerts.err_self_event_forbidden" };
    }
    if (eventType.length > 64 || !EVENT_TYPE_RE.test(eventType)) {
      return { ok: false, errorKey: "alerts.err_invalid_events" };
    }
  }
  const nodeId = form.nodeId.trim();
  const monitorId = form.monitorId.trim();
  for (const slug of [nodeId, monitorId]) {
    if (slug !== "" && (!ENTITY_SLUG_RE.test(slug) || slug.includes(":"))) {
      return { ok: false, errorKey: "alerts.err_invalid_entity_filter" };
    }
  }

  const matcher: Record<string, unknown> = {};
  if (ruleId !== "") matcher.rule_id = ruleId;
  if (eventType !== "") matcher.event_type = eventType;
  if (nodeId !== "") matcher.node_id = nodeId;
  if (monitorId !== "") matcher.monitor_id = monitorId;
  if (form.severity !== "") matcher.severity = form.severity;

  if (Object.keys(matcher).length === 0) {
    return { ok: false, errorKey: "alerts.err_empty_matcher" };
  }

  return {
    ok: true,
    payload: {
      id,
      reason,
      starts_at: startsDate.toISOString(),
      ends_at: endsDate.toISOString(),
      matcher,
    },
  };
}

/**
 * Builds the write-only PUT /api/v2/alerts/channels/<channel> payload.
 * Rejects accidental blank submissions and omits empty optional credentials.
 */
export function buildAlertChannelPayload(
  channel: "ntfy",
  form: NtfyChannelFormState
): PayloadResult;
export function buildAlertChannelPayload(
  channel: "webhook",
  form: WebhookChannelFormState
): PayloadResult;
export function buildAlertChannelPayload(
  channel: "smtp",
  form: SmtpChannelFormState
): PayloadResult;
export function buildAlertChannelPayload(
  channel: AlertChannelName,
  form: NtfyChannelFormState | WebhookChannelFormState | SmtpChannelFormState
): PayloadResult {
  const timeoutMs = parseTimeoutMs(form.timeoutMs);
  if (timeoutMs === null) {
    return { ok: false, errorKey: "alerts.err_channel_required" };
  }

  if (channel === "ntfy") {
    const f = form as NtfyChannelFormState;
    const url = f.url.trim();
    const topic = f.topic.trim();
    const token = f.bearerToken.trim();
    if (!HTTP_URL_RE.test(url) || /\s/.test(token)) {
      return { ok: false, errorKey: "alerts.err_channel_required" };
    }
    const payload: Record<string, unknown> = { url, timeout_ms: timeoutMs };
    if (topic !== "") payload.topic = topic;
    if (token !== "") payload.bearer_token = token;
    return { ok: true, payload };
  }

  if (channel === "webhook") {
    const f = form as WebhookChannelFormState;
    const url = f.url.trim();
    const secret = f.signingSecret.trim();
    if (!HTTP_URL_RE.test(url)) {
      return { ok: false, errorKey: "alerts.err_channel_required" };
    }
    const payload: Record<string, unknown> = { url, timeout_ms: timeoutMs };
    if (secret !== "") payload.signing_secret = secret;
    return { ok: true, payload };
  }

  const f = form as SmtpChannelFormState;
  const host = f.host.trim();
  const portRaw = f.port.trim();
  const port = /^\d+$/.test(portRaw) ? Number.parseInt(portRaw, 10) : 0;
  const from = f.from.trim();
  const to = dedup(f.to.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean));
  if (host === "" || port < 1 || port > 65535 || from === "" || to.length === 0) {
    return { ok: false, errorKey: "alerts.err_channel_required" };
  }
  const username = f.username.trim();
  const password = f.password;
  if ((username === "") !== (password === "")) {
    return { ok: false, errorKey: "alerts.err_smtp_auth_pair" };
  }
  const payload: Record<string, unknown> = {
    host,
    port,
    implicit_tls: f.implicitTls,
    from,
    to,
    timeout_ms: timeoutMs,
  };
  if (username !== "") {
    payload.username = username;
    payload.password = password;
  }
  const subject = f.subject.trim();
  if (subject !== "") {
    payload.subject = subject;
  }
  return { ok: true, payload };
}

export function badgeClassForAlertSeverity(severity: string): string {
  if (severity === "critical") return "syn-badge syn-badge-err";
  if (severity === "warning") return "syn-badge syn-badge-warn";
  return "syn-badge";
}

export function badgeClassForBriefingSeverity(severity: string): string {
  if (severity === "critical") return "syn-badge syn-badge-err";
  if (severity === "warning") return "syn-badge syn-badge-warn";
  if (severity === "ok") return "syn-badge syn-badge-ok";
  return "syn-badge";
}

export function badgeClassForIncidentState(state: string): string {
  if (state === "open") return "syn-badge syn-badge-err";
  if (state === "acknowledged") return "syn-badge syn-badge-warn";
  if (state === "resolved") return "syn-badge syn-badge-ok";
  return "syn-badge";
}

export function badgeClassForDeliveryStatus(status: string): string {
  if (status === "delivered") return "syn-badge syn-badge-ok";
  if (status === "queued") return "syn-badge syn-badge-warn";
  if (status === "failed") return "syn-badge syn-badge-err";
  return "syn-badge";
}

export function badgeClassForChannelConfigured(configured: boolean): string {
  return configured ? "syn-badge syn-badge-ok" : "syn-badge";
}

export function alertSeverityKey(severity: string): TranslationKey {
  if (severity === "critical") return "alerts.severity_critical";
  if (severity === "warning") return "alerts.severity_warning";
  if (severity === "ok") return "alerts.briefing_severity_ok";
  return "alerts.severity_info";
}

export function alertIncidentStateKey(state: string): TranslationKey {
  if (state === "acknowledged") return "alerts.state_acknowledged";
  if (state === "resolved") return "alerts.state_resolved";
  return "alerts.state_open";
}

export function alertDeliveryStatusKey(status: string): TranslationKey {
  if (status === "delivered") return "alerts.delivery_delivered";
  if (status === "queued") return "alerts.delivery_queued";
  return "alerts.delivery_failed";
}

export function alertChannelLabelKey(channel: AlertChannelName): TranslationKey {
  if (channel === "ntfy") return "alerts.channel_ntfy";
  if (channel === "smtp") return "alerts.channel_smtp";
  return "alerts.channel_webhook";
}

export function alertDeliveryErrorKey(errorClass: string | undefined): TranslationKey | null {
  if (!errorClass) return null;
  switch (errorClass) {
    case "invalid_target":
      return "alerts.derr_invalid_target";
    case "blocked_address":
      return "alerts.derr_blocked_address";
    case "timeout":
      return "alerts.derr_timeout";
    case "dns":
      return "alerts.derr_dns";
    case "tls":
      return "alerts.derr_tls";
    case "http_error":
      return "alerts.derr_http_error";
    case "smtp_error":
      return "alerts.derr_smtp_error";
    case "not_configured":
      return "alerts.derr_not_configured";
    case "module_unavailable":
      return "alerts.derr_module_unavailable";
    case "secret_error":
      return "alerts.derr_secret_error";
    default:
      return "alerts.derr_other";
  }
}

export function formatSilenceMatcher(matcher: AlertSilenceMatcher): string {
  const parts: string[] = [];
  if (matcher.rule_id) parts.push(`rule=${matcher.rule_id}`);
  if (matcher.event_type) parts.push(`event=${matcher.event_type}`);
  if (matcher.entity_id) parts.push(`entity=${matcher.entity_id}`);
  if (matcher.monitor_id) parts.push(`monitor=${matcher.monitor_id}`);
  if (matcher.node_id) parts.push(`node=${matcher.node_id}`);
  if (matcher.severity) parts.push(`severity=${matcher.severity}`);
  if (matcher.tags && matcher.tags.length > 0) parts.push(`tags=${matcher.tags.join(",")}`);
  return parts.length > 0 ? parts.join(" · ") : "—";
}

export function countOpenAlertIncidents(incidents: readonly AlertIncident[]): number {
  let count = 0;
  for (const inc of incidents) {
    if (inc.state === "open") count++;
  }
  return count;
}
