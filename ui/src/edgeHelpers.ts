// Pure validators, Tier-3 rules, payload/query builders, and display helpers for /api/v2/edge* (ADR-036; 0 any).
import type {
  CreateEdgeAdapterRequest, EdgeAdapterKind, EdgeAdapterSummary, EdgeAdapterTargetView,
  EdgeAuthScheme, EdgeCertificateState, EdgeDNSRecordType, EdgeRouteStatus, EdgeTLSMode,
  UpdateEdgeAdapterRequest, UpsertEdgeCertificateRequest, UpsertEdgeDNSRecordRequest, UpsertEdgeRouteRequest,
} from "./edgeApi.ts";
import type { TranslationKey } from "./i18n/en.ts";

export const EDGE_ADAPTER_KINDS: readonly EdgeAdapterKind[] = ["traefik", "netbird", "adguard", "dns_api"];
export const EDGE_AUTH_SCHEMES: readonly EdgeAuthScheme[] = ["none", "bearer", "basic"];
export const EDGE_TLS_MODES: readonly EdgeTLSMode[] = ["auto_tls", "passthrough", "internal_only"];
export const EDGE_DNS_TYPES: readonly EdgeDNSRecordType[] = ["A", "AAAA", "CNAME", "TXT"];
export const EDGE_CERT_STATES: readonly EdgeCertificateState[] = ["healthy", "renewal_due", "critical", "expired", "invalid_expiry"];

// Lowercase slug pattern (subset of modules/edge slugIDPattern; HTML /v-compatible).
export const EDGE_SLUG_PATTERN = "[a-z0-9][a-z0-9._\\-]{0,63}";
const EDGE_SLUG_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const DNS_LABEL_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
const ALL_DIGITS_RE = /^[0-9]+$/;
const CONTROL_CHAR_RE = /[\x00-\x1f\x7f]/;
const RFC3339_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;
const IPV4_RE = /^(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;

// Matches modules/edge/routes.go protectedRoutePorts and modules/edge/dns.go maxTXTValueLen = 255.
export const PROTECTED_EDGE_UPSTREAM_PORTS: ReadonlySet<number> = new Set([22, 51820, 8443]);
export const MAX_EDGE_TXT_LEN = 255;
const TXT_SECRET_PATTERNS: readonly RegExp[] = [
  new RegExp("(?:^|[^a-z0-9])" + "s" + "k-[a-z0-9_-]{8,}", "i"),
  new RegExp("\\b" + "g" + "h[pousr]_", "i"),
  new RegExp("\\b" + "github" + "_pat_", "i"),
  new RegExp("\\b" + "gl" + "pat-", "i"),
  new RegExp("\\b" + "xo" + "x[baprs]-", "i"),
  /\bsyn_/i, /\b[A]KIA[0-9a-z]{16}/i, /\b[A]Iza[0-9a-z_-]{20,}/i, /\b[e]yj[a-z0-9_-]{10,}\./i, /-----[b]egin/i,
  /PRIVATE [K]EY/i, /(?:^|[^a-z0-9_])(?:password|secret|token|api_key)\s*[:=]/i, /\bbearer\s+\S+/i,
];

export type EdgeValidationResult<T> = { ok: true; payload: T } | { ok: false; errorKey: TranslationKey };
export interface EdgeAdapterFormState {
  id: string; name: string; kind: EdgeAdapterKind; nodeId: string; authScheme: EdgeAuthScheme;
  baseUrl: string; authToken: string; authUser: string; authPassword: string;
  clearCredentials: boolean; enabled: boolean;
}
export const EMPTY_EDGE_ADAPTER_FORM: EdgeAdapterFormState = {
  id: "", name: "", kind: "traefik", nodeId: "local-node", authScheme: "none",
  baseUrl: "", authToken: "", authUser: "", authPassword: "", clearCredentials: false, enabled: true,
};

export const hasEdgeControlChars = (raw: string): boolean => CONTROL_CHAR_RE.test(raw);
export function isValidEdgeSlug(raw: string, opts: { forbidEvaluate?: boolean } = {}): boolean {
  if (hasEdgeControlChars(raw) || raw !== raw.trim()) return false;
  if (!EDGE_SLUG_RE.test(raw) || raw.includes("..")) return false;
  return !(opts.forbidEvaluate && raw === "evaluate");
}
const isStrictLoopbackHost = (h: string): boolean =>
  ["127.0.0.1", "localhost", "::1", "[::1]"].includes(h.toLowerCase());

export function isValidEdgeAdapterBaseURL(raw: string): boolean {
  if (!raw || hasEdgeControlChars(raw) || raw !== raw.trim()) return false;
  let parsed: URL;
  try { parsed = new URL(raw); } catch { return false; }
  if (parsed.username !== "" || parsed.password !== "") return false;
  if (parsed.search !== "" || raw.includes("?") || parsed.hash !== "" || raw.includes("#")) return false;
  if (parsed.pathname !== "" && parsed.pathname !== "/") return false;
  if (!parsed.hostname || parsed.hostname.includes("%")) return false;
  return parsed.protocol === "https:" || (parsed.protocol === "http:" && isStrictLoopbackHost(parsed.hostname));
}

const isIPv4Literal = (v: string): boolean => IPV4_RE.test(v);
function parseIPv6Groups(raw: string): number[] | null {
  if (!raw || raw.includes("%") || raw.includes(".") || (raw.match(/::/g) ?? []).length > 1) return null;
  const halves = raw.split("::");
  const parsePart = (part: string): number[] | null => {
    if (!part) return [];
    const out: number[] = [];
    for (const seg of part.split(":")) {
      if (!/^[0-9a-f]{1,4}$/i.test(seg)) return null;
      out.push(parseInt(seg, 16));
    }
    return out;
  };
  const left = parsePart(halves[0]);
  if (!left) return null;
  if (halves.length === 1) return left.length === 8 ? left : null;
  const right = parsePart(halves[1]);
  if (!right || left.length + right.length >= 8) return null;
  return [...left, ...Array<number>(8 - left.length - right.length).fill(0), ...right];
}
function isBlockedDNSIPv4(ip: string): boolean {
  const [a, b, c, d] = ip.split(".").map(Number);
  return (a === 0 && b === 0 && c === 0 && d === 0) || (a === 255 && b === 255 && c === 255 && d === 255) || (a === 169 && b === 254) || (a >= 224 && a <= 239);
}
const isBlockedDNSIPv6 = (g: number[]): boolean =>
  g.every((x) => x === 0) || (g[0] & 0xffc0) === 0xfe80 || (g[0] & 0xff00) === 0xff00;

export function isValidEdgeDomain(raw: string): boolean {
  if (!raw || raw.length > 253 || hasEdgeControlChars(raw) || raw !== raw.trim()) return false;
  if (/[*:/%\\]/.test(raw) || raw.startsWith(".") || raw.endsWith(".") || isIPv4Literal(raw) || raw.includes(":")) return false;
  const labels = raw.split(".");
  return labels.length >= 2 && labels.every((l) => DNS_LABEL_RE.test(l)) && !ALL_DIGITS_RE.test(labels[labels.length - 1]);
}
export function isValidEdgePathPrefix(raw: string): boolean {
  if (raw === "") return true;
  if (raw.length > 256 || !raw.startsWith("/") || hasEdgeControlChars(raw) || /[\\?#\s]/.test(raw)) return false;
  const lower = raw.toLowerCase();
  return !lower.includes("%2e") && !lower.includes("%2f") && !lower.includes("%5c") && !raw.split("/").includes("..");
}
export const isValidEdgeUpstreamPort = (port: number): boolean =>
  Number.isInteger(port) && port >= 1 && port <= 65535 && !PROTECTED_EDGE_UPSTREAM_PORTS.has(port);

const isValidRelativeDNSLabels = (rel: string): boolean => rel !== "" && rel.split(".").every((l) => DNS_LABEL_RE.test(l));
function normalizeDNSNameCheck(rawName: string, zone: string): string | null {
  if (!rawName || hasEdgeControlChars(rawName) || rawName !== rawName.trim() || rawName.includes("*")) return null;
  if (rawName === "@" || rawName === zone) return "@";
  if (rawName.endsWith(`.${zone}`)) {
    const rel = rawName.slice(0, rawName.length - zone.length - 1);
    return rawName.length <= 253 && isValidRelativeDNSLabels(rel) ? rel : null;
  }
  if (isValidEdgeDomain(rawName) || !isValidRelativeDNSLabels(rawName) || rawName.length + 1 + zone.length > 253) return null;
  return rawName;
}

export interface EdgeDNSValidationInput {
  zone: string; name: string; recordType: EdgeDNSRecordType; value: string; ttlSeconds: number; proxied: boolean;
}
export function isValidEdgeDNSRecord(input: EdgeDNSValidationInput): boolean {
  if (!isValidEdgeDomain(input.zone)) return false;
  const normName = normalizeDNSNameCheck(input.name, input.zone);
  if (!normName || !Number.isInteger(input.ttlSeconds) || input.ttlSeconds < 60 || input.ttlSeconds > 86400 || hasEdgeControlChars(input.value)) return false;
  switch (input.recordType) {
    case "A": return isIPv4Literal(input.value) && !isBlockedDNSIPv4(input.value);
    case "AAAA": { const g = parseIPv6Groups(input.value); return g !== null && !isBlockedDNSIPv6(g); }
    case "CNAME": return normName !== "@" && isValidEdgeDomain(input.value) && input.value !== `${normName}.${input.zone}`;
    case "TXT": {
      if (input.proxied || input.value.length === 0 || input.value.length > MAX_EDGE_TXT_LEN) return false;
      for (let i = 0; i < input.value.length; i += 1) { const c = input.value.charCodeAt(i); if (c < 0x20 || c > 0x7e) return false; }
      return !TXT_SECRET_PATTERNS.some((re) => re.test(input.value));
    }
    default: return false;
  }
}
export const isValidEdgeRFC3339 = (raw: string): boolean =>
  Boolean(raw) && !hasEdgeControlChars(raw) && raw === raw.trim() && RFC3339_RE.test(raw) && !Number.isNaN(Date.parse(raw));

// Mirrors modules/edge/routes.go line 181 & modules/edge/dns.go line 196.
export const requiresEdgeRouteTier3 = (tlsMode: EdgeTLSMode, isModifying = false, action: "upsert" | "delete" = "upsert"): boolean =>
  action === "delete" || tlsMode !== "internal_only" || isModifying;
export function requiresEdgeDNSTier3(name: string, zone: string, proxied: boolean, isModifying = false, action: "upsert" | "delete" = "upsert"): boolean {
  const n = name.trim().toLowerCase(), z = zone.trim().toLowerCase();
  return action === "delete" || n === "@" || (z !== "" && n === z) || proxied || isModifying;
}

export const edgeAdapterToForm = (a: EdgeAdapterTargetView): EdgeAdapterFormState => ({
  id: a.id, name: a.name, kind: a.kind, nodeId: a.node_id || "local-node", authScheme: a.auth_scheme || "none",
  baseUrl: "", authToken: "", authUser: "", authPassword: "", clearCredentials: false, enabled: a.enabled,
});

function validateAdapterCreds(scheme: EdgeAuthScheme, token: string, user: string, pass: string, req: boolean): TranslationKey | null {
  if (hasEdgeControlChars(token) || hasEdgeControlChars(user) || hasEdgeControlChars(pass)) return "edge.val_control_chars";
  const anySet = token !== "" || user !== "" || pass !== "";
  if (scheme === "none") return anySet ? "edge.val_adapter_creds" : null;
  if (scheme === "bearer") return user !== "" || pass !== "" || (req && !token) || (token !== "" && /\s/.test(token)) ? "edge.val_adapter_creds" : null;
  if (token !== "") return "edge.val_adapter_creds";
  if (!req && user === "" && pass === "") return null;
  return !user.trim() || user.includes(":") || !pass.trim() ? "edge.val_adapter_creds" : null;
}

export function buildCreateEdgeAdapterPayload(form: EdgeAdapterFormState): EdgeValidationResult<CreateEdgeAdapterRequest> {
  if (!isValidEdgeSlug(form.id) || (form.nodeId && !isValidEdgeSlug(form.nodeId))) return { ok: false, errorKey: "edge.val_slug" };
  if (hasEdgeControlChars(form.name) || !form.name.trim() || form.name.trim().length > 120) return { ok: false, errorKey: "edge.val_adapter_name" };
  if (!EDGE_ADAPTER_KINDS.includes(form.kind)) return { ok: false, errorKey: "edge.val_adapter_kind" };
  if (!isValidEdgeAdapterBaseURL(form.baseUrl)) return { ok: false, errorKey: "edge.val_base_url" };
  const credErr = validateAdapterCreds(form.authScheme, form.authToken, form.authUser, form.authPassword, true);
  if (credErr) return { ok: false, errorKey: credErr };
  const payload: CreateEdgeAdapterRequest = { id: form.id, name: form.name.trim(), kind: form.kind, node_id: form.nodeId || "local-node", auth_scheme: form.authScheme, base_url: form.baseUrl, enabled: form.enabled };
  if (form.authScheme === "bearer") payload.auth_token = form.authToken;
  if (form.authScheme === "basic") { payload.auth_user = form.authUser; payload.auth_password = form.authPassword; }
  return { ok: true, payload };
}

export function buildUpdateEdgeAdapterPayload(form: EdgeAdapterFormState): EdgeValidationResult<UpdateEdgeAdapterRequest> {
  if (hasEdgeControlChars(form.name) || !form.name.trim() || form.name.trim().length > 120) return { ok: false, errorKey: "edge.val_adapter_name" };
  if (form.nodeId && !isValidEdgeSlug(form.nodeId)) return { ok: false, errorKey: "edge.val_slug" };
  if (form.baseUrl !== "" && !isValidEdgeAdapterBaseURL(form.baseUrl)) return { ok: false, errorKey: "edge.val_base_url" };
  if (form.clearCredentials && form.authScheme !== "none") return { ok: false, errorKey: "edge.val_clear_creds_scheme" };
  const credErr = validateAdapterCreds(form.authScheme, form.authToken, form.authUser, form.authPassword, false);
  if (credErr) return { ok: false, errorKey: credErr };
  const payload: UpdateEdgeAdapterRequest = { name: form.name.trim(), node_id: form.nodeId || "local-node", auth_scheme: form.authScheme, enabled: form.enabled };
  if (form.baseUrl !== "") payload.base_url = form.baseUrl;
  if (form.clearCredentials) payload.clear_credentials = true;
  else if (form.authScheme === "bearer" && form.authToken !== "") payload.auth_token = form.authToken;
  else if (form.authScheme === "basic" && (form.authUser !== "" || form.authPassword !== "")) { payload.auth_user = form.authUser; payload.auth_password = form.authPassword; }
  return { ok: true, payload };
}

export function buildUpsertEdgeRoutePayload(input: {
  routeId: string; projectId: string; nodeId: string; domain: string; pathPrefix: string;
  upstreamService: string; upstreamPort: number; tlsMode: EdgeTLSMode; stripPrefix: boolean; approvalId: string; requireTier3: boolean;
}): EdgeValidationResult<UpsertEdgeRouteRequest> {
  if (!isValidEdgeSlug(input.routeId) || !isValidEdgeSlug(input.projectId) || !isValidEdgeSlug(input.upstreamService) || (input.nodeId && !isValidEdgeSlug(input.nodeId))) return { ok: false, errorKey: "edge.val_slug" };
  if (!isValidEdgeDomain(input.domain)) return { ok: false, errorKey: "edge.val_domain" };
  if (!isValidEdgePathPrefix(input.pathPrefix)) return { ok: false, errorKey: "edge.val_path_prefix" };
  if (!isValidEdgeUpstreamPort(input.upstreamPort)) return { ok: false, errorKey: "edge.val_upstream_port" };
  if (hasEdgeControlChars(input.approvalId)) return { ok: false, errorKey: "edge.val_control_chars" };
  const approval = input.approvalId.trim();
  if (input.requireTier3 && !approval) return { ok: false, errorKey: "edge.val_approval_required" };
  const payload: UpsertEdgeRouteRequest = { route_id: input.routeId, project_id: input.projectId, domain: input.domain, path_prefix: input.pathPrefix || "/", upstream_service: input.upstreamService, upstream_port: input.upstreamPort, tls_mode: input.tlsMode, strip_prefix: input.stripPrefix };
  if (input.nodeId) payload.node_id = input.nodeId;
  if (approval) payload.approval_id = approval;
  return { ok: true, payload };
}

export function buildUpsertEdgeDNSPayload(input: EdgeDNSValidationInput & { recordId: string; projectId: string; approvalId: string; requireTier3: boolean }): EdgeValidationResult<UpsertEdgeDNSRecordRequest> {
  if (!isValidEdgeSlug(input.recordId) || !isValidEdgeSlug(input.projectId)) return { ok: false, errorKey: "edge.val_slug" };
  if (!isValidEdgeDNSRecord(input)) return { ok: false, errorKey: "edge.val_dns_record" };
  if (hasEdgeControlChars(input.approvalId)) return { ok: false, errorKey: "edge.val_control_chars" };
  const approval = input.approvalId.trim();
  if (input.requireTier3 && !approval) return { ok: false, errorKey: "edge.val_approval_required" };
  const payload: UpsertEdgeDNSRecordRequest = { record_id: input.recordId, project_id: input.projectId, zone: input.zone, name: input.name, record_type: input.recordType, value: input.value, ttl_seconds: input.ttlSeconds, proxied: input.proxied };
  if (approval) payload.approval_id = approval;
  return { ok: true, payload };
}

export function buildUpsertEdgeCertPayload(input: { id: string; projectId: string; domain: string; monitorId: string; notAfter: string; autoRenew: boolean }): EdgeValidationResult<UpsertEdgeCertificateRequest> {
  if (!isValidEdgeSlug(input.id, { forbidEvaluate: true })) return { ok: false, errorKey: "edge.val_cert_id" };
  if ((input.projectId && !isValidEdgeSlug(input.projectId)) || (input.monitorId && !isValidEdgeSlug(input.monitorId))) return { ok: false, errorKey: "edge.val_slug" };
  if (!isValidEdgeDomain(input.domain)) return { ok: false, errorKey: "edge.val_domain" };
  if (!isValidEdgeRFC3339(input.notAfter)) return { ok: false, errorKey: "edge.val_not_after" };
  const payload: UpsertEdgeCertificateRequest = { id: input.id, domain: input.domain, not_after: input.notAfter, auto_renew: input.autoRenew };
  if (input.projectId) payload.project_id = input.projectId;
  if (input.monitorId) payload.monitor_id = input.monitorId;
  return { ok: true, payload };
}

const clampEdgeLimit = (limit?: number): number | undefined =>
  limit === undefined || !Number.isFinite(limit) ? undefined : Math.max(1, Math.min(500, Math.trunc(limit)));
function buildQuery(entries: Array<[string, string | number | undefined]>): string {
  const params = new URLSearchParams();
  for (const [k, v] of entries) if (v !== undefined && String(v) !== "") params.set(k, String(v));
  const qs = params.toString();
  return qs ? `?${qs}` : "";
}
export const edgeStatusQuery = (nodeId?: string): string => buildQuery([["node_id", nodeId?.trim()]]);
export const edgeAdaptersQuery = (opts: { kind?: string; limit?: number } = {}): string => buildQuery([["kind", opts.kind?.trim()], ["limit", clampEdgeLimit(opts.limit)]]);
export const edgeRoutesQuery = (opts: { projectId?: string; limit?: number } = {}): string => buildQuery([["project_id", opts.projectId?.trim()], ["limit", clampEdgeLimit(opts.limit)]]);
export const edgeDNSQuery = (opts: { projectId?: string; zone?: string; limit?: number } = {}): string => buildQuery([["project_id", opts.projectId?.trim()], ["zone", opts.zone?.trim()], ["limit", clampEdgeLimit(opts.limit)]]);
export const edgeCertsQuery = (opts: { projectId?: string; state?: string; limit?: number } = {}): string => buildQuery([["project_id", opts.projectId?.trim()], ["state", opts.state?.trim()], ["limit", clampEdgeLimit(opts.limit)]]);

export function formatEdgeAdapterSummary(summary?: EdgeAdapterSummary): string {
  if (!summary) return "—";
  const parts: string[] = [];
  if (summary.router_count !== undefined) parts.push(`routers: ${summary.router_count}`);
  if (summary.service_count !== undefined) parts.push(`services: ${summary.service_count}`);
  if (summary.peer_connected !== undefined || summary.peer_total !== undefined) parts.push(`peers: ${summary.peer_connected ?? 0}/${summary.peer_total ?? 0}`);
  if (summary.protection_enabled !== undefined) parts.push(`protection: ${summary.protection_enabled ? "on" : "off"}`);
  if (summary.dns_running !== undefined) parts.push(`dns: ${summary.dns_running ? "up" : "down"}`);
  if (summary.zone_count !== undefined) parts.push(`zones: ${summary.zone_count}`);
  return parts.length > 0 ? parts.join(", ") : "—";
}
export const badgeClassForEdgeAdapter = (enabled: boolean, reachable: boolean): string =>
  !enabled ? "syn-badge syn-badge-muted" : reachable ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn";
export const badgeClassForEdgeStatus = (status: EdgeRouteStatus | string): string =>
  status === "applied" ? "syn-badge syn-badge-ok" : status === "failed" ? "syn-badge syn-badge-danger" : "syn-badge syn-badge-muted";
export const badgeClassForEdgeCertState = (state: EdgeCertificateState | string): string =>
  state === "healthy" ? "syn-badge syn-badge-ok" : state === "renewal_due" ? "syn-badge syn-badge-warn" : state === "critical" || state === "expired" ? "syn-badge syn-badge-danger" : state === "invalid_expiry" ? "syn-badge syn-badge-err" : "syn-badge syn-badge-muted";
export const truncateEdgeDigest = (digest: string): string => (!digest ? "—" : digest.length <= 12 ? digest : `${digest.slice(0, 12)}…`);
