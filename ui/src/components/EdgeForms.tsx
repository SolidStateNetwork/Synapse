import React, { useEffect, useId, useRef, useState } from "react";
import type {
  CreateEdgeAdapterRequest,
  EdgeAdapterKind,
  EdgeAdapterTargetView,
  EdgeAuthScheme,
  UpdateEdgeAdapterRequest,
} from "../edgeApi";
import {
  EDGE_ADAPTER_KINDS,
  EDGE_AUTH_SCHEMES,
  EDGE_SLUG_PATTERN,
  EMPTY_EDGE_ADAPTER_FORM,
  type EdgeAdapterFormState,
  buildCreateEdgeAdapterPayload,
  buildUpdateEdgeAdapterPayload,
} from "../edgeHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

export interface EdgeInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

export function EdgeInput({
  id,
  label,
  mono = false,
  hint,
  ...rest
}: EdgeInputProps): React.ReactElement {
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

export type EdgeAdapterFormProps =
  | {
      mode: "create";
      initial?: EdgeAdapterFormState;
      busy: boolean;
      onSubmitCreate: (payload: CreateEdgeAdapterRequest) => Promise<boolean>;
      onCancel?: () => void;
      editingAdapter?: undefined;
      onSubmitUpdate?: undefined;
    }
  | {
      mode: "edit";
      initial: EdgeAdapterFormState;
      editingAdapter: EdgeAdapterTargetView;
      busy: boolean;
      onSubmitUpdate: (id: string, payload: UpdateEdgeAdapterRequest) => Promise<boolean>;
      onCancel: () => void;
      onSubmitCreate?: undefined;
    };

export function EdgeAdapterForm(props: EdgeAdapterFormProps): React.ReactElement {
  const { mode, busy } = props;
  const initial = props.initial ?? EMPTY_EDGE_ADAPTER_FORM;
  const focusTarget = mode === "edit" ? `edit:${props.editingAdapter.id}` : "create";
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<EdgeAdapterFormState>(initial);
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
        authUser: "",
        authPassword: "",
      }));
    },
    []
  );

  const fid = (suffix: string): string => `${uid}-${suffix}`;
  const update = <K extends keyof EdgeAdapterFormState>(key: K, value: EdgeAdapterFormState[K]): void => {
    setValError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  return (
    <div
      ref={regionRef}
      className="syn-card"
      role="region"
      aria-labelledby={fid("adapter-heading")}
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
        <h3 id={fid("adapter-heading")} className="syn-title">
          {mode === "edit"
            ? t("edge.adapter_form_edit_title", { id: props.editingAdapter.id })
            : t("edge.adapter_form_create_title")}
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
              const built = buildCreateEdgeAdapterPayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              void props.onSubmitCreate(built.payload).then((ok) => {
                if (ok) setForm(EMPTY_EDGE_ADAPTER_FORM);
              });
            } else {
              const built = buildUpdateEdgeAdapterPayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              void props.onSubmitUpdate(props.editingAdapter.id, built.payload);
            }
          }}
        >
          <div className="syn-grid">
            {mode === "create" ? (
              <EdgeInput
                id={fid("id")}
                name="edge_adapter_id"
                label={t("edge.adapter_form_id_label")}
                mono
                required
                pattern={EDGE_SLUG_PATTERN}
                maxLength={64}
                spellCheck={false}
                autoComplete="off"
                value={form.id}
                onChange={(ev) => update("id", ev.target.value)}
              />
            ) : null}
            <EdgeInput
              id="edge-adapter-form-name"
              name="edge_adapter_name"
              label={t("edge.adapter_form_name_label")}
              required
              maxLength={120}
              autoComplete="off"
              value={form.name}
              onChange={(ev) => update("name", ev.target.value)}
            />
            {mode === "create" ? (
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("kind")}>
                  {t("edge.adapter_form_kind_label")}
                </label>
                <select
                  id={fid("kind")}
                  name="edge_adapter_kind"
                  className="syn-input"
                  value={form.kind}
                  onChange={(ev) => update("kind", ev.target.value as EdgeAdapterKind)}
                >
                  {EDGE_ADAPTER_KINDS.map((k) => (
                    <option key={k} value={k}>
                      {k}
                    </option>
                  ))}
                </select>
              </div>
            ) : null}
            <EdgeInput
              id={fid("node")}
              name="edge_adapter_node"
              label={t("edge.adapter_form_node_label")}
              mono
              pattern={EDGE_SLUG_PATTERN}
              maxLength={64}
              spellCheck={false}
              autoComplete="off"
              value={form.nodeId}
              onChange={(ev) => update("nodeId", ev.target.value)}
            />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("auth")}>
                {t("edge.adapter_form_auth_label")}
              </label>
              <select
                id={fid("auth")}
                name="edge_adapter_auth"
                className="syn-input"
                value={form.authScheme}
                onChange={(ev) => update("authScheme", ev.target.value as EdgeAuthScheme)}
              >
                {EDGE_AUTH_SCHEMES.map((s) => (
                  <option key={s} value={s}>
                    {s}
                  </option>
                ))}
              </select>
            </div>
            <EdgeInput
              id={fid("url")}
              name="edge_adapter_base_url"
              type="url"
              label={t("edge.adapter_form_url_label")}
              mono
              required={mode === "create"}
              maxLength={512}
              spellCheck={false}
              autoComplete="off"
              hint={mode === "edit" ? t("edge.adapter_form_url_hint") : undefined}
              value={form.baseUrl}
              onChange={(ev) => update("baseUrl", ev.target.value)}
            />
            {form.authScheme === "bearer" ? (
              <EdgeInput
                id={fid("token")}
                name="edge_adapter_token"
                type="password"
                label={t("edge.adapter_form_token_label")}
                mono
                required={mode === "create"}
                maxLength={512}
                autoComplete="off"
                hint={mode === "edit" ? t("edge.adapter_form_secret_hint") : undefined}
                value={form.authToken}
                onChange={(ev) => update("authToken", ev.target.value)}
              />
            ) : null}
            {form.authScheme === "basic" ? (
              <>
                <EdgeInput
                  id={fid("user")}
                  name="edge_adapter_user"
                  label={t("edge.adapter_form_user_label")}
                  required={mode === "create"}
                  maxLength={128}
                  autoComplete="off"
                  hint={mode === "edit" ? t("edge.adapter_form_secret_hint") : undefined}
                  value={form.authUser}
                  onChange={(ev) => update("authUser", ev.target.value)}
                />
                <EdgeInput
                  id={fid("pass")}
                  name="edge_adapter_pass"
                  type="password"
                  label={t("edge.adapter_form_pass_label")}
                  required={mode === "create"}
                  maxLength={512}
                  autoComplete="off"
                  value={form.authPassword}
                  onChange={(ev) => update("authPassword", ev.target.value)}
                />
              </>
            ) : null}
          </div>
          <div className="syn-stack">
            <label className="syn-checkbox-row" htmlFor={fid("enabled")}>
              <input
                id={fid("enabled")}
                name="edge_adapter_enabled"
                type="checkbox"
                checked={form.enabled}
                onChange={(ev) => update("enabled", ev.target.checked)}
              />
              <span>{t("edge.adapter_form_enabled")}</span>
            </label>
            {mode === "edit" ? (
              <label className="syn-checkbox-row" htmlFor={fid("clear-creds")}>
                <input
                  id={fid("clear-creds")}
                  name="edge_adapter_clear_creds"
                  type="checkbox"
                  checked={form.clearCredentials}
                  onChange={(ev) => update("clearCredentials", ev.target.checked)}
                />
                <span>{t("edge.adapter_form_clear_creds")}</span>
              </label>
            ) : null}
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
                {busy
                  ? t("edge.form_saving")
                  : mode === "edit"
                    ? t("edge.adapter_form_submit_save")
                    : t("edge.adapter_form_submit_create")}
              </button>
              {props.onCancel ? (
                <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={props.onCancel}>
                  {t("edge.form_cancel")}
                </button>
              ) : null}
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}
