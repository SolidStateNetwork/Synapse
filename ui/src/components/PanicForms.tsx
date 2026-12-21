import React, { useEffect, useId, useState } from "react";
import type {
  DefconLevel, PanicBundleExportRequest, PanicDrillRunRequest, PanicStateRecord,
  PanicTOTPActivateRequest, PanicTOTPEnrollRequest, PanicTOTPEnrollment,
  PanicTransitionRequest, SealedBreakGlassBundle,
} from "../panicApi";
import {
  DEFCON_LEVELS, EMPTY_PANIC_TRANSITION_FORM, PANIC_NODE_SLUG_PATTERN,
  PANIC_TOTP_CODE_PATTERN, type PanicTransitionFormState, buildPanicBundleExportPayload,
  buildPanicDrillPayload, buildPanicTOTPActivatePayload, buildPanicTOTPEnrollPayload,
  buildPanicTransitionPayload, defconLevelLabelKey, normalizePanicNodeId, truncateHash,
} from "../panicHelpers";
import { type TranslationKey, useI18n } from "../i18n";

interface PanicInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

function PanicInput({ id, label, mono = false, hint, ...rest }: PanicInputProps): React.ReactElement {
  const hintId = hint ? `${id}-hint` : undefined;
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <input id={id} className={mono ? "syn-input syn-mono" : "syn-input"} aria-describedby={hintId} {...rest} />
      {hint ? <p id={hintId} className="syn-subtitle">{hint}</p> : null}
    </div>
  );
}

export interface PanicTOTPSectionProps {
  states: PanicStateRecord[];
  moduleAvailable: boolean;
  busyEnroll: boolean;
  busyActivate: boolean;
  pendingEnrollment: PanicTOTPEnrollment | null;
  activatedNode: string | null;
  onEnroll: (payload: PanicTOTPEnrollRequest) => Promise<boolean>;
  onActivate: (payload: PanicTOTPActivateRequest) => Promise<boolean>;
  onClearPending: () => void;
  onClearActivated: () => void;
}

export function PanicTOTPSection({
  states, moduleAvailable, busyEnroll, busyActivate, pendingEnrollment,
  activatedNode, onEnroll, onActivate, onClearPending, onClearActivated,
}: PanicTOTPSectionProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [enrollNodeId, setEnrollNodeId] = useState("global");
  const [currentCode, setCurrentCode] = useState("");
  const [activateCode, setActivateCode] = useState("");
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => () => {
    setCurrentCode("");
    setActivateCode("");
  }, []);

  const resolvedNode = normalizePanicNodeId(enrollNodeId);
  const totpConfigured = Boolean(
    resolvedNode && states.some((s) => s.node_id === resolvedNode && s.totp_configured)
  );
  const fid = (name: string): string => `${uid}-${name}`;

  function handleNodeChange(nextValue: string): void {
    setEnrollNodeId(nextValue);
    setCurrentCode("");
    setActivateCode("");
    setValError(null);
    onClearPending();
    onClearActivated();
  }

  return (
    <section className="syn-card" aria-labelledby="panic-totp-heading">
      <div className="syn-stack">
        <div>
          <h3 id="panic-totp-heading" className="syn-title">{t("panic.totp_card_title")}</h3>
          <p className="syn-subtitle">{t("panic.totp_card_subtitle")}</p>
        </div>

        <form
          aria-labelledby={fid("totp-form-heading")}
          onSubmit={(ev) => {
            ev.preventDefault();
            onClearActivated();
            const built = buildPanicTOTPEnrollPayload({ nodeId: enrollNodeId, currentCode, totpConfigured });
            setCurrentCode("");
            if (!built.ok) { setValError(built.errorKey); return; }
            setValError(null);
            void onEnroll(built.payload);
          }}
        >
          <h4 id={fid("totp-form-heading")} className="syn-title">{t("panic.totp_form_title")}</h4>
          <div className="syn-grid">
            <PanicInput
              id="panic-enroll-node" name="panic_enroll_node_id" label={t("panic.totp_node_label")}
              hint={t("panic.totp_node_hint")} mono pattern={PANIC_NODE_SLUG_PATTERN}
              spellCheck={false} autoComplete="off" value={enrollNodeId}
              onChange={(ev) => handleNodeChange(ev.target.value)}
            />
            <PanicInput
              id="panic-enroll-current-code" name="panic_enroll_current_code"
              label={t("panic.totp_current_code_label")} hint={t("panic.totp_current_code_hint")}
              mono type="text" inputMode="numeric" autoComplete="one-time-code"
              pattern={PANIC_TOTP_CODE_PATTERN} spellCheck={false} maxLength={8}
              required={totpConfigured} value={currentCode}
              onChange={(ev) => { setValError(null); setCurrentCode(ev.target.value); }}
            />
          </div>
          {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={!moduleAvailable || busyEnroll}>
              {busyEnroll ? t("panic.totp_enrolling") : t("panic.totp_enroll_submit")}
            </button>
          </div>
        </form>

        {activatedNode ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            {t("panic.totp_activated_notice", { node: activatedNode })}
          </div>
        ) : null}

        {pendingEnrollment ? (
          <div className="syn-stack" role="region" aria-live="polite">
            <div className="syn-alert syn-alert-warn">{t("panic.totp_once_warning", { node: pendingEnrollment.node_id })}</div>
            <div className="syn-field">
              <div className="syn-label">{t("panic.totp_secret_label")}</div>
              <pre className="syn-pre-wrap syn-mono syn-ref syn-project-id">{pendingEnrollment.secret_base32}</pre>
            </div>
            <div className="syn-field">
              <div className="syn-label">{t("panic.totp_uri_label")}</div>
              <pre className="syn-pre-wrap syn-mono syn-ref syn-project-id">{pendingEnrollment.otpauth_uri}</pre>
            </div>
            <form
              onSubmit={(ev) => {
                ev.preventDefault();
                const built = buildPanicTOTPActivatePayload({ nodeId: pendingEnrollment.node_id, code: activateCode });
                setActivateCode("");
                if (!built.ok) { setValError(built.errorKey); return; }
                setValError(null);
                void onActivate(built.payload);
              }}
            >
              <div className="syn-grid">
                <PanicInput
                  id="panic-totp-activate-code" name="panic_activate_code"
                  label={t("panic.totp_activate_code_label")} mono type="text"
                  inputMode="numeric" autoComplete="one-time-code" pattern={PANIC_TOTP_CODE_PATTERN}
                  spellCheck={false} maxLength={8} required value={activateCode}
                  onChange={(ev) => { setValError(null); setActivateCode(ev.target.value); }}
                />
              </div>
              <div className="syn-actions">
                <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={!moduleAvailable || busyActivate}>
                  {busyActivate ? t("panic.totp_activating") : t("panic.totp_activate_submit")}
                </button>
                <button
                  className="syn-btn syn-btn-sm" type="button"
                  onClick={() => { setActivateCode(""); setValError(null); onClearPending(); }}
                >
                  {t("panic.totp_dismiss_button")}
                </button>
              </div>
            </form>
          </div>
        ) : null}
      </div>
    </section>
  );
}

export interface PanicBundleAndDrillSectionProps {
  moduleAvailable: boolean;
  busyExport: boolean;
  busyDrill: boolean;
  exportedBundle: SealedBreakGlassBundle | null;
  drillNotice: { id: string; nodeId: string } | null;
  onExportBundle: (payload: PanicBundleExportRequest) => Promise<void>;
  onRunDrill: (payload: PanicDrillRunRequest) => Promise<void>;
  onDismissBundle: () => void;
  onDismissDrill: () => void;
}

export function PanicBundleAndDrillSection({
  moduleAvailable, busyExport, busyDrill, exportedBundle, drillNotice,
  onExportBundle, onRunDrill, onDismissBundle, onDismissDrill,
}: PanicBundleAndDrillSectionProps): React.ReactElement {
  const { t, formatDateTime } = useI18n();
  const uid = useId();
  const [nodeId, setNodeId] = useState("global");
  const [ttlHours, setTtlHours] = useState("168");
  const [valError, setValError] = useState<TranslationKey | null>(null);
  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <section className="syn-card" aria-labelledby="panic-bundle-heading">
      <div className="syn-stack">
        <div>
          <h3 id="panic-bundle-heading" className="syn-title">{t("panic.bundle_card_title")}</h3>
          <p className="syn-subtitle">{t("panic.bundle_card_subtitle")}</p>
        </div>

        <form
          aria-labelledby={fid("bundle-form-heading")}
          onSubmit={(ev) => {
            ev.preventDefault();
            onDismissDrill();
            const built = buildPanicBundleExportPayload({ nodeId, ttlHours });
            if (!built.ok) { setValError(built.errorKey); return; }
            setValError(null);
            void onExportBundle(built.payload);
          }}
        >
          <h4 id={fid("bundle-form-heading")} className="syn-title">{t("panic.bundle_form_title")}</h4>
          <div className="syn-grid">
            <PanicInput
              id={fid("bundle-node")} name="panic_bundle_node_id" label={t("panic.bundle_node_label")}
              mono pattern={PANIC_NODE_SLUG_PATTERN} spellCheck={false} autoComplete="off"
              value={nodeId} onChange={(ev) => { setValError(null); setNodeId(ev.target.value); }}
            />
            <PanicInput
              id={fid("bundle-ttl")} name="panic_bundle_ttl_hours" label={t("panic.bundle_ttl_label")}
              type="number" min={1} max={2160} value={ttlHours}
              onChange={(ev) => { setValError(null); setTtlHours(ev.target.value); }}
            />
          </div>
          {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={!moduleAvailable || busyExport}>
              {busyExport ? t("panic.bundle_exporting") : t("panic.bundle_export_submit")}
            </button>
            <button
              className="syn-btn syn-btn-sm" type="button" disabled={!moduleAvailable || busyDrill}
              onClick={() => {
                onDismissBundle();
                const built = buildPanicDrillPayload({ nodeId });
                if (!built.ok) { setValError(built.errorKey); return; }
                setValError(null);
                void onRunDrill(built.payload);
              }}
            >
              {busyDrill ? t("panic.drill_running") : t("panic.drill_run_submit")}
            </button>
          </div>
        </form>

        {exportedBundle ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            <div>
              {t("panic.bundle_exported_summary", {
                node: exportedBundle.node_id,
                keyId: exportedBundle.key_id,
                expiresAt: formatDateTime(exportedBundle.expires_at),
                sha256: truncateHash(exportedBundle.ciphertext_sha256, 12),
              })}
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-sm" type="button" onClick={onDismissBundle}>
                {t("panic.bundle_dismiss_button")}
              </button>
            </div>
          </div>
        ) : null}

        {drillNotice ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            {t("panic.drill_completed_notice", { id: drillNotice.id, node: drillNotice.nodeId })}
          </div>
        ) : null}
      </div>
    </section>
  );
}

export interface PanicTransitionFormProps {
  moduleAvailable: boolean;
  busy: boolean;
  totpResetSeq: number;
  onRequestConfirm: (payload: PanicTransitionRequest) => void;
}

export function PanicTransitionForm({
  moduleAvailable, busy, totpResetSeq, onRequestConfirm,
}: PanicTransitionFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<PanicTransitionFormState>(EMPTY_PANIC_TRANSITION_FORM);
  const [valError, setValError] = useState<TranslationKey | null>(null);
  const fid = (name: string): string => `${uid}-${name}`;

  useEffect(() => {
    setForm((prev) => ({ ...prev, totpCode: "" }));
  }, [totpResetSeq]);

  useEffect(() => () => {
    setForm((prev) => ({ ...prev, totpCode: "" }));
  }, []);

  function update<K extends keyof PanicTransitionFormState>(key: K, value: PanicTransitionFormState[K]): void {
    setValError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  return (
    <section className="syn-card" aria-labelledby="panic-transition-heading">
      <div className="syn-stack">
        <div>
          <h3 id="panic-transition-heading" className="syn-title">{t("panic.transition_card_title")}</h3>
          <p className="syn-subtitle">{t("panic.transition_card_subtitle")}</p>
        </div>

        <form
          aria-labelledby={fid("transition-form-heading")}
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildPanicTransitionPayload(form);
            if (!built.ok) { setValError(built.errorKey); return; }
            setValError(null);
            onRequestConfirm(built.payload);
          }}
        >
          <h4 id={fid("transition-form-heading")} className="syn-title">{t("panic.transition_form_title")}</h4>
          <div className="syn-grid">
            <PanicInput
              id="panic-transition-node" name="panic_transition_node_id" label={t("panic.transition_node_label")}
              mono pattern={PANIC_NODE_SLUG_PATTERN} spellCheck={false} autoComplete="off"
              value={form.nodeId} onChange={(ev) => update("nodeId", ev.target.value)}
            />
            <div className="syn-field">
              <label className="syn-label" htmlFor="panic-transition-target">{t("panic.transition_target_label")}</label>
              <select
                id="panic-transition-target" name="panic_transition_target_level" className="syn-input"
                value={form.targetLevel} onChange={(ev) => update("targetLevel", ev.target.value as DefconLevel)}
              >
                {DEFCON_LEVELS.map((lvl) => (
                  <option key={lvl} value={lvl}>{t(defconLevelLabelKey(lvl))}</option>
                ))}
              </select>
            </div>
            <PanicInput
              id="panic-transition-reason" name="panic_transition_reason" label={t("panic.transition_reason_label")}
              required maxLength={280} autoComplete="off" value={form.reason}
              onChange={(ev) => update("reason", ev.target.value)}
            />
            <PanicInput
              id="panic-transition-totp" name="panic_transition_totp_code" label={t("panic.transition_totp_label")}
              mono type="text" inputMode="numeric" autoComplete="one-time-code"
              pattern={PANIC_TOTP_CODE_PATTERN} spellCheck={false} maxLength={8}
              required value={form.totpCode} onChange={(ev) => update("totpCode", ev.target.value)}
            />
            <PanicInput
              id={fid("transition-project")} name="panic_transition_project_id"
              label={t("panic.transition_project_label")} mono pattern={PANIC_NODE_SLUG_PATTERN}
              spellCheck={false} autoComplete="off" value={form.projectId}
              onChange={(ev) => update("projectId", ev.target.value)}
            />
            <PanicInput
              id={fid("transition-ssh")} name="panic_transition_ssh_port"
              label={t("panic.transition_ssh_port_label")} type="number" min={1} max={65535}
              value={form.sshPort} onChange={(ev) => update("sshPort", ev.target.value)}
            />
            <PanicInput
              id={fid("transition-wg")} name="panic_transition_wg_port"
              label={t("panic.transition_wg_port_label")} type="number" min={1} max={65535}
              value={form.wireguardPort} onChange={(ev) => update("wireguardPort", ev.target.value)}
            />
            <PanicInput
              id={fid("transition-tunnel")} name="panic_transition_tunnel_port"
              label={t("panic.transition_tunnel_port_label")} type="number" min={1} max={65535}
              value={form.coreTunnelPort} onChange={(ev) => update("coreTunnelPort", ev.target.value)}
            />
            <PanicInput
              id={fid("transition-candidates")} name="panic_transition_candidate_ports"
              label={t("panic.transition_candidate_ports_label")} mono spellCheck={false}
              autoComplete="off" value={form.candidateAppPorts}
              onChange={(ev) => update("candidateAppPorts", ev.target.value)}
            />
            <PanicInput
              id={fid("transition-extra-shield")} name="panic_transition_extra_shield_ports"
              label={t("panic.transition_extra_shield_ports_label")} mono spellCheck={false}
              autoComplete="off" value={form.extraShieldPorts}
              onChange={(ev) => update("extraShieldPorts", ev.target.value)}
            />
          </div>
          {valError ? <div className="syn-alert syn-alert-err" role="alert">{t(valError)}</div> : null}
          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={!moduleAvailable || busy}>
              {busy ? t("panic.transition_submitting") : t("panic.transition_submit")}
            </button>
          </div>
        </form>
      </div>
    </section>
  );
}
