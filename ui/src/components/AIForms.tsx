import React, { useEffect, useId, useRef, useState } from "react";
import type {
  AIBudgetPutRequest,
  AIMCPKeyCreateRequest,
  AIMCPScope,
  AIProviderKind,
  AIProviderPutRequest,
} from "../aiApi";
import {
  AI_MCP_SCOPES,
  AI_PROVIDER_KINDS,
  EMPTY_MCP_KEY_FORM,
  type AIBudgetFormState,
  type AIMCPKeyFormState,
  type AIProviderFormState,
  aiProviderKindLabelKey,
  buildBudgetPutPayload,
  buildMCPKeyCreatePayload,
  buildProviderPutPayload,
  toggleMCPScope,
} from "../aiHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

interface FormInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

function FormInput({ id, label, mono = false, hint, ...rest }: FormInputProps): React.ReactElement {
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

function scopeLabelKey(scope: AIMCPScope): TranslationKey {
  if (scope === "admin") return "ai.mcp_scope_admin";
  if (scope === "execute") return "ai.mcp_scope_execute";
  return "ai.mcp_scope_read";
}

export interface AIProviderFormProps {
  mode: "create" | "edit";
  initial: AIProviderFormState;
  editingId?: string;
  busy: boolean;
  onSubmit: (id: string, payload: AIProviderPutRequest) => Promise<boolean>;
  onCancel?: () => void;
}

export function AIProviderForm({
  mode,
  initial,
  editingId,
  busy,
  onSubmit,
  onCancel,
}: AIProviderFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<AIProviderFormState>(initial);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedTarget = useRef<string | null>(null);
  const editTarget = mode === "edit" ? (editingId ?? initial.id) : null;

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
    setValidationError(null);
  }, [initial]);

  const fid = (name: string): string => `${uid}-${name}`;
  function update<K extends keyof AIProviderFormState>(key: K, value: AIProviderFormState[K]): void {
    setValidationError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  return (
    <div ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">
        {mode === "create"
          ? t("ai.provider_form_create_title")
          : t("ai.provider_form_edit_title", { id: editTarget ?? "" })}
      </h3>
      <div className="syn-alert syn-alert-warn">{t("ai.provider_form_privacy_notice")}</div>
      <form
        aria-labelledby={fid("heading")}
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
            onCancel
          )
        }
        onSubmit={(ev) => {
          ev.preventDefault();
          const built = buildProviderPutPayload(form, mode, editTarget ?? undefined);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          setValidationError(null);
          void onSubmit(built.id, built.payload).then((ok) => {
            if (ok) {
              setForm((prev) => ({ ...prev, apiKey: "", clearApiKey: false }));
            }
          });
        }}
      >
        {/* Keep Provider ID (create) or Model (edit) as the very first <input> for focusFormOnOpen. */}
        <div className="syn-grid">
          {mode === "create" ? (
            <FormInput
              id={fid("id")}
              name="ai_provider_id"
              label={t("ai.provider_form_id")}
              mono
              required
              pattern="[a-z0-9][a-z0-9\-]{1,47}"
              spellCheck={false}
              autoComplete="off"
              value={form.id}
              onChange={(ev) => update("id", ev.target.value)}
            />
          ) : null}
          <FormInput
            id={fid("model")}
            name="ai_provider_model"
            label={t("ai.provider_form_model")}
            mono
            required
            maxLength={128}
            spellCheck={false}
            autoComplete="off"
            value={form.model}
            onChange={(ev) => update("model", ev.target.value)}
          />
          <FormInput
            id={fid("base-url")}
            name="ai_provider_base_url"
            label={t("ai.provider_form_base_url")}
            mono
            type="url"
            required
            spellCheck={false}
            autoComplete="off"
            hint={mode === "edit" ? t("ai.provider_form_base_url_edit_hint") : undefined}
            value={form.baseUrl}
            onChange={(ev) => update("baseUrl", ev.target.value)}
          />
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("kind")}>
              {t("ai.provider_form_kind")}
            </label>
            <select
              id={fid("kind")}
              name="ai_provider_kind"
              className="syn-input"
              value={form.kind}
              onChange={(ev) => update("kind", ev.target.value as AIProviderKind)}
            >
              {AI_PROVIDER_KINDS.map((kind) => (
                <option key={kind} value={kind}>
                  {t(aiProviderKindLabelKey(kind))} ({kind})
                </option>
              ))}
            </select>
          </div>
          <FormInput
            id={fid("priority")}
            name="ai_provider_priority"
            label={t("ai.provider_form_priority")}
            type="number"
            min={0}
            max={10000}
            required
            value={form.priority}
            onChange={(ev) => update("priority", ev.target.value)}
          />
          <FormInput
            id={fid("api-key")}
            name="ai_provider_api_key"
            label={t("ai.provider_form_api_key")}
            mono
            type="password"
            autoComplete="new-password"
            disabled={form.clearApiKey}
            hint={mode === "edit" ? t("ai.provider_form_api_key_edit_hint") : undefined}
            value={form.apiKey}
            onChange={(ev) => update("apiKey", ev.target.value)}
          />
          <FormInput
            id={fid("timeout")}
            name="ai_provider_timeout"
            label={t("ai.provider_form_timeout_ms")}
            type="number"
            min={1000}
            max={60000}
            value={form.timeoutMs}
            onChange={(ev) => update("timeoutMs", ev.target.value)}
          />
          <FormInput
            id={fid("retries")}
            name="ai_provider_retries"
            label={t("ai.provider_form_max_retries")}
            type="number"
            min={0}
            max={2}
            value={form.maxRetries}
            onChange={(ev) => update("maxRetries", ev.target.value)}
          />
          <FormInput
            id={fid("in-cost")}
            name="ai_provider_in_cost"
            label={t("ai.provider_form_input_cost")}
            type="number"
            step="any"
            min={0}
            value={form.inputCostPerMillion}
            onChange={(ev) => update("inputCostPerMillion", ev.target.value)}
          />
          <FormInput
            id={fid("out-cost")}
            name="ai_provider_out_cost"
            label={t("ai.provider_form_output_cost")}
            type="number"
            step="any"
            min={0}
            value={form.outputCostPerMillion}
            onChange={(ev) => update("outputCostPerMillion", ev.target.value)}
          />
        </div>

        <div className="syn-checkbox-row">
          <input
            id={fid("enabled")}
            name="ai_provider_enabled"
            type="checkbox"
            checked={form.enabled}
            onChange={(ev) => update("enabled", ev.target.checked)}
          />
          <label htmlFor={fid("enabled")}>{t("ai.provider_form_enabled")}</label>
        </div>
        {mode === "edit" ? (
          <div className="syn-checkbox-row">
            <input
              id={fid("clear-key")}
              name="ai_provider_clear_key"
              type="checkbox"
              checked={form.clearApiKey}
              onChange={(ev) =>
                setForm((prev) => ({
                  ...prev,
                  clearApiKey: ev.target.checked,
                  apiKey: ev.target.checked ? "" : prev.apiKey,
                }))
              }
            />
            <label htmlFor={fid("clear-key")}>{t("ai.provider_form_clear_api_key")}</label>
          </div>
        ) : null}

        {validationError ? (
          <div className="syn-alert syn-alert-err" role="alert">
            {t(validationError)}
          </div>
        ) : null}

        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy
              ? t("ai.provider_form_saving")
              : mode === "create"
                ? t("ai.provider_form_submit_create")
                : t("ai.provider_form_submit_save")}
          </button>
          {mode === "edit" && onCancel ? (
            <button className="syn-btn" type="button" disabled={busy} onClick={onCancel}>
              {t("ai.provider_form_cancel")}
            </button>
          ) : null}
        </div>
      </form>
    </div>
  );
}

export interface AIBudgetFormProps {
  form: AIBudgetFormState;
  busy: boolean;
  onChange: (next: AIBudgetFormState) => void;
  onSubmit: (scope: string, payload: AIBudgetPutRequest) => Promise<boolean>;
}

export function AIBudgetForm({
  form,
  busy,
  onChange,
  onSubmit,
}: AIBudgetFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <form
      className="syn-widget-tile"
      aria-labelledby={fid("heading")}
      onSubmit={(ev) => {
        ev.preventDefault();
        const built = buildBudgetPutPayload(form);
        if (!built.ok) {
          setValidationError(built.errorKey);
          return;
        }
        setValidationError(null);
        void onSubmit(built.scope, built.payload);
      }}
    >
      <h4 id={fid("heading")} className="syn-widget-title">
        {t("ai.budget_form_title")}
      </h4>
      <p className="syn-subtitle">{t("ai.budget_form_hint")}</p>
      <div className="syn-grid">
        <FormInput
          id={fid("scope")}
          name="ai_budget_scope"
          label={t("ai.budget_form_scope")}
          mono
          required
          pattern="[a-z0-9][a-z0-9\-]{1,47}"
          list={fid("scopes")}
          spellCheck={false}
          autoComplete="off"
          value={form.scope}
          onChange={(ev) => {
            setValidationError(null);
            onChange({ ...form, scope: ev.target.value });
          }}
        />
        <datalist id={fid("scopes")}>
          <option value="global" />
          <option value="chat" />
          <option value="triage" />
        </datalist>
        <FormInput
          id={fid("tokens")}
          name="ai_budget_tokens"
          label={t("ai.budget_form_tokens_daily")}
          type="number"
          min={0}
          value={form.maxTokensDaily}
          onChange={(ev) => {
            setValidationError(null);
            onChange({ ...form, maxTokensDaily: ev.target.value });
          }}
        />
        <FormInput
          id={fid("cost")}
          name="ai_budget_cost"
          label={t("ai.budget_form_cost_daily")}
          type="number"
          step="any"
          min={0}
          value={form.maxCostUsdDaily}
          onChange={(ev) => {
            setValidationError(null);
            onChange({ ...form, maxCostUsdDaily: ev.target.value });
          }}
        />
        <FormInput
          id={fid("rpm")}
          name="ai_budget_rpm"
          label={t("ai.budget_form_requests_min")}
          type="number"
          min={0}
          value={form.maxRequestsPerMin}
          onChange={(ev) => {
            setValidationError(null);
            onChange({ ...form, maxRequestsPerMin: ev.target.value });
          }}
        />
      </div>
      <div className="syn-checkbox-row">
        <input
          id={fid("enabled")}
          name="ai_budget_enabled"
          type="checkbox"
          checked={form.enabled}
          onChange={(ev) => onChange({ ...form, enabled: ev.target.checked })}
        />
        <label htmlFor={fid("enabled")}>{t("ai.budget_form_enabled")}</label>
      </div>
      {validationError ? (
        <div className="syn-alert syn-alert-err" role="alert">
          {t(validationError)}
        </div>
      ) : null}
      <div className="syn-actions">
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? t("ai.budget_form_saving") : t("ai.budget_form_submit")}
        </button>
      </div>
    </form>
  );
}

export interface AIMCPKeyCreateFormProps {
  busy: boolean;
  onSubmit: (payload: AIMCPKeyCreateRequest) => Promise<boolean>;
}

export function AIMCPKeyCreateForm({
  busy,
  onSubmit,
}: AIMCPKeyCreateFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<AIMCPKeyFormState>(EMPTY_MCP_KEY_FORM);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <form
      className="syn-widget-tile"
      aria-labelledby={fid("heading")}
      onSubmit={(ev) => {
        ev.preventDefault();
        const built = buildMCPKeyCreatePayload(form);
        if (!built.ok) {
          setValidationError(built.errorKey);
          return;
        }
        setValidationError(null);
        void onSubmit(built.payload).then((ok) => {
          if (ok) setForm(EMPTY_MCP_KEY_FORM);
        });
      }}
    >
      <h4 id={fid("heading")} className="syn-widget-title">
        {t("ai.mcp_form_title")}
      </h4>
      <div className="syn-grid">
        <FormInput
          id={fid("label")}
          name="ai_mcp_label"
          label={t("ai.mcp_form_label")}
          required
          maxLength={80}
          autoComplete="off"
          placeholder={t("ai.mcp_form_label_placeholder")}
          value={form.label}
          onChange={(ev) => {
            setValidationError(null);
            setForm((prev) => ({ ...prev, label: ev.target.value }));
          }}
        />
        <FormInput
          id={fid("expires")}
          name="ai_mcp_expires"
          label={t("ai.mcp_form_expires_at")}
          mono
          spellCheck={false}
          autoComplete="off"
          placeholder={t("ai.mcp_form_expires_placeholder")}
          value={form.expiresAt}
          onChange={(ev) => {
            setValidationError(null);
            setForm((prev) => ({ ...prev, expiresAt: ev.target.value }));
          }}
        />
      </div>
      <fieldset className="syn-field">
        <legend className="syn-label">{t("ai.mcp_form_scopes_legend")}</legend>
        <div className="syn-actions">
          {AI_MCP_SCOPES.map((sc) => (
            <div key={sc} className="syn-checkbox-row">
              <input
                id={fid(`scope-${sc}`)}
                name={`ai_mcp_scope_${sc}`}
                type="checkbox"
                checked={form.scopes.includes(sc)}
                onChange={() => {
                  setValidationError(null);
                  setForm((prev) => ({ ...prev, scopes: toggleMCPScope(prev.scopes, sc) }));
                }}
              />
              <label htmlFor={fid(`scope-${sc}`)}>{t(scopeLabelKey(sc))}</label>
            </div>
          ))}
        </div>
      </fieldset>
      {validationError ? (
        <div className="syn-alert syn-alert-err" role="alert">
          {t(validationError)}
        </div>
      ) : null}
      <div className="syn-actions">
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? t("ai.mcp_form_creating") : t("ai.mcp_form_submit")}
        </button>
      </div>
    </form>
  );
}
