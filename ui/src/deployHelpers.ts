// Pure validation, payload-building, badge, and formatting helpers for the embedded Deploy tab (ADR-035).
import type { TranslationKey } from "./i18n/en.ts";
import type {
  CanaryProbeSpec, CreateDeployPipelineRequest, DeployAutonomyTier, DeployEnvironment,
  DeployPipelineRecord, DeployStrategy, ExecuteDeployRolloutRequest, ManualDeployRollbackRequest,
  TopologyBundle, TopologyRoute, TopologyService, UpdateDeployPipelineRequest,
} from "./deployApi.ts";

export const DEPLOY_SLUG_PATTERN = "[A-Za-z0-9][A-Za-z0-9._\\-]{0,63}";
export const DEPLOY_SHA256_PATTERN = "[0-9a-f]{64}";
export const DEPLOY_ENVIRONMENTS: readonly DeployEnvironment[] = ["dev", "staging", "prod"];
export const DEPLOY_STRATEGIES: readonly DeployStrategy[] = ["canary", "rolling", "all_at_once"];
export const DEPLOY_AUTONOMY_TIERS: readonly DeployAutonomyTier[] = ["TIER_2_WORKSPACE_JAIL", "TIER_3_SUPERVISED"];
export const DEPLOY_DEFAULT_TOPOLOGY_SCHEMA = "synapse-topology/v1";

const SLUG_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const SHA256_RE = /^[0-9a-f]{64}$/;
const CONTROL_RE = /[\u0000-\u001F\u007F]/;
const SHELL_META_RE = /[;|&$`<>()]/;
const MAX_PIPELINE_NAME_RUNES = 120;
const MAX_PIPELINE_NODES = 32;
const MAX_ARTIFACT_REF_LEN = 512;
const MAX_EXPECTED_BODY_LEN = 256;
const MIN_PROBE_TIMEOUT_MS = 500;
const MAX_PROBE_TIMEOUT_MS = 15000;
const MAX_SAMPLE_COUNT = 5;
const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 500;

export interface DeployFormState {
  id: string; projectId: string; name: string; environment: DeployEnvironment; strategy: DeployStrategy;
  targetNodes: string; canaryNodes: string; canaryCount: string; probeUrl: string; probeMethod: "GET" | "HEAD";
  probeExpectedStatus: string; probeTimeoutMs: string; probeMaxLatencyMs: string; probeSampleCount: string;
  probeExpectedBody: string; autoRollback: boolean; requireTopologyVerify: boolean;
}

export const EMPTY_DEPLOY_FORM: DeployFormState = {
  id: "", projectId: "", name: "", environment: "staging", strategy: "canary", targetNodes: "edge-node-01",
  canaryNodes: "", canaryCount: "0", probeUrl: "", probeMethod: "GET", probeExpectedStatus: "200",
  probeTimeoutMs: "3000", probeMaxLatencyMs: "0", probeSampleCount: "1", probeExpectedBody: "",
  autoRollback: true, requireTopologyVerify: false,
};

export type DeployBuildResult<T> = ({ ok: true } & T) | { ok: false; errorKey: TranslationKey };

export const hasDeployControlChars = (raw: string): boolean => CONTROL_RE.test(raw);

export function validateDeploySlug(raw: string): string | null {
  if (hasDeployControlChars(raw) || raw !== raw.trim() || !SLUG_RE.test(raw) || raw.includes("..")) return null;
  return raw;
}

export function parseDeployNodeList(
  raw: string,
  opts: { required?: boolean } = {}
): { ok: true; nodes: string[] } | { ok: false; errorKey: TranslationKey } {
  const required = opts.required ?? true;
  if (hasDeployControlChars(raw.replace(/[\r\n\t]/g, " "))) return { ok: false, errorKey: "deploy.val_control_chars" };
  const tokens = raw.split(/[,\s]+/).map((s) => s.trim()).filter(Boolean);
  if (tokens.length === 0) return required ? { ok: false, errorKey: "deploy.val_target_nodes" } : { ok: true, nodes: [] };
  if (tokens.length > MAX_PIPELINE_NODES) return { ok: false, errorKey: "deploy.val_target_nodes" };
  const seen = new Set<string>();
  const nodes: string[] = [];
  for (const tok of tokens) {
    const clean = validateDeploySlug(tok);
    if (!clean || seen.has(clean)) return { ok: false, errorKey: "deploy.val_target_nodes" };
    seen.add(clean);
    nodes.push(clean);
  }
  return { ok: true, nodes };
}

export function validateDeployPipelineNodes(
  strategy: string,
  targetNodes: readonly string[],
  canaryNodes: readonly string[],
  canaryCount: number
): { ok: true } | { ok: false; errorKey: TranslationKey } {
  if (!DEPLOY_STRATEGIES.includes(strategy as DeployStrategy)) return { ok: false, errorKey: "deploy.val_strategy" };
  if (targetNodes.length === 0 || targetNodes.length > MAX_PIPELINE_NODES) return { ok: false, errorKey: "deploy.val_target_nodes" };
  if (!Number.isInteger(canaryCount) || canaryCount < 0) return { ok: false, errorKey: "deploy.val_canary_config" };
  const targetSet = new Set<string>();
  for (const node of targetNodes) {
    if (!validateDeploySlug(node) || targetSet.has(node)) return { ok: false, errorKey: "deploy.val_target_nodes" };
    targetSet.add(node);
  }
  if (canaryNodes.length > 0) {
    const seenCanary = new Set<string>();
    for (const node of canaryNodes) {
      if (!validateDeploySlug(node) || seenCanary.has(node) || !targetSet.has(node)) return { ok: false, errorKey: "deploy.val_canary_config" };
      seenCanary.add(node);
    }
    if ((targetNodes.length > 1 && canaryNodes.length >= targetNodes.length) || (canaryCount > 0 && canaryCount !== canaryNodes.length)) {
      return { ok: false, errorKey: "deploy.val_canary_config" };
    }
  } else if ((targetNodes.length > 1 && canaryCount >= targetNodes.length) || canaryCount > targetNodes.length) {
    return { ok: false, errorKey: "deploy.val_canary_config" };
  }
  return { ok: true };
}

export function validateCanaryProbe(
  spec: CanaryProbeSpec
): { ok: true; probe: CanaryProbeSpec } | { ok: false; errorKey: TranslationKey } {
  if (hasDeployControlChars(spec.url)) return { ok: false, errorKey: "deploy.val_probe_url" };
  const rawUrl = spec.url.trim();
  if (!rawUrl.startsWith("http://") && !rawUrl.startsWith("https://")) return { ok: false, errorKey: "deploy.val_probe_url" };
  let parsed: URL;
  try { parsed = new URL(rawUrl); } catch { return { ok: false, errorKey: "deploy.val_probe_url" }; }
  if ((parsed.protocol !== "http:" && parsed.protocol !== "https:") || parsed.username !== "" || parsed.password !== "" || !parsed.hostname) {
    return { ok: false, errorKey: "deploy.val_probe_url" };
  }
  const method = spec.method ? spec.method : "GET";
  if (method !== "GET" && method !== "HEAD") return { ok: false, errorKey: "deploy.val_probe_spec" };
  const expectedStatus = spec.expected_status ?? 0;
  const timeoutMs = spec.timeout_ms ?? 0;
  const maxLatencyMs = spec.max_latency_ms ?? 0;
  const sampleCount = spec.sample_count ?? 0;
  const bodyContains = spec.expected_body_contains ?? "";
  if (
    !Number.isInteger(expectedStatus) || (expectedStatus !== 0 && (expectedStatus < 100 || expectedStatus > 599)) ||
    !Number.isInteger(timeoutMs) || (timeoutMs !== 0 && (timeoutMs < MIN_PROBE_TIMEOUT_MS || timeoutMs > MAX_PROBE_TIMEOUT_MS)) ||
    !Number.isInteger(maxLatencyMs) || maxLatencyMs < 0 ||
    !Number.isInteger(sampleCount) || sampleCount < 0 || sampleCount > MAX_SAMPLE_COUNT ||
    bodyContains.includes("\u0000") || [...bodyContains].length > MAX_EXPECTED_BODY_LEN
  ) return { ok: false, errorKey: "deploy.val_probe_spec" };

  const probe: CanaryProbeSpec = { url: rawUrl, method, expected_status: expectedStatus === 0 ? 200 : expectedStatus };
  if (timeoutMs > 0) probe.timeout_ms = timeoutMs;
  if (maxLatencyMs > 0) probe.max_latency_ms = maxLatencyMs;
  if (sampleCount > 0) probe.sample_count = sampleCount;
  if (bodyContains) probe.expected_body_contains = bodyContains;
  return { ok: true, probe };
}

export function parseCanaryProbeJson(jsonStr: string): CanaryProbeSpec {
  const trimmed = (jsonStr ?? "").trim();
  if (!trimmed) return { url: "" };
  try {
    const parsed: unknown = JSON.parse(trimmed);
    if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return { url: "" };
    const obj = parsed as Record<string, unknown>;
    const out: CanaryProbeSpec = { url: typeof obj.url === "string" ? obj.url : "" };
    if (obj.method === "GET" || obj.method === "HEAD") out.method = obj.method;
    if (typeof obj.expected_status === "number") out.expected_status = obj.expected_status;
    if (typeof obj.timeout_ms === "number") out.timeout_ms = obj.timeout_ms;
    if (typeof obj.max_latency_ms === "number") out.max_latency_ms = obj.max_latency_ms;
    if (typeof obj.sample_count === "number") out.sample_count = obj.sample_count;
    if (typeof obj.expected_body_contains === "string") out.expected_body_contains = obj.expected_body_contains;
    return out;
  } catch { return { url: "" }; }
}

export function validateDeployArtifactRef(raw: string): string | null {
  if (hasDeployControlChars(raw)) return null;
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > MAX_ARTIFACT_REF_LEN || SHELL_META_RE.test(trimmed)) return null;
  const schemeIdx = trimmed.indexOf("://");
  if (schemeIdx > 0 && (trimmed.slice(schemeIdx + 3).split(/[/?#]/)[0] ?? "").includes("@")) return null;
  const atIdx = trimmed.indexOf("@");
  if (atIdx !== -1) {
    const digest = trimmed.slice(atIdx + 1);
    if (!digest || digest.endsWith(":") || !digest.includes(":")) return null;
  }
  return /:latest$/i.test(atIdx !== -1 ? trimmed.slice(0, atIdx) : trimmed) ? null : trimmed;
}

export const validateDeploySha256 = (raw: string): string | null =>
  hasDeployControlChars(raw) || raw !== raw.trim() || !SHA256_RE.test(raw) ? null : raw;

export const requiresDeployTier3Approval = (env: string, strategy: string, targetNodesCount: number): boolean =>
  env === "prod" || targetNodesCount > 1 || strategy === "all_at_once";

export const canDeleteDeployPipeline = (status: string | undefined): boolean => status !== "deploying";

function parseIntField(raw: string, fallback = 0): number {
  const trimmed = raw.trim();
  if (!trimmed) return fallback;
  return /^-?\d+$/.test(trimmed) ? Number.parseInt(trimmed, 10) : Number.NaN;
}

export function deployPipelineToForm(p: DeployPipelineRecord): DeployFormState {
  const probe = parseCanaryProbeJson(p.canary_probe_json);
  return {
    id: p.id, projectId: p.project_id, name: p.name,
    environment: DEPLOY_ENVIRONMENTS.includes(p.environment as DeployEnvironment) ? (p.environment as DeployEnvironment) : "staging",
    strategy: DEPLOY_STRATEGIES.includes(p.strategy as DeployStrategy) ? (p.strategy as DeployStrategy) : "canary",
    targetNodes: (p.target_nodes ?? []).join(", "), canaryNodes: (p.canary_nodes ?? []).join(", "),
    canaryCount: String(p.canary_count ?? 0), probeUrl: probe.url ?? "",
    probeMethod: probe.method === "HEAD" ? "HEAD" : "GET",
    probeExpectedStatus: String(probe.expected_status ?? 200),
    probeTimeoutMs: String(probe.timeout_ms ?? 3000), probeMaxLatencyMs: String(probe.max_latency_ms ?? 0),
    probeSampleCount: String(probe.sample_count ?? 1), probeExpectedBody: probe.expected_body_contains ?? "",
    autoRollback: Boolean(p.auto_rollback), requireTopologyVerify: Boolean(p.require_topology_verify),
  };
}

function validateMutablePipelineFields(form: DeployFormState): DeployBuildResult<{
  name: string; environment: DeployEnvironment; strategy: DeployStrategy;
  targetNodes: string[]; canaryNodes: string[]; canaryCount: number; probe: CanaryProbeSpec;
}> {
  if (hasDeployControlChars(form.name)) return { ok: false, errorKey: "deploy.val_name" };
  const name = form.name.trim();
  if (!name || [...name].length > MAX_PIPELINE_NAME_RUNES) return { ok: false, errorKey: "deploy.val_name" };
  if (!DEPLOY_ENVIRONMENTS.includes(form.environment)) return { ok: false, errorKey: "deploy.val_environment" };
  if (!DEPLOY_STRATEGIES.includes(form.strategy)) return { ok: false, errorKey: "deploy.val_strategy" };
  const targetRes = parseDeployNodeList(form.targetNodes, { required: true });
  if (!targetRes.ok) return targetRes;
  const canaryRes = parseDeployNodeList(form.canaryNodes, { required: false });
  if (!canaryRes.ok) return { ok: false, errorKey: "deploy.val_canary_config" };
  const canaryCount = parseIntField(form.canaryCount, 0);
  const nodesCheck = validateDeployPipelineNodes(form.strategy, targetRes.nodes, canaryRes.nodes, canaryCount);
  if (!nodesCheck.ok) return nodesCheck;
  const probeRes = validateCanaryProbe({
    url: form.probeUrl, method: form.probeMethod,
    expected_status: parseIntField(form.probeExpectedStatus, 200),
    timeout_ms: parseIntField(form.probeTimeoutMs, 0),
    max_latency_ms: parseIntField(form.probeMaxLatencyMs, 0),
    sample_count: parseIntField(form.probeSampleCount, 0),
    expected_body_contains: form.probeExpectedBody,
  });
  if (!probeRes.ok) return probeRes;
  return {
    ok: true, name, environment: form.environment, strategy: form.strategy,
    targetNodes: targetRes.nodes, canaryNodes: canaryRes.nodes, canaryCount, probe: probeRes.probe,
  };
}

export function buildCreateDeployPipelinePayload(form: DeployFormState): DeployBuildResult<{ payload: CreateDeployPipelineRequest }> {
  const id = validateDeploySlug(form.id);
  if (!id) return { ok: false, errorKey: "deploy.val_pipeline_id" };
  const projectId = validateDeploySlug(form.projectId);
  if (!projectId) return { ok: false, errorKey: "deploy.val_project_id" };
  const fields = validateMutablePipelineFields(form);
  if (!fields.ok) return fields;
  const payload: CreateDeployPipelineRequest = {
    id, project_id: projectId, name: fields.name, environment: fields.environment, strategy: fields.strategy,
    target_nodes: fields.targetNodes, canary_probe: fields.probe,
    auto_rollback: form.autoRollback, require_topology_verify: form.requireTopologyVerify,
  };
  if (fields.canaryNodes.length > 0) payload.canary_nodes = fields.canaryNodes;
  if (fields.canaryCount > 0) payload.canary_count = fields.canaryCount;
  return { ok: true, payload };
}

/** Builds a strict PATCH payload omitting all immutable server-managed fields. */
export function buildUpdateDeployPipelinePayload(form: DeployFormState): DeployBuildResult<{ payload: UpdateDeployPipelineRequest }> {
  const fields = validateMutablePipelineFields(form);
  if (!fields.ok) return fields;
  return {
    ok: true,
    payload: {
      name: fields.name, environment: fields.environment, strategy: fields.strategy,
      target_nodes: fields.targetNodes, canary_nodes: fields.canaryNodes, canary_count: fields.canaryCount,
      canary_probe: fields.probe, auto_rollback: form.autoRollback, require_topology_verify: form.requireTopologyVerify,
    },
  };
}

export function buildDeployRolloutPayload(input: {
  artifactRef: string; artifactSha256: string; approvalId: string; autonomyTier?: string;
  requireTier3Approval?: boolean; allowSameDigest?: boolean; summary?: string;
  desiredTopology?: TopologyBundle; currentServices?: TopologyService[];
  currentCartridges?: string[]; currentRoutes?: TopologyRoute[];
}): DeployBuildResult<{ payload: ExecuteDeployRolloutRequest }> {
  const artifactRef = validateDeployArtifactRef(input.artifactRef);
  if (!artifactRef) return { ok: false, errorKey: "deploy.val_artifact_ref" };
  const artifactSha256 = validateDeploySha256(input.artifactSha256);
  if (!artifactSha256) return { ok: false, errorKey: "deploy.val_artifact_sha256" };
  if (hasDeployControlChars(input.approvalId)) return { ok: false, errorKey: "deploy.val_control_chars" };
  const approvalId = input.approvalId.trim();
  const tierRaw = (input.autonomyTier ?? "").trim();
  if (tierRaw && !DEPLOY_AUTONOMY_TIERS.includes(tierRaw as DeployAutonomyTier)) return { ok: false, errorKey: "deploy.val_autonomy_tier" };
  if ((input.requireTier3Approval || tierRaw === "TIER_3_SUPERVISED") && !approvalId) return { ok: false, errorKey: "deploy.val_approval_required" };
  const summaryRaw = input.summary ?? "";
  if (hasDeployControlChars(summaryRaw)) return { ok: false, errorKey: "deploy.val_control_chars" };
  const payload: ExecuteDeployRolloutRequest = { artifact_ref: artifactRef, artifact_sha256: artifactSha256 };
  if (tierRaw) payload.autonomy_tier = tierRaw as DeployAutonomyTier;
  if (approvalId) payload.approval_id = approvalId;
  if (input.allowSameDigest) payload.allow_same_digest = true;
  if (summaryRaw.trim()) payload.summary = summaryRaw.trim();
  if (input.desiredTopology) payload.desired_topology = input.desiredTopology;
  if (input.currentServices) payload.current_services = input.currentServices;
  if (input.currentCartridges) payload.current_cartridges = input.currentCartridges;
  if (input.currentRoutes) payload.current_routes = input.currentRoutes;
  return { ok: true, payload };
}

export function buildManualDeployRollbackPayload(input: {
  targetReleaseId?: string; approvalId?: string; autonomyTier?: string;
  reason?: string; verifyCanary?: boolean; requireTier3Approval?: boolean;
}): DeployBuildResult<{ payload: ManualDeployRollbackRequest }> {
  const relRaw = input.targetReleaseId ?? "";
  let targetReleaseId = "";
  if (relRaw.trim()) {
    const validRel = validateDeploySlug(relRaw.trim());
    if (!validRel || hasDeployControlChars(relRaw)) return { ok: false, errorKey: "deploy.val_release_id" };
    targetReleaseId = validRel;
  }
  const aprRaw = input.approvalId ?? "";
  if (hasDeployControlChars(aprRaw)) return { ok: false, errorKey: "deploy.val_control_chars" };
  const approvalId = aprRaw.trim();
  const tierRaw = (input.autonomyTier ?? "").trim();
  if (tierRaw && !DEPLOY_AUTONOMY_TIERS.includes(tierRaw as DeployAutonomyTier)) return { ok: false, errorKey: "deploy.val_autonomy_tier" };
  if ((input.requireTier3Approval || tierRaw === "TIER_3_SUPERVISED") && !approvalId) return { ok: false, errorKey: "deploy.val_approval_required" };
  const reasonRaw = input.reason ?? "";
  if (hasDeployControlChars(reasonRaw)) return { ok: false, errorKey: "deploy.val_control_chars" };
  const payload: ManualDeployRollbackRequest = {};
  if (targetReleaseId) payload.target_release_id = targetReleaseId;
  if (tierRaw) payload.autonomy_tier = tierRaw as DeployAutonomyTier;
  if (approvalId) payload.approval_id = approvalId;
  if (reasonRaw.trim()) payload.reason = reasonRaw.trim();
  if (input.verifyCanary) payload.verify_canary = true;
  return { ok: true, payload };
}

export function parseDeployTopologyDraft(rawJson: string): DeployBuildResult<{ bundle: TopologyBundle }> {
  const trimmed = (rawJson ?? "").trim();
  if (!trimmed) return { ok: false, errorKey: "deploy.val_topology_json" };
  let parsed: unknown;
  try { parsed = JSON.parse(trimmed); } catch { return { ok: false, errorKey: "deploy.val_topology_json" }; }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return { ok: false, errorKey: "deploy.val_topology_json" };
  const obj = parsed as Record<string, unknown>;
  if (
    typeof obj.schema_version !== "string" || !obj.schema_version.trim() ||
    typeof obj.project_id !== "string" || !validateDeploySlug(obj.project_id) ||
    !Array.isArray(obj.services) || !Array.isArray(obj.active_cartridges) || !Array.isArray(obj.routes)
  ) return { ok: false, errorKey: "deploy.val_topology_json" };
  const bundle: TopologyBundle = {
    schema_version: obj.schema_version.trim(), project_id: obj.project_id,
    services: obj.services as TopologyService[], active_cartridges: obj.active_cartridges as string[],
    routes: obj.routes as TopologyRoute[],
  };
  if (typeof obj.signer_fingerprint === "string" && obj.signer_fingerprint.trim()) bundle.signer_fingerprint = obj.signer_fingerprint.trim();
  if (typeof obj.bundle_signature === "string" && obj.bundle_signature.trim()) bundle.bundle_signature = obj.bundle_signature.trim();
  return { ok: true, bundle };
}

export function badgeClassForDeployStatus(status: string | undefined): string {
  if (status === "healthy" || status === "promoted" || status === "succeeded") return "syn-badge syn-badge-ok";
  if (status === "deploying" || status === "rolled_back" || status === "rolling_back") return "syn-badge syn-badge-warn";
  if (status === "failed") return "syn-badge syn-badge-err";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForCanaryPassed(passed: boolean | undefined): string {
  if (passed === true) return "syn-badge syn-badge-ok";
  if (passed === false) return "syn-badge syn-badge-err";
  return "syn-badge syn-badge-muted";
}

export function deployStatusLabelKey(status: string | undefined): TranslationKey {
  switch (status) {
    case "idle": return "deploy.status_idle";
    case "deploying": return "deploy.status_deploying";
    case "healthy": return "deploy.status_healthy";
    case "promoted": return "deploy.status_promoted";
    case "rolled_back": return "deploy.status_rolled_back";
    case "failed": return "deploy.status_failed";
    case "succeeded": return "deploy.status_succeeded";
    default: return "deploy.status_unknown";
  }
}

export function truncateDeployDigest(hex: string | undefined | null, chars = 12): string {
  const trimmed = (hex ?? "").trim();
  if (!trimmed) return "—";
  const safeLen = chars >= 4 ? chars : 12;
  return trimmed.length <= safeLen ? trimmed : `${trimmed.slice(0, safeLen)}…`;
}

export function formatDeployArtifactRef(ref: string | undefined | null): string {
  const trimmed = (ref ?? "").trim();
  if (!trimmed) return "—";
  return trimmed.replace(/@sha256:([0-9a-f]{8})[0-9a-f]+/i, "@sha256:$1…");
}

function clampLimit(limit: number): number {
  const raw = Number.isFinite(limit) ? Math.floor(limit) : DEFAULT_LIMIT;
  return Math.min(MAX_LIMIT, Math.max(1, raw));
}

export function deployStatusQuery(nodeId?: string): string {
  const clean = nodeId?.trim() ?? "";
  return clean ? `?node_id=${encodeURIComponent(clean)}` : "";
}

export function deployPipelinesQuery(params: { projectId?: string; environment?: string; limit?: number } = {}): string {
  const parts: string[] = [];
  const proj = params.projectId?.trim() ?? "";
  const env = params.environment?.trim() ?? "";
  if (proj) parts.push(`project_id=${encodeURIComponent(proj)}`);
  if (env) parts.push(`environment=${encodeURIComponent(env)}`);
  if (params.limit !== undefined) parts.push(`limit=${clampLimit(params.limit)}`);
  return parts.length > 0 ? `?${parts.join("&")}` : "";
}

export function deployLimitQuery(limit?: number): string {
  return limit === undefined ? "" : `?limit=${clampLimit(limit)}`;
}
