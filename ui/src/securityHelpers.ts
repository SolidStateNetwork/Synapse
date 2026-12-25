// Pure validators, parsers, payload/query builders, and display helpers for /api/v2/security* (0 any).
import type { TranslationKey } from "./i18n/en.ts";
import type {
  CreateSecurityLAPITargetRequest, EvaluateSecurityIntrusionRequest, EvaluateSecurityScoreRequest,
  PublishSecurityAnomalyRequest, SecurityBlocklistProtocol, SecurityBlocklistRecord,
  SecurityFIMFileEntry, SecurityFindingCategory, SecurityFindingStatus, SecurityIntrusionEventInput,
  SecurityLAPIAuthScheme, SecurityLAPIEndpointMode, SecurityLAPISummary, SecurityLAPITargetView,
  SecurityScorePenalties, SecuritySeverity, UpdateSecurityLAPITargetRequest,
  UpsertSecurityBlocklistRequest, UpsertSecurityFIMBaselineRequest,
} from "./securityApi.ts";

export const SECURITY_SLUG_PATTERN = "[a-z0-9][a-z0-9._\\-]{0,63}";
export const SECURITY_LAPI_ENDPOINT_MODES: readonly SecurityLAPIEndpointMode[] = ["both", "decisions", "alerts"];
export const SECURITY_LAPI_AUTH_SCHEMES: readonly SecurityLAPIAuthScheme[] = ["none", "api_key", "bearer"];
export const SECURITY_BLOCKLIST_PROTOCOLS: readonly SecurityBlocklistProtocol[] = ["any", "tcp", "udp"];
export const SECURITY_FINDING_CATEGORIES: readonly SecurityFindingCategory[] = ["intrusion", "fim", "lapi", "blocklist"];
export const SECURITY_FINDING_STATUSES: readonly SecurityFindingStatus[] = ["open", "resolved"];
export const SECURITY_SEVERITIES: readonly SecuritySeverity[] = ["low", "medium", "high", "critical"];
export const PROTECTED_SECURITY_PORTS: ReadonlySet<number> = new Set([22, 51820, 8443]);

const SLUG_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const CONTROL_CHAR_RE = /[\x00-\x1f\x7f-\x9f]/;
const SHA256_RE = /^[0-9a-fA-F]{64}$/;
const OCTAL_MODE_RE = /^[0-7]{3,4}$/;
const IPV4_RE = /^(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;
const PREFIX_RE = /^(?:0|[1-9][0-9]{0,2})$/;
const MAX_FIM_ENTRIES = 500;
const MAX_FIM_PATH_BYTES = 512;
const MAX_PROTECTED_CIDRS = 64;
const MAX_INTRUSION_EVENTS = 500;

export type SecurityValidationResult<T> = { ok: true; payload: T } | { ok: false; errorKey: TranslationKey };

export interface SecurityLAPITargetFormState {
  id: string; name: string; nodeId: string; endpointMode: SecurityLAPIEndpointMode;
  authScheme: SecurityLAPIAuthScheme; baseUrl: string; authToken: string;
  clearCredentials: boolean; enabled: boolean;
}
export const EMPTY_SECURITY_LAPI_FORM: SecurityLAPITargetFormState = {
  id: "", name: "", nodeId: "local-node", endpointMode: "both",
  authScheme: "none", baseUrl: "", authToken: "", clearCredentials: false, enabled: true,
};

export interface SecurityBlocklistFormState {
  entryId: string; projectId: string; nodeId: string; cidrOrIp: string;
  protocol: SecurityBlocklistProtocol; port: string; sshPort: string;
  reason: string; protectedCidrsText: string; approvalId: string;
}

export const hasSecurityControlChars = (raw: string): boolean => CONTROL_CHAR_RE.test(raw);
export function isValidSecuritySlug(raw: string): boolean {
  return Boolean(raw) && !hasSecurityControlChars(raw) && raw === raw.trim() && SLUG_RE.test(raw) && !raw.includes("..");
}
const isStrictLoopbackHost = (h: string): boolean =>
  ["127.0.0.1", "localhost", "::1", "[::1]"].includes(h.toLowerCase());

export function isValidSecurityLAPIBaseURL(raw: string): boolean {
  if (!raw || hasSecurityControlChars(raw) || raw !== raw.trim()) return false;
  let parsed: URL;
  try { parsed = new URL(raw); } catch { return false; }
  if (parsed.username !== "" || parsed.password !== "") return false;
  if (parsed.search !== "" || raw.includes("?") || parsed.hash !== "" || raw.includes("#")) return false;
  if (parsed.pathname !== "" && parsed.pathname !== "/") return false;
  if (!parsed.hostname || parsed.hostname.includes("%")) return false;
  return parsed.protocol === "https:" || (parsed.protocol === "http:" && isStrictLoopbackHost(parsed.hostname));
}

export function isValidPOSIXAbsPath(raw: string): boolean {
  if (!raw || raw === "/" || raw.length > MAX_FIM_PATH_BYTES || hasSecurityControlChars(raw) || raw !== raw.trim()) return false;
  if (!raw.startsWith("/") || raw.endsWith("/") || raw.includes("\\") || raw.includes("//")) return false;
  return raw.slice(1).split("/").every((seg) => seg !== "" && seg !== "." && seg !== "..");
}
export const isValidSHA256Hex = (raw: string): boolean => SHA256_RE.test(raw);
export const isValidOctalMode = (raw: string): boolean => OCTAL_MODE_RE.test(raw);

function isValidIPv6(raw: string): boolean {
  if (!raw || raw.includes("%") || raw.includes(".") || (raw.match(/::/g) ?? []).length > 1) return false;
  const halves = raw.split("::");
  const okPart = (part: string): number => {
    if (!part) return 0;
    const segs = part.split(":");
    return segs.every((s) => /^[0-9a-f]{1,4}$/i.test(s)) ? segs.length : -1;
  };
  const left = okPart(halves[0]);
  if (left < 0) return false;
  if (halves.length === 1) return left === 8;
  const right = okPart(halves[1]);
  return right >= 0 && left + right < 8;
}
export function isValidCIDROrIP(raw: string): boolean {
  if (!raw || hasSecurityControlChars(raw) || raw !== raw.trim()) return false;
  const slash = raw.indexOf("/");
  if (slash === -1) return IPV4_RE.test(raw) || isValidIPv6(raw);
  if (raw.indexOf("/", slash + 1) !== -1) return false;
  const host = raw.slice(0, slash), bitsRaw = raw.slice(slash + 1);
  if (!PREFIX_RE.test(bitsRaw)) return false;
  const bits = Number(bitsRaw);
  if (IPV4_RE.test(host)) return bits >= 0 && bits <= 32;
  if (isValidIPv6(host)) return bits >= 0 && bits <= 128;
  return false;
}

function normalizeFIMList(items: SecurityFIMFileEntry[]): SecurityValidationResult<SecurityFIMFileEntry[]> {
  if (items.length > MAX_FIM_ENTRIES) return { ok: false, errorKey: "secops.val_fim_entries" };
  const seen = new Set<string>();
  const out: SecurityFIMFileEntry[] = [];
  for (const item of items) {
    if (!isValidPOSIXAbsPath(item.path) || seen.has(item.path) || !isValidSHA256Hex(item.sha256)) {
      return { ok: false, errorKey: "secops.val_fim_entries" };
    }
    const modeRaw = item.mode ?? "";
    if (modeRaw !== "" && !isValidOctalMode(modeRaw)) return { ok: false, errorKey: "secops.val_fim_entries" };
    seen.add(item.path);
    const norm: SecurityFIMFileEntry = { path: item.path, sha256: item.sha256.toLowerCase() };
    if (modeRaw !== "") norm.mode = modeRaw.length === 3 ? `0${modeRaw}` : modeRaw;
    out.push(norm);
  }
  out.sort((a, b) => a.path.localeCompare(b.path));
  return { ok: true, payload: out };
}

export function parseFIMEntriesText(raw: string): SecurityValidationResult<SecurityFIMFileEntry[]> {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: true, payload: [] };
  if (trimmed.startsWith("[")) {
    let parsed: unknown;
    try { parsed = JSON.parse(trimmed); } catch { return { ok: false, errorKey: "secops.val_fim_entries" }; }
    if (!Array.isArray(parsed)) return { ok: false, errorKey: "secops.val_fim_entries" };
    const items: SecurityFIMFileEntry[] = [];
    for (const row of parsed) {
      if (typeof row !== "object" || row === null) return { ok: false, errorKey: "secops.val_fim_entries" };
      const rec = row as Record<string, unknown>;
      if (typeof rec.path !== "string" || typeof rec.sha256 !== "string") return { ok: false, errorKey: "secops.val_fim_entries" };
      if (rec.mode !== undefined && typeof rec.mode !== "string") return { ok: false, errorKey: "secops.val_fim_entries" };
      items.push({ path: rec.path, sha256: rec.sha256, mode: rec.mode });
    }
    return normalizeFIMList(items);
  }
  const items: SecurityFIMFileEntry[] = [];
  for (const line of trimmed.split(/\r?\n/)) {
    const clean = line.trim();
    if (!clean) continue;
    const parts = clean.split(",").map((p) => p.trim());
    if (parts.length < 2 || parts.length > 3) return { ok: false, errorKey: "secops.val_fim_entries" };
    items.push({ path: parts[0], sha256: parts[1], mode: parts[2] });
  }
  return normalizeFIMList(items);
}

export function parseProtectedCIDRsText(raw: string): SecurityValidationResult<string[]> {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: true, payload: [] };
  const parts = trimmed.split(/[,\r\n]+/).map((p) => p.trim()).filter(Boolean);
  if (parts.length > MAX_PROTECTED_CIDRS || parts.some((p) => !isValidCIDROrIP(p))) {
    return { ok: false, errorKey: "secops.val_protected_cidrs" };
  }
  return { ok: true, payload: parts };
}

export function parseIntrusionEventsText(raw: string): SecurityValidationResult<SecurityIntrusionEventInput[]> {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false, errorKey: "secops.val_intrusion_events" };
  let parsed: unknown;
  try { parsed = JSON.parse(trimmed); } catch { return { ok: false, errorKey: "secops.val_intrusion_events" }; }
  if (!Array.isArray(parsed) || parsed.length === 0 || parsed.length > MAX_INTRUSION_EVENTS) {
    return { ok: false, errorKey: "secops.val_intrusion_events" };
  }
  const out: SecurityIntrusionEventInput[] = [];
  for (const row of parsed) {
    if (typeof row !== "object" || row === null || Array.isArray(row)) return { ok: false, errorKey: "secops.val_intrusion_events" };
    const r = row as Record<string, unknown>;
    const strFields = ["kind", "code", "severity", "username", "message", "occurred_at"] as const;
    for (const f of strFields) {
      if (r[f] !== undefined && (typeof r[f] !== "string" || hasSecurityControlChars(r[f]))) {
        return { ok: false, errorKey: "secops.val_intrusion_events" };
      }
    }
    if (r.timestamp_unix !== undefined && (typeof r.timestamp_unix !== "number" || !Number.isFinite(r.timestamp_unix))) {
      return { ok: false, errorKey: "secops.val_intrusion_events" };
    }
    out.push({
      kind: r.kind as string | undefined, code: r.code as string | undefined,
      severity: r.severity as string | undefined, username: r.username as string | undefined,
      message: r.message as string | undefined, occurred_at: r.occurred_at as string | undefined,
      timestamp_unix: r.timestamp_unix as number | undefined,
    });
  }
  return { ok: true, payload: out };
}

export const lapiTargetToForm = (t: SecurityLAPITargetView): SecurityLAPITargetFormState => ({
  id: t.id, name: t.name, nodeId: t.node_id || "local-node",
  endpointMode: t.endpoint_mode || "both", authScheme: t.auth_scheme || "none",
  baseUrl: "", authToken: "", clearCredentials: false, enabled: t.enabled,
});
export const blocklistToForm = (b: SecurityBlocklistRecord): SecurityBlocklistFormState => ({
  entryId: b.id, projectId: b.project_id, nodeId: b.node_id || "local-node",
  cidrOrIp: b.cidr_or_ip, protocol: b.protocol || "any", port: String(b.port ?? 0),
  sshPort: "22", reason: b.reason || "", protectedCidrsText: "", approvalId: "",
});

function validateLAPICreds(scheme: SecurityLAPIAuthScheme, token: string, required: boolean): TranslationKey | null {
  if (hasSecurityControlChars(token)) return "secops.val_control_chars";
  if (scheme === "none") return token !== "" ? "secops.val_creds" : null;
  if (required && token === "") return "secops.val_creds";
  if (token !== "" && /\s/.test(token)) return "secops.val_creds";
  return null;
}

export function buildCreateLAPIPayload(form: SecurityLAPITargetFormState): SecurityValidationResult<CreateSecurityLAPITargetRequest> {
  if (!isValidSecuritySlug(form.id) || (form.nodeId && !isValidSecuritySlug(form.nodeId))) return { ok: false, errorKey: "secops.val_slug" };
  if (hasSecurityControlChars(form.name) || !form.name.trim() || form.name.trim().length > 120) return { ok: false, errorKey: "secops.val_name" };
  if (!SECURITY_LAPI_ENDPOINT_MODES.includes(form.endpointMode)) return { ok: false, errorKey: "secops.val_endpoint_mode" };
  if (!SECURITY_LAPI_AUTH_SCHEMES.includes(form.authScheme)) return { ok: false, errorKey: "secops.val_auth_scheme" };
  if (!isValidSecurityLAPIBaseURL(form.baseUrl)) return { ok: false, errorKey: "secops.val_base_url" };
  const credErr = validateLAPICreds(form.authScheme, form.authToken, true);
  if (credErr) return { ok: false, errorKey: credErr };
  const payload: CreateSecurityLAPITargetRequest = {
    id: form.id, name: form.name.trim(), node_id: form.nodeId || "local-node",
    endpoint_mode: form.endpointMode, auth_scheme: form.authScheme, base_url: form.baseUrl, enabled: form.enabled,
  };
  if (form.authScheme !== "none") payload.auth_token = form.authToken;
  return { ok: true, payload };
}

export function buildUpdateLAPIPayload(form: SecurityLAPITargetFormState): SecurityValidationResult<UpdateSecurityLAPITargetRequest> {
  if (hasSecurityControlChars(form.name) || !form.name.trim() || form.name.trim().length > 120) return { ok: false, errorKey: "secops.val_name" };
  if (form.nodeId && !isValidSecuritySlug(form.nodeId)) return { ok: false, errorKey: "secops.val_slug" };
  if (!SECURITY_LAPI_ENDPOINT_MODES.includes(form.endpointMode)) return { ok: false, errorKey: "secops.val_endpoint_mode" };
  if (!SECURITY_LAPI_AUTH_SCHEMES.includes(form.authScheme)) return { ok: false, errorKey: "secops.val_auth_scheme" };
  if (form.baseUrl !== "" && !isValidSecurityLAPIBaseURL(form.baseUrl)) return { ok: false, errorKey: "secops.val_base_url" };
  if (form.clearCredentials && form.authScheme !== "none") return { ok: false, errorKey: "secops.val_clear_creds_scheme" };
  const credErr = validateLAPICreds(form.authScheme, form.authToken, false);
  if (credErr) return { ok: false, errorKey: credErr };
  const payload: UpdateSecurityLAPITargetRequest = {
    name: form.name.trim(), node_id: form.nodeId || "local-node",
    endpoint_mode: form.endpointMode, auth_scheme: form.authScheme, enabled: form.enabled,
  };
  if (form.baseUrl !== "") payload.base_url = form.baseUrl;
  if (form.clearCredentials) payload.clear_credentials = true;
  else if (form.authScheme !== "none" && form.authToken !== "") payload.auth_token = form.authToken;
  return { ok: true, payload };
}

export function buildUpsertFIMPayload(input: { id: string; projectId: string; nodeId: string; name: string; filesText: string }): SecurityValidationResult<UpsertSecurityFIMBaselineRequest> {
  if (!isValidSecuritySlug(input.id) || !isValidSecuritySlug(input.projectId) || (input.nodeId && !isValidSecuritySlug(input.nodeId))) return { ok: false, errorKey: "secops.val_slug" };
  if (hasSecurityControlChars(input.name) || !input.name.trim() || input.name.trim().length > 120) return { ok: false, errorKey: "secops.val_name" };
  const files = parseFIMEntriesText(input.filesText);
  if (!files.ok) return files;
  const payload: UpsertSecurityFIMBaselineRequest = { id: input.id, project_id: input.projectId, name: input.name.trim(), files: files.payload };
  if (input.nodeId) payload.node_id = input.nodeId;
  return { ok: true, payload };
}
export const buildEvaluateFIMPayload = (observedText: string): SecurityValidationResult<SecurityFIMFileEntry[]> => parseFIMEntriesText(observedText);

export function buildUpsertBlocklistPayload(input: {
  entryId: string; projectId: string; nodeId: string; cidrOrIp: string;
  protocol: SecurityBlocklistProtocol; port: number; sshPort: number;
  reason: string; protectedCidrsText: string; approvalId: string;
}): SecurityValidationResult<UpsertSecurityBlocklistRequest> {
  if (!isValidSecuritySlug(input.entryId) || !isValidSecuritySlug(input.projectId) || (input.nodeId && !isValidSecuritySlug(input.nodeId))) return { ok: false, errorKey: "secops.val_slug" };
  if (!isValidCIDROrIP(input.cidrOrIp)) return { ok: false, errorKey: "secops.val_cidr_or_ip" };
  if (!SECURITY_BLOCKLIST_PROTOCOLS.includes(input.protocol)) return { ok: false, errorKey: "secops.val_protocol" };
  if (!Number.isInteger(input.port) || input.port < 0 || input.port > 65535) return { ok: false, errorKey: "secops.val_port" };
  if (!Number.isInteger(input.sshPort) || input.sshPort < 1 || input.sshPort > 65535) return { ok: false, errorKey: "secops.val_port" };
  if (input.port > 0 && (PROTECTED_SECURITY_PORTS.has(input.port) || input.port === input.sshPort)) return { ok: false, errorKey: "secops.val_port" };
  if (hasSecurityControlChars(input.reason) || input.reason.trim().length > 240) return { ok: false, errorKey: "secops.val_reason" };
  const protectedCidrs = parseProtectedCIDRsText(input.protectedCidrsText);
  if (!protectedCidrs.ok) return protectedCidrs;
  if (hasSecurityControlChars(input.approvalId)) return { ok: false, errorKey: "secops.val_control_chars" };
  const approval = input.approvalId.trim();
  if (!approval) return { ok: false, errorKey: "secops.val_approval_required" };
  const payload: UpsertSecurityBlocklistRequest = {
    entry_id: input.entryId, project_id: input.projectId, cidr_or_ip: input.cidrOrIp,
    protocol: input.protocol, port: input.port, ssh_port: input.sshPort, approval_id: approval,
  };
  if (input.nodeId) payload.node_id = input.nodeId;
  if (input.reason.trim()) payload.reason = input.reason.trim();
  if (protectedCidrs.payload.length > 0) payload.protected_cidrs = protectedCidrs.payload;
  return { ok: true, payload };
}

export function buildEvaluateIntrusionPayload(input: {
  projectId: string; nodeId: string; windowSeconds: number; burstThreshold: number; criticalThreshold: number; eventsText: string;
}): SecurityValidationResult<EvaluateSecurityIntrusionRequest> {
  if ((input.projectId && !isValidSecuritySlug(input.projectId)) || (input.nodeId && !isValidSecuritySlug(input.nodeId))) return { ok: false, errorKey: "secops.val_slug" };
  const events = parseIntrusionEventsText(input.eventsText);
  if (!events.ok) return events;
  const payload: EvaluateSecurityIntrusionRequest = { events: events.payload };
  if (input.projectId) payload.project_id = input.projectId;
  if (input.nodeId) payload.node_id = input.nodeId;
  if (Number.isInteger(input.windowSeconds) && input.windowSeconds > 0) payload.window_seconds = input.windowSeconds;
  if (Number.isInteger(input.burstThreshold) && input.burstThreshold > 0) payload.burst_threshold = input.burstThreshold;
  if (Number.isInteger(input.criticalThreshold) && input.criticalThreshold > 0) payload.critical_threshold = input.criticalThreshold;
  return { ok: true, payload };
}

export function buildPublishAnomalyPayload(input: {
  topic: string; projectId: string; nodeId: string; code: string; severity: string; message: string;
}): SecurityValidationResult<PublishSecurityAnomalyRequest> {
  if ((input.projectId && !isValidSecuritySlug(input.projectId)) || (input.nodeId && !isValidSecuritySlug(input.nodeId))) return { ok: false, errorKey: "secops.val_slug" };
  if (!isValidSecuritySlug(input.code) || hasSecurityControlChars(input.message) || !input.message.trim() || hasSecurityControlChars(input.topic)) {
    return { ok: false, errorKey: "secops.val_anomaly" };
  }
  const payload: PublishSecurityAnomalyRequest = { code: input.code, severity: input.severity || "medium", message: input.message.trim() };
  if (input.topic.trim()) payload.topic = input.topic.trim();
  if (input.projectId) payload.project_id = input.projectId;
  if (input.nodeId) payload.node_id = input.nodeId;
  return { ok: true, payload };
}

export function buildEvaluateScorePayload(input: { projectId: string; nodeId: string; antiLockoutActive: boolean }): SecurityValidationResult<EvaluateSecurityScoreRequest> {
  if (!isValidSecuritySlug(input.projectId) || (input.nodeId && !isValidSecuritySlug(input.nodeId))) return { ok: false, errorKey: "secops.val_slug" };
  const payload: EvaluateSecurityScoreRequest = { project_id: input.projectId, anti_lockout_active: input.antiLockoutActive };
  if (input.nodeId) payload.node_id = input.nodeId;
  return { ok: true, payload };
}

const clampLimit = (limit?: number): number | undefined =>
  limit === undefined || !Number.isFinite(limit) ? undefined : Math.max(1, Math.min(500, Math.trunc(limit)));
function buildQuery(entries: Array<[string, string | number | undefined]>): string {
  const params = new URLSearchParams();
  for (const [k, v] of entries) if (v !== undefined && String(v) !== "") params.set(k, String(v));
  const qs = params.toString();
  return qs ? `?${qs}` : "";
}
export const securityStatusQuery = (nodeId?: string): string => buildQuery([["node_id", nodeId?.trim()]]);
export const securityLAPIQuery = (opts: { nodeId?: string; limit?: number } = {}): string =>
  buildQuery([["node_id", opts.nodeId?.trim()], ["limit", clampLimit(opts.limit)]]);
export const securityFIMQuery = (opts: { projectId?: string; nodeId?: string; limit?: number } = {}): string =>
  buildQuery([["project_id", opts.projectId?.trim()], ["node_id", opts.nodeId?.trim()], ["limit", clampLimit(opts.limit)]]);
export const securityBlocklistQuery = (opts: { projectId?: string; nodeId?: string; status?: string; limit?: number } = {}): string =>
  buildQuery([["project_id", opts.projectId?.trim()], ["node_id", opts.nodeId?.trim()], ["status", opts.status?.trim()], ["limit", clampLimit(opts.limit)]]);
export const securityFindingsQuery = (opts: { projectId?: string; nodeId?: string; category?: string; status?: string; limit?: number } = {}): string =>
  buildQuery([["project_id", opts.projectId?.trim()], ["node_id", opts.nodeId?.trim()], ["category", opts.category?.trim()], ["status", opts.status?.trim()], ["limit", clampLimit(opts.limit)]]);
export const securityScoresQuery = (opts: { projectId?: string; nodeId?: string; limit?: number } = {}): string =>
  buildQuery([["project_id", opts.projectId?.trim()], ["node_id", opts.nodeId?.trim()], ["limit", clampLimit(opts.limit)]]);

export function formatLAPISummary(summary?: SecurityLAPISummary): string {
  if (!summary) return "—";
  return `decisions: ${summary.active_decisions} (ban ${summary.ban_decisions}, captcha ${summary.captcha_decisions}), alerts: ${summary.alert_count}`;
}
export function formatScorePenalties(raw?: string): string {
  if (!raw) return "—";
  let parsed: SecurityScorePenalties;
  try { parsed = JSON.parse(raw) as SecurityScorePenalties; } catch { return "—"; }
  if (typeof parsed !== "object" || parsed === null) return "—";
  const parts: string[] = [];
  if (parsed.fim) parts.push(`FIM -${parsed.fim}`);
  if (parsed.intrusion) parts.push(`intrusion -${parsed.intrusion}`);
  if (parsed.lapi) parts.push(`LAPI -${parsed.lapi}`);
  if (parsed.anti_lockout) parts.push(`guard -${parsed.anti_lockout}`);
  if (parsed.blocklist) parts.push(`blocklist -${parsed.blocklist}`);
  return parts.length > 0 ? parts.join(", ") : "0";
}
export const badgeClassForLAPI = (enabled: boolean, reachable: boolean): string =>
  !enabled ? "syn-badge syn-badge-muted" : reachable ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn";
export const badgeClassForFIMStatus = (status: string): string =>
  status === "clean" ? "syn-badge syn-badge-ok" : status === "drift_detected" ? "syn-badge syn-badge-warn" : "syn-badge syn-badge-muted";
export const badgeClassForBlocklistStatus = (status: string): string =>
  status === "applied" ? "syn-badge syn-badge-ok" : status === "failed" ? "syn-badge syn-badge-danger" : "syn-badge syn-badge-muted";
export const badgeClassForFindingSeverity = (severity: string): string =>
  severity === "critical" ? "syn-badge syn-badge-danger" : severity === "high" || severity === "medium" ? "syn-badge syn-badge-warn" : "syn-badge syn-badge-muted";
export const badgeClassForFindingStatus = (status: string): string =>
  status === "resolved" ? "syn-badge syn-badge-ok" : status === "open" ? "syn-badge syn-badge-warn" : "syn-badge syn-badge-muted";
export const badgeClassForScoreGrade = (grade: string): string =>
  grade === "A" || grade === "B" ? "syn-badge syn-badge-ok" : grade === "C" || grade === "D" ? "syn-badge syn-badge-warn" : grade === "F" ? "syn-badge syn-badge-danger" : "syn-badge syn-badge-muted";
export const truncateSecurityDigest = (digest: string): string => (!digest ? "—" : digest.length <= 12 ? digest : `${digest.slice(0, 12)}…`);
