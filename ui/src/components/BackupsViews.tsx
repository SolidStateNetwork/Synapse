import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  type BackupEvaluationSummary, type BackupPolicyCreateRequest, type BackupPolicyPatchRequest,
  type BackupPolicyView, type BackupRestoreDrillRecord, type BackupRunRecord,
  type BackupVerifyResultRecord, createBackupPolicy, deleteBackupPolicy,
  getBackupsStatus, listBackupRestoreDrills, listBackupRuns, listBackupVerifyResults,
  triggerBackupEvaluateDue, triggerBackupRestoreDrill, triggerBackupRun,
  triggerBackupVerifyPBS, updateBackupPolicy,
} from "../backupsApi";
import {
  EMPTY_BACKUP_POLICY_FORM, backupPolicyKindKey, backupRunStatusKey,
  badgeClassForDrillResult, badgeClassForPBHealth, badgeClassForRunStatus,
  formatBackupInterval, pbsHealthLabelKey, policyToForm, truncateDigest,
} from "../backupsHelpers";
import { formatBytes } from "../healthHelpers";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { BackupPolicyForm } from "./BackupsForms";
import { ConfirmModal } from "./ConfirmModal";

export interface BackupsPanelProps {
  policies: BackupPolicyView[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function BackupsPanel({
  policies, moduleAvailable, isAdmin, csrfToken, onReload, onError,
}: BackupsPanelProps): React.ReactElement {
  const { t, locale, formatDateTime, formatNumber } = useI18n();
  const [filterPolicyId, setFilterPolicyId] = useState("");
  const [runs, setRuns] = useState<BackupRunRecord[]>([]);
  const [verifyResults, setVerifyResults] = useState<BackupVerifyResultRecord[]>([]);
  const [drills, setDrills] = useState<BackupRestoreDrillRecord[]>([]);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [reloading, setReloading] = useState(false);
  const [evaluatingDue, setEvaluatingDue] = useState(false);
  const [evaluateSummary, setEvaluateSummary] = useState<BackupEvaluationSummary | null>(null);
  const [busyPolicyId, setBusyPolicyId] = useState<string | null>(null);
  const [busyRunId, setBusyRunId] = useState<string | null>(null);
  const [savingPolicy, setSavingPolicy] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [editingPolicy, setEditingPolicy] = useState<BackupPolicyView | null>(null);
  const [pendingDelete, setPendingDelete] = useState<BackupPolicyView | null>(null);
  const editOpener = useRef<HTMLButtonElement | null>(null);
  const editingId = editingPolicy?.id ?? null;

  useEffect(() => {
    setLocalModuleAvailable(moduleAvailable);
  }, [moduleAvailable]);

  useEffect(() => {
    if (filterPolicyId && !policies.some((p) => p.id === filterPolicyId)) {
      setFilterPolicyId("");
    }
  }, [filterPolicyId, policies]);

  useEffect(() => {
    if (editingId === null && editOpener.current) {
      restoreFormFocus(editOpener.current);
      editOpener.current = null;
    }
  }, [editingId]);

  const loadPanelData = useCallback(async () => {
    const policyId = filterPolicyId || undefined;
    const [statusRes, runsRes, verifyRes, drillsRes] = await Promise.allSettled([
      getBackupsStatus(),
      listBackupRuns({ policyId, limit: 50 }),
      listBackupVerifyResults({ policyId, limit: 50 }),
      listBackupRestoreDrills({ policyId, limit: 50 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
    }
    if (runsRes.status === "fulfilled") setRuns(runsRes.value.runs || []);
    else onError(runsRes.reason);
    if (verifyRes.status === "fulfilled") setVerifyResults(verifyRes.value.verify_results || []);
    else onError(verifyRes.reason);
    if (drillsRes.status === "fulfilled") setDrills(drillsRes.value.drills || []);
    else onError(drillsRes.reason);
  }, [filterPolicyId, onError]);

  useEffect(() => {
    void loadPanelData();
  }, [loadPanelData]);

  const editInitial = useMemo(
    () => (editingPolicy ? policyToForm(editingPolicy) : EMPTY_BACKUP_POLICY_FORM),
    [editingPolicy]
  );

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

  async function handleEvaluateDue(): Promise<void> {
    setEvaluatingDue(true);
    onError(null);
    try {
      const res = await triggerBackupEvaluateDue({ csrfToken });
      setEvaluateSummary(res.summary);
      await onReload();
      await loadPanelData();
    } catch (err) {
      onError(err);
    } finally {
      setEvaluatingDue(false);
    }
  }

  async function handleCreatePolicy(payload: BackupPolicyCreateRequest): Promise<boolean> {
    setSavingPolicy(true);
    onError(null);
    try {
      await createBackupPolicy(payload, { csrfToken });
      await onReload();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingPolicy(false);
    }
  }

  async function handlePatchPolicy(id: string, payload: BackupPolicyPatchRequest): Promise<boolean> {
    setSavingPolicy(true);
    onError(null);
    try {
      await updateBackupPolicy(id, payload, { csrfToken });
      setEditingPolicy(null);
      await onReload();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingPolicy(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pendingDelete) return;
    const target = pendingDelete;
    setDeleting(true);
    onError(null);
    try {
      await deleteBackupPolicy(target.id, { csrfToken });
      if (editingPolicy?.id === target.id) {
        editOpener.current = null;
        setEditingPolicy(null);
      }
      setPendingDelete(null);
      await onReload();
      await loadPanelData();
    } catch (err) {
      setPendingDelete(null);
      onError(err);
    } finally {
      setDeleting(false);
    }
  }

  async function handleRunPolicy(pol: BackupPolicyView): Promise<void> {
    setBusyPolicyId(pol.id);
    onError(null);
    try {
      if (pol.kind === "pbs_monitor") await triggerBackupVerifyPBS(pol.id, { csrfToken });
      else await triggerBackupRun(pol.id, { csrfToken });
      await loadPanelData();
    } catch (err) {
      onError(err);
    } finally {
      setBusyPolicyId(null);
    }
  }

  async function handleRunDrill(runId: string): Promise<void> {
    setBusyRunId(runId);
    onError(null);
    try {
      await triggerBackupRestoreDrill(runId, { csrfToken });
      await onReload();
      await loadPanelData();
    } catch (err) {
      onError(err);
    } finally {
      setBusyRunId(null);
    }
  }

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="backups-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="backups-heading" className="syn-title">{t("backups.title")}</h2>
            <p className="syn-subtitle">{t("backups.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">
              {t("backups.count_badge", { count: formatNumber(policies.length) })}
            </span>
            {isAdmin ? (
              <button
                className="syn-btn syn-btn-primary syn-btn-sm" type="button"
                disabled={!localModuleAvailable || evaluatingDue}
                onClick={() => void handleEvaluateDue()}
              >
                {evaluatingDue ? t("backups.evaluating_due") : t("backups.evaluate_due_button")}
              </button>
            ) : null}
            <button
              className="syn-btn syn-btn-sm" type="button"
              disabled={reloading} onClick={() => void refreshAll()}
            >
              {reloading ? t("backups.refreshing") : t("backups.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("backups.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("backups.module_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("backups.operator_hint")}</p> : null}
        {evaluateSummary ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            {t("backups.evaluate_summary", {
              dueRuns: formatNumber(evaluateSummary.due_runs),
              dueDrills: formatNumber(evaluateSummary.due_drills),
              runsExecuted: formatNumber(evaluateSummary.runs_executed),
              verifiesExecuted: formatNumber(evaluateSummary.verifies_executed),
              drillsExecuted: formatNumber(evaluateSummary.drills_executed),
              prunedCount: formatNumber(evaluateSummary.pruned_run_ids.length),
            })}
          </div>
        ) : null}
        <div className="syn-field">
          <label className="syn-label" htmlFor="backups-policy-filter">{t("backups.filter_label")}</label>
          <select
            id="backups-policy-filter" name="backup_filter_policy" className="syn-input"
            value={filterPolicyId} onChange={(ev) => setFilterPolicyId(ev.target.value)}
          >
            <option value="">{t("backups.filter_all")}</option>
            {policies.map((pol) => (
              <option key={pol.id} value={pol.id}>{pol.name} ({pol.id})</option>
            ))}
          </select>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="backups-policies-heading">
        <div className="syn-stack">
          <div>
            <h3 id="backups-policies-heading" className="syn-title">{t("backups.policies_title")}</h3>
            <p className="syn-subtitle">{t("backups.policies_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("backups.policies_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("backups.policies_col_policy")}</th>
                  <th scope="col">{t("backups.policies_col_kind")}</th>
                  <th scope="col">{t("backups.policies_col_target")}</th>
                  <th scope="col">{t("backups.policies_col_schedule")}</th>
                  <th scope="col">{t("backups.policies_col_status")}</th>
                  <th scope="col">{t("backups.policies_col_last_drill")}</th>
                  {isAdmin ? <th scope="col">{t("backups.policies_col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {policies.length === 0 ? (
                  <tr><td colSpan={isAdmin ? 7 : 6}>{t("backups.policies_empty")}</td></tr>
                ) : policies.map((pol) => (
                  <tr key={pol.id}>
                    <td data-label={t("backups.policies_col_policy")}>
                      <div>{pol.name}</div>
                      <div className="syn-mono syn-ref syn-project-id">{pol.id}</div>
                    </td>
                    <td data-label={t("backups.policies_col_kind")}>
                      <span className="syn-badge syn-nowrap">{t(backupPolicyKindKey(pol.kind))}</span>
                    </td>
                    <td data-label={t("backups.policies_col_target")}>
                      {pol.kind === "core_archive" ? (
                        <span className="syn-badge syn-badge-muted syn-nowrap">
                          {pol.include_lexicon ? t("backups.lexicon_included") : t("backups.lexicon_excluded")}
                        </span>
                      ) : (
                        <div>
                          <div>
                            <span className={`syn-badge ${pol.pbs_configured ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
                              {pol.pbs_configured ? t("backups.pbs_configured") : t("backups.pbs_not_configured")}
                            </span>
                          </div>
                          <div className="syn-mono syn-ref syn-project-id syn-subtitle">
                            {t("backups.pbs_target_meta", {
                              datastore: pol.pbs_datastore || "—",
                              node: pol.pbs_node || "localhost",
                            })}
                          </div>
                          {pol.pbs_host ? <div className="syn-mono syn-ref syn-project-id syn-subtitle">{pol.pbs_host}</div> : null}
                        </div>
                      )}
                    </td>
                    <td data-label={t("backups.policies_col_schedule")}>
                      {pol.kind === "core_archive"
                        ? t("backups.schedule_core_meta", {
                            interval: formatBackupInterval(pol.interval_s, locale),
                            retain: formatNumber(pol.retain_count),
                            drill: pol.drill_interval_s > 0
                              ? formatBackupInterval(pol.drill_interval_s, locale)
                              : t("backups.drill_disabled"),
                          })
                        : t("backups.schedule_pbs_meta", {
                            interval: formatBackupInterval(pol.interval_s, locale),
                            retain: formatNumber(pol.retain_count),
                            stale: formatNumber(pol.pbs_stale_hours ?? 26),
                          })}
                    </td>
                    <td data-label={t("backups.policies_col_status")}>
                      <span className={`syn-badge ${pol.enabled ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>
                        {pol.enabled ? t("backups.status_enabled") : t("backups.status_disabled")}
                      </span>
                    </td>
                    <td data-label={t("backups.policies_col_last_drill")} className="syn-nowrap">
                      {pol.last_drill_at ? formatDateTime(pol.last_drill_at) : t("backups.never_drilled")}
                    </td>
                    {isAdmin ? (
                      <td data-label={t("backups.policies_col_actions")}>
                        <div className="syn-actions">
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            disabled={!localModuleAvailable || busyPolicyId === pol.id || (pol.kind === "pbs_monitor" && !pol.pbs_configured)}
                            onClick={() => void handleRunPolicy(pol)}
                          >
                            {busyPolicyId === pol.id
                              ? (pol.kind === "pbs_monitor" ? t("backups.action_verifying") : t("backups.action_running"))
                              : (pol.kind === "pbs_monitor" ? t("backups.action_verify_pbs") : t("backups.action_run"))}
                          </button>
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            onClick={(ev) => { editOpener.current = ev.currentTarget; setEditingPolicy(pol); }}
                          >
                            {t("backups.action_edit")}
                          </button>
                          <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete(pol)}>
                            {t("backups.action_delete")}
                          </button>
                        </div>
                      </td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {isAdmin && editingPolicy ? (
            <BackupPolicyForm
              mode="edit" initial={editInitial} editingPolicy={editingPolicy}
              busy={savingPolicy} onSubmitPatch={handlePatchPolicy} onCancel={() => setEditingPolicy(null)}
            />
          ) : null}
          {isAdmin ? <BackupPolicyForm mode="create" busy={savingPolicy} onSubmitCreate={handleCreatePolicy} /> : null}
        </div>
      </section>

      <section className="syn-card" aria-labelledby="backups-runs-heading">
        <div className="syn-stack">
          <div>
            <h3 id="backups-runs-heading" className="syn-title">{t("backups.runs_title")}</h3>
            <p className="syn-subtitle">{t("backups.runs_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("backups.runs_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("backups.runs_col_run")}</th>
                  <th scope="col">{t("backups.runs_col_status")}</th>
                  <th scope="col">{t("backups.runs_col_size")}</th>
                  <th scope="col">{t("backups.runs_col_digest")}</th>
                  <th scope="col">{t("backups.runs_col_error")}</th>
                  <th scope="col">{t("backups.runs_col_completed")}</th>
                  {isAdmin ? <th scope="col">{t("backups.runs_col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {runs.length === 0 ? (
                  <tr><td colSpan={isAdmin ? 7 : 6}>{t("backups.runs_empty")}</td></tr>
                ) : runs.map((run) => (
                  <tr key={run.id}>
                    <td data-label={t("backups.runs_col_run")}>
                      <div className="syn-mono syn-ref syn-project-id">{run.id}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{run.policy_id}</div>
                    </td>
                    <td data-label={t("backups.runs_col_status")}>
                      <div className="syn-actions">
                        <span className={`${badgeClassForRunStatus(run.status)} syn-nowrap`}>{t(backupRunStatusKey(run.status))}</span>
                        {run.pruned_at ? <span className="syn-badge syn-badge-muted syn-nowrap">{t("backups.run_pruned_badge")}</span> : null}
                      </div>
                    </td>
                    <td data-label={t("backups.runs_col_size")}>
                      <div className="syn-nowrap">{formatBytes(run.plaintext_bytes, formatNumber)} → {formatBytes(run.ciphertext_bytes, formatNumber)}</div>
                      <div className="syn-subtitle">{t("backups.run_entries_count", { count: formatNumber(run.entry_count) })}</div>
                    </td>
                    <td data-label={t("backups.runs_col_digest")} className="syn-mono syn-ref syn-project-id">{truncateDigest(run.ciphertext_sha256)}</td>
                    <td data-label={t("backups.runs_col_error")} className="syn-mono syn-ref syn-project-id">{run.error_class || "—"}</td>
                    <td data-label={t("backups.runs_col_completed")}>
                      <div className="syn-nowrap">{run.completed_at ? formatDateTime(run.completed_at) : formatDateTime(run.started_at)}</div>
                      {run.pruned_at ? <div className="syn-subtitle syn-nowrap">{t("backups.run_pruned_at", { time: formatDateTime(run.pruned_at) })}</div> : null}
                    </td>
                    {isAdmin ? (
                      <td data-label={t("backups.runs_col_actions")}>
                        {run.status === "succeeded" && !run.pruned_at ? (
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            disabled={!localModuleAvailable || busyRunId === run.id}
                            onClick={() => void handleRunDrill(run.id)}
                          >
                            {busyRunId === run.id ? t("backups.action_drilling") : t("backups.action_drill")}
                          </button>
                        ) : "—"}
                      </td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="backups-pbs-heading">
        <div className="syn-stack">
          <div>
            <h3 id="backups-pbs-heading" className="syn-title">{t("backups.pbs_title")}</h3>
            <p className="syn-subtitle">{t("backups.pbs_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("backups.pbs_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("backups.pbs_col_policy")}</th>
                  <th scope="col">{t("backups.pbs_col_health")}</th>
                  <th scope="col">{t("backups.pbs_col_counts")}</th>
                  <th scope="col">{t("backups.pbs_col_latest")}</th>
                  <th scope="col">{t("backups.pbs_col_error")}</th>
                  <th scope="col">{t("backups.pbs_col_checked")}</th>
                </tr>
              </thead>
              <tbody>
                {verifyResults.length === 0 ? (
                  <tr><td colSpan={6}>{t("backups.pbs_empty")}</td></tr>
                ) : verifyResults.map((res) => (
                  <tr key={res.id}>
                    <td data-label={t("backups.pbs_col_policy")}>
                      <div className="syn-mono syn-ref syn-project-id">{res.policy_id}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{res.datastore}</div>
                    </td>
                    <td data-label={t("backups.pbs_col_health")}>
                      <div className="syn-actions">
                        <span className={`${badgeClassForPBHealth(res)} syn-nowrap`}>{t(pbsHealthLabelKey(res))}</span>
                        {res.stale && pbsHealthLabelKey(res) !== "backups.pbs_state_stale" ? (
                          <span className="syn-badge syn-badge-warn syn-nowrap">{t("backups.pbs_stale_badge")}</span>
                        ) : null}
                      </div>
                    </td>
                    <td data-label={t("backups.pbs_col_counts")}>
                      {t("backups.pbs_counts_summary", {
                        snapshots: formatNumber(res.snapshot_count),
                        unverified: formatNumber(res.unverified_count),
                        failed: formatNumber(res.failed_verify_count),
                      })}
                    </td>
                    <td data-label={t("backups.pbs_col_latest")} className="syn-nowrap">
                      {res.latest_backup_at ? formatDateTime(res.latest_backup_at) : "—"}
                    </td>
                    <td data-label={t("backups.pbs_col_error")} className="syn-mono syn-ref syn-project-id">{res.error_class || "—"}</td>
                    <td data-label={t("backups.pbs_col_checked")} className="syn-nowrap">{formatDateTime(res.checked_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="backups-drills-heading">
        <div className="syn-stack">
          <div>
            <h3 id="backups-drills-heading" className="syn-title">{t("backups.drills_title")}</h3>
            <p className="syn-subtitle">{t("backups.drills_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("backups.drills_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("backups.drills_col_run")}</th>
                  <th scope="col">{t("backups.drills_col_result")}</th>
                  <th scope="col">{t("backups.drills_col_entries")}</th>
                  <th scope="col">{t("backups.drills_col_duration")}</th>
                  <th scope="col">{t("backups.drills_col_error")}</th>
                  <th scope="col">{t("backups.drills_col_checked")}</th>
                </tr>
              </thead>
              <tbody>
                {drills.length === 0 ? (
                  <tr><td colSpan={6}>{t("backups.drills_empty")}</td></tr>
                ) : drills.map((drill) => (
                  <tr key={drill.id}>
                    <td data-label={t("backups.drills_col_run")}>
                      <div className="syn-mono syn-ref syn-project-id">{drill.run_id}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{drill.policy_id}</div>
                    </td>
                    <td data-label={t("backups.drills_col_result")}>
                      <div className="syn-actions">
                        <span className={`${badgeClassForDrillResult(drill)} syn-nowrap`}>
                          {drill.verified ? t("backups.drill_verified") : t("backups.drill_failed")}
                        </span>
                        <span className={`syn-badge ${drill.sqlite_header_ok ? "syn-badge-ok" : "syn-badge-err"} syn-nowrap`}>
                          {drill.sqlite_header_ok ? t("backups.drill_sqlite_ok") : t("backups.drill_sqlite_bad")}
                        </span>
                      </div>
                    </td>
                    <td data-label={t("backups.drills_col_entries")}>{formatNumber(drill.entry_count)}</td>
                    <td data-label={t("backups.drills_col_duration")} className="syn-nowrap">
                      {t("backups.drill_duration_ms", { ms: formatNumber(drill.duration_ms) })}
                    </td>
                    <td data-label={t("backups.drills_col_error")} className="syn-mono syn-ref syn-project-id">{drill.error_class || "—"}</td>
                    <td data-label={t("backups.drills_col_checked")} className="syn-nowrap">{formatDateTime(drill.checked_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <ConfirmModal
        open={pendingDelete !== null} title={t("backups.confirm_delete_title")}
        description={pendingDelete ? t("backups.confirm_delete_body", { name: pendingDelete.name, id: pendingDelete.id }) : ""}
        confirmLabel={t("backups.confirm_delete_accept")} cancelLabel={t("backups.confirm_cancel")}
        busy={deleting} onConfirm={() => void handleConfirmDelete()} onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
