import React, { useCallback, useEffect, useMemo, useState } from "react";
import { useI18n } from "../i18n";
import {
  type CoreUpdateChannel,
  type CoreUpdateStatusResponse,
  type GateExportFormat,
  type GatesStatusResponse,
  ReadinessApiError,
  applyCoreUpdate,
  checkCoreUpdate,
  confirmCoreUpdate,
  evaluateGates,
  exportGatesReport,
  getCoreUpdateStatus,
  getGatesStatus,
  rollbackCoreUpdate,
  stageCoreUpdate,
} from "../readinessApi";
import {
  badgeClassForUpdateOutcome,
  badgeClassForVerdict,
  parseTracksJson,
  safeCheckpointId,
  triggerReadinessDownload,
  truncateDigest12,
} from "../readinessHelpers";
import { ReadinessForms } from "./ReadinessForms";
import { ReadinessTracksTable } from "./ReadinessTracksTable";

export interface ReadinessPanelProps {
  isAdmin: boolean;
  csrfToken: string;
  initialKeysConfigured?: boolean;
  initialPendingConfirmation?: boolean;
  initialVerdict?: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}
interface SlotRow { key: string; role: string; version: string; digest: string; keyId: string; checkpointId: string; }
interface HistoryRow { key: string; sortTs: string; kind: string; target: string; outcome: string; outcomeBadge: string; summary: string; digest: string; actor: string; timestamp: string; }

export function ReadinessPanel({
  isAdmin,
  csrfToken,
  initialKeysConfigured,
  initialPendingConfirmation,
  initialVerdict,
  onReload,
  onError,
}: ReadinessPanelProps): React.ReactElement {
  const { t, formatNumber, formatDateTime } = useI18n();
  const [updateStatus, setUpdateStatus] = useState<CoreUpdateStatusResponse | null>(null);
  const [gatesStatus, setGatesStatus] = useState<GatesStatusResponse | null>(null);
  const [reloading, setReloading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);

  const loadPanelData = useCallback(async () => {
    const [updRes, gateRes] = await Promise.allSettled([
      getCoreUpdateStatus({ limit: 50 }),
      getGatesStatus({ limit: 50 }),
    ]);
    if (updRes.status === "fulfilled") setUpdateStatus(updRes.value);
    else onError(updRes.reason);
    if (gateRes.status === "fulfilled") setGatesStatus(gateRes.value);
    else onError(gateRes.reason);
  }, [onError]);

  useEffect(() => {
    void loadPanelData();
  }, [loadPanelData]);

  async function refreshAll(): Promise<void> {
    setReloading(true);
    onError(null);
    try {
      await onReload();
      await loadPanelData();
    } finally {
      setReloading(false);
    }
  }

  async function runAction(fn: () => Promise<void>): Promise<boolean> {
    setBusy(true);
    setNotice(null);
    onError(null);
    try {
      await fn();
      return true;
    } catch (err) {
      setNotice(null);
      onError(err);
      return false;
    } finally {
      setBusy(false);
    }
  }

  const latestEval = gatesStatus?.latest ?? null;
  const tracks = useMemo(() => parseTracksJson(latestEval?.tracks_json), [latestEval]);

  const slotRows = useMemo((): SlotRow[] => {
    const rows: SlotRow[] = [];
    const st = updateStatus?.state ?? null;
    if (st) {
      rows.push({
        key: `active-${st.active_slot}`,
        role: t("readiness.slot_active", { slot: st.active_slot.toUpperCase() }),
        version: st.active_version || "—",
        digest: truncateDigest12(st.active_sha256),
        keyId: st.active_key_id || "—",
        checkpointId: safeCheckpointId(st.checkpoint_id),
      });
      if (st.staged_slot) {
        rows.push({
          key: `staged-${st.staged_slot}`,
          role: t("readiness.slot_staged", { slot: st.staged_slot.toUpperCase() }),
          version: st.staged_version || "—",
          digest: truncateDigest12(st.staged_sha256),
          keyId: st.staged_key_id || "—",
          checkpointId: safeCheckpointId(st.checkpoint_id),
        });
      }
      if (st.previous_slot) {
        rows.push({
          key: `previous-${st.previous_slot}`,
          role: t("readiness.slot_previous", { slot: st.previous_slot.toUpperCase() }),
          version: st.previous_version || "—",
          digest: truncateDigest12(st.previous_sha256),
          keyId: st.previous_key_id || "—",
          checkpointId: "—",
        });
      }
    }
    for (const cp of updateStatus?.checkpoints ?? []) {
      rows.push({
        key: `cp-${cp.id}`,
        role: t("readiness.slot_checkpoint", { action: cp.action || "stage" }),
        version: `${cp.active_version || "—"} -> ${cp.target_version || "—"}`,
        digest: truncateDigest12(cp.target_sha256 || cp.active_sha256),
        keyId: cp.target_key_id || cp.active_key_id || "—",
        checkpointId: safeCheckpointId(cp.id),
      });
    }
    return rows;
  }, [updateStatus, t]);

  const historyRows = useMemo((): HistoryRow[] => {
    const rows: HistoryRow[] = [];
    for (const ev of gatesStatus?.evaluations ?? []) {
      rows.push({
        key: `gate-${ev.id}`,
        sortTs: ev.evaluated_at,
        kind: t("readiness.history_kind_gate"),
        target: t("readiness.history_target_all"),
        outcome:
          ev.overall_verdict === "ready_for_owner_review"
            ? t("readiness.verdict_ready_for_owner_review")
            : t("readiness.verdict_blocked"),
        outcomeBadge: badgeClassForVerdict(ev.overall_verdict),
        summary: t("readiness.history_gate_summary", {
          ready: formatNumber(ev.ready_tracks),
          blocked: formatNumber(ev.blocked_tracks),
        }),
        digest: truncateDigest12(ev.report_sha256),
        actor: ev.actor || "—",
        timestamp: ev.evaluated_at,
      });
    }
    for (const ev of updateStatus?.events ?? []) {
      const verSummary =
        ev.from_version && ev.to_version
          ? `${ev.from_version} -> ${ev.to_version}`
          : ev.to_version || ev.from_version || (ev.reason_class && ev.reason_class !== "none" ? ev.reason_class : "—");
      rows.push({
        key: `upd-${ev.id}`,
        sortTs: ev.created_at,
        kind: ev.action,
        target: ev.channel || (ev.target_slot ? `slot-${ev.target_slot}` : "—"),
        outcome: ev.outcome,
        outcomeBadge: badgeClassForUpdateOutcome(ev.outcome),
        summary: verSummary,
        digest: truncateDigest12(ev.artifact_sha256),
        actor: ev.actor || "—",
        timestamp: ev.created_at,
      });
    }
    rows.sort((a, b) => (a.sortTs < b.sortTs ? 1 : a.sortTs > b.sortTs ? -1 : 0));
    return rows;
  }, [gatesStatus, updateStatus, t, formatNumber]);

  const handleExport = (format: GateExportFormat): void => {
    void runAction(async () => {
      const dl = await exportGatesReport(format);
      triggerReadinessDownload(dl);
      setNotice(t("readiness.notice_exported", { filename: dl.filename }));
    });
  };

  const handleCheck = (manifestUrl: string, channel: CoreUpdateChannel): Promise<boolean> =>
    runAction(async () => {
      const res = (await checkCoreUpdate({ manifest_url: manifestUrl, channel }, { csrfToken })).result;
      setNotice(
        res.update_available
          ? t("readiness.notice_check_available", { channel: res.channel, current: res.current_version, target: res.target_version })
          : t("readiness.notice_check_current", { channel: res.channel, current: res.current_version })
      );
      await loadPanelData();
    });

  const handleStage = (manifestUrl: string, channel: CoreUpdateChannel): Promise<boolean> =>
    runAction(async () => {
      const res = (await stageCoreUpdate({ manifest_url: manifestUrl, channel }, { csrfToken })).result;
      setNotice(t("readiness.notice_staged", { target: res.target_version, slot: (res.target_slot || "—").toUpperCase(), outcome: res.outcome }));
      await loadPanelData();
    });

  const handleEvaluate = (input: {
    shadow_days?: number;
    panic_shadow_days?: number;
    standby_days?: number;
    persist: boolean;
  }): Promise<boolean> =>
    runAction(async () => {
      const rep = (await evaluateGates(input, { csrfToken })).report;
      setNotice(
        t("readiness.notice_evaluated", {
          verdict:
            rep.overall_verdict === "ready_for_owner_review"
              ? t("readiness.verdict_ready_for_owner_review")
              : t("readiness.verdict_blocked"),
          ready: formatNumber(rep.ready_tracks),
          blocked: formatNumber(rep.blocked_tracks),
        })
      );
      await loadPanelData();
    });

  const handleApply = (): Promise<boolean> =>
    runAction(async () => {
      const res = (await applyCoreUpdate({ csrfToken })).result;
      setNotice(t("readiness.notice_applied", { slot: res.active_slot.toUpperCase(), version: res.active_version }));
      await loadPanelData();
    });

  const handleConfirm = (input: { healthz_url?: string; timeout_ms?: number }): Promise<boolean> =>
    runAction(async () => {
      try {
        const res = await confirmCoreUpdate(input, { csrfToken });
        setNotice(t("readiness.notice_confirmed", { mode: res.mode }));
        await loadPanelData();
      } catch (err) {
        if (
          err instanceof ReadinessApiError &&
          err.status === 422 &&
          (err.rolledBack === true || err.reasonClass === "health_check_failed" || err.reasonClass === "rollback_failed")
        ) {
          if (err.state) {
            const nextState = err.state;
            setUpdateStatus((prev) => (prev ? { ...prev, state_initialized: true, state: nextState } : prev));
          }
          await loadPanelData();
        }
        throw err;
      }
    });

  const handleRollback = (reason: string): Promise<boolean> =>
    runAction(async () => {
      const res = (await rollbackCoreUpdate(reason ? { reason } : {}, { csrfToken })).result;
      setNotice(t("readiness.notice_rolled_back", { slot: res.restored_slot.toUpperCase(), version: res.restored_version }));
      await loadPanelData();
    });

  const keysConfigured = updateStatus ? Boolean(updateStatus.keys_configured) : Boolean(initialKeysConfigured);
  const st = updateStatus?.state ?? null;
  const pendingConfirm = st ? Boolean(st.pending_confirmation) : Boolean(initialPendingConfirmation);
  const activeVerdict = latestEval?.overall_verdict ?? initialVerdict ?? "";
  const auditBadgeClass = !latestEval
    ? "syn-badge-muted"
    : !latestEval.audit_chain_valid || latestEval.audit_entry_count === 0
      ? "syn-badge-err"
      : "syn-badge-ok";
  const auditBadgeLabel = !latestEval
    ? t("readiness.summary_audit_unknown")
    : !latestEval.audit_chain_valid
      ? t("readiness.summary_audit_invalid", { count: formatNumber(latestEval.audit_entry_count) })
      : latestEval.audit_entry_count === 0
        ? t("readiness.summary_audit_empty")
        : t("readiness.summary_audit_valid", { count: formatNumber(latestEval.audit_entry_count) });
  const defaults = gatesStatus?.defaults ?? {
    shadow_days_target: 14,
    panic_shadow_days_target: 28,
    standby_days_target: 30,
  };

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="readiness-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="readiness-heading" className="syn-title">{t("readiness.title")}</h2>
            <p className="syn-subtitle">{t("readiness.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => handleExport("json")}>{t("readiness.export_json")}</button>
            <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => handleExport("markdown")}>{t("readiness.export_markdown")}</button>
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("readiness.refreshing") : t("readiness.refresh_button")}
            </button>
          </div>
        </div>

        <div className="syn-alert syn-alert-warn" role="note">{t("readiness.advisory_banner")}</div>
        {!isAdmin ? <p className="syn-subtitle">{t("readiness.operator_hint")}</p> : null}
        {notice ? <div className="syn-alert syn-alert-ok" role="status">{notice}</div> : null}

        <div className="syn-actions">
          <span className={`syn-badge ${keysConfigured ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
            {t("readiness.summary_keys")}: {keysConfigured ? t("readiness.summary_keys_on") : t("readiness.summary_keys_off")}
          </span>
          <span className={`syn-badge ${st ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>
            {t("readiness.summary_slot")}: {st ? `${st.active_slot.toUpperCase()} (${st.active_version})` : t("readiness.summary_slot_none")}
          </span>
          <span className={`syn-badge ${pendingConfirm ? "syn-badge-warn" : "syn-badge-ok"} syn-nowrap`}>
            {t("readiness.summary_pending")}: {pendingConfirm ? t("readiness.summary_pending_yes") : t("readiness.summary_pending_no")}
          </span>
          <span className={`syn-badge ${auditBadgeClass} syn-nowrap`}>
            {t("readiness.summary_audit")}: {auditBadgeLabel}
          </span>
          <span className={`${badgeClassForVerdict(activeVerdict)} syn-nowrap`}>
            {t("readiness.summary_verdict")}:{" "}
            {activeVerdict
              ? activeVerdict === "ready_for_owner_review"
                ? t("readiness.verdict_ready_for_owner_review")
                : t("readiness.verdict_blocked")
              : t("readiness.verdict_none")}
          </span>
        </div>
      </section>

      <ReadinessTracksTable tracks={tracks} />

      <section className="syn-card" aria-labelledby="readiness-slots-heading">
        <div className="syn-stack">
          <div>
            <h3 id="readiness-slots-heading" className="syn-title">{t("readiness.slots_title")}</h3>
            <p className="syn-subtitle">{t("readiness.slots_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("readiness.slots_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("readiness.slots_col_role")}</th>
                <th scope="col">{t("readiness.slots_col_version")}</th>
                <th scope="col">{t("readiness.slots_col_digest")}</th>
                <th scope="col">{t("readiness.slots_col_key")}</th>
                <th scope="col">{t("readiness.slots_col_checkpoint")}</th>
              </tr></thead>
              <tbody>
                {slotRows.length === 0 ? (
                  <tr><td colSpan={5}>{t("readiness.slots_empty")}</td></tr>
                ) : slotRows.map((row) => (
                  <tr key={row.key}>
                    <td data-label={t("readiness.slots_col_role")} className="syn-nowrap">{row.role}</td>
                    <td data-label={t("readiness.slots_col_version")} className="syn-mono syn-nowrap">{row.version}</td>
                    <td data-label={t("readiness.slots_col_digest")} className="syn-mono syn-nowrap">{row.digest}</td>
                    <td data-label={t("readiness.slots_col_key")} className="syn-mono syn-nowrap">{row.keyId}</td>
                    <td data-label={t("readiness.slots_col_checkpoint")} className="syn-mono syn-ref syn-nowrap">{row.checkpointId}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="readiness-history-heading">
        <div className="syn-stack">
          <div>
            <h3 id="readiness-history-heading" className="syn-title">{t("readiness.history_title")}</h3>
            <p className="syn-subtitle">{t("readiness.history_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("readiness.history_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("readiness.history_col_kind")}</th>
                <th scope="col">{t("readiness.history_col_target")}</th>
                <th scope="col">{t("readiness.history_col_outcome")}</th>
                <th scope="col">{t("readiness.history_col_summary")}</th>
                <th scope="col">{t("readiness.history_col_digest")}</th>
                <th scope="col">{t("readiness.history_col_actor")}</th>
              </tr></thead>
              <tbody>
                {historyRows.length === 0 ? (
                  <tr><td colSpan={6}>{t("readiness.history_empty")}</td></tr>
                ) : historyRows.map((row) => (
                  <tr key={row.key}>
                    <td data-label={t("readiness.history_col_kind")} className="syn-nowrap">{row.kind}</td>
                    <td data-label={t("readiness.history_col_target")} className="syn-mono syn-nowrap">{row.target}</td>
                    <td data-label={t("readiness.history_col_outcome")}><span className={`${row.outcomeBadge} syn-nowrap`}>{row.outcome}</span></td>
                    <td data-label={t("readiness.history_col_summary")} className="syn-ref">{row.summary}</td>
                    <td data-label={t("readiness.history_col_digest")} className="syn-mono syn-nowrap">{row.digest}</td>
                    <td data-label={t("readiness.history_col_actor")} className="syn-ref"><span className="syn-mono">{row.actor}</span> · <span className="syn-nowrap">{formatDateTime(row.timestamp)}</span></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? (
        <ReadinessForms
          allowLoopbackHttp={Boolean(updateStatus?.allow_loopback_http)}
          defaultChannel={updateStatus?.default_channel ?? "stable"}
          defaultShadowDays={defaults.shadow_days_target}
          defaultPanicShadowDays={defaults.panic_shadow_days_target}
          defaultStandbyDays={defaults.standby_days_target}
          busy={busy}
          onCheck={handleCheck}
          onStage={handleStage}
          onEvaluate={handleEvaluate}
          onApply={handleApply}
          onConfirm={handleConfirm}
          onRollback={handleRollback}
        />
      ) : null}
    </div>
  );
}
