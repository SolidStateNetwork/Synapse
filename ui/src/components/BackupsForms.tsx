import React, { useEffect, useId, useRef, useState } from "react";
import type {
  BackupPolicyCreateRequest,
  BackupPolicyKind,
  BackupPolicyPatchRequest,
  BackupPolicyView,
} from "../backupsApi";
import {
  BACKUP_PBS_SLUG_PATTERN,
  BACKUP_POLICY_ID_PATTERN,
  BACKUP_POLICY_KINDS,
  EMPTY_BACKUP_POLICY_FORM,
  type BackupPolicyFormState,
  backupPolicyKindKey,
  buildBackupPolicyCreatePayload,
  buildBackupPolicyPatchPayload,
} from "../backupsHelpers";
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

export type BackupPolicyFormProps =
  | {
      mode: "create";
      initial?: BackupPolicyFormState;
      busy: boolean;
      onSubmitCreate: (payload: BackupPolicyCreateRequest) => Promise<boolean>;
      onCancel?: undefined;
      editingPolicy?: undefined;
      onSubmitPatch?: undefined;
    }
  | {
      mode: "edit";
      initial: BackupPolicyFormState;
      editingPolicy: BackupPolicyView;
      busy: boolean;
      onSubmitPatch: (id: string, payload: BackupPolicyPatchRequest) => Promise<boolean>;
      onCancel: () => void;
      onSubmitCreate?: undefined;
    };

export function BackupPolicyForm(props: BackupPolicyFormProps): React.ReactElement {
  const { mode, busy } = props;
  const initial = props.initial ?? EMPTY_BACKUP_POLICY_FORM;
  const editTarget = mode === "edit" ? props.editingPolicy.id : null;
  const activeKind: BackupPolicyKind = mode === "edit" ? props.editingPolicy.kind : EMPTY_BACKUP_POLICY_FORM.kind;

  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<BackupPolicyFormState>(initial);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedTarget = useRef<string | null>(null);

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
  const effectiveKind: BackupPolicyKind = mode === "edit" ? activeKind : form.kind;

  function update<K extends keyof BackupPolicyFormState>(
    key: K,
    value: BackupPolicyFormState[K]
  ): void {
    setValidationError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  return (
    <div ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("heading")}>
      <h4 id={fid("heading")} className="syn-title">
        {mode === "create"
          ? t("backups.policy_form_create_title")
          : t("backups.policy_form_edit_title", { id: editTarget ?? "" })}
      </h4>
      <div className="syn-alert syn-alert-warn">{t("backups.policy_form_privacy_notice")}</div>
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
            mode === "edit" ? props.onCancel : undefined
          )
        }
        onSubmit={(ev) => {
          ev.preventDefault();
          if (mode === "create") {
            const built = buildBackupPolicyCreatePayload(form);
            if (!built.ok) {
              setValidationError(built.errorKey);
              return;
            }
            setValidationError(null);
            void props.onSubmitCreate(built.payload).then((ok) => {
              if (ok) {
                setForm(EMPTY_BACKUP_POLICY_FORM);
              }
            });
            return;
          }
          const built = buildBackupPolicyPatchPayload(form, props.editingPolicy);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          setValidationError(null);
          void props.onSubmitPatch(props.editingPolicy.id, built.payload).then((ok) => {
            if (ok) {
              setForm((prev) => ({
                ...prev,
                pbsBaseUrl: "",
                pbsAuthId: "",
                pbsAuthSecret: "",
                clearPbsCredentials: false,
              }));
            }
          });
        }}
      >
        {/* Keep Policy ID (create) or Display Name (edit) as the first <input> for focusFormOnOpen. */}
        <div className="syn-grid">
          {mode === "create" ? (
            <FormInput
              id={fid("id")}
              name="backup_policy_id"
              label={t("backups.policy_form_id")}
              mono
              required
              pattern={BACKUP_POLICY_ID_PATTERN}
              spellCheck={false}
              autoComplete="off"
              value={form.id}
              onChange={(ev) => update("id", ev.target.value)}
            />
          ) : null}
          <FormInput
            id={fid("name")}
            name="backup_policy_name"
            label={t("backups.policy_form_name")}
            required
            maxLength={120}
            autoComplete="off"
            value={form.name}
            onChange={(ev) => update("name", ev.target.value)}
          />
          {mode === "create" ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("kind")}>
                {t("backups.policy_form_kind")}
              </label>
              <select
                id={fid("kind")}
                name="backup_policy_kind"
                className="syn-input"
                value={form.kind}
                onChange={(ev) => update("kind", ev.target.value as BackupPolicyKind)}
              >
                {BACKUP_POLICY_KINDS.map((kind) => (
                  <option key={kind} value={kind}>
                    {t(backupPolicyKindKey(kind))} ({kind})
                  </option>
                ))}
              </select>
            </div>
          ) : null}
          <FormInput
            id={fid("interval")}
            name="backup_policy_interval"
            label={t("backups.policy_form_interval")}
            type="number"
            min={60}
            max={31536000}
            required
            value={form.intervalS}
            onChange={(ev) => update("intervalS", ev.target.value)}
          />
          <FormInput
            id={fid("retain")}
            name="backup_policy_retain"
            label={t("backups.policy_form_retain")}
            type="number"
            min={1}
            max={10000}
            required
            value={form.retainCount}
            onChange={(ev) => update("retainCount", ev.target.value)}
          />
          {effectiveKind === "core_archive" ? (
            <FormInput
              id={fid("drill-interval")}
              name="backup_policy_drill_interval"
              label={t("backups.policy_form_drill_interval")}
              type="number"
              min={0}
              max={31536000}
              value={form.drillIntervalS}
              onChange={(ev) => update("drillIntervalS", ev.target.value)}
            />
          ) : (
            <>
              <FormInput
                id={fid("pbs-datastore")}
                name="backup_pbs_datastore"
                label={t("backups.policy_form_pbs_datastore")}
                mono
                required
                pattern={BACKUP_PBS_SLUG_PATTERN}
                spellCheck={false}
                autoComplete="off"
                value={form.pbsDatastore}
                onChange={(ev) => update("pbsDatastore", ev.target.value)}
              />
              <FormInput
                id={fid("pbs-node")}
                name="backup_pbs_node"
                label={t("backups.policy_form_pbs_node")}
                mono
                pattern={BACKUP_PBS_SLUG_PATTERN}
                spellCheck={false}
                autoComplete="off"
                value={form.pbsNode}
                onChange={(ev) => update("pbsNode", ev.target.value)}
              />
              <FormInput
                id={fid("pbs-stale")}
                name="backup_pbs_stale_hours"
                label={t("backups.policy_form_pbs_stale_hours")}
                type="number"
                min={1}
                max={87600}
                required
                value={form.pbsStaleHours}
                onChange={(ev) => update("pbsStaleHours", ev.target.value)}
              />
              <FormInput
                id={fid("pbs-timeout")}
                name="backup_pbs_timeout_ms"
                label={t("backups.policy_form_pbs_timeout_ms")}
                type="number"
                min={1000}
                max={30000}
                required
                value={form.pbsTimeoutMs}
                onChange={(ev) => update("pbsTimeoutMs", ev.target.value)}
              />
              <FormInput
                id={fid("pbs-url")}
                name="backup_pbs_base_url"
                label={t("backups.policy_form_pbs_base_url")}
                mono
                type="url"
                spellCheck={false}
                autoComplete="off"
                disabled={form.clearPbsCredentials}
                hint={mode === "edit" ? t("backups.policy_form_pbs_edit_hint") : undefined}
                value={form.pbsBaseUrl}
                onChange={(ev) => update("pbsBaseUrl", ev.target.value)}
              />
              <FormInput
                id={fid("pbs-auth-id")}
                name="backup_pbs_auth_id"
                label={t("backups.policy_form_pbs_auth_id")}
                mono
                spellCheck={false}
                autoComplete="off"
                disabled={form.clearPbsCredentials}
                hint={mode === "edit" ? t("backups.policy_form_pbs_edit_hint") : undefined}
                value={form.pbsAuthId}
                onChange={(ev) => update("pbsAuthId", ev.target.value)}
              />
              <FormInput
                id={fid("pbs-auth-secret")}
                name="backup_pbs_auth_secret"
                label={t("backups.policy_form_pbs_auth_secret")}
                mono
                type="password"
                autoComplete="new-password"
                disabled={form.clearPbsCredentials}
                hint={mode === "edit" ? t("backups.policy_form_pbs_edit_hint") : undefined}
                value={form.pbsAuthSecret}
                onChange={(ev) => update("pbsAuthSecret", ev.target.value)}
              />
            </>
          )}
        </div>

        <div className="syn-checkbox-row">
          <input
            id={fid("enabled")}
            name="backup_policy_enabled"
            type="checkbox"
            checked={form.enabled}
            onChange={(ev) => update("enabled", ev.target.checked)}
          />
          <label htmlFor={fid("enabled")}>{t("backups.policy_form_enabled")}</label>
        </div>

        {effectiveKind === "core_archive" ? (
          <div className="syn-checkbox-row">
            <input
              id={fid("include-lexicon")}
              name="backup_policy_include_lexicon"
              type="checkbox"
              checked={form.includeLexicon}
              onChange={(ev) => update("includeLexicon", ev.target.checked)}
            />
            <label htmlFor={fid("include-lexicon")}>{t("backups.policy_form_include_lexicon")}</label>
          </div>
        ) : null}

        {mode === "edit" && effectiveKind === "pbs_monitor" ? (
          <div className="syn-checkbox-row">
            <input
              id={fid("clear-creds")}
              name="backup_pbs_clear_creds"
              type="checkbox"
              checked={form.clearPbsCredentials}
              onChange={(ev) =>
                setForm((prev) => ({
                  ...prev,
                  clearPbsCredentials: ev.target.checked,
                  pbsBaseUrl: ev.target.checked ? "" : prev.pbsBaseUrl,
                  pbsAuthId: ev.target.checked ? "" : prev.pbsAuthId,
                  pbsAuthSecret: ev.target.checked ? "" : prev.pbsAuthSecret,
                }))
              }
            />
            <label htmlFor={fid("clear-creds")}>{t("backups.policy_form_clear_creds")}</label>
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
              ? t("backups.policy_form_saving")
              : mode === "create"
                ? t("backups.policy_form_submit_create")
                : t("backups.policy_form_submit_save")}
          </button>
          {mode === "edit" ? (
            <button className="syn-btn" type="button" disabled={busy} onClick={props.onCancel}>
              {t("backups.policy_form_cancel")}
            </button>
          ) : null}
        </div>
      </form>
    </div>
  );
}
