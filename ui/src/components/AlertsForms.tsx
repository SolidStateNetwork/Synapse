import React, { useEffect, useId, useRef, useState } from "react";
import { ALERT_CHANNELS, ALERT_SEVERITIES, type AlertChannelName, type AlertSeverity } from "../alertsApi";
import {
  EMPTY_ALERT_SILENCE_FORM,
  EMPTY_NTFY_CHANNEL_FORM,
  EMPTY_SMTP_CHANNEL_FORM,
  EMPTY_WEBHOOK_CHANNEL_FORM,
  type AlertRuleFormState,
  type AlertSilenceFormState,
  type NtfyChannelFormState,
  type SmtpChannelFormState,
  type WebhookChannelFormState,
  alertChannelLabelKey,
  alertSeverityKey,
  buildAlertChannelPayload,
  buildAlertRulePayload,
  buildAlertSilencePayload,
  defaultSilenceWindow,
} from "../alertsHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

interface FormInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
}

function FormInput({ id, label, mono = false, ...rest }: FormInputProps): React.ReactElement {
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <input id={id} className={mono ? "syn-input syn-mono" : "syn-input"} {...rest} />
    </div>
  );
}

export interface AlertRuleFormProps {
  mode: "create" | "edit";
  initial: AlertRuleFormState;
  busy: boolean;
  onSubmit: (payload: Record<string, unknown>, rawForm: AlertRuleFormState) => void;
  onCancel?: () => void;
}

export function AlertRuleForm({ mode, initial, busy, onSubmit, onCancel }: AlertRuleFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<AlertRuleFormState>(initial);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedTarget = useRef<string | null>(null);
  const editTarget = mode === "edit" ? initial.id : null;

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

  function update<K extends keyof AlertRuleFormState>(key: K, value: AlertRuleFormState[K]): void {
    setValidationError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  function toggleSeverity(sev: AlertSeverity): void {
    setValidationError(null);
    setForm((prev) => ({
      ...prev,
      severities: prev.severities.includes(sev) ? prev.severities.filter((s) => s !== sev) : [...prev.severities, sev],
    }));
  }

  function toggleChannel(ch: AlertChannelName): void {
    setValidationError(null);
    setForm((prev) => ({
      ...prev,
      channels: prev.channels.includes(ch) ? prev.channels.filter((c) => c !== ch) : [...prev.channels, ch],
    }));
  }

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <div ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">
        {mode === "create" ? t("alerts.rule_form_create_title") : t("alerts.rule_form_edit_title", { id: form.id })}
      </h3>
      <form
        aria-labelledby={fid("heading")}
        onKeyDown={(event) =>
          cancelFormOnEscape(
            {
              key: event.key,
              defaultPrevented: event.defaultPrevented,
              isComposing: event.nativeEvent.isComposing,
              preventDefault: () => event.preventDefault(),
              stopPropagation: () => event.stopPropagation(),
            },
            busy,
            onCancel
          )
        }
        onSubmit={(ev) => {
          ev.preventDefault();
          const built = buildAlertRulePayload(form, mode);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          onSubmit(built.payload, form);
        }}
      >
        <div className="syn-grid">
          {mode === "create" ? (
            <FormInput
              id={fid("id")} name="id" label={t("alerts.rule_form_id")} mono required
              pattern="[a-z0-9][a-z0-9\-]{1,47}" spellCheck={false} autoComplete="off"
              value={form.id} onChange={(ev) => update("id", ev.target.value)}
            />
          ) : null}
          <FormInput
            id={fid("name")} name="name" label={t("alerts.rule_form_name")} required maxLength={80}
            autoComplete="off" value={form.name} onChange={(ev) => update("name", ev.target.value)}
          />
          <FormInput
            id={fid("events")} name="event_types" label={t("alerts.rule_form_events")} mono required
            spellCheck={false} autoComplete="off" value={form.eventTypes}
            onChange={(ev) => update("eventTypes", ev.target.value)}
          />
          <FormInput
            id={fid("entity")} name="entity_filter" label={t("alerts.rule_form_entity")} mono maxLength={72}
            spellCheck={false} autoComplete="off" value={form.entityFilter}
            onChange={(ev) => update("entityFilter", ev.target.value)}
          />
        </div>

        <div className="syn-grid">
          <div className="syn-field" role="group" aria-labelledby={fid("sev-group")}>
            <span id={fid("sev-group")} className="syn-label">{t("alerts.rule_form_severities")}</span>
            <div className="syn-actions">
              {ALERT_SEVERITIES.map((sev) => (
                <div key={sev} className="syn-checkbox-row">
                  <input
                    id={fid(`sev-${sev}`)} type="checkbox" checked={form.severities.includes(sev)}
                    onChange={() => toggleSeverity(sev)}
                  />
                  <label htmlFor={fid(`sev-${sev}`)}>{t(alertSeverityKey(sev))}</label>
                </div>
              ))}
            </div>
          </div>

          <div className="syn-field" role="group" aria-labelledby={fid("ch-group")}>
            <span id={fid("ch-group")} className="syn-label">{t("alerts.rule_form_channels")}</span>
            <div className="syn-actions">
              {ALERT_CHANNELS.map((ch) => (
                <div key={ch} className="syn-checkbox-row">
                  <input
                    id={fid(`ch-${ch}`)} type="checkbox" checked={form.channels.includes(ch)}
                    onChange={() => toggleChannel(ch)}
                  />
                  <label htmlFor={fid(`ch-${ch}`)}>{t(alertChannelLabelKey(ch))}</label>
                </div>
              ))}
            </div>
          </div>
        </div>

        <div className="syn-field syn-checkbox-row">
          <input
            id={fid("quiet-enabled")} type="checkbox" checked={form.quietHoursEnabled}
            onChange={(ev) => update("quietHoursEnabled", ev.target.checked)}
          />
          <label htmlFor={fid("quiet-enabled")}>{t("alerts.rule_form_quiet_enabled")}</label>
        </div>

        {form.quietHoursEnabled ? (
          <div className="syn-grid">
            <FormInput
              id={fid("quiet-start")} label={t("alerts.rule_form_quiet_start")} mono required placeholder="22:00"
              value={form.quietStart} onChange={(ev) => update("quietStart", ev.target.value)}
            />
            <FormInput
              id={fid("quiet-end")} label={t("alerts.rule_form_quiet_end")} mono required placeholder="07:00"
              value={form.quietEnd} onChange={(ev) => update("quietEnd", ev.target.value)}
            />
            <div className="syn-field syn-checkbox-row">
              <input
                id={fid("quiet-bypass")} type="checkbox" checked={form.quietBypassCritical}
                onChange={(ev) => update("quietBypassCritical", ev.target.checked)}
              />
              <label htmlFor={fid("quiet-bypass")}>{t("alerts.rule_form_quiet_bypass")}</label>
            </div>
          </div>
        ) : null}

        <div className="syn-field syn-checkbox-row">
          <input
            id={fid("enabled")} type="checkbox" checked={form.enabled}
            onChange={(ev) => update("enabled", ev.target.checked)}
          />
          <label htmlFor={fid("enabled")}>{t("alerts.rule_form_enabled")}</label>
        </div>

        {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}

        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy
              ? t("alerts.form_saving")
              : mode === "create"
                ? t("alerts.rule_form_submit_create")
                : t("alerts.rule_form_submit_save")}
          </button>
          {onCancel ? (
            <button className="syn-btn" type="button" disabled={busy} onClick={onCancel}>
              {t("alerts.form_cancel")}
            </button>
          ) : null}
        </div>
      </form>
    </div>
  );
}

export interface AlertSilenceFormProps {
  busy: boolean;
  onSubmit: (payload: Record<string, unknown>) => Promise<boolean>;
}

export function AlertSilenceForm({ busy, onSubmit }: AlertSilenceFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<AlertSilenceFormState>(() => ({
    ...EMPTY_ALERT_SILENCE_FORM,
    ...defaultSilenceWindow(new Date(), 2),
  }));
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);

  function update<K extends keyof AlertSilenceFormState>(key: K, value: AlertSilenceFormState[K]): void {
    setValidationError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <section className="syn-card" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">{t("alerts.silence_form_title")}</h3>
      <form
        aria-labelledby={fid("heading")}
        onSubmit={(ev) => {
          ev.preventDefault();
          const built = buildAlertSilencePayload(form);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          void onSubmit(built.payload).then((ok) => {
            if (ok) setForm({ ...EMPTY_ALERT_SILENCE_FORM, ...defaultSilenceWindow(new Date(), 2) });
          });
        }}
      >
        <div className="syn-grid">
          <FormInput
            id={fid("id")} label={t("alerts.silence_form_id")} mono required
            pattern="[a-z0-9][a-z0-9\-]{1,47}" spellCheck={false} autoComplete="off"
            value={form.id} onChange={(ev) => update("id", ev.target.value)}
          />
          <FormInput
            id={fid("reason")} label={t("alerts.silence_form_reason")} required maxLength={160}
            autoComplete="off" value={form.reason} onChange={(ev) => update("reason", ev.target.value)}
          />
          <FormInput
            id={fid("starts")} label={t("alerts.silence_form_starts")} mono required spellCheck={false}
            value={form.startsAt} onChange={(ev) => update("startsAt", ev.target.value)}
          />
          <FormInput
            id={fid("ends")} label={t("alerts.silence_form_ends")} mono required spellCheck={false}
            value={form.endsAt} onChange={(ev) => update("endsAt", ev.target.value)}
          />
          <FormInput
            id={fid("rule-id")} label={t("alerts.silence_form_rule_id")} mono spellCheck={false} autoComplete="off"
            value={form.ruleId} onChange={(ev) => update("ruleId", ev.target.value)}
          />
          <FormInput
            id={fid("event-type")} label={t("alerts.silence_form_event_type")} mono spellCheck={false} autoComplete="off"
            value={form.eventType} onChange={(ev) => update("eventType", ev.target.value)}
          />
          <FormInput
            id={fid("node-id")} label={t("alerts.silence_form_node_id")} mono spellCheck={false} autoComplete="off"
            value={form.nodeId} onChange={(ev) => update("nodeId", ev.target.value)}
          />
          <FormInput
            id={fid("monitor-id")} label={t("alerts.silence_form_monitor_id")} mono spellCheck={false} autoComplete="off"
            value={form.monitorId} onChange={(ev) => update("monitorId", ev.target.value)}
          />
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("severity")}>{t("alerts.silence_form_severity")}</label>
            <select
              id={fid("severity")} className="syn-input" value={form.severity}
              onChange={(ev) => update("severity", ev.target.value as AlertSilenceFormState["severity"])}
            >
              <option value="">{t("alerts.silence_form_any_severity")}</option>
              {ALERT_SEVERITIES.map((sev) => (
                <option key={sev} value={sev}>{t(alertSeverityKey(sev))}</option>
              ))}
            </select>
          </div>
        </div>

        {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}

        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy ? t("alerts.form_saving") : t("alerts.silence_form_submit")}
          </button>
        </div>
      </form>
    </section>
  );
}

export interface AlertChannelConfigFormProps {
  selectedChannel: AlertChannelName;
  onSelectChannel: (channel: AlertChannelName) => void;
  focusSignal: number;
  busy: boolean;
  savedChannel: AlertChannelName | null;
  onSubmit: (channel: AlertChannelName, payload: Record<string, unknown>) => Promise<boolean>;
}

export function AlertChannelConfigForm({
  selectedChannel,
  onSelectChannel,
  focusSignal,
  busy,
  savedChannel,
  onSubmit,
}: AlertChannelConfigFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [ntfy, setNtfy] = useState<NtfyChannelFormState>(EMPTY_NTFY_CHANNEL_FORM);
  const [webhook, setWebhook] = useState<WebhookChannelFormState>(EMPTY_WEBHOOK_CHANNEL_FORM);
  const [smtp, setSmtp] = useState<SmtpChannelFormState>(EMPTY_SMTP_CHANNEL_FORM);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (focusSignal === 0 || !regionRef.current) return;
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    regionRef.current.querySelector<HTMLElement>("select, input")?.focus({ preventScroll: true });
    regionRef.current.scrollIntoView({ block: "start", behavior: reduced ? "auto" : "smooth" });
  }, [focusSignal]);

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <section ref={regionRef} className="syn-card" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">{t("alerts.channel_form_title")}</h3>
      <div className="syn-alert syn-alert-warn">{t("alerts.channel_form_notice")}</div>
      {savedChannel ? (
        <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
          {t("alerts.channel_saved_notice", { channel: savedChannel })}
        </div>
      ) : null}
      <form
        aria-labelledby={fid("heading")}
        onSubmit={(ev) => {
          ev.preventDefault();
          setValidationError(null);
          const built =
            selectedChannel === "ntfy"
              ? buildAlertChannelPayload("ntfy", ntfy)
              : selectedChannel === "webhook"
                ? buildAlertChannelPayload("webhook", webhook)
                : buildAlertChannelPayload("smtp", smtp);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          void onSubmit(selectedChannel, built.payload).then((ok) => {
            if (!ok) return;
            if (selectedChannel === "ntfy") setNtfy(EMPTY_NTFY_CHANNEL_FORM);
            else if (selectedChannel === "webhook") setWebhook(EMPTY_WEBHOOK_CHANNEL_FORM);
            else setSmtp(EMPTY_SMTP_CHANNEL_FORM);
          });
        }}
      >
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor={fid("channel")}>{t("alerts.channel_form_select")}</label>
            <select
              id={fid("channel")} className="syn-input" value={selectedChannel}
              onChange={(ev) => {
                setValidationError(null);
                onSelectChannel(ev.target.value as AlertChannelName);
              }}
            >
              {ALERT_CHANNELS.map((ch) => (
                <option key={ch} value={ch}>{t(alertChannelLabelKey(ch))} ({ch})</option>
              ))}
            </select>
          </div>

          {selectedChannel === "ntfy" ? (
            <>
              <FormInput
                id={fid("ntfy-url")} label={t("alerts.channel_form_url")} mono type="url" required
                spellCheck={false} autoComplete="off" value={ntfy.url}
                onChange={(ev) => { setValidationError(null); setNtfy((p) => ({ ...p, url: ev.target.value })); }}
              />
              <FormInput
                id={fid("ntfy-topic")} label={t("alerts.channel_form_topic")} mono spellCheck={false} autoComplete="off"
                value={ntfy.topic} onChange={(ev) => setNtfy((p) => ({ ...p, topic: ev.target.value }))}
              />
              <FormInput
                id={fid("ntfy-bearer")} label={t("alerts.channel_form_bearer")} mono type="password"
                autoComplete="new-password" value={ntfy.bearerToken}
                onChange={(ev) => setNtfy((p) => ({ ...p, bearerToken: ev.target.value }))}
              />
              <FormInput
                id={fid("ntfy-timeout")} label={t("alerts.channel_form_timeout")} type="number" min={1000} max={10000}
                value={ntfy.timeoutMs} onChange={(ev) => setNtfy((p) => ({ ...p, timeoutMs: ev.target.value }))}
              />
            </>
          ) : null}

          {selectedChannel === "webhook" ? (
            <>
              <FormInput
                id={fid("wh-url")} label={t("alerts.channel_form_url")} mono type="url" required
                spellCheck={false} autoComplete="off" value={webhook.url}
                onChange={(ev) => { setValidationError(null); setWebhook((p) => ({ ...p, url: ev.target.value })); }}
              />
              <FormInput
                id={fid("wh-secret")} label={t("alerts.channel_form_signing_secret")} mono type="password"
                autoComplete="new-password" value={webhook.signingSecret}
                onChange={(ev) => setWebhook((p) => ({ ...p, signingSecret: ev.target.value }))}
              />
              <FormInput
                id={fid("wh-timeout")} label={t("alerts.channel_form_timeout")} type="number" min={1000} max={10000}
                value={webhook.timeoutMs} onChange={(ev) => setWebhook((p) => ({ ...p, timeoutMs: ev.target.value }))}
              />
            </>
          ) : null}

          {selectedChannel === "smtp" ? (
            <>
              <FormInput
                id={fid("smtp-host")} label={t("alerts.channel_form_smtp_host")} mono required
                spellCheck={false} autoComplete="off" value={smtp.host}
                onChange={(ev) => setSmtp((p) => ({ ...p, host: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-port")} label={t("alerts.channel_form_smtp_port")} type="number" min={1} max={65535}
                value={smtp.port} onChange={(ev) => setSmtp((p) => ({ ...p, port: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-from")} label={t("alerts.channel_form_smtp_from")} mono type="email" required
                autoComplete="off" value={smtp.from}
                onChange={(ev) => setSmtp((p) => ({ ...p, from: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-to")} label={t("alerts.channel_form_smtp_to")} mono required autoComplete="off"
                value={smtp.to} onChange={(ev) => setSmtp((p) => ({ ...p, to: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-user")} label={t("alerts.channel_form_smtp_user")} mono autoComplete="off"
                value={smtp.username} onChange={(ev) => setSmtp((p) => ({ ...p, username: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-pass")} label={t("alerts.channel_form_smtp_pass")} mono type="password"
                autoComplete="new-password" value={smtp.password}
                onChange={(ev) => setSmtp((p) => ({ ...p, password: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-subject")} label={t("alerts.channel_form_smtp_subject")} autoComplete="off"
                value={smtp.subject} onChange={(ev) => setSmtp((p) => ({ ...p, subject: ev.target.value }))}
              />
              <FormInput
                id={fid("smtp-timeout")} label={t("alerts.channel_form_timeout")} type="number" min={1000} max={10000}
                value={smtp.timeoutMs} onChange={(ev) => setSmtp((p) => ({ ...p, timeoutMs: ev.target.value }))}
              />
              <div className="syn-field syn-checkbox-row">
                <input
                  id={fid("smtp-tls")} type="checkbox" checked={smtp.implicitTls}
                  onChange={(ev) => setSmtp((p) => ({ ...p, implicitTls: ev.target.checked }))}
                />
                <label htmlFor={fid("smtp-tls")}>{t("alerts.channel_form_smtp_tls")}</label>
              </div>
            </>
          ) : null}
        </div>

        {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}

        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy ? t("alerts.form_saving") : t("alerts.channel_form_submit")}
          </button>
        </div>
      </form>
    </section>
  );
}
