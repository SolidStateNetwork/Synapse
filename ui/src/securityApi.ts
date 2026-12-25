// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/security* (0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";
import {
  securityBlocklistQuery,
  securityFIMQuery,
  securityFindingsQuery,
  securityLAPIQuery,
  securityScoresQuery,
  securityStatusQuery,
} from "./securityHelpers.ts";

export type SecurityLAPIEndpointMode = "both" | "decisions" | "alerts";
export type SecurityLAPIAuthScheme = "none" | "api_key" | "bearer";
export type SecurityBlocklistProtocol = "any" | "tcp" | "udp";
export type SecurityBlocklistStatus = "applied" | "disabled" | "failed";
export type SecurityFindingCategory = "intrusion" | "fim" | "lapi" | "blocklist";
export type SecurityFindingStatus = "open" | "resolved";
export type SecuritySeverity = "low" | "medium" | "high" | "critical";

export interface SecurityLAPISummary {
  active_decisions: number;
  ban_decisions: number;
  captcha_decisions: number;
  alert_count: number;
  remediation_alerts: number;
}

export interface SecurityLAPITargetView {
  id: string; tenant_id: string; name: string; node_id: string;
  endpoint_mode: SecurityLAPIEndpointMode; auth_scheme: SecurityLAPIAuthScheme;
  enabled: boolean; endpoint_configured: boolean; credentials_configured: boolean;
  last_reachable: boolean; last_error_class: string; last_summary?: SecurityLAPISummary;
  last_checked_at: string; created_at: string; updated_at: string;
}

// External request DTOs omit actor, tenant_id, and source (server uses DisallowUnknownFields).
export interface CreateSecurityLAPITargetRequest {
  id: string; name: string; node_id?: string; endpoint_mode?: SecurityLAPIEndpointMode;
  auth_scheme?: SecurityLAPIAuthScheme; base_url?: string; auth_token?: string;
  clear_credentials?: boolean; enabled: boolean;
}

// PATCH omits id and kind (immutable server-side identity).
export interface UpdateSecurityLAPITargetRequest {
  name?: string; node_id?: string; endpoint_mode?: SecurityLAPIEndpointMode;
  auth_scheme?: SecurityLAPIAuthScheme; base_url?: string; auth_token?: string;
  clear_credentials?: boolean; enabled?: boolean;
}

export interface SecurityFIMFileEntry {
  path: string;
  sha256: string;
  mode?: string;
}

export interface SecurityFIMBaselineRecord {
  id: string; tenant_id: string; project_id: string; node_id: string; name: string;
  files_json: string; baseline_sha256: string; last_status: string;
  last_modified_count: number; last_added_count: number; last_removed_count: number;
  last_evaluated_at: string; created_at: string; updated_at: string;
}

export interface UpsertSecurityFIMBaselineRequest {
  id?: string; project_id: string; node_id?: string; name: string; files: SecurityFIMFileEntry[];
}

export interface SecurityFIMEntryResult {
  path: string; status: string; reason?: string;
  expected_sha256?: string; observed_sha256?: string; expected_mode?: string; observed_mode?: string;
}

export interface SecurityFIMSummary {
  total_paths: number; unchanged: number; modified: number; added: number; removed: number; drift_detected: boolean;
}

export interface SecurityFIMEvaluation {
  ok: boolean; baseline_id: string; node_id: string; evaluated_at: string;
  baseline_sha256: string; observed_sha256: string; results: SecurityFIMEntryResult[]; summary: SecurityFIMSummary;
}

export interface SecurityBlocklistRecord {
  id: string; tenant_id: string; project_id: string; node_id: string;
  cidr_or_ip: string; protocol: SecurityBlocklistProtocol; port: number; reason: string;
  autonomy_tier: string; approval_id: string; checkpoint_id: string; plan_sha256: string;
  current_status: SecurityBlocklistStatus; status_reason: string; created_at: string; updated_at: string;
}

export interface UpsertSecurityBlocklistRequest {
  entry_id?: string; project_id: string; node_id?: string; cidr_or_ip: string;
  protocol?: SecurityBlocklistProtocol; port?: number; ssh_port?: number;
  reason?: string; protected_cidrs?: string[]; approval_id?: string;
}

export interface SecurityFindingRecord {
  id: string; tenant_id: string; project_id: string; node_id: string;
  category: SecurityFindingCategory; baseline_id: string; lapi_target_id: string;
  code: string; severity: SecuritySeverity; status: SecurityFindingStatus;
  summary: string; event_count: number; source: string;
  first_seen_at: string; last_seen_at: string; resolved_at: string;
}

export interface SecurityIntrusionEventInput {
  kind?: string; code?: string; severity?: string; username?: string;
  message?: string; occurred_at?: string; timestamp_unix?: number;
}

export interface EvaluateSecurityIntrusionRequest {
  project_id?: string; node_id?: string; window_seconds?: number;
  burst_threshold?: number; critical_threshold?: number; events: SecurityIntrusionEventInput[];
}

export interface SecurityIntrusionFinding {
  kind: string; code?: string; severity?: string; username?: string; message?: string; occurred_at: string;
}

export interface SecurityIntrusionEvaluation {
  ok: boolean; node_id: string; now_utc: string; window_seconds: number;
  burst_threshold: number; critical_threshold: number; severity: string;
  intrusion_detected: boolean; total_events: number; in_window_events: number;
  ssh_failures: number; root_ssh_failures: number; anomaly_events: number;
  findings: SecurityIntrusionFinding[];
}

export interface PublishSecurityAnomalyRequest {
  topic?: string; project_id?: string; node_id?: string;
  code?: string; severity?: string; message?: string;
}

export interface SecurityScorePenalties {
  fim?: number; intrusion?: number; lapi?: number; anti_lockout?: number; blocklist?: number;
}

export interface SecurityAuditScoreRecord {
  id: string; tenant_id: string; project_id: string; node_id: string;
  score: number; grade: string; fim_drift_count: number; open_intrusion_count: number;
  lapi_reachable: boolean; anti_lockout_active: boolean; failed_blocklist_count: number;
  penalties_json: string; evaluated_at: string;
}

export interface EvaluateSecurityScoreRequest {
  project_id: string; node_id?: string; anti_lockout_active?: boolean;
}

interface ShadowOk { ok: boolean; mode: "shadow" }
export interface SecurityStatusResponse extends ShadowOk {
  node_id: string; module_available: boolean; applier_available: boolean;
  lapi_target_count: number; fim_baseline_count: number; open_finding_count: number;
  blocklist_count: number; score_count: number;
}
export interface SecurityLAPIListResponse extends ShadowOk { module_available: boolean; targets: SecurityLAPITargetView[] }
export interface SecurityLAPITargetResponse extends ShadowOk { target: SecurityLAPITargetView }
export interface SecurityFIMListResponse extends ShadowOk { module_available: boolean; baselines: SecurityFIMBaselineRecord[] }
export interface SecurityFIMBaselineResponse extends ShadowOk { baseline: SecurityFIMBaselineRecord }
export interface SecurityFIMEvaluationResponse extends ShadowOk { evaluation: SecurityFIMEvaluation }
export interface SecurityBlocklistListResponse extends ShadowOk { module_available: boolean; applier_available: boolean; entries: SecurityBlocklistRecord[] }
export interface SecurityBlocklistEntryResponse extends ShadowOk { entry: SecurityBlocklistRecord }
export interface SecurityFindingsListResponse extends ShadowOk { findings: SecurityFindingRecord[] }
export interface SecurityResolveResponse extends ShadowOk { resolved: string }
export interface SecurityIntrusionResponse extends ShadowOk { evaluation: SecurityIntrusionEvaluation }
export interface SecurityAnomalyResponse extends ShadowOk { published: boolean }
export interface SecurityScoresListResponse extends ShadowOk { scores: SecurityAuditScoreRecord[] }
export interface SecurityScoreResponse extends ShadowOk { score: SecurityAuditScoreRecord }
export interface SecurityDeleteResponse extends ShadowOk { deleted: string }
export interface SecurityApiOptions { csrfToken?: string; fetchImpl?: FetchLike }

const enc = (value: string): string => encodeURIComponent(value);

export async function getSecurityStatus(opts: SecurityApiOptions & { nodeId?: string } = {}): Promise<SecurityStatusResponse> {
  return requestApiV2<SecurityStatusResponse>(`/security/status${securityStatusQuery(opts.nodeId)}`, { fetchImpl: opts.fetchImpl });
}
export async function listSecurityLAPITargets(opts: SecurityApiOptions & { nodeId?: string; limit?: number } = {}): Promise<SecurityLAPIListResponse> {
  return requestApiV2<SecurityLAPIListResponse>(`/security/lapi${securityLAPIQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getSecurityLAPITarget(id: string, opts: SecurityApiOptions = {}): Promise<SecurityLAPITargetResponse> {
  return requestApiV2<SecurityLAPITargetResponse>(`/security/lapi/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function createSecurityLAPITarget(payload: CreateSecurityLAPITargetRequest, opts: SecurityApiOptions = {}): Promise<SecurityLAPITargetResponse> {
  return requestApiV2<SecurityLAPITargetResponse>("/security/lapi", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function updateSecurityLAPITarget(id: string, payload: UpdateSecurityLAPITargetRequest, opts: SecurityApiOptions = {}): Promise<SecurityLAPITargetResponse> {
  const { id: _i, kind: _k, ...clean } = payload as UpdateSecurityLAPITargetRequest & { id?: unknown; kind?: unknown };
  void _i; void _k;
  return requestApiV2<SecurityLAPITargetResponse>(`/security/lapi/${enc(id)}`, { method: "PATCH", csrfToken: opts.csrfToken, body: clean, fetchImpl: opts.fetchImpl });
}
export async function deleteSecurityLAPITarget(id: string, opts: SecurityApiOptions = {}): Promise<SecurityDeleteResponse> {
  return requestApiV2<SecurityDeleteResponse>(`/security/lapi/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function probeSecurityLAPITarget(id: string, opts: SecurityApiOptions = {}): Promise<SecurityLAPITargetResponse> {
  return requestApiV2<SecurityLAPITargetResponse>(`/security/lapi/${enc(id)}/probe`, { method: "POST", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function listSecurityFIMBaselines(opts: SecurityApiOptions & { projectId?: string; nodeId?: string; limit?: number } = {}): Promise<SecurityFIMListResponse> {
  return requestApiV2<SecurityFIMListResponse>(`/security/fim${securityFIMQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getSecurityFIMBaseline(id: string, opts: SecurityApiOptions = {}): Promise<SecurityFIMBaselineResponse> {
  return requestApiV2<SecurityFIMBaselineResponse>(`/security/fim/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function upsertSecurityFIMBaseline(payload: UpsertSecurityFIMBaselineRequest, opts: SecurityApiOptions = {}): Promise<SecurityFIMBaselineResponse> {
  return requestApiV2<SecurityFIMBaselineResponse>("/security/fim", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteSecurityFIMBaseline(id: string, opts: SecurityApiOptions = {}): Promise<SecurityDeleteResponse> {
  return requestApiV2<SecurityDeleteResponse>(`/security/fim/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function evaluateSecurityFIMBaseline(id: string, observed: SecurityFIMFileEntry[], opts: SecurityApiOptions = {}): Promise<SecurityFIMEvaluationResponse> {
  return requestApiV2<SecurityFIMEvaluationResponse>(`/security/fim/${enc(id)}/evaluate`, { method: "POST", csrfToken: opts.csrfToken, body: { observed }, fetchImpl: opts.fetchImpl });
}
export async function listSecurityBlocklist(opts: SecurityApiOptions & { projectId?: string; nodeId?: string; status?: string; limit?: number } = {}): Promise<SecurityBlocklistListResponse> {
  return requestApiV2<SecurityBlocklistListResponse>(`/security/blocklist${securityBlocklistQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getSecurityBlocklistEntry(id: string, opts: SecurityApiOptions = {}): Promise<SecurityBlocklistEntryResponse> {
  return requestApiV2<SecurityBlocklistEntryResponse>(`/security/blocklist/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function upsertSecurityBlocklistEntry(payload: UpsertSecurityBlocklistRequest, opts: SecurityApiOptions = {}): Promise<SecurityBlocklistEntryResponse> {
  return requestApiV2<SecurityBlocklistEntryResponse>("/security/blocklist", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteSecurityBlocklistEntry(id: string, approvalId = "", opts: SecurityApiOptions = {}): Promise<SecurityDeleteResponse> {
  const trimmed = approvalId.trim();
  return requestApiV2<SecurityDeleteResponse>(`/security/blocklist/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, body: trimmed ? { approval_id: trimmed } : undefined, fetchImpl: opts.fetchImpl });
}
export async function listSecurityFindings(opts: SecurityApiOptions & { projectId?: string; nodeId?: string; category?: string; status?: string; limit?: number } = {}): Promise<SecurityFindingsListResponse> {
  return requestApiV2<SecurityFindingsListResponse>(`/security/findings${securityFindingsQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function resolveSecurityFinding(id: string, opts: SecurityApiOptions = {}): Promise<SecurityResolveResponse> {
  return requestApiV2<SecurityResolveResponse>(`/security/findings/${enc(id)}/resolve`, { method: "POST", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function deleteSecurityFinding(id: string, opts: SecurityApiOptions = {}): Promise<SecurityDeleteResponse> {
  return requestApiV2<SecurityDeleteResponse>(`/security/findings/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function evaluateSecurityIntrusion(payload: EvaluateSecurityIntrusionRequest, opts: SecurityApiOptions = {}): Promise<SecurityIntrusionResponse> {
  return requestApiV2<SecurityIntrusionResponse>("/security/intrusion/evaluate", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function publishSecurityAnomaly(payload: PublishSecurityAnomalyRequest, opts: SecurityApiOptions = {}): Promise<SecurityAnomalyResponse> {
  return requestApiV2<SecurityAnomalyResponse>("/security/anomalies", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function listSecurityScores(opts: SecurityApiOptions & { projectId?: string; nodeId?: string; limit?: number } = {}): Promise<SecurityScoresListResponse> {
  return requestApiV2<SecurityScoresListResponse>(`/security/scores${securityScoresQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function evaluateSecurityScore(payload: EvaluateSecurityScoreRequest, opts: SecurityApiOptions = {}): Promise<SecurityScoreResponse> {
  return requestApiV2<SecurityScoreResponse>("/security/scores/evaluate", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteSecurityScore(id: string, opts: SecurityApiOptions = {}): Promise<SecurityDeleteResponse> {
  return requestApiV2<SecurityDeleteResponse>(`/security/scores/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
