// Strict TypeScript wire contracts and /api/v2/{core-update,gates} wrappers (0 any).
import { ApiV2Error, CSRF_HEADER, type FetchLike, assertApiV2Path } from "./api.ts";

export type CoreUpdateChannel = "stable" | "beta" | "canary";
export type CoreUpdateSlot = "a" | "b";
export type CoreUpdateAction = "check" | "stage" | "apply" | "confirm" | "rollback" | "auto_rollback";
export type CoreUpdateOutcome = "ok" | "noop" | "rejected" | "failed" | "rolled_back";
export type GateVerdict = "ready_for_owner_review" | "blocked";
export type GateCriterionStatus = "passed" | "blocked" | "pending_owner_signoff" | "parallel_active";
export type GateExportFormat = "json" | "markdown";

export interface ReadinessApiOptions {
  csrfToken?: string;
  fetchImpl?: FetchLike;
}

export class ReadinessApiError extends ApiV2Error {
  readonly reasonClass?: string;
  readonly rolledBack?: boolean;
  readonly outcome?: string;
  readonly state?: CoreUpdateState;

  constructor(
    message: string,
    opts: {
      status: number;
      serverError?: string;
      isNetworkError?: boolean;
      reasonClass?: string;
      rolledBack?: boolean;
      outcome?: string;
      state?: CoreUpdateState;
    }
  ) {
    super(message, {
      status: opts.status,
      serverError: opts.serverError,
      isNetworkError: opts.isNetworkError,
    });
    this.name = "ReadinessApiError";
    this.reasonClass = opts.reasonClass;
    this.rolledBack = opts.rolledBack;
    this.outcome = opts.outcome;
    this.state = opts.state;
  }
}

export interface CoreUpdateState {
  channel: string;
  active_slot: string;
  active_version: string;
  active_sha256: string;
  active_key_id?: string;
  staged_slot?: string;
  staged_version?: string;
  staged_sha256?: string;
  staged_key_id?: string;
  staged_at?: string;
  previous_slot?: string;
  previous_version?: string;
  previous_sha256?: string;
  previous_key_id?: string;
  pending_confirmation: boolean;
  checkpoint_id?: string;
  updated_at: string;
  last_rollback_reason?: string;
}

export interface CoreUpdateCheckpoint {
  id: string;
  action: string;
  active_slot: string;
  active_version: string;
  active_sha256?: string;
  active_key_id?: string;
  target_slot: string;
  target_version: string;
  target_sha256?: string;
  target_key_id?: string;
  created_at: string;
}

export interface CoreUpdateEvent {
  id: string;
  action: string;
  channel: string;
  outcome: string;
  active_slot: string;
  target_slot: string;
  from_version: string;
  to_version: string;
  artifact_sha256: string;
  signer_id: string;
  checkpoint_id: string;
  actor: string;
  reason_class: string;
  created_at: string;
}

export interface CoreUpdateStatusResponse {
  ok: boolean;
  configured: boolean;
  keys_configured: boolean;
  allow_loopback_http: boolean;
  default_channel: CoreUpdateChannel;
  state_initialized: boolean;
  state: CoreUpdateState | null;
  checkpoints: CoreUpdateCheckpoint[];
  events: CoreUpdateEvent[];
}

export interface CoreUpdateEventsResponse {
  ok: boolean;
  events: CoreUpdateEvent[];
}

export interface CoreUpdateCheckResult {
  channel: string;
  current_version: string;
  target_version: string;
  update_available: boolean;
  artifact_name?: string;
  artifact_sha256?: string;
  artifact_size_bytes?: number;
}

export interface CoreUpdateStageResult {
  outcome: string;
  channel: string;
  from_version: string;
  target_version: string;
  target_slot?: string;
  sha256?: string;
  key_id?: string;
  checkpoint_id?: string;
  state: CoreUpdateState;
}

export interface CoreUpdateApplyResult {
  active_slot: string;
  active_version: string;
  previous_slot: string;
  state: CoreUpdateState;
}

export interface CoreUpdateRollbackResult {
  restored_slot: string;
  restored_version: string;
  reason?: string;
  state: CoreUpdateState;
}

export interface CoreUpdateWatchdogResult {
  confirmed: boolean;
  rolled_back: boolean;
  outcome: string;
  attempts: number;
  reason?: string;
  state: CoreUpdateState;
}

export interface CoreUpdateCheckResponse {
  ok: boolean;
  result: CoreUpdateCheckResult;
}

export interface CoreUpdateStageResponse {
  ok: boolean;
  result: CoreUpdateStageResult;
}

export interface CoreUpdateApplyResponse {
  ok: boolean;
  result: CoreUpdateApplyResult;
}

export interface CoreUpdateConfirmResponse {
  ok: boolean;
  mode: "manual" | "watchdog";
  result?: CoreUpdateWatchdogResult;
  state: CoreUpdateState;
}

export interface CoreUpdateRollbackResponse {
  ok: boolean;
  result: CoreUpdateRollbackResult;
}

export interface GateDefaults {
  shadow_days_target: number;
  panic_shadow_days_target: number;
  standby_days_target: number;
}

export interface GateCriterionResult {
  name: string;
  status: string;
  summary: string;
  advisory_estimate_e16?: boolean;
  owner_signoff_required?: boolean;
  observed_days?: number;
  target_days?: number;
}

export interface GateTrackReport {
  id: string;
  phase: string;
  verdict: string;
  rollback_anchor: string;
  observed_shadow_days: number;
  shadow_days_target: number;
  reason_codes: string[];
  criteria: GateCriterionResult[];
  table_counts: Record<string, number>;
  notes: string[];
}

export interface GateReport {
  schema_version: string;
  overall_verdict: string;
  ready_tracks: number;
  blocked_tracks: number;
  shadow_days_target: number;
  panic_shadow_days_target: number;
  standby_days_target: number;
  advisory_estimate_e16: boolean;
  owner_signoff_required: boolean;
  cutover_allowed: boolean;
  audit_chain_valid: boolean;
  audit_entry_count: number;
  audit_reason?: string;
  reason_codes: string[];
  tracks: GateTrackReport[];
  report_sha256: string;
  actor: string;
  evaluated_at: string;
}

export interface GateEvaluationRecord {
  id: string;
  overall_verdict: string;
  ready_tracks: number;
  blocked_tracks: number;
  shadow_days_target: number;
  panic_shadow_days_target: number;
  standby_days_target: number;
  advisory_estimate_e16: boolean;
  owner_signoff_required: boolean;
  audit_chain_valid: boolean;
  audit_entry_count: number;
  tracks_json: string;
  report_sha256: string;
  actor: string;
  evaluated_at: string;
}

export interface GatesStatusResponse {
  ok: boolean;
  cutover_allowed: boolean;
  advisory_estimate_e16: boolean;
  owner_signoff_required: boolean;
  defaults: GateDefaults;
  latest: GateEvaluationRecord | null;
  evaluations: GateEvaluationRecord[];
}

export interface GatesEvaluateRequest {
  shadow_days?: number;
  panic_shadow_days?: number;
  standby_days?: number;
  persist?: boolean;
}

export interface GatesEvaluateResponse {
  ok: boolean;
  persisted: boolean;
  report: GateReport;
}

export interface ReadinessDownloadResult {
  filename: string;
  contentType: string;
  text: string;
}

interface ReadinessErrorPayload {
  ok?: boolean;
  error?: string;
  reason_class?: string;
  rolled_back?: boolean;
  outcome?: string;
  state?: unknown;
}

function isCoreUpdateStateObject(value: unknown): value is CoreUpdateState {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return false;
  const rec = value as Record<string, unknown>;
  return typeof rec.active_slot === "string" && typeof rec.active_version === "string" && typeof rec.pending_confirmation === "boolean";
}

function sanitizeHeaderFilename(raw: string | null | undefined, fallback: string): string {
  const base = (raw ?? "").split(/[\\/]/).pop()?.trim() ?? "";
  const cleaned = base.replace(/[^A-Za-z0-9._-]/g, "_").replace(/\.{2,}/g, ".").replace(/^[._-]+/, "");
  return cleaned || fallback;
}

function parseFilenameHeader(disposition: string | null, fallback: string): string {
  if (!disposition) return fallback;
  const match = disposition.match(/filename="([^"]+)"/i) ?? disposition.match(/filename=([^;\s]+)/i);
  return sanitizeHeaderFilename(match?.[1], fallback);
}

async function requestReadinessJson<T>(
  subPath: string,
  options: {
    method?: "GET" | "POST";
    csrfToken?: string;
    body?: Record<string, unknown>;
    fetchImpl?: FetchLike;
  } = {}
): Promise<T> {
  const url = assertApiV2Path(subPath);
  const method = options.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json" };
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && options.csrfToken) headers[CSRF_HEADER] = options.csrfToken;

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
    throw new ReadinessApiError(err instanceof Error ? err.message : "Network request failed", {
      status: 0,
      isNetworkError: true,
    });
  }

  const payload = (await res.json().catch(() => ({ ok: false, error: `HTTP ${res.status}` }))) as ReadinessErrorPayload & T;
  if (!res.ok || payload.ok === false) {
    throw new ReadinessApiError(payload.error || `Request failed with HTTP ${res.status}`, {
      status: res.status,
      serverError: payload.error,
      reasonClass: typeof payload.reason_class === "string" ? payload.reason_class : undefined,
      rolledBack: typeof payload.rolled_back === "boolean" ? payload.rolled_back : undefined,
      outcome: typeof payload.outcome === "string" ? payload.outcome : undefined,
      state: isCoreUpdateStateObject(payload.state) ? payload.state : undefined,
    });
  }
  return payload;
}

function buildQuery(entries: Array<[string, string | number | undefined]>): string {
  const params = new URLSearchParams();
  for (const [k, v] of entries) {
    if (v !== undefined && String(v) !== "") params.set(k, String(v));
  }
  const qs = params.toString();
  return qs ? `?${qs}` : "";
}

export async function getCoreUpdateStatus(
  opts: ReadinessApiOptions & { limit?: number } = {}
): Promise<CoreUpdateStatusResponse> {
  const qs = buildQuery([["limit", opts.limit]]);
  return requestReadinessJson<CoreUpdateStatusResponse>(`/core-update${qs}`, { fetchImpl: opts.fetchImpl });
}

export async function listCoreUpdateEvents(
  opts: ReadinessApiOptions & { action?: string; outcome?: string; limit?: number } = {}
): Promise<CoreUpdateEventsResponse> {
  const qs = buildQuery([
    ["action", opts.action?.trim()],
    ["outcome", opts.outcome?.trim()],
    ["limit", opts.limit],
  ]);
  return requestReadinessJson<CoreUpdateEventsResponse>(`/core-update/events${qs}`, { fetchImpl: opts.fetchImpl });
}

export async function checkCoreUpdate(
  payload: { manifest_url: string; channel: CoreUpdateChannel },
  opts: ReadinessApiOptions = {}
): Promise<CoreUpdateCheckResponse> {
  return requestReadinessJson<CoreUpdateCheckResponse>("/core-update/check", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { manifest_url: payload.manifest_url, channel: payload.channel },
    fetchImpl: opts.fetchImpl,
  });
}

export async function stageCoreUpdate(
  payload: { manifest_url: string; channel: CoreUpdateChannel },
  opts: ReadinessApiOptions = {}
): Promise<CoreUpdateStageResponse> {
  return requestReadinessJson<CoreUpdateStageResponse>("/core-update/stage", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { manifest_url: payload.manifest_url, channel: payload.channel },
    fetchImpl: opts.fetchImpl,
  });
}

export async function applyCoreUpdate(opts: ReadinessApiOptions = {}): Promise<CoreUpdateApplyResponse> {
  return requestReadinessJson<CoreUpdateApplyResponse>("/core-update/apply", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: {},
    fetchImpl: opts.fetchImpl,
  });
}

export async function confirmCoreUpdate(
  payload: { healthz_url?: string; timeout_ms?: number } = {},
  opts: ReadinessApiOptions = {}
): Promise<CoreUpdateConfirmResponse> {
  const body: Record<string, unknown> = {};
  if (payload.healthz_url) body.healthz_url = payload.healthz_url;
  if (payload.timeout_ms !== undefined && payload.timeout_ms > 0) body.timeout_ms = payload.timeout_ms;
  return requestReadinessJson<CoreUpdateConfirmResponse>("/core-update/confirm", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body,
    fetchImpl: opts.fetchImpl,
  });
}

export async function rollbackCoreUpdate(
  payload: { reason?: string } = {},
  opts: ReadinessApiOptions = {}
): Promise<CoreUpdateRollbackResponse> {
  const body: Record<string, unknown> = {};
  if (payload.reason !== undefined && payload.reason !== "") body.reason = payload.reason;
  return requestReadinessJson<CoreUpdateRollbackResponse>("/core-update/rollback", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body,
    fetchImpl: opts.fetchImpl,
  });
}

export async function getGatesStatus(
  opts: ReadinessApiOptions & { verdict?: string; limit?: number } = {}
): Promise<GatesStatusResponse> {
  const qs = buildQuery([
    ["verdict", opts.verdict?.trim()],
    ["limit", opts.limit],
  ]);
  return requestReadinessJson<GatesStatusResponse>(`/gates${qs}`, { fetchImpl: opts.fetchImpl });
}

export async function evaluateGates(
  payload: GatesEvaluateRequest = {},
  opts: ReadinessApiOptions = {}
): Promise<GatesEvaluateResponse> {
  const body: Record<string, unknown> = {};
  if (payload.shadow_days !== undefined && payload.shadow_days > 0) body.shadow_days = payload.shadow_days;
  if (payload.panic_shadow_days !== undefined && payload.panic_shadow_days > 0) {
    body.panic_shadow_days = payload.panic_shadow_days;
  }
  if (payload.standby_days !== undefined && payload.standby_days > 0) body.standby_days = payload.standby_days;
  if (payload.persist !== undefined) body.persist = payload.persist;
  return requestReadinessJson<GatesEvaluateResponse>("/gates/evaluate", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body,
    fetchImpl: opts.fetchImpl,
  });
}

/** Dual-role raw JSON or Markdown replacement-gate report download (never rendered as HTML). */
export async function exportGatesReport(
  format: GateExportFormat = "json",
  opts: ReadinessApiOptions & { evaluationId?: string } = {}
): Promise<ReadinessDownloadResult> {
  const isMd = format === "markdown";
  const qs = buildQuery([
    ["format", format],
    ["evaluation_id", opts.evaluationId?.trim()],
  ]);
  const url = assertApiV2Path(`/gates/export${qs}`);
  const accept = isMd ? "text/markdown" : "application/json";
  const fallback = `replacement-gates-latest.${isMd ? "md" : "json"}`;
  const doFetch: FetchLike = opts.fetchImpl ?? ((u, i) => fetch(u, i));
  let res: Response;
  try {
    res = await doFetch(url, {
      method: "GET",
      credentials: "same-origin",
      headers: { Accept: accept },
    });
  } catch (err) {
    throw new ReadinessApiError(err instanceof Error ? err.message : "Network request failed", {
      status: 0,
      isNetworkError: true,
    });
  }
  if (!res.ok) {
    const payload = (await res.json().catch(() => ({ error: `HTTP ${res.status}` }))) as ReadinessErrorPayload;
    throw new ReadinessApiError(payload.error || `Request failed with HTTP ${res.status}`, {
      status: res.status,
      serverError: payload.error,
      reasonClass: typeof payload.reason_class === "string" ? payload.reason_class : undefined,
    });
  }
  return {
    filename: parseFilenameHeader(res.headers.get("Content-Disposition"), fallback),
    contentType: res.headers.get("Content-Type") || accept,
    text: await res.text(),
  };
}
