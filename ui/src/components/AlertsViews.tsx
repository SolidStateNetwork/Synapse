import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ALERT_CHANNELS, type AlertBriefing, type AlertBriefingCreateResponse, type AlertBriefingsResponse,
  type AlertChannelName, type AlertChannelsResponse, type AlertDeliveriesResponse, type AlertDelivery,
  type AlertIncident, type AlertIncidentsResponse, type AlertRule, type AlertSilence,
  type AlertSilencesResponse, type ChannelStatus,
} from "../alertsApi";
import {
  EMPTY_ALERT_RULE_FORM, alertChannelLabelKey, alertDeliveryErrorKey, alertDeliveryStatusKey,
  alertIncidentStateKey, alertRuleToForm, alertSeverityKey, badgeClassForAlertSeverity,
  badgeClassForBriefingSeverity, badgeClassForChannelConfigured, badgeClassForDeliveryStatus,
  badgeClassForIncidentState, countOpenAlertIncidents, formatSilenceMatcher,
} from "../alertsHelpers";
import { isModuleNotRunningError, requestApiV2 } from "../api";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { AlertChannelConfigForm, AlertRuleForm, AlertSilenceForm } from "./AlertsForms";
import { ConfirmModal } from "./ConfirmModal";

type PendingAlertDelete =
  | { kind: "rule"; rule: AlertRule }
  | { kind: "silence"; silence: AlertSilence }
  | { kind: "channel"; channel: AlertChannelName }
  | null;

const DEFAULT_CHANNELS: ChannelStatus[] = ALERT_CHANNELS.map((channel) => ({ channel, configured: false }));

export interface AlertsPanelProps {
  rules: AlertRule[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function AlertsPanel({
  rules, moduleAvailable, isAdmin, csrfToken, onReload, onError,
}: AlertsPanelProps): React.ReactElement {
  const { t, formatNumber, formatDateTime } = useI18n();
  const [silences, setSilences] = useState<AlertSilence[]>([]);
  const [channels, setChannels] = useState<ChannelStatus[]>(DEFAULT_CHANNELS);
  const [incidents, setIncidents] = useState<AlertIncident[]>([]);
  const [deliveries, setDeliveries] = useState<AlertDelivery[]>([]);
  const [briefings, setBriefings] = useState<AlertBriefing[]>([]);
  const [reloading, setReloading] = useState(false);
  const [generatingBriefing, setGeneratingBriefing] = useState(false);
  const [briefingNote, setBriefingNote] = useState<string | null>(null);
  const [moduleDown, setModuleDown] = useState(false);
  const [ackingId, setAckingId] = useState<number | null>(null);
  const [savingRule, setSavingRule] = useState(false);
  const [savingSilence, setSavingSilence] = useState(false);
  const [savingChannel, setSavingChannel] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [createRuleKey, setCreateRuleKey] = useState(0);
  const [editingRule, setEditingRule] = useState<AlertRule | null>(null);
  const [selectedChannel, setSelectedChannel] = useState<AlertChannelName>("webhook");
  const [channelFocusSeq, setChannelFocusSeq] = useState(0);
  const [savedChannel, setSavedChannel] = useState<AlertChannelName | null>(null);
  const [pendingDelete, setPendingDelete] = useState<PendingAlertDelete>(null);
  const editOpener = useRef<HTMLButtonElement | null>(null);
  const editingId = editingRule?.id ?? null;

  useEffect(() => {
    if (moduleAvailable) setModuleDown(false);
  }, [moduleAvailable]);

  useEffect(() => {
    if (editingId === null && editOpener.current) {
      restoreFormFocus(editOpener.current);
      editOpener.current = null;
    }
  }, [editingId]);

  const loadAlertsDetails = useCallback(async () => {
    const [silRes, chRes, incRes, delRes, brRes] = await Promise.allSettled([
      requestApiV2<AlertSilencesResponse>("/alerts/silences"),
      requestApiV2<AlertChannelsResponse>("/alerts/channels"),
      requestApiV2<AlertIncidentsResponse>("/alerts/incidents?limit=50"),
      requestApiV2<AlertDeliveriesResponse>("/alerts/deliveries?limit=50"),
      requestApiV2<AlertBriefingsResponse>("/alerts/briefings?limit=10"),
    ]);
    if (silRes.status === "fulfilled") setSilences(silRes.value.silences || []);
    else onError(silRes.reason);
    if (chRes.status === "fulfilled") setChannels(chRes.value.channels?.length ? chRes.value.channels : DEFAULT_CHANNELS);
    else onError(chRes.reason);
    if (incRes.status === "fulfilled") setIncidents(incRes.value.incidents || []);
    else onError(incRes.reason);
    if (delRes.status === "fulfilled") setDeliveries(delRes.value.deliveries || []);
    else onError(delRes.reason);
    if (brRes.status === "fulfilled") setBriefings(brRes.value.briefings || []);
    else onError(brRes.reason);
  }, [onError]);

  useEffect(() => {
    void loadAlertsDetails();
  }, [loadAlertsDetails, rules]);

  const openCount = useMemo(() => countOpenAlertIncidents(incidents), [incidents]);
  const editInitial = useMemo(
    () => (editingRule ? alertRuleToForm(editingRule) : EMPTY_ALERT_RULE_FORM),
    [editingRule]
  );
  const showModuleHint = moduleDown || !moduleAvailable;

  async function handleReloadAll(): Promise<void> {
    setReloading(true);
    onError(null);
    try {
      await Promise.all([onReload(), loadAlertsDetails()]);
    } finally {
      setReloading(false);
    }
  }

  async function handleGenerateBriefing(): Promise<void> {
    setGeneratingBriefing(true);
    setBriefingNote(null);
    onError(null);
    try {
      const res = await requestApiV2<AlertBriefingCreateResponse>("/alerts/briefings", {
        method: "POST",
        csrfToken,
        body: { window_hours: 24 },
      });
      setModuleDown(false);
      setBriefingNote(t("alerts.briefing_created", { window: formatNumber(res.briefing.window_hours) }));
      await loadAlertsDetails();
    } catch (err) {
      if (isModuleNotRunningError(err)) setModuleDown(true);
      else onError(err);
    } finally {
      setGeneratingBriefing(false);
    }
  }

  async function handleAcknowledge(incidentId: number): Promise<void> {
    setAckingId(incidentId);
    onError(null);
    try {
      await requestApiV2(`/alerts/incidents/${encodeURIComponent(String(incidentId))}/ack`, {
        method: "POST",
        csrfToken,
      });
      await loadAlertsDetails();
    } catch (err) {
      onError(err);
    } finally {
      setAckingId(null);
    }
  }

  async function handleSaveRule(payload: Record<string, unknown>, existing: AlertRule | null): Promise<void> {
    setSavingRule(true);
    onError(null);
    try {
      if (existing) {
        await requestApiV2(`/alerts/rules/${encodeURIComponent(existing.id)}`, {
          method: "PATCH",
          csrfToken,
          body: payload,
        });
        setEditingRule(null);
      } else {
        await requestApiV2("/alerts/rules", { method: "POST", csrfToken, body: payload });
        setCreateRuleKey((k) => k + 1);
      }
      await onReload();
    } catch (err) {
      onError(err);
    } finally {
      setSavingRule(false);
    }
  }

  async function handleCreateSilence(payload: Record<string, unknown>): Promise<boolean> {
    setSavingSilence(true);
    onError(null);
    try {
      await requestApiV2("/alerts/silences", { method: "POST", csrfToken, body: payload });
      await loadAlertsDetails();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingSilence(false);
    }
  }

  async function handleSaveChannel(channel: AlertChannelName, payload: Record<string, unknown>): Promise<boolean> {
    setSavingChannel(true);
    setSavedChannel(null);
    onError(null);
    try {
      await requestApiV2(`/alerts/channels/${encodeURIComponent(channel)}`, { method: "PUT", csrfToken, body: payload });
      setSavedChannel(channel);
      await loadAlertsDetails();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingChannel(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pendingDelete) return;
    setDeleting(true);
    onError(null);
    const target = pendingDelete;
    try {
      if (target.kind === "rule") {
        await requestApiV2(`/alerts/rules/${encodeURIComponent(target.rule.id)}`, { method: "DELETE", csrfToken });
        if (editingRule?.id === target.rule.id) {
          editOpener.current = null;
          setEditingRule(null);
        }
        setPendingDelete(null);
        await onReload();
      } else if (target.kind === "silence") {
        await requestApiV2(`/alerts/silences/${encodeURIComponent(target.silence.id)}`, { method: "DELETE", csrfToken });
        setPendingDelete(null);
        await loadAlertsDetails();
      } else {
        await requestApiV2(`/alerts/channels/${encodeURIComponent(target.channel)}`, { method: "DELETE", csrfToken });
        if (savedChannel === target.channel) setSavedChannel(null);
        setPendingDelete(null);
        await loadAlertsDetails();
      }
    } catch (err) {
      setPendingDelete(null);
      onError(err);
    } finally {
      setDeleting(false);
    }
  }

  const confirmDialogProps = useMemo(() => {
    if (!pendingDelete) return { title: "", description: "", confirmLabel: "" };
    if (pendingDelete.kind === "rule") {
      return {
        title: t("alerts.confirm_delete_rule_title"),
        description: t("alerts.confirm_delete_rule_body", { name: pendingDelete.rule.name, id: pendingDelete.rule.id }),
        confirmLabel: t("alerts.confirm_delete_rule_accept"),
      };
    }
    if (pendingDelete.kind === "silence") {
      return {
        title: t("alerts.confirm_delete_silence_title"),
        description: t("alerts.confirm_delete_silence_body", { id: pendingDelete.silence.id, reason: pendingDelete.silence.reason }),
        confirmLabel: t("alerts.confirm_delete_silence_accept"),
      };
    }
    return {
      title: t("alerts.confirm_delete_channel_title"),
      description: t("alerts.confirm_delete_channel_body", { channel: pendingDelete.channel }),
      confirmLabel: t("alerts.confirm_delete_channel_accept"),
    };
  }, [pendingDelete, t]);

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="alerts-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="alerts-heading" className="syn-title">{t("alerts.title")}</h2>
            <p className="syn-subtitle">{t("alerts.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">
              {t("alerts.count_badge", { open: formatNumber(openCount), rules: formatNumber(rules.length) })}
            </span>
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void handleReloadAll()}>
              {reloading ? t("alerts.refreshing") : t("alerts.refresh_button")}
            </button>
            {isAdmin ? (
              <button
                className="syn-btn syn-btn-sm syn-btn-primary" type="button"
                disabled={generatingBriefing || showModuleHint} onClick={() => void handleGenerateBriefing()}
              >
                {generatingBriefing ? t("alerts.generating_briefing") : t("alerts.generate_briefing")}
              </button>
            ) : null}
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("alerts.shadow_banner")}</div>
        {showModuleHint ? <div className="syn-alert" role="status">{t("alerts.module_unavailable")}</div> : null}
        {briefingNote ? <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">{briefingNote}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("alerts.operator_hint")}</p> : null}
      </section>

      <section className="syn-card" aria-labelledby="alerts-incidents-heading">
        <h3 id="alerts-incidents-heading" className="syn-title">{t("alerts.incidents_title")}</h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("alerts.incidents_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("alerts.col_incident")}</th><th scope="col">{t("alerts.col_severity")}</th>
                <th scope="col">{t("alerts.col_state")}</th><th scope="col">{t("alerts.col_timeline")}</th>
                <th scope="col">{t("alerts.col_actions")}</th>
              </tr>
            </thead>
            <tbody>
              {incidents.length === 0 ? (
                <tr><td colSpan={5}>{t("alerts.incidents_empty")}</td></tr>
              ) : (
                incidents.map((inc) => (
                  <tr key={inc.id}>
                    <td data-label={t("alerts.col_incident")}>
                      <strong>{inc.summary}</strong>
                      <p className="syn-subtitle">
                        <span className="syn-mono syn-ref syn-project-id">{inc.rule_id}</span>{" · "}
                        <span className="syn-mono syn-ref syn-project-id">{inc.entity_id}</span>{" · "}
                        {t("alerts.incident_step", { step: formatNumber(inc.step) })}
                      </p>
                    </td>
                    <td data-label={t("alerts.col_severity")}>
                      <span className={`${badgeClassForAlertSeverity(inc.severity)} syn-nowrap`}>{t(alertSeverityKey(inc.severity))}</span>
                    </td>
                    <td data-label={t("alerts.col_state")}>
                      <span className={`${badgeClassForIncidentState(inc.state)} syn-nowrap`}>{t(alertIncidentStateKey(inc.state))}</span>
                    </td>
                    <td data-label={t("alerts.col_timeline")}>
                      <div>{t("alerts.incident_opened", { time: formatDateTime(inc.opened_at) })}</div>
                      {inc.acknowledged_at ? (
                        <div className="syn-subtitle">{t("alerts.incident_acked_at", { time: formatDateTime(inc.acknowledged_at) })}</div>
                      ) : null}
                      {inc.resolved_at ? (
                        <div className="syn-subtitle">{t("alerts.incident_resolved_at", { time: formatDateTime(inc.resolved_at) })}</div>
                      ) : null}
                    </td>
                    <td data-label={t("alerts.col_actions")}>
                      {inc.state === "open" ? (
                        <button
                          className="syn-btn syn-btn-sm" type="button" disabled={ackingId === inc.id}
                          onClick={() => void handleAcknowledge(inc.id)}
                        >
                          {ackingId === inc.id ? t("alerts.action_acking") : t("alerts.action_ack")}
                        </button>
                      ) : ("—")}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="alerts-rules-heading">
        <h3 id="alerts-rules-heading" className="syn-title">{t("alerts.rules_title")}</h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("alerts.rules_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("alerts.col_rule")}</th><th scope="col">{t("alerts.col_state")}</th>
                <th scope="col">{t("alerts.col_events")}</th><th scope="col">{t("alerts.col_channels")}</th>
                {isAdmin ? <th scope="col">{t("alerts.col_actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {rules.length === 0 ? (
                <tr><td colSpan={isAdmin ? 5 : 4}>{t("alerts.rules_empty")}</td></tr>
              ) : (
                rules.map((r) => (
                  <tr key={r.id}>
                    <td data-label={t("alerts.col_rule")}>
                      <strong>{r.name}</strong>
                      <p className="syn-subtitle"><span className="syn-mono syn-ref syn-project-id">{r.id}</span></p>
                    </td>
                    <td data-label={t("alerts.col_state")}>
                      <span className={`${r.enabled ? "syn-badge syn-badge-ok" : "syn-badge"} syn-nowrap`}>
                        {r.enabled ? t("alerts.rule_enabled") : t("alerts.rule_disabled")}
                      </span>
                    </td>
                    <td data-label={t("alerts.col_events")}>
                      <div className="syn-mono syn-ref syn-project-id">{r.event_types.join(", ")}</div>
                      <p className="syn-subtitle">
                        {r.severities.length > 0 ? r.severities.map((s) => t(alertSeverityKey(s))).join(", ") : t("alerts.rule_all_severities")}
                        {r.entity_filter ? ` · ${r.entity_filter}` : ""}
                      </p>
                    </td>
                    <td data-label={t("alerts.col_channels")}>
                      <div>{r.channels.length > 0 ? r.channels.join(", ") : t("alerts.rule_no_channels")}</div>
                      {r.quiet_hours ? (
                        <p className="syn-subtitle">{t("alerts.rule_quiet_window", { start: r.quiet_hours.start, end: r.quiet_hours.end })}</p>
                      ) : null}
                    </td>
                    {isAdmin ? (
                      <td data-label={t("alerts.col_actions")}>
                        <div className="syn-actions">
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            onClick={(event) => { editOpener.current = event.currentTarget; setEditingRule(r); }}
                          >
                            {t("alerts.action_edit")}
                          </button>
                          <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "rule", rule: r })}>
                            {t("alerts.action_delete")}
                          </button>
                        </div>
                      </td>
                    ) : null}
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="alerts-silences-heading">
        <h3 id="alerts-silences-heading" className="syn-title">{t("alerts.silences_title")}</h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("alerts.silences_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("alerts.col_silence")}</th><th scope="col">{t("alerts.col_matcher")}</th>
                <th scope="col">{t("alerts.col_window")}</th>{isAdmin ? <th scope="col">{t("alerts.col_actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {silences.length === 0 ? (
                <tr><td colSpan={isAdmin ? 4 : 3}>{t("alerts.silences_empty")}</td></tr>
              ) : (
                silences.map((s) => (
                  <tr key={s.id}>
                    <td data-label={t("alerts.col_silence")}>
                      <strong>{s.reason}</strong>
                      <p className="syn-subtitle">
                        <span className="syn-mono syn-ref syn-project-id">{s.id}</span>{" · "}
                        {t("alerts.silence_by", { actor: s.created_by })}
                      </p>
                    </td>
                    <td data-label={t("alerts.col_matcher")}>
                      <span className="syn-mono syn-ref syn-project-id">{formatSilenceMatcher(s.matcher)}</span>
                    </td>
                    <td data-label={t("alerts.col_window")}>
                      {t("alerts.silence_window_range", { start: formatDateTime(s.starts_at), end: formatDateTime(s.ends_at) })}
                    </td>
                    {isAdmin ? (
                      <td data-label={t("alerts.col_actions")}>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "silence", silence: s })}>
                          {t("alerts.action_delete")}
                        </button>
                      </td>
                    ) : null}
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="alerts-channels-heading">
        <div className="syn-section-head">
          <div>
            <h3 id="alerts-channels-heading" className="syn-title">{t("alerts.channels_title")}</h3>
            <p className="syn-subtitle">{t("alerts.channels_subtitle")}</p>
          </div>
        </div>
        <ul className="syn-widget-grid">
          {channels.map((ch) => (
            <li key={ch.channel} className="syn-widget-tile">
              <div className="syn-widget-head">
                <h4 className="syn-widget-title">{t(alertChannelLabelKey(ch.channel))}</h4>
                <span className={`${badgeClassForChannelConfigured(ch.configured)} syn-nowrap`}>
                  {ch.configured ? t("alerts.channel_configured") : t("alerts.channel_unconfigured")}
                </span>
              </div>
              <div className="syn-widget-meta">
                <span className="syn-mono syn-ref syn-project-id">{ch.channel}</span>
                {ch.updated_at ? <span>{t("alerts.channel_updated", { time: formatDateTime(ch.updated_at) })}</span> : null}
              </div>
              {isAdmin ? (
                <div className="syn-actions">
                  <button
                    className="syn-btn syn-btn-sm" type="button"
                    onClick={() => { setSelectedChannel(ch.channel); setChannelFocusSeq((n) => n + 1); }}
                  >
                    {t("alerts.channel_action_configure")}
                  </button>
                  {ch.configured ? (
                    <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "channel", channel: ch.channel })}>
                      {t("alerts.channel_action_clear")}
                    </button>
                  ) : null}
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      </section>

      <section className="syn-card" aria-labelledby="alerts-deliveries-heading">
        <h3 id="alerts-deliveries-heading" className="syn-title">{t("alerts.deliveries_title")}</h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("alerts.deliveries_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("alerts.col_timestamp")}</th><th scope="col">{t("alerts.col_channel")}</th>
                <th scope="col">{t("alerts.col_dedup")}</th><th scope="col">{t("alerts.col_outcome")}</th>
              </tr>
            </thead>
            <tbody>
              {deliveries.length === 0 ? (
                <tr><td colSpan={4}>{t("alerts.deliveries_empty")}</td></tr>
              ) : (
                deliveries.map((d) => {
                  const errKey = alertDeliveryErrorKey(d.error_class);
                  return (
                    <tr key={d.id}>
                      <td className="syn-mono syn-nowrap" data-label={t("alerts.col_timestamp")}>{formatDateTime(d.attempted_at)}</td>
                      <td data-label={t("alerts.col_channel")}><span className="syn-mono syn-ref syn-project-id">{d.channel}</span></td>
                      <td data-label={t("alerts.col_dedup")}><span className="syn-mono syn-ref syn-project-id">{d.dedup_key}</span></td>
                      <td data-label={t("alerts.col_outcome")}>
                        <div className="syn-actions">
                          <span className={`${badgeClassForDeliveryStatus(d.status)} syn-nowrap`}>{t(alertDeliveryStatusKey(d.status))}</span>
                          {d.status_code > 0 ? <span className="syn-subtitle">{t("alerts.delivery_http_code", { code: d.status_code })}</span> : null}
                          {errKey ? <span className="syn-subtitle">{t(errKey)}</span> : null}
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="alerts-briefings-heading">
        <h3 id="alerts-briefings-heading" className="syn-title">{t("alerts.briefings_title")}</h3>
        {briefings.length === 0 ? (
          <p className="syn-subtitle">{t("alerts.briefings_empty")}</p>
        ) : (
          <div className="syn-stack">
            {briefings.map((b) => (
              <article key={b.id} className="syn-widget-tile">
                <div className="syn-widget-head">
                  <strong>{b.subject}</strong>
                  <div className="syn-actions">
                    <span className={`${badgeClassForBriefingSeverity(b.severity)} syn-nowrap`}>{t(alertSeverityKey(b.severity))}</span>
                    <span className={`${b.delivered ? "syn-badge syn-badge-ok" : "syn-badge"} syn-nowrap`}>
                      {b.delivered ? t("alerts.briefing_delivered") : t("alerts.briefing_stored_only")}
                    </span>
                  </div>
                </div>
                <div className="syn-widget-meta">
                  <span>{formatDateTime(b.generated_at)}</span>
                  <span className="syn-mono syn-ref syn-project-id">
                    {t("alerts.briefing_meta", { window: formatNumber(b.window_hours), hash: b.content_hash.slice(0, 12) })}
                  </span>
                </div>
                <pre className="syn-pre-wrap">{b.text_body}</pre>
              </article>
            ))}
          </div>
        )}
      </section>

      {isAdmin && editingRule ? (
        <AlertRuleForm
          mode="edit" initial={editInitial} busy={savingRule}
          onSubmit={(payload) => void handleSaveRule(payload, editingRule)}
          onCancel={() => setEditingRule(null)}
        />
      ) : null}
      {isAdmin && !editingRule ? (
        <AlertRuleForm
          key={createRuleKey} mode="create" initial={EMPTY_ALERT_RULE_FORM} busy={savingRule}
          onSubmit={(payload) => void handleSaveRule(payload, null)}
        />
      ) : null}
      {isAdmin ? <AlertSilenceForm busy={savingSilence} onSubmit={handleCreateSilence} /> : null}
      {isAdmin ? (
        <AlertChannelConfigForm
          selectedChannel={selectedChannel} onSelectChannel={setSelectedChannel}
          focusSignal={channelFocusSeq} busy={savingChannel} savedChannel={savedChannel}
          onSubmit={handleSaveChannel}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null} title={confirmDialogProps.title} description={confirmDialogProps.description}
        confirmLabel={confirmDialogProps.confirmLabel} cancelLabel={t("alerts.confirm_cancel")} busy={deleting}
        onConfirm={() => void handleConfirmDelete()} onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
