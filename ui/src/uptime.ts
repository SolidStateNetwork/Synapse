import type { SupportedLocale } from "./i18n/runtime.ts";

export function uptimePercent(ratio: number | null | undefined, locale: SupportedLocale): string | null {
  if (ratio == null || !Number.isFinite(ratio) || ratio < 0 || ratio > 1) return null;
  return new Intl.NumberFormat(locale === "de" ? "de-DE" : "en-US", {
    style: "percent", maximumFractionDigits: 2,
  }).format(ratio);
}

export function uptimeTone(ratio: number | null | undefined): "unknown" | "down" | "partial" | "up" {
  if (uptimePercent(ratio, "en") === null) return "unknown";
  if (ratio === 0) return "down";
  return ratio === 1 ? "up" : "partial";
}

export function uptimeDate(date: string, locale: SupportedLocale): string {
  return new Intl.DateTimeFormat(locale === "de" ? "de-DE" : "en-US", {
    year: "numeric", month: "short", day: "numeric", timeZone: "UTC",
  }).format(new Date(`${date}T00:00:00Z`));
}
