import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isModuleNotRunningError } from "../api";
import { useI18n } from "../i18n";
import {
  type CreateSecurityLAPITargetRequest, type EvaluateSecurityIntrusionRequest,
  type EvaluateSecurityScoreRequest, type PublishSecurityAnomalyRequest,
  type SecurityAuditScoreRecord, type SecurityBlocklistRecord,
  type SecurityFIMBaselineRecord, type SecurityFIMFileEntry,
  type SecurityFindingRecord, type SecurityLAPITargetView,
  type UpdateSecurityLAPITargetRequest, type UpsertSecurityBlocklistRequest,
  type UpsertSecurityFIMBaselineRequest,
  createSecurityLAPITarget, deleteSecurityBlocklistEntry, deleteSecurityFIMBaseline,
  deleteSecurityFinding, deleteSecurityLAPITarget, deleteSecurityScore,
  evaluateSecurityFIMBaseline, evaluateSecurityIntrusion, evaluateSecurityScore,
  getSecurityStatus, listSecurityBlocklist, listSecurityFIMBaselines,
  listSecurityFindings, listSecurityLAPITargets, listSecurityScores,
  probeSecurityLAPITarget, publishSecurityAnomaly, resolveSecurityFinding,
  updateSecurityLAPITarget, upsertSecurityBlocklistEntry, upsertSecurityFIMBaseline,
} from "../securityApi";
import {
  SECURITY_FINDING_CATEGORIES, SECURITY_FINDING_STATUSES,
  badgeClassForBlocklistStatus, badgeClassForFIMStatus, badgeClassForFindingSeverity,
  badgeClassForFindingStatus, badgeClassForLAPI, badgeClassForScoreGrade,
  formatLAPISummary, formatScorePenalties, lapiTargetToForm, truncateSecurityDigest,
} from "../securityHelpers";
import { restoreFormFocus } from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import { SecurityActionsForms } from "./SecurityActionsForms";
import { SecOpsLAPITargetForm } from "./SecurityForms";

type SecurityDeleteTarget =
  | { kind: "lapi"; id: string } | { kind: "fim"; id: string }
  | { kind: "blocklist"; id: string } | { kind: "finding"; id: string }
  | { kind: "score"; id: string };

export interface SecurityPanelProps {
  openFindingCount: number;
  moduleAvailable: boolean;
  applierAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function SecurityPanel({
  openFindingCount, moduleAvailable, applierAvailable, isAdmin, csrfToken, onReload, onError,
}: SecurityPanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const [filterProject, setFilterProject] = useState("");
  const [filterNode, setFilterNode] = useState("");
  const [filterBlStatus, setFilterBlStatus] = useState("");
  const [filterFindingCat, setFilterFindingCat] = useState("");
  const [filterFindingStatus, setFilterFindingStatus] = useState("");

  const [targets, setTargets] = useState<SecurityLAPITargetView[]>([]);
  const [baselines, setBaselines] = useState<SecurityFIMBaselineRecord[]>([]);
  const [blocklist, setBlocklist] = useState<SecurityBlocklistRecord[]>([]);
  const [findings, setFindings] = useState<SecurityFindingRecord[]>([]);
  const [scores, setScores] = useState<SecurityAuditScoreRecord[]>([]);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [localApplierAvailable, setLocalApplierAvailable] = useState(applierAvailable);
  const [localOpenCount, setLocalOpenCount] = useState(openFindingCount);

  const [reloading, setReloading] = useState(false);
  const [creatingTarget, setCreatingTarget] = useState(false);
  const [editingTarget, setEditingTarget] = useState<SecurityLAPITargetView | null>(null);
  const [evalBaselineId, setEvalBaselineId] = useState<string | null>(null);
  const [busySave, setBusySave] = useState(false);
  const [busyAction, setBusyAction] = useState(false);
  const [busyDelete, setBusyDelete] = useState(false);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [deleteApprovalId, setDeleteApprovalId] = useState("");
  const [pendingDelete, setPendingDelete] = useState<SecurityDeleteTarget | null>(null);
  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const editingId = editingTarget?.id ?? null;

  useEffect(() => {
    setLocalOpenCount(openFindingCount); setLocalModuleAvailable(moduleAvailable); setLocalApplierAvailable(applierAvailable);
  }, [openFindingCount, moduleAvailable, applierAvailable]);
  useEffect(() => {
    if (editingId === null && editOpenerRef.current) { restoreFormFocus(editOpenerRef.current); editOpenerRef.current = null; }
  }, [editingId]);
  useEffect(() => () => { setDeleteApprovalId(""); }, []);

  const loadPanelData = useCallback(async () => {
    const [statusRes, lapiRes, fimRes, blRes, findRes, scoreRes] = await Promise.allSettled([
      getSecurityStatus({ nodeId: filterNode || undefined }),
      listSecurityLAPITargets({ nodeId: filterNode || undefined, limit: 100 }),
      listSecurityFIMBaselines({ projectId: filterProject || undefined, nodeId: filterNode || undefined, limit: 100 }),
      listSecurityBlocklist({ projectId: filterProject || undefined, nodeId: filterNode || undefined, status: filterBlStatus || undefined, limit: 100 }),
      listSecurityFindings({ projectId: filterProject || undefined, nodeId: filterNode || undefined, category: filterFindingCat || undefined, status: filterFindingStatus || undefined, limit: 100 }),
      listSecurityScores({ projectId: filterProject || undefined, nodeId: filterNode || undefined, limit: 100 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
      setLocalApplierAvailable(Boolean(statusRes.value.applier_available));
      setLocalOpenCount(statusRes.value.open_finding_count ?? 0);
    } else if (isModuleNotRunningError(statusRes.reason)) { setLocalModuleAvailable(false); setLocalApplierAvailable(false); }
    else onError(statusRes.reason);
    if (lapiRes.status === "fulfilled") setTargets(lapiRes.value.targets || []);
    else if (!isModuleNotRunningError(lapiRes.reason)) onError(lapiRes.reason);
    if (fimRes.status === "fulfilled") setBaselines(fimRes.value.baselines || []);
    else if (!isModuleNotRunningError(fimRes.reason)) onError(fimRes.reason);
    if (blRes.status === "fulfilled") setBlocklist(blRes.value.entries || []);
    else if (!isModuleNotRunningError(blRes.reason)) onError(blRes.reason);
    if (findRes.status === "fulfilled") setFindings(findRes.value.findings || []);
    else if (!isModuleNotRunningError(findRes.reason)) onError(findRes.reason);
    if (scoreRes.status === "fulfilled") setScores(scoreRes.value.scores || []);
    else if (!isModuleNotRunningError(scoreRes.reason)) onError(scoreRes.reason);
  }, [filterProject, filterNode, filterBlStatus, filterFindingCat, filterFindingStatus, onError]);

  useEffect(() => { void loadPanelData(); }, [loadPanelData]);

  const projectOptions = useMemo(() => {
    const ids = new Set<string>();
    for (const b of baselines) if (b.project_id) ids.add(b.project_id);
    for (const e of blocklist) if (e.project_id) ids.add(e.project_id);
    for (const f of findings) if (f.project_id) ids.add(f.project_id);
    for (const s of scores) if (s.project_id) ids.add(s.project_id);
    return [...ids].sort();
  }, [baselines, blocklist, findings, scores]);
  const nodeOptions = useMemo(() => {
    const ids = new Set<string>();
    for (const l of targets) if (l.node_id) ids.add(l.node_id);
    for (const b of baselines) if (b.node_id) ids.add(b.node_id);
    for (const e of blocklist) if (e.node_id) ids.add(e.node_id);
    for (const f of findings) if (f.node_id) ids.add(f.node_id);
    for (const s of scores) if (s.node_id) ids.add(s.node_id);
    return [...ids].sort();
  }, [targets, baselines, blocklist, findings, scores]);
  const editInitial = useMemo(() => (editingTarget ? lapiTargetToForm(editingTarget) : undefined), [editingTarget]);

  async function refreshAll(): Promise<void> {
    setReloading(true); onError(null);
    try { await onReload(); await loadPanelData(); } finally { setReloading(false); }
  }
  async function runBusy(setBusy: (v: boolean) => void, fn: () => Promise<void>, onCatch?: () => void): Promise<boolean> {
    setBusy(true); onError(null);
    try { await fn(); return true; } catch (err) { onCatch?.(); onError(err); return false; } finally { setBusy(false); }
  }
  const closeDeleteModal = (): void => { setPendingDelete(null); setDeleteApprovalId(""); };

  const handleConfirmDelete = async (): Promise<void> => {
    if (!pendingDelete) return;
    const { kind, id } = pendingDelete;
    const apr = deleteApprovalId;
    await runBusy(setBusyDelete, async () => {
      if (kind === "lapi") await deleteSecurityLAPITarget(id, { csrfToken });
      else if (kind === "fim") await deleteSecurityFIMBaseline(id, { csrfToken });
      else if (kind === "blocklist") await deleteSecurityBlocklistEntry(id, apr, { csrfToken });
      else if (kind === "finding") await deleteSecurityFinding(id, { csrfToken });
      else await deleteSecurityScore(id, { csrfToken });
      if (kind === "lapi" && editingTarget?.id === id) { editOpenerRef.current = null; setEditingTarget(null); }
      if (kind === "fim" && evalBaselineId === id) setEvalBaselineId(null);
      closeDeleteModal(); await refreshAll();
    }, closeDeleteModal);
  };

  const handleCreateLAPI = (p: CreateSecurityLAPITargetRequest): Promise<boolean> => runBusy(setBusySave, async () => {
    const res = await createSecurityLAPITarget(p, { csrfToken }); setCreatingTarget(false);
    setActionNotice(t("secops.actions_saved_notice", { kind: "LAPI target", id: res.target.id })); await refreshAll();
  });
  const handleUpdateLAPI = (id: string, p: UpdateSecurityLAPITargetRequest): Promise<boolean> => runBusy(setBusySave, async () => {
    const res = await updateSecurityLAPITarget(id, p, { csrfToken }); setEditingTarget(null);
    setActionNotice(t("secops.actions_saved_notice", { kind: "LAPI target", id: res.target.id })); await refreshAll();
  });
  const handleProbeLAPI = (id: string): void => { void runBusy(setBusyAction, async () => { await probeSecurityLAPITarget(id, { csrfToken }); await loadPanelData(); }); };
  const handleUpsertFIM = (p: UpsertSecurityFIMBaselineRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await upsertSecurityFIMBaseline(p, { csrfToken });
    setActionNotice(t("secops.actions_saved_notice", { kind: "FIM baseline", id: res.baseline.id })); await loadPanelData();
  });
  const handleEvaluateFIM = (id: string, observed: SecurityFIMFileEntry[]): Promise<boolean> => runBusy(setBusyAction, async () => {
    const s = (await evaluateSecurityFIMBaseline(id, observed, { csrfToken })).evaluation.summary;
    setActionNotice(t("secops.actions_fim_eval_notice", { id, unchanged: formatNumber(s.unchanged), modified: formatNumber(s.modified), added: formatNumber(s.added), removed: formatNumber(s.removed) }));
    await refreshAll();
  });
  const handleUpsertBlocklist = (p: UpsertSecurityBlocklistRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await upsertSecurityBlocklistEntry(p, { csrfToken });
    setActionNotice(t("secops.actions_saved_notice", { kind: "blocklist entry", id: res.entry.id })); await refreshAll();
  });
  const handleResolveFinding = (id: string): void => { void runBusy(setBusyAction, async () => {
    await resolveSecurityFinding(id, { csrfToken });
    setActionNotice(t("secops.actions_resolved_notice", { id })); await refreshAll();
  }); };
  const handleEvaluateIntrusion = (p: EvaluateSecurityIntrusionRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const ev = (await evaluateSecurityIntrusion(p, { csrfToken })).evaluation;
    setActionNotice(t("secops.actions_int_notice", { severity: ev.severity, inWindow: formatNumber(ev.in_window_events), ssh: formatNumber(ev.ssh_failures), root: formatNumber(ev.root_ssh_failures) }));
    await refreshAll();
  });
  const handlePublishAnomaly = (p: PublishSecurityAnomalyRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    await publishSecurityAnomaly(p, { csrfToken });
    setActionNotice(t("secops.actions_anom_notice", { code: p.code ?? "anomaly" })); await refreshAll();
  });
  const handleEvaluateScore = (p: EvaluateSecurityScoreRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const s = (await evaluateSecurityScore(p, { csrfToken })).score;
    setActionNotice(t("secops.actions_score_notice", { project: s.project_id, node: s.node_id, score: formatNumber(s.score), grade: s.grade }));
    await loadPanelData();
  });

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="secops-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="secops-heading" className="syn-title">{t("secops.title")}</h2>
            <p className="syn-subtitle">{t("secops.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("secops.count_badge", { count: formatNumber(localOpenCount) })}</span>
            <span className={`syn-badge ${localApplierAvailable ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
              {localApplierAvailable ? t("secops.applier_online_badge") : t("secops.applier_offline_badge")}
            </span>
            {isAdmin ? (
              <button id="secops-lapi-new-btn" className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => { setEditingTarget(null); setCreatingTarget((v) => !v); }}>
                {t("secops.lapi_new")}
              </button>
            ) : null}
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("secops.refreshing") : t("secops.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("secops.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("secops.module_unavailable")}</div> : null}
        {localModuleAvailable && !localApplierAvailable ? <div className="syn-alert syn-alert-warn" role="status">{t("secops.applier_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("secops.operator_hint")}</p> : null}
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="secops-filter-project">{t("secops.filter_project_label")}</label>
            <select id="secops-filter-project" name="secops_filter_project" className="syn-input" value={filterProject} onChange={(e) => setFilterProject(e.target.value)}>
              <option value="">{t("secops.filter_all_projects")}</option>
              {projectOptions.map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="secops-filter-node">{t("secops.filter_node_label")}</label>
            <select id="secops-filter-node" name="secops_filter_node" className="syn-input" value={filterNode} onChange={(e) => setFilterNode(e.target.value)}>
              <option value="">{t("secops.filter_all_nodes")}</option>
              {nodeOptions.map((n) => <option key={n} value={n}>{n}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="secops-filter-bl-status">{t("secops.filter_bl_status_label")}</label>
            <select id="secops-filter-bl-status" name="secops_filter_bl_status" className="syn-input" value={filterBlStatus} onChange={(e) => setFilterBlStatus(e.target.value)}>
              <option value="">{t("secops.filter_all_states")}</option>
              <option value="applied">applied</option><option value="disabled">disabled</option><option value="failed">failed</option>
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="secops-filter-finding-cat">{t("secops.filter_finding_cat_label")}</label>
            <select id="secops-filter-finding-cat" name="secops_filter_finding_cat" className="syn-input" value={filterFindingCat} onChange={(e) => setFilterFindingCat(e.target.value)}>
              <option value="">{t("secops.filter_all")}</option>
              {SECURITY_FINDING_CATEGORIES.map((c) => <option key={c} value={c}>{c}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="secops-filter-finding-status">{t("secops.filter_finding_status_label")}</label>
            <select id="secops-filter-finding-status" name="secops_filter_finding_status" className="syn-input" value={filterFindingStatus} onChange={(e) => setFilterFindingStatus(e.target.value)}>
              <option value="">{t("secops.filter_all_states")}</option>
              {SECURITY_FINDING_STATUSES.map((s) => <option key={s} value={s}>{s}</option>)}
            </select>
          </div>
          {isAdmin ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor="secops-delete-approval-id">{t("secops.delete_approval_label")}</label>
              <input id="secops-delete-approval-id" name="secops_delete_approval_id" className="syn-input syn-mono" maxLength={128} autoComplete="off" value={deleteApprovalId} onChange={(e) => setDeleteApprovalId(e.target.value)} aria-describedby="secops-delete-approval-hint" />
              <p id="secops-delete-approval-hint" className="syn-subtitle">{t("secops.delete_approval_hint")}</p>
            </div>
          ) : null}
        </div>
      </section>

      {isAdmin && creatingTarget ? <SecOpsLAPITargetForm mode="create" busy={busySave} onSubmitCreate={handleCreateLAPI} onCancel={() => setCreatingTarget(false)} /> : null}
      {isAdmin && editingTarget && editInitial ? <SecOpsLAPITargetForm mode="edit" initial={editInitial} editingTarget={editingTarget} busy={busySave} onSubmitUpdate={handleUpdateLAPI} onCancel={() => setEditingTarget(null)} /> : null}

      <section className="syn-card" aria-labelledby="secops-scores-heading">
        <div className="syn-stack">
          <div><h3 id="secops-scores-heading" className="syn-title">{t("secops.scores_title")}</h3><p className="syn-subtitle">{t("secops.scores_subtitle")}</p></div>
          {scores.length === 0 ? <p className="syn-subtitle">{t("secops.scores_empty")}</p> : (
            <div className="syn-widget-grid">
              {scores.map((s) => (
                <article key={s.id} className="syn-widget-tile">
                  <div className="syn-widget-head">
                    <span className="syn-widget-title syn-mono syn-ref syn-project-id">{s.project_id}/{s.node_id}</span>
                    <span className={`${badgeClassForScoreGrade(s.grade)} syn-nowrap`}>{t("secops.score_grade", { grade: s.grade })}</span>
                  </div>
                  <div className="syn-widget-meta">
                    <span>{t("secops.score_label", { score: formatNumber(s.score) })}</span>
                    <span>{t("secops.score_meta", { fim: formatNumber(s.fim_drift_count), intrusion: formatNumber(s.open_intrusion_count), failed: formatNumber(s.failed_blocklist_count) })}</span>
                    <span>{t("secops.score_flags", { lapi: s.lapi_reachable ? t("secops.flag_yes") : t("secops.flag_no"), guard: s.anti_lockout_active ? t("secops.flag_yes") : t("secops.flag_no") })}</span>
                    <span>{t("secops.score_penalties", { penalties: formatScorePenalties(s.penalties_json) })}</span>
                  </div>
                  {isAdmin ? <div className="syn-actions"><button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "score", id: s.id })}>{t("secops.action_delete")}</button></div> : null}
                </article>
              ))}
            </div>
          )}
        </div>
      </section>

      <section className="syn-card" aria-labelledby="secops-lapi-heading">
        <div className="syn-stack">
          <div><h3 id="secops-lapi-heading" className="syn-title">{t("secops.lapi_title")}</h3><p className="syn-subtitle">{t("secops.lapi_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("secops.lapi_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("secops.lapi_col_target")}</th><th scope="col">{t("secops.lapi_col_node")}</th><th scope="col">{t("secops.lapi_col_mode")}</th>
                <th scope="col">{t("secops.lapi_col_config")}</th><th scope="col">{t("secops.lapi_col_status")}</th><th scope="col">{t("secops.lapi_col_summary")}</th>{isAdmin ? <th scope="col">{t("secops.lapi_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {targets.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("secops.lapi_empty")}</td></tr> : targets.map((l) => (
                  <tr key={l.id}>
                    <td data-label={t("secops.lapi_col_target")}><span className="syn-mono syn-ref syn-project-id">{l.id}</span> · {l.name}</td>
                    <td data-label={t("secops.lapi_col_node")} className="syn-mono syn-nowrap">{l.node_id}</td>
                    <td data-label={t("secops.lapi_col_mode")} className="syn-nowrap">{l.endpoint_mode} / {l.auth_scheme}</td>
                    <td data-label={t("secops.lapi_col_config")} className="syn-nowrap">{l.endpoint_configured ? t("secops.lapi_cfg_url") : t("secops.lapi_cfg_no_url")} · {l.credentials_configured ? t("secops.lapi_cfg_cred") : t("secops.lapi_cfg_no_cred")}</td>
                    <td data-label={t("secops.lapi_col_status")}><span className={`${badgeClassForLAPI(l.enabled, l.last_reachable)} syn-nowrap`}>{!l.enabled ? t("secops.lapi_status_disabled") : l.last_reachable ? t("secops.lapi_status_ok") : t("secops.lapi_status_warn")}</span></td>
                    <td data-label={t("secops.lapi_col_summary")} className="syn-mono syn-ref">{formatLAPISummary(l.last_summary)}</td>
                    {isAdmin ? (
                      <td data-label={t("secops.lapi_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction || !localModuleAvailable} onClick={() => handleProbeLAPI(l.id)}>{t("secops.lapi_probe")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={(ev) => { editOpenerRef.current = ev.currentTarget; setCreatingTarget(false); setEditingTarget(l); }}>{t("secops.action_edit")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "lapi", id: l.id })}>{t("secops.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="secops-fim-heading">
        <div className="syn-stack">
          <div><h3 id="secops-fim-heading" className="syn-title">{t("secops.fim_title")}</h3><p className="syn-subtitle">{t("secops.fim_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("secops.fim_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("secops.fim_col_baseline")}</th><th scope="col">{t("secops.fim_col_scope")}</th><th scope="col">{t("secops.fim_col_digest")}</th>
                <th scope="col">{t("secops.fim_col_counts")}</th><th scope="col">{t("secops.fim_col_status")}</th>{isAdmin ? <th scope="col">{t("secops.fim_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {baselines.length === 0 ? <tr><td colSpan={isAdmin ? 6 : 5}>{t("secops.fim_empty")}</td></tr> : baselines.map((b) => (
                  <tr key={b.id}>
                    <td data-label={t("secops.fim_col_baseline")}><span className="syn-mono syn-ref syn-project-id">{b.id}</span> · {b.name}</td>
                    <td data-label={t("secops.fim_col_scope")} className="syn-mono syn-ref">{b.project_id}/{b.node_id}</td>
                    <td data-label={t("secops.fim_col_digest")} className="syn-mono syn-nowrap">{truncateSecurityDigest(b.baseline_sha256)}</td>
                    <td data-label={t("secops.fim_col_counts")} className="syn-nowrap">{formatNumber(b.last_modified_count)} / {formatNumber(b.last_added_count)} / {formatNumber(b.last_removed_count)}</td>
                    <td data-label={t("secops.fim_col_status")}><span className={`${badgeClassForFIMStatus(b.last_status)} syn-nowrap`}>{b.last_status || "unknown"}</span></td>
                    {isAdmin ? (
                      <td data-label={t("secops.fim_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setEvalBaselineId(b.id)}>{t("secops.fim_evaluate")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "fim", id: b.id })}>{t("secops.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="secops-blocklist-heading">
        <div className="syn-stack">
          <div><h3 id="secops-blocklist-heading" className="syn-title">{t("secops.blocklist_title")}</h3><p className="syn-subtitle">{t("secops.blocklist_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("secops.blocklist_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("secops.blocklist_col_entry")}</th><th scope="col">{t("secops.blocklist_col_target")}</th><th scope="col">{t("secops.blocklist_col_proto")}</th>
                <th scope="col">{t("secops.blocklist_col_tier")}</th><th scope="col">{t("secops.blocklist_col_status")}</th><th scope="col">{t("secops.blocklist_col_digest")}</th>{isAdmin ? <th scope="col">{t("secops.blocklist_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {blocklist.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("secops.blocklist_empty")}</td></tr> : blocklist.map((e) => (
                  <tr key={e.id}>
                    <td data-label={t("secops.blocklist_col_entry")}><span className="syn-mono syn-ref syn-project-id">{e.id}</span></td>
                    <td data-label={t("secops.blocklist_col_target")} className="syn-mono syn-ref">{e.cidr_or_ip}</td>
                    <td data-label={t("secops.blocklist_col_proto")} className="syn-nowrap">{e.protocol}/{e.port}</td>
                    <td data-label={t("secops.blocklist_col_tier")} className="syn-nowrap">{e.autonomy_tier}</td>
                    <td data-label={t("secops.blocklist_col_status")}><span className={`${badgeClassForBlocklistStatus(e.current_status)} syn-nowrap`}>{e.current_status}</span></td>
                    <td data-label={t("secops.blocklist_col_digest")} className="syn-mono syn-nowrap">{truncateSecurityDigest(e.plan_sha256)}</td>
                    {isAdmin ? <td data-label={t("secops.blocklist_col_actions")}><button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "blocklist", id: e.id })}>{t("secops.action_delete")}</button></td> : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="secops-findings-heading">
        <div className="syn-stack">
          <div><h3 id="secops-findings-heading" className="syn-title">{t("secops.findings_title")}</h3><p className="syn-subtitle">{t("secops.findings_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("secops.findings_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("secops.findings_col_finding")}</th><th scope="col">{t("secops.findings_col_category")}</th><th scope="col">{t("secops.findings_col_severity")}</th>
                <th scope="col">{t("secops.findings_col_status")}</th><th scope="col">{t("secops.findings_col_events")}</th><th scope="col">{t("secops.findings_col_summary")}</th>{isAdmin ? <th scope="col">{t("secops.findings_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {findings.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("secops.findings_empty")}</td></tr> : findings.map((f) => (
                  <tr key={f.id}>
                    <td data-label={t("secops.findings_col_finding")}><span className="syn-mono syn-ref syn-project-id">{f.code}</span></td>
                    <td data-label={t("secops.findings_col_category")} className="syn-nowrap">{f.category}</td>
                    <td data-label={t("secops.findings_col_severity")}><span className={`${badgeClassForFindingSeverity(f.severity)} syn-nowrap`}>{f.severity}</span></td>
                    <td data-label={t("secops.findings_col_status")}><span className={`${badgeClassForFindingStatus(f.status)} syn-nowrap`}>{f.status}</span></td>
                    <td data-label={t("secops.findings_col_events")} className="syn-nowrap">{formatNumber(f.event_count)}</td>
                    <td data-label={t("secops.findings_col_summary")} className="syn-ref">{f.summary}</td>
                    {isAdmin ? (
                      <td data-label={t("secops.findings_col_actions")}><div className="syn-actions">
                        {f.status === "open" ? <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction} onClick={() => handleResolveFinding(f.id)}>{t("secops.finding_resolve")}</button> : null}
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "finding", id: f.id })}>{t("secops.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? (
        <SecurityActionsForms
          moduleAvailable={localModuleAvailable} busy={busyAction} evalBaselineId={evalBaselineId}
          onCancelEvalBaseline={() => setEvalBaselineId(null)} onUpsertFIM={handleUpsertFIM}
          onEvaluateFIM={handleEvaluateFIM} onUpsertBlocklist={handleUpsertBlocklist}
          onEvaluateIntrusion={handleEvaluateIntrusion} onPublishAnomaly={handlePublishAnomaly}
          onEvaluateScore={handleEvaluateScore} actionNotice={actionNotice}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null} title={t("secops.confirm_delete_title")}
        description={pendingDelete ? t("secops.confirm_delete_body", { kind: pendingDelete.kind, id: pendingDelete.id }) : ""}
        confirmLabel={t("secops.confirm_delete_accept")} cancelLabel={t("secops.confirm_cancel")}
        busy={busyDelete} onConfirm={() => void handleConfirmDelete()} onCancel={closeDeleteModal}
      />
    </div>
  );
}
