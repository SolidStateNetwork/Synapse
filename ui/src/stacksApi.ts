// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/stacks/* (ADR-010, ADR-018, ADR-034; 0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";
import { stacksLimitQuery, stacksListQuery, stacksStatusQuery } from "./stacksHelpers.ts";

export type StackAutonomyTier = "TIER_1_UNLEASHED" | "TIER_2_WORKSPACE_JAIL" | "TIER_3_SUPERVISED";

export interface StackValidationPolicy {
  allow_bind_mounts?: boolean;
  allowed_bind_prefixes?: string[];
  allow_unpinned_images?: boolean;
  allow_privileged_ports?: boolean;
}

export interface StackDefinitionRecord {
  id: string;
  project_id: string;
  node_id: string;
  name: string;
  filename: string;
  repo_url: string;
  branch: string;
  compose_path: string;
  active_revision_id: string;
  current_status: string;
  status_reason: string;
  policy_json: string;
  non_secret_env: Record<string, string>;
  secret_keys: string[];
  webhook_enabled: boolean;
  webhook_key_prefix: string;
  source: string;
  created_at: string;
  updated_at: string;
}

export interface StackRevisionRecord {
  id: string;
  stack_id: string;
  revision_number: number;
  compose_text: string;
  normalized_sha256: string;
  env_sha256: string;
  env_scrubbed_preview: string;
  injected_secret_keys: string[];
  required_autonomy_tier: string;
  created_by: string;
  created_at: string;
}

export interface StackDeploymentRecord {
  id: string;
  stack_id: string;
  revision_id: string;
  action: string;
  status: string;
  actor: string;
  autonomy_tier: string;
  approval_id: string;
  checkpoint_id: string;
  env_changed: boolean;
  summary: string;
  error_class: string;
  created_at: string;
}

export interface StackServiceStatusEvaluation {
  service: string;
  status: string;
  state?: string;
  health?: string;
  reasons: string[];
}

export interface StackStatusEvaluation {
  ok: boolean;
  stack_id?: string;
  status: string;
  reason?: string;
  degraded: boolean;
  emit_event?: string;
  degraded_reasons: string[];
  services: StackServiceStatusEvaluation[];
}

// External request DTOs omit actor, stack_id, and legacy_path (server uses DisallowUnknownFields).
export interface CreateStackRequest {
  id: string;
  project_id: string;
  node_id: string;
  name: string;
  filename?: string;
  repo_url?: string;
  branch?: string;
  compose_path?: string;
  policy?: StackValidationPolicy;
  non_secret_env?: Record<string, string>;
}
export interface UpdateStackRequest {
  name?: string;
  filename?: string;
  repo_url?: string;
  branch?: string;
  compose_path?: string;
  policy?: StackValidationPolicy;
  non_secret_env?: Record<string, string>;
}
export interface StackSecretSetRequest { key: string; value: string }
export interface StackTierApprovalRequest { autonomy_tier?: StackAutonomyTier; approval_id?: string }
export interface StackDeployRequest extends StackTierApprovalRequest { compose: string }
export interface StackRollbackRequest extends StackTierApprovalRequest { revision_id: string }

interface ShadowOk { ok: boolean; mode: "shadow" }
export interface StackStatusResponse extends ShadowOk { module_available: boolean; docker_available: boolean; stack_count: number }
export interface StackListResponse extends ShadowOk { module_available: boolean; stacks: StackDefinitionRecord[] }
export interface StackMutationResponse extends ShadowOk { stack: StackDefinitionRecord }
export interface StackDeleteResponse extends ShadowOk { deleted: string }
export interface StackRevisionsResponse extends ShadowOk { revisions: StackRevisionRecord[] }
export interface StackDeploymentsResponse extends ShadowOk { deployments: StackDeploymentRecord[] }
export interface StackSecretSetResponse extends ShadowOk { stack_id: string; secret_key: string }
export interface StackSecretDeleteResponse extends ShadowOk { stack_id: string; deleted_key: string }
export interface StackLifecycleResponse extends ShadowOk { stack: StackDefinitionRecord; deployment: StackDeploymentRecord }
export interface StackDeployResponse extends StackLifecycleResponse { revision: StackRevisionRecord }
export interface StackRefreshStatusResponse extends ShadowOk { evaluation: StackStatusEvaluation; status: string; reason?: string; degraded: boolean }
export interface StackWebhookRotateResponse extends ShadowOk { stack_id: string; plaintext_token: string; prefix: string }
export interface StackWebhookDisableResponse extends ShadowOk { stack_id: string; webhook_enabled: boolean }
export interface StackLegacyImportResponse extends ShadowOk { project_id: string; imported: number; skipped: number }
export interface StacksApiOptions { csrfToken?: string; fetchImpl?: FetchLike }

const enc = (value: string): string => encodeURIComponent(value);

export async function getStacksStatus(opts: StacksApiOptions & { nodeId?: string } = {}): Promise<StackStatusResponse> {
  return requestApiV2<StackStatusResponse>(`/stacks/status${stacksStatusQuery(opts.nodeId)}`, { fetchImpl: opts.fetchImpl });
}
export async function listStacks(opts: StacksApiOptions & { projectId?: string; nodeId?: string; limit?: number } = {}): Promise<StackListResponse> {
  return requestApiV2<StackListResponse>(`/stacks${stacksListQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getStack(id: string, opts: StacksApiOptions = {}): Promise<StackMutationResponse> {
  return requestApiV2<StackMutationResponse>(`/stacks/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function createStack(payload: CreateStackRequest, opts: StacksApiOptions = {}): Promise<StackMutationResponse> {
  return requestApiV2<StackMutationResponse>("/stacks", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function updateStack(id: string, payload: UpdateStackRequest, opts: StacksApiOptions = {}): Promise<StackMutationResponse> {
  return requestApiV2<StackMutationResponse>(`/stacks/${enc(id)}`, { method: "PATCH", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteStack(id: string, opts: StacksApiOptions = {}): Promise<StackDeleteResponse> {
  return requestApiV2<StackDeleteResponse>(`/stacks/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function listStackRevisions(id: string, opts: StacksApiOptions & { limit?: number } = {}): Promise<StackRevisionsResponse> {
  return requestApiV2<StackRevisionsResponse>(`/stacks/${enc(id)}/revisions${stacksLimitQuery(opts.limit)}`, { fetchImpl: opts.fetchImpl });
}
export async function listStackDeployments(id: string, opts: StacksApiOptions & { limit?: number } = {}): Promise<StackDeploymentsResponse> {
  return requestApiV2<StackDeploymentsResponse>(`/stacks/${enc(id)}/deployments${stacksLimitQuery(opts.limit)}`, { fetchImpl: opts.fetchImpl });
}
export async function setStackSecret(id: string, payload: StackSecretSetRequest, opts: StacksApiOptions = {}): Promise<StackSecretSetResponse> {
  return requestApiV2<StackSecretSetResponse>(`/stacks/${enc(id)}/secrets`, { method: "PUT", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteStackSecret(id: string, key: string, opts: StacksApiOptions = {}): Promise<StackSecretDeleteResponse> {
  return requestApiV2<StackSecretDeleteResponse>(`/stacks/${enc(id)}/secrets/${enc(key)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function deployStack(id: string, payload: StackDeployRequest, opts: StacksApiOptions = {}): Promise<StackDeployResponse> {
  return requestApiV2<StackDeployResponse>(`/stacks/${enc(id)}/deploy`, { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function redeployStack(id: string, payload: StackTierApprovalRequest = {}, opts: StacksApiOptions = {}): Promise<StackLifecycleResponse> {
  return requestApiV2<StackLifecycleResponse>(`/stacks/${enc(id)}/redeploy`, { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function rollbackStack(id: string, payload: StackRollbackRequest, opts: StacksApiOptions = {}): Promise<StackLifecycleResponse> {
  return requestApiV2<StackLifecycleResponse>(`/stacks/${enc(id)}/rollback`, { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function removeStack(id: string, payload: StackTierApprovalRequest, opts: StacksApiOptions = {}): Promise<StackLifecycleResponse> {
  return requestApiV2<StackLifecycleResponse>(`/stacks/${enc(id)}/remove`, { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function refreshStackStatus(id: string, opts: StacksApiOptions = {}): Promise<StackRefreshStatusResponse> {
  return requestApiV2<StackRefreshStatusResponse>(`/stacks/${enc(id)}/refresh-status`, { method: "POST", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function rotateStackWebhook(id: string, opts: StacksApiOptions = {}): Promise<StackWebhookRotateResponse> {
  return requestApiV2<StackWebhookRotateResponse>(`/stacks/${enc(id)}/webhook/rotate`, { method: "POST", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function disableStackWebhook(id: string, opts: StacksApiOptions = {}): Promise<StackWebhookDisableResponse> {
  return requestApiV2<StackWebhookDisableResponse>(`/stacks/${enc(id)}/webhook`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function importLegacyStacks(projectId: string, opts: StacksApiOptions = {}): Promise<StackLegacyImportResponse> {
  return requestApiV2<StackLegacyImportResponse>("/stacks/import-legacy", { method: "POST", csrfToken: opts.csrfToken, body: { project_id: projectId }, fetchImpl: opts.fetchImpl });
}
