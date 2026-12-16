import { assertApiV2Path, type HealthMonitor, type HealthMonitorKind } from "./api.ts";
import type { TranslationKey } from "./i18n/en.ts";
import type { SupportedLocale } from "./i18n/runtime.ts";
import { uptimePercent } from "./uptime.ts";

export interface HealthMonitorFormState {
  id: string;
  name: string;
  kind: HealthMonitorKind;
  target: string;
  expectedStatus: string;
  timeoutMs: string;
  intervalS: string;
  failureThreshold: string;
  recoveryThreshold: string;
  certWarnDays: string;
  enabled: boolean;
}

export const DEFAULT_CERT_WARN_DAYS: readonly number[] = [14, 7, 3, 1];

export const EMPTY_HEALTH_FORM: HealthMonitorFormState = {
  id: "",
  name: "",
  kind: "http",
  target: "",
  expectedStatus: "200",
  timeoutMs: "3000",
  intervalS: "60",
  failureThreshold: "3",
  recoveryThreshold: "1",
  certWarnDays: "14, 7, 3, 1",
  enabled: true,
};

export type HealthExportPreset = "24h" | "7d" | "30d";
export const HEALTH_EXPORT_PRESETS: readonly HealthExportPreset[] = ["24h", "7d", "30d"];

const EXPORT_HOURS: Record<HealthExportPreset, number> = {
  "24h": 24,
  "7d": 7 * 24,
  "30d": 30 * 24,
};

function toInt(raw: string, fallback: number): number {
  const parsed = Number.parseInt(raw.trim(), 10);
  return Number.isFinite(parsed) ? parsed : fallback;
}

/**
 * Parses comma/whitespace-separated TLS warning day thresholds (1..3650, max 32 entries),
 * deduplicated and sorted descending to match healthsvc.normalize. Returns null on invalid input.
 */
export function parseCertWarnDays(raw: string): number[] | null {
  const trimmed = raw.trim();
  if (trimmed === "") {
    return [];
  }
  const tokens = trimmed.split(/[\s,]+/).filter(Boolean);
  if (tokens.length > 32) {
    return null;
  }
  const unique = new Set<number>();
  for (const token of tokens) {
    if (!/^\d+$/.test(token)) {
      return null;
    }
    const day = Number.parseInt(token, 10);
    if (!Number.isInteger(day) || day < 1 || day > 3650) {
      return null;
    }
    unique.add(day);
  }
  return [...unique].sort((a, b) => b - a);
}

/**
 * Builds the /api/v2/health/monitors JSON body.
 * On edit ("PATCH"), omits `id` and omits `target` whenever left blank so the stored target is preserved.
 */
export function buildHealthMonitorPayload(
  form: HealthMonitorFormState,
  mode: "create" | "edit"
): Record<string, unknown> {
  const parsedDays = parseCertWarnDays(form.certWarnDays);
  const payload: Record<string, unknown> = {
    name: form.name.trim(),
    kind: form.kind,
    expected_status: toInt(form.expectedStatus, 200),
    timeout_ms: toInt(form.timeoutMs, 3000),
    interval_s: toInt(form.intervalS, 60),
    failure_threshold: toInt(form.failureThreshold, 3),
    recovery_threshold: toInt(form.recoveryThreshold, 1),
    cert_warn_days: parsedDays ?? [...DEFAULT_CERT_WARN_DAYS],
    enabled: form.enabled,
  };
  const trimmedTarget = form.target.trim();
  if (mode === "create") {
    payload.id = form.id.trim();
    payload.target = trimmedTarget;
  } else if (trimmedTarget !== "") {
    payload.target = trimmedTarget;
  }
  return payload;
}

/** Restores editable form state from a sanitized monitor view (target starts empty because it is write-only). */
export function healthMonitorToForm(monitor: HealthMonitor): HealthMonitorFormState {
  return {
    id: monitor.id,
    name: monitor.name,
    kind: monitor.kind,
    target: "",
    expectedStatus: String(monitor.expected_status || 200),
    timeoutMs: String(monitor.timeout_ms || 3000),
    intervalS: String(monitor.interval_s || 60),
    failureThreshold: String(monitor.failure_threshold || 3),
    recoveryThreshold: String(monitor.recovery_threshold || 1),
    certWarnDays: monitor.cert_warn_days.join(", "),
    enabled: monitor.enabled,
  };
}

/** Formats 24-hour sample-weighted availability; returns null when no probe samples exist yet. */
export function formatAvailability24h(
  ratio: number | null | undefined,
  locale: SupportedLocale
): string | null {
  return uptimePercent(ratio, locale);
}

/** Computes canonical UTC RFC3339 [from, to) timestamps for comparison export presets. */
export function buildHealthExportWindow(
  preset: HealthExportPreset,
  now: Date
): { from: string; to: string } {
  const endMs = now.getTime();
  const startMs = endMs - EXPORT_HOURS[preset] * 3600_000;
  return {
    from: new Date(startMs).toISOString(),
    to: new Date(endMs).toISOString(),
  };
}

/** Builds a same-origin /api/v2/health/export download href with zero target URLs. */
export function buildHealthExportHref(
  preset: HealthExportPreset,
  format: "json" | "csv",
  now: Date
): string {
  const { from, to } = buildHealthExportWindow(preset, now);
  const params = new URLSearchParams({ from, to, format });
  return `${assertApiV2Path("/health/export")}?${params.toString()}`;
}

export function healthStateKey(state: string | undefined): TranslationKey {
  switch (state) {
    case "up":
      return "health.state_up";
    case "down":
      return "health.state_down";
    case "degraded":
      return "health.state_degraded";
    default:
      return "health.state_unknown";
  }
}

export function healthKindKey(kind: HealthMonitorKind): TranslationKey {
  switch (kind) {
    case "tcp":
      return "health.kind_tcp";
    case "tls":
      return "health.kind_tls";
    default:
      return "health.kind_http";
  }
}

export function healthErrorClassKey(errorClass: string | undefined): TranslationKey | null {
  if (!errorClass) {
    return null;
  }
  switch (errorClass) {
    case "dns":
      return "health.err_dns";
    case "connect":
      return "health.err_connect";
    case "timeout":
      return "health.err_timeout";
    case "tls":
      return "health.err_tls";
    case "status_mismatch":
      return "health.err_status_mismatch";
    case "blocked":
      return "health.err_blocked";
    case "invalid":
      return "health.err_invalid";
    default:
      return "health.err_other";
  }
}

export function certExpiryWarning(
  monitor: Pick<HealthMonitor, "kind" | "cert_warn_days" | "last_sample">
): { daysLeft: number; warnThreshold: number | null } | null {
  if (monitor.kind !== "tls" || typeof monitor.last_sample?.cert_days_left !== "number") {
    return null;
  }
  const daysLeft = monitor.last_sample.cert_days_left;
  const crossed = monitor.cert_warn_days.filter((d) => daysLeft <= d).sort((a, b) => a - b);
  return {
    daysLeft,
    warnThreshold: crossed.length > 0 ? crossed[0] : null,
  };
}

const BYTE_UNITS = ["B", "KiB", "MiB", "GiB", "TiB"] as const;
const DEFAULT_HOST_METRICS_LIMIT = 100;
const MAX_HOST_METRICS_LIMIT = 500;

/** Formats byte counts into human-readable binary units (B..TiB), guarding 0, negative, and non-finite values. */
export function formatBytes(bytes: number, formatNumber: (value: number) => string): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return `${formatNumber(0)} B`;
  }
  if (bytes < 1024) {
    return `${formatNumber(Math.floor(bytes))} B`;
  }
  let unitIndex = 0;
  let scaled = bytes;
  while (scaled >= 1024 && unitIndex < BYTE_UNITS.length - 1) {
    scaled /= 1024;
    unitIndex++;
  }
  let rounded = Math.round(scaled * 10) / 10;
  if (rounded >= 1024 && unitIndex < BYTE_UNITS.length - 1) {
    rounded = Math.round((rounded / 1024) * 10) / 10;
    unitIndex++;
  }
  return `${formatNumber(rounded)} ${BYTE_UNITS[unitIndex]}`;
}

/** Clamps percentage values to 0..100 and formats with 1 decimal place using the active locale's formatNumber. */
export function formatPercent(value: number, formatNumber: (value: number) => string): string {
  const clamped = !Number.isFinite(value) ? 0 : Math.min(100, Math.max(0, value));
  const rounded = Math.round(clamped * 10) / 10;
  const usesComma = formatNumber(0.5).includes(",");
  const decimalTail = Number.isInteger(rounded) ? (usesComma ? ",0" : ".0") : "";
  const suffix = usesComma ? " %" : "%";
  return `${formatNumber(rounded)}${decimalTail}${suffix}`;
}

/** Formats healthy/total service or container counts, returning an em-dash when total <= 0. */
export function formatHealthyRatio(
  healthy: number,
  total: number,
  formatNumber: (value: number) => string
): string {
  if (!Number.isFinite(total)) {
    return "—";
  }
  const safeTotal = Math.floor(total);
  if (safeTotal <= 0) {
    return "—";
  }
  const safeHealthy = Number.isFinite(healthy) && healthy > 0 ? Math.floor(healthy) : 0;
  return `${formatNumber(safeHealthy)} / ${formatNumber(safeTotal)}`;
}

/** Builds the /api/v2 sub-path for per-host metric history with URL encoding and 1..500 limit clamping. */
export function hostMetricsPath(nodeId: string, limit = DEFAULT_HOST_METRICS_LIMIT): string {
  const clamped = Number.isFinite(limit)
    ? Math.min(MAX_HOST_METRICS_LIMIT, Math.max(1, Math.floor(limit)))
    : DEFAULT_HOST_METRICS_LIMIT;
  return `/health/hosts/${encodeURIComponent(nodeId.trim())}/metrics?limit=${clamped}`;
}
