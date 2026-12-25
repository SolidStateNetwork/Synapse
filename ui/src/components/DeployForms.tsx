import React, { useEffect, useId, useRef, useState } from "react";
import type {
  CreateDeployPipelineRequest,
  DeployEnvironment,
  DeployPipelineRecord,
  DeployStrategy,
  UpdateDeployPipelineRequest,
} from "../deployApi";
import {
  DEPLOY_ENVIRONMENTS,
  DEPLOY_SLUG_PATTERN,
  DEPLOY_STRATEGIES,
  EMPTY_DEPLOY_FORM,
  type DeployFormState,
  buildCreateDeployPipelinePayload,
  buildUpdateDeployPipelinePayload,
} from "../deployHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

interface DeployInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

export function DeployInput({
  id,
  label,
  mono = false,
  hint,
  ...rest
}: DeployInputProps): React.ReactElement {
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

export type DeployPipelineFormProps =
  | {
      mode: "create";
      initial?: DeployFormState;
      busy: boolean;
      onSubmitCreate: (payload: CreateDeployPipelineRequest) => Promise<boolean>;
      onCancel?: () => void;
      editingPipeline?: undefined;
      onSubmitUpdate?: undefined;
    }
  | {
      mode: "edit";
      initial: DeployFormState;
      editingPipeline: DeployPipelineRecord;
      busy: boolean;
      onSubmitUpdate: (id: string, payload: UpdateDeployPipelineRequest) => Promise<boolean>;
      onCancel: () => void;
      onSubmitCreate?: undefined;
    };

export function DeployPipelineForm(props: DeployPipelineFormProps): React.ReactElement {
  const { mode, busy } = props;
  const initial = props.initial ?? EMPTY_DEPLOY_FORM;
  const focusTarget = mode === "edit" ? `edit:${props.editingPipeline.id}` : "create";
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<DeployFormState>(initial);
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

  const fid = (suffix: string): string => `${uid}-${suffix}`;
  const update = <K extends keyof DeployFormState>(key: K, value: DeployFormState[K]): void => {
    setValError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  return (
    <div
      ref={regionRef}
      className="syn-card"
      role="region"
      aria-labelledby={fid("def-heading")}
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
        <h3 id={fid("def-heading")} className="syn-title">
          {mode === "create"
            ? t("deploy.form_create_title")
            : t("deploy.form_edit_title", { id: props.editingPipeline.id })}
        </h3>
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            if (mode === "create") {
              const built = buildCreateDeployPipelinePayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              setValError(null);
              void props.onSubmitCreate(built.payload).then((ok) => {
                if (ok) setForm(EMPTY_DEPLOY_FORM);
              });
            } else {
              const built = buildUpdateDeployPipelinePayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              setValError(null);
              void props.onSubmitUpdate(props.editingPipeline.id, built.payload);
            }
          }}
        >
          <div className="syn-grid">
            <DeployInput
              id="deploy-form-id"
              name="deploy_pipeline_id"
              label={t("deploy.form_id_label")}
              mono
              required={mode === "create"}
              readOnly={mode === "edit"}
              disabled={mode === "edit"}
              pattern={DEPLOY_SLUG_PATTERN}
              spellCheck={false}
              autoComplete="off"
              value={form.id}
              onChange={(ev) => update("id", ev.target.value)}
            />
            <DeployInput
              id="deploy-form-project"
              name="deploy_project_id"
              label={t("deploy.form_project_label")}
              mono
              required={mode === "create"}
              readOnly={mode === "edit"}
              disabled={mode === "edit"}
              pattern={DEPLOY_SLUG_PATTERN}
              spellCheck={false}
              autoComplete="off"
              value={form.projectId}
              onChange={(ev) => update("projectId", ev.target.value)}
            />
            <DeployInput
              id="deploy-form-name"
              name="deploy_display_name"
              label={t("deploy.form_name_label")}
              required
              maxLength={120}
              autoComplete="off"
              value={form.name}
              onChange={(ev) => update("name", ev.target.value)}
            />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("env")}>
                {t("deploy.form_env_label")}
              </label>
              <select
                id={fid("env")}
                name="deploy_environment"
                className="syn-input"
                value={form.environment}
                onChange={(ev) => update("environment", ev.target.value as DeployEnvironment)}
              >
                {DEPLOY_ENVIRONMENTS.map((env) => (
                  <option key={env} value={env}>
                    {env}
                  </option>
                ))}
              </select>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("strategy")}>
                {t("deploy.form_strategy_label")}
              </label>
              <select
                id={fid("strategy")}
                name="deploy_strategy"
                className="syn-input"
                value={form.strategy}
                onChange={(ev) => update("strategy", ev.target.value as DeployStrategy)}
              >
                {DEPLOY_STRATEGIES.map((st) => (
                  <option key={st} value={st}>
                    {st}
                  </option>
                ))}
              </select>
            </div>
            <DeployInput
              id={fid("targets")}
              name="deploy_target_nodes"
              label={t("deploy.form_targets_label")}
              mono
              required
              spellCheck={false}
              autoComplete="off"
              value={form.targetNodes}
              onChange={(ev) => update("targetNodes", ev.target.value)}
            />
            <DeployInput
              id={fid("canary-nodes")}
              name="deploy_canary_nodes"
              label={t("deploy.form_canary_nodes_label")}
              mono
              spellCheck={false}
              autoComplete="off"
              value={form.canaryNodes}
              onChange={(ev) => update("canaryNodes", ev.target.value)}
            />
            <DeployInput
              id={fid("canary-count")}
              name="deploy_canary_count"
              label={t("deploy.form_canary_count_label")}
              type="number"
              min={0}
              max={32}
              value={form.canaryCount}
              onChange={(ev) => update("canaryCount", ev.target.value)}
            />
            <DeployInput
              id={fid("probe-url")}
              name="deploy_probe_url"
              label={t("deploy.form_probe_url_label")}
              mono
              required
              spellCheck={false}
              autoComplete="off"
              value={form.probeUrl}
              onChange={(ev) => update("probeUrl", ev.target.value)}
            />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("probe-method")}>
                {t("deploy.form_probe_method_label")}
              </label>
              <select
                id={fid("probe-method")}
                name="deploy_probe_method"
                className="syn-input"
                value={form.probeMethod}
                onChange={(ev) => update("probeMethod", ev.target.value as "GET" | "HEAD")}
              >
                <option value="GET">GET</option>
                <option value="HEAD">HEAD</option>
              </select>
            </div>
            <DeployInput
              id={fid("probe-status")}
              name="deploy_probe_status"
              label={t("deploy.form_probe_status_label")}
              type="number"
              min={100}
              max={599}
              value={form.probeExpectedStatus}
              onChange={(ev) => update("probeExpectedStatus", ev.target.value)}
            />
            <DeployInput
              id={fid("probe-timeout")}
              name="deploy_probe_timeout_ms"
              label={t("deploy.form_probe_timeout_label")}
              type="number"
              min={0}
              max={15000}
              value={form.probeTimeoutMs}
              onChange={(ev) => update("probeTimeoutMs", ev.target.value)}
            />
            <DeployInput
              id={fid("probe-latency")}
              name="deploy_probe_max_latency_ms"
              label={t("deploy.form_probe_latency_label")}
              type="number"
              min={0}
              value={form.probeMaxLatencyMs}
              onChange={(ev) => update("probeMaxLatencyMs", ev.target.value)}
            />
            <DeployInput
              id={fid("probe-samples")}
              name="deploy_probe_sample_count"
              label={t("deploy.form_probe_samples_label")}
              type="number"
              min={0}
              max={5}
              value={form.probeSampleCount}
              onChange={(ev) => update("probeSampleCount", ev.target.value)}
            />
            <DeployInput
              id={fid("probe-body")}
              name="deploy_probe_body"
              label={t("deploy.form_probe_body_label")}
              maxLength={256}
              autoComplete="off"
              value={form.probeExpectedBody}
              onChange={(ev) => update("probeExpectedBody", ev.target.value)}
            />
          </div>
          <div className="syn-actions">
            <label className="syn-checkbox-row">
              <input
                type="checkbox"
                name="deploy_auto_rollback"
                checked={form.autoRollback}
                onChange={(ev) => update("autoRollback", ev.target.checked)}
              />
              <span>{t("deploy.form_auto_rollback_label")}</span>
            </label>
            <label className="syn-checkbox-row">
              <input
                type="checkbox"
                name="deploy_require_topology_verify"
                checked={form.requireTopologyVerify}
                onChange={(ev) => update("requireTopologyVerify", ev.target.checked)}
              />
              <span>{t("deploy.form_require_topo_label")}</span>
            </label>
          </div>
          {valError ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t(valError)}
            </div>
          ) : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
              {busy
                ? t("deploy.form_saving")
                : mode === "create"
                  ? t("deploy.form_submit_create")
                  : t("deploy.form_submit_save")}
            </button>
            {props.onCancel ? (
              <button
                className="syn-btn syn-btn-sm"
                type="button"
                disabled={busy}
                onClick={props.onCancel}
              >
                {t("deploy.form_cancel")}
              </button>
            ) : null}
          </div>
        </form>
      </div>
    </div>
  );
}
