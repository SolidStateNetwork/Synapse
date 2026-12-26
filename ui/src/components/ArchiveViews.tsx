import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isModuleNotRunningError } from "../api";
import {
  type ArchiveComplianceReportRecord,
  type ArchivePolicyRecord,
  type ArchiveReportExportFormat,
  type ArchiveRollupRecord,
  type ArchiveSignedDigestRecord,
  type CompactArchiveRollupRequest,
  type CreateArchivePolicyRequest,
  type GenerateArchiveReportRequest,
  type SealArchiveSnapshotRequest,
  type UpdateArchivePolicyRequest,
  compactArchiveRollup,
  createArchivePolicy,
  deleteArchivePolicy,
  deleteArchiveReport,
  deleteArchiveRollup,
  deleteArchiveSnapshot,
  exportArchiveReport,
  exportArchiveSnapshot,
  generateArchiveReport,
  getArchiveStatus,
  listArchivePolicies,
  listArchiveReports,
  listArchiveRollups,
  listArchiveSnapshots,
  pruneArchivePolicies,
  sealArchiveSnapshot,
  updateArchivePolicy,
  verifyArchiveSnapshot,
} from "../archiveApi";
import {
  badgeClassForComplianceStatus,
  badgeClassForPolicyEnabled,
  badgeClassForVerified,
  parseReportSummaryCounts,
  policyToForm,
  triggerArchiveDownload,
  truncateArchiveHash,
} from "../archiveHelpers";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { ArchiveActionsForms } from "./ArchiveActionsForms";
import { ArchivePolicyForm } from "./ArchiveForms";
import { ConfirmModal } from "./ConfirmModal";

type ArchiveDeleteTarget =
  | { kind: "policy"; id: string }
  | { kind: "rollup"; id: string }
  | { kind: "snapshot"; id: string }
  | { kind: "report"; id: string };

export interface ArchivePanelProps {
  policyCount: number;
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function ArchivePanel({
  policyCount,
  moduleAvailable,
  isAdmin,
  csrfToken,
  onReload,
  onError,
}: ArchivePanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const [filterProject, setFilterProject] = useState("");
  const [policies, setPolicies] = useState<ArchivePolicyRecord[]>([]);
  const [rollups, setRollups] = useState<ArchiveRollupRecord[]>([]);
  const [snapshots, setSnapshots] = useState<ArchiveSignedDigestRecord[]>([]);
  const [reports, setReports] = useState<ArchiveComplianceReportRecord[]>([]);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [localPolicyCount, setLocalPolicyCount] = useState(policyCount);

  const [reloading, setReloading] = useState(false);
  const [creatingPolicy, setCreatingPolicy] = useState(false);
  const [editingPolicy, setEditingPolicy] = useState<ArchivePolicyRecord | null>(null);
  const [busySave, setBusySave] = useState(false);
  const [busyAction, setBusyAction] = useState(false);
  const [busyDelete, setBusyDelete] = useState(false);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [pendingDelete, setPendingDelete] = useState<ArchiveDeleteTarget | null>(null);
  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const editingId = editingPolicy?.id ?? null;

  useEffect(() => {
    setLocalPolicyCount(policyCount);
    setLocalModuleAvailable(moduleAvailable);
  }, [policyCount, moduleAvailable]);

  useEffect(() => {
    if (editingId === null && editOpenerRef.current) {
      restoreFormFocus(editOpenerRef.current);
      editOpenerRef.current = null;
    }
  }, [editingId]);

  const loadPanelData = useCallback(async () => {
    const projectId = filterProject || undefined;
    const [statusRes, polRes, rolRes, snapRes, repRes] = await Promise.allSettled([
      getArchiveStatus(),
      listArchivePolicies({ projectId, limit: 100 }),
      listArchiveRollups({ projectId, limit: 100 }),
      listArchiveSnapshots({ projectId, limit: 100 }),
      listArchiveReports({ projectId, limit: 100 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
      setLocalPolicyCount(statusRes.value.policy_count ?? 0);
    } else if (isModuleNotRunningError(statusRes.reason)) {
      setLocalModuleAvailable(false);
    } else {
      onError(statusRes.reason);
    }
    if (polRes.status === "fulfilled") setPolicies(polRes.value.policies || []);
    else if (!isModuleNotRunningError(polRes.reason)) onError(polRes.reason);
    if (rolRes.status === "fulfilled") setRollups(rolRes.value.rollups || []);
    else if (!isModuleNotRunningError(rolRes.reason)) onError(rolRes.reason);
    if (snapRes.status === "fulfilled") setSnapshots(snapRes.value.snapshots || []);
    else if (!isModuleNotRunningError(snapRes.reason)) onError(snapRes.reason);
    if (repRes.status === "fulfilled") setReports(repRes.value.reports || []);
    else if (!isModuleNotRunningError(repRes.reason)) onError(repRes.reason);
  }, [filterProject, onError]);

  useEffect(() => {
    void loadPanelData();
  }, [loadPanelData]);

  const projectOptions = useMemo(() => {
    const ids = new Set<string>();
    for (const p of policies) if (p.project_id) ids.add(p.project_id);
    for (const r of rollups) if (r.project_id) ids.add(r.project_id);
    for (const s of snapshots) if (s.project_id) ids.add(s.project_id);
    for (const rp of reports) if (rp.project_id) ids.add(rp.project_id);
    return [...ids].sort();
  }, [policies, rollups, snapshots, reports]);

  const editInitial = useMemo(
    () => (editingPolicy ? policyToForm(editingPolicy) : undefined),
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

  async function runBusy(setBusy: (v: boolean) => void, fn: () => Promise<void>): Promise<boolean> {
    setBusy(true);
    onError(null);
    try {
      await fn();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setBusy(false);
    }
  }

  const handleConfirmDelete = async (): Promise<void> => {
    if (!pendingDelete) return;
    const { kind, id } = pendingDelete;
    await runBusy(setBusyDelete, async () => {
      if (kind === "policy") await deleteArchivePolicy(id, { csrfToken });
      else if (kind === "rollup") await deleteArchiveRollup(id, { csrfToken });
      else if (kind === "snapshot") await deleteArchiveSnapshot(id, { csrfToken });
      else await deleteArchiveReport(id, { csrfToken });
      if (kind === "policy" && editingPolicy?.id === id) {
        editOpenerRef.current = null;
        setEditingPolicy(null);
      }
      setPendingDelete(null);
      await refreshAll();
    });
  };

  const kindLabel = (kind: ArchiveDeleteTarget["kind"]): string =>
    kind === "policy"
      ? t("archive.kind_policy")
      : kind === "rollup"
        ? t("archive.kind_rollup")
        : kind === "snapshot"
          ? t("archive.kind_snapshot")
          : t("archive.kind_report");

  const handleCreatePolicy = (p: CreateArchivePolicyRequest): Promise<boolean> =>
    runBusy(setBusySave, async () => {
      const res = await createArchivePolicy(p, { csrfToken });
      setCreatingPolicy(false);
      setActionNotice(t("archive.notice_saved", { kind: t("archive.kind_policy"), id: res.policy.id }));
      await refreshAll();
    });

  const handleUpdatePolicy = (id: string, p: UpdateArchivePolicyRequest): Promise<boolean> =>
    runBusy(setBusySave, async () => {
      const res = await updateArchivePolicy(id, p, { csrfToken });
      setEditingPolicy(null);
      setActionNotice(t("archive.notice_saved", { kind: t("archive.kind_policy"), id: res.policy.id }));
      await refreshAll();
    });

  const handlePrune = (policyId?: string): void => {
    void runBusy(setBusyAction, async () => {
      const res = (await pruneArchivePolicies(policyId ? { policy_id: policyId } : {}, { csrfToken })).result;
      setActionNotice(
        t("archive.notice_pruned", {
          policies: formatNumber(res.policies_pruned),
          rollups: formatNumber(res.rollups_deleted),
          digests: formatNumber(res.digests_deleted),
          reports: formatNumber(res.reports_deleted),
          files: formatNumber(res.files_removed),
          failed: formatNumber(res.files_failed),
        })
      );
      await refreshAll();
    });
  };

  const handleCompactRollup = (p: CompactArchiveRollupRequest): Promise<boolean> =>
    runBusy(setBusyAction, async () => {
      const res = await compactArchiveRollup(p, { csrfToken });
      setActionNotice(t("archive.notice_saved", { kind: t("archive.kind_rollup"), id: res.rollup.id }));
      await refreshAll();
    });

  const handleSealSnapshot = (p: SealArchiveSnapshotRequest): Promise<boolean> =>
    runBusy(setBusyAction, async () => {
      const res = await sealArchiveSnapshot(p, { csrfToken });
      setActionNotice(t("archive.notice_saved", { kind: t("archive.kind_snapshot"), id: res.snapshot.id }));
      await refreshAll();
    });

  const handleVerifySnapshot = (id: string): void => {
    void runBusy(setBusyAction, async () => {
      await verifyArchiveSnapshot(id, {}, { csrfToken });
      setActionNotice(t("archive.notice_verified", { id }));
      await loadPanelData();
    });
  };

  const handleExportSnapshot = (id: string): void => {
    if (!isAdmin) return;
    void runBusy(setBusyAction, async () => {
      const dl = await exportArchiveSnapshot(id);
      triggerArchiveDownload(dl);
      setActionNotice(t("archive.notice_exported", { filename: dl.filename }));
    });
  };

  const handleGenerateReport = (p: GenerateArchiveReportRequest): Promise<boolean> =>
    runBusy(setBusyAction, async () => {
      const res = await generateArchiveReport(p, { csrfToken });
      setActionNotice(t("archive.notice_saved", { kind: t("archive.kind_report"), id: res.report.id }));
      await refreshAll();
    });

  const handleExportReport = (id: string, format: ArchiveReportExportFormat): void => {
    void runBusy(setBusyAction, async () => {
      const dl = await exportArchiveReport(id, format);
      triggerArchiveDownload(dl);
      setActionNotice(t("archive.notice_exported", { filename: dl.filename }));
    });
  };

  const fmtStat = (v: number): string => (Number.isFinite(v) ? v.toFixed(1) : "—");

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="archive-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="archive-heading" className="syn-title">{t("archive.title")}</h2>
            <p className="syn-subtitle">{t("archive.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("archive.count_badge", { count: formatNumber(localPolicyCount) })}</span>
            <span className={`syn-badge ${localModuleAvailable ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
              {localModuleAvailable ? t("archive.module_online_badge") : t("archive.module_offline_badge")}
            </span>
            {isAdmin ? (
              <>
                <button id="archive-policy-new-btn" className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => { setEditingPolicy(null); setCreatingPolicy((v) => !v); }}>
                  {t("archive.policy_new")}
                </button>
                <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction} onClick={() => handlePrune()}>
                  {t("archive.prune_button")}
                </button>
              </>
            ) : null}
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("archive.refreshing") : t("archive.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("archive.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("archive.module_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("archive.operator_hint")}</p> : null}
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="archive-filter-project">{t("archive.filter_project_label")}</label>
            <select id="archive-filter-project" name="archive_filter_project" className="syn-input" value={filterProject} onChange={(e) => setFilterProject(e.target.value)}>
              <option value="">{t("archive.filter_all_projects")}</option>
              {projectOptions.map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </div>
        </div>
      </section>

      {isAdmin && creatingPolicy ? <ArchivePolicyForm mode="create" busy={busySave} onSubmitCreate={handleCreatePolicy} onCancel={() => setCreatingPolicy(false)} /> : null}
      {isAdmin && editingPolicy && editInitial ? <ArchivePolicyForm mode="edit" initial={editInitial} editingPolicy={editingPolicy} busy={busySave} onSubmitUpdate={handleUpdatePolicy} onCancel={() => setEditingPolicy(null)} /> : null}
      {!isAdmin && actionNotice ? <div className="syn-alert syn-alert-ok" role="status">{actionNotice}</div> : null}

      <section className="syn-card" aria-labelledby="archive-policies-heading">
        <div className="syn-stack">
          <div><h3 id="archive-policies-heading" className="syn-title">{t("archive.policies_title")}</h3><p className="syn-subtitle">{t("archive.policies_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("archive.policies_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("archive.policies_col_policy")}</th><th scope="col">{t("archive.policies_col_scope")}</th><th scope="col">{t("archive.policies_col_metric")}</th>
                <th scope="col">{t("archive.policies_col_retention")}</th><th scope="col">{t("archive.policies_col_status")}</th><th scope="col">{t("archive.policies_col_pruned")}</th>{isAdmin ? <th scope="col">{t("archive.policies_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {policies.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("archive.policies_empty")}</td></tr> : policies.map((pol) => (
                  <tr key={pol.id}>
                    <td data-label={t("archive.policies_col_policy")}><span className="syn-mono syn-ref syn-project-id">{pol.id}</span> · {pol.name}</td>
                    <td data-label={t("archive.policies_col_scope")} className="syn-mono syn-ref"><span className="syn-nowrap">{pol.project_id}</span>/<span className="syn-nowrap">{pol.node_id}</span></td>
                    <td data-label={t("archive.policies_col_metric")} className="syn-nowrap">{pol.metric_kind} / {pol.window_kind}</td>
                    <td data-label={t("archive.policies_col_retention")} className="syn-nowrap">{t("archive.policy_days", { days: formatNumber(pol.retention_days) })}</td>
                    <td data-label={t("archive.policies_col_status")}><span className={`${badgeClassForPolicyEnabled(pol.enabled)} syn-nowrap`}>{pol.enabled ? t("archive.policy_enabled") : t("archive.policy_disabled")}</span></td>
                    <td data-label={t("archive.policies_col_pruned")} className="syn-mono syn-nowrap">{pol.last_pruned_at || "—"}</td>
                    {isAdmin ? (
                      <td data-label={t("archive.policies_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" onClick={(ev) => { editOpenerRef.current = ev.currentTarget; setCreatingPolicy(false); setEditingPolicy(pol); }}>{t("archive.action_edit")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction} onClick={() => handlePrune(pol.id)}>{t("archive.action_prune")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "policy", id: pol.id })}>{t("archive.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="archive-rollups-heading">
        <div className="syn-stack">
          <div><h3 id="archive-rollups-heading" className="syn-title">{t("archive.rollups_title")}</h3><p className="syn-subtitle">{t("archive.rollups_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("archive.rollups_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("archive.rollups_col_rollup")}</th><th scope="col">{t("archive.rollups_col_scope")}</th><th scope="col">{t("archive.rollups_col_metric")}</th>
                <th scope="col">{t("archive.rollups_col_stats")}</th><th scope="col">{t("archive.rollups_col_samples")}</th><th scope="col">{t("archive.rollups_col_digest")}</th>{isAdmin ? <th scope="col">{t("archive.rollups_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {rollups.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("archive.rollups_empty")}</td></tr> : rollups.map((r) => (
                  <tr key={r.id}>
                    <td data-label={t("archive.rollups_col_rollup")}><span className="syn-mono syn-ref syn-project-id">{r.id}</span></td>
                    <td data-label={t("archive.rollups_col_scope")} className="syn-mono syn-ref"><span className="syn-nowrap">{r.project_id}</span>/<span className="syn-nowrap">{r.node_id}</span></td>
                    <td data-label={t("archive.rollups_col_metric")} className="syn-nowrap">{r.metric_kind} / {r.window_kind}</td>
                    <td data-label={t("archive.rollups_col_stats")} className="syn-mono syn-nowrap">{fmtStat(r.min_value)} / {fmtStat(r.avg_value)} / {fmtStat(r.p95_value)} / {fmtStat(r.max_value)}</td>
                    <td data-label={t("archive.rollups_col_samples")} className="syn-nowrap">{formatNumber(r.sample_count)}</td>
                    <td data-label={t("archive.rollups_col_digest")} className="syn-mono syn-nowrap" title={r.rollup_sha256}>{truncateArchiveHash(r.rollup_sha256)}</td>
                    {isAdmin ? <td data-label={t("archive.rollups_col_actions")}><button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "rollup", id: r.id })}>{t("archive.action_delete")}</button></td> : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="archive-snapshots-heading">
        <div className="syn-stack">
          <div><h3 id="archive-snapshots-heading" className="syn-title">{t("archive.snapshots_title")}</h3><p className="syn-subtitle">{t("archive.snapshots_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("archive.snapshots_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("archive.snapshots_col_snapshot")}</th><th scope="col">{t("archive.snapshots_col_seq")}</th><th scope="col">{t("archive.snapshots_col_entries")}</th>
                <th scope="col">{t("archive.snapshots_col_digest")}</th><th scope="col">{t("archive.snapshots_col_verified")}</th>{isAdmin ? <th scope="col">{t("archive.snapshots_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {snapshots.length === 0 ? <tr><td colSpan={isAdmin ? 6 : 5}>{t("archive.snapshots_empty")}</td></tr> : snapshots.map((s) => (
                  <tr key={s.id}>
                    <td data-label={t("archive.snapshots_col_snapshot")}><span className="syn-mono syn-ref syn-project-id">{s.id}</span></td>
                    <td data-label={t("archive.snapshots_col_seq")} className="syn-mono syn-nowrap">{formatNumber(s.first_seq)}–{formatNumber(s.last_seq)}</td>
                    <td data-label={t("archive.snapshots_col_entries")} className="syn-nowrap">{formatNumber(s.entry_count)}</td>
                    <td data-label={t("archive.snapshots_col_digest")} className="syn-mono syn-nowrap" title={s.snapshot_sha256}>{truncateArchiveHash(s.snapshot_sha256)}</td>
                    <td data-label={t("archive.snapshots_col_verified")}><span className={`${badgeClassForVerified(s.verified)} syn-nowrap`}>{s.verified ? t("archive.snapshot_verified") : t("archive.snapshot_unverified")}</span></td>
                    {isAdmin ? (
                      <td data-label={t("archive.snapshots_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction || !localModuleAvailable} onClick={() => handleVerifySnapshot(s.id)}>{t("archive.action_verify")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction} onClick={() => handleExportSnapshot(s.id)}>{t("archive.action_export_json")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "snapshot", id: s.id })}>{t("archive.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="archive-reports-heading">
        <div className="syn-stack">
          <div><h3 id="archive-reports-heading" className="syn-title">{t("archive.reports_title")}</h3><p className="syn-subtitle">{t("archive.reports_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("archive.reports_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("archive.reports_col_report")}</th><th scope="col">{t("archive.reports_col_period")}</th><th scope="col">{t("archive.reports_col_status")}</th>
                <th scope="col">{t("archive.reports_col_redactions")}</th><th scope="col">{t("archive.reports_col_summary")}</th><th scope="col">{t("archive.reports_col_digest")}</th><th scope="col">{t("archive.reports_col_actions")}</th>
              </tr></thead>
              <tbody>
                {reports.length === 0 ? <tr><td colSpan={7}>{t("archive.reports_empty")}</td></tr> : reports.map((rp) => (
                  <tr key={rp.id}>
                    <td data-label={t("archive.reports_col_report")}><span className="syn-mono syn-ref syn-project-id">{rp.id}</span></td>
                    <td data-label={t("archive.reports_col_period")} className="syn-mono syn-nowrap">{rp.period_label}</td>
                    <td data-label={t("archive.reports_col_status")}><span className={`${badgeClassForComplianceStatus(rp.overall_status)} syn-nowrap`}>{rp.overall_status}</span></td>
                    <td data-label={t("archive.reports_col_redactions")} className="syn-nowrap">{formatNumber(rp.redactions_applied)}</td>
                    <td data-label={t("archive.reports_col_summary")} className="syn-ref">{parseReportSummaryCounts(rp.summary_json)}</td>
                    <td data-label={t("archive.reports_col_digest")} className="syn-mono syn-nowrap" title={rp.content_sha256}>{truncateArchiveHash(rp.content_sha256)}</td>
                    <td data-label={t("archive.reports_col_actions")}><div className="syn-actions">
                      <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction} onClick={() => handleExportReport(rp.id, "json")}>{t("archive.action_export_json")}</button>
                      <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction} onClick={() => handleExportReport(rp.id, "markdown")}>{t("archive.action_export_md")}</button>
                      {isAdmin ? <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "report", id: rp.id })}>{t("archive.action_delete")}</button> : null}
                    </div></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? (
        <ArchiveActionsForms
          moduleAvailable={localModuleAvailable}
          busy={busyAction}
          actionNotice={actionNotice}
          onCompactRollup={handleCompactRollup}
          onSealSnapshot={handleSealSnapshot}
          onGenerateReport={handleGenerateReport}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null}
        title={t("archive.confirm_delete_title")}
        description={pendingDelete ? t("archive.confirm_delete_body", { kind: kindLabel(pendingDelete.kind), id: pendingDelete.id }) : ""}
        confirmLabel={t("archive.confirm_delete_accept")}
        cancelLabel={t("archive.confirm_cancel")}
        busy={busyDelete}
        onConfirm={() => void handleConfirmDelete()}
        onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
