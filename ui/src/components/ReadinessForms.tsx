import React, { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n";
import type { CoreUpdateChannel } from "../readinessApi";
import {
  CORE_UPDATE_CHANNELS,
  parseOptionalInt,
  validateChannel,
  validateDayTarget,
  validateHealthzUrl,
  validateManifestOrHealthzUrl,
  validateRollbackReason,
  validateTimeoutMs,
} from "../readinessHelpers";
import { ConfirmModal } from "./ConfirmModal";

type ConfirmAction = "apply" | "rollback" | null;

export interface ReadinessFormsProps {
  allowLoopbackHttp: boolean;
  defaultChannel: CoreUpdateChannel;
  defaultShadowDays: number;
  defaultPanicShadowDays: number;
  defaultStandbyDays: number;
  busy: boolean;
  onCheck: (manifestUrl: string, channel: CoreUpdateChannel) => Promise<boolean>;
  onStage: (manifestUrl: string, channel: CoreUpdateChannel) => Promise<boolean>;
  onEvaluate: (input: {
    shadow_days?: number;
    panic_shadow_days?: number;
    standby_days?: number;
    persist: boolean;
  }) => Promise<boolean>;
  onApply: () => Promise<boolean>;
  onConfirm: (input: { healthz_url?: string; timeout_ms?: number }) => Promise<boolean>;
  onRollback: (reason: string) => Promise<boolean>;
}

export function ReadinessForms({
  allowLoopbackHttp,
  defaultChannel,
  defaultShadowDays,
  defaultPanicShadowDays,
  defaultStandbyDays,
  busy,
  onCheck,
  onStage,
  onEvaluate,
  onApply,
  onConfirm,
  onRollback,
}: ReadinessFormsProps): React.ReactElement {
  const { t } = useI18n();
  const [manifestUrl, setManifestUrl] = useState("");
  const [channel, setChannel] = useState<CoreUpdateChannel>(defaultChannel);
  const channelDirtyRef = useRef(false);
  const [stageError, setStageError] = useState<string | null>(null);

  const [shadowDays, setShadowDays] = useState(String(defaultShadowDays));
  const shadowDirtyRef = useRef(false);
  const [panicShadowDays, setPanicShadowDays] = useState(String(defaultPanicShadowDays));
  const panicDirtyRef = useRef(false);
  const [standbyDays, setStandbyDays] = useState(String(defaultStandbyDays));
  const standbyDirtyRef = useRef(false);
  const [persist, setPersist] = useState(true);
  const [evalError, setEvalError] = useState<string | null>(null);

  const [healthzUrl, setHealthzUrl] = useState("");
  const [timeoutMs, setTimeoutMs] = useState("");
  const [rollbackReason, setRollbackReason] = useState("");
  const [controlsError, setControlsError] = useState<string | null>(null);
  const [confirmAction, setConfirmAction] = useState<ConfirmAction>(null);

  useEffect(() => {
    if (!channelDirtyRef.current) setChannel(defaultChannel);
  }, [defaultChannel]);

  useEffect(() => {
    if (!shadowDirtyRef.current) setShadowDays(String(defaultShadowDays));
  }, [defaultShadowDays]);

  useEffect(() => {
    if (!panicDirtyRef.current) setPanicShadowDays(String(defaultPanicShadowDays));
  }, [defaultPanicShadowDays]);

  useEffect(() => {
    if (!standbyDirtyRef.current) setStandbyDays(String(defaultStandbyDays));
  }, [defaultStandbyDays]);

  function validateStageInput(): boolean {
    if (!validateManifestOrHealthzUrl(manifestUrl, allowLoopbackHttp)) {
      setStageError(t("readiness.val_url"));
      return false;
    }
    if (!validateChannel(channel)) {
      setStageError(t("readiness.val_channel"));
      return false;
    }
    setStageError(null);
    return true;
  }

  function handleCheck(): void {
    if (!validateStageInput()) return;
    void onCheck(manifestUrl.trim(), channel);
  }

  function handleStageSubmit(e: React.FormEvent): void {
    e.preventDefault();
    if (!validateStageInput()) return;
    void onStage(manifestUrl.trim(), channel);
  }

  function handleEvalSubmit(e: React.FormEvent): void {
    e.preventDefault();
    if (!validateDayTarget(shadowDays) || !validateDayTarget(panicShadowDays) || !validateDayTarget(standbyDays)) {
      setEvalError(t("readiness.val_days"));
      return;
    }
    setEvalError(null);
    void onEvaluate({
      shadow_days: parseOptionalInt(shadowDays),
      panic_shadow_days: parseOptionalInt(panicShadowDays),
      standby_days: parseOptionalInt(standbyDays),
      persist,
    });
  }

  function handleConfirmUpdate(): void {
    const cleanUrl = healthzUrl.trim();
    if (cleanUrl && !validateHealthzUrl(cleanUrl, allowLoopbackHttp)) {
      setControlsError(t("readiness.val_healthz_url"));
      return;
    }
    if (!validateTimeoutMs(timeoutMs)) {
      setControlsError(t("readiness.val_timeout"));
      return;
    }
    setControlsError(null);
    void onConfirm({
      healthz_url: cleanUrl || undefined,
      timeout_ms: parseOptionalInt(timeoutMs),
    });
  }

  function openRollbackModal(): void {
    if (!validateRollbackReason(rollbackReason)) {
      setControlsError(t("readiness.val_reason"));
      return;
    }
    setControlsError(null);
    setConfirmAction("rollback");
  }

  function closeModal(): void {
    if (confirmAction === "rollback") {
      setRollbackReason("");
    }
    setConfirmAction(null);
  }

  function handleModalConfirm(): void {
    if (confirmAction === "apply") {
      setConfirmAction(null);
      void onApply();
      return;
    }
    if (confirmAction === "rollback") {
      const entered = rollbackReason.trim();
      setRollbackReason("");
      setConfirmAction(null);
      void onRollback(entered);
    }
  }

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="readiness-stage-heading">
        <div className="syn-stack">
          <div>
            <h3 id="readiness-stage-heading" className="syn-title">{t("readiness.stage_title")}</h3>
            <p className="syn-subtitle">{t("readiness.stage_subtitle")}</p>
          </div>
          <form className="syn-stack" aria-labelledby="readiness-stage-heading" onSubmit={handleStageSubmit}>
            <div className="syn-grid">
              <div className="syn-field">
                <label className="syn-label" htmlFor="readiness-manifest-url">{t("readiness.stage_manifest_label")}</label>
                <input
                  id="readiness-manifest-url"
                  name="readiness_manifest_url"
                  type="url"
                  className="syn-input"
                  value={manifestUrl}
                  placeholder={t("readiness.stage_manifest_placeholder")}
                  onChange={(e) => setManifestUrl(e.target.value)}
                />
              </div>
              <div className="syn-field">
                <label className="syn-label" htmlFor="readiness-channel">{t("readiness.stage_channel_label")}</label>
                <select
                  id="readiness-channel"
                  name="readiness_channel"
                  className="syn-input"
                  value={channel}
                  onChange={(e) => {
                    const v = e.target.value;
                    if (validateChannel(v)) {
                      channelDirtyRef.current = true;
                      setChannel(v);
                    }
                  }}
                >
                  {CORE_UPDATE_CHANNELS.map((ch) => (
                    <option key={ch} value={ch}>
                      {ch === "stable" ? t("readiness.channel_stable") : ch === "beta" ? t("readiness.channel_beta") : t("readiness.channel_canary")}
                    </option>
                  ))}
                </select>
              </div>
            </div>
            <p className="syn-subtitle">
              {allowLoopbackHttp ? t("readiness.stage_loopback_hint") : t("readiness.stage_https_hint")}
            </p>
            {stageError ? <div className="syn-alert syn-alert-err" role="alert">{stageError}</div> : null}
            <div className="syn-actions">
              <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={handleCheck}>
                {busy ? t("readiness.stage_busy") : t("readiness.stage_check_btn")}
              </button>
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
                {busy ? t("readiness.stage_busy") : t("readiness.stage_stage_btn")}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="readiness-eval-heading">
        <div className="syn-stack">
          <div>
            <h3 id="readiness-eval-heading" className="syn-title">{t("readiness.eval_title")}</h3>
            <p className="syn-subtitle">{t("readiness.eval_subtitle")}</p>
          </div>
          <form className="syn-stack" aria-labelledby="readiness-eval-heading" onSubmit={handleEvalSubmit}>
            <div className="syn-grid">
              <div className="syn-field">
                <label className="syn-label" htmlFor="readiness-shadow-days">{t("readiness.eval_shadow_label")}</label>
                <input
                  id="readiness-shadow-days"
                  name="readiness_shadow_days"
                  type="number"
                  min={1}
                  max={3650}
                  step={1}
                  className="syn-input"
                  value={shadowDays}
                  onChange={(e) => {
                    shadowDirtyRef.current = true;
                    setShadowDays(e.target.value);
                  }}
                />
              </div>
              <div className="syn-field">
                <label className="syn-label" htmlFor="readiness-panic-shadow-days">{t("readiness.eval_panic_label")}</label>
                <input
                  id="readiness-panic-shadow-days"
                  name="readiness_panic_shadow_days"
                  type="number"
                  min={1}
                  max={3650}
                  step={1}
                  className="syn-input"
                  value={panicShadowDays}
                  onChange={(e) => {
                    panicDirtyRef.current = true;
                    setPanicShadowDays(e.target.value);
                  }}
                />
              </div>
              <div className="syn-field">
                <label className="syn-label" htmlFor="readiness-standby-days">{t("readiness.eval_standby_label")}</label>
                <input
                  id="readiness-standby-days"
                  name="readiness_standby_days"
                  type="number"
                  min={1}
                  max={3650}
                  step={1}
                  className="syn-input"
                  value={standbyDays}
                  onChange={(e) => {
                    standbyDirtyRef.current = true;
                    setStandbyDays(e.target.value);
                  }}
                />
              </div>
            </div>
            <label className="syn-checkbox-row" htmlFor="readiness-persist">
              <input
                id="readiness-persist"
                name="readiness_persist"
                type="checkbox"
                checked={persist}
                onChange={(e) => setPersist(e.target.checked)}
              />
              <span>{t("readiness.eval_persist_label")}</span>
            </label>
            {evalError ? <div className="syn-alert syn-alert-err" role="alert">{evalError}</div> : null}
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
                {busy ? t("readiness.eval_busy") : t("readiness.eval_submit_btn")}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="readiness-controls-heading">
        <div className="syn-stack">
          <div>
            <h3 id="readiness-controls-heading" className="syn-title">{t("readiness.controls_title")}</h3>
            <p className="syn-subtitle">{t("readiness.controls_subtitle")}</p>
          </div>
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor="readiness-healthz-url">{t("readiness.controls_healthz_label")}</label>
              <input
                id="readiness-healthz-url"
                name="readiness_healthz_url"
                type="url"
                className="syn-input"
                value={healthzUrl}
                placeholder={
                  allowLoopbackHttp
                    ? t("readiness.controls_healthz_placeholder")
                    : t("readiness.controls_healthz_placeholder_https")
                }
                onChange={(e) => setHealthzUrl(e.target.value)}
              />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor="readiness-timeout-ms">{t("readiness.controls_timeout_label")}</label>
              <input
                id="readiness-timeout-ms"
                name="readiness_timeout_ms"
                type="number"
                min={100}
                max={25000}
                step={1}
                className="syn-input"
                value={timeoutMs}
                onChange={(e) => setTimeoutMs(e.target.value)}
              />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor="readiness-rollback-reason">{t("readiness.controls_rollback_reason_label")}</label>
              <input
                id="readiness-rollback-reason"
                name="readiness_rollback_reason"
                type="text"
                maxLength={512}
                className="syn-input"
                value={rollbackReason}
                placeholder={t("readiness.controls_rollback_reason_placeholder")}
                onChange={(e) => setRollbackReason(e.target.value)}
              />
            </div>
          </div>
          {controlsError ? <div className="syn-alert syn-alert-err" role="alert">{controlsError}</div> : null}
          <div className="syn-actions">
            <button
              id="readiness-confirm-btn"
              className="syn-btn syn-btn-sm"
              type="button"
              disabled={busy}
              onClick={handleConfirmUpdate}
            >
              {t("readiness.controls_confirm_btn")}
            </button>
            <button
              id="readiness-apply-btn"
              className="syn-btn syn-btn-primary syn-btn-sm"
              type="button"
              disabled={busy}
              onClick={() => {
                setControlsError(null);
                setConfirmAction("apply");
              }}
            >
              {t("readiness.controls_apply_btn")}
            </button>
            <button
              id="readiness-rollback-btn"
              className="syn-btn syn-btn-sm"
              type="button"
              disabled={busy}
              onClick={openRollbackModal}
            >
              {t("readiness.controls_rollback_btn")}
            </button>
          </div>
        </div>
      </section>

      <ConfirmModal
        open={confirmAction !== null}
        title={confirmAction === "rollback" ? t("readiness.confirm_rollback_title") : t("readiness.confirm_apply_title")}
        description={confirmAction === "rollback" ? t("readiness.confirm_rollback_body") : t("readiness.confirm_apply_body")}
        confirmLabel={confirmAction === "rollback" ? t("readiness.confirm_rollback_accept") : t("readiness.confirm_apply_accept")}
        cancelLabel={t("readiness.confirm_cancel")}
        busy={busy}
        onConfirm={handleModalConfirm}
        onCancel={closeModal}
      />
    </div>
  );
}
