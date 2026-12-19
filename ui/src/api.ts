export const API_V2_BASE = "/api/v2";
export const CSRF_HEADER = "X-CSRF-Token";

export interface PublicUser {
  id: string;
  username: string;
  role: "admin" | "operator";
  totp_enabled: boolean;
}

export interface AuthStatusResponse {
  ok: boolean;
  setup_required: boolean;
  authenticated: boolean;
  user?: PublicUser;
  csrf_token?: string;
  expires_at?: string;
  error?: string;
}

export interface AuthSessionResponse {
  ok: boolean;
  user: PublicUser;
  csrf_token: string;
  expires_at: string;
  error?: string;
}

export interface TOTPEnrollResponse {
  ok: boolean;
  secret: string;
  otpauth_uri: string;
  error?: string;
}

export interface TOTPVerifyResponse {
  ok: boolean;
  recovery_codes: string[];
  error?: string;
}

export interface NodeSummary {
  node_id: string;
  tier: string;
  remote_addr: string;
  online: boolean;
}

export interface ModuleUIEntry {
  id: string;
  title: string;
  route: string;
  category?: string;
}

export interface ModuleStatusRecord {
  name: string;
  tenant_id: string;
  enabled: boolean;
  status: string;
  version: string;
  contract_version: string;
  transport: string;
  endpoint: string;
  pid: number;
  rights: string[];
  ui_entries: ModuleUIEntry[];
  restart_count: number;
  circuit_state: string;
  last_error?: string;
  last_heartbeat_at?: string;
  started_at?: string;
}

export interface AuditIntegrityReport {
  valid: boolean;
  total_entries: number;
  head_hash: string;
  last_hash: string;
  broken_at_seq?: number;
  error?: string;
}

export interface AuditEntry {
  seq: number;
  timestamp: string;
  actor: string;
  action: string;
  target?: string;
  status: string;
  summary: string;
  prev_hash: string;
  entry_hash: string;
}

export interface JobRecord {
  id: string;
  queue: string;
  kind: string;
  status: string;
  attempts: number;
  max_attempts: number;
  lease_owner?: string;
  last_error?: string;
  created_at: string;
}

export interface JobStats {
  total: number;
  queued: number;
  leased: number;
  succeeded: number;
  failed: number;
  dead_letter: number;
}

export interface ProjectRecord {
  id: string;
  name: string;
  description: string;
  source: "native" | "legacy";
  created_at: string;
  updated_at: string;
}

export type AutonomyTierID =
  | "TIER_1_UNLEASHED"
  | "TIER_2_WORKSPACE_JAIL"
  | "TIER_3_SUPERVISED";

export interface IssuedTokenResponse {
  ok: boolean;
  token: string;
  project_id: string;
  tier: AutonomyTierID;
  expires_at: string;
  enrollment_notice: string;
}

export type WidgetState = "unknown" | "online" | "offline" | "degraded";
export type WidgetCheckKind = "none" | "http" | "api";
export type WidgetOpenMode = "new_tab" | "same_tab";
export type WidgetAuthHint = "none" | "vpn" | "sso" | "login";

export interface WidgetStatusCheck {
  kind: WidgetCheckKind;
  url?: string;
  expected_status: number;
  timeout_ms: number;
  interval_s: number;
}

export interface WidgetStatus {
  state: WidgetState;
  http_status: number;
  latency_ms: number;
  error_class?: string;
  checked_at?: string;
  last_change_at?: string;
  last_known_state?: WidgetState;
  note?: string;
}

export interface WidgetItem {
  id: string;
  title: string;
  url: string;
  icon: string;
  category: string;
  sort_order: number;
  open_mode: WidgetOpenMode;
  auth_hint: WidgetAuthHint;
  roles: Array<"admin" | "operator">;
  status_check: WidgetStatusCheck;
  status: WidgetStatus;
  created_at: string;
  updated_at: string;
}

export type StatusState =
  | "operational"
  | "degraded"
  | "partial_outage"
  | "major_outage"
  | "maintenance"
  | "unknown";
export type StatusSourceKind = "manual" | "widget" | "health";

export interface StatusPage {
  id: string;
  slug: string;
  title: string;
  component_count: number;
  created_at: string;
  updated_at: string;
}

export interface StatusComponent {
  id: string;
  name: string;
  sort_order: number;
  source_kind: StatusSourceKind;
  source_ref?: string;
  manual_state: StatusState;
  observed_state: StatusState;
  observed_at?: string;
  state: StatusState;
  updated_at: string;
}

export interface StatusIncident {
  id: string;
  title: string;
  body: string;
  severity: "minor" | "major" | "maintenance";
  state: "open" | "resolved";
  started_at: string;
  resolved_at: string;
}

export interface StatusSnapshot {
  slug: string;
  title: string;
  overall: StatusState;
  components: Array<{
    id: string; name: string; state: StatusState;
    uptime?: Array<{ date: string; ratio: number | null }>;
    uptime_30d?: number | null;
  }>;
  incidents: StatusIncident[];
  generated_at: string;
  content_hash: string;
}

export interface StatusPageDetailResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  page: StatusPage;
  components: StatusComponent[];
  incidents: StatusIncident[];
}

export type HealthMonitorKind = "http" | "tcp" | "tls";
export type HealthProbeState = "up" | "down" | "degraded" | "unknown";

export interface HealthObservation {
  state: HealthProbeState;
  consecutive_failures: number;
  consecutive_successes: number;
  checked_at: string;
  last_change_at: string;
}

export interface HealthSample {
  id: number;
  monitor_id: string;
  ts: string;
  state: HealthProbeState;
  latency_ms: number;
  http_status: number;
  error_class: string;
  cert_days_left?: number;
  not_after?: string;
}

/** Sanitized monitor view returned by /api/v2/health/monitors (target and tenant_id omitted). */
export interface HealthMonitor {
  id: string;
  name: string;
  kind: HealthMonitorKind;
  expected_status: number;
  timeout_ms: number;
  interval_s: number;
  failure_threshold: number;
  recovery_threshold: number;
  cert_warn_days: number[];
  enabled: boolean;
  created_at: string;
  updated_at: string;
  state: HealthProbeState;
  observation: HealthObservation;
  last_sample?: HealthSample;
  availability_24h: number | null;
}

export interface HealthIncident {
  id: string;
  monitor_id: string;
  started_at: string;
  resolved_at: string;
  last_error_class: string;
}

export interface HealthRefreshResponse {
  ok: boolean;
  mode: "shadow";
  probed: number;
  coalesced: boolean;
}

export interface HealthHostMetric {
  id: number;
  node_id: string;
  ts: string;
  online: boolean;
  cpu_percent: number;
  ram_percent: number;
  ram_used_bytes: number;
  ram_total_bytes: number;
  disk_percent: number;
  disk_used_bytes: number;
  disk_total_bytes: number;
  services_total: number;
  services_healthy: number;
  containers_total: number;
  containers_healthy: number;
  os_arch: string;
  hostname: string;
}

export interface HealthHostsResponse {
  ok: boolean;
  mode: "shadow";
  hosts: HealthHostMetric[];
  module_available: boolean;
}

export interface HealthHostMetricsResponse {
  ok: boolean;
  mode: "shadow";
  node_id: string;
  metrics: HealthHostMetric[];
}

export class ApiV2Error extends Error {
  readonly status: number;
  readonly serverError?: string;
  readonly isNetworkError: boolean;

  constructor(
    message: string,
    opts: { status: number; serverError?: string; isNetworkError?: boolean }
  ) {
    super(message);
    this.name = "ApiV2Error";
    this.status = opts.status;
    this.serverError = opts.serverError;
    this.isNetworkError = Boolean(opts.isNetworkError);
  }
}

export type FetchLike = (input: string, init?: RequestInit) => Promise<Response>;

export function assertApiV2Path(subPath: string): string {
  const normalized = subPath.startsWith("/") ? subPath : `/${subPath}`;
  if (normalized.startsWith(`${API_V2_BASE}/`)) {
    return normalized;
  }
  return `${API_V2_BASE}${normalized}`;
}

export async function requestApiV2<T>(
  subPath: string,
  options: {
    method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
    csrfToken?: string;
    body?: Record<string, unknown> | ReadonlyArray<unknown>;
    fetchImpl?: FetchLike;
  } = {}
): Promise<T> {
  const url = assertApiV2Path(subPath);
  const method = options.method ?? "GET";
  const headers: Record<string, string> = {
    Accept: "application/json",
  };
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  if (method !== "GET" && options.csrfToken) {
    headers[CSRF_HEADER] = options.csrfToken;
  }

  const doFetch: FetchLike = options.fetchImpl ?? ((u, i) => fetch(u, i));
  let res: Response;
  try {
    res = await doFetch(url, {
      method,
      credentials: "same-origin",
      headers,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    });
  } catch (err) {
    throw new ApiV2Error(
      err instanceof Error ? err.message : "Network request failed",
      { status: 0, isNetworkError: true }
    );
  }

  const payload = (await res.json().catch(() => ({ ok: false, error: `HTTP ${res.status}` }))) as {
    ok?: boolean;
    error?: string;
  } & T;

  if (!res.ok || payload.ok === false) {
    throw new ApiV2Error(payload.error || `Request failed with HTTP ${res.status}`, {
      status: res.status,
      serverError: payload.error,
    });
  }
  return payload;
}

export function badgeClassForStatus(status: string): string {
  switch (status) {
    case "healthy":
    case "ok":
    case "succeeded":
    case "closed":
      return "syn-badge syn-badge-ok";
    case "degraded":
    case "starting":
    case "half_open":
    case "leased":
    case "queued":
      return "syn-badge syn-badge-warn";
    default:
      return "syn-badge syn-badge-err";
  }
}

/** Maps widget, status-page, and health states to badge classes; unknown stays neutral (text always shown too). */
export function badgeClassForState(state: string): string {
  switch (state) {
    case "up":
    case "online":
    case "operational":
      return "syn-badge syn-badge-ok";
    case "degraded":
    case "maintenance":
    case "partial_outage":
      return "syn-badge syn-badge-warn";
    case "down":
    case "offline":
    case "major_outage":
      return "syn-badge syn-badge-err";
    default:
      return "syn-badge";
  }
}

/** Maps host telemetry online boolean consistently onto the shared state badge classes. */
export function badgeClassForHostOnline(online: boolean): string {
  return badgeClassForState(online ? "online" : "offline");
}

/** True when the Core reports that an opt-in shadow module is not running or unavailable (HTTP 503). */
export function isModuleNotRunningError(err: unknown): boolean {
  return (
    err instanceof ApiV2Error &&
    err.status === 503 &&
    typeof err.serverError === "string" &&
    (err.serverError.includes("module not running") || err.serverError.includes("module unavailable"))
  );
}

/** True when /api/v2/ai/chat rejects a request because the UTC daily token or USD budget is exhausted (HTTP 429). */
export function isAIBudgetExceededError(err: unknown): boolean {
  return (
    err instanceof ApiV2Error &&
    err.status === 429 &&
    typeof err.serverError === "string" &&
    err.serverError.includes("ai daily budget exceeded")
  );
}

/** True when /api/v2/ai/chat rejects a request because the per-minute AI rate limit is exhausted (HTTP 429). */
export function isAIRateLimitError(err: unknown): boolean {
  return (
    err instanceof ApiV2Error &&
    err.status === 429 &&
    typeof err.serverError === "string" &&
    err.serverError.includes("ai rate limit exceeded")
  );
}

