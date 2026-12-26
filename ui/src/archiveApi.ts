// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/archive* (0 any).
import { ApiV2Error, type FetchLike, assertApiV2Path, requestApiV2 } from "./api.ts";
import {
  archivePoliciesQuery,
  archiveReportsQuery,
  archiveRollupsQuery,
  archiveSnapshotsQuery,
  sanitizeArchiveFilename,
} from "./archiveHelpers.ts";

export type ArchiveMetricKind = "cpu_pct" | "ram_pct" | "disk_pct" | "availability_pct" | "latency_ms";
export type ArchiveWindowKind = "hourly" | "daily" | "monthly";
export type ArchiveComplianceStatus = "compliant" | "attention_required" | "non_compliant";
export type ArchiveReportExportFormat = "json" | "markdown";

export interface ArchivePolicyRecord {
  id: string;
  tenant_id: string;
  project_id: string;
  node_id: string;
  name: string;
  metric_kind: ArchiveMetricKind;
  window_kind: ArchiveWindowKind;
  retention_days: number;
  enabled: boolean;
  last_pruned_at: string;
  created_at: string;
  updated_at: string;
}

export interface ArchiveRollupRecord {
  id: string;
  tenant_id: string;
  project_id: string;
  node_id: string;
  policy_id: string;
  metric_kind: ArchiveMetricKind;
  window_kind: ArchiveWindowKind;
  bucket_start: string;
  bucket_end: string;
  sample_count: number;
  min_value: number;
  max_value: number;
  avg_value: number;
  p95_value: number;
  rollup_sha256: string;
  created_at: string;
}

export interface ArchivePruneResult {
  policies_pruned: number;
  rollups_deleted: number;
  digests_deleted: number;
  reports_deleted: number;
  files_removed: number;
  files_failed: number;
}

export interface ArchiveSignedDigestRecord {
  id: string;
  tenant_id: string;
  project_id: string;
  policy_id: string;
  first_seq: number;
  last_seq: number;
  entry_count: number;
  head_hash: string;
  tip_hash: string;
  prev_snapshot_sha256: string;
  snapshot_sha256: string;
  signer_fingerprint: string;
  signature_hmac_sha256: string;
  artifact_rel_path: string;
  verified: boolean;
  verified_at: string;
  sealed_at: string;
}

export interface ArchiveComplianceReportRecord {
  id: string;
  tenant_id: string;
  project_id: string;
  policy_id: string;
  period_label: string;
  overall_status: ArchiveComplianceStatus;
  summary_json: string;
  markdown: string;
  redactions_applied: number;
  content_sha256: string;
  generated_at: string;
}

export interface ArchiveVerificationResult {
  valid: boolean;
  signature_valid: boolean;
  chain_valid: boolean;
  snapshot_id: string;
  error_class?: string;
  broken_at_seq?: number;
}

export interface ArchiveDownloadResult {
  filename: string;
  contentType: string;
  text: string;
}

// External request DTOs omit spoofable actor, signing_key_b64, known_secrets,
// ignore_dup, entries, and sla_rollups (server enforces DisallowUnknownFields).
export interface CreateArchivePolicyRequest {
  id: string;
  tenant_id?: string;
  project_id: string;
  node_id?: string;
  name: string;
  metric_kind: ArchiveMetricKind;
  window_kind: ArchiveWindowKind;
  retention_days: number;
  enabled: boolean;
}

// PATCH omits immutable id, tenant_id, and project_id.
export interface UpdateArchivePolicyRequest {
  node_id?: string;
  name?: string;
  metric_kind?: ArchiveMetricKind;
  window_kind?: ArchiveWindowKind;
  retention_days?: number;
  enabled?: boolean;
}

export interface PruneArchiveRequest {
  policy_id?: string;
}

export interface ArchiveRollupSampleInput {
  ts?: string;
  value: number;
}

export interface CompactArchiveRollupRequest {
  id?: string;
  tenant_id?: string;
  project_id: string;
  node_id?: string;
  policy_id?: string;
  metric_kind: ArchiveMetricKind;
  window_kind: ArchiveWindowKind;
  bucket_start: string;
  bucket_end: string;
  samples: ArchiveRollupSampleInput[];
}

export interface SealArchiveSnapshotRequest {
  snapshot_id?: string;
  tenant_id?: string;
  project_id?: string;
  policy_id?: string;
  from_seq?: number;
  to_seq?: number;
  prev_snapshot_sha256?: string;
}

export interface VerifyArchiveSnapshotRequest {
  expected_snapshot_sha256?: string;
  expected_prev_snapshot_sha256?: string;
}

export interface GenerateArchiveReportRequest {
  report_id?: string;
  tenant_id?: string;
  project_id: string;
  policy_id?: string;
  period_label: string;
  notes?: string;
}

interface ShadowOk {
  ok: boolean;
  mode: "shadow";
}

export interface ArchiveStatusResponse extends ShadowOk {
  module_available: boolean;
  policy_count: number;
  rollup_count: number;
  digest_count: number;
  report_count: number;
}

export interface ArchivePoliciesListResponse extends ShadowOk {
  module_available: boolean;
  policies: ArchivePolicyRecord[];
}
export interface ArchivePolicyResponse extends ShadowOk {
  policy: ArchivePolicyRecord;
}
export interface ArchivePruneResponse extends ShadowOk {
  result: ArchivePruneResult;
}
export interface ArchiveRollupsListResponse extends ShadowOk {
  module_available: boolean;
  rollups: ArchiveRollupRecord[];
}
export interface ArchiveRollupResponse extends ShadowOk {
  rollup: ArchiveRollupRecord;
}
export interface ArchiveSnapshotsListResponse extends ShadowOk {
  module_available: boolean;
  snapshots: ArchiveSignedDigestRecord[];
}
export interface ArchiveSnapshotResponse extends ShadowOk {
  snapshot: ArchiveSignedDigestRecord;
}
export interface ArchiveVerifyResponse extends ShadowOk {
  verification: ArchiveVerificationResult;
}
export interface ArchiveReportsListResponse extends ShadowOk {
  module_available: boolean;
  reports: ArchiveComplianceReportRecord[];
}
export interface ArchiveReportResponse extends ShadowOk {
  report: ArchiveComplianceReportRecord;
}
export interface ArchiveDeleteResponse extends ShadowOk {
  deleted: string;
}
export interface ArchiveApiOptions {
  csrfToken?: string;
  fetchImpl?: FetchLike;
}

const enc = (value: string): string => encodeURIComponent(value);

function parseFilenameHeader(disposition: string | null, fallback: string): string {
  if (!disposition) return fallback;
  const match = disposition.match(/filename="([^"]+)"/i) ?? disposition.match(/filename=([^;\s]+)/i);
  return sanitizeArchiveFilename(match?.[1], fallback);
}

async function requestArchiveDownload(
  subPath: string,
  accept: string,
  fallbackFilename: string,
  opts: ArchiveApiOptions = {}
): Promise<ArchiveDownloadResult> {
  const url = assertApiV2Path(subPath);
  const doFetch: FetchLike = opts.fetchImpl ?? ((u, i) => fetch(u, i));
  let res: Response;
  try {
    res = await doFetch(url, {
      method: "GET",
      credentials: "same-origin",
      headers: { Accept: accept },
    });
  } catch (err) {
    throw new ApiV2Error(err instanceof Error ? err.message : "Network request failed", {
      status: 0,
      isNetworkError: true,
    });
  }

  if (!res.ok) {
    const payload = (await res.json().catch(() => ({ error: `HTTP ${res.status}` }))) as { error?: string };
    throw new ApiV2Error(payload.error || `Request failed with HTTP ${res.status}`, {
      status: res.status,
      serverError: payload.error,
    });
  }

  return {
    filename: parseFilenameHeader(res.headers.get("Content-Disposition"), fallbackFilename),
    contentType: res.headers.get("Content-Type") || accept,
    text: await res.text(),
  };
}

export async function getArchiveStatus(opts: ArchiveApiOptions = {}): Promise<ArchiveStatusResponse> {
  return requestApiV2<ArchiveStatusResponse>("/archive/status", { fetchImpl: opts.fetchImpl });
}

export async function listArchivePolicies(
  opts: ArchiveApiOptions & { tenantId?: string; projectId?: string; limit?: number } = {}
): Promise<ArchivePoliciesListResponse> {
  return requestApiV2<ArchivePoliciesListResponse>(`/archive/policies${archivePoliciesQuery(opts)}`, {
    fetchImpl: opts.fetchImpl,
  });
}

export async function getArchivePolicy(id: string, opts: ArchiveApiOptions = {}): Promise<ArchivePolicyResponse> {
  return requestApiV2<ArchivePolicyResponse>(`/archive/policies/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}

export async function createArchivePolicy(
  payload: CreateArchivePolicyRequest,
  opts: ArchiveApiOptions = {}
): Promise<ArchivePolicyResponse> {
  return requestApiV2<ArchivePolicyResponse>("/archive/policies", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { ...payload },
    fetchImpl: opts.fetchImpl,
  });
}

export async function updateArchivePolicy(
  id: string,
  payload: UpdateArchivePolicyRequest,
  opts: ArchiveApiOptions = {}
): Promise<ArchivePolicyResponse> {
  const { id: _i, tenant_id: _t, project_id: _p, ...clean } = payload as UpdateArchivePolicyRequest & {
    id?: unknown;
    tenant_id?: unknown;
    project_id?: unknown;
  };
  void _i;
  void _t;
  void _p;
  return requestApiV2<ArchivePolicyResponse>(`/archive/policies/${enc(id)}`, {
    method: "PATCH",
    csrfToken: opts.csrfToken,
    body: clean,
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteArchivePolicy(id: string, opts: ArchiveApiOptions = {}): Promise<ArchiveDeleteResponse> {
  return requestApiV2<ArchiveDeleteResponse>(`/archive/policies/${enc(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

export async function pruneArchivePolicies(
  payload: PruneArchiveRequest = {},
  opts: ArchiveApiOptions = {}
): Promise<ArchivePruneResponse> {
  const policyId = payload.policy_id?.trim();
  return requestApiV2<ArchivePruneResponse>("/archive/policies/prune", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: policyId ? { policy_id: policyId } : {},
    fetchImpl: opts.fetchImpl,
  });
}

export async function listArchiveRollups(
  opts: ArchiveApiOptions & {
    tenantId?: string;
    projectId?: string;
    nodeId?: string;
    metricKind?: string;
    windowKind?: string;
    limit?: number;
  } = {}
): Promise<ArchiveRollupsListResponse> {
  return requestApiV2<ArchiveRollupsListResponse>(`/archive/rollups${archiveRollupsQuery(opts)}`, {
    fetchImpl: opts.fetchImpl,
  });
}

export async function compactArchiveRollup(
  payload: CompactArchiveRollupRequest,
  opts: ArchiveApiOptions = {}
): Promise<ArchiveRollupResponse> {
  return requestApiV2<ArchiveRollupResponse>("/archive/rollups/compact", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { ...payload },
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteArchiveRollup(id: string, opts: ArchiveApiOptions = {}): Promise<ArchiveDeleteResponse> {
  return requestApiV2<ArchiveDeleteResponse>(`/archive/rollups/${enc(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

export async function listArchiveSnapshots(
  opts: ArchiveApiOptions & { tenantId?: string; projectId?: string; limit?: number } = {}
): Promise<ArchiveSnapshotsListResponse> {
  return requestApiV2<ArchiveSnapshotsListResponse>(`/archive/snapshots${archiveSnapshotsQuery(opts)}`, {
    fetchImpl: opts.fetchImpl,
  });
}

export async function sealArchiveSnapshot(
  payload: SealArchiveSnapshotRequest = {},
  opts: ArchiveApiOptions = {}
): Promise<ArchiveSnapshotResponse> {
  return requestApiV2<ArchiveSnapshotResponse>("/archive/snapshots/seal", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { ...payload },
    fetchImpl: opts.fetchImpl,
  });
}

export async function verifyArchiveSnapshot(
  id: string,
  payload: VerifyArchiveSnapshotRequest = {},
  opts: ArchiveApiOptions = {}
): Promise<ArchiveVerifyResponse> {
  return requestApiV2<ArchiveVerifyResponse>(`/archive/snapshots/${enc(id)}/verify`, {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { ...payload },
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteArchiveSnapshot(id: string, opts: ArchiveApiOptions = {}): Promise<ArchiveDeleteResponse> {
  return requestApiV2<ArchiveDeleteResponse>(`/archive/snapshots/${enc(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

/** Admin-only raw AuditSnapshot.json download (does not expect an { ok: true } envelope). */
export async function exportArchiveSnapshot(id: string, opts: ArchiveApiOptions = {}): Promise<ArchiveDownloadResult> {
  return requestArchiveDownload(
    `/archive/snapshots/${enc(id)}/export`,
    "application/json",
    sanitizeArchiveFilename(`${id}.AuditSnapshot.json`, "AuditSnapshot.json"),
    opts
  );
}

export async function listArchiveReports(
  opts: ArchiveApiOptions & { tenantId?: string; projectId?: string; status?: string; limit?: number } = {}
): Promise<ArchiveReportsListResponse> {
  return requestApiV2<ArchiveReportsListResponse>(`/archive/reports${archiveReportsQuery(opts)}`, {
    fetchImpl: opts.fetchImpl,
  });
}

export async function getArchiveReport(id: string, opts: ArchiveApiOptions = {}): Promise<ArchiveReportResponse> {
  return requestApiV2<ArchiveReportResponse>(`/archive/reports/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}

export async function generateArchiveReport(
  payload: GenerateArchiveReportRequest,
  opts: ArchiveApiOptions = {}
): Promise<ArchiveReportResponse> {
  return requestApiV2<ArchiveReportResponse>("/archive/reports/generate", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: { ...payload },
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteArchiveReport(id: string, opts: ArchiveApiOptions = {}): Promise<ArchiveDeleteResponse> {
  return requestApiV2<ArchiveDeleteResponse>(`/archive/reports/${enc(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

/** Raw JSON or Markdown compliance report download (available to both admin and operator). */
export async function exportArchiveReport(
  id: string,
  format: ArchiveReportExportFormat = "json",
  opts: ArchiveApiOptions = {}
): Promise<ArchiveDownloadResult> {
  const isMd = format === "markdown";
  return requestArchiveDownload(
    `/archive/reports/${enc(id)}/export?format=${enc(format)}`,
    isMd ? "text/markdown" : "application/json",
    sanitizeArchiveFilename(`${id}.compliance.${isMd ? "md" : "json"}`, `compliance.${isMd ? "md" : "json"}`),
    opts
  );
}
