import React, { useEffect, useId, useRef, useState } from "react";
import type {
  CreateStackRequest, StackAutonomyTier, StackDefinitionRecord, StackDeployRequest,
  StackRevisionRecord, StackRollbackRequest, StackSecretSetRequest,
  StackTierApprovalRequest, UpdateStackRequest,
} from "../stacksApi";
import {
  EMPTY_STACK_FORM, STACK_AUTONOMY_TIERS, STACK_ENV_KEY_PATTERN, STACK_SLUG_PATTERN,
  type StackFormState, buildCreateStackPayload, buildDeployStackPayload,
  buildRollbackStackPayload, buildStackSecretPayload, buildTierApprovalPayload,
  buildUpdateStackPayload, isActiveStackStatus, shortSha, validateNodeOrProjectSlug,
  validateStackFilename,
} from "../stacksHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

interface StackInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string; label: string; mono?: boolean; hint?: string;
}

function StackInput({ id, label, mono = false, hint, ...rest }: StackInputProps): React.ReactElement {
  const hintId = hint ? `${id}-hint` : undefined;
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <input id={id} className={mono ? "syn-input syn-mono" : "syn-input"} aria-describedby={hintId} {...rest} />
      {hint ? <p id={hintId} className="syn-subtitle">{hint}</p> : null}
    </div>
  );
}

export type StackDefinitionFormProps =
  | { mode: "create"; initial?: StackFormState; busy: boolean; onSubmitCreate: (payload: CreateStackRequest) => Promise<boolean>; onCancel?: () => void; editingStack?: undefined; onSubmitUpdate?: undefined }
  | { mode: "edit"; initial: StackFormState; editingStack: StackDefinitionRecord; busy: boolean; onSubmitUpdate: (id: string, payload: UpdateStackRequest) => Promise<boolean>; onCancel: () => void; onSubmitCreate?: undefined };

export function StackDefinitionForm(props: StackDefinitionFormProps): React.ReactElement {
  const { mode, busy } = props;
  const initial = props.initial ?? EMPTY_STACK_FORM;
  const focusTarget = mode === "edit" ? `edit:${props.editingStack.id}` : "create";
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<StackFormState>(initial);
  const [valError, setValError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedRef = useRef<string | null>(null);

  useEffect(() => {
    const region = regionRef.current;
    focusedRef.current = focusFormOnOpen(
      focusedRef.current, focusTarget,
      region ? { querySelector: (s) => region.querySelector<HTMLElement>(s), scrollIntoView: (o) => region.scrollIntoView(o) } : null,
      window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
  }, [focusTarget]);

  useEffect(() => { setForm(initial); setValError(null); }, [initial]);

  const fid = (suffix: string): string => `${uid}-${suffix}`;
  const fileCheck = validateStackFilename(form.filename);
  const update = <K extends keyof StackFormState>(key: K, value: StackFormState[K]): void => {
    setValError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  return (
    <div
      ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("def-heading")}
      onKeyDown={(ev) =>
        cancelFormOnEscape(
          { key: ev.key, defaultPrevented: ev.defaultPrevented, isComposing: ev.nativeEvent.isComposing, preventDefault: () => ev.preventDefault(), stopPropagation: () => ev.stopPropagation() },
          busy, props.onCancel
        )
      }
    >
      <div className="syn-stack">
        <h3 id={fid("def-heading")} className="syn-title">
          {mode === "create" ? t("stacks.form_create_title") : t("stacks.form_edit_title", { id: props.editingStack.id })}
        </h3>
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            if (mode === "create") {
              const built = buildCreateStackPayload(form);
              if (!built.ok) { setValError(built.errorKey); return; }
              setValError(null);
              void props.onSubmitCreate(built.payload).then((ok) => { if (ok) setForm(EMPTY_STACK_FORM); });
            } else {
              const built = buildUpdateStackPayload(form, props.editingStack);
              if (!built.ok) { setValError(built.errorKey); return; }
              setValError(null);
              void props.onSubmitUpdate(props.editingStack.id, built.payload);
            }
          }}
        >
          <div className="syn-grid">
            {mode === "create" ? (
              <>
                <StackInput id="stacks-form-id" name="stack_id" label={t("stacks.form_id_label")} mono required pattern={STACK_SLUG_PATTERN} spellCheck={false} autoComplete="off" value={form.id} onChange={(ev) => update("id", ev.target.value)} />
                <StackInput id="stacks-form-project" name="stack_project_id" label={t("stacks.form_project_label")} mono required pattern={STACK_SLUG_PATTERN} spellCheck={false} autoComplete="off" value={form.projectId} onChange={(ev) => update("projectId", ev.target.value)} />
                <StackInput id="stacks-form-node" name="stack_node_id" label={t("stacks.form_node_label")} mono required pattern={STACK_SLUG_PATTERN} spellCheck={false} autoComplete="off" value={form.nodeId} onChange={(ev) => update("nodeId", ev.target.value)} />
              </>
            ) : null}
            <StackInput id="stacks-form-name" name="stack_display_name" label={t("stacks.form_name_label")} required maxLength={120} autoComplete="off" value={form.name} onChange={(ev) => update("name", ev.target.value)} />
            <StackInput id="stacks-form-filename" name="stack_filename" label={t("stacks.form_filename_label")} mono autoComplete="off" spellCheck={false} value={form.filename} onChange={(ev) => update("filename", ev.target.value)} />
            <StackInput id={fid("repo-url")} name="stack_repo_url" label={t("stacks.form_repo_url_label")} mono maxLength={300} autoComplete="off" spellCheck={false} value={form.repoUrl} onChange={(ev) => update("repoUrl", ev.target.value)} />
            <StackInput id={fid("branch")} name="stack_branch" label={t("stacks.form_branch_label")} mono maxLength={120} autoComplete="off" spellCheck={false} value={form.branch} onChange={(ev) => update("branch", ev.target.value)} />
            <StackInput id={fid("compose-path")} name="stack_compose_path" label={t("stacks.form_compose_path_label")} mono autoComplete="off" spellCheck={false} value={form.composePath} onChange={(ev) => update("composePath", ev.target.value)} />
          </div>
          {fileCheck.ok && fileCheck.legacyHint ? (
            <div className="syn-alert syn-alert-warn" role="status">{t("stacks.form_legacy_filename_warn", { filename: fileCheck.value })}</div>
          ) : null}
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("policy")}>{t("stacks.form_policy_label")}</label>
              <textarea id={fid("policy")} name="stack_policy_json" className="syn-input syn-mono" rows={3} spellCheck={false} aria-describedby={fid("policy-hint")} value={form.policyJson} onChange={(ev) => update("policyJson", ev.target.value)} />
              <p id={fid("policy-hint")} className="syn-subtitle">{t("stacks.form_policy_hint")}</p>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("non-secret-env")}>{t("stacks.form_non_secret_env_label")}</label>
              <textarea id={fid("non-secret-env")} name="stack_non_secret_env" className="syn-input syn-mono" rows={3} spellCheck={false} aria-describedby={fid("non-secret-env-hint")} value={form.nonSecretEnvText} onChange={(ev) => update("nonSecretEnvText", ev.target.value)} />
              <p id={fid("non-secret-env-hint")} className="syn-subtitle">{t("stacks.form_non_secret_env_hint")}</p>
            </div>
          </div>
          {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
              {busy ? t("stacks.form_saving") : mode === "create" ? t("stacks.form_submit_create") : t("stacks.form_submit_save")}
            </button>
            {props.onCancel ? (
              <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={props.onCancel}>{t("stacks.form_cancel")}</button>
            ) : null}
          </div>
        </form>
      </div>
    </div>
  );
}

export interface StackSecretsAndWebhookSectionProps {
  stack: StackDefinitionRecord; moduleAvailable: boolean; busySecret: boolean; busyWebhook: boolean;
  rotatedToken: { stackId: string; plaintextToken: string; prefix: string } | null;
  secretNotice: string | null; webhookNotice: string | null;
  onSetSecret: (payload: StackSecretSetRequest) => Promise<boolean>;
  onDeleteSecret: (key: string) => Promise<void>;
  onRotateWebhook: () => Promise<void>;
  onDisableWebhook: () => Promise<void>;
  onDismissToken: () => void;
}

export function StackSecretsAndWebhookSection({
  stack, moduleAvailable, busySecret, busyWebhook, rotatedToken, secretNotice, webhookNotice,
  onSetSecret, onDeleteSecret, onRotateWebhook, onDisableWebhook, onDismissToken,
}: StackSecretsAndWebhookSectionProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [secretKey, setSecretKey] = useState("");
  const [secretValue, setSecretValue] = useState("");
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => { setSecretKey(""); setSecretValue(""); setValError(null); }, [stack.id]);
  useEffect(() => () => { setSecretValue(""); }, []);

  const activeToken = rotatedToken && rotatedToken.stackId === stack.id ? rotatedToken : null;
  const fid = (suffix: string): string => `${uid}-${suffix}`;

  return (
    <section className="syn-card" aria-labelledby="stacks-secrets-heading">
      <div className="syn-stack">
        <div>
          <h3 id="stacks-secrets-heading" className="syn-title">{t("stacks.secrets_title", { stack: stack.id })}</h3>
          <p className="syn-subtitle">{t("stacks.secrets_subtitle", { stack: stack.id })}</p>
        </div>
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildStackSecretPayload(secretKey, secretValue);
            setSecretValue("");
            if (!built.ok) { setValError(built.errorKey); return; }
            setValError(null);
            void onSetSecret(built.payload).then((ok) => { if (ok) setSecretKey(""); });
          }}
        >
          <div className="syn-grid">
            <StackInput id={fid("secret-key")} name="stack_secret_key" label={t("stacks.secret_key_label")} mono required pattern={STACK_ENV_KEY_PATTERN} spellCheck={false} autoComplete="off" value={secretKey} onChange={(ev) => { setValError(null); setSecretKey(ev.target.value); }} />
            <StackInput id={fid("secret-value")} name="stack_secret_value" label={t("stacks.secret_value_label")} hint={t("stacks.secret_value_hint")} mono type="password" autoComplete="new-password" required value={secretValue} onChange={(ev) => { setValError(null); setSecretValue(ev.target.value); }} />
          </div>
          {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
          {secretNotice ? <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">{secretNotice}</div> : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={!moduleAvailable || busySecret}>
              {busySecret ? t("stacks.secret_saving") : t("stacks.secret_save_submit")}
            </button>
          </div>
        </form>
        <div className="syn-stack">
          <div className="syn-label">{t("stacks.secret_keys_label")}</div>
          {stack.secret_keys.length === 0 ? (
            <p className="syn-subtitle">{t("stacks.secret_keys_empty")}</p>
          ) : (
            <div className="syn-actions">
              {stack.secret_keys.map((key) => (
                <button key={key} type="button" className="syn-btn syn-btn-sm syn-mono" disabled={!moduleAvailable || busySecret} onClick={() => void onDeleteSecret(key)}>
                  {t("stacks.secret_delete_button", { key })}
                </button>
              ))}
            </div>
          )}
        </div>
        <div className="syn-stack">
          <h4 className="syn-title">{t("stacks.webhook_heading")}</h4>
          <div className="syn-actions">
            <span className={`syn-badge ${stack.webhook_enabled ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>
              {stack.webhook_enabled ? t("stacks.webhook_status_on", { prefix: stack.webhook_key_prefix || "syn_whk_" }) : t("stacks.webhook_status_off")}
            </span>
            <button className="syn-btn syn-btn-sm" type="button" disabled={!moduleAvailable || busyWebhook} onClick={() => void onRotateWebhook()}>
              {busyWebhook ? t("stacks.webhook_rotating") : t("stacks.webhook_rotate_button")}
            </button>
            <button className="syn-btn syn-btn-sm" type="button" disabled={!moduleAvailable || busyWebhook || !stack.webhook_enabled} onClick={() => void onDisableWebhook()}>
              {busyWebhook ? t("stacks.webhook_disabling") : t("stacks.webhook_disable_button")}
            </button>
          </div>
          {webhookNotice ? <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">{webhookNotice}</div> : null}
          {activeToken ? (
            <div className="syn-stack" role="region" aria-live="polite">
              <div className="syn-alert syn-alert-warn">{t("stacks.webhook_once_warning", { stack: stack.id })}</div>
              <div className="syn-field">
                <div className="syn-label">{t("stacks.webhook_token_label")}</div>
                <pre className="syn-pre-wrap syn-mono syn-ref syn-project-id">{activeToken.plaintextToken}</pre>
              </div>
              <div className="syn-actions">
                <button className="syn-btn syn-btn-sm" type="button" onClick={onDismissToken}>{t("stacks.webhook_dismiss_button")}</button>
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </section>
  );
}

export interface StackDeployAndLifecycleSectionProps {
  stack: StackDefinitionRecord; revisions: StackRevisionRecord[]; moduleAvailable: boolean;
  dockerAvailable: boolean; busyAction: boolean; approvalResetSeq: number; lifecycleNotice: string | null;
  onDeploy: (payload: StackDeployRequest) => Promise<void>;
  onRedeploy: (payload: StackTierApprovalRequest) => Promise<void>;
  onRollback: (payload: StackRollbackRequest) => Promise<void>;
  onRefreshStatus: () => Promise<void>;
  onRequestRemove: (payload: StackTierApprovalRequest) => void;
}

export function StackDeployAndLifecycleSection({
  stack, revisions, moduleAvailable, dockerAvailable, busyAction, approvalResetSeq, lifecycleNotice,
  onDeploy, onRedeploy, onRollback, onRefreshStatus, onRequestRemove,
}: StackDeployAndLifecycleSectionProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [compose, setCompose] = useState("");
  const [autonomyTier, setAutonomyTier] = useState<string>("");
  const [approvalId, setApprovalId] = useState("");
  const [rollbackRevId, setRollbackRevId] = useState("");
  const [removeApprovalId, setRemoveApprovalId] = useState("");
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => { setRemoveApprovalId(""); setApprovalId(""); }, [approvalResetSeq, stack.id]);
  useEffect(() => { setCompose(""); setRollbackRevId(""); setValError(null); }, [stack.id]);
  useEffect(() => () => { setApprovalId(""); setRemoveApprovalId(""); }, []);

  const canMutateLive = moduleAvailable && dockerAvailable && !busyAction;
  const active = isActiveStackStatus(stack.current_status);
  const fid = (suffix: string): string => `${uid}-${suffix}`;

  return (
    <section className="syn-card" aria-labelledby="stacks-deploy-heading">
      <div className="syn-stack">
        <div>
          <h3 id="stacks-deploy-heading" className="syn-title">{t("stacks.deploy_title", { stack: stack.id })}</h3>
          <p className="syn-subtitle">{t("stacks.deploy_subtitle")}</p>
        </div>
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildDeployStackPayload({ compose, autonomyTier, approvalId });
            setApprovalId("");
            if (!built.ok) { setValError(built.errorKey); return; }
            setValError(null);
            void onDeploy(built.payload);
          }}
        >
          <div className="syn-field">
            <label className="syn-label" htmlFor="stacks-deploy-compose">{t("stacks.deploy_compose_label")}</label>
            <textarea id="stacks-deploy-compose" name="stack_deploy_compose" className="syn-input syn-mono" rows={5} spellCheck={false} value={compose} onChange={(ev) => { setValError(null); setCompose(ev.target.value); }} />
          </div>
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor="stacks-deploy-tier">{t("stacks.deploy_tier_label")}</label>
              <select id="stacks-deploy-tier" name="stack_deploy_tier" className="syn-input" value={autonomyTier} onChange={(ev) => { setValError(null); setAutonomyTier(ev.target.value); }}>
                <option value="">{t("stacks.tier_default")}</option>
                {STACK_AUTONOMY_TIERS.map((tier: StackAutonomyTier) => <option key={tier} value={tier}>{tier}</option>)}
              </select>
            </div>
            <StackInput id="stacks-deploy-approval-id" name="stack_deploy_approval_id" label={t("stacks.deploy_approval_label")} mono autoComplete="off" spellCheck={false} value={approvalId} onChange={(ev) => { setValError(null); setApprovalId(ev.target.value); }} />
          </div>
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={!canMutateLive}>
              {busyAction ? t("stacks.deploying") : t("stacks.deploy_submit")}
            </button>
            <button
              className="syn-btn syn-btn-sm" type="button" disabled={!canMutateLive || !stack.active_revision_id}
              onClick={() => {
                const built = buildTierApprovalPayload(autonomyTier, approvalId, false);
                setApprovalId("");
                if (!built.ok) { setValError(built.errorKey); return; }
                setValError(null);
                void onRedeploy(built.payload);
              }}
            >
              {busyAction ? t("stacks.redeploying") : t("stacks.redeploy_button")}
            </button>
            <button className="syn-btn syn-btn-sm" type="button" disabled={!moduleAvailable || busyAction} onClick={() => { setValError(null); void onRefreshStatus(); }}>
              {busyAction ? t("stacks.refreshing_status") : t("stacks.refresh_status_button")}
            </button>
          </div>
        </form>
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("rollback-rev")}>{t("stacks.rollback_revision_label")}</label>
            <select id={fid("rollback-rev")} name="stack_rollback_revision" className="syn-input" value={rollbackRevId} onChange={(ev) => { setValError(null); setRollbackRevId(ev.target.value); }}>
              <option value="">{t("stacks.rollback_select_placeholder")}</option>
              {revisions.map((rev) => <option key={rev.id} value={rev.id}>#{rev.revision_number} — {shortSha(rev.normalized_sha256, 8)}</option>)}
            </select>
            <div className="syn-actions">
              <button
                className="syn-btn syn-btn-sm" type="button" disabled={!canMutateLive || revisions.length === 0}
                onClick={() => {
                  const built = buildRollbackStackPayload({ revisionId: rollbackRevId, autonomyTier, approvalId });
                  setApprovalId("");
                  if (!built.ok) { setValError(built.errorKey); return; }
                  setValError(null);
                  void onRollback(built.payload);
                }}
              >
                {busyAction ? t("stacks.rolling_back") : t("stacks.rollback_button")}
              </button>
            </div>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="stacks-remove-approval-id">{t("stacks.remove_approval_label")}</label>
            <input id="stacks-remove-approval-id" name="stack_remove_approval_id" className="syn-input syn-mono" autoComplete="off" spellCheck={false} value={removeApprovalId} onChange={(ev) => { setValError(null); setRemoveApprovalId(ev.target.value); }} />
            <div className="syn-actions">
              <button
                id="stacks-remove-btn" className="syn-btn syn-btn-sm" type="button" disabled={!active || busyAction}
                onClick={() => {
                  const built = buildTierApprovalPayload("TIER_3_SUPERVISED", removeApprovalId, true);
                  if (!built.ok) { setValError(built.errorKey); return; }
                  setValError(null);
                  onRequestRemove(built.payload);
                }}
              >
                {busyAction ? t("stacks.removing") : t("stacks.remove_button")}
              </button>
            </div>
          </div>
        </div>
        {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
        {lifecycleNotice ? <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">{lifecycleNotice}</div> : null}
      </div>
    </section>
  );
}

export interface StackLegacyImportSectionProps { busy: boolean; notice: string | null; onImportLegacy: (projectId: string) => Promise<void> }

export function StackLegacyImportSection({ busy, notice, onImportLegacy }: StackLegacyImportSectionProps): React.ReactElement {
  const { t } = useI18n();
  const [projectId, setProjectId] = useState("");
  const [valError, setValError] = useState<TranslationKey | null>(null);
  return (
    <section className="syn-card" aria-labelledby="stacks-legacy-heading">
      <div className="syn-stack">
        <div>
          <h3 id="stacks-legacy-heading" className="syn-title">{t("stacks.legacy_title")}</h3>
          <p className="syn-subtitle">{t("stacks.legacy_subtitle")}</p>
        </div>
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const clean = validateNodeOrProjectSlug(projectId);
            if (!clean) { setValError("stacks.val_project_id"); return; }
            setValError(null);
            void onImportLegacy(clean);
          }}
        >
          <div className="syn-grid">
            <StackInput id="stacks-legacy-project" name="stack_legacy_project_id" label={t("stacks.legacy_project_label")} mono required pattern={STACK_SLUG_PATTERN} spellCheck={false} autoComplete="off" value={projectId} onChange={(ev) => { setValError(null); setProjectId(ev.target.value); }} />
          </div>
          {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
          {notice ? <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">{notice}</div> : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-sm" type="submit" disabled={busy}>{busy ? t("stacks.legacy_importing") : t("stacks.legacy_submit")}</button>
          </div>
        </form>
      </div>
    </section>
  );
}
