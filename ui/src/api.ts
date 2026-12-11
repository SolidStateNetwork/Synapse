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
    method?: "GET" | "POST" | "PATCH";
    csrfToken?: string;
    body?: Record<string, unknown>;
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
