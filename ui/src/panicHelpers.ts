// Pure validation, payload-building, badge, and formatting helpers for the embedded Panic tab (ADR-018, ADR-032).
import type {
  DefconLevel,
  PanicBundleExportRequest,
  PanicDrillRunRequest,
  PanicTOTPActivateRequest,
  PanicTOTPEnrollRequest,
  PanicTransitionRequest,
} from "./panicApi.ts";
import type { TranslationKey } from "./i18n/en.ts";

export const PANIC_NODE_SLUG_PATTERN = "[a-z0-9][a-z0-9\\-]{1,63}";
export const PANIC_TOTP_CODE_PATTERN = "[0-9]{6}";
export const DEFCON_LEVELS: readonly DefconLevel[] = [
  "DEFCON_5",
  "DEFCON_4",
  "DEFCON_3",
  "DEFCON_2",
  "DEFCON_1",
];

const NODE_SLUG_RE = /^[a-z0-9][a-z0-9-]{1,63}$/;
const TOTP_CODE_RE = /^\d{6}$/;
const INT_RE = /^\d+$/;
const CONTROL_RE = /[\u0000-\u001f\u007f]/;

const DEFAULT_NODE_ID = "global";
const DEFAULT_SSH_PORT = 22;
const DEFAULT_WIREGUARD_PORT = 51820;
const DEFAULT_CORE_TUNNEL_PORT = 8443;
const MIN_PORT = 1;
const MAX_PORT = 65535;
const MAX_REASON_RUNES = 280;
const DEFAULT_TTL_HOURS = 168;
const MIN_TTL_HOURS = 1;
const MAX_TTL_HOURS = 90 * 24;
const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 500;

export interface PanicTransitionFormState {
  nodeId: string;
  projectId: string;
  targetLevel: DefconLevel;
  reason: string;
  totpCode: string;
  sshPort: string;
  wireguardPort: string;
  coreTunnelPort: string;
  candidateAppPorts: string;
  extraShieldPorts: string;
}

export const EMPTY_PANIC_TRANSITION_FORM: PanicTransitionFormState = {
  nodeId: DEFAULT_NODE_ID,
  projectId: "",
  targetLevel: "DEFCON_3",
  reason: "",
  totpCode: "",
  sshPort: String(DEFAULT_SSH_PORT),
  wireguardPort: String(DEFAULT_WIREGUARD_PORT),
  coreTunnelPort: String(DEFAULT_CORE_TUNNEL_PORT),
  candidateAppPorts: "",
  extraShieldPorts: "",
};

export type PanicBuildResult<T> =
  | ({ ok: true } & T)
  | { ok: false; errorKey: TranslationKey };

export function normalizePanicNodeId(raw: string): string | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (trimmed === "") return DEFAULT_NODE_ID;
  if (!NODE_SLUG_RE.test(trimmed) || trimmed.includes("..")) return null;
  return trimmed;
}

export function isValidPanicNodeId(raw: string): boolean {
  return normalizePanicNodeId(raw) !== null;
}

export function normalizeTOTPCode(raw: string): string | null {
  if (CONTROL_RE.test(raw)) return null;
  const compact = raw.replaceAll(" ", "").trim();
  return TOTP_CODE_RE.test(compact) ? compact : null;
}

export function isValidTOTPCode(raw: string): boolean {
  return normalizeTOTPCode(raw) !== null;
}

export function validatePanicReason(raw: string): string | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (trimmed === "" || [...trimmed].length > MAX_REASON_RUNES) return null;
  return trimmed;
}

export function parseSinglePort(raw: string, defaultPort: number): number | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (trimmed === "") return defaultPort;
  if (!INT_RE.test(trimmed)) return null;
  const port = Number.parseInt(trimmed, 10);
  return port >= MIN_PORT && port <= MAX_PORT ? port : null;
}

export function parsePortList(raw: string): number[] | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (trimmed === "") return [];
  const tokens = trimmed.split(/[\s,]+/).filter(Boolean);
  const unique = new Set<number>();
  for (const tok of tokens) {
    if (!INT_RE.test(tok)) return null;
    const port = Number.parseInt(tok, 10);
    if (port < MIN_PORT || port > MAX_PORT) return null;
    unique.add(port);
  }
  return [...unique].sort((a, b) => a - b);
}

export function validateBundleTTLHours(raw: string): number | null {
  if (CONTROL_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (trimmed === "") return DEFAULT_TTL_HOURS;
  if (!INT_RE.test(trimmed)) return null;
  const hours = Number.parseInt(trimmed, 10);
  return hours >= MIN_TTL_HOURS && hours <= MAX_TTL_HOURS ? hours : null;
}

/** Builds POST /api/v2/panic/totp/enroll payload (never emits actor or source). */
export function buildPanicTOTPEnrollPayload(input: {
  nodeId: string;
  currentCode: string;
  totpConfigured: boolean;
}): PanicBuildResult<{ payload: PanicTOTPEnrollRequest }> {
  const nodeId = normalizePanicNodeId(input.nodeId);
  if (!nodeId) return { ok: false, errorKey: "panic.val_node_id" };
  const rawCurrent = input.currentCode.trim();
  if (input.totpConfigured && rawCurrent === "") {
    return { ok: false, errorKey: "panic.val_current_totp_required" };
  }
  const payload: PanicTOTPEnrollRequest = { node_id: nodeId };
  if (rawCurrent !== "") {
    const code = normalizeTOTPCode(input.currentCode);
    if (!code) return { ok: false, errorKey: "panic.val_totp_code" };
    payload.current_code = code;
  }
  return { ok: true, payload };
}

/** Builds POST /api/v2/panic/totp/activate payload (never emits actor or source). */
export function buildPanicTOTPActivatePayload(input: {
  nodeId: string;
  code: string;
}): PanicBuildResult<{ payload: PanicTOTPActivateRequest }> {
  const nodeId = normalizePanicNodeId(input.nodeId);
  if (!nodeId) return { ok: false, errorKey: "panic.val_node_id" };
  const code = normalizeTOTPCode(input.code);
  if (!code) return { ok: false, errorKey: "panic.val_totp_code" };
  return { ok: true, payload: { node_id: nodeId, code } };
}

/**
 * Builds POST /api/v2/panic/transition payload (never emits actor or source).
 * Enforces the client-side protected break-glass port guard (SSH, WireGuard, Core tunnel).
 */
export function buildPanicTransitionPayload(
  form: PanicTransitionFormState
): PanicBuildResult<{ payload: PanicTransitionRequest }> {
  const nodeId = normalizePanicNodeId(form.nodeId);
  if (!nodeId) return { ok: false, errorKey: "panic.val_node_id" };
  const rawProject = form.projectId.trim();
  let projectId: string | undefined;
  if (rawProject !== "") {
    const normalized = normalizePanicNodeId(rawProject);
    if (!normalized) return { ok: false, errorKey: "panic.val_project_id" };
    projectId = normalized;
  }
  if (!DEFCON_LEVELS.includes(form.targetLevel)) {
    return { ok: false, errorKey: "panic.val_target_level" };
  }
  const reason = validatePanicReason(form.reason);
  if (!reason) return { ok: false, errorKey: "panic.val_reason" };
  const totpCode = normalizeTOTPCode(form.totpCode);
  if (!totpCode) return { ok: false, errorKey: "panic.val_totp_code" };

  const sshPort = parseSinglePort(form.sshPort, DEFAULT_SSH_PORT);
  if (sshPort === null) return { ok: false, errorKey: "panic.val_port" };
  const wireguardPort = parseSinglePort(form.wireguardPort, DEFAULT_WIREGUARD_PORT);
  if (wireguardPort === null) return { ok: false, errorKey: "panic.val_port" };
  const coreTunnelPort = parseSinglePort(form.coreTunnelPort, DEFAULT_CORE_TUNNEL_PORT);
  if (coreTunnelPort === null) return { ok: false, errorKey: "panic.val_port" };

  const candidatePorts = parsePortList(form.candidateAppPorts);
  if (candidatePorts === null) return { ok: false, errorKey: "panic.val_port_list" };
  const extraShieldPorts = parsePortList(form.extraShieldPorts);
  if (extraShieldPorts === null) return { ok: false, errorKey: "panic.val_port_list" };

  const protectedSet = new Set([sshPort, wireguardPort, coreTunnelPort]);
  if (extraShieldPorts.some((p) => protectedSet.has(p))) {
    return { ok: false, errorKey: "panic.err_protected_port" };
  }
  const filteredCandidates = candidatePorts.filter((p) => !protectedSet.has(p));

  const payload: PanicTransitionRequest = {
    node_id: nodeId,
    target_level: form.targetLevel,
    reason,
    totp_code: totpCode,
    ssh_port: sshPort,
    wireguard_port: wireguardPort,
    core_tunnel_port: coreTunnelPort,
  };
  if (projectId) payload.project_id = projectId;
  if (filteredCandidates.length > 0) payload.candidate_app_ports = filteredCandidates;
  if (extraShieldPorts.length > 0) payload.extra_shield_ports = extraShieldPorts;
  return { ok: true, payload };
}

/** Builds POST /api/v2/panic/bundle/export payload (never emits actor or source). */
export function buildPanicBundleExportPayload(input: {
  nodeId: string;
  ttlHours: string;
}): PanicBuildResult<{ payload: PanicBundleExportRequest }> {
  const nodeId = normalizePanicNodeId(input.nodeId);
  if (!nodeId) return { ok: false, errorKey: "panic.val_node_id" };
  const ttlHours = validateBundleTTLHours(input.ttlHours);
  if (ttlHours === null) return { ok: false, errorKey: "panic.val_ttl_hours" };
  return { ok: true, payload: { node_id: nodeId, ttl_hours: ttlHours } };
}

/** Builds POST /api/v2/panic/drills payload (never emits actor or source). */
export function buildPanicDrillPayload(input: {
  nodeId: string;
}): PanicBuildResult<{ payload: PanicDrillRunRequest }> {
  const nodeId = normalizePanicNodeId(input.nodeId);
  if (!nodeId) return { ok: false, errorKey: "panic.val_node_id" };
  return { ok: true, payload: { node_id: nodeId } };
}

export function badgeClassForDefconLevel(level: string | undefined): string {
  switch (level) {
    case "DEFCON_5":
    case "DEFCON_4":
      return "syn-badge syn-badge-ok";
    case "DEFCON_3":
      return "syn-badge syn-badge-warn";
    case "DEFCON_2":
    case "DEFCON_1":
      return "syn-badge syn-badge-err";
    default:
      return "syn-badge syn-badge-muted";
  }
}

export function badgeClassForChainIntegrity(valid: boolean): string {
  return valid ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-err";
}

export function badgeClassForPanicDrill(verified: boolean): string {
  return verified ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-err";
}

export function badgeClassForTOTPVerified(verified: boolean): string {
  return verified ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-err";
}

export function defconLevelLabelKey(level: DefconLevel): TranslationKey {
  switch (level) {
    case "DEFCON_5":
      return "panic.level_defcon_5";
    case "DEFCON_4":
      return "panic.level_defcon_4";
    case "DEFCON_3":
      return "panic.level_defcon_3";
    case "DEFCON_2":
      return "panic.level_defcon_2";
    case "DEFCON_1":
      return "panic.level_defcon_1";
  }
}

export function panicActionLabelKey(action: string): TranslationKey {
  switch (action) {
    case "totp_activated":
      return "panic.action_totp_activated";
    case "level_changed":
      return "panic.action_level_changed";
    case "lockdown_triggered":
      return "panic.action_lockdown_triggered";
    case "lockdown_released":
      return "panic.action_lockdown_released";
    case "bundle_sealed":
      return "panic.action_bundle_sealed";
    case "drill_completed":
      return "panic.action_drill_completed";
    case "transition_rejected":
      return "panic.action_transition_rejected";
    default:
      return "panic.action_unknown";
  }
}

export function panicPurposeLabelKey(purpose: string): TranslationKey {
  switch (purpose) {
    case "activate_totp":
      return "panic.purpose_activate_totp";
    case "transition":
      return "panic.purpose_transition";
    case "rotate_totp":
      return "panic.purpose_rotate_totp";
    default:
      return "panic.purpose_unknown";
  }
}

export function truncateHash(hex: string | undefined | null, chars = 12): string {
  const trimmed = (hex ?? "").trim();
  if (!trimmed) return "—";
  const safeLen = Number.isFinite(chars) && chars >= 4 ? Math.floor(chars) : 12;
  if (trimmed.length <= safeLen) return trimmed;
  return `${trimmed.slice(0, safeLen)}…`;
}

export function formatPortList(ports: readonly number[] | undefined | null): string {
  if (!ports || ports.length === 0) return "—";
  return ports.join(", ");
}

export function panicStatusQuery(nodeId?: string): string {
  const clean = nodeId?.trim() ?? "";
  return clean ? `?node_id=${encodeURIComponent(clean)}` : "";
}

export function panicListQuery(params: { nodeId?: string; limit?: number } = {}): string {
  const parts: string[] = [];
  const nodeId = params.nodeId?.trim() ?? "";
  if (nodeId) parts.push(`node_id=${encodeURIComponent(nodeId)}`);
  if (params.limit !== undefined) {
    const raw = Number.isFinite(params.limit) ? Math.floor(params.limit) : DEFAULT_LIMIT;
    const clamped = Math.min(MAX_LIMIT, Math.max(1, raw));
    parts.push(`limit=${clamped}`);
  }
  return parts.length > 0 ? `?${parts.join("&")}` : "";
}
