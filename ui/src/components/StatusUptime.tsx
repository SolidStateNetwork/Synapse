import React from "react";
import type { StatusSnapshot } from "../api";
import { useI18n } from "../i18n";
import { uptimeDate, uptimePercent, uptimeTone } from "../uptime";

export function StatusUptime({ component }: { component: StatusSnapshot["components"][number] }): React.ReactElement | null {
  const { t, locale } = useI18n();
  const days = component.uptime;
  if (!days?.length) return null;
  const value = (ratio: number | null | undefined) => uptimePercent(ratio, locale) ?? t("status.uptime_unknown");
  return (
    <div className="syn-uptime">
      <p>{t("status.uptime_summary", { value: value(component.uptime_30d) })}</p>
      <p className="syn-subtitle">{t("status.uptime_hint")}</p>
      <div className="syn-uptime-bars" aria-hidden="true">
        {days.map((day) => (
          <span key={day.date} className={`syn-uptime-day syn-uptime-${uptimeTone(day.ratio)}`}
            title={`${uptimeDate(day.date, locale)}: ${value(day.ratio)}`}>
            {uptimeTone(day.ratio) === "unknown" ? "?" : day.ratio === 0 ? "×" : day.ratio === 1 ? "✓" : "!"}
          </span>
        ))}
      </div>
      <details>
        <summary>{t("status.uptime_details", { name: component.name })}</summary>
        <ul className="syn-plain-list">
          {days.map((day) => (
            <li key={day.date}><time dateTime={day.date}>{uptimeDate(day.date, locale)}</time>: {value(day.ratio)}</li>
          ))}
        </ul>
      </details>
    </div>
  );
}
