// Pure validators, parsers, badge mappers, and download helpers for Readiness & Core Updates (0 any).
import type { TranslationKey } from "./i18n/en.ts";
import type {
  CoreUpdateChannel,
  GateCriterionResult,
  GateTrackReport,
  ReadinessDownloadResult,
} from "./readinessApi.ts";

export const CORE_UPDATE_CHANNELS: readonly CoreUpdateChannel[] = ["stable", "beta", "canary"];
export const READINESS_MIN_TIMEOUT_MS = 100;
export const READINESS_MAX_TIMEOUT_MS = 25000;
export const READINESS_MIN_DAY_TARGET = 1;
export const READINESS_MAX_DAY_TARGET = 3650;
export const READINESS_MAX_REASON_BYTES = 512;

export const CORE_UPDATE_REASON_CLASSES = [
  "pending_confirmation",
  "no_rollback_slot",
  "no_staged_update",
  "lock_busy",
  "state_missing",
  "keys_not_configured",
  "invalid_config",
  "invalid_manifest",
  "no_eligible_release",
  "min_version_not_met",
  "downgrade_blocked",
  "signature_invalid",
  "checksum_mismatch",
  "insecure_transport",
  "redirect_blocked",
  "download_too_large",
  "candidate_validation_failed",
  "health_check_failed",
  "rollback_failed",
  "upstream_http_error",
  "path_violation",
  "corrupt_state",
  "invalid_reason",
  "manual_rollback",
  "internal_error",
] as const;

export type CoreUpdateReasonClass = (typeof CORE_UPDATE_REASON_CLASSES)[number];

const HEX_PREFIX_RE = /^[0-9a-f]{12,}$/;
const CHECKPOINT_ID_RE = /^chk-core-[A-Za-z0-9._-]+$/;
const CONTROL_CHAR_RE = /[\x00-\x1f\x7f-\x9f]/;
const INT_RE = /^\d+$/;

const REASON_CLASS_KEY_MAP: Readonly<Record<string, TranslationKey>> = {
  pending_confirmation: "readiness.err_pending_confirmation",
  no_rollback_slot: "readiness.err_no_rollback_slot",
  no_staged_update: "readiness.err_no_staged_update",
  lock_busy: "readiness.err_lock_busy",
  state_missing: "readiness.err_state_missing",
  keys_not_configured: "readiness.err_keys_not_configured",
  invalid_config: "readiness.err_invalid_config",
  invalid_manifest: "readiness.err_invalid_manifest",
  no_eligible_release: "readiness.err_no_eligible_release",
  min_version_not_met: "readiness.err_min_version_not_met",
  downgrade_blocked: "readiness.err_downgrade_blocked",
  signature_invalid: "readiness.err_signature_invalid",
  checksum_mismatch: "readiness.err_checksum_mismatch",
  insecure_transport: "readiness.err_insecure_transport",
  redirect_blocked: "readiness.err_redirect_blocked",
  download_too_large: "readiness.err_download_too_large",
  candidate_validation_failed: "readiness.err_candidate_validation_failed",
  health_check_failed: "readiness.err_health_check_failed",
  rollback_failed: "readiness.err_rollback_failed",
  upstream_http_error: "readiness.err_upstream_http_error",
  path_violation: "readiness.err_path_violation",
  corrupt_state: "readiness.err_corrupt_state",
  invalid_reason: "readiness.err_invalid_reason",
  manual_rollback: "readiness.err_manual_rollback",
  internal_error: "readiness.err_internal_error",
};

export function truncateDigest12(hex: string | null | undefined): string {
  const clean = (hex ?? "").trim().toLowerCase();
  if (!HEX_PREFIX_RE.test(clean)) return "—";
  return clean.slice(0, 12);
}

export function safeCheckpointId(id: string | null | undefined): string {
  const clean = (id ?? "").trim();
  if (!clean || clean.includes("..") || clean.includes("/") || clean.includes("\\")) return "—";
  return CHECKPOINT_ID_RE.test(clean) ? clean : "—";
}

function isLoopbackHost(hostname: string): boolean {
  const lower = hostname.toLowerCase();
  return lower === "127.0.0.1" || lower === "localhost" || lower === "::1" || lower === "[::1]";
}

function isIpv4MappedIpv6(hostname: string): boolean {
  const lower = hostname.toLowerCase();
  return lower.includes("::ffff:") || /^\[?(?:0{1,4}:){5}ffff:/i.test(lower);
}

function parseSafeHttpUrl(raw: string): URL | null {
  if (!raw || CONTROL_CHAR_RE.test(raw)) return null;
  const trimmed = raw.trim();
  if (!trimmed || trimmed.includes("#") || CONTROL_CHAR_RE.test(trimmed)) return null;
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }
  if (parsed.username !== "" || parsed.password !== "" || parsed.hash !== "") return null;
  const host = parsed.hostname;
  if (!host || host.includes("%") || host.toLowerCase() === "localhost." || isIpv4MappedIpv6(host)) return null;
  return parsed;
}

export function validateManifestOrHealthzUrl(raw: string, allowLoopbackHttp: boolean): boolean {
  const parsed = parseSafeHttpUrl(raw);
  if (!parsed) return false;
  if (parsed.protocol === "https:") return true;
  if (parsed.protocol === "http:" && allowLoopbackHttp && isLoopbackHost(parsed.hostname)) return true;
  return false;
}

export function validateHealthzUrl(raw: string, allowLoopbackHttp: boolean): boolean {
  const parsed = parseSafeHttpUrl(raw);
  if (!parsed || !isLoopbackHost(parsed.hostname)) return false;
  if (parsed.protocol === "https:") return true;
  if (parsed.protocol === "http:" && allowLoopbackHttp) return true;
  return false;
}

export function validateChannel(ch: string): ch is CoreUpdateChannel {
  return ch === "stable" || ch === "beta" || ch === "canary";
}

export function validateRollbackReason(raw: string): boolean {
  if (CONTROL_CHAR_RE.test(raw)) return false;
  if (raw.includes("://") || raw.includes("//")) return false;
  return new TextEncoder().encode(raw).length <= READINESS_MAX_REASON_BYTES;
}

export function validateTimeoutMs(raw: string): boolean {
  const clean = raw.trim();
  if (!clean) return true;
  if (!INT_RE.test(clean)) return false;
  const n = Number(clean);
  return Number.isInteger(n) && n >= READINESS_MIN_TIMEOUT_MS && n <= READINESS_MAX_TIMEOUT_MS;
}

export function validateDayTarget(raw: string): boolean {
  const clean = raw.trim();
  if (!clean) return true;
  if (!INT_RE.test(clean)) return false;
  const n = Number(clean);
  return Number.isInteger(n) && n >= READINESS_MIN_DAY_TARGET && n <= READINESS_MAX_DAY_TARGET;
}

export function parseOptionalInt(raw: string): number | undefined {
  const clean = raw.trim();
  if (!clean || !INT_RE.test(clean)) return undefined;
  return Number(clean);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function asCriterion(value: unknown): GateCriterionResult | null {
  if (!isRecord(value)) return null;
  if (typeof value.name !== "string" || typeof value.status !== "string") return null;
  return {
    name: value.name,
    status: value.status,
    summary: typeof value.summary === "string" ? value.summary : "",
    advisory_estimate_e16: typeof value.advisory_estimate_e16 === "boolean" ? value.advisory_estimate_e16 : undefined,
    owner_signoff_required: typeof value.owner_signoff_required === "boolean" ? value.owner_signoff_required : undefined,
    observed_days: typeof value.observed_days === "number" && Number.isFinite(value.observed_days) ? value.observed_days : undefined,
    target_days: typeof value.target_days === "number" && Number.isFinite(value.target_days) ? value.target_days : undefined,
  };
}

export function parseTracksJson(raw: string | null | undefined): GateTrackReport[] {
  if (!raw) return [];
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return [];
  }
  if (!Array.isArray(parsed)) return [];
  const out: GateTrackReport[] = [];
  for (const item of parsed) {
    if (!isRecord(item)) continue;
    if (typeof item.id !== "string" || typeof item.phase !== "string" || typeof item.verdict !== "string") continue;
    const criteria: GateCriterionResult[] = [];
    if (Array.isArray(item.criteria)) {
      for (const c of item.criteria) {
        const parsedCrit = asCriterion(c);
        if (parsedCrit) criteria.push(parsedCrit);
      }
    }
    const reasonCodes = Array.isArray(item.reason_codes)
      ? item.reason_codes.filter((rc): rc is string => typeof rc === "string")
      : [];
    const notes = Array.isArray(item.notes) ? item.notes.filter((n): n is string => typeof n === "string") : [];
    const tableCounts: Record<string, number> = {};
    if (isRecord(item.table_counts)) {
      for (const [k, v] of Object.entries(item.table_counts)) {
        if (typeof v === "number" && Number.isFinite(v)) tableCounts[k] = v;
      }
    }
    out.push({
      id: item.id,
      phase: item.phase,
      verdict: item.verdict,
      rollback_anchor: typeof item.rollback_anchor === "string" ? item.rollback_anchor : "",
      observed_shadow_days:
        typeof item.observed_shadow_days === "number" && Number.isFinite(item.observed_shadow_days)
          ? item.observed_shadow_days
          : 0,
      shadow_days_target:
        typeof item.shadow_days_target === "number" && Number.isFinite(item.shadow_days_target)
          ? item.shadow_days_target
          : 0,
      reason_codes: reasonCodes,
      criteria,
      table_counts: tableCounts,
      notes,
    });
  }
  return out;
}

export function readinessErrorKeyForReasonClass(reasonClass: string | null | undefined): TranslationKey | null {
  if (!reasonClass) return null;
  const clean = reasonClass.trim().toLowerCase();
  return REASON_CLASS_KEY_MAP[clean] ?? null;
}

export function badgeClassForVerdict(verdict: string): string {
  if (verdict === "ready_for_owner_review") return "syn-badge syn-badge-ok";
  if (verdict === "blocked") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForCriterionStatus(status: string): string {
  if (status === "passed") return "syn-badge syn-badge-ok";
  if (status === "blocked") return "syn-badge syn-badge-err";
  if (status === "pending_owner_signoff" || status === "parallel_active") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-muted";
}

export function badgeClassForUpdateOutcome(outcome: string): string {
  if (outcome === "ok") return "syn-badge syn-badge-ok";
  if (outcome === "noop" || outcome === "rolled_back") return "syn-badge syn-badge-warn";
  if (outcome === "rejected" || outcome === "failed") return "syn-badge syn-badge-err";
  return "syn-badge syn-badge-muted";
}

export function sanitizeReadinessFilename(raw: string | null | undefined, fallback: string): string {
  const base = (raw ?? "").split(/[\\/]/).pop()?.trim() ?? "";
  const cleaned = base.replace(/[^A-Za-z0-9._-]/g, "_").replace(/\.{2,}/g, ".").replace(/^[._-]+/, "");
  return cleaned || fallback;
}

export function triggerReadinessDownload(dl: ReadinessDownloadResult): void {
  const blob = new Blob([dl.text], { type: dl.contentType });
  const href = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = href;
  link.download = sanitizeReadinessFilename(dl.filename, "replacement-gates.json");
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}
