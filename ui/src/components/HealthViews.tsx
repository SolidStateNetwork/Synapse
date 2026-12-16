import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  type HealthIncident,
  type HealthMonitor,
  type HealthRefreshResponse,
  type HealthSample,
  badgeClassForState,
  isModuleNotRunningError,
  requestApiV2,
} from "../api";
import {
  EMPTY_HEALTH_FORM,
  type HealthExportPreset,
  type HealthMonitorFormState,
  buildHealthExportHref,
  buildHealthMonitorPayload,
  certExpiryWarning,
  formatAvailability24h,
  healthErrorClassKey,
  healthKindKey,
  healthMonitorToForm,
  healthStateKey,
} from "../healthHelpers";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import { HealthExportCard, HealthMonitorForm } from "./HealthForms";
import { HealthHostsSection } from "./HealthHostsSection";

export interface HealthPanelProps {
  monitors: HealthMonitor[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function HealthPanel({
  monitors,
  moduleAvailable,
  isAdmin,
  csrfToken,
  onReload,
  onError,
}: HealthPanelProps): React.ReactElement {
  const { t, locale, formatNumber, formatDateTime } = useI18n();
  const [selectedMonitorId, setSelectedMonitorId] = useState<string>(monitors[0]?.id ?? "");
  const [samples, setSamples] = useState<HealthSample[]>([]);
  const [samplesLoading, setSamplesLoading] = useState(false);
  const [incidents, setIncidents] = useState<HealthIncident[]>([]);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshNote, setRefreshNote] = useState<string | null>(null);
  const [moduleDown, setModuleDown] = useState(false);
  const [saving, setSaving] = useState(false);
  const [createKey, setCreateKey] = useState(0);
  const [editing, setEditing] = useState<HealthMonitor | null>(null);
  const [pendingDelete, setPendingDelete] = useState<HealthMonitor | null>(null);
  const [exportRange, setExportRange] = useState<HealthExportPreset>("24h");
  const [exportAnchor, setExportAnchor] = useState<Date>(() => new Date());
  const [hostRefreshSeq, setHostRefreshSeq] = useState(0);
  const editOpener = useRef<HTMLButtonElement | null>(null);
  const editingId = editing?.id ?? null;

  useEffect(() => {
    if (moduleAvailable) setModuleDown(false);
  }, [moduleAvailable]);

  useEffect(() => {
    if (!monitors.some((m) => m.id === selectedMonitorId)) {
      setSelectedMonitorId(monitors[0]?.id ?? "");
    }
  }, [monitors, selectedMonitorId]);

  useEffect(() => {
    if (editingId === null && editOpener.current) {
      restoreFormFocus(editOpener.current);
      editOpener.current = null;
    }
  }, [editingId]);

  const loadIncidents = useCallback(async () => {
    try {
      const res = await requestApiV2<{ ok: boolean; incidents: HealthIncident[] }>("/health/incidents");
      setIncidents(res.incidents || []);
    } catch (err) {
      onError(err);
    }
  }, [onError]);

  const loadSamples = useCallback(
    async (monitorId: string) => {
      if (!monitorId) {
        setSamples([]);
        return;
      }
      setSamplesLoading(true);
      try {
        const res = await requestApiV2<{ ok: boolean; samples: HealthSample[] }>(
          `/health/monitors/${encodeURIComponent(monitorId)}/samples?limit=25`
        );
        setSamples(res.samples || []);
      } catch (err) {
        setSamples([]);
        onError(err);
      } finally {
        setSamplesLoading(false);
      }
    },
    [onError]
  );

  useEffect(() => {
    void loadIncidents();
  }, [loadIncidents, monitors]);

  useEffect(() => {
    void loadSamples(selectedMonitorId);
  }, [loadSamples, selectedMonitorId, monitors]);

  const monitorNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const m of monitors) map.set(m.id, m.name);
    return map;
  }, [monitors]);

  const editInitial = useMemo(
    () => (editing ? healthMonitorToForm(editing) : EMPTY_HEALTH_FORM),
    [editing]
  );
  const showModuleHint = moduleDown || !moduleAvailable;
  const jsonExportHref = useMemo(
    () => buildHealthExportHref(exportRange, "json", exportAnchor),
    [exportRange, exportAnchor]
  );
  const csvExportHref = useMemo(
    () => buildHealthExportHref(exportRange, "csv", exportAnchor),
    [exportRange, exportAnchor]
  );

  async function handleRefresh(): Promise<void> {
    setRefreshing(true);
    setRefreshNote(null);
    onError(null);
    try {
      const res = await requestApiV2<HealthRefreshResponse>("/health/refresh", {
        method: "POST",
        csrfToken,
      });
      setModuleDown(false);
      setExportAnchor(new Date());
      setRefreshNote(
        res.coalesced
          ? t("health.refresh_coalesced")
          : t("health.refresh_done", { count: formatNumber(res.probed) })
      );
      await onReload();
    } catch (err) {
      if (isModuleNotRunningError(err)) setModuleDown(true);
      else onError(err);
    } finally {
      setHostRefreshSeq((seq) => seq + 1);
      setRefreshing(false);
    }
  }

  async function handleSave(form: HealthMonitorFormState, existing: HealthMonitor | null): Promise<void> {
    setSaving(true);
    onError(null);
    try {
      if (existing) {
        await requestApiV2(`/health/monitors/${encodeURIComponent(existing.id)}`, {
          method: "PATCH",
          csrfToken,
          body: buildHealthMonitorPayload(form, "edit"),
        });
        setEditing(null);
      } else {
        const createdId = form.id.trim();
        await requestApiV2("/health/monitors", {
          method: "POST",
          csrfToken,
          body: buildHealthMonitorPayload(form, "create"),
        });
        setCreateKey((k) => k + 1);
        setSelectedMonitorId(createdId);
      }
      setExportAnchor(new Date());
      await onReload();
    } catch (err) {
      onError(err);
    } finally {
      setSaving(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pendingDelete) return;
    setSaving(true);
    onError(null);
    try {
      const deletedId = pendingDelete.id;
      await requestApiV2(`/health/monitors/${encodeURIComponent(deletedId)}`, {
        method: "DELETE",
        csrfToken,
      });
      if (editing?.id === deletedId) {
        editOpener.current = null;
        setEditing(null);
      }
      setPendingDelete(null);
      setExportAnchor(new Date());
      await onReload();
    } catch (err) {
      setPendingDelete(null);
      onError(err);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="health-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="health-heading" className="syn-title">
              {t("health.title")}
            </h2>
            <p className="syn-subtitle">{t("health.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge">
              {t("health.count_badge", { count: formatNumber(monitors.length) })}
            </span>
            <button
              className="syn-btn syn-btn-sm"
              type="button"
              disabled={refreshing || showModuleHint}
              onClick={() => void handleRefresh()}
            >
              {refreshing ? t("health.refreshing") : t("health.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">
          {t("health.shadow_banner")}
        </div>
        {showModuleHint ? (
          <div className="syn-alert" role="status">
            {t("health.module_unavailable")}
          </div>
        ) : null}
        {refreshNote ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            {refreshNote}
          </div>
        ) : null}
        {!isAdmin ? <p className="syn-subtitle">{t("health.read_only_hint")}</p> : null}
      </section>

      <section className="syn-card" aria-labelledby="health-monitors-heading">
        <h3 id="health-monitors-heading" className="syn-title">
          {t("health.monitors_title")}
        </h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="health-monitors-heading">
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("health.col_monitor")}</th>
                <th scope="col">{t("health.col_state")}</th>
                <th scope="col">{t("health.col_availability")}</th>
                <th scope="col">{t("health.col_last_probe")}</th>
                <th scope="col">{t("health.col_actions")}</th>
              </tr>
            </thead>
            <tbody>
              {monitors.length === 0 ? (
                <tr>
                  <td colSpan={5}>{t("health.empty")}</td>
                </tr>
              ) : (
                monitors.map((m) => {
                  const avail = formatAvailability24h(m.availability_24h, locale);
                  const cert = certExpiryWarning(m);
                  const sample = m.last_sample;
                  const errKey = healthErrorClassKey(sample?.error_class);
                  const checkedAt = sample?.ts || m.observation.checked_at;
                  return (
                    <tr key={m.id}>
                      <td data-label={t("health.col_monitor")}>
                        <strong>{m.name}</strong>
                        <p className="syn-subtitle">
                          <span className="syn-mono syn-ref syn-project-id">{m.id}</span>
                          {" · "}
                          {t(healthKindKey(m.kind))}
                        </p>
                      </td>
                      <td data-label={t("health.col_state")}>
                        <div className="syn-actions">
                          <span className={badgeClassForState(m.state)}>{t(healthStateKey(m.state))}</span>
                          {!m.enabled ? <span className="syn-badge">{t("health.disabled_badge")}</span> : null}
                          {cert ? (
                            <span className={cert.warnThreshold !== null ? "syn-badge syn-badge-warn" : "syn-badge"}>
                              {cert.warnThreshold !== null
                                ? t("health.cert_days_warn", {
                                    days: formatNumber(cert.daysLeft),
                                    threshold: formatNumber(cert.warnThreshold),
                                  })
                                : t("health.cert_days_ok", { days: formatNumber(cert.daysLeft) })}
                            </span>
                          ) : null}
                        </div>
                      </td>
                      <td data-label={t("health.col_availability")}>
                        <strong>{avail ?? t("health.availability_none")}</strong>
                        <p className="syn-subtitle">
                          {t("health.schedule_meta", {
                            interval: formatNumber(m.interval_s),
                            fail: formatNumber(m.failure_threshold),
                            recover: formatNumber(m.recovery_threshold),
                          })}
                        </p>
                      </td>
                      <td data-label={t("health.col_last_probe")}>
                        {checkedAt ? (
                          <>
                            <div className="syn-mono syn-nowrap">{formatDateTime(checkedAt)}</div>
                            {sample ? (
                              <p className="syn-subtitle">
                                {t("health.sample_latency", { ms: formatNumber(sample.latency_ms) })}
                                {sample.http_status > 0
                                  ? ` · ${t("health.http_code", { code: sample.http_status })}`
                                  : ""}
                                {errKey ? ` · ${t(errKey)}` : ""}
                              </p>
                            ) : null}
                          </>
                        ) : (
                          <span className="syn-subtitle">{t("health.never_checked")}</span>
                        )}
                      </td>
                      <td data-label={t("health.col_actions")}>
                        <div className="syn-actions">
                          <button
                            className={
                              selectedMonitorId === m.id
                                ? "syn-btn syn-btn-sm syn-btn-active"
                                : "syn-btn syn-btn-sm"
                            }
                            type="button"
                            aria-pressed={selectedMonitorId === m.id}
                            onClick={() => setSelectedMonitorId(m.id)}
                          >
                            {selectedMonitorId === m.id
                              ? t("health.action_samples_active")
                              : t("health.action_samples")}
                          </button>
                          {isAdmin ? (
                            <>
                              <button
                                className="syn-btn syn-btn-sm"
                                type="button"
                                onClick={(event) => {
                                  editOpener.current = event.currentTarget;
                                  setEditing(m);
                                }}
                              >
                                {t("health.action_edit")}
                              </button>
                              <button
                                className="syn-btn syn-btn-sm"
                                type="button"
                                onClick={() => setPendingDelete(m)}
                              >
                                {t("health.action_delete")}
                              </button>
                            </>
                          ) : null}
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

      {monitors.length > 0 ? (
        <section className="syn-card" aria-labelledby="health-samples-heading">
          <div className="syn-section-head">
            <h3 id="health-samples-heading" className="syn-title">
              {t("health.samples_title")}
            </h3>
            <div className="syn-actions syn-align-end">
              <div className="syn-field">
                <label className="syn-label" htmlFor="health-samples-select">
                  {t("health.samples_select_label")}
                </label>
                <select
                  id="health-samples-select"
                  className="syn-input"
                  value={selectedMonitorId}
                  onChange={(ev) => setSelectedMonitorId(ev.target.value)}
                >
                  {monitors.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name} ({m.id})
                    </option>
                  ))}
                </select>
              </div>
            </div>
          </div>
          {samplesLoading ? <p className="syn-subtitle">{t("health.samples_loading")}</p> : null}
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="health-samples-heading">
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("health.col_timestamp")}</th>
                  <th scope="col">{t("health.col_state")}</th>
                  <th scope="col">{t("health.col_latency")}</th>
                  <th scope="col">{t("health.col_detail")}</th>
                  <th scope="col">{t("health.col_reason")}</th>
                </tr>
              </thead>
              <tbody>
                {samples.length === 0 ? (
                  <tr>
                    <td colSpan={5}>{t("health.samples_empty")}</td>
                  </tr>
                ) : (
                  samples.map((s) => {
                    const errKey = healthErrorClassKey(s.error_class);
                    const detailParts: string[] = [];
                    if (s.http_status > 0) detailParts.push(t("health.http_code", { code: s.http_status }));
                    if (typeof s.cert_days_left === "number") {
                      detailParts.push(t("health.cert_days_ok", { days: formatNumber(s.cert_days_left) }));
                    }
                    return (
                      <tr key={s.id}>
                        <td className="syn-mono syn-nowrap" data-label={t("health.col_timestamp")}>
                          {formatDateTime(s.ts)}
                        </td>
                        <td data-label={t("health.col_state")}>
                          <span className={badgeClassForState(s.state)}>{t(healthStateKey(s.state))}</span>
                        </td>
                        <td data-label={t("health.col_latency")}>
                          {t("health.sample_latency", { ms: formatNumber(s.latency_ms) })}
                        </td>
                        <td data-label={t("health.col_detail")}>
                          {detailParts.length > 0 ? detailParts.join(" · ") : "—"}
                        </td>
                        <td data-label={t("health.col_reason")}>
                          {errKey ? t(errKey) : t("health.reason_ok")}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}

      <section className="syn-card" aria-labelledby="health-incidents-heading">
        <h3 id="health-incidents-heading" className="syn-title">
          {t("health.incidents_title")}
        </h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="health-incidents-heading">
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("health.col_monitor")}</th>
                <th scope="col">{t("health.col_state")}</th>
                <th scope="col">{t("health.col_reason")}</th>
                <th scope="col">{t("health.col_timeline")}</th>
              </tr>
            </thead>
            <tbody>
              {incidents.length === 0 ? (
                <tr>
                  <td colSpan={4}>{t("health.incidents_empty")}</td>
                </tr>
              ) : (
                incidents.map((inc) => {
                  const isOpen = !inc.resolved_at;
                  const errKey = healthErrorClassKey(inc.last_error_class);
                  const displayName = monitorNames.get(inc.monitor_id);
                  return (
                    <tr key={inc.id}>
                      <td data-label={t("health.col_monitor")}>
                        {displayName ? <strong>{displayName}</strong> : null}
                        <span className="syn-mono syn-ref syn-project-id">
                          {displayName ? ` · ${inc.monitor_id}` : inc.monitor_id}
                        </span>
                      </td>
                      <td data-label={t("health.col_state")}>
                        <span className={isOpen ? "syn-badge syn-badge-warn" : "syn-badge syn-badge-ok"}>
                          {isOpen ? t("health.incident_open") : t("health.incident_resolved")}
                        </span>
                      </td>
                      <td data-label={t("health.col_reason")}>
                        {errKey ? t(errKey) : t("health.err_other")}
                      </td>
                      <td data-label={t("health.col_timeline")}>
                        <div>{t("health.incident_started", { time: formatDateTime(inc.started_at) })}</div>
                        {inc.resolved_at ? (
                          <div className="syn-subtitle">
                            {t("health.incident_resolved_at", { time: formatDateTime(inc.resolved_at) })}
                          </div>
                        ) : null}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      <HealthHostsSection refreshSignal={hostRefreshSeq} reloadToken={monitors} />

      <HealthExportCard
        exportRange={exportRange}
        jsonExportHref={jsonExportHref}
        csvExportHref={csvExportHref}
        onRangeChange={(preset) => {
          setExportRange(preset);
          setExportAnchor(new Date());
        }}
      />

      {isAdmin && editing ? (
        <HealthMonitorForm
          mode="edit"
          initial={editInitial}
          busy={saving}
          onSubmit={(form) => void handleSave(form, editing)}
          onCancel={() => setEditing(null)}
        />
      ) : null}
      {isAdmin && !editing ? (
        <HealthMonitorForm
          key={createKey}
          mode="create"
          initial={EMPTY_HEALTH_FORM}
          busy={saving}
          onSubmit={(form) => void handleSave(form, null)}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null}
        title={t("health.confirm_delete_title")}
        description={t("health.confirm_delete_body", {
          name: pendingDelete?.name ?? "",
          id: pendingDelete?.id ?? "",
        })}
        confirmLabel={t("health.confirm_delete_accept")}
        cancelLabel={t("health.confirm_cancel")}
        busy={saving}
        onConfirm={() => void handleConfirmDelete()}
        onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
