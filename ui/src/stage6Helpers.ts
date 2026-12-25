// Pure validators, parsers, cycle checker, payload builders, and display helpers for Stage 6 (0 any).
import type { TranslationKey } from "./i18n/en.ts";
import type {
  BlueprintDeployBody,
  BlueprintUndeployBody,
  CartridgeCreateBody,
  LexiconUpdateBody,
  PlaybookSaveBody,
  PlaybookStep,
  ProjectNodeAssignBody,
  Stage6AutonomyTier,
  Stage6LexiconMode,
  Stage6PlaybookAction,
  Stage6UpdateKind,
  Stage6UpdateStage,
  Stage6Visibility,
  UpdateApplyBody,
  UpdatePlanBody,
} from "./stage6Api.ts";

export const STAGE6_SLUG_PATTERN = "(?!.*\\.\\.)[A-Za-z0-9][A-Za-z0-9._\\-]{0,63}";
export const STAGE6_CARTRIDGE_PATTERN = "(?!.*\\.\\.)[a-z0-9][a-z0-9_\\-]{0,63}";
export const STAGE6_SHA256_PATTERN = "[0-9a-f]{64}";
export const STAGE6_PLAYBOOK_ACTIONS = ["audit_note", "verify_lexicon", "check_blueprint", "emit_event", "noop_gate", "fail_gate"] as const;
export const STAGE6_LEXICON_DOCS = ["Architecture.md", "Memory.md", "Milestones.md", "AGENTS.md"] as const;
export const STAGE6_AUTONOMY_TIERS = ["TIER_1_UNLEASHED", "TIER_2_WORKSPACE_JAIL", "TIER_3_SUPERVISED"] as const;
export const STAGE6_BIND_ADDRESSES = ["127.0.0.1", "::1", "0.0.0.0"] as const;
export const STAGE6_CORS_POLICIES = ["same-origin", "none"] as const;
export const STAGE6_UPDATE_KINDS = ["core", "axon", "fleet"] as const;
export const STAGE6_LEXICON_MODES = ["overwrite", "append", "replace_section"] as const;

const CONTROL_CHAR_RE = /[\x00-\x1f\x7f-\x9f]/;
const SLUG_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const CARTRIDGE_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
const SHA256_LOWER_RE = /^[0-9a-f]{64}$/;
const ALLOWED_ACTION_SET: ReadonlySet<string> = new Set(STAGE6_PLAYBOOK_ACTIONS);
const ALLOWED_LEXICON_SET: ReadonlySet<string> = new Set(STAGE6_LEXICON_DOCS);
const RESERVED_BLUEPRINT_PORTS: ReadonlySet<number> = new Set([22, 8090, 51820, 8443]);
const MAX_PLAYBOOK_STEPS = 32;

export type Stage6ValidationResult<T> = { ok: true; payload: T } | { ok: false; errorKey: TranslationKey };

export interface Stage6PlaybookFormState {
  id: string;
  projectId: string;
  name: string;
  cronExpr: string;
  enabled: boolean;
  stepsText: string;
}

export interface Stage6BlueprintFormState {
  blueprintId: string;
  projectId: string;
  nodeId: string;
  port: string;
  bindAddress: string;
  corsPolicy: string;
  approvalId: string;
}

export interface Stage6UpdatePlanFormState {
  id: string;
  projectId: string;
  targetKind: Stage6UpdateKind;
  targetVersion: string;
  targetNodesText: string;
  canaryNodeId: string;
  artifactUrl: string;
  artifactSha256: string;
  signature: string;
  payloadText: string;
}

export const EMPTY_PLAYBOOK_FORM: Stage6PlaybookFormState = {
  id: "",
  projectId: "default-project",
  name: "",
  cronExpr: "",
  enabled: true,
  stepsText: "step1,audit_note",
};

export const EMPTY_UPDATE_PLAN_FORM: Stage6UpdatePlanFormState = {
  id: "",
  projectId: "default-project",
  targetKind: "core",
  targetVersion: "",
  targetNodesText: "",
  canaryNodeId: "",
  artifactUrl: "",
  artifactSha256: "",
  signature: "",
  payloadText: "",
};

export function encodeUtf8ToBase64(text: string): string {
  const bytes = new TextEncoder().encode(text);
  let binary = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(binary);
}

export const hasControlChars = (raw: string): boolean => CONTROL_CHAR_RE.test(raw);
export const isValidStage6Slug = (raw: string): boolean =>
  Boolean(raw) && !hasControlChars(raw) && raw === raw.trim() && SLUG_RE.test(raw) && !raw.includes("..");
export const isValidCartridgeId = (raw: string): boolean =>
  Boolean(raw) && !hasControlChars(raw) && raw === raw.trim() && CARTRIDGE_RE.test(raw) && !raw.includes("..");
export const isValidSha256 = (raw: string): boolean => SHA256_LOWER_RE.test(raw);

function parseStrictNonNegInt(raw: string): number | null {
  if (!/^\d+$/.test(raw)) return null;
  const n = Number(raw);
  return Number.isSafeInteger(n) ? n : null;
}

function validateCronField(field: string, minVal: number, maxVal: number): boolean {
  if (!field) return false;
  for (const part of field.split(",")) {
    if (!part || part.includes("+")) return false;
    const slashIdx = part.indexOf("/");
    let base = part;
    if (slashIdx !== -1) {
      if (part.indexOf("/", slashIdx + 1) !== -1) return false;
      base = part.slice(0, slashIdx);
      const step = parseStrictNonNegInt(part.slice(slashIdx + 1));
      if (step === null || step <= 0 || step > maxVal) return false;
    }
    if (base === "*") continue;
    const dashIdx = base.indexOf("-");
    if (dashIdx !== -1) {
      if (base.indexOf("-", dashIdx + 1) !== -1) return false;
      const lo = parseStrictNonNegInt(base.slice(0, dashIdx));
      const hi = parseStrictNonNegInt(base.slice(dashIdx + 1));
      if (lo === null || hi === null || lo < minVal || lo > maxVal || hi < minVal || hi > maxVal || hi < lo) return false;
    } else {
      const val = parseStrictNonNegInt(base);
      if (val === null || val < minVal || val > maxVal) return false;
    }
  }
  return true;
}

export function validateCronExpr(expr: string): boolean {
  if (hasControlChars(expr)) return false;
  const clean = expr.trim();
  if (clean === "") return true;
  if (clean.length > 64) return false;
  const fields = clean.split(/\s+/);
  if (fields.length !== 5) return false;
  const bounds: ReadonlyArray<readonly [number, number]> = [[0, 59], [0, 23], [1, 31], [1, 12], [0, 7]];
  return fields.every((f, i) => validateCronField(f, bounds[i][0], bounds[i][1]));
}

function isNonCanonicalIPv4(host: string): boolean {
  const clean = host.endsWith(".") ? host.slice(0, -1) : host;
  if (!clean) return false;
  const parts = clean.split(".");
  let allNumeric = true;
  for (const p of parts) {
    if (!p) return false;
    if (p.startsWith("0x") || p.startsWith("0X")) {
      if (!/^0[xX][0-9a-fA-F]*$/.test(p)) allNumeric = false;
    } else if (!/^\d+$/.test(p)) {
      allNumeric = false;
    }
  }
  if (!allNumeric) return false;
  if (parts.length !== 4) return true;
  return parts.some((p) => p.startsWith("0x") || p.startsWith("0X") || (p.length > 1 && p.startsWith("0")));
}

function ipv4ToInt(ip: string): number | null {
  const parts = ip.split(".");
  if (parts.length !== 4 || !parts.every((p) => /^(?:0|[1-9]\d{0,2})$/.test(p))) return null;
  const nums = parts.map(Number);
  if (nums.some((n) => n < 0 || n > 255)) return null;
  return ((nums[0] << 24) | (nums[1] << 16) | (nums[2] << 8) | nums[3]) >>> 0;
}

function isPrivateOrReservedV4Int(val: number): boolean {
  const first = (val >>> 24) & 255;
  const second = (val >>> 16) & 255;
  const third = (val >>> 8) & 255;
  if (first === 0 || first === 10 || first === 127 || first >= 224) return true;
  if (first === 100 && second >= 64 && second <= 127) return true;
  if (first === 169 && second === 254) return true;
  if (first === 172 && second >= 16 && second <= 31) return true;
  if (first === 192 && second === 168) return true;
  if (first === 192 && second === 0 && third === 0) return true;
  if (first === 198 && (second === 18 || second === 19)) return true;
  return false;
}

function isPrivateOrReservedIPv6(raw: string): boolean {
  const host = raw.replace(/^\[|\]$/g, "").toLowerCase();
  if (host === "::" || host === "::1") return true;
  if (/^::ffff:/i.test(host)) {
    const tail = host.slice(7);
    const v4 = ipv4ToInt(tail);
    if (v4 !== null) return isPrivateOrReservedV4Int(v4);
    const hexMatch = tail.match(/^([0-9a-f]{1,4}):([0-9a-f]{1,4})$/);
    if (hexMatch) {
      const hi = parseInt(hexMatch[1], 16);
      const lo = parseInt(hexMatch[2], 16);
      return isPrivateOrReservedV4Int(((hi << 16) | lo) >>> 0);
    }
    return true;
  }
  const firstSeg = host.split(":")[0] || "0";
  const firstVal = parseInt(firstSeg, 16);
  if (Number.isNaN(firstVal)) return true;
  if ((firstVal & 0xffc0) === 0xfe80 || (firstVal & 0xfe00) === 0xfc00 || (firstVal & 0xff00) === 0xff00) return true;
  if (host.startsWith("64:ff9b:") || host.startsWith("2002:") || host.startsWith("100:")) return true;
  return false;
}

export function validateHttpsArtifactUrl(raw: string): boolean {
  if (!raw || hasControlChars(raw) || raw !== raw.trim()) return false;
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    return false;
  }
  if (parsed.protocol !== "https:" || parsed.username !== "" || parsed.password !== "") return false;
  const host = parsed.hostname;
  const hostTrim = host.toLowerCase().replace(/\.+$/, "");
  if (!hostTrim || hostTrim === "localhost" || hostTrim.endsWith(".localhost")) return false;
  if (isNonCanonicalIPv4(host)) return false;
  if (host.startsWith("[") || host.includes(":")) return !isPrivateOrReservedIPv6(host);
  const v4 = ipv4ToInt(host);
  if (v4 !== null) return !isPrivateOrReservedV4Int(v4);
  return !host.includes("%");
}

function validatePlaybookSteps(steps: PlaybookStep[]): Stage6ValidationResult<PlaybookStep[]> {
  if (steps.length < 1 || steps.length > MAX_PLAYBOOK_STEPS) return { ok: false, errorKey: "stage6.val_steps" };
  const index = new Map<string, PlaybookStep>();
  const normalized: PlaybookStep[] = [];
  for (const st of steps) {
    if (!isValidStage6Slug(st.id) || index.has(st.id) || !ALLOWED_ACTION_SET.has(st.action)) {
      return { ok: false, errorKey: "stage6.val_steps" };
    }
    const note = st.note ?? "";
    if (hasControlChars(note) || [...note].length > 200) return { ok: false, errorKey: "stage6.val_steps" };
    const clean: PlaybookStep = { id: st.id, action: st.action };
    if (st.on_success) clean.on_success = st.on_success;
    if (st.on_failure) clean.on_failure = st.on_failure;
    if (note) clean.note = note;
    index.set(clean.id, clean);
    normalized.push(clean);
  }
  for (const st of normalized) {
    for (const next of [st.on_success, st.on_failure]) {
      if (!next) continue;
      if (next === st.id) return { ok: false, errorKey: "stage6.val_steps_cycle" };
      if (!index.has(next)) return { ok: false, errorKey: "stage6.val_steps" };
    }
  }
  // 3-color DFS matching internal/stage6svc/playbooks.go: 0=unvisited, 1=visiting, 2=visited.
  const color = new Map<string, number>();
  const dfs = (id: string): boolean => {
    color.set(id, 1);
    const st = index.get(id);
    if (st) {
      for (const next of [st.on_success, st.on_failure]) {
        if (!next) continue;
        const c = color.get(next) ?? 0;
        if (c === 1) return false;
        if (c === 0 && !dfs(next)) return false;
      }
    }
    color.set(id, 2);
    return true;
  };
  for (const st of normalized) {
    if ((color.get(st.id) ?? 0) === 0 && !dfs(st.id)) {
      return { ok: false, errorKey: "stage6.val_steps_cycle" };
    }
  }
  return { ok: true, payload: normalized };
}

export function parsePlaybookStepsInput(raw: string): Stage6ValidationResult<PlaybookStep[]> {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false, errorKey: "stage6.val_steps" };
  if (trimmed.startsWith("[")) {
    let parsed: unknown;
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return { ok: false, errorKey: "stage6.val_steps" };
    }
    if (!Array.isArray(parsed)) return { ok: false, errorKey: "stage6.val_steps" };
    const steps: PlaybookStep[] = [];
    for (const row of parsed) {
      if (typeof row !== "object" || row === null) return { ok: false, errorKey: "stage6.val_steps" };
      const rec = row as Record<string, unknown>;
      if (typeof rec.id !== "string" || typeof rec.action !== "string") return { ok: false, errorKey: "stage6.val_steps" };
      steps.push({
        id: rec.id,
        action: rec.action as Stage6PlaybookAction,
        on_success: typeof rec.on_success === "string" ? rec.on_success : undefined,
        on_failure: typeof rec.on_failure === "string" ? rec.on_failure : undefined,
        note: typeof rec.note === "string" ? rec.note : undefined,
      });
    }
    return validatePlaybookSteps(steps);
  }
  const steps: PlaybookStep[] = [];
  for (const line of trimmed.split(/\r?\n/)) {
    const clean = line.trim();
    if (!clean) continue;
    const parts = clean.split(",");
    if (parts.length < 2 || parts.length > 5) return { ok: false, errorKey: "stage6.val_steps" };
    const id = parts[0].trim();
    const action = parts[1].trim() as Stage6PlaybookAction;
    const onSuccess = parts[2]?.trim() || undefined;
    const onFailure = parts[3]?.trim() || undefined;
    const note = parts[4]?.trim() || undefined;
    steps.push({ id, action, on_success: onSuccess, on_failure: onFailure, note });
  }
  return validatePlaybookSteps(steps);
}

export function badgeClassForBlueprintStatus(status: string): string {
  if (status === "deployed") return "syn-badge syn-badge-ok";
  if (status === "failed") return "syn-badge syn-badge-danger";
  if (status === "undeployed") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForPlaybookStatus(status: string): string {
  if (status === "succeeded") return "syn-badge syn-badge-ok";
  if (status === "rolled_back") return "syn-badge syn-badge-warn";
  if (status === "failed") return "syn-badge syn-badge-danger";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForUpdateStatus(status: string): string {
  if (status === "applied" || status === "canary_applied") return "syn-badge syn-badge-ok";
  if (status === "planned") return "syn-badge syn-badge-warn";
  if (status === "failed") return "syn-badge syn-badge-danger";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForAutonomyTier(tier: string): string {
  if (tier === "TIER_1_UNLEASHED") return "syn-badge syn-badge-danger";
  if (tier === "TIER_2_WORKSPACE_JAIL") return "syn-badge syn-badge-ok";
  return "syn-badge syn-badge-warn";
}

export function badgeClassForVisibility(vis: string): string {
  return vis === "public" ? "syn-badge syn-badge-warn" : "syn-badge syn-badge-ok";
}

export function truncateStage6Digest(raw?: string): string {
  if (!raw) return "—";
  const clean = raw.startsWith("sha256:") ? raw.slice(7) : raw;
  return clean.length > 16 ? `${clean.slice(0, 8)}…${clean.slice(-4)}` : clean;
}

export function buildBlueprintDeployPayload(form: Stage6BlueprintFormState): Stage6ValidationResult<BlueprintDeployBody> {
  if (!isValidStage6Slug(form.blueprintId)) return { ok: false, errorKey: "stage6.val_slug" };
  const payload: BlueprintDeployBody = {};
  if (form.projectId.trim()) {
    if (!isValidStage6Slug(form.projectId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
    payload.project_id = form.projectId.trim();
  }
  if (form.nodeId.trim()) {
    if (!isValidStage6Slug(form.nodeId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
    payload.node_id = form.nodeId.trim();
  }
  if (form.port.trim()) {
    const port = parseStrictNonNegInt(form.port.trim());
    if (port === null || port < 1024 || port > 65535 || RESERVED_BLUEPRINT_PORTS.has(port)) {
      return { ok: false, errorKey: "stage6.val_port" };
    }
    payload.port = port;
  }
  if (form.bindAddress.trim()) payload.bind_address = form.bindAddress.trim();
  if (form.corsPolicy.trim()) payload.cors_policy = form.corsPolicy.trim();
  if (form.approvalId.trim()) {
    if (hasControlChars(form.approvalId.trim())) return { ok: false, errorKey: "stage6.val_approval_required" };
    payload.approval_id = form.approvalId.trim();
  }
  return { ok: true, payload };
}

export function buildBlueprintUndeployPayload(projectId: string, nodeId: string, approvalId: string): Stage6ValidationResult<BlueprintUndeployBody> {
  const payload: BlueprintUndeployBody = {};
  if (projectId.trim()) {
    if (!isValidStage6Slug(projectId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
    payload.project_id = projectId.trim();
  }
  if (nodeId.trim()) {
    if (!isValidStage6Slug(nodeId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
    payload.node_id = nodeId.trim();
  }
  if (approvalId.trim()) {
    if (hasControlChars(approvalId.trim())) return { ok: false, errorKey: "stage6.val_approval_required" };
    payload.approval_id = approvalId.trim();
  }
  return { ok: true, payload };
}

export function buildPlaybookSavePayload(form: Stage6PlaybookFormState): Stage6ValidationResult<PlaybookSaveBody & { id: string }> {
  const id = form.id.trim();
  if (!isValidStage6Slug(id)) return { ok: false, errorKey: "stage6.val_slug" };
  if (id.toLowerCase() === "webhook") return { ok: false, errorKey: "stage6.val_reserved_id" };
  const name = form.name.trim();
  if (!name || hasControlChars(name) || [...name].length > 120) return { ok: false, errorKey: "stage6.val_name" };
  if (!validateCronExpr(form.cronExpr)) return { ok: false, errorKey: "stage6.val_cron" };
  const steps = parsePlaybookStepsInput(form.stepsText);
  if (!steps.ok) return steps;
  const payload: PlaybookSaveBody & { id: string } = { id, name, enabled: form.enabled, steps: steps.payload };
  if (form.projectId.trim()) {
    if (!isValidStage6Slug(form.projectId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
    payload.project_id = form.projectId.trim();
  }
  if (form.cronExpr.trim()) payload.cron_expr = form.cronExpr.trim();
  return { ok: true, payload };
}

export function buildUpdatePlanPayload(form: Stage6UpdatePlanFormState): Stage6ValidationResult<UpdatePlanBody> {
  const id = form.id.trim();
  if (!isValidStage6Slug(id)) return { ok: false, errorKey: "stage6.val_slug" };
  const version = form.targetVersion.trim();
  if (!version || hasControlChars(version) || version.length > 64) return { ok: false, errorKey: "stage6.val_version" };
  const url = form.artifactUrl.trim();
  if (!validateHttpsArtifactUrl(url)) return { ok: false, errorKey: "stage6.val_url" };
  const sha = form.artifactSha256.trim();
  if (!isValidSha256(sha)) return { ok: false, errorKey: "stage6.val_sha256" };
  const nodes = [...new Set(form.targetNodesText.split(/[,\s]+/).map((s) => s.trim()).filter(Boolean))];
  if (nodes.some((n) => !isValidStage6Slug(n))) return { ok: false, errorKey: "stage6.val_slug" };
  const canary = form.canaryNodeId.trim();
  if (canary && (!isValidStage6Slug(canary) || !nodes.includes(canary))) return { ok: false, errorKey: "stage6.val_canary_required" };
  if ((form.targetKind === "fleet" || nodes.length > 1) && !canary) return { ok: false, errorKey: "stage6.val_canary_required" };
  const payload: UpdatePlanBody = { id, target_kind: form.targetKind, target_version: version, artifact_url: url, artifact_sha256: sha };
  if (form.projectId.trim()) {
    if (!isValidStage6Slug(form.projectId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
    payload.project_id = form.projectId.trim();
  }
  if (nodes.length > 0) payload.target_nodes = nodes;
  if (canary) payload.canary_node_id = canary;
  if (form.signature.trim()) {
    if (!form.payloadText.trim()) return { ok: false, errorKey: "stage6.val_payload_required" };
    payload.signature = form.signature.trim();
    payload.payload = encodeUtf8ToBase64(form.payloadText);
  } else if (form.payloadText.trim()) {
    payload.payload = encodeUtf8ToBase64(form.payloadText);
  }
  return { ok: true, payload };
}

export function buildUpdateApplyPayload(planId: string, stage: Stage6UpdateStage, approvalId: string): Stage6ValidationResult<UpdateApplyBody> {
  if (!isValidStage6Slug(planId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
  const apr = approvalId.trim();
  if (!apr || hasControlChars(apr) || apr.length > 128) return { ok: false, errorKey: "stage6.val_approval_required" };
  return { ok: true, payload: { plan_id: planId.trim(), stage, approval_id: apr } };
}

export function buildCartridgeCreatePayload(id: string, content: string): Stage6ValidationResult<CartridgeCreateBody> {
  if (!isValidCartridgeId(id.trim())) return { ok: false, errorKey: "stage6.val_cartridge_id" };
  if (!content.trim()) return { ok: false, errorKey: "stage6.val_content" };
  return { ok: true, payload: { id: id.trim(), content } };
}

export function buildCartridgeTogglePayload(id: string, active: boolean): Stage6ValidationResult<{ action: "toggle"; id: string; active: boolean }> {
  if (!isValidCartridgeId(id.trim())) return { ok: false, errorKey: "stage6.val_cartridge_id" };
  return { ok: true, payload: { action: "toggle", id: id.trim(), active } };
}

export function buildLexiconUpdatePayload(
  name: string,
  mode: Stage6LexiconMode,
  content: string,
  startMarker: string,
  endMarker: string
): Stage6ValidationResult<LexiconUpdateBody> {
  if (!ALLOWED_LEXICON_SET.has(name)) return { ok: false, errorKey: "stage6.val_lexicon_doc" };
  if (mode !== "append" && !content.trim()) return { ok: false, errorKey: "stage6.val_content" };
  const payload: LexiconUpdateBody = { name, mode, content };
  if (mode === "replace_section") {
    if (startMarker.trim()) payload.start_marker = startMarker.trim();
    if (endMarker.trim()) payload.end_marker = endMarker.trim();
  }
  return { ok: true, payload };
}

export function buildProjectNodeAssignPayload(
  nodeId: string,
  tier: Stage6AutonomyTier,
  approvalId: string
): Stage6ValidationResult<ProjectNodeAssignBody> {
  if (!isValidStage6Slug(nodeId.trim())) return { ok: false, errorKey: "stage6.val_slug" };
  const payload: ProjectNodeAssignBody = { node_id: nodeId.trim(), autonomy_tier: tier };
  if (approvalId.trim()) {
    if (hasControlChars(approvalId.trim())) return { ok: false, errorKey: "stage6.val_approval_required" };
    payload.approval_id = approvalId.trim();
  }
  return { ok: true, payload };
}

export function buildProjectVisibilityPayload(visibility: Stage6Visibility): Stage6ValidationResult<{ visibility: Stage6Visibility }> {
  return { ok: true, payload: { visibility } };
}
