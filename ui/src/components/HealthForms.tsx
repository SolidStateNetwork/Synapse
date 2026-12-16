import React, { useEffect, useId, useRef, useState } from "react";
import {
  HEALTH_EXPORT_PRESETS,
  type HealthExportPreset,
  type HealthMonitorFormState,
  parseCertWarnDays,
} from "../healthHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

function exportPresetKey(preset: HealthExportPreset): TranslationKey {
  if (preset === "7d") return "health.export_range_7d";
  if (preset === "30d") return "health.export_range_30d";
  return "health.export_range_24h";
}

export interface HealthExportCardProps {
  exportRange: HealthExportPreset;
  jsonExportHref: string;
  csvExportHref: string;
  onRangeChange: (preset: HealthExportPreset) => void;
}

export function HealthExportCard({
  exportRange,
  jsonExportHref,
  csvExportHref,
  onRangeChange,
}: HealthExportCardProps): React.ReactElement {
  const { t } = useI18n();
  return (
    <section className="syn-card" aria-labelledby="health-export-heading">
      <div className="syn-section-head">
        <div>
          <h3 id="health-export-heading" className="syn-title">
            {t("health.export_title")}
          </h3>
          <p className="syn-subtitle">{t("health.export_hint")}</p>
        </div>
        <div className="syn-actions syn-align-end">
          <div className="syn-field">
            <label className="syn-label" htmlFor="health-export-range">
              {t("health.export_range_label")}
            </label>
            <select
              id="health-export-range"
              className="syn-input"
              value={exportRange}
              onChange={(ev) => onRangeChange(ev.target.value as HealthExportPreset)}
            >
              {HEALTH_EXPORT_PRESETS.map((preset) => (
                <option key={preset} value={preset}>
                  {t(exportPresetKey(preset))}
                </option>
              ))}
            </select>
          </div>
          <a
            className="syn-btn syn-btn-sm syn-widget-link"
            href={jsonExportHref}
            download={`health-export-${exportRange}.json`}
          >
            {t("health.export_json")}
          </a>
          <a
            className="syn-btn syn-btn-sm syn-widget-link"
            href={csvExportHref}
            download={`health-export-${exportRange}.csv`}
          >
            {t("health.export_csv")}
          </a>
        </div>
      </div>
    </section>
  );
}

export interface HealthMonitorFormProps {
  mode: "create" | "edit";
  initial: HealthMonitorFormState;
  busy: boolean;
  onSubmit: (form: HealthMonitorFormState) => void;
  onCancel?: () => void;
}

export function HealthMonitorForm({
  mode,
  initial,
  busy,
  onSubmit,
  onCancel,
}: HealthMonitorFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<HealthMonitorFormState>(initial);
  const [certWarnInvalid, setCertWarnInvalid] = useState(false);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const certDaysRef = useRef<HTMLInputElement | null>(null);
  const focusedTarget = useRef<string | null>(null);
  const editTarget = mode === "edit" ? initial.id : null;

  useEffect(() => {
    const region = regionRef.current;
    focusedTarget.current = focusFormOnOpen(
      focusedTarget.current,
      editTarget,
      region
        ? {
            querySelector: (selector) => region.querySelector<HTMLElement>(selector),
            scrollIntoView: (options) => region.scrollIntoView(options),
          }
        : null,
      window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
  }, [editTarget]);

  useEffect(() => {
    setForm(initial);
    setCertWarnInvalid(false);
  }, [initial]);

  function update<K extends keyof HealthMonitorFormState>(
    key: K,
    value: HealthMonitorFormState[K]
  ): void {
    if (key === "certWarnDays") setCertWarnInvalid(false);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <div ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">
        {mode === "create"
          ? t("health.form_create_title")
          : t("health.form_edit_title", { id: form.id })}
      </h3>
      <div className="syn-alert syn-alert-warn">{t("health.form_privacy_notice")}</div>
      <form
        aria-labelledby={fid("heading")}
        onKeyDown={(event) =>
          cancelFormOnEscape(
            {
              key: event.key,
              defaultPrevented: event.defaultPrevented,
              isComposing: event.nativeEvent.isComposing,
              preventDefault: () => event.preventDefault(),
              stopPropagation: () => event.stopPropagation(),
            },
            busy,
            onCancel
          )
        }
        onSubmit={(ev) => {
          ev.preventDefault();
          if (form.kind === "tls" && parseCertWarnDays(form.certWarnDays) === null) {
            setCertWarnInvalid(true);
            certDaysRef.current?.focus();
            return;
          }
          onSubmit(form);
        }}
      >
        <div className="syn-grid">
          {mode === "create" ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("id")}>
                {t("health.form_id")}
              </label>
              <input
                id={fid("id")}
                name="id"
                className="syn-input syn-mono"
                required
                pattern="[a-z0-9][a-z0-9\-]{1,47}"
                spellCheck={false}
                autoComplete="off"
                value={form.id}
                onChange={(ev) => update("id", ev.target.value)}
              />
            </div>
          ) : null}
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("name")}>
              {t("health.form_name")}
            </label>
            <input
              id={fid("name")}
              name="name"
              className="syn-input"
              required
              maxLength={80}
              autoComplete="off"
              value={form.name}
              onChange={(ev) => update("name", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("kind")}>
              {t("health.form_kind")}
            </label>
            <select
              id={fid("kind")}
              name="kind"
              className="syn-input"
              value={form.kind}
              onChange={(ev) => update("kind", ev.target.value as HealthMonitorFormState["kind"])}
            >
              <option value="http">{t("health.kind_http")}</option>
              <option value="tcp">{t("health.kind_tcp")}</option>
              <option value="tls">{t("health.kind_tls")}</option>
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("target")}>
              {mode === "create" ? t("health.form_target_create") : t("health.form_target_edit")}
            </label>
            <input
              id={fid("target")}
              name="target"
              className="syn-input syn-mono"
              type={form.kind === "http" ? "url" : "text"}
              required={mode === "create"}
              maxLength={2048}
              spellCheck={false}
              autoComplete="off"
              value={form.target}
              onChange={(ev) => update("target", ev.target.value)}
            />
          </div>
          {form.kind === "http" ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("expected")}>
                {t("health.form_expected")}
              </label>
              <input
                id={fid("expected")}
                name="expected_status"
                className="syn-input"
                type="number"
                min={100}
                max={599}
                value={form.expectedStatus}
                onChange={(ev) => update("expectedStatus", ev.target.value)}
              />
            </div>
          ) : null}
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("timeout")}>
              {t("health.form_timeout")}
            </label>
            <input
              id={fid("timeout")}
              name="timeout_ms"
              className="syn-input"
              type="number"
              min={1000}
              max={10000}
              value={form.timeoutMs}
              onChange={(ev) => update("timeoutMs", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("interval")}>
              {t("health.form_interval")}
            </label>
            <input
              id={fid("interval")}
              name="interval_s"
              className="syn-input"
              type="number"
              min={15}
              max={3600}
              value={form.intervalS}
              onChange={(ev) => update("intervalS", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("failure")}>
              {t("health.form_failure_threshold")}
            </label>
            <input
              id={fid("failure")}
              name="failure_threshold"
              className="syn-input"
              type="number"
              min={1}
              max={10}
              value={form.failureThreshold}
              onChange={(ev) => update("failureThreshold", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("recovery")}>
              {t("health.form_recovery_threshold")}
            </label>
            <input
              id={fid("recovery")}
              name="recovery_threshold"
              className="syn-input"
              type="number"
              min={1}
              max={5}
              value={form.recoveryThreshold}
              onChange={(ev) => update("recoveryThreshold", ev.target.value)}
            />
          </div>
          {form.kind === "tls" ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("cert-days")}>
                {t("health.form_cert_warn_days")}
              </label>
              <input
                ref={certDaysRef}
                id={fid("cert-days")}
                name="cert_warn_days"
                className="syn-input syn-mono"
                type="text"
                spellCheck={false}
                autoComplete="off"
                aria-invalid={certWarnInvalid ? "true" : undefined}
                value={form.certWarnDays}
                onChange={(ev) => update("certWarnDays", ev.target.value)}
              />
            </div>
          ) : null}
        </div>
        {certWarnInvalid ? (
          <div className="syn-alert syn-alert-err" role="alert">
            {t("health.form_cert_warn_invalid")}
          </div>
        ) : null}
        <div className="syn-field syn-checkbox-row">
          <input
            id={fid("enabled")}
            name="enabled"
            type="checkbox"
            checked={form.enabled}
            onChange={(ev) => update("enabled", ev.target.checked)}
          />
          <label htmlFor={fid("enabled")}>{t("health.form_enabled")}</label>
        </div>
        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy
              ? t("health.form_saving")
              : mode === "create"
                ? t("health.form_submit_create")
                : t("health.form_submit_save")}
          </button>
          {onCancel ? (
            <button className="syn-btn" type="button" disabled={busy} onClick={onCancel}>
              {t("health.form_cancel")}
            </button>
          ) : null}
        </div>
      </form>
    </div>
  );
}
