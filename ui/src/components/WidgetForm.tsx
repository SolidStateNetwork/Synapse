import React, { useEffect, useId, useRef, useState } from "react";
import { useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen, type WidgetFormState } from "../viewHelpers";

export interface WidgetFormProps {
  mode: "create" | "edit";
  initial: WidgetFormState;
  busy: boolean;
  onSubmit: (form: WidgetFormState) => void;
  onCancel?: () => void;
}

export function WidgetForm({ mode, initial, busy, onSubmit, onCancel }: WidgetFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<WidgetFormState>(initial);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedTarget = useRef<string | null>(null);
  const editTarget = mode === "edit" ? initial.id : null;

  useEffect(() => {
    const region = regionRef.current;
    focusedTarget.current = focusFormOnOpen(
      focusedTarget.current,
      editTarget,
      region ? {
        querySelector: (selector) => region.querySelector<HTMLElement>(selector),
        scrollIntoView: (options) => region.scrollIntoView(options),
      } : null,
      window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
  }, [editTarget]);

  useEffect(() => {
    setForm(initial);
  }, [initial]);

  function update<K extends keyof WidgetFormState>(key: K, value: WidgetFormState[K]): void {
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <div ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">
        {mode === "create" ? t("widgets.form_create_title") : t("widgets.form_edit_title", { id: form.id })}
      </h3>
      <div className="syn-alert syn-alert-warn">{t("widgets.form_no_secrets")}</div>
      <form
        aria-labelledby={fid("heading")}
        onKeyDown={(event) => cancelFormOnEscape({
          key: event.key,
          defaultPrevented: event.defaultPrevented,
          isComposing: event.nativeEvent.isComposing,
          preventDefault: () => event.preventDefault(),
          stopPropagation: () => event.stopPropagation(),
        }, busy, onCancel)}
        onSubmit={(e) => {
          e.preventDefault();
          onSubmit(form);
        }}
      >
        <div className="syn-grid">
          {mode === "create" ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("id")}>
                {t("widgets.form_id")}
              </label>
              <input
                id={fid("id")}
                className="syn-input syn-mono"
                required
                pattern="[a-z0-9][a-z0-9-]{1,47}"
                value={form.id}
                onChange={(ev) => update("id", ev.target.value)}
              />
            </div>
          ) : null}
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("title")}>
              {t("widgets.form_title")}
            </label>
            <input
              id={fid("title")}
              className="syn-input"
              required
              maxLength={80}
              value={form.title}
              onChange={(ev) => update("title", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("url")}>
              {t("widgets.form_url")}
            </label>
            <input
              id={fid("url")}
              className="syn-input syn-mono"
              type="url"
              required
              maxLength={2048}
              value={form.url}
              onChange={(ev) => update("url", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("category")}>
              {t("widgets.form_category")}
            </label>
            <input
              id={fid("category")}
              className="syn-input"
              maxLength={40}
              value={form.category}
              onChange={(ev) => update("category", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("icon")}>
              {t("widgets.form_icon")}
            </label>
            <input
              id={fid("icon")}
              className="syn-input syn-mono"
                pattern="[a-z0-9\-]{1,32}"
              value={form.icon}
              onChange={(ev) => update("icon", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("sort")}>
              {t("widgets.form_sort")}
            </label>
            <input
              id={fid("sort")}
              className="syn-input"
              type="number"
              min={-1000}
              max={1000}
              value={form.sortOrder}
              onChange={(ev) => update("sortOrder", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("open")}>
              {t("widgets.form_open_mode")}
            </label>
            <select
              id={fid("open")}
              className="syn-input"
              value={form.openMode}
              onChange={(ev) => update("openMode", ev.target.value as WidgetFormState["openMode"])}
            >
              <option value="new_tab">{t("widgets.open_new_tab")}</option>
              <option value="same_tab">{t("widgets.open_same_tab")}</option>
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("auth")}>
              {t("widgets.form_auth_hint")}
            </label>
            <select
              id={fid("auth")}
              className="syn-input"
              value={form.authHint}
              onChange={(ev) => update("authHint", ev.target.value as WidgetFormState["authHint"])}
            >
              <option value="none">{t("widgets.auth_option_none")}</option>
              <option value="vpn">{t("widgets.auth_vpn")}</option>
              <option value="sso">{t("widgets.auth_sso")}</option>
              <option value="login">{t("widgets.auth_login")}</option>
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("check")}>
              {t("widgets.form_check_kind")}
            </label>
            <select
              id={fid("check")}
              className="syn-input"
              value={form.checkKind}
              onChange={(ev) => update("checkKind", ev.target.value as WidgetFormState["checkKind"])}
            >
              <option value="none">{t("widgets.check_none")}</option>
              <option value="http">{t("widgets.check_http")}</option>
              <option value="api">{t("widgets.check_api")}</option>
            </select>
          </div>
        </div>
        {form.checkKind !== "none" ? (
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("check-url")}>
                {t("widgets.form_check_url")}
              </label>
              <input
                id={fid("check-url")}
                className="syn-input syn-mono"
                type="url"
                maxLength={2048}
                value={form.checkUrl}
                onChange={(ev) => update("checkUrl", ev.target.value)}
              />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("expected")}>
                {t("widgets.form_expected")}
              </label>
              <input
                id={fid("expected")}
                className="syn-input"
                type="number"
                min={100}
                max={599}
                value={form.expectedStatus}
                onChange={(ev) => update("expectedStatus", ev.target.value)}
              />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("timeout")}>
                {t("widgets.form_timeout")}
              </label>
              <input
                id={fid("timeout")}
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
                {t("widgets.form_interval")}
              </label>
              <input
                id={fid("interval")}
                className="syn-input"
                type="number"
                min={15}
                max={3600}
                value={form.intervalS}
                onChange={(ev) => update("intervalS", ev.target.value)}
              />
            </div>
          </div>
        ) : null}
        <div className="syn-field syn-checkbox-row">
          <input
            id={fid("operator")}
            type="checkbox"
            checked={form.operatorVisible}
            onChange={(ev) => update("operatorVisible", ev.target.checked)}
          />
          <label htmlFor={fid("operator")}>{t("widgets.form_operator_visible")}</label>
        </div>
        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy
              ? t("widgets.form_saving")
              : mode === "create"
                ? t("widgets.form_submit_create")
                : t("widgets.form_submit_save")}
          </button>
          {onCancel ? (
            <button className="syn-btn" type="button" disabled={busy} onClick={onCancel}>
              {t("widgets.form_cancel")}
            </button>
          ) : null}
        </div>
      </form>
    </div>
  );
}
