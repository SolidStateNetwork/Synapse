// Pure validation, payload-building, badge, and formatting helpers for the embedded Stacks tab (ADR-034).
import type { TranslationKey } from "./i18n/en.ts";
import type {
  CreateStackRequest, StackAutonomyTier, StackDefinitionRecord, StackDeployRequest,
  StackRollbackRequest, StackSecretSetRequest, StackTierApprovalRequest,
  StackValidationPolicy, UpdateStackRequest,
} from "./stacksApi.ts";

export const STACK_SLUG_PATTERN = "[a-z0-9][a-z0-9._\\-]{0,63}";
export const STACK_ENV_KEY_PATTERN = "[A-Z_][A-Z0-9_]{0,127}";
export const STACK_AUTONOMY_TIERS: readonly StackAutonomyTier[] = [
  "TIER_1_UNLEASHED",
  "TIER_2_WORKSPACE_JAIL",
  "TIER_3_SUPERVISED",
];
export const FORBIDDEN_STACK_ENV_KEYS: readonly string[] = [
  "SYNAPSE_STACK_ID", "LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT", "LD_DEBUG",
  "PATH", "IFS", "BASH_ENV", "ENV", "PROMPT_COMMAND",
];

const SLUG_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const ENV_KEY_RE = /^[A-Z_][A-Z0-9_]{0,127}$/;
const CONTROL_RE = /[\u0000-\u001f\u007f]/;
const FORBIDDEN_ENV_SET = new Set(FORBIDDEN_STACK_ENV_KEYS);
const SECRET_KEY_MARKERS = [
  "PASSWORD", "PASSWD", "SECRET", "TOKEN", "API_KEY",
  "PRIVATE_KEY", "ACCESS_KEY", "SIGNING_KEY", "WEBHOOK_KEY",
];
const HIGH_CONFIDENCE_SECRET_PATTERNS = [
  /-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----/,
  /\bsyn_(?:setup|join|sess|mcp|git|whk)_[A-Za-z0-9._~+/=-]{3,}/,
  /\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b/,
  /\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b/,
  /\b[A]KIA[0-9A-Z]{16}\b/,
];
const ALLOWED_POLICY_KEYS = new Set([
  "allow_bind_mounts", "allowed_bind_prefixes", "allow_unpinned_images", "allow_privileged_ports",
]);
const ACTIVE_STATUSES = new Set(["deployed", "starting", "degraded"]);
const MAX_STACK_NAME_RUNES = 120;
const MAX_REPO_URL_LEN = 300;
const MAX_BRANCH_LEN = 120;
const MAX_ENV_VARS = 128;
const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 500;

export interface StackFormState {
  id: string; projectId: string; nodeId: string; name: string; filename: string;
  repoUrl: string; branch: string; composePath: string; policyJson: string; nonSecretEnvText: string;
}

export const EMPTY_STACK_FORM: StackFormState = {
  id: "", projectId: "", nodeId: "local-node", name: "", filename: "compose.yaml",
  repoUrl: "", branch: "main", composePath: "compose.yaml", policyJson: "", nonSecretEnvText: "",
};

export type StackBuildResult<T> = ({ ok: true } & T) | { ok: false; errorKey: TranslationKey };

export function validateStackSlug(raw: string): string | null {
  if (CONTROL_RE.test(raw) || raw !== raw.trim()) return null;
  if (!SLUG_RE.test(raw) || raw.includes("..")) return null;
  return raw;
}

export function validateNodeOrProjectSlug(raw: string): string | null {
  return validateStackSlug(raw);
}

export function validateEnvKey(raw: string): string | null {
  if (CONTROL_RE.test(raw) || raw !== raw.trim()) return null;
  if (!ENV_KEY_RE.test(raw) || FORBIDDEN_ENV_SET.has(raw)) return null;
  return raw;
}

export function validateRelativeComposePath(raw: string, fallback = "compose.yaml"): string | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (trimmed === "") return fallback;
  if (trimmed.startsWith("/") || trimmed.startsWith("\\") || trimmed.includes("..")) return null;
  return trimmed.replaceAll("\\", "/");
}

export function validateStackFilename(
  raw: string
): { ok: true; value: string; legacyHint: boolean } | { ok: false; errorKey: TranslationKey } {
  const clean = validateRelativeComposePath(raw, "compose.yaml");
  if (!clean) return { ok: false, errorKey: "stacks.val_filename" };
  const base = clean.split("/").pop()!.toLowerCase();
  return { ok: true, value: clean, legacyHint: base === "docker-compose.yml" || base === "docker-compose.yaml" };
}

function isSecretLikeEnvKey(key: string): boolean {
  const upper = key.toUpperCase();
  return SECRET_KEY_MARKERS.some((marker) => upper.includes(marker));
}

function containsHighConfidenceSecret(value: string): boolean {
  return HIGH_CONFIDENCE_SECRET_PATTERNS.some((pat) => pat.test(value));
}

export function parseNonSecretEnvText(
  raw: string
): { ok: true; env: Record<string, string> } | { ok: false; errorKey: TranslationKey } {
  const env: Record<string, string> = {};
  let count = 0;
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    const eq = line.indexOf("=");
    if (eq <= 0) return { ok: false, errorKey: "stacks.val_non_secret_env" };
    const key = line.slice(0, eq).trim();
    const val = line.slice(eq + 1).trim();
    if (
      CONTROL_RE.test(key) || CONTROL_RE.test(val) || !ENV_KEY_RE.test(key) ||
      FORBIDDEN_ENV_SET.has(key) || isSecretLikeEnvKey(key) || containsHighConfidenceSecret(val)
    ) {
      return { ok: false, errorKey: "stacks.val_non_secret_env" };
    }
    count++;
    if (count > MAX_ENV_VARS) return { ok: false, errorKey: "stacks.val_non_secret_env" };
    env[key] = val;
  }
  return { ok: true, env };
}

export function formatNonSecretEnvText(env: Record<string, string> | undefined | null): string {
  if (!env) return "";
  return Object.keys(env).sort().map((key) => `${key}=${env[key]}`).join("\n");
}

export function parsePolicyJson(
  raw: string
): { ok: true; policy?: StackValidationPolicy } | { ok: false; errorKey: TranslationKey } {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: true };
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return { ok: false, errorKey: "stacks.val_policy_json" };
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return { ok: false, errorKey: "stacks.val_policy_json" };
  }
  const obj = parsed as Record<string, unknown>;
  for (const [k, v] of Object.entries(obj)) {
    if (!ALLOWED_POLICY_KEYS.has(k)) return { ok: false, errorKey: "stacks.val_policy_json" };
    if (k === "allowed_bind_prefixes") {
      if (!Array.isArray(v) || v.some((item) => typeof item !== "string")) {
        return { ok: false, errorKey: "stacks.val_policy_json" };
      }
    } else if (typeof v !== "boolean") {
      return { ok: false, errorKey: "stacks.val_policy_json" };
    }
  }
  return { ok: true, policy: obj as StackValidationPolicy };
}

export function stackToForm(stack: StackDefinitionRecord): StackFormState {
  const policyText = (stack.policy_json || "").trim();
  return {
    id: stack.id, projectId: stack.project_id, nodeId: stack.node_id, name: stack.name,
    filename: stack.filename, repoUrl: stack.repo_url, branch: stack.branch,
    composePath: stack.compose_path, policyJson: policyText === "{}" ? "" : policyText,
    nonSecretEnvText: formatNonSecretEnvText(stack.non_secret_env),
  };
}

function validateStackName(raw: string): string | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (!trimmed || [...trimmed].length > MAX_STACK_NAME_RUNES) return null;
  return trimmed;
}

function validateOptionalText(raw: string, maxLen: number): string | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  return trimmed.length <= maxLen ? trimmed : null;
}

function normalizePolicyJsonKey(raw: string): string {
  const parsed = parsePolicyJson(raw);
  return parsed.ok ? JSON.stringify(parsed.policy ?? {}) : raw.trim();
}

export function buildCreateStackPayload(form: StackFormState): StackBuildResult<{ payload: CreateStackRequest }> {
  const id = validateStackSlug(form.id);
  if (!id) return { ok: false, errorKey: "stacks.val_stack_id" };
  const projectId = validateNodeOrProjectSlug(form.projectId);
  if (!projectId) return { ok: false, errorKey: "stacks.val_project_id" };
  const nodeId = validateNodeOrProjectSlug(form.nodeId);
  if (!nodeId) return { ok: false, errorKey: "stacks.val_node_id" };
  const name = validateStackName(form.name);
  if (!name) return { ok: false, errorKey: "stacks.val_name" };
  const filename = validateStackFilename(form.filename);
  if (!filename.ok) return { ok: false, errorKey: filename.errorKey };
  const composePath = validateRelativeComposePath(form.composePath);
  if (!composePath) return { ok: false, errorKey: "stacks.val_compose_path" };
  const repoUrl = validateOptionalText(form.repoUrl, MAX_REPO_URL_LEN);
  if (repoUrl === null) return { ok: false, errorKey: "stacks.val_repo_url" };
  const branch = validateOptionalText(form.branch, MAX_BRANCH_LEN);
  if (branch === null) return { ok: false, errorKey: "stacks.val_branch" };
  const policyRes = parsePolicyJson(form.policyJson);
  if (!policyRes.ok) return { ok: false, errorKey: policyRes.errorKey };
  const envRes = parseNonSecretEnvText(form.nonSecretEnvText);
  if (!envRes.ok) return { ok: false, errorKey: envRes.errorKey };

  const payload: CreateStackRequest = {
    id, project_id: projectId, node_id: nodeId, name,
    filename: filename.value, branch: branch || "main", compose_path: composePath,
  };
  if (repoUrl) payload.repo_url = repoUrl;
  if (policyRes.policy) payload.policy = policyRes.policy;
  if (Object.keys(envRes.env).length > 0) payload.non_secret_env = envRes.env;
  return { ok: true, payload };
}

/** Builds a pointer-field PATCH payload, omitting every unchanged field. */
export function buildUpdateStackPayload(
  form: StackFormState,
  original: StackDefinitionRecord
): StackBuildResult<{ payload: UpdateStackRequest }> {
  const name = validateStackName(form.name);
  if (!name) return { ok: false, errorKey: "stacks.val_name" };
  const filename = validateStackFilename(form.filename);
  if (!filename.ok) return { ok: false, errorKey: filename.errorKey };
  const repoUrl = validateOptionalText(form.repoUrl, MAX_REPO_URL_LEN);
  if (repoUrl === null) return { ok: false, errorKey: "stacks.val_repo_url" };
  const branch = validateOptionalText(form.branch, MAX_BRANCH_LEN);
  if (branch === null) return { ok: false, errorKey: "stacks.val_branch" };
  const composePath = validateRelativeComposePath(form.composePath);
  if (!composePath) return { ok: false, errorKey: "stacks.val_compose_path" };
  const policyRes = parsePolicyJson(form.policyJson);
  if (!policyRes.ok) return { ok: false, errorKey: policyRes.errorKey };
  const envRes = parseNonSecretEnvText(form.nonSecretEnvText);
  if (!envRes.ok) return { ok: false, errorKey: envRes.errorKey };

  const payload: UpdateStackRequest = {};
  const nextBranch = branch || "main";
  if (name !== original.name) payload.name = name;
  if (filename.value !== original.filename) payload.filename = filename.value;
  if (repoUrl !== original.repo_url) payload.repo_url = repoUrl;
  if (nextBranch !== original.branch) payload.branch = nextBranch;
  if (composePath !== original.compose_path) payload.compose_path = composePath;
  if (JSON.stringify(policyRes.policy ?? {}) !== normalizePolicyJsonKey(original.policy_json)) {
    payload.policy = policyRes.policy ?? {};
  }
  if (formatNonSecretEnvText(envRes.env) !== formatNonSecretEnvText(original.non_secret_env)) {
    payload.non_secret_env = envRes.env;
  }
  return { ok: true, payload };
}

export function buildStackSecretPayload(key: string, value: string): StackBuildResult<{ payload: StackSecretSetRequest }> {
  const cleanKey = validateEnvKey(key);
  if (!cleanKey) return { ok: false, errorKey: "stacks.val_env_key" };
  if (value.length === 0 || value.includes("\u0000")) return { ok: false, errorKey: "stacks.val_secret_value" };
  return { ok: true, payload: { key: cleanKey, value } };
}

export function buildTierApprovalPayload(
  autonomyTier: string,
  approvalId: string,
  requireApproval = false
): StackBuildResult<{ payload: StackTierApprovalRequest }> {
  const tierTrimmed = autonomyTier.trim();
  if (tierTrimmed && !STACK_AUTONOMY_TIERS.includes(tierTrimmed as StackAutonomyTier)) {
    return { ok: false, errorKey: "stacks.val_autonomy_tier" };
  }
  if (CONTROL_RE.test(approvalId)) return { ok: false, errorKey: "stacks.val_control_chars" };
  const cleanApproval = approvalId.trim();
  if ((requireApproval || tierTrimmed === "TIER_3_SUPERVISED") && !cleanApproval) {
    return { ok: false, errorKey: "stacks.val_approval_required" };
  }
  const payload: StackTierApprovalRequest = {};
  if (tierTrimmed) payload.autonomy_tier = tierTrimmed as StackAutonomyTier;
  if (cleanApproval) payload.approval_id = cleanApproval;
  return { ok: true, payload };
}

export function buildDeployStackPayload(input: {
  compose: string; autonomyTier: string; approvalId: string;
}): StackBuildResult<{ payload: StackDeployRequest }> {
  if (input.compose.includes("\u0000")) return { ok: false, errorKey: "stacks.val_control_chars" };
  if (!input.compose.trim()) return { ok: false, errorKey: "stacks.val_compose_required" };
  const tierRes = buildTierApprovalPayload(input.autonomyTier, input.approvalId, false);
  if (!tierRes.ok) return { ok: false, errorKey: tierRes.errorKey };
  return { ok: true, payload: { compose: input.compose, ...tierRes.payload } };
}

export function buildRollbackStackPayload(input: {
  revisionId: string; autonomyTier: string; approvalId: string;
}): StackBuildResult<{ payload: StackRollbackRequest }> {
  if (CONTROL_RE.test(input.revisionId)) return { ok: false, errorKey: "stacks.val_control_chars" };
  const revId = input.revisionId.trim();
  if (!revId) return { ok: false, errorKey: "stacks.val_revision_required" };
  const tierRes = buildTierApprovalPayload(input.autonomyTier, input.approvalId, false);
  if (!tierRes.ok) return { ok: false, errorKey: tierRes.errorKey };
  return { ok: true, payload: { revision_id: revId, ...tierRes.payload } };
}

export function isActiveStackStatus(status: string | undefined): boolean {
  return status !== undefined && ACTIVE_STATUSES.has(status);
}

export function badgeClassForStackStatus(status: string | undefined): string {
  if (status === "deployed") return "syn-badge syn-badge-ok";
  if (status === "degraded" || status === "starting") return "syn-badge syn-badge-warn";
  if (status === "failed") return "syn-badge syn-badge-err";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForDeploymentStatus(status: string | undefined): string {
  if (status === "succeeded") return "syn-badge syn-badge-ok";
  if (status === "failed") return "syn-badge syn-badge-err";
  if (status === "running") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForAutonomyTier(tier: string | undefined): string {
  if (tier === "TIER_1_UNLEASHED") return "syn-badge syn-badge-err";
  if (tier === "TIER_2_WORKSPACE_JAIL") return "syn-badge syn-badge-ok";
  if (tier === "TIER_3_SUPERVISED") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-muted";
}

export function stackStatusLabelKey(status: string | undefined): TranslationKey {
  switch (status) {
    case "pending": return "stacks.status_pending";
    case "starting": return "stacks.status_starting";
    case "deployed": return "stacks.status_deployed";
    case "degraded": return "stacks.status_degraded";
    case "stopped": return "stacks.status_stopped";
    case "removed": return "stacks.status_removed";
    case "failed": return "stacks.status_failed";
    case "succeeded": return "stacks.status_succeeded";
    default: return "stacks.status_unknown";
  }
}

export function shortSha(hex: string | undefined | null, chars = 12): string {
  const trimmed = (hex ?? "").trim();
  if (!trimmed) return "—";
  const safeLen = chars >= 4 ? chars : 12;
  return trimmed.length <= safeLen ? trimmed : `${trimmed.slice(0, safeLen)}…`;
}

function clampLimit(limit: number): number {
  const raw = Number.isFinite(limit) ? Math.floor(limit) : DEFAULT_LIMIT;
  return Math.min(MAX_LIMIT, Math.max(1, raw));
}

export function stacksStatusQuery(nodeId?: string): string {
  const clean = nodeId?.trim() ?? "";
  return clean ? `?node_id=${encodeURIComponent(clean)}` : "";
}

export function stacksListQuery(params: { projectId?: string; nodeId?: string; limit?: number } = {}): string {
  const parts: string[] = [];
  const proj = params.projectId?.trim() ?? "";
  const node = params.nodeId?.trim() ?? "";
  if (proj) parts.push(`project_id=${encodeURIComponent(proj)}`);
  if (node) parts.push(`node_id=${encodeURIComponent(node)}`);
  if (params.limit !== undefined) parts.push(`limit=${clampLimit(params.limit)}`);
  return parts.length > 0 ? `?${parts.join("&")}` : "";
}

export function stacksLimitQuery(limit?: number): string {
  return limit === undefined ? "" : `?limit=${clampLimit(limit)}`;
}
