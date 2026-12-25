import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiV2Error, type ProjectRecord, isModuleNotRunningError } from "../api";
import { useI18n } from "../i18n";
import {
  type BlueprintCatalogEntry, type BlueprintDeployBody, type BlueprintDeploymentView,
  type CartridgeCreateBody, type CartridgeInfo, type LexiconDocView, type LexiconUpdateBody,
  type PlaybookSaveBody, type PlaybookView, type ProjectNodeAssignBody, type ProjectNodeView,
  type Stage6Visibility, type UpdateCheckBody, type UpdatePlanBody, type UpdatePlanView,
  type WebhookMetadataResponse,
  applyStage6SystemUpdate, assignStage6ProjectNode, checkStage6SystemUpdate, createStage6Cartridge,
  deleteStage6CustomCartridge, deleteStage6Playbook, deployStage6Blueprint, getStage6Blueprints,
  getStage6LexiconDocs, getStage6ProjectVisibility, getStage6UpdateStatus, getStage6WebhookMetadata,
  listStage6Cartridges, listStage6Playbooks, listStage6ProjectNodes, planStage6SystemUpdate,
  rotateStage6PlaybookWebhook, runStage6Playbook, saveStage6Playbook, setStage6ProjectVisibility,
  toggleStage6Cartridge, unassignStage6ProjectNode, undeployStage6Blueprint, updateStage6LexiconDoc,
  updateStage6Playbook,
} from "../stage6Api";
import {
  badgeClassForAutonomyTier, badgeClassForBlueprintStatus, badgeClassForPlaybookStatus,
  badgeClassForUpdateStatus, badgeClassForVisibility, buildBlueprintUndeployPayload,
  buildUpdateApplyPayload, truncateStage6Digest,
} from "../stage6Helpers";
import { restoreFormFocus } from "../viewHelpers";
import { AutomationBlueprintDeployForm, AutomationPlaybookForm, AutomationUpdatePlanForm } from "./AutomationForms";
import { AutomationProjectsSection } from "./AutomationProjectsSection";
import { ConfirmModal } from "./ConfirmModal";

type AutomationDeleteTarget =
  | { kind: "playbook"; id: string }
  | { kind: "blueprint"; id: string; projectId: string; nodeId: string }
  | { kind: "cartridge"; id: string }
  | { kind: "node"; id: string };

export interface AutomationPanelProps {
  projects: ProjectRecord[];
  applierAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function AutomationPanel({
  projects, applierAvailable, isAdmin, csrfToken, onReload, onError,
}: AutomationPanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const [selectedProject, setSelectedProject] = useState<string>(projects[0]?.id || "default-project");
  const [localApplierAvailable, setLocalApplierAvailable] = useState(applierAvailable);
  const [catalog, setCatalog] = useState<BlueprintCatalogEntry[]>([]);
  const [deployments, setDeployments] = useState<BlueprintDeploymentView[]>([]);
  const [playbooks, setPlaybooks] = useState<PlaybookView[]>([]);
  const [webhookMeta, setWebhookMeta] = useState<WebhookMetadataResponse | null>(null);
  const [updatePlans, setUpdatePlans] = useState<UpdatePlanView[]>([]);
  const [projNodes, setProjNodes] = useState<ProjectNodeView[]>([]);
  const [cartridges, setCartridges] = useState<CartridgeInfo[]>([]);
  const [lexiconDocs, setLexiconDocs] = useState<LexiconDocView[]>([]);
  const [visibility, setVisibility] = useState<Stage6Visibility>("private");

  const [reloading, setReloading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [busyDelete, setBusyDelete] = useState(false);
  const [creatingPlaybook, setCreatingPlaybook] = useState(false);
  const [editingPlaybook, setEditingPlaybook] = useState<PlaybookView | null>(null);
  const [selectedBpId, setSelectedBpId] = useState("");
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [deleteApprovalId, setDeleteApprovalId] = useState("");
  const [pendingDelete, setPendingDelete] = useState<AutomationDeleteTarget | null>(null);
  const [rotatedSecret, setRotatedSecret] = useState<{ playbookId: string; secret: string } | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const editingId = editingPlaybook?.id ?? null;

  useEffect(() => { setLocalApplierAvailable(applierAvailable); }, [applierAvailable]);
  useEffect(() => {
    if (editingId === null && editOpenerRef.current) { restoreFormFocus(editOpenerRef.current); editOpenerRef.current = null; }
  }, [editingId]);
  useEffect(() => () => { setDeleteApprovalId(""); setRotatedSecret(null); setCopiedSecret(false); }, []);

  const projectOptions = useMemo(() => {
    const ids = new Set<string>(["default-project"]);
    for (const p of projects) if (p.id) ids.add(p.id);
    if (selectedProject) ids.add(selectedProject);
    return [...ids].sort();
  }, [projects, selectedProject]);

  const loadPanelData = useCallback(async () => {
    const pid = selectedProject || "default-project";
    const [bpRes, pbRes, whRes, updRes, nodeRes, cartRes, lexRes, visRes] = await Promise.allSettled([
      getStage6Blueprints({ projectId: pid, limit: 100 }),
      listStage6Playbooks({ projectId: pid, limit: 100 }),
      getStage6WebhookMetadata(),
      getStage6UpdateStatus({ projectId: pid, limit: 100 }),
      listStage6ProjectNodes(pid, 100),
      listStage6Cartridges(pid),
      getStage6LexiconDocs(pid),
      getStage6ProjectVisibility(pid),
    ]);
    const isUnavailable = (err: unknown): boolean =>
      isModuleNotRunningError(err) || (err instanceof ApiV2Error && err.status === 503);
    if (bpRes.status === "fulfilled") {
      setLocalApplierAvailable(Boolean(bpRes.value.status?.applier_available));
      setCatalog(bpRes.value.catalog || []);
      setDeployments(bpRes.value.deployments || []);
    } else if (isUnavailable(bpRes.reason)) setLocalApplierAvailable(false);
    else onError(bpRes.reason);
    if (pbRes.status === "fulfilled") setPlaybooks(pbRes.value.playbooks || []);
    else if (!isUnavailable(pbRes.reason)) onError(pbRes.reason);
    if (whRes.status === "fulfilled") setWebhookMeta(whRes.value);
    if (updRes.status === "fulfilled") setUpdatePlans(updRes.value.status?.recent_plans || []);
    else if (!isUnavailable(updRes.reason)) onError(updRes.reason);
    if (nodeRes.status === "fulfilled") setProjNodes(nodeRes.value.nodes || []);
    if (cartRes.status === "fulfilled") setCartridges(cartRes.value.cartridges || []);
    if (lexRes.status === "fulfilled") setLexiconDocs(lexRes.value.docs || []);
    if (visRes.status === "fulfilled" && visRes.value.visibility) setVisibility(visRes.value.visibility.visibility);
  }, [selectedProject, onError]);

  useEffect(() => { setRotatedSecret(null); setCopiedSecret(false); void loadPanelData(); }, [loadPanelData]);

  const refreshAll = async (): Promise<void> => {
    setReloading(true); onError(null);
    try { await onReload(); await loadPanelData(); } finally { setReloading(false); }
  };
  const runBusy = async (fn: () => Promise<void>, onCatch?: () => void): Promise<boolean> => {
    setBusy(true); onError(null);
    try { await fn(); return true; } catch (err) { onCatch?.(); onError(err); return false; } finally { setBusy(false); }
  };
  const closeDeleteModal = (): void => { setPendingDelete(null); setDeleteApprovalId(""); };

  const handleConfirmDelete = async (): Promise<void> => {
    if (!pendingDelete) return;
    const target = pendingDelete;
    const apr = deleteApprovalId;
    setBusyDelete(true); onError(null);
    try {
      if (target.kind === "playbook") {
        await deleteStage6Playbook(target.id, { csrfToken });
        if (editingPlaybook?.id === target.id) { editOpenerRef.current = null; setEditingPlaybook(null); }
      } else if (target.kind === "blueprint") {
        const built = buildBlueprintUndeployPayload(target.projectId, target.nodeId, apr);
        if (!built.ok) throw new Error(t(built.errorKey));
        await undeployStage6Blueprint(target.id, built.payload, { csrfToken });
      } else if (target.kind === "cartridge") {
        await deleteStage6CustomCartridge(selectedProject, target.id, { csrfToken });
      } else {
        await unassignStage6ProjectNode(selectedProject, target.id, { csrfToken });
      }
      closeDeleteModal(); await refreshAll();
    } catch (err) { closeDeleteModal(); onError(err); } finally { setBusyDelete(false); }
  };

  const handleDeployBlueprint = (id: string, body: BlueprintDeployBody): Promise<boolean> => runBusy(async () => {
    const res = await deployStage6Blueprint(id, body, { csrfToken });
    setActionNotice(t("stage6.notice_saved", { kind: "blueprint", id: res.deployment.blueprint_id }));
    await refreshAll();
  });
  const handleCreatePlaybook = (body: PlaybookSaveBody & { id: string }): Promise<boolean> => runBusy(async () => {
    const res = await saveStage6Playbook(body, { csrfToken }); setCreatingPlaybook(false);
    setActionNotice(t("stage6.notice_saved", { kind: "playbook", id: res.playbook.id })); await refreshAll();
  });
  const handleUpdatePlaybook = (id: string, body: PlaybookSaveBody): Promise<boolean> => runBusy(async () => {
    const res = await updateStage6Playbook(id, body, { csrfToken }); setEditingPlaybook(null);
    setActionNotice(t("stage6.notice_updated", { kind: "playbook", id: res.playbook.id })); await refreshAll();
  });
  const handleRunPlaybook = (id: string): void => { void runBusy(async () => {
    const res = await runStage6Playbook(id, { csrfToken });
    setActionNotice(t("stage6.notice_ran", { id, status: res.run.status, steps: formatNumber(res.run.steps_executed) }));
    await loadPanelData();
  }); };
  const handleRotateWebhook = (id: string): void => { void runBusy(async () => {
    const res = await rotateStage6PlaybookWebhook(id, { csrfToken });
    setRotatedSecret({ playbookId: res.playbook_id, secret: res.secret }); setCopiedSecret(false); await loadPanelData();
  }); };
  const handlePlanUpdate = (body: UpdatePlanBody): Promise<boolean> => runBusy(async () => {
    const res = await planStage6SystemUpdate(body, { csrfToken });
    setActionNotice(t("stage6.notice_saved", { kind: "update plan", id: res.plan.id })); await refreshAll();
  });
  const handleCheckUpdate = async (body: UpdateCheckBody): Promise<void> => { void runBusy(async () => {
    const res = await checkStage6SystemUpdate(body, { csrfToken });
    setActionNotice(t("stage6.upd_check_ok", { alg: res.result.signature_alg || "unsigned" }));
  }); };
  const handleApplyUpdate = (planId: string, stage: "canary" | "fleet"): void => {
    const built = buildUpdateApplyPayload(planId, stage, deleteApprovalId);
    if (!built.ok) { onError(new Error(t(built.errorKey))); return; }
    setDeleteApprovalId("");
    void runBusy(async () => {
      const res = await applyStage6SystemUpdate(built.payload, { csrfToken });
      setActionNotice(t("stage6.notice_updated", { kind: `update (${stage})`, id: res.plan.id })); await refreshAll();
    });
  };
  const handleSetVisibility = async (vis: Stage6Visibility): Promise<void> => { void runBusy(async () => {
    await setStage6ProjectVisibility(selectedProject, vis, { csrfToken });
    setActionNotice(t("stage6.notice_updated", { kind: "visibility", id: selectedProject })); await loadPanelData();
  }); };
  const handleAssignNode = (body: ProjectNodeAssignBody): Promise<boolean> => runBusy(async () => {
    await assignStage6ProjectNode(selectedProject, body, { csrfToken });
    setActionNotice(t("stage6.notice_saved", { kind: "node", id: body.node_id })); await loadPanelData();
  });
  const handleCreateCartridge = (body: CartridgeCreateBody): Promise<boolean> => runBusy(async () => {
    await createStage6Cartridge(selectedProject, body, { csrfToken });
    setActionNotice(t("stage6.notice_saved", { kind: "cartridge", id: body.id })); await loadPanelData();
  });
  const handleToggleCartridge = (id: string, active: boolean): void => { void runBusy(async () => {
    await toggleStage6Cartridge(selectedProject, id, active, { csrfToken }); await loadPanelData();
  }); };
  const handleUpdateLexicon = (body: LexiconUpdateBody): Promise<boolean> => runBusy(async () => {
    await updateStage6LexiconDoc(selectedProject, body, { csrfToken });
    setActionNotice(t("stage6.notice_updated", { kind: "lexicon", id: body.name })); await loadPanelData();
  });

  const bpRows = useMemo(() => {
    const depByBp = new Map<string, BlueprintDeploymentView>();
    for (const d of deployments) depByBp.set(`${d.blueprint_id}:${d.project_id}:${d.node_id}`, d);
    const out: Array<{ key: string; entry?: BlueprintCatalogEntry; dep?: BlueprintDeploymentView }> = [];
    for (const d of deployments) out.push({ key: `dep:${d.id}`, entry: catalog.find((c) => c.id === d.blueprint_id), dep: d });
    for (const c of catalog) {
      if (![...depByBp.keys()].some((k) => k.startsWith(`${c.id}:`))) out.push({ key: `cat:${c.id}`, entry: c });
    }
    return out;
  }, [catalog, deployments]);

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="automation-heading">
        <div className="syn-stack">
        <div className="syn-section-head">
          <div>
            <h2 id="automation-heading" className="syn-title">{t("stage6.title")}</h2>
            <p className="syn-subtitle">{t("stage6.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("stage6.count_blueprints", { count: formatNumber(catalog.length) })}</span>
            <span className="syn-badge syn-nowrap">{t("stage6.count_playbooks", { count: formatNumber(playbooks.length) })}</span>
            <span className="syn-badge syn-nowrap">{t("stage6.count_updates", { count: formatNumber(updatePlans.length) })}</span>
            <span className={`${localApplierAvailable ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn"} syn-nowrap`}>
              {localApplierAvailable ? t("stage6.applier_online_badge") : t("stage6.applier_offline_badge")}
            </span>
            {isAdmin ? (
              <button id="automation-playbook-new-btn" className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => { setEditingPlaybook(null); setCreatingPlaybook((v) => !v); }}>
                {t("stage6.action_new_playbook")}
              </button>
            ) : null}
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("stage6.refreshing") : t("stage6.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("stage6.shadow_banner")}</div>
        {!localApplierAvailable ? <div className="syn-alert syn-alert-warn" role="status">{t("stage6.applier_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("stage6.operator_hint")}</p> : null}
        {actionNotice ? <div className="syn-alert syn-alert-ok" role="status">{actionNotice}</div> : null}
        {webhookMeta ? (
          <p className="syn-subtitle">
            {t("stage6.webhook_meta", {
              algorithm: webhookMeta.algorithm,
              timestamp: webhookMeta.timestamp_header,
              skew: formatNumber(webhookMeta.max_skew_seconds),
              endpoint: webhookMeta.endpoint,
            })}
          </p>
        ) : null}
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="automation-project-select">{t("stage6.project_select_label")}</label>
            <select id="automation-project-select" name="stage6_project_select" className="syn-input syn-mono" value={selectedProject} onChange={(e) => setSelectedProject(e.target.value)}>
              {projectOptions.map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </div>
          {isAdmin ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor="automation-delete-approval-id">{t("stage6.delete_approval_label")}</label>
              <input id="automation-delete-approval-id" name="stage6_delete_approval_id" className="syn-input syn-mono" maxLength={128} autoComplete="off" value={deleteApprovalId} onChange={(e) => setDeleteApprovalId(e.target.value)} aria-describedby="automation-delete-approval-hint" />
              <p id="automation-delete-approval-hint" className="syn-subtitle">{t("stage6.delete_approval_hint")}</p>
            </div>
          ) : null}
        </div>
        {isAdmin && rotatedSecret ? (
          <div className="syn-token-box" role="status">
            <div>
              <p className="syn-subtitle">{t("stage6.webhook_once_warning", { id: rotatedSecret.playbookId })}</p>
              <code className="syn-mono syn-ref">{rotatedSecret.secret}</code>
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-sm syn-btn-primary" type="button" onClick={() => { void navigator.clipboard?.writeText(rotatedSecret.secret); setCopiedSecret(true); }}>
                {copiedSecret ? t("stage6.webhook_copied") : t("stage6.webhook_copy")}
              </button>
              <button className="syn-btn syn-btn-sm" type="button" onClick={() => { setRotatedSecret(null); setCopiedSecret(false); }}>
                {t("stage6.webhook_dismiss")}
              </button>
            </div>
          </div>
        ) : null}
        </div>
      </section>

      {isAdmin && creatingPlaybook ? <AutomationPlaybookForm mode="create" defaultProjectId={selectedProject} busy={busy} onSubmitCreate={handleCreatePlaybook} onCancel={() => setCreatingPlaybook(false)} /> : null}
      {isAdmin && editingPlaybook ? <AutomationPlaybookForm mode="edit" defaultProjectId={selectedProject} editingPlaybook={editingPlaybook} busy={busy} onSubmitUpdate={handleUpdatePlaybook} onCancel={() => setEditingPlaybook(null)} /> : null}

      <section className="syn-card" aria-labelledby="automation-blueprints-heading">
        <div className="syn-stack">
          <div><h3 id="automation-blueprints-heading" className="syn-title">{t("stage6.blueprints_title")}</h3><p className="syn-subtitle">{t("stage6.blueprints_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stage6.blueprints_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("stage6.bp_col_blueprint")}</th><th scope="col">{t("stage6.bp_col_scope")}</th><th scope="col">{t("stage6.bp_col_endpoint")}</th>
                <th scope="col">{t("stage6.bp_col_tier")}</th><th scope="col">{t("stage6.bp_col_status")}</th>{isAdmin ? <th scope="col">{t("stage6.bp_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {bpRows.length === 0 ? <tr><td colSpan={isAdmin ? 6 : 5}>{t("stage6.blueprints_empty")}</td></tr> : bpRows.map(({ key, entry, dep }) => {
                  const id = dep?.blueprint_id ?? entry?.id ?? "";
                  const name = entry?.name ?? id;
                  const status = dep?.current_status ?? t("stage6.bp_status_available");
                  const tier = dep?.autonomy_tier ?? entry?.autonomy_tier ?? "TIER_2_WORKSPACE_JAIL";
                  return (
                    <tr key={key}>
                      <td data-label={t("stage6.bp_col_blueprint")}><span className="syn-mono syn-ref syn-project-id">{id}</span> · {name}</td>
                      <td data-label={t("stage6.bp_col_scope")} className="syn-mono syn-ref">{dep ? `${dep.project_id}/${dep.node_id}` : selectedProject}</td>
                      <td data-label={t("stage6.bp_col_endpoint")} className="syn-mono syn-nowrap">{dep ? `${dep.port} / ${dep.bind_address} / ${dep.cors_policy}` : `${entry?.default_port ?? 0} / ${entry?.cors_policy ?? "same-origin"}`}</td>
                      <td data-label={t("stage6.bp_col_tier")}><span className={`${badgeClassForAutonomyTier(tier)} syn-nowrap`}>{tier}</span></td>
                      <td data-label={t("stage6.bp_col_status")}><span className={`${dep ? badgeClassForBlueprintStatus(dep.current_status) : "syn-badge syn-badge-muted"} syn-nowrap`}>{status}</span></td>
                      {isAdmin ? (
                        <td data-label={t("stage6.bp_col_actions")}><div className="syn-actions">
                          <button className="syn-btn syn-btn-sm" type="button" onClick={() => setSelectedBpId(id)}>{t("stage6.action_deploy")}</button>
                          {dep && dep.current_status !== "undeployed" ? (
                            <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "blueprint", id: dep.blueprint_id, projectId: dep.project_id, nodeId: dep.node_id })}>{t("stage6.action_undeploy")}</button>
                          ) : null}
                        </div></td>
                      ) : null}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin && catalog.length > 0 ? <AutomationBlueprintDeployForm catalog={catalog} defaultProjectId={selectedProject} selectedBlueprintId={selectedBpId} busy={busy} onDeploy={handleDeployBlueprint} /> : null}

      <section className="syn-card" aria-labelledby="automation-playbooks-heading">
        <div className="syn-stack">
          <div><h3 id="automation-playbooks-heading" className="syn-title">{t("stage6.playbooks_title")}</h3><p className="syn-subtitle">{t("stage6.playbooks_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stage6.playbooks_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("stage6.pb_col_playbook")}</th><th scope="col">{t("stage6.pb_col_project")}</th><th scope="col">{t("stage6.pb_col_cron")}</th>
                <th scope="col">{t("stage6.pb_col_enabled")}</th><th scope="col">{t("stage6.pb_col_steps")}</th><th scope="col">{t("stage6.pb_col_webhook")}</th>
                <th scope="col">{t("stage6.pb_col_status")}</th>{isAdmin ? <th scope="col">{t("stage6.pb_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {playbooks.length === 0 ? <tr><td colSpan={isAdmin ? 8 : 7}>{t("stage6.playbooks_empty")}</td></tr> : playbooks.map((pb) => (
                  <tr key={pb.id}>
                    <td data-label={t("stage6.pb_col_playbook")}><span className="syn-mono syn-ref syn-project-id">{pb.id}</span> · {pb.name}</td>
                    <td data-label={t("stage6.pb_col_project")} className="syn-mono syn-ref">{pb.project_id}</td>
                    <td data-label={t("stage6.pb_col_cron")} className="syn-mono syn-nowrap">{pb.cron_expr || "—"}</td>
                    <td data-label={t("stage6.pb_col_enabled")}><span className={`${pb.enabled ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-muted"} syn-nowrap`}>{pb.enabled ? t("stage6.pb_enabled_yes") : t("stage6.pb_enabled_no")}</span></td>
                    <td data-label={t("stage6.pb_col_steps")} className="syn-nowrap">{formatNumber(pb.steps?.length ?? 0)}</td>
                    <td data-label={t("stage6.pb_col_webhook")}><span className={`${pb.webhook_configured ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-muted"} syn-nowrap`}>{pb.webhook_configured ? t("stage6.pb_webhook_set") : t("stage6.pb_webhook_none")}</span></td>
                    <td data-label={t("stage6.pb_col_status")}><span className={`${badgeClassForPlaybookStatus(pb.last_status)} syn-nowrap`}>{pb.last_status || "never"}</span></td>
                    {isAdmin ? (
                      <td data-label={t("stage6.pb_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busy || !pb.enabled} onClick={() => handleRunPlaybook(pb.id)}>{t("stage6.action_run")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => handleRotateWebhook(pb.id)}>{t("stage6.action_rotate_webhook")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={(ev) => { editOpenerRef.current = ev.currentTarget; setCreatingPlaybook(false); setEditingPlaybook(pb); }}>{t("stage6.action_edit")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "playbook", id: pb.id })}>{t("stage6.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="automation-updates-heading">
        <div className="syn-stack">
          <div><h3 id="automation-updates-heading" className="syn-title">{t("stage6.updates_title")}</h3><p className="syn-subtitle">{t("stage6.updates_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stage6.updates_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("stage6.upd_col_plan")}</th><th scope="col">{t("stage6.upd_col_nodes")}</th><th scope="col">{t("stage6.upd_col_canary")}</th>
                <th scope="col">{t("stage6.upd_col_digest")}</th><th scope="col">{t("stage6.upd_col_sig")}</th><th scope="col">{t("stage6.upd_col_status")}</th>{isAdmin ? <th scope="col">{t("stage6.upd_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {updatePlans.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("stage6.updates_empty")}</td></tr> : updatePlans.map((u) => (
                  <tr key={u.id}>
                    <td data-label={t("stage6.upd_col_plan")}><span className="syn-mono syn-ref syn-project-id">{u.id}</span> · {u.target_kind} {u.target_version}</td>
                    <td data-label={t("stage6.upd_col_nodes")} className="syn-mono syn-ref">{(u.target_nodes || []).join(", ") || "—"} {u.canary_node_id ? `(canary: ${u.canary_node_id})` : ""}</td>
                    <td data-label={t("stage6.upd_col_canary")}><span className={`${u.canary_verified ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-muted"} syn-nowrap`}>{u.canary_verified ? t("stage6.upd_canary_yes") : t("stage6.upd_canary_no")}</span></td>
                    <td data-label={t("stage6.upd_col_digest")} className="syn-mono syn-nowrap">{truncateStage6Digest(u.artifact_sha256)} / {truncateStage6Digest(u.plan_sha256)}</td>
                    <td data-label={t("stage6.upd_col_sig")} className="syn-mono syn-nowrap">{u.signature_alg || "—"}</td>
                    <td data-label={t("stage6.upd_col_status")}><span className={`${badgeClassForUpdateStatus(u.current_status)} syn-nowrap`}>{u.current_status}</span></td>
                    {isAdmin ? (
                      <td data-label={t("stage6.upd_col_actions")}><div className="syn-actions">
                        {u.canary_node_id && u.current_status === "planned" ? <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => handleApplyUpdate(u.id, "canary")}>{t("stage6.action_apply_canary")}</button> : null}
                        {u.current_status !== "applied" ? <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => handleApplyUpdate(u.id, "fleet")}>{t("stage6.action_apply_fleet")}</button> : null}
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? <AutomationUpdatePlanForm defaultProjectId={selectedProject} busy={busy} onPlan={handlePlanUpdate} onCheck={handleCheckUpdate} /> : null}

      <section className="syn-card" aria-labelledby="automation-projects-heading">
        <div className="syn-stack">
          <div><h3 id="automation-projects-heading" className="syn-title">{t("stage6.projects_title")}</h3><p className="syn-subtitle">{t("stage6.projects_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stage6.projects_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("stage6.proj_col_kind")}</th><th scope="col">{t("stage6.proj_col_item")}</th><th scope="col">{t("stage6.proj_col_scope")}</th>
                <th scope="col">{t("stage6.proj_col_state")}</th>{isAdmin ? <th scope="col">{t("stage6.proj_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                <tr>
                  <td data-label={t("stage6.proj_col_kind")} className="syn-nowrap">{t("stage6.proj_kind_visibility")}</td>
                  <td data-label={t("stage6.proj_col_item")}><span className="syn-mono syn-ref syn-project-id">{selectedProject}</span></td>
                  <td data-label={t("stage6.proj_col_scope")} className="syn-nowrap">project</td>
                  <td data-label={t("stage6.proj_col_state")}><span className={`${badgeClassForVisibility(visibility)} syn-nowrap`}>{visibility}</span></td>
                  {isAdmin ? <td data-label={t("stage6.proj_col_actions")}>—</td> : null}
                </tr>
                {projNodes.map((n) => (
                  <tr key={`node:${n.node_id}`}>
                    <td data-label={t("stage6.proj_col_kind")} className="syn-nowrap">{t("stage6.proj_kind_node")}</td>
                    <td data-label={t("stage6.proj_col_item")}><span className="syn-mono syn-ref syn-project-id">{n.node_id}</span></td>
                    <td data-label={t("stage6.proj_col_scope")} className="syn-mono syn-ref">{n.project_id}</td>
                    <td data-label={t("stage6.proj_col_state")}><span className={`${badgeClassForAutonomyTier(n.autonomy_tier)} syn-nowrap`}>{n.autonomy_tier}</span></td>
                    {isAdmin ? <td data-label={t("stage6.proj_col_actions")}><button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "node", id: n.node_id })}>{t("stage6.action_unassign")}</button></td> : null}
                  </tr>
                ))}
                {cartridges.map((c) => (
                  <tr key={`cart:${c.id}`}>
                    <td data-label={t("stage6.proj_col_kind")} className="syn-nowrap">{t("stage6.proj_kind_cartridge")}</td>
                    <td data-label={t("stage6.proj_col_item")}><span className="syn-mono syn-ref syn-project-id">{c.id}</span></td>
                    <td data-label={t("stage6.proj_col_scope")} className="syn-nowrap">{c.read_only ? t("stage6.proj_cart_readonly") : t("stage6.proj_cart_custom")}</td>
                    <td data-label={t("stage6.proj_col_state")}><span className={`${c.active ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-muted"} syn-nowrap`}>{c.active ? t("stage6.proj_cart_active") : t("stage6.proj_cart_inactive")}</span></td>
                    {isAdmin ? (
                      <td data-label={t("stage6.proj_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => handleToggleCartridge(c.id, !c.active)}>{c.active ? t("stage6.action_disable") : t("stage6.action_enable")}</button>
                        {!c.read_only ? <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "cartridge", id: c.id })}>{t("stage6.action_delete")}</button> : null}
                      </div></td>
                    ) : null}
                  </tr>
                ))}
                {lexiconDocs.map((d) => (
                  <tr key={`lex:${d.name}`}>
                    <td data-label={t("stage6.proj_col_kind")} className="syn-nowrap">{t("stage6.proj_kind_lexicon")}</td>
                    <td data-label={t("stage6.proj_col_item")}><span className="syn-mono syn-ref syn-project-id">{d.name}</span></td>
                    <td data-label={t("stage6.proj_col_scope")} className="syn-nowrap">{formatNumber(d.size_bytes)} B</td>
                    <td data-label={t("stage6.proj_col_state")}><span className={`${d.exists ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-muted"} syn-nowrap`}>{d.exists ? t("stage6.proj_doc_present") : t("stage6.proj_doc_missing")}</span></td>
                    {isAdmin ? <td data-label={t("stage6.proj_col_actions")}>—</td> : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? (
        <AutomationProjectsSection
          projectId={selectedProject} visibility={visibility} lexiconDocs={lexiconDocs} busy={busy}
          onSetVisibility={handleSetVisibility} onAssignNode={handleAssignNode}
          onCreateCartridge={handleCreateCartridge} onUpdateLexiconDoc={handleUpdateLexicon}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null} title={t("stage6.confirm_delete_title")}
        description={pendingDelete ? t("stage6.confirm_delete_body", { kind: pendingDelete.kind, id: pendingDelete.id }) : ""}
        confirmLabel={t("stage6.confirm_delete_accept")} cancelLabel={t("stage6.confirm_cancel")}
        busy={busyDelete} onConfirm={() => void handleConfirmDelete()} onCancel={closeDeleteModal}
      />
    </div>
  );
}
