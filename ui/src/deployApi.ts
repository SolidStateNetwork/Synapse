// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/deploy/* (ADR-013, ADR-018, ADR-035; 0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";
import { deployLimitQuery, deployPipelinesQuery, deployStatusQuery } from "./deployHelpers.ts";

export type DeployEnvironment = "dev" | "staging" | "prod";
export type DeployStrategy = "canary" | "rolling" | "all_at_once";
export type DeployAutonomyTier = "TIER_2_WORKSPACE_JAIL" | "TIER_3_SUPERVISED";

export interface CanaryProbeSpec {
  url: string;
  method?: "GET" | "HEAD";
  expected_status?: number;
  expected_body_contains?: string;
  timeout_ms?: number;
  max_latency_ms?: number;
  sample_count?: number;
}

export interface TopologyService { service_id: string; name?: string; port?: number; protocol?: string }
export interface TopologyRoute { route_id: string; service_id: string; path: string }
export interface TopologyBundle {
  schema_version: string;
  project_id: string;
  services: TopologyService[];
  active_cartridges: string[];
  routes: TopologyRoute[];
  signer_fingerprint?: string;
  bundle_signature?: string;
}

export interface DeployPipelineRecord {
  id: string; project_id: string; name: string; environment: string; strategy: string;
  target_nodes: string[]; canary_nodes: string[]; canary_count: number; canary_probe_json: string;
  auto_rollback: boolean; require_topology_verify: boolean; active_release_id: string;
  last_known_good_release_id: string; current_status: string; status_reason: string;
  created_at: string; updated_at: string;
}

export interface DeployReleaseRecord {
  id: string; pipeline_id: string; release_number: number; artifact_ref: string;
  artifact_sha256: string; plan_sha256: string; topology_fingerprint: string; status: string;
  autonomy_tier: string; approval_id: string; checkpoint_id: string; actor: string;
  summary: string; error_class: string; created_at: string; updated_at: string;
}

export interface DeployCanaryCheckRecord {
  id: string; pipeline_id: string; release_id: string; passed: boolean;
  samples_attempted: number; samples_passed: number; last_status_code: number;
  max_observed_latency_ms: number; error_class: string; recommend_rollback: boolean; checked_at: string;
}

export interface DeployRollbackRecord {
  id: string; pipeline_id: string; from_release_id: string; to_release_id: string;
  to_artifact_sha256: string; trigger_kind: string; reason: string; checkpoint_id: string;
  approval_id: string; actor: string; status: string; error_class: string; created_at: string;
}

// External request DTOs omit actor, pipeline_id, and signing_key_b64 (server uses DisallowUnknownFields).
export interface CreateDeployPipelineRequest {
  id: string; project_id: string; name: string; environment: DeployEnvironment; strategy: DeployStrategy;
  target_nodes: string[]; canary_nodes?: string[]; canary_count?: number; canary_probe: CanaryProbeSpec;
  auto_rollback?: boolean; require_topology_verify?: boolean;
}
export interface UpdateDeployPipelineRequest {
  name?: string; environment?: DeployEnvironment; strategy?: DeployStrategy; target_nodes?: string[];
  canary_nodes?: string[]; canary_count?: number; canary_probe?: CanaryProbeSpec;
  auto_rollback?: boolean; require_topology_verify?: boolean;
}
export interface ExecuteDeployRolloutRequest {
  autonomy_tier?: DeployAutonomyTier; approval_id?: string; artifact_ref: string; artifact_sha256: string;
  allow_same_digest?: boolean; summary?: string; desired_topology?: TopologyBundle;
  current_services?: TopologyService[]; current_cartridges?: string[]; current_routes?: TopologyRoute[];
}
export interface ManualDeployRollbackRequest {
  target_release_id?: string; autonomy_tier?: DeployAutonomyTier; approval_id?: string;
  reason?: string; verify_canary?: boolean;
}
export interface DeployTopologySignRequest { project_id: string; bundle: TopologyBundle }
export interface DeployTopologyVerifyDriftRequest {
  project_id: string; desired_bundle: TopologyBundle; current_services?: TopologyService[];
  current_cartridges?: string[]; current_routes?: TopologyRoute[];
}

interface ShadowOk { ok: boolean; mode: "shadow" }
export interface DeployStatusResponse extends ShadowOk {
  node_id: string; module_available: boolean; targets_available: boolean; pipeline_count: number;
}
export interface DeployPipelinesResponse extends ShadowOk { module_available: boolean; pipelines: DeployPipelineRecord[] }
export interface DeployPipelineResponse extends ShadowOk { pipeline: DeployPipelineRecord }
export interface DeployDeleteResponse extends ShadowOk { deleted: string }
export interface DeployReleasesResponse extends ShadowOk { releases: DeployReleaseRecord[] }
export interface DeployReleaseResponse extends ShadowOk { release: DeployReleaseRecord }
export interface DeployCanaryChecksResponse extends ShadowOk { canary_checks: DeployCanaryCheckRecord[] }
export interface DeployRollbacksResponse extends ShadowOk { rollbacks: DeployRollbackRecord[] }
export interface DeployExecutionResponse extends ShadowOk {
  pipeline: DeployPipelineRecord; release?: DeployReleaseRecord | null;
  canary_check?: DeployCanaryCheckRecord | null; rollback?: DeployRollbackRecord | null;
}
export interface DeployTopologySignResponse extends ShadowOk { bundle: TopologyBundle }
export interface DeployTopologyVerifyDriftResponse extends ShadowOk {
  signature_valid: boolean; signer_fingerprint: string; drift_detected: boolean;
  services_to_add: string[]; services_to_update: string[]; services_to_remove: string[]; services_unchanged: string[];
  cartridges_to_add: string[]; cartridges_to_remove: string[];
  routes_to_add: string[]; routes_to_update: string[]; routes_to_remove: string[]; total_changes: number;
  verification?: Record<string, unknown>;
}
export interface DeployApiOptions { csrfToken?: string; fetchImpl?: FetchLike }

const enc = (value: string): string => encodeURIComponent(value);

export async function getDeployStatus(opts: DeployApiOptions & { nodeId?: string } = {}): Promise<DeployStatusResponse> {
  return requestApiV2<DeployStatusResponse>(`/deploy/status${deployStatusQuery(opts.nodeId)}`, { fetchImpl: opts.fetchImpl });
}
export async function listDeployPipelines(opts: DeployApiOptions & { projectId?: string; environment?: string; limit?: number } = {}): Promise<DeployPipelinesResponse> {
  return requestApiV2<DeployPipelinesResponse>(`/deploy/pipelines${deployPipelinesQuery(opts)}`, { fetchImpl: opts.fetchImpl });
}
export async function getDeployPipeline(id: string, opts: DeployApiOptions = {}): Promise<DeployPipelineResponse> {
  return requestApiV2<DeployPipelineResponse>(`/deploy/pipelines/${enc(id)}`, { fetchImpl: opts.fetchImpl });
}
export async function createDeployPipeline(payload: CreateDeployPipelineRequest, opts: DeployApiOptions = {}): Promise<DeployPipelineResponse> {
  return requestApiV2<DeployPipelineResponse>("/deploy/pipelines", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function updateDeployPipeline(id: string, payload: UpdateDeployPipelineRequest, opts: DeployApiOptions = {}): Promise<DeployPipelineResponse> {
  return requestApiV2<DeployPipelineResponse>(`/deploy/pipelines/${enc(id)}`, { method: "PATCH", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function deleteDeployPipeline(id: string, opts: DeployApiOptions = {}): Promise<DeployDeleteResponse> {
  return requestApiV2<DeployDeleteResponse>(`/deploy/pipelines/${enc(id)}`, { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl });
}
export async function listDeployReleases(id: string, opts: DeployApiOptions & { limit?: number } = {}): Promise<DeployReleasesResponse> {
  return requestApiV2<DeployReleasesResponse>(`/deploy/pipelines/${enc(id)}/releases${deployLimitQuery(opts.limit)}`, { fetchImpl: opts.fetchImpl });
}
export async function getDeployRelease(id: string, releaseId: string, opts: DeployApiOptions = {}): Promise<DeployReleaseResponse> {
  return requestApiV2<DeployReleaseResponse>(`/deploy/pipelines/${enc(id)}/releases/${enc(releaseId)}`, { fetchImpl: opts.fetchImpl });
}
export async function listDeployCanaryChecks(id: string, opts: DeployApiOptions & { limit?: number } = {}): Promise<DeployCanaryChecksResponse> {
  return requestApiV2<DeployCanaryChecksResponse>(`/deploy/pipelines/${enc(id)}/canary-checks${deployLimitQuery(opts.limit)}`, { fetchImpl: opts.fetchImpl });
}
export async function listDeployRollbacks(id: string, opts: DeployApiOptions & { limit?: number } = {}): Promise<DeployRollbacksResponse> {
  return requestApiV2<DeployRollbacksResponse>(`/deploy/pipelines/${enc(id)}/rollbacks${deployLimitQuery(opts.limit)}`, { fetchImpl: opts.fetchImpl });
}
export async function executeDeployRollout(id: string, payload: ExecuteDeployRolloutRequest, opts: DeployApiOptions = {}): Promise<DeployExecutionResponse> {
  return requestApiV2<DeployExecutionResponse>(`/deploy/pipelines/${enc(id)}/rollout`, { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function executeManualDeployRollback(id: string, payload: ManualDeployRollbackRequest = {}, opts: DeployApiOptions = {}): Promise<DeployExecutionResponse> {
  return requestApiV2<DeployExecutionResponse>(`/deploy/pipelines/${enc(id)}/rollback`, { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function signDeployTopology(payload: DeployTopologySignRequest, opts: DeployApiOptions = {}): Promise<DeployTopologySignResponse> {
  return requestApiV2<DeployTopologySignResponse>("/deploy/topology/sign", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function verifyDeployTopologyDrift(payload: DeployTopologyVerifyDriftRequest, opts: DeployApiOptions = {}): Promise<DeployTopologyVerifyDriftResponse> {
  return requestApiV2<DeployTopologyVerifyDriftResponse>("/deploy/topology/verify-drift", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
