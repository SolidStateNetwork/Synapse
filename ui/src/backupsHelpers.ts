// Pure validation, payload-building, badge, and formatting helpers for the embedded Backups tab (ADR-018, ADR-031).
import type {
  BackupPolicyCreateRequest,
  BackupPolicyKind,
  BackupPolicyPatchRequest,
  BackupPolicyView,
  BackupRestoreDrillRecord,
  BackupVerifyResultRecord,
} from "./backupsApi.ts";
import type { TranslationKey } from "./i18n/en.ts";
import type { SupportedLocale } from "./i18n/runtime.ts";

export const BACKUP_POLICY_ID_PATTERN = "[a-z0-9][a-z0-9\\-]{1,47}";
export const BACKUP_PBS_SLUG_PATTERN = "[A-Za-z0-9][A-Za-z0-9._\\-]{0,63}";
export const BACKUP_POLICY_KINDS: readonly BackupPolicyKind[] = ["core_archive", "pbs_monitor"];

const POLICY_ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/;
const PBS_SLUG_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const INT_RE = /^\d+$/;
const CONTROL_RE = /[\u0000-\u001f\u007f]/;
const WS_RE = /[ \t\r\n]/;

const MIN_INTERVAL_S = 60;
const MAX_INTERVAL_S = 365 * 86400;
const MIN_DRILL_INTERVAL_S = 3600;
const MIN_RETAIN_COUNT = 1;
const MAX_RETAIN_COUNT = 10000;
const MIN_PBS_STALE_HOURS = 1;
const MAX_PBS_STALE_HOURS = 87600;
const MIN_PBS_TIMEOUT_MS = 1000;
const MAX_PBS_TIMEOUT_MS = 30000;
const MAX_POLICY_NAME_RUNES = 120;
const MAX_PBS_URL_LEN = 2048;
const MAX_PBS_AUTH_ID_LEN = 256;
const MAX_PBS_AUTH_SECRET_LEN = 512;
const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 500;

export interface BackupPolicyFormState {
  id: string;
  name: string;
  kind: BackupPolicyKind;
  enabled: boolean;
  intervalS: string;
  drillIntervalS: string;
  retainCount: string;
  includeLexicon: boolean;
  pbsDatastore: string;
  pbsNode: string;
  pbsStaleHours: string;
  pbsTimeoutMs: string;
  pbsBaseUrl: string;
  pbsAuthId: string;
  pbsAuthSecret: string;
  clearPbsCredentials: boolean;
}

export const EMPTY_BACKUP_POLICY_FORM: BackupPolicyFormState = {
  id: "",
  name: "",
  kind: "core_archive",
  enabled: true,
  intervalS: "86400",
  drillIntervalS: "86400",
  retainCount: "7",
  includeLexicon: true,
  pbsDatastore: "",
  pbsNode: "localhost",
  pbsStaleHours: "26",
  pbsTimeoutMs: "10000",
  pbsBaseUrl: "",
  pbsAuthId: "",
  pbsAuthSecret: "",
  clearPbsCredentials: false,
};

export type BackupBuildResult<T> =
  | ({ ok: true } & T)
  | { ok: false; errorKey: TranslationKey };

export function isValidBackupPolicyId(raw: string): boolean {
  return POLICY_ID_RE.test(raw.trim());
}

export function isValidPBSSlug(raw: string): boolean {
  return PBS_SLUG_RE.test(raw.trim());
}

export function isLoopbackPBSHostname(hostname: string): boolean {
  const lower = hostname.toLowerCase();
  return lower === "127.0.0.1" || lower === "[::1]" || lower === "::1" || lower === "localhost";
}

function isBlockedHostLiteral(hostname: string): boolean {
  const lower = hostname.toLowerCase().replace(/^\[|\]$/g, "");
  if (lower.includes("%")) return true;
  if (lower === "0.0.0.0" || lower === "::" || lower === "255.255.255.255") return true;
  if (lower.startsWith("169.254.") || lower.startsWith("::ffff:169.254.")) return true;
  return lower.startsWith("fe80:");
}

export function isValidPBSBaseUrl(raw: string): boolean {
  if (CONTROL_RE.test(raw)) {
    return false;
  }
  const trimmed = raw.trim();
  if (
    !trimmed ||
    trimmed.length > MAX_PBS_URL_LEN ||
    WS_RE.test(trimmed) ||
    trimmed.includes("?") ||
    trimmed.includes("#")
  ) {
    return false;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  if (parsed.username !== "" || parsed.password !== "" || !parsed.hostname) return false;
  if (parsed.protocol !== "https:") {
    if (parsed.protocol !== "http:" || !isLoopbackPBSHostname(parsed.hostname)) {
      return false;
    }
  }
  return !isBlockedHostLiteral(parsed.hostname);
}

export function isValidPBSAuthId(raw: string): boolean {
  return (
    raw.length > 0 &&
    raw.length <= MAX_PBS_AUTH_ID_LEN &&
    !CONTROL_RE.test(raw) &&
    !raw.includes(" ") &&
    !raw.includes("\t") &&
    !raw.includes(":")
  );
}

export function isValidPBSAuthSecret(raw: string): boolean {
  return (
    raw.length > 0 &&
    raw.length <= MAX_PBS_AUTH_SECRET_LEN &&
    !CONTROL_RE.test(raw) &&
    !raw.includes(" ") &&
    !raw.includes("\t")
  );
}

function parseIntInRange(raw: string, min: number, max: number): number | null {
  const trimmed = raw.trim();
  if (!INT_RE.test(trimmed)) return null;
  const value = Number.parseInt(trimmed, 10);
  if (!Number.isInteger(value) || value < min || value > max) return null;
  return value;
}

function normalizeCommonPolicyFields(form: BackupPolicyFormState): BackupBuildResult<{
  name: string;
  intervalS: number;
  retainCount: number;
  drillIntervalS: number;
  pbsDatastore: string;
  pbsNode: string;
  pbsStaleHours: number;
  pbsTimeoutMs: number;
}> {
  const name = form.name.trim();
  if (!name || [...name].length > MAX_POLICY_NAME_RUNES || CONTROL_RE.test(name)) {
    return { ok: false, errorKey: "backups.policy_err_name" };
  }
  const intervalS = parseIntInRange(form.intervalS, MIN_INTERVAL_S, MAX_INTERVAL_S);
  if (intervalS === null) return { ok: false, errorKey: "backups.policy_err_interval" };
  const retainCount = parseIntInRange(form.retainCount, MIN_RETAIN_COUNT, MAX_RETAIN_COUNT);
  if (retainCount === null) return { ok: false, errorKey: "backups.policy_err_retain" };

  if (form.kind === "core_archive") {
    const trimmedDrill = form.drillIntervalS.trim();
    const drillIntervalS = trimmedDrill === "" || trimmedDrill === "0"
      ? 0
      : parseIntInRange(trimmedDrill, MIN_DRILL_INTERVAL_S, MAX_INTERVAL_S);
    if (drillIntervalS === null) return { ok: false, errorKey: "backups.policy_err_drill_interval" };
    return {
      ok: true,
      name,
      intervalS,
      retainCount,
      drillIntervalS,
      pbsDatastore: "",
      pbsNode: "localhost",
      pbsStaleHours: 26,
      pbsTimeoutMs: 10000,
    };
  }

  const pbsDatastore = form.pbsDatastore.trim();
  if (!isValidPBSSlug(pbsDatastore)) return { ok: false, errorKey: "backups.policy_err_pbs_datastore" };
  const pbsNode = form.pbsNode.trim() || "localhost";
  if (!isValidPBSSlug(pbsNode)) return { ok: false, errorKey: "backups.policy_err_pbs_node" };
  const pbsStaleHours = parseIntInRange(form.pbsStaleHours, MIN_PBS_STALE_HOURS, MAX_PBS_STALE_HOURS);
  if (pbsStaleHours === null) return { ok: false, errorKey: "backups.policy_err_pbs_stale" };
  const pbsTimeoutMs = parseIntInRange(form.pbsTimeoutMs, MIN_PBS_TIMEOUT_MS, MAX_PBS_TIMEOUT_MS);
  if (pbsTimeoutMs === null) return { ok: false, errorKey: "backups.policy_err_pbs_timeout" };
  return {
    ok: true,
    name,
    intervalS,
    retainCount,
    drillIntervalS: 0,
    pbsDatastore,
    pbsNode,
    pbsStaleHours,
    pbsTimeoutMs,
  };
}

function stripTrailingSlash(rawUrl: string): string {
  return rawUrl.trim().replace(/\/+$/, "");
}

/** Restores editable form state from a secret-free policy view (write-only PBS credentials always stay blank). */
export function policyToForm(policy: BackupPolicyView): BackupPolicyFormState {
  return {
    id: policy.id,
    name: policy.name,
    kind: policy.kind,
    enabled: policy.enabled,
    intervalS: String(policy.interval_s),
    drillIntervalS: String(policy.drill_interval_s),
    retainCount: String(policy.retain_count),
    includeLexicon: policy.include_lexicon,
    pbsDatastore: policy.pbs_datastore ?? "",
    pbsNode: policy.pbs_node ?? "localhost",
    pbsStaleHours: String(policy.pbs_stale_hours ?? 26),
    pbsTimeoutMs: String(policy.pbs_timeout_ms ?? 10000),
    pbsBaseUrl: "",
    pbsAuthId: "",
    pbsAuthSecret: "",
    clearPbsCredentials: false,
  };
}

/** Validates and builds POST /api/v2/backups/policies request payload. */
export function buildBackupPolicyCreatePayload(
  form: BackupPolicyFormState
): BackupBuildResult<{ payload: BackupPolicyCreateRequest }> {
  const id = form.id.trim();
  if (!isValidBackupPolicyId(id)) return { ok: false, errorKey: "backups.policy_err_id" };
  const common = normalizeCommonPolicyFields(form);
  if (!common.ok) return common;

  if (form.kind === "core_archive") {
    return {
      ok: true,
      payload: {
        id,
        name: common.name,
        kind: "core_archive",
        enabled: form.enabled,
        interval_s: common.intervalS,
        drill_interval_s: common.drillIntervalS,
        retain_count: common.retainCount,
        include_lexicon: form.includeLexicon,
      },
    };
  }

  const payload: BackupPolicyCreateRequest = {
    id,
    name: common.name,
    kind: "pbs_monitor",
    enabled: form.enabled,
    interval_s: common.intervalS,
    retain_count: common.retainCount,
    pbs_datastore: common.pbsDatastore,
    pbs_node: common.pbsNode,
    pbs_stale_hours: common.pbsStaleHours,
    pbs_timeout_ms: common.pbsTimeoutMs,
  };
  const baseUrl = form.pbsBaseUrl.trim();
  const authId = form.pbsAuthId.trim();
  const authSecret = form.pbsAuthSecret;
  if (baseUrl !== "" || authId !== "" || authSecret !== "") {
    if (!baseUrl || !authId || !authSecret) {
      return { ok: false, errorKey: "backups.policy_err_pbs_creds_incomplete" };
    }
    if (!isValidPBSBaseUrl(baseUrl)) return { ok: false, errorKey: "backups.policy_err_pbs_url" };
    if (!isValidPBSAuthId(authId)) return { ok: false, errorKey: "backups.policy_err_pbs_auth_id" };
    if (!isValidPBSAuthSecret(authSecret)) return { ok: false, errorKey: "backups.policy_err_pbs_auth_secret" };
    payload.pbs_base_url = stripTrailingSlash(baseUrl);
    payload.pbs_auth_id = authId;
    payload.pbs_auth_secret = authSecret;
  }
  return { ok: true, payload };
}

/**
 * Validates and builds PATCH /api/v2/backups/policies/<id> payload.
 * Never sends id or kind; omits blank write-only PBS fields so Vault keeps stored credentials intact.
 */
export function buildBackupPolicyPatchPayload(
  form: BackupPolicyFormState,
  existing: Pick<BackupPolicyView, "kind" | "pbs_configured">
): BackupBuildResult<{ payload: BackupPolicyPatchRequest }> {
  const common = normalizeCommonPolicyFields({ ...form, kind: existing.kind });
  if (!common.ok) return common;

  if (existing.kind === "core_archive") {
    return {
      ok: true,
      payload: {
        name: common.name,
        enabled: form.enabled,
        interval_s: common.intervalS,
        drill_interval_s: common.drillIntervalS,
        retain_count: common.retainCount,
        include_lexicon: form.includeLexicon,
      },
    };
  }

  const payload: BackupPolicyPatchRequest = {
    name: common.name,
    enabled: form.enabled,
    interval_s: common.intervalS,
    retain_count: common.retainCount,
    pbs_datastore: common.pbsDatastore,
    pbs_node: common.pbsNode,
    pbs_stale_hours: common.pbsStaleHours,
    pbs_timeout_ms: common.pbsTimeoutMs,
  };
  if (form.clearPbsCredentials) {
    payload.clear_pbs_credentials = true;
    return { ok: true, payload };
  }

  const baseUrl = form.pbsBaseUrl.trim();
  const authId = form.pbsAuthId.trim();
  const authSecret = form.pbsAuthSecret;
  const hasAny = baseUrl !== "" || authId !== "" || authSecret !== "";
  if (hasAny && !existing.pbs_configured && (!baseUrl || !authId || !authSecret)) {
    return { ok: false, errorKey: "backups.policy_err_pbs_creds_incomplete" };
  }
  if (baseUrl !== "") {
    if (!isValidPBSBaseUrl(baseUrl)) return { ok: false, errorKey: "backups.policy_err_pbs_url" };
    payload.pbs_base_url = stripTrailingSlash(baseUrl);
  }
  if (authId !== "") {
    if (!isValidPBSAuthId(authId)) return { ok: false, errorKey: "backups.policy_err_pbs_auth_id" };
    payload.pbs_auth_id = authId;
  }
  if (authSecret !== "") {
    if (!isValidPBSAuthSecret(authSecret)) return { ok: false, errorKey: "backups.policy_err_pbs_auth_secret" };
    payload.pbs_auth_secret = authSecret;
  }
  return { ok: true, payload };
}

export function formatBackupInterval(seconds: number, locale: SupportedLocale): string {
  const fmt = new Intl.NumberFormat(locale === "de" ? "de-DE" : "en-US");
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return `${fmt.format(0)} s`;
  }
  const safe = Math.floor(seconds);
  if (safe % 86400 === 0) {
    return `${fmt.format(safe / 86400)} ${locale === "de" ? "T." : "d"}`;
  }
  if (safe % 3600 === 0) {
    return `${fmt.format(safe / 3600)} ${locale === "de" ? "Std." : "h"}`;
  }
  if (safe % 60 === 0) {
    return `${fmt.format(safe / 60)} min`;
  }
  return `${fmt.format(safe)} s`;
}

export function truncateDigest(sha256: string | undefined | null, len = 12): string {
  const trimmed = (sha256 ?? "").trim();
  if (!trimmed) return "—";
  const safeLen = Number.isFinite(len) && len >= 4 ? Math.floor(len) : 12;
  if (trimmed.length <= safeLen) return trimmed;
  return `${trimmed.slice(0, safeLen)}…`;
}

export function badgeClassForRunStatus(status: string | undefined): string {
  switch (status) {
    case "succeeded":
      return "syn-badge syn-badge-ok";
    case "running":
      return "syn-badge syn-badge-warn";
    case "failed":
      return "syn-badge syn-badge-err";
    default:
      return "syn-badge syn-badge-muted";
  }
}

export function badgeClassForPBHealth(
  res: Pick<BackupVerifyResultRecord, "healthy" | "stale" | "error_class" | "failed_verify_count" | "unverified_count">
): string {
  if (res.error_class || res.failed_verify_count > 0) return "syn-badge syn-badge-err";
  if (res.healthy && !res.stale && res.unverified_count === 0) return "syn-badge syn-badge-ok";
  if (res.stale || res.unverified_count > 0) return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-err";
}

export function badgeClassForDrillResult(
  drill: Pick<BackupRestoreDrillRecord, "verified" | "sqlite_header_ok" | "error_class">
): string {
  if (drill.verified && drill.sqlite_header_ok && !drill.error_class) return "syn-badge syn-badge-ok";
  return "syn-badge syn-badge-err";
}

export function backupsListQuery(params: { policyId?: string; runId?: string; limit?: number } = {}): string {
  const parts: string[] = [];
  const policyId = params.policyId?.trim() ?? "";
  const runId = params.runId?.trim() ?? "";
  if (policyId) parts.push(`policy_id=${encodeURIComponent(policyId)}`);
  if (runId) parts.push(`run_id=${encodeURIComponent(runId)}`);
  if (params.limit !== undefined) {
    const raw = Number.isFinite(params.limit) ? Math.floor(params.limit) : DEFAULT_LIMIT;
    const clamped = Math.min(MAX_LIMIT, Math.max(1, raw));
    parts.push(`limit=${clamped}`);
  }
  return parts.length > 0 ? `?${parts.join("&")}` : "";
}

export function backupPolicyKindKey(kind: BackupPolicyKind): TranslationKey {
  return kind === "pbs_monitor" ? "backups.kind_pbs_monitor" : "backups.kind_core_archive";
}

export function backupRunStatusKey(status: string | undefined): TranslationKey {
  switch (status) {
    case "succeeded":
      return "backups.run_status_succeeded";
    case "running":
      return "backups.run_status_running";
    case "failed":
      return "backups.run_status_failed";
    default:
      return "backups.run_status_unknown";
  }
}

export function pbsHealthLabelKey(
  res: Pick<BackupVerifyResultRecord, "healthy" | "stale" | "error_class" | "failed_verify_count" | "unverified_count">
): TranslationKey {
  if (res.error_class || res.failed_verify_count > 0) return "backups.pbs_state_unhealthy";
  if (res.healthy && !res.stale && res.unverified_count === 0) return "backups.pbs_state_healthy";
  if (res.stale) return "backups.pbs_state_stale";
  if (res.unverified_count > 0) return "backups.pbs_state_unverified";
  return "backups.pbs_state_unhealthy";
}
