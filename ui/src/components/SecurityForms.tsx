import React, { useEffect, useId, useRef, useState } from "react";
import { type TranslationKey, useI18n } from "../i18n";
import type {
  CreateSecurityLAPITargetRequest,
  SecurityLAPIAuthScheme,
  SecurityLAPIEndpointMode,
  SecurityLAPITargetView,
  UpdateSecurityLAPITargetRequest,
} from "../securityApi";
import {
  EMPTY_SECURITY_LAPI_FORM,
  SECURITY_LAPI_AUTH_SCHEMES,
  SECURITY_LAPI_ENDPOINT_MODES,
  SECURITY_SLUG_PATTERN,
  type SecurityLAPITargetFormState,
  buildCreateLAPIPayload,
  buildUpdateLAPIPayload,
} from "../securityHelpers";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

export interface SecOpsInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

export function SecOpsInput({
  id,
  label,
  mono = false,
  hint,
  ...rest
}: SecOpsInputProps): React.ReactElement {
  const hintId = hint ? `${id}-hint` : undefined;
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>
        {label}
      </label>
      <input
        id={id}
        className={mono ? "syn-input syn-mono" : "syn-input"}
        aria-describedby={hintId}
        {...rest}
      />
      {hint ? (
        <p id={hintId} className="syn-subtitle">
          {hint}
        </p>
      ) : null}
    </div>
  );
}

export type SecOpsLAPITargetFormProps =
  | {
      mode: "create";
      initial?: SecurityLAPITargetFormState;
      busy: boolean;
      onSubmitCreate: (payload: CreateSecurityLAPITargetRequest) => Promise<boolean>;
      onCancel?: () => void;
      editingTarget?: undefined;
      onSubmitUpdate?: undefined;
    }
  | {
      mode: "edit";
      initial: SecurityLAPITargetFormState;
      editingTarget: SecurityLAPITargetView;
      busy: boolean;
      onSubmitUpdate: (id: string, payload: UpdateSecurityLAPITargetRequest) => Promise<boolean>;
      onCancel: () => void;
      onSubmitCreate?: undefined;
    };

export function SecOpsLAPITargetForm(props: SecOpsLAPITargetFormProps): React.ReactElement {
  const { mode, busy } = props;
  const initial = props.initial ?? EMPTY_SECURITY_LAPI_FORM;
  const focusTarget = mode === "edit" ? `edit:${props.editingTarget.id}` : "create";
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<SecurityLAPITargetFormState>(initial);
  const [valError, setValError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedRef = useRef<string | null>(null);

  useEffect(() => {
    const region = regionRef.current;
    focusedRef.current = focusFormOnOpen(
      focusedRef.current,
      focusTarget,
      region
        ? {
            querySelector: (s) => region.querySelector<HTMLElement>(s),
            scrollIntoView: (o) => region.scrollIntoView(o),
          }
        : null,
      window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
  }, [focusTarget]);

  useEffect(() => {
    setForm(initial);
    setValError(null);
  }, [initial]);

  useEffect(
    () => () => {
      setForm((prev) => ({
        ...prev,
        baseUrl: "",
        authToken: "",
      }));
    },
    []
  );

  const fid = (suffix: string): string => `${uid}-${suffix}`;
  const update = <K extends keyof SecurityLAPITargetFormState>(
    key: K,
    value: SecurityLAPITargetFormState[K]
  ): void => {
    setValError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  return (
    <div
      ref={regionRef}
      className="syn-card"
      role="region"
      aria-labelledby={fid("lapi-heading")}
      onKeyDown={(ev) =>
        cancelFormOnEscape(
          {
            key: ev.key,
            defaultPrevented: ev.defaultPrevented,
            isComposing: ev.nativeEvent.isComposing,
            preventDefault: () => ev.preventDefault(),
            stopPropagation: () => ev.stopPropagation(),
          },
          busy,
          props.onCancel
        )
      }
    >
      <div className="syn-stack">
        <h3 id={fid("lapi-heading")} className="syn-title">
          {mode === "edit"
            ? t("secops.lapi_form_edit_title", { id: props.editingTarget.id })
            : t("secops.lapi_form_create_title")}
        </h3>
        {valError ? (
          <div className="syn-alert syn-alert-err" role="alert">
            {t(valError)}
          </div>
        ) : null}
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            if (mode === "create") {
              const built = buildCreateLAPIPayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              void props.onSubmitCreate(built.payload).then((ok) => {
                if (ok) setForm(EMPTY_SECURITY_LAPI_FORM);
              });
            } else {
              const built = buildUpdateLAPIPayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              void props.onSubmitUpdate(props.editingTarget.id, built.payload);
            }
          }}
        >
          <div className="syn-grid">
            {mode === "create" ? (
              <SecOpsInput
                id={fid("id")}
                name="secops_lapi_id"
                label={t("secops.lapi_form_id_label")}
                mono
                required
                pattern={SECURITY_SLUG_PATTERN}
                maxLength={64}
                spellCheck={false}
                autoComplete="off"
                value={form.id}
                onChange={(ev) => update("id", ev.target.value)}
              />
            ) : null}
            <SecOpsInput
              id="secops-lapi-form-name"
              name="secops_lapi_name"
              label={t("secops.lapi_form_name_label")}
              required
              maxLength={120}
              autoComplete="off"
              value={form.name}
              onChange={(ev) => update("name", ev.target.value)}
            />
            <SecOpsInput
              id={fid("node")}
              name="secops_lapi_node"
              label={t("secops.lapi_form_node_label")}
              mono
              pattern={SECURITY_SLUG_PATTERN}
              maxLength={64}
              spellCheck={false}
              autoComplete="off"
              value={form.nodeId}
              onChange={(ev) => update("nodeId", ev.target.value)}
            />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("mode")}>
                {t("secops.lapi_form_mode_label")}
              </label>
              <select
                id={fid("mode")}
                name="secops_lapi_mode"
                className="syn-input"
                value={form.endpointMode}
                onChange={(ev) => update("endpointMode", ev.target.value as SecurityLAPIEndpointMode)}
              >
                {SECURITY_LAPI_ENDPOINT_MODES.map((m) => (
                  <option key={m} value={m}>
                    {m}
                  </option>
                ))}
              </select>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("auth")}>
                {t("secops.lapi_form_auth_label")}
              </label>
              <select
                id={fid("auth")}
                name="secops_lapi_auth"
                className="syn-input"
                value={form.authScheme}
                onChange={(ev) => {
                  const next = ev.target.value as SecurityLAPIAuthScheme;
                  setValError(null);
                  setForm((prev) => ({
                    ...prev,
                    authScheme: next,
                    authToken: next === "none" ? "" : prev.authToken,
                    clearCredentials: next === "none" ? prev.clearCredentials : false,
                  }));
                }}
              >
                {SECURITY_LAPI_AUTH_SCHEMES.map((s) => (
                  <option key={s} value={s}>
                    {s}
                  </option>
                ))}
              </select>
            </div>
            <SecOpsInput
              id={fid("url")}
              name="secops_lapi_base_url"
              type="url"
              label={t("secops.lapi_form_url_label")}
              mono
              required={mode === "create"}
              maxLength={512}
              spellCheck={false}
              autoComplete="off"
              hint={mode === "edit" ? t("secops.lapi_form_url_hint") : undefined}
              value={form.baseUrl}
              onChange={(ev) => update("baseUrl", ev.target.value)}
            />
            {form.authScheme !== "none" ? (
              <SecOpsInput
                id={fid("token")}
                name="secops_lapi_auth_token"
                type="password"
                label={t("secops.lapi_form_token_label")}
                mono
                required={mode === "create"}
                maxLength={512}
                autoComplete="off"
                hint={mode === "edit" ? t("secops.lapi_form_token_hint") : undefined}
                value={form.authToken}
                onChange={(ev) => update("authToken", ev.target.value)}
              />
            ) : null}
          </div>
          <div className="syn-stack">
            <label className="syn-checkbox-row" htmlFor={fid("enabled")}>
              <input
                id={fid("enabled")}
                name="secops_lapi_enabled"
                type="checkbox"
                checked={form.enabled}
                onChange={(ev) => update("enabled", ev.target.checked)}
              />
              <span>{t("secops.lapi_form_enabled")}</span>
            </label>
            {mode === "edit" ? (
              <label className="syn-checkbox-row" htmlFor={fid("clear-creds")}>
                <input
                  id={fid("clear-creds")}
                  name="secops_lapi_clear_creds"
                  type="checkbox"
                  checked={form.clearCredentials}
                  onChange={(ev) => update("clearCredentials", ev.target.checked)}
                />
                <span>{t("secops.lapi_form_clear_creds")}</span>
              </label>
            ) : null}
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
                {busy
                  ? t("secops.form_saving")
                  : mode === "edit"
                    ? t("secops.lapi_form_submit_save")
                    : t("secops.lapi_form_submit_create")}
              </button>
              {props.onCancel ? (
                <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={props.onCancel}>
                  {t("secops.form_cancel")}
                </button>
              ) : null}
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}
