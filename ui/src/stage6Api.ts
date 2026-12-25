// Strict TypeScript wire contracts and requestApiV2 wrappers for Stage 6 routes (0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";

export type Stage6AutonomyTier = "TIER_1_UNLEASHED" | "TIER_2_WORKSPACE_JAIL" | "TIER_3_SUPERVISED";
export type Stage6Visibility = "private" | "public";
export type Stage6UpdateKind = "core" | "axon" | "fleet";
export type Stage6UpdateStage = "canary" | "fleet";
export type Stage6LexiconMode = "overwrite" | "append" | "replace_section";
export type Stage6PlaybookAction =
  | "audit_note"
  | "verify_lexicon"
  | "check_blueprint"
  | "emit_event"
  | "noop_gate"
  | "fail_gate";

export interface Stage6StatusView {
  project_id: string;
  node_id: string;
  blueprint_count: number;
  playbook_count: number;
  assigned_node_count: number;
  update_plan_count: number;
  visibility: string;
  active_cartridges: string[];
  applier_available: boolean;
  vault_available: boolean;
  checkpoint_available: boolean;
  verifier_available: boolean;
  approval_verifier_available: boolean;
}

export interface BlueprintCatalogEntry {
  id: string;
  name: string;
  description: string;
  default_port: number;
  cors_policy: string;
  autonomy_tier: string;
  requires_vault: boolean;
}

export interface BlueprintDeploymentView {
  id: string;
  project_id: string;
  node_id: string;
  blueprint_id: string;
  port: number;
  bind_address: string;
  cors_policy: string;
  autonomy_tier: string;
  approval_id?: string;
  checkpoint_id?: string;
  current_status: string;
  status_reason?: string;
  created_at: string;
  updated_at: string;
}

export interface BlueprintDeployBody {
  project_id?: string;
  node_id?: string;
  port?: number;
  bind_address?: string;
  cors_policy?: string;
  approval_id?: string;
}

export interface BlueprintUndeployBody {
  project_id?: string;
  node_id?: string;
  approval_id?: string;
}

export interface PlaybookStep {
  id: string;
  action: Stage6PlaybookAction;
  note?: string;
  on_success?: string;
  on_failure?: string;
}

export interface PlaybookView {
  id: string;
  project_id: string;
  name: string;
  cron_expr: string;
  enabled: boolean;
  steps: PlaybookStep[];
  webhook_configured: boolean;
  last_status: string;
  last_run_at?: string;
  created_at: string;
  updated_at: string;
}

export interface PlaybookRunView {
  id: string;
  playbook_id: string;
  project_id: string;
  trigger_kind: string;
  status: string;
  checkpoint_id?: string;
  summary: string;
  steps_executed: number;
  started_at: string;
  finished_at: string;
}

export interface PlaybookSaveBody {
  id?: string;
  project_id?: string;
  name: string;
  cron_expr?: string;
  enabled: boolean;
  steps: PlaybookStep[];
}

export interface WebhookMetadataResponse {
  ok: boolean;
  mode: string;
  algorithm: string;
  signature_headers: string[];
  timestamp_header: string;
  max_skew_seconds: number;
  endpoint: string;
}

export interface WebhookRotateResponse {
  ok: boolean;
  mode: string;
  playbook_id: string;
  secret: string;
  updated_at: string;
}

export interface UpdatePlanView {
  id: string;
  project_id: string;
  target_kind: Stage6UpdateKind;
  target_version: string;
  target_nodes: string[];
  canary_node_id?: string;
  canary_verified: boolean;
  artifact_sha256: string;
  plan_sha256: string;
  signature_alg?: string;
  autonomy_tier: string;
  approval_id?: string;
  checkpoint_id?: string;
  current_status: string;
  status_reason?: string;
  created_at: string;
  updated_at: string;
}

export interface UpdateStatusView {
  plan_count: number;
  applier_available: boolean;
  verifier_available: boolean;
  latest_plan?: UpdatePlanView;
  recent_plans: UpdatePlanView[];
}

export interface UpdateCheckBody {
  artifact_url: string;
  artifact_sha256: string;
  signature?: string;
  payload?: string;
}

export interface UpdatePlanBody {
  id: string;
  project_id?: string;
  target_kind: Stage6UpdateKind;
  target_version: string;
  target_nodes?: string[];
  canary_node_id?: string;
  artifact_url: string;
  artifact_sha256: string;
  signature?: string;
  payload?: string;
}

export interface UpdateApplyBody {
  plan_id: string;
  stage: Stage6UpdateStage;
  approval_id: string;
}

export interface LexiconDocView {
  project_id: string;
  name: string;
  content: string;
  size_bytes: number;
  exists: boolean;
}

export interface LexiconUpdateBody {
  name: string;
  mode: Stage6LexiconMode;
  content: string;
  start_marker?: string;
  end_marker?: string;
}

export interface CartridgeInfo {
  id: string;
  read_only: boolean;
  active: boolean;
  content?: string;
}

export interface CartridgeCreateBody {
  id: string;
  content: string;
}

export interface ProjectNodeView {
  project_id: string;
  node_id: string;
  autonomy_tier: Stage6AutonomyTier;
  assigned_by: string;
  created_at: string;
  updated_at: string;
}

export interface ProjectNodeAssignBody {
  node_id: string;
  autonomy_tier: Stage6AutonomyTier;
  approval_id?: string;
}

export interface ProjectVisibilityView {
  project_id: string;
  visibility: Stage6Visibility;
  active_cartridges: string[];
  updated_by?: string;
  updated_at?: string;
}

export interface Stage6ReqOpts {
  fetchImpl?: FetchLike;
  csrfToken?: string;
}

function buildQuery(entries: ReadonlyArray<[string, string | number | undefined]>): string {
  const params = new URLSearchParams();
  for (const [k, v] of entries) {
    if (v !== undefined && v !== "") params.set(k, String(v));
  }
  const qs = params.toString();
  return qs ? `?${qs}` : "";
}

const enc = (raw: string): string => encodeURIComponent(raw);

export const getStage6Blueprints = (
  q: { projectId?: string; nodeId?: string; limit?: number } = {},
  opts: Stage6ReqOpts = {}
) =>
  requestApiV2<{ ok: boolean; mode: string; status: Stage6StatusView; catalog: BlueprintCatalogEntry[]; deployments: BlueprintDeploymentView[] }>(
    `/blueprints${buildQuery([["project_id", q.projectId], ["node_id", q.nodeId], ["limit", q.limit]])}`,
    { fetchImpl: opts.fetchImpl }
  );

export const deployStage6Blueprint = (id: string, body: BlueprintDeployBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; deployment: BlueprintDeploymentView }>(
    `/blueprints/${enc(id)}/deploy`,
    { method: "POST", body: { ...body }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const undeployStage6Blueprint = (id: string, body: BlueprintUndeployBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; deployment: BlueprintDeploymentView }>(
    `/blueprints/${enc(id)}/undeploy`,
    { method: "POST", body: { ...body }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const listStage6Playbooks = (
  q: { projectId?: string; limit?: number } = {},
  opts: Stage6ReqOpts = {}
) =>
  requestApiV2<{ ok: boolean; mode: string; playbooks: PlaybookView[] }>(
    `/playbooks${buildQuery([["project_id", q.projectId], ["limit", q.limit]])}`,
    { fetchImpl: opts.fetchImpl }
  );

export const saveStage6Playbook = (body: PlaybookSaveBody & { id: string }, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; playbook: PlaybookView }>("/playbooks", {
    method: "POST",
    body: { ...body },
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const getStage6Playbook = (id: string, q: { limit?: number } = {}, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; playbook: PlaybookView; runs: PlaybookRunView[] }>(
    `/playbooks/${enc(id)}${buildQuery([["limit", q.limit]])}`,
    { fetchImpl: opts.fetchImpl }
  );

export const updateStage6Playbook = (id: string, body: PlaybookSaveBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; playbook: PlaybookView }>(`/playbooks/${enc(id)}`, {
    method: "PUT",
    body: { ...body },
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const deleteStage6Playbook = (id: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; deleted: string }>(`/playbooks/${enc(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const runStage6Playbook = (id: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; run: PlaybookRunView }>(`/playbooks/${enc(id)}/run`, {
    method: "POST",
    body: {},
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const rotateStage6PlaybookWebhook = (id: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<WebhookRotateResponse>(`/playbooks/${enc(id)}/webhook/rotate`, {
    method: "POST",
    body: {},
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const getStage6WebhookMetadata = (opts: Stage6ReqOpts = {}) =>
  requestApiV2<WebhookMetadataResponse>("/playbooks/webhook", { fetchImpl: opts.fetchImpl });

export const getStage6UpdateStatus = (
  q: { projectId?: string; limit?: number } = {},
  opts: Stage6ReqOpts = {}
) =>
  requestApiV2<{ ok: boolean; mode: string; status: UpdateStatusView }>(
    `/system-update${buildQuery([["project_id", q.projectId], ["limit", q.limit]])}`,
    { fetchImpl: opts.fetchImpl }
  );

export const checkStage6SystemUpdate = (body: UpdateCheckBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; result: { valid: boolean; signature_alg?: string } }>(
    "/system-update",
    { method: "POST", body: { action: "check", ...body }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const planStage6SystemUpdate = (body: UpdatePlanBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; plan: UpdatePlanView }>("/system-update", {
    method: "POST",
    body: { action: "plan", ...body },
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const applyStage6SystemUpdate = (body: UpdateApplyBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; plan: UpdatePlanView }>("/system-update", {
    method: "POST",
    body: { action: "apply", ...body },
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });

export const getStage6LexiconDocs = (projectId: string, name?: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; docs?: LexiconDocView[]; doc?: LexiconDocView }>(
    `/projects/${enc(projectId)}/lexicon${buildQuery([["name", name]])}`,
    { fetchImpl: opts.fetchImpl }
  );

export const updateStage6LexiconDoc = (projectId: string, body: LexiconUpdateBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; doc: LexiconDocView }>(
    `/projects/${enc(projectId)}/lexicon`,
    { method: "PUT", body: { ...body }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const listStage6Cartridges = (projectId: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; cartridges: CartridgeInfo[]; active_cartridges: string[] }>(
    `/projects/${enc(projectId)}/cartridges`,
    { fetchImpl: opts.fetchImpl }
  );

export const createStage6Cartridge = (projectId: string, body: CartridgeCreateBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; cartridge: CartridgeInfo }>(
    `/projects/${enc(projectId)}/cartridges`,
    { method: "POST", body: { action: "create", id: body.id, content: body.content }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const toggleStage6Cartridge = (projectId: string, id: string, active: boolean, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; active_cartridges: string[] }>(
    `/projects/${enc(projectId)}/cartridges`,
    { method: "POST", body: { action: "toggle", id, active }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const deleteStage6CustomCartridge = (projectId: string, cid: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; deleted: string }>(
    `/projects/${enc(projectId)}/cartridges/${enc(cid)}`,
    { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const listStage6ProjectNodes = (projectId: string, limit?: number, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; nodes: ProjectNodeView[] }>(
    `/projects/${enc(projectId)}/nodes${buildQuery([["limit", limit]])}`,
    { fetchImpl: opts.fetchImpl }
  );

export const assignStage6ProjectNode = (projectId: string, body: ProjectNodeAssignBody, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; node: ProjectNodeView }>(
    `/projects/${enc(projectId)}/nodes`,
    { method: "POST", body: { ...body }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const unassignStage6ProjectNode = (projectId: string, nid: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; deleted: string }>(
    `/projects/${enc(projectId)}/nodes/${enc(nid)}`,
    { method: "DELETE", csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );

export const getStage6ProjectVisibility = (projectId: string, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; visibility: ProjectVisibilityView }>(
    `/projects/${enc(projectId)}/visibility`,
    { fetchImpl: opts.fetchImpl }
  );

export const setStage6ProjectVisibility = (projectId: string, visibility: Stage6Visibility, opts: Stage6ReqOpts = {}) =>
  requestApiV2<{ ok: boolean; mode: string; visibility: ProjectVisibilityView }>(
    `/projects/${enc(projectId)}/visibility`,
    { method: "PUT", body: { visibility }, csrfToken: opts.csrfToken, fetchImpl: opts.fetchImpl }
  );
