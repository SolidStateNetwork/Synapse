// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/edge* (ADR-013, ADR-017, ADR-018, ADR-036; 0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";
import { edgeAdaptersQuery, edgeCertsQuery, edgeDNSQuery, edgeRoutesQuery, edgeStatusQuery } from "./edgeHelpers.ts";

export type EdgeAdapterKind = "traefik" | "netbird" | "adguard" | "dns_api";
export type EdgeAuthScheme = "none" | "bearer" | "basic";
export type EdgeTLSMode = "auto_tls" | "passthrough" | "internal_only";
export type EdgeRouteStatus = "applied" | "disabled" | "failed";
export type EdgeDNSRecordType = "A" | "AAAA" | "CNAME" | "TXT";
export type EdgeCertificateState = "healthy" | "renewal_due" | "critical" | "expired" | "invalid_expiry";

export interface EdgeAdapterSummary {
  router_count?: number; service_count?: number; peer_total?: number; peer_connected?: number;
  protection_enabled?: boolean; dns_running?: boolean; zone_count?: number;
}

export interface EdgeAdapterTargetView {
  id: string; tenant_id: string; name: string; kind: EdgeAdapterKind; node_id: string;
  auth_scheme: EdgeAuthScheme; enabled: boolean; endpoint_configured: boolean;
  credentials_configured: boolean; last_reachable: boolean; last_error_class: string;
  last_summary?: EdgeAdapterSummary; last_checked_at: string; created_at: string; updated_at: string;
}

// External request DTOs omit actor, tenant_id, legacy_path, and source (server uses DisallowUnknownFields).
export interface CreateEdgeAdapterRequest {
  id: string; name: string; kind: EdgeAdapterKind; node_id?: string; auth_scheme?: EdgeAuthScheme;
  base_url?: string; auth_token?: string; auth_user?: string; auth_password?: string;
  clear_credentials?: boolean; enabled: boolean;
}

// PATCH omits id and kind (immutable server-side identity/type).
export interface UpdateEdgeAdapterRequest {
  name?: string; node_id?: string; auth_scheme?: EdgeAuthScheme; base_url?: string;
  auth_token?: string; auth_user?: string; auth_password?: string;
  clear_credentials?: boolean; enabled?: boolean;
}

export interface EdgeRouteRecord {
  id: string; tenant_id: string; project_id: string; node_id: string; domain: string;
  path_prefix: string; upstream_service: string; upstream_port: number; tls_mode: EdgeTLSMode;
  strip_prefix: boolean; autonomy_tier: string; approval_id: string; checkpoint_id: string;
  plan_sha256: string; current_status: EdgeRouteStatus; status_reason: string; source: string;
  created_at: string; updated_at: string;
}

export interface UpsertEdgeRouteRequest {
  route_id?: string; project_id: string; node_id?: string; domain: string; path_prefix?: string;
  upstream_service: string; upstream_port: number; tls_mode?: EdgeTLSMode; strip_prefix?: boolean;
  approval_id?: string;
}

export interface EdgeDNSRecord {
  id: string; tenant_id: string; project_id: string; zone: string; name: string;
  record_type: EdgeDNSRecordType; value: string; ttl_seconds: number; proxied: boolean;
  autonomy_tier: string; approval_id: string; checkpoint_id: string; plan_sha256: string;
  current_status: EdgeRouteStatus; status_reason: string; created_at: string; updated_at: string;
}

export interface UpsertEdgeDNSRecordRequest {
  record_id?: string; project_id: string; zone: string; name: string; record_type: EdgeDNSRecordType;
  value: string; ttl_seconds?: number; proxied?: boolean; approval_id?: string;
}

export interface EdgeCertificateRecord {
  id: string; tenant_id: string; project_id: string; domain: string; monitor_id: string;
  not_after: string; auto_renew: boolean; state: EdgeCertificateState; days_left: number;
  renew_recommended: boolean; last_renewed_at: string; last_evaluated_at: string;
  source: string; created_at: string; updated_at: string;
}

export interface UpsertEdgeCertificateRequest {
  id?: string; project_id?: string; domain: string; monitor_id?: string; not_after: string; auto_renew: boolean;
}

export interface EdgeCertificateEvaluationSummary {
  total: number; healthy: number; renewal_due: number; critical: number; expired: number; invalid_expiry: number;
}

export interface EdgeCertificateEvalResult {
  cert_id: string; domain: string; not_after: string; auto_renew: boolean; monitor_id?: string;
  state: EdgeCertificateState; days_left: number; renew_recommended: boolean;
}

export interface EdgeCertificateEvaluation {
  ok: boolean; now_utc: string; warn_days: number; critical_days: number;
  results: EdgeCertificateEvalResult[]; summary: EdgeCertificateEvaluationSummary;
}

interface ShadowOk { ok: boolean; mode: "shadow" }
export interface EdgeStatusResponse extends ShadowOk {
  node_id: string; module_available: boolean; applier_available: boolean;
  adapter_count: number; route_count: number; dns_record_count: number; certificate_count: number;
}
export interface EdgeAdaptersResponse extends ShadowOk { module_available: boolean; adapters: EdgeAdapterTargetView[] }
export interface EdgeAdapterResponse extends ShadowOk { adapter: EdgeAdapterTargetView }
export interface EdgeRoutesResponse extends ShadowOk { module_available: boolean; applier_available: boolean; routes: EdgeRouteRecord[] }
export interface EdgeRouteResponse extends ShadowOk { route: EdgeRouteRecord }
export interface EdgeDNSListResponse extends ShadowOk { module_available: boolean; applier_available: boolean; records: EdgeDNSRecord[] }
export interface EdgeDNSResponse extends ShadowOk { record: EdgeDNSRecord }
export interface EdgeCertificatesResponse extends ShadowOk { module_available: boolean; certificates: EdgeCertificateRecord[] }
export interface EdgeCertificateResponse extends ShadowOk { certificate: EdgeCertificateRecord }
export interface EdgeCertEvaluationResponse extends ShadowOk { evaluation: EdgeCertificateEvaluation }
export interface EdgeDeleteResponse extends ShadowOk { deleted: string }
export interface EdgeLegacyImportResponse extends ShadowOk { project_id: string; imported: number; skipped: number }
export interface EdgeApiOptions { csrfToken?: string; fetchImpl?: FetchLike }

const enc = (value: string): string => encodeURIComponent(value);

export async function getEdgeStatus(opts: EdgeApiOptions & { nodeId?: string } = {}): Promise<EdgeStatusResponse> {
  return requestApiV2<EdgeStatusResponse>(`/edge/status${edgeStatusQuery(opts.nodeId)}`, { fetchImpl: opts.fetchImpl });
}
export async function listEdgeAdapters(opts: EdgeApiOptions & { kind?: string; limit?: number } = {}): Promise<EdgeAdaptersResponse> {
  return requestApiV2<EdgeAdaptersResponse>(`/edge/adapters${edgeAdaptersQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getEdgeAdapter(id: string, opts: EdgeApiOptions = {}): Promise<EdgeAdapterResponse> {
  return requestApiV2<EdgeAdapterResponse>(`/edge/adapters/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function createEdgeAdapter(payload: CreateEdgeAdapterRequest, opts: EdgeApiOptions = {}): Promise<EdgeAdapterResponse> {
  return requestApiV2<EdgeAdapterResponse>("/edge/adapters", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function updateEdgeAdapter(id: string, payload: UpdateEdgeAdapterRequest, opts: EdgeApiOptions = {}): Promise<EdgeAdapterResponse> {
  const { id: _i, kind: _k, ...clean } = payload as UpdateEdgeAdapterRequest & { id?: unknown; kind?: unknown };
  void _i; void _k;
  return requestApiV2<EdgeAdapterResponse>(`/edge/adapters/${enc(id)}`, { method: "PATCH", csrfToken: opts.csrfToken, body: clean, fetchImpl: opts.fetchImpl });
}
export async function deleteEdgeAdapter(id: string, opts: EdgeApiOptions = {}): Promise<EdgeDeleteResponse> {
  return requestApiV2<EdgeDeleteResponse>(`/edge/adapters/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function probeEdgeAdapter(id: string, opts: EdgeApiOptions = {}): Promise<EdgeAdapterResponse> {
  return requestApiV2<EdgeAdapterResponse>(`/edge/adapters/${enc(id)}/probe`, { method: "POST", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function listEdgeRoutes(opts: EdgeApiOptions & { projectId?: string; limit?: number } = {}): Promise<EdgeRoutesResponse> {
  return requestApiV2<EdgeRoutesResponse>(`/edge/routes${edgeRoutesQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getEdgeRoute(id: string, opts: EdgeApiOptions = {}): Promise<EdgeRouteResponse> {
  return requestApiV2<EdgeRouteResponse>(`/edge/routes/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function upsertEdgeRoute(payload: UpsertEdgeRouteRequest, opts: EdgeApiOptions = {}): Promise<EdgeRouteResponse> {
  return requestApiV2<EdgeRouteResponse>("/edge/routes", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteEdgeRoute(id: string, approvalId = "", opts: EdgeApiOptions = {}): Promise<EdgeDeleteResponse> {
  const trimmed = approvalId.trim();
  return requestApiV2<EdgeDeleteResponse>(`/edge/routes/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, body: trimmed ? { approval_id: trimmed } : undefined, fetchImpl: opts.fetchImpl });
}
export async function listEdgeDNSRecords(opts: EdgeApiOptions & { projectId?: string; zone?: string; limit?: number } = {}): Promise<EdgeDNSListResponse> {
  return requestApiV2<EdgeDNSListResponse>(`/edge/dns${edgeDNSQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getEdgeDNSRecord(id: string, opts: EdgeApiOptions = {}): Promise<EdgeDNSResponse> {
  return requestApiV2<EdgeDNSResponse>(`/edge/dns/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function upsertEdgeDNSRecord(payload: UpsertEdgeDNSRecordRequest, opts: EdgeApiOptions = {}): Promise<EdgeDNSResponse> {
  return requestApiV2<EdgeDNSResponse>("/edge/dns", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteEdgeDNSRecord(id: string, approvalId = "", opts: EdgeApiOptions = {}): Promise<EdgeDeleteResponse> {
  const trimmed = approvalId.trim();
  return requestApiV2<EdgeDeleteResponse>(`/edge/dns/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, body: trimmed ? { approval_id: trimmed } : undefined, fetchImpl: opts.fetchImpl });
}
export async function listEdgeCertificates(opts: EdgeApiOptions & { projectId?: string; state?: string; limit?: number } = {}): Promise<EdgeCertificatesResponse> {
  return requestApiV2<EdgeCertificatesResponse>(`/edge/certificates${edgeCertsQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getEdgeCertificate(id: string, opts: EdgeApiOptions = {}): Promise<EdgeCertificateResponse> {
  return requestApiV2<EdgeCertificateResponse>(`/edge/certificates/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function upsertEdgeCertificate(payload: UpsertEdgeCertificateRequest, opts: EdgeApiOptions = {}): Promise<EdgeCertificateResponse> {
  return requestApiV2<EdgeCertificateResponse>("/edge/certificates", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteEdgeCertificate(id: string, opts: EdgeApiOptions = {}): Promise<EdgeDeleteResponse> {
  return requestApiV2<EdgeDeleteResponse>(`/edge/certificates/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function evaluateEdgeCertificates(payload: { warn_days?: number; critical_days?: number } = {}, opts: EdgeApiOptions = {}): Promise<EdgeCertEvaluationResponse> {
  return requestApiV2<EdgeCertEvaluationResponse>("/edge/certificates/evaluate", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function renewEdgeCertificate(id: string, notAfter: string, opts: EdgeApiOptions = {}): Promise<EdgeCertificateResponse> {
  return requestApiV2<EdgeCertificateResponse>(`/edge/certificates/${enc(id)}/renew`, { method: "POST", csrfToken: opts.csrfToken, body: { not_after: notAfter }, fetchImpl: opts.fetchImpl });
}
export async function importLegacyEdgeDomains(projectId: string, opts: EdgeApiOptions = {}): Promise<EdgeLegacyImportResponse> {
  return requestApiV2<EdgeLegacyImportResponse>("/edge/import-legacy", { method: "POST", csrfToken: opts.csrfToken, body: { project_id: projectId }, fetchImpl: opts.fetchImpl });
}
