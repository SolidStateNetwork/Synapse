import React, { useEffect, useId, useRef, useState } from "react";
import { type TranslationKey, useI18n } from "../i18n";
import type {
  BlueprintCatalogEntry,
  BlueprintDeployBody,
  PlaybookSaveBody,
  PlaybookView,
  Stage6UpdateKind,
  UpdateCheckBody,
  UpdatePlanBody,
} from "../stage6Api";
import {
  EMPTY_PLAYBOOK_FORM,
  EMPTY_UPDATE_PLAN_FORM,
  STAGE6_BIND_ADDRESSES,
  STAGE6_CORS_POLICIES,
  STAGE6_SHA256_PATTERN,
  STAGE6_SLUG_PATTERN,
  STAGE6_UPDATE_KINDS,
  type Stage6BlueprintFormState,
  type Stage6PlaybookFormState,
  type Stage6UpdatePlanFormState,
  buildBlueprintDeployPayload,
  buildPlaybookSavePayload,
  buildUpdatePlanPayload,
  encodeUtf8ToBase64,
  isValidSha256,
  validateHttpsArtifactUrl,
} from "../stage6Helpers";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

export interface Stage6InputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

export function Stage6Input({
  id,
  label,
  mono = false,
  hint,
  ...rest
}: Stage6InputProps): React.ReactElement {
  const hintId = hint ? `${id}-hint` : undefined;
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <input
        id={id}
        className={mono ? "syn-input syn-mono" : "syn-input"}
        aria-describedby={hintId}
        {...rest}
      />
      {hint ? <p id={hintId} className="syn-subtitle">{hint}</p> : null}
    </div>
  );
}

export type AutomationPlaybookFormProps =
  | {
      mode: "create";
      defaultProjectId: string;
      busy: boolean;
      onSubmitCreate: (payload: PlaybookSaveBody & { id: string }) => Promise<boolean>;
      onCancel: () => void;
      editingPlaybook?: undefined;
      onSubmitUpdate?: undefined;
    }
  | {
      mode: "edit";
      defaultProjectId: string;
      editingPlaybook: PlaybookView;
      busy: boolean;
      onSubmitUpdate: (id: string, payload: PlaybookSaveBody) => Promise<boolean>;
      onCancel: () => void;
      onSubmitCreate?: undefined;
    };

function playbookToForm(pb: PlaybookView): Stage6PlaybookFormState {
  return {
    id: pb.id,
    projectId: pb.project_id,
    name: pb.name,
    cronExpr: pb.cron_expr,
    enabled: pb.enabled,
    stepsText: JSON.stringify(pb.steps, null, 2),
  };
}

export function AutomationPlaybookForm(props: AutomationPlaybookFormProps): React.ReactElement {
  const { mode, busy, defaultProjectId } = props;
  const focusTarget = mode === "edit" ? `edit:${props.editingPlaybook.id}` : "create";
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;
  const [form, setForm] = useState<Stage6PlaybookFormState>(() =>
    mode === "edit" ? playbookToForm(props.editingPlaybook) : { ...EMPTY_PLAYBOOK_FORM, projectId: defaultProjectId }
  );
  const [valError, setValError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedRef = useRef<string | null>(null);

  useEffect(() => {
    const region = regionRef.current;
    focusedRef.current = focusFormOnOpen(
      focusedRef.current,
      focusTarget,
      region
        ? { querySelector: (s) => region.querySelector<HTMLElement>(s), scrollIntoView: (o) => region.scrollIntoView(o) }
        : null,
      window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
  }, [focusTarget]);

  useEffect(() => {
    setForm(mode === "edit" ? playbookToForm(props.editingPlaybook) : { ...EMPTY_PLAYBOOK_FORM, projectId: defaultProjectId });
    setValError(null);
  }, [mode, props.editingPlaybook, defaultProjectId]);

  const update = <K extends keyof Stage6PlaybookFormState>(k: K, v: Stage6PlaybookFormState[K]): void => {
    setValError(null);
    setForm((prev) => ({ ...prev, [k]: v }));
  };

  return (
    <div
      ref={regionRef}
      className="syn-card"
      role="region"
      aria-labelledby={fid("pb-heading")}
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
        <h3 id={fid("pb-heading")} className="syn-title">
          {mode === "edit" ? t("stage6.pb_form_edit_title", { id: props.editingPlaybook.id }) : t("stage6.pb_form_create_title")}
        </h3>
        {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildPlaybookSavePayload(form);
            if (!built.ok) {
              setValError(built.errorKey);
              return;
            }
            if (mode === "create") {
              void props.onSubmitCreate(built.payload).then((ok) => {
                if (ok) setForm({ ...EMPTY_PLAYBOOK_FORM, projectId: defaultProjectId });
              });
            } else {
              void props.onSubmitUpdate(props.editingPlaybook.id, built.payload);
            }
          }}
        >
          <div className="syn-grid">
            {mode === "create" ? (
              <Stage6Input
                id={fid("pb-id")}
                name="stage6_playbook_id"
                label={t("stage6.pb_form_id")}
                mono
                required
                pattern={STAGE6_SLUG_PATTERN}
                maxLength={64}
                spellCheck={false}
                autoComplete="off"
                value={form.id}
                onChange={(ev) => update("id", ev.target.value)}
              />
            ) : null}
            <Stage6Input
              id="automation-playbook-form-name"
              name="stage6_playbook_name"
              label={t("stage6.pb_form_name")}
              required
              maxLength={120}
              autoComplete="off"
              value={form.name}
              onChange={(ev) => update("name", ev.target.value)}
            />
            <Stage6Input
              id={fid("pb-project")}
              name="stage6_playbook_project"
              label={t("stage6.pb_form_project")}
              mono
              pattern={STAGE6_SLUG_PATTERN}
              maxLength={64}
              spellCheck={false}
              autoComplete="off"
              value={form.projectId}
              onChange={(ev) => update("projectId", ev.target.value)}
            />
            <Stage6Input
              id={fid("pb-cron")}
              name="stage6_playbook_cron"
              label={t("stage6.pb_form_cron")}
              mono
              maxLength={64}
              placeholder="0 3 * * *"
              autoComplete="off"
              value={form.cronExpr}
              onChange={(ev) => update("cronExpr", ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("pb-steps")}>{t("stage6.pb_form_steps")}</label>
            <textarea
              id={fid("pb-steps")}
              name="stage6_playbook_steps"
              className="syn-input syn-mono"
              rows={8}
              required
              value={form.stepsText}
              onChange={(ev) => update("stepsText", ev.target.value)}
              aria-describedby={fid("pb-steps-hint")}
            />
            <p id={fid("pb-steps-hint")} className="syn-subtitle">{t("stage6.pb_form_steps_hint")}</p>
          </div>
          <div className="syn-field">
            <label className="syn-label">
              <input
                type="checkbox"
                name="stage6_playbook_enabled"
                checked={form.enabled}
                onChange={(ev) => update("enabled", ev.target.checked)}
              />{" "}
              {t("stage6.pb_form_enabled")}
            </label>
          </div>
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
              {busy ? t("stage6.action_saving") : mode === "edit" ? t("stage6.pb_form_submit_save") : t("stage6.pb_form_submit_create")}
            </button>
            <button className="syn-btn" type="button" disabled={busy} onClick={props.onCancel}>
              {t("stage6.action_cancel")}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export interface AutomationBlueprintDeployFormProps {
  catalog: BlueprintCatalogEntry[];
  defaultProjectId: string;
  selectedBlueprintId: string;
  busy: boolean;
  onDeploy: (blueprintId: string, body: BlueprintDeployBody) => Promise<boolean>;
  onCancel?: () => void;
}

export function AutomationBlueprintDeployForm({
  catalog,
  defaultProjectId,
  selectedBlueprintId,
  busy,
  onDeploy,
  onCancel,
}: AutomationBlueprintDeployFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;
  const firstEntry = catalog.find((c) => c.id === selectedBlueprintId) ?? catalog[0];
  const [form, setForm] = useState<Stage6BlueprintFormState>({
    blueprintId: firstEntry?.id ?? "",
    projectId: defaultProjectId,
    nodeId: "local-node",
    port: firstEntry ? String(firstEntry.default_port) : "",
    bindAddress: "127.0.0.1",
    corsPolicy: firstEntry?.cors_policy ?? "same-origin",
    approvalId: "",
  });
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => {
    const entry = catalog.find((c) => c.id === selectedBlueprintId);
    if (entry) {
      setForm((prev) => ({
        ...prev,
        blueprintId: entry.id,
        port: String(entry.default_port),
        corsPolicy: entry.cors_policy,
      }));
    }
  }, [selectedBlueprintId, catalog]);

  useEffect(() => {
    setForm((prev) => ({ ...prev, projectId: defaultProjectId }));
  }, [defaultProjectId]);

  useEffect(() => () => { setForm((prev) => ({ ...prev, approvalId: "" })); }, []);

  return (
    <section className="syn-card" aria-labelledby={fid("bp-form-heading")}>
      <div className="syn-stack">
        <h3 id={fid("bp-form-heading")} className="syn-title">{t("stage6.bp_form_title")}</h3>
        {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildBlueprintDeployPayload(form);
            if (!built.ok) {
              setValError(built.errorKey);
              return;
            }
            const bpId = form.blueprintId;
            setForm((prev) => ({ ...prev, approvalId: "" }));
            void onDeploy(bpId, built.payload);
          }}
        >
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("bp-id")}>{t("stage6.bp_form_select")}</label>
              <select
                id={fid("bp-id")}
                name="stage6_blueprint_id"
                className="syn-input"
                value={form.blueprintId}
                onChange={(ev) => {
                  const next = catalog.find((c) => c.id === ev.target.value);
                  setValError(null);
                  setForm((prev) => ({
                    ...prev,
                    blueprintId: ev.target.value,
                    port: next ? String(next.default_port) : prev.port,
                    corsPolicy: next ? next.cors_policy : prev.corsPolicy,
                  }));
                }}
              >
                {catalog.map((c) => <option key={c.id} value={c.id}>{c.id} — {c.name}</option>)}
              </select>
            </div>
            <Stage6Input id={fid("bp-proj")} name="stage6_blueprint_project" label={t("stage6.bp_form_project")} mono pattern={STAGE6_SLUG_PATTERN} maxLength={64} value={form.projectId} onChange={(e) => setForm((p) => ({ ...p, projectId: e.target.value }))} />
            <Stage6Input id={fid("bp-node")} name="stage6_blueprint_node" label={t("stage6.bp_form_node")} mono pattern={STAGE6_SLUG_PATTERN} maxLength={64} value={form.nodeId} onChange={(e) => setForm((p) => ({ ...p, nodeId: e.target.value }))} />
            <Stage6Input id={fid("bp-port")} name="stage6_blueprint_port" label={t("stage6.bp_form_port")} type="number" min={1024} max={65535} value={form.port} onChange={(e) => setForm((p) => ({ ...p, port: e.target.value }))} />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("bp-bind")}>{t("stage6.bp_form_bind")}</label>
              <select id={fid("bp-bind")} name="stage6_blueprint_bind" className="syn-input syn-mono" value={form.bindAddress} onChange={(e) => setForm((p) => ({ ...p, bindAddress: e.target.value }))}>
                {STAGE6_BIND_ADDRESSES.map((b) => <option key={b} value={b}>{b}</option>)}
              </select>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("bp-cors")}>{t("stage6.bp_form_cors")}</label>
              <select id={fid("bp-cors")} name="stage6_blueprint_cors" className="syn-input syn-mono" value={form.corsPolicy} onChange={(e) => setForm((p) => ({ ...p, corsPolicy: e.target.value }))}>
                {STAGE6_CORS_POLICIES.map((c) => <option key={c} value={c}>{c}</option>)}
              </select>
            </div>
            <Stage6Input id={fid("bp-apr")} name="stage6_blueprint_approval" label={t("stage6.bp_form_approval")} mono maxLength={128} autoComplete="off" value={form.approvalId} onChange={(e) => setForm((p) => ({ ...p, approvalId: e.target.value }))} />
          </div>
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary" type="submit" disabled={busy || !form.blueprintId}>{t("stage6.bp_form_submit")}</button>
            {onCancel ? <button className="syn-btn" type="button" disabled={busy} onClick={onCancel}>{t("stage6.action_cancel")}</button> : null}
          </div>
        </form>
      </div>
    </section>
  );
}

export interface AutomationUpdatePlanFormProps {
  defaultProjectId: string;
  busy: boolean;
  onPlan: (body: UpdatePlanBody) => Promise<boolean>;
  onCheck: (body: UpdateCheckBody) => Promise<void>;
}

export function AutomationUpdatePlanForm({
  defaultProjectId,
  busy,
  onPlan,
  onCheck,
}: AutomationUpdatePlanFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;
  const [form, setForm] = useState<Stage6UpdatePlanFormState>({ ...EMPTY_UPDATE_PLAN_FORM, projectId: defaultProjectId });
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => {
    setForm((prev) => ({ ...prev, projectId: defaultProjectId }));
  }, [defaultProjectId]);

  return (
    <section className="syn-card" aria-labelledby={fid("upd-form-heading")}>
      <div className="syn-stack">
        <h3 id={fid("upd-form-heading")} className="syn-title">{t("stage6.upd_form_title")}</h3>
        {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildUpdatePlanPayload(form);
            if (!built.ok) {
              setValError(built.errorKey);
              return;
            }
            void onPlan(built.payload).then((ok) => {
              if (ok) setForm({ ...EMPTY_UPDATE_PLAN_FORM, projectId: defaultProjectId });
            });
          }}
        >
          <div className="syn-grid">
            <Stage6Input id={fid("upd-id")} name="stage6_update_id" label={t("stage6.upd_form_id")} mono required pattern={STAGE6_SLUG_PATTERN} maxLength={64} value={form.id} onChange={(e) => { setValError(null); setForm((p) => ({ ...p, id: e.target.value })); }} />
            <Stage6Input id={fid("upd-proj")} name="stage6_update_project" label={t("stage6.upd_form_project")} mono pattern={STAGE6_SLUG_PATTERN} maxLength={64} value={form.projectId} onChange={(e) => setForm((p) => ({ ...p, projectId: e.target.value }))} />
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("upd-kind")}>{t("stage6.upd_form_kind")}</label>
              <select id={fid("upd-kind")} name="stage6_update_kind" className="syn-input" value={form.targetKind} onChange={(e) => setForm((p) => ({ ...p, targetKind: e.target.value as Stage6UpdateKind }))}>
                {STAGE6_UPDATE_KINDS.map((k) => <option key={k} value={k}>{k}</option>)}
              </select>
            </div>
            <Stage6Input id={fid("upd-ver")} name="stage6_update_version" label={t("stage6.upd_form_version")} mono required maxLength={64} value={form.targetVersion} onChange={(e) => setForm((p) => ({ ...p, targetVersion: e.target.value }))} />
            <Stage6Input id={fid("upd-nodes")} name="stage6_update_nodes" label={t("stage6.upd_form_nodes")} mono placeholder="node-1, node-2" value={form.targetNodesText} onChange={(e) => setForm((p) => ({ ...p, targetNodesText: e.target.value }))} />
            <Stage6Input id={fid("upd-canary")} name="stage6_update_canary" label={t("stage6.upd_form_canary")} mono pattern={STAGE6_SLUG_PATTERN} maxLength={64} value={form.canaryNodeId} onChange={(e) => setForm((p) => ({ ...p, canaryNodeId: e.target.value }))} />
            <Stage6Input id={fid("upd-url")} name="stage6_update_url" label={t("stage6.upd_form_url")} mono required placeholder="https://releases.example.com/synapse.tar.gz" value={form.artifactUrl} onChange={(e) => setForm((p) => ({ ...p, artifactUrl: e.target.value }))} />
            <Stage6Input id={fid("upd-sha")} name="stage6_update_sha" label={t("stage6.upd_form_sha")} mono required pattern={STAGE6_SHA256_PATTERN} maxLength={64} value={form.artifactSha256} onChange={(e) => setForm((p) => ({ ...p, artifactSha256: e.target.value }))} />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("upd-sig")}>{t("stage6.upd_form_sig")}</label>
            <textarea id={fid("upd-sig")} name="stage6_update_sig" className="syn-input syn-mono" rows={3} value={form.signature} onChange={(e) => setForm((p) => ({ ...p, signature: e.target.value }))} />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("upd-payload")}>{t("stage6.upd_form_payload")}</label>
            <textarea id={fid("upd-payload")} name="stage6_update_payload" className="syn-input syn-mono" rows={3} placeholder="sha256sum line or signed payload" value={form.payloadText} onChange={(e) => { setValError(null); setForm((p) => ({ ...p, payloadText: e.target.value })); }} />
          </div>
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>{t("stage6.upd_form_submit")}</button>
            <button
              className="syn-btn"
              type="button"
              disabled={busy}
              onClick={() => {
                if (!validateHttpsArtifactUrl(form.artifactUrl.trim())) { setValError("stage6.val_url"); return; }
                if (!isValidSha256(form.artifactSha256.trim())) { setValError("stage6.val_sha256"); return; }
                if (form.signature.trim() && !form.payloadText.trim()) { setValError("stage6.val_payload_required"); return; }
                setValError(null);
                const body: UpdateCheckBody = { artifact_url: form.artifactUrl.trim(), artifact_sha256: form.artifactSha256.trim() };
                if (form.signature.trim()) body.signature = form.signature.trim();
                if (form.payloadText.trim()) body.payload = encodeUtf8ToBase64(form.payloadText);
                void onCheck(body);
              }}
            >
              {t("stage6.upd_form_check")}
            </button>
          </div>
        </form>
      </div>
    </section>
  );
}
