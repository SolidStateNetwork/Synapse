import React, { useEffect, useId, useRef, useState } from "react";
import type {
  ArchiveMetricKind,
  ArchivePolicyRecord,
  ArchiveWindowKind,
  CreateArchivePolicyRequest,
  UpdateArchivePolicyRequest,
} from "../archiveApi";
import {
  ARCHIVE_MAX_RETENTION_DAYS,
  ARCHIVE_METRIC_KINDS,
  ARCHIVE_MIN_RETENTION_DAYS,
  ARCHIVE_SLUG_PATTERN,
  ARCHIVE_WINDOW_KINDS,
  type ArchivePolicyFormState,
  EMPTY_ARCHIVE_POLICY_FORM,
  buildCreateArchivePolicyPayload,
  buildUpdateArchivePolicyPayload,
} from "../archiveHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

export interface ArchiveInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

export function ArchiveInput({
  id,
  label,
  mono = false,
  hint,
  ...rest
}: ArchiveInputProps): React.ReactElement {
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

export type ArchivePolicyFormProps =
  | {
      mode: "create";
      initial?: ArchivePolicyFormState;
      busy: boolean;
      onSubmitCreate: (payload: CreateArchivePolicyRequest) => Promise<boolean>;
      onCancel?: () => void;
      editingPolicy?: undefined;
      onSubmitUpdate?: undefined;
    }
  | {
      mode: "edit";
      initial: ArchivePolicyFormState;
      editingPolicy: ArchivePolicyRecord;
      busy: boolean;
      onSubmitUpdate: (id: string, payload: UpdateArchivePolicyRequest) => Promise<boolean>;
      onCancel: () => void;
      onSubmitCreate?: undefined;
    };

export function ArchivePolicyForm(props: ArchivePolicyFormProps): React.ReactElement {
  const { mode, busy } = props;
  const initial = props.initial ?? EMPTY_ARCHIVE_POLICY_FORM;
  const focusTarget = mode === "edit" ? `edit:${props.editingPolicy.id}` : "create";
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<ArchivePolicyFormState>(initial);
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
  const update = <K extends keyof ArchivePolicyFormState>(
    key: K,
    value: ArchivePolicyFormState[K]
  ): void => {
    setValError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  return (
    <div
      ref={regionRef}
      className="syn-card"
      role="region"
      aria-labelledby={fid("policy-heading")}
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
        <h3 id={fid("policy-heading")} className="syn-title">
          {mode === "edit"
            ? t("archive.policy_form_edit_title", { id: props.editingPolicy.id })
            : t("archive.policy_form_create_title")}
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
              const built = buildCreateArchivePolicyPayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              void props.onSubmitCreate(built.payload).then((ok) => {
                if (ok) setForm(EMPTY_ARCHIVE_POLICY_FORM);
              });
            } else {
              const built = buildUpdateArchivePolicyPayload(form);
              if (!built.ok) {
                setValError(built.errorKey);
                return;
              }
              void props.onSubmitUpdate(props.editingPolicy.id, built.payload);
            }
          }}
        >
          <div className="syn-grid">
            {mode === "create" ? (
              <>
                <ArchiveInput
                  id={fid("id")}
                  name="archive_policy_id"
                  label={t("archive.policy_form_id")}
                  mono
                  required
                  pattern={ARCHIVE_SLUG_PATTERN}
                  maxLength={64}
                  spellCheck={false}
                  autoComplete="off"
                  value={form.id}
                  onChange={(ev) => update("id", ev.target.value)}
                />
                <ArchiveInput
                  id={fid("tenant")}
                  name="archive_policy_tenant"
                  label={t("archive.policy_form_tenant")}
                  mono
                  pattern={ARCHIVE_SLUG_PATTERN}
                  maxLength={64}
                  spellCheck={false}
                  autoComplete="off"
                  value={form.tenantId}
                  onChange={(ev) => update("tenantId", ev.target.value)}
                />
                <ArchiveInput
                  id={fid("project")}
                  name="archive_policy_project"
                  label={t("archive.policy_form_project")}
                  mono
                  required
                  pattern={ARCHIVE_SLUG_PATTERN}
                  maxLength={64}
                  spellCheck={false}
                  autoComplete="off"
                  value={form.projectId}
                  onChange={(ev) => update("projectId", ev.target.value)}
                />
              </>
            ) : null}
            <ArchiveInput
              id="archive-policy-form-name"
              name="archive_policy_name"
              label={t("archive.policy_form_name")}
              required
              maxLength={120}
              autoComplete="off"
              value={form.name}
              onChange={(ev) => update("name", ev.target.value)}
            />
            <ArchiveInput
              id={fid("node")}
              name="archive_policy_node"
              label={t("archive.policy_form_node")}
              mono
              pattern={ARCHIVE_SLUG_PATTERN}
              maxLength={64}
              spellCheck={false}
              autoComplete="off"
              value={form.nodeId}
              onChange={(ev) => update("nodeId", ev.target.value)}
            />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("metric")}>
                {t("archive.policy_form_metric")}
              </label>
              <select
                id={fid("metric")}
                name="archive_policy_metric"
                className="syn-input"
                value={form.metricKind}
                onChange={(ev) => update("metricKind", ev.target.value as ArchiveMetricKind)}
              >
                {ARCHIVE_METRIC_KINDS.map((m) => (
                  <option key={m} value={m}>
                    {m}
                  </option>
                ))}
              </select>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("window")}>
                {t("archive.policy_form_window")}
              </label>
              <select
                id={fid("window")}
                name="archive_policy_window"
                className="syn-input"
                value={form.windowKind}
                onChange={(ev) => update("windowKind", ev.target.value as ArchiveWindowKind)}
              >
                {ARCHIVE_WINDOW_KINDS.map((w) => (
                  <option key={w} value={w}>
                    {w}
                  </option>
                ))}
              </select>
            </div>
            <ArchiveInput
              id={fid("retention")}
              name="archive_policy_retention"
              type="number"
              min={ARCHIVE_MIN_RETENTION_DAYS}
              max={ARCHIVE_MAX_RETENTION_DAYS}
              step={1}
              required
              label={t("archive.policy_form_retention")}
              value={form.retentionDays}
              onChange={(ev) => update("retentionDays", ev.target.value)}
            />
          </div>
          <div className="syn-stack">
            <label className="syn-checkbox-row" htmlFor={fid("enabled")}>
              <input
                id={fid("enabled")}
                name="archive_policy_enabled"
                type="checkbox"
                checked={form.enabled}
                onChange={(ev) => update("enabled", ev.target.checked)}
              />
              <span>{t("archive.policy_form_enabled")}</span>
            </label>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
                {busy
                  ? t("archive.form_saving")
                  : mode === "edit"
                    ? t("archive.policy_form_submit_save")
                    : t("archive.policy_form_submit_create")}
              </button>
              {props.onCancel ? (
                <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={props.onCancel}>
                  {t("archive.form_cancel")}
                </button>
              ) : null}
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}
