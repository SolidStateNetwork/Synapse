// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/backups/* (ADR-018, ADR-031; 0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";
import { backupsListQuery } from "./backupsHelpers.ts";

export type BackupPolicyKind = "core_archive" | "pbs_monitor";
export type BackupRunStatus = "running" | "succeeded" | "failed";

/** Secret-free view returned by /api/v2/backups/policies (Vault PBS credentials are write-only). */
export interface BackupPolicyView {
  id: string;
  name: string;
  kind: BackupPolicyKind;
  enabled: boolean;
  interval_s: number;
  drill_interval_s: number;
  retain_count: number;
  include_lexicon: boolean;
  pbs_datastore?: string;
  pbs_node?: string;
  pbs_stale_hours?: number;
  pbs_timeout_ms?: number;
  last_drill_at?: string;
  created_at: string;
  updated_at: string;
  pbs_configured: boolean;
  pbs_host?: string;
}

export interface BackupPolicyCreateRequest {
  id: string;
  name: string;
  kind: BackupPolicyKind;
  enabled: boolean;
  interval_s: number;
  drill_interval_s?: number;
  retain_count: number;
  include_lexicon?: boolean;
  pbs_datastore?: string;
  pbs_node?: string;
  pbs_stale_hours?: number;
  pbs_timeout_ms?: number;
  pbs_base_url?: string;
  pbs_auth_id?: string;
  pbs_auth_secret?: string;
}

/** Partial PATCH payload; id and kind are immutable and omitted. Blank write-only PBS fields are omitted to preserve Vault secrets. */
export interface BackupPolicyPatchRequest {
  name?: string;
  enabled?: boolean;
  interval_s?: number;
  drill_interval_s?: number;
  retain_count?: number;
  include_lexicon?: boolean;
  pbs_datastore?: string;
  pbs_node?: string;
  pbs_stale_hours?: number;
  pbs_timeout_ms?: number;
  pbs_base_url?: string;
  pbs_auth_id?: string;
  pbs_auth_secret?: string;
  clear_pbs_credentials?: boolean;
}

export interface BackupRunRecord {
  id: string;
  policy_id: string;
  status: BackupRunStatus | (string & {});
  artifact_rel_path?: string;
  ciphertext_sha256?: string;
  plaintext_bytes: number;
  ciphertext_bytes: number;
  entry_count: number;
  error_class?: string;
  started_at: string;
  completed_at?: string;
  last_drill_at?: string;
  pruned_at?: string;
}

export interface BackupVerifyResultRecord {
  id: number;
  policy_id: string;
  healthy: boolean;
  datastore: string;
  snapshot_count: number;
  latest_backup_at?: string;
  stale: boolean;
  unverified_count: number;
  failed_verify_count: number;
  error_class?: string;
  checked_at: string;
}

export interface BackupRestoreDrillRecord {
  id: number;
  policy_id: string;
  run_id: string;
  verified: boolean;
  entry_count: number;
  sqlite_header_ok: boolean;
  duration_ms: number;
  error_class?: string;
  checked_at: string;
}

export interface BackupEvaluationSummary {
  due_runs: number;
  due_drills: number;
  runs_executed: number;
  verifies_executed: number;
  drills_executed: number;
  pruned_run_ids: string[];
}

export interface BackupsStatusResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
}

export interface BackupPoliciesResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  policies: BackupPolicyView[];
}

export interface BackupPolicyMutationResponse {
  ok: boolean;
  mode: "shadow";
  policy: BackupPolicyView;
}

export interface BackupDeleteResponse {
  ok: boolean;
  mode: "shadow";
  deleted: string;
}

export interface BackupRunsResponse {
  ok: boolean;
  mode: "shadow";
  runs: BackupRunRecord[];
}

export interface BackupRunDetailResponse {
  ok: boolean;
  mode: "shadow";
  run: BackupRunRecord;
}

export interface BackupVerifyResultsResponse {
  ok: boolean;
  mode: "shadow";
  verify_results: BackupVerifyResultRecord[];
}

export interface BackupRestoreDrillsResponse {
  ok: boolean;
  mode: "shadow";
  drills: BackupRestoreDrillRecord[];
}

export interface BackupVerifyPBSResponse {
  ok: boolean;
  mode: "shadow";
  verify_result: BackupVerifyResultRecord;
}

export interface BackupRestoreDrillMutationResponse {
  ok: boolean;
  mode: "shadow";
  drill: BackupRestoreDrillRecord;
}

export interface BackupEvaluateDueResponse {
  ok: boolean;
  mode: "shadow";
  summary: BackupEvaluationSummary;
}

export interface BackupsApiOptions {
  csrfToken?: string;
  fetchImpl?: FetchLike;
}

export async function getBackupsStatus(
  opts: BackupsApiOptions = {}
): Promise<BackupsStatusResponse> {
  return requestApiV2<BackupsStatusResponse>("/backups/status", {
    fetchImpl: opts.fetchImpl,
  });
}

export async function listBackupPolicies(
  opts: BackupsApiOptions = {}
): Promise<BackupPoliciesResponse> {
  return requestApiV2<BackupPoliciesResponse>("/backups/policies", {
    fetchImpl: opts.fetchImpl,
  });
}

export async function getBackupPolicy(
  id: string,
  opts: BackupsApiOptions = {}
): Promise<BackupPolicyMutationResponse> {
  return requestApiV2<BackupPolicyMutationResponse>(
    `/backups/policies/${encodeURIComponent(id)}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export async function createBackupPolicy(
  payload: BackupPolicyCreateRequest,
  opts: BackupsApiOptions = {}
): Promise<BackupPolicyMutationResponse> {
  return requestApiV2<BackupPolicyMutationResponse>("/backups/policies", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: payload as unknown as Record<string, unknown>,
    fetchImpl: opts.fetchImpl,
  });
}

export async function updateBackupPolicy(
  id: string,
  payload: BackupPolicyPatchRequest,
  opts: BackupsApiOptions = {}
): Promise<BackupPolicyMutationResponse> {
  return requestApiV2<BackupPolicyMutationResponse>(
    `/backups/policies/${encodeURIComponent(id)}`,
    {
      method: "PATCH",
      csrfToken: opts.csrfToken,
      body: payload as unknown as Record<string, unknown>,
      fetchImpl: opts.fetchImpl,
    }
  );
}

export async function deleteBackupPolicy(
  id: string,
  opts: BackupsApiOptions = {}
): Promise<BackupDeleteResponse> {
  return requestApiV2<BackupDeleteResponse>(
    `/backups/policies/${encodeURIComponent(id)}`,
    {
      method: "DELETE",
      csrfToken: opts.csrfToken,
      fetchImpl: opts.fetchImpl,
    }
  );
}

export async function listBackupRuns(
  opts: BackupsApiOptions & { policyId?: string; limit?: number } = {}
): Promise<BackupRunsResponse> {
  return requestApiV2<BackupRunsResponse>(
    `/backups/runs${backupsListQuery({ policyId: opts.policyId, limit: opts.limit })}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export async function getBackupRun(
  id: string,
  opts: BackupsApiOptions = {}
): Promise<BackupRunDetailResponse> {
  return requestApiV2<BackupRunDetailResponse>(
    `/backups/runs/${encodeURIComponent(id)}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export async function listBackupVerifyResults(
  opts: BackupsApiOptions & { policyId?: string; limit?: number } = {}
): Promise<BackupVerifyResultsResponse> {
  return requestApiV2<BackupVerifyResultsResponse>(
    `/backups/verify-results${backupsListQuery({ policyId: opts.policyId, limit: opts.limit })}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export async function listBackupRestoreDrills(
  opts: BackupsApiOptions & { policyId?: string; runId?: string; limit?: number } = {}
): Promise<BackupRestoreDrillsResponse> {
  return requestApiV2<BackupRestoreDrillsResponse>(
    `/backups/drills${backupsListQuery({
      policyId: opts.policyId,
      runId: opts.runId,
      limit: opts.limit,
    })}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export async function triggerBackupRun(
  policyId: string,
  opts: BackupsApiOptions = {}
): Promise<BackupRunDetailResponse> {
  return requestApiV2<BackupRunDetailResponse>(
    `/backups/policies/${encodeURIComponent(policyId)}/run`,
    {
      method: "POST",
      csrfToken: opts.csrfToken,
      body: {},
      fetchImpl: opts.fetchImpl,
    }
  );
}

export async function triggerBackupVerifyPBS(
  policyId: string,
  opts: BackupsApiOptions = {}
): Promise<BackupVerifyPBSResponse> {
  return requestApiV2<BackupVerifyPBSResponse>(
    `/backups/policies/${encodeURIComponent(policyId)}/verify-pbs`,
    {
      method: "POST",
      csrfToken: opts.csrfToken,
      body: {},
      fetchImpl: opts.fetchImpl,
    }
  );
}

export async function triggerBackupRestoreDrill(
  runId: string,
  opts: BackupsApiOptions = {}
): Promise<BackupRestoreDrillMutationResponse> {
  return requestApiV2<BackupRestoreDrillMutationResponse>(
    `/backups/runs/${encodeURIComponent(runId)}/drill`,
    {
      method: "POST",
      csrfToken: opts.csrfToken,
      body: {},
      fetchImpl: opts.fetchImpl,
    }
  );
}

export async function triggerBackupEvaluateDue(
  opts: BackupsApiOptions = {}
): Promise<BackupEvaluateDueResponse> {
  return requestApiV2<BackupEvaluateDueResponse>("/backups/evaluate-due", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: {},
    fetchImpl: opts.fetchImpl,
  });
}
