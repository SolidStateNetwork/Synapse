import React, { useId, useMemo } from "react";
import type { CockpitChartSeries } from "../cockpitApi";
import {
  COCKPIT_METRICS,
  COCKPIT_WINDOWS,
  type CockpitMetric,
  type CockpitWindow,
  buildSvgChartGeometry,
  formatChartValue,
} from "../cockpitHelpers";
import { useI18n } from "../i18n";

export interface CockpitChartsSectionProps {
  metric: CockpitMetric;
  windowRange: CockpitWindow;
  nodeFilter: string;
  series: CockpitChartSeries | null;
  loading: boolean;
  onMetricChange: (metric: CockpitMetric) => void;
  onWindowChange: (windowRange: CockpitWindow) => void;
  onNodeFilterChange: (node: string) => void;
  onReloadChart: () => void;
}

export function CockpitChartsSection({
  metric,
  windowRange,
  nodeFilter,
  series,
  loading,
  onMetricChange,
  onWindowChange,
  onNodeFilterChange,
  onReloadChart,
}: CockpitChartsSectionProps): React.ReactElement {
  const { t, formatDateTime, formatNumber } = useI18n();
  const titleId = useId();
  const descId = useId();
  const unit = series?.unit ?? (metric === "ai_cost_usd" ? "usd" : metric === "probe_latency_ms" ? "ms" : metric === "containers_healthy_ratio" ? "ratio" : "%");
  const geom = useMemo(() => buildSvgChartGeometry(series?.buckets ?? [], metric), [series, metric]);
  const populatedBuckets = useMemo(
    () => (series?.buckets ?? []).filter((b) => b.sample_count > 0),
    [series]
  );

  const metricLabelKey = (m: CockpitMetric) => `cockpit.metric_${m}` as const;
  const windowLabelKey = (w: CockpitWindow) => `cockpit.window_${w}` as const;

  return (
    <section className="syn-card syn-stack" aria-label={t("cockpit.charts_title")}>
      <div className="syn-section-head">
        <div>
          <h2 className="syn-title">{t("cockpit.charts_title")}</h2>
          <p className="syn-subtitle">{t("cockpit.charts_subtitle")}</p>
        </div>
      </div>

      <div className="syn-grid">
        <label className="syn-field" htmlFor="cockpit-chart-metric">
          <span className="syn-label">{t("cockpit.charts_metric_label")}</span>
          <select
            id="cockpit-chart-metric"
            name="cockpit_chart_metric"
            className="syn-input"
            value={metric}
            onChange={(e) => onMetricChange(e.target.value as CockpitMetric)}
          >
            {COCKPIT_METRICS.map((m) => (
              <option key={m} value={m}>{t(metricLabelKey(m))}</option>
            ))}
          </select>
        </label>

        <label className="syn-field" htmlFor="cockpit-chart-window">
          <span className="syn-label">{t("cockpit.charts_window_label")}</span>
          <select
            id="cockpit-chart-window"
            name="cockpit_chart_window"
            className="syn-input"
            value={windowRange}
            onChange={(e) => onWindowChange(e.target.value as CockpitWindow)}
          >
            {COCKPIT_WINDOWS.map((w) => (
              <option key={w} value={w}>{t(windowLabelKey(w))}</option>
            ))}
          </select>
        </label>

        <label className="syn-field" htmlFor="cockpit-chart-node">
          <span className="syn-label">{t("cockpit.charts_node_label")}</span>
          <input
            id="cockpit-chart-node"
            name="cockpit_chart_node"
            type="text"
            className="syn-input"
            placeholder={t("cockpit.charts_node_placeholder")}
            value={nodeFilter}
            onChange={(e) => onNodeFilterChange(e.target.value)}
          />
        </label>

        <div className="syn-field syn-align-end">
          <button
            type="button"
            className="syn-btn syn-btn-primary"
            disabled={loading}
            onClick={onReloadChart}
          >
            {loading ? t("cockpit.charts_loading") : t("cockpit.charts_load")}
          </button>
        </div>
      </div>

      <div className="syn-grid">
        <div className="syn-card">
          <div className="syn-label">{t("cockpit.charts_stat_latest")}</div>
          <div className="syn-mono">{formatChartValue(series?.summary.latest, unit)}</div>
        </div>
        <div className="syn-card">
          <div className="syn-label">{t("cockpit.charts_stat_avg")}</div>
          <div className="syn-mono">{formatChartValue(series?.summary.avg, unit)}</div>
        </div>
        <div className="syn-card">
          <div className="syn-label">{t("cockpit.charts_stat_min")}</div>
          <div className="syn-mono">{formatChartValue(series?.summary.min, unit)}</div>
        </div>
        <div className="syn-card">
          <div className="syn-label">{t("cockpit.charts_stat_max")}</div>
          <div className="syn-mono">{formatChartValue(series?.summary.max, unit)}</div>
        </div>
        <div className="syn-card">
          <div className="syn-label">{t("cockpit.charts_stat_sum")}</div>
          <div className="syn-mono">{formatChartValue(series?.summary.sum, unit)}</div>
        </div>
      </div>

      <div className="syn-card">
        <svg
          role="img"
          aria-labelledby={`${titleId} ${descId}`}
          viewBox={`0 0 ${geom.viewWidth} ${geom.viewHeight}`}
          width="100%"
          height="180"
          preserveAspectRatio="xMidYMid meet"
        >
          <title id={titleId}>
            {t("cockpit.charts_svg_title", {
              metric: t(metricLabelKey(metric)),
              window: t(windowLabelKey(windowRange)),
            })}
          </title>
          <desc id={descId}>
            {t("cockpit.charts_svg_desc", {
              count: geom.populatedCount,
              latest: formatChartValue(series?.summary.latest, unit),
            })}
          </desc>
          <rect
            x={geom.plotLeft}
            y={geom.plotTop}
            width={geom.plotRight - geom.plotLeft}
            height={geom.plotBottom - geom.plotTop}
            fill="var(--bg-input)"
            stroke="var(--border-subtle)"
            strokeWidth="1"
            rx="4"
          />
          <line
            x1={geom.plotLeft}
            y1={geom.plotBottom}
            x2={geom.plotRight}
            y2={geom.plotBottom}
            stroke="var(--border-subtle)"
            strokeWidth="1"
          />
          <text
            x={geom.plotLeft - 6}
            y={geom.plotTop + 10}
            textAnchor="end"
            fill="var(--text-muted)"
            fontSize="10"
          >
            {formatChartValue(geom.maxValue, unit)}
          </text>
          <text
            x={geom.plotLeft - 6}
            y={geom.plotBottom}
            textAnchor="end"
            fill="var(--text-muted)"
            fontSize="10"
          >
            0
          </text>
          {geom.bars.map((bar) => (
            <rect
              key={bar.key}
              x={bar.x}
              y={bar.y}
              width={bar.width}
              height={bar.height}
              fill="var(--accent)"
              rx="2"
            >
              <title>{`${bar.key}: ${formatChartValue(bar.value, unit)}`}</title>
            </rect>
          ))}
        </svg>
      </div>

      {populatedBuckets.length === 0 ? (
        <p className="syn-subtitle">{t("cockpit.charts_empty")}</p>
      ) : (
        <div
          className="syn-table-wrap"
          role="region"
          tabIndex={0}
          aria-label={t("cockpit.charts_region_label")}
        >
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th>{t("cockpit.charts_col_start")}</th>
                <th>{t("cockpit.charts_col_end")}</th>
                <th>{t("cockpit.charts_col_value")}</th>
                <th>{t("cockpit.charts_col_samples")}</th>
              </tr>
            </thead>
            <tbody>
              {populatedBuckets.map((b) => (
                <tr key={b.bucket_start}>
                  <td data-label={t("cockpit.charts_col_start")} className="syn-mono syn-nowrap">
                    {formatDateTime(b.bucket_start)}
                  </td>
                  <td data-label={t("cockpit.charts_col_end")} className="syn-mono syn-nowrap">
                    {formatDateTime(b.bucket_end)}
                  </td>
                  <td data-label={t("cockpit.charts_col_value")} className="syn-mono syn-nowrap">
                    {formatChartValue(b.value, unit)}
                  </td>
                  <td data-label={t("cockpit.charts_col_samples")} className="syn-mono syn-nowrap">
                    {formatNumber(b.sample_count)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
