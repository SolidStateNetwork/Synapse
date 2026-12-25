import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isModuleNotRunningError } from "../api";
import {
  type CreateDeployPipelineRequest, type DeployCanaryCheckRecord, type DeployPipelineRecord,
  type DeployReleaseRecord, type DeployRollbackRecord, type DeployTopologyVerifyDriftResponse,
  type ExecuteDeployRolloutRequest, type ManualDeployRollbackRequest, type TopologyBundle,
  type UpdateDeployPipelineRequest, createDeployPipeline, deleteDeployPipeline, executeDeployRollout,
  executeManualDeployRollback, getDeployStatus, listDeployCanaryChecks, listDeployPipelines,
  listDeployReleases, listDeployRollbacks, signDeployTopology, updateDeployPipeline, verifyDeployTopologyDrift,
} from "../deployApi";
import {
  DEPLOY_ENVIRONMENTS, badgeClassForCanaryPassed, badgeClassForDeployStatus, canDeleteDeployPipeline,
  deployPipelineToForm, deployStatusLabelKey, formatDeployArtifactRef, truncateDeployDigest,
} from "../deployHelpers";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import { DeployRolloutAndRollbackSection, DeployTopologySection } from "./DeployActionsForms";
import { DeployPipelineForm } from "./DeployForms";

export interface DeployPanelProps {
  pipelines: DeployPipelineRecord[]; moduleAvailable: boolean; targetsAvailable: boolean;
  isAdmin: boolean; csrfToken: string; onReload: () => Promise<void>; onError: (err: unknown) => void;
}

export function DeployPanel({
  pipelines, moduleAvailable, targetsAvailable, isAdmin, csrfToken, onReload, onError,
}: DeployPanelProps): React.ReactElement {
  const { t, formatDateTime, formatNumber } = useI18n();
  const [filterProject, setFilterProject] = useState("");
  const [filterEnv, setFilterEnv] = useState("");
  const [localPipelines, setLocalPipelines] = useState<DeployPipelineRecord[]>(pipelines);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [localTargetsAvailable, setLocalTargetsAvailable] = useState(targetsAvailable);
  const [selectedId, setSelectedId] = useState<string>(pipelines[0]?.id ?? "");
  const [releases, setReleases] = useState<DeployReleaseRecord[]>([]);
  const [canaryChecks, setCanaryChecks] = useState<DeployCanaryCheckRecord[]>([]);
  const [rollbacks, setRollbacks] = useState<DeployRollbackRecord[]>([]);
  const [reloading, setReloading] = useState(false);

  const [creatingNew, setCreatingNew] = useState(false);
  const [editingPipeline, setEditingPipeline] = useState<DeployPipelineRecord | null>(null);
  const [savingDef, setSavingDef] = useState(false);
  const [busyAction, setBusyAction] = useState(false);
  const [busyTopology, setBusyTopology] = useState(false);
  const [busyDelete, setBusyDelete] = useState(false);

  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [topoNotice, setTopoNotice] = useState<string | null>(null);
  const [driftResult, setDriftResult] = useState<DeployTopologyVerifyDriftResponse | null>(null);
  const [pendingRollback, setPendingRollback] = useState<{ pipeline: DeployPipelineRecord; payload: ManualDeployRollbackRequest } | null>(null);
  const [pendingDelete, setPendingDelete] = useState<DeployPipelineRecord | null>(null);
  const [rollbackResetSeq, setRollbackResetSeq] = useState(0);
  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const editingId = editingPipeline?.id ?? null;

  useEffect(() => { setLocalPipelines(pipelines); setLocalModuleAvailable(moduleAvailable); setLocalTargetsAvailable(targetsAvailable); }, [pipelines, moduleAvailable, targetsAvailable]);
  useEffect(() => {
    if (localPipelines.length === 0) { setSelectedId(""); return; }
    if (!localPipelines.some((p) => p.id === selectedId)) setSelectedId(localPipelines[0].id);
  }, [localPipelines, selectedId]);
  useEffect(() => { setActionNotice(null); }, [selectedId]);
  useEffect(() => () => { setPendingRollback(null); }, []);
  useEffect(() => {
    if (editingId === null && editOpenerRef.current) { restoreFormFocus(editOpenerRef.current); editOpenerRef.current = null; }
  }, [editingId]);

  const loadPanelData = useCallback(async () => {
    const [statusRes, listRes] = await Promise.allSettled([
      getDeployStatus(),
      listDeployPipelines({ projectId: filterProject || undefined, environment: filterEnv || undefined, limit: 100 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
      setLocalTargetsAvailable(Boolean(statusRes.value.targets_available));
    } else if (isModuleNotRunningError(statusRes.reason)) {
      setLocalModuleAvailable(false); setLocalTargetsAvailable(false);
    } else onError(statusRes.reason);
    if (listRes.status === "fulfilled") {
      setLocalPipelines(listRes.value.pipelines || []);
      if (statusRes.status !== "fulfilled") setLocalModuleAvailable(Boolean(listRes.value.module_available));
    } else if (!isModuleNotRunningError(listRes.reason)) onError(listRes.reason);
  }, [filterProject, filterEnv, onError]);

  const loadPipelineHistory = useCallback(async (pipelineId: string) => {
    if (!pipelineId) { setReleases([]); setCanaryChecks([]); setRollbacks([]); return; }
    const [relRes, chkRes, rbRes] = await Promise.allSettled([
      listDeployReleases(pipelineId, { limit: 50 }),
      listDeployCanaryChecks(pipelineId, { limit: 50 }),
      listDeployRollbacks(pipelineId, { limit: 50 }),
    ]);
    if (relRes.status === "fulfilled") setReleases(relRes.value.releases || []);
    else if (!isModuleNotRunningError(relRes.reason)) onError(relRes.reason);
    if (chkRes.status === "fulfilled") setCanaryChecks(chkRes.value.canary_checks || []);
    else if (!isModuleNotRunningError(chkRes.reason)) onError(chkRes.reason);
    if (rbRes.status === "fulfilled") setRollbacks(rbRes.value.rollbacks || []);
    else if (!isModuleNotRunningError(rbRes.reason)) onError(rbRes.reason);
  }, [onError]);

  useEffect(() => { void loadPanelData(); }, [loadPanelData]);
  useEffect(() => { void loadPipelineHistory(selectedId); }, [selectedId, loadPipelineHistory]);

  const projectOptions = useMemo(() => [...new Set(pipelines.map((p) => p.project_id))].sort(), [pipelines]);
  const selectedPipeline = useMemo(() => localPipelines.find((p) => p.id === selectedId) ?? null, [localPipelines, selectedId]);
  const editInitial = useMemo(() => (editingPipeline ? deployPipelineToForm(editingPipeline) : undefined), [editingPipeline]);

  async function refreshAll(targetId?: string): Promise<void> {
    setReloading(true); onError(null);
    try { await onReload(); await loadPanelData(); await loadPipelineHistory(targetId ?? selectedId); } finally { setReloading(false); }
  }

  async function runBusy(setBusy: (v: boolean) => void, fn: () => Promise<void>, onCatch?: () => void): Promise<boolean> {
    setBusy(true); onError(null);
    try { await fn(); return true; } catch (err) { onCatch?.(); onError(err); return false; } finally { setBusy(false); }
  }

  const closeRollbackModal = (): void => { setPendingRollback(null); setRollbackResetSeq((prev) => prev + 1); };

  const handleCreate = (payload: CreateDeployPipelineRequest): Promise<boolean> =>
    runBusy(setSavingDef, async () => {
      const res = await createDeployPipeline(payload, { csrfToken });
      setCreatingNew(false); setSelectedId(res.pipeline.id); await refreshAll(res.pipeline.id);
    });

  const handleUpdate = (id: string, payload: UpdateDeployPipelineRequest): Promise<boolean> =>
    runBusy(setSavingDef, async () => {
      await updateDeployPipeline(id, payload, { csrfToken }); setEditingPipeline(null); await refreshAll(id);
    });

  const handleConfirmDelete = async (): Promise<void> => {
    if (!pendingDelete) return;
    const target = pendingDelete;
    await runBusy(setBusyDelete, async () => {
      await deleteDeployPipeline(target.id, { csrfToken });
      if (editingPipeline?.id === target.id) { editOpenerRef.current = null; setEditingPipeline(null); }
      setPendingDelete(null); await refreshAll(target.id === selectedId ? "" : selectedId);
    }, () => setPendingDelete(null));
  };

  const handleRollout = async (payload: ExecuteDeployRolloutRequest): Promise<void> => {
    if (!selectedPipeline) return;
    setActionNotice(null);
    await runBusy(setBusyAction, async () => {
      const res = await executeDeployRollout(selectedPipeline.id, payload, { csrfToken });
      setActionNotice(t("deploy.rollout_success_notice", { pipeline: res.pipeline.id, status: res.pipeline.current_status }));
      await refreshAll(res.pipeline.id);
    });
  };

  const handleConfirmRollback = async (): Promise<void> => {
    if (!pendingRollback) return;
    const { pipeline, payload } = pendingRollback;
    setActionNotice(null);
    await runBusy(setBusyAction, async () => {
      const res = await executeManualDeployRollback(pipeline.id, payload, { csrfToken });
      closeRollbackModal();
      setActionNotice(t("deploy.rollback_success_notice", { pipeline: res.pipeline.id, status: res.pipeline.current_status }));
      await refreshAll(res.pipeline.id);
    }, closeRollbackModal);
  };

  const handleSignTopology = async (projectId: string, bundle: TopologyBundle): Promise<TopologyBundle | null> => {
    let signed: TopologyBundle | null = null;
    setTopoNotice(null);
    await runBusy(setBusyTopology, async () => {
      const res = await signDeployTopology({ project_id: projectId, bundle }, { csrfToken });
      signed = res.bundle;
      setTopoNotice(t("deploy.topology_signed_notice", { project: res.bundle.project_id, fingerprint: res.bundle.signer_fingerprint || "—" }));
    });
    return signed;
  };

  const handleVerifyDrift = async (projectId: string, bundle: TopologyBundle): Promise<void> => {
    setDriftResult(null);
    await runBusy(setBusyTopology, async () => {
      const res = await verifyDeployTopologyDrift({ project_id: projectId, desired_bundle: bundle }, { csrfToken });
      setDriftResult(res);
    });
  };

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="deploy-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="deploy-heading" className="syn-title">{t("deploy.title")}</h2>
            <p className="syn-subtitle">{t("deploy.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("deploy.count_badge", { count: formatNumber(localPipelines.length) })}</span>
            <span className={`syn-badge ${localTargetsAvailable ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
              {localTargetsAvailable ? t("deploy.targets_online_badge") : t("deploy.targets_offline_badge")}
            </span>
            {isAdmin ? (
              <button id="deploy-new-btn" className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => { setEditingPipeline(null); setCreatingNew((v) => !v); }}>
                {t("deploy.action_create_new")}
              </button>
            ) : null}
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("deploy.refreshing") : t("deploy.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("deploy.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("deploy.module_unavailable")}</div> : null}
        {localModuleAvailable && !localTargetsAvailable ? <div className="syn-alert syn-alert-warn" role="status">{t("deploy.targets_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("deploy.operator_hint")}</p> : null}
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="deploy-filter-project">{t("deploy.filter_project_label")}</label>
            <select id="deploy-filter-project" name="deploy_filter_project" className="syn-input" value={filterProject} onChange={(ev) => setFilterProject(ev.target.value)}>
              <option value="">{t("deploy.filter_all_projects")}</option>
              {projectOptions.map((proj) => <option key={proj} value={proj}>{proj}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="deploy-filter-env">{t("deploy.filter_env_label")}</label>
            <select id="deploy-filter-env" name="deploy_filter_env" className="syn-input" value={filterEnv} onChange={(ev) => setFilterEnv(ev.target.value)}>
              <option value="">{t("deploy.filter_all_envs")}</option>
              {DEPLOY_ENVIRONMENTS.map((env) => <option key={env} value={env}>{env}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="deploy-select">{t("deploy.select_label")}</label>
            <select id="deploy-select" name="deploy_selected_id" className="syn-input" value={selectedId} onChange={(ev) => setSelectedId(ev.target.value)}>
              {localPipelines.length === 0 ? <option value="">{t("deploy.select_none")}</option> : localPipelines.map((p) => <option key={p.id} value={p.id}>{p.name} ({p.id})</option>)}
            </select>
          </div>
        </div>
      </section>

      {isAdmin && creatingNew ? <DeployPipelineForm mode="create" busy={savingDef} onSubmitCreate={handleCreate} onCancel={() => setCreatingNew(false)} /> : null}
      {isAdmin && editingPipeline && editInitial ? (
        <DeployPipelineForm mode="edit" initial={editInitial} editingPipeline={editingPipeline} busy={savingDef} onSubmitUpdate={handleUpdate} onCancel={() => setEditingPipeline(null)} />
      ) : null}

      <section className="syn-card" aria-labelledby="deploy-pipelines-heading">
        <div className="syn-stack">
          <div>
            <h3 id="deploy-pipelines-heading" className="syn-title">{t("deploy.pipelines_title")}</h3>
            <p className="syn-subtitle">{t("deploy.pipelines_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("deploy.pipelines_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("deploy.pipelines_col_pipeline")}</th>
                  <th scope="col">{t("deploy.pipelines_col_env")}</th>
                  <th scope="col">{t("deploy.pipelines_col_nodes")}</th>
                  <th scope="col">{t("deploy.pipelines_col_status")}</th>
                  <th scope="col">{t("deploy.pipelines_col_updated")}</th>
                  <th scope="col">{t("deploy.pipelines_col_actions")}</th>
                </tr>
              </thead>
              <tbody>
                {localPipelines.length === 0 ? <tr><td colSpan={6}>{t("deploy.pipelines_empty")}</td></tr> : localPipelines.map((p) => (
                  <tr key={p.id}>
                    <td data-label={t("deploy.pipelines_col_pipeline")}>
                      <div>{p.name}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{p.id} · {p.project_id}</div>
                    </td>
                    <td data-label={t("deploy.pipelines_col_env")} className="syn-mono syn-ref syn-project-id">{p.environment} / {p.strategy}</td>
                    <td data-label={t("deploy.pipelines_col_nodes")} className="syn-mono syn-ref syn-project-id">{(p.target_nodes ?? []).join(", ") || "—"}</td>
                    <td data-label={t("deploy.pipelines_col_status")}>
                      <div><span className={`${badgeClassForDeployStatus(p.current_status)} syn-nowrap`}>{t(deployStatusLabelKey(p.current_status))}</span></div>
                      {p.status_reason ? <div className="syn-subtitle">{p.status_reason}</div> : null}
                    </td>
                    <td data-label={t("deploy.pipelines_col_updated")} className="syn-nowrap">{formatDateTime(p.updated_at)}</td>
                    <td data-label={t("deploy.pipelines_col_actions")}>
                      <div className="syn-actions">
                        <button className={selectedId === p.id ? "syn-btn syn-btn-sm syn-btn-active" : "syn-btn syn-btn-sm"} type="button" onClick={() => setSelectedId(p.id)}>{t("deploy.action_inspect")}</button>
                        {isAdmin ? (
                          <>
                            <button className="syn-btn syn-btn-sm" type="button" onClick={(ev) => { editOpenerRef.current = ev.currentTarget; setCreatingNew(false); setEditingPipeline(p); }}>{t("deploy.action_edit")}</button>
                            <button className="syn-btn syn-btn-sm" type="button" disabled={!canDeleteDeployPipeline(p.current_status)} onClick={() => setPendingDelete(p)}>{t("deploy.action_delete")}</button>
                          </>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="deploy-releases-heading">
        <div className="syn-stack">
          <div>
            <h3 id="deploy-releases-heading" className="syn-title">{t("deploy.releases_title", { pipeline: selectedId || "—" })}</h3>
            <p className="syn-subtitle">{t("deploy.releases_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("deploy.releases_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("deploy.releases_col_release")}</th>
                  <th scope="col">{t("deploy.releases_col_digest")}</th>
                  <th scope="col">{t("deploy.releases_col_status")}</th>
                  <th scope="col">{t("deploy.releases_col_tier")}</th>
                  <th scope="col">{t("deploy.releases_col_summary")}</th>
                </tr>
              </thead>
              <tbody>
                {releases.length === 0 ? <tr><td colSpan={5}>{t("deploy.releases_empty")}</td></tr> : releases.map((rel) => (
                  <tr key={rel.id}>
                    <td data-label={t("deploy.releases_col_release")}>
                      <div className="syn-actions">
                        <span className="syn-mono syn-nowrap">#{formatNumber(rel.release_number)}</span>
                        {selectedPipeline?.active_release_id === rel.id ? <span className="syn-badge syn-badge-ok syn-nowrap">{t("deploy.releases_active_badge")}</span> : null}
                        {selectedPipeline?.last_known_good_release_id === rel.id ? <span className="syn-badge syn-badge-muted syn-nowrap">{t("deploy.releases_lkg_badge")}</span> : null}
                      </div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{rel.id}</div>
                    </td>
                    <td data-label={t("deploy.releases_col_digest")} className="syn-mono syn-ref syn-project-id">
                      <div title={rel.artifact_sha256}>{truncateDeployDigest(rel.artifact_sha256, 12)}</div>
                      <div className="syn-subtitle" title={rel.artifact_ref}>{formatDeployArtifactRef(rel.artifact_ref)}</div>
                    </td>
                    <td data-label={t("deploy.releases_col_status")}><span className={`${badgeClassForDeployStatus(rel.status)} syn-nowrap`}>{t(deployStatusLabelKey(rel.status))}</span></td>
                    <td data-label={t("deploy.releases_col_tier")} className="syn-mono syn-ref syn-project-id">{rel.autonomy_tier}</td>
                    <td data-label={t("deploy.releases_col_summary")}>
                      <div className="syn-project-id">{rel.summary || "—"}</div>
                      <div className="syn-subtitle syn-nowrap">{formatDateTime(rel.created_at)}</div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="deploy-canary-heading">
        <div className="syn-stack">
          <div>
            <h3 id="deploy-canary-heading" className="syn-title">{t("deploy.canary_title", { pipeline: selectedId || "—" })}</h3>
            <p className="syn-subtitle">{t("deploy.canary_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("deploy.canary_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("deploy.canary_col_release")}</th>
                  <th scope="col">{t("deploy.canary_col_result")}</th>
                  <th scope="col">{t("deploy.canary_col_samples")}</th>
                  <th scope="col">{t("deploy.canary_col_status")}</th>
                  <th scope="col">{t("deploy.canary_col_checked")}</th>
                </tr>
              </thead>
              <tbody>
                {canaryChecks.length === 0 ? <tr><td colSpan={5}>{t("deploy.canary_empty")}</td></tr> : canaryChecks.map((chk) => (
                  <tr key={chk.id}>
                    <td data-label={t("deploy.canary_col_release")} className="syn-mono syn-ref syn-project-id">{chk.release_id}</td>
                    <td data-label={t("deploy.canary_col_result")}><span className={`${badgeClassForCanaryPassed(chk.passed)} syn-nowrap`}>{chk.passed ? t("deploy.canary_passed") : t("deploy.canary_failed")}</span></td>
                    <td data-label={t("deploy.canary_col_samples")} className="syn-mono syn-nowrap">{formatNumber(chk.samples_passed)} / {formatNumber(chk.samples_attempted)}</td>
                    <td data-label={t("deploy.canary_col_status")} className="syn-mono syn-ref syn-project-id">HTTP {formatNumber(chk.last_status_code)} · {formatNumber(chk.max_observed_latency_ms)} ms</td>
                    <td data-label={t("deploy.canary_col_checked")} className="syn-nowrap">{formatDateTime(chk.checked_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="deploy-rollbacks-heading">
        <div className="syn-stack">
          <div>
            <h3 id="deploy-rollbacks-heading" className="syn-title">{t("deploy.rollbacks_title", { pipeline: selectedId || "—" })}</h3>
            <p className="syn-subtitle">{t("deploy.rollbacks_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("deploy.rollbacks_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("deploy.rollbacks_col_pair")}</th>
                  <th scope="col">{t("deploy.rollbacks_col_trigger")}</th>
                  <th scope="col">{t("deploy.rollbacks_col_status")}</th>
                  <th scope="col">{t("deploy.rollbacks_col_reason")}</th>
                  <th scope="col">{t("deploy.rollbacks_col_created")}</th>
                </tr>
              </thead>
              <tbody>
                {rollbacks.length === 0 ? <tr><td colSpan={5}>{t("deploy.rollbacks_empty")}</td></tr> : rollbacks.map((rb) => (
                  <tr key={rb.id}>
                    <td data-label={t("deploy.rollbacks_col_pair")} className="syn-mono syn-ref syn-project-id">{rb.from_release_id || "—"} → {rb.to_release_id || "—"}</td>
                    <td data-label={t("deploy.rollbacks_col_trigger")} className="syn-mono syn-ref syn-project-id">{rb.trigger_kind}</td>
                    <td data-label={t("deploy.rollbacks_col_status")}><span className={`${badgeClassForDeployStatus(rb.status)} syn-nowrap`}>{t(deployStatusLabelKey(rb.status))}</span></td>
                    <td data-label={t("deploy.rollbacks_col_reason")}>{rb.reason || "—"}</td>
                    <td data-label={t("deploy.rollbacks_col_created")} className="syn-nowrap">{formatDateTime(rb.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin && selectedPipeline ? (
        <DeployRolloutAndRollbackSection
          pipeline={selectedPipeline} releases={releases} moduleAvailable={localModuleAvailable}
          targetsAvailable={localTargetsAvailable} busyAction={busyAction} rollbackResetSeq={rollbackResetSeq}
          actionNotice={actionNotice} onRollout={handleRollout}
          onRequestRollback={(payload) => setPendingRollback({ pipeline: selectedPipeline, payload })}
        />
      ) : null}

      {isAdmin ? (
        <DeployTopologySection
          defaultProjectId={selectedPipeline?.project_id ?? projectOptions[0] ?? "edge-lab"}
          moduleAvailable={localModuleAvailable} busy={busyTopology} signedNotice={topoNotice}
          driftResult={driftResult} onSign={handleSignTopology} onVerifyDrift={handleVerifyDrift}
        />
      ) : null}

      <ConfirmModal
        open={pendingRollback !== null} title={t("deploy.confirm_rollback_title")}
        description={pendingRollback ? t("deploy.confirm_rollback_body", { name: pendingRollback.pipeline.name, id: pendingRollback.pipeline.id, target: pendingRollback.payload.target_release_id || pendingRollback.pipeline.last_known_good_release_id || t("deploy.releases_lkg_badge") }) : ""}
        confirmLabel={t("deploy.confirm_rollback_accept")} cancelLabel={t("deploy.confirm_cancel")}
        busy={busyAction} onConfirm={() => void handleConfirmRollback()} onCancel={closeRollbackModal}
      />
      <ConfirmModal
        open={pendingDelete !== null} title={t("deploy.confirm_delete_title")}
        description={pendingDelete ? t("deploy.confirm_delete_body", { name: pendingDelete.name, id: pendingDelete.id }) : ""}
        confirmLabel={t("deploy.confirm_delete_accept")} cancelLabel={t("deploy.confirm_cancel")}
        busy={busyDelete} onConfirm={() => void handleConfirmDelete()} onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
