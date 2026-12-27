import type { CockpitChartBucket, CockpitDownloadResult, CockpitGatewayView } from "./cockpitApi.ts";

export const COCKPIT_METRICS = [
  "cpu_percent",
  "mem_percent",
  "disk_percent",
  "containers_healthy_ratio",
  "probe_latency_ms",
  "ai_cost_usd",
] as const;

export const COCKPIT_WINDOWS = ["1h", "6h", "24h", "7d", "30d"] as const;

export type CockpitMetric = (typeof COCKPIT_METRICS)[number];
export type CockpitWindow = (typeof COCKPIT_WINDOWS)[number];

export interface SvgChartBar {
  key: string;
  x: number;
  y: number;
  width: number;
  height: number;
  value: number;
  label: string;
}

export interface SvgChartGeometry {
  viewWidth: number;
  viewHeight: number;
  plotTop: number;
  plotBottom: number;
  plotLeft: number;
  plotRight: number;
  maxValue: number;
  bars: SvgChartBar[];
  populatedCount: number;
}

const SLUG_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const UNIT_RE = /^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,127}\.service$/;
const PKG_RE = /^[a-z0-9][a-z0-9.+_-]{0,63}$/;
const HEX64_RE = /^[0-9a-f]{64}$/i;

export function isValidCockpitSlug(raw: string): boolean {
  const s = raw.trim();
  return s.length > 0 && !s.includes("..") && SLUG_RE.test(s);
}

export function isValidUnitName(raw: string): boolean {
  const s = raw.trim();
  return s.length > 0 && !s.includes("..") && UNIT_RE.test(s);
}

export function parsePackagesList(raw: string): string[] | null {
  const trimmed = raw.trim();
  if (!trimmed) return [];
  const items = trimmed.split(",").map((p) => p.trim()).filter(Boolean);
  if (items.length > 64) return null;
  const seen = new Set<string>();
  for (const pkg of items) {
    if (!PKG_RE.test(pkg) || seen.has(pkg)) return null;
    seen.add(pkg);
  }
  return items;
}

export function truncateHash12(raw: string | null | undefined): string {
  const s = (raw ?? "").trim().toLowerCase();
  if (!s) return "—";
  if (HEX64_RE.test(s)) return s.slice(0, 12);
  return s.length > 12 ? s.slice(0, 12) : s;
}

export function formatMicroUsd(micro: number | null | undefined): string {
  if (typeof micro !== "number" || !Number.isFinite(micro) || micro < 0) return "$0.000000";
  return `$${(micro / 1_000_000).toFixed(6)}`;
}

export function formatChartValue(value: number | null | undefined, unit: string): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  if (unit === "usd") return `$${value.toFixed(4)}`;
  if (unit === "ratio") return `${(value * 100).toFixed(1)}%`;
  if (unit === "%") return `${value.toFixed(1)}%`;
  if (unit === "ms") return `${value.toFixed(1)} ms`;
  return value.toFixed(2);
}

export function buildSvgChartGeometry(
  buckets: CockpitChartBucket[],
  metric: string,
  viewWidth = 640,
  viewHeight = 180
): SvgChartGeometry {
  const plotLeft = 40;
  const plotRight = viewWidth - 12;
  const plotTop = 16;
  const plotBottom = viewHeight - 28;
  const plotW = Math.max(10, plotRight - plotLeft);
  const plotH = Math.max(10, plotBottom - plotTop);

  let maxData = 0;
  let populatedCount = 0;
  for (const b of buckets) {
    if (typeof b.value === "number" && Number.isFinite(b.value) && b.value >= 0) {
      populatedCount++;
      if (b.value > maxData) maxData = b.value;
    }
  }
  let maxValue = maxData;
  if (metric === "cpu_percent" || metric === "mem_percent" || metric === "disk_percent") {
    maxValue = 100;
  } else if (metric === "containers_healthy_ratio") {
    maxValue = 1;
  } else if (maxValue <= 0) {
    maxValue = 1;
  }

  const slotW = buckets.length > 0 ? plotW / buckets.length : plotW;
  const barW = Math.max(2, Math.min(28, slotW * 0.72));
  const bars: SvgChartBar[] = [];
  for (let i = 0; i < buckets.length; i++) {
    const b = buckets[i];
    if (typeof b.value !== "number" || !Number.isFinite(b.value) || b.value < 0) continue;
    const clamped = Math.min(maxValue, Math.max(0, b.value));
    const h = clamped === 0 ? 1 : Math.max(2, (clamped / maxValue) * plotH);
    const x = plotLeft + i * slotW + (slotW - barW) / 2;
    const y = plotBottom - h;
    bars.push({
      key: b.bucket_start,
      x: Math.round(x * 100) / 100,
      y: Math.round(y * 100) / 100,
      width: Math.round(barW * 100) / 100,
      height: Math.round(h * 100) / 100,
      value: b.value,
      label: `${b.bucket_start}: ${b.value}`,
    });
  }
  return { viewWidth, viewHeight, plotTop, plotBottom, plotLeft, plotRight, maxValue, bars, populatedCount };
}

export function badgeClassForServiceStatus(status: string): string {
  if (status === "reloaded" || status === "restarted") return "syn-badge syn-badge-ok syn-nowrap";
  if (status === "blocked" || status === "failed") return "syn-badge syn-badge-err syn-nowrap";
  return "syn-badge syn-badge-muted syn-nowrap";
}

export function badgeClassForUpgradeStatus(status: string): string {
  if (status === "applied") return "syn-badge syn-badge-ok syn-nowrap";
  if (status === "failed") return "syn-badge syn-badge-err syn-nowrap";
  return "syn-badge syn-badge-warn syn-nowrap";
}

export function isValidRfc3339Utc(raw: string): boolean {
  const s = raw.trim();
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/.test(s)) return false;
  return !Number.isNaN(new Date(s).getTime());
}

export function defaultExportWindow(): { start: string; end: string } {
  const now = new Date();
  const end = new Date(Math.floor(now.getTime() / 60000) * 60000);
  const start = new Date(end.getTime() - 24 * 3600 * 1000);
  return {
    start: start.toISOString().replace(/\.\d{3}Z$/, "Z"),
    end: end.toISOString().replace(/\.\d{3}Z$/, "Z"),
  };
}

export function sanitizeCockpitFilename(raw: string | null | undefined, fallback: string): string {
  const base = (raw ?? "").split(/[/\\]/).pop() ?? "";
  const cleaned = base.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^\.+/, "").slice(0, 128);
  return cleaned || fallback;
}

export function triggerCockpitDownload(res: CockpitDownloadResult): void {
  const url = URL.createObjectURL(res.blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = sanitizeCockpitFilename(res.filename, "synapse-usage-export.dat");
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function gatewayToggleNextState(enabled: boolean): boolean {
  return !enabled;
}

export function gatewayAccessibleTarget(gateway: { id: string; display_name?: string | null }): string {
  const name = (gateway.display_name ?? "").trim();
  return name || gateway.id.trim();
}

export interface GatewayToggleKeys {
  actionKey: "cockpit.action_disable" | "cockpit.action_enable";
  ariaKey: "cockpit.gw_disable_aria" | "cockpit.gw_enable_aria";
  noticeKey: "cockpit.notice_gw_disabled" | "cockpit.notice_gw_enabled";
}

export function gatewayToggleKeys(enabled: boolean): GatewayToggleKeys {
  if (enabled) {
    return {
      actionKey: "cockpit.action_disable",
      ariaKey: "cockpit.gw_disable_aria",
      noticeKey: "cockpit.notice_gw_disabled",
    };
  }
  return {
    actionKey: "cockpit.action_enable",
    ariaKey: "cockpit.gw_enable_aria",
    noticeKey: "cockpit.notice_gw_enabled",
  };
}

export function applyPatchedGateway(
  gateways: CockpitGatewayView[],
  updated: CockpitGatewayView
): CockpitGatewayView[] {
  return gateways.map((gw) => (gw.id === updated.id ? updated : gw));
}
