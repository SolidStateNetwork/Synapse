import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  type CreateStackRequest, type StackDefinitionRecord, type StackDeployRequest,
  type StackDeploymentRecord, type StackRevisionRecord, type StackRollbackRequest,
  type StackSecretSetRequest, type StackTierApprovalRequest, type UpdateStackRequest,
  createStack, deleteStack, deleteStackSecret, deployStack, disableStackWebhook,
  getStacksStatus, importLegacyStacks, listStackDeployments, listStackRevisions,
  listStacks, redeployStack, refreshStackStatus, removeStack, rollbackStack,
  rotateStackWebhook, setStackSecret, updateStack,
} from "../stacksApi";
import {
  badgeClassForAutonomyTier, badgeClassForDeploymentStatus, badgeClassForStackStatus,
  isActiveStackStatus, shortSha, stackStatusLabelKey, stackToForm,
} from "../stacksHelpers";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import {
  StackDefinitionForm, StackDeployAndLifecycleSection,
  StackLegacyImportSection, StackSecretsAndWebhookSection,
} from "./StacksForms";

export interface StacksPanelProps {
  stacks: StackDefinitionRecord[]; moduleAvailable: boolean; dockerAvailable: boolean;
  isAdmin: boolean; csrfToken: string; onReload: () => Promise<void>; onError: (err: unknown) => void;
}

export function StacksPanel({
  stacks, moduleAvailable, dockerAvailable, isAdmin, csrfToken, onReload, onError,
}: StacksPanelProps): React.ReactElement {
  const { t, formatDateTime, formatNumber } = useI18n();
  const [filterProject, setFilterProject] = useState("");
  const [filterNode, setFilterNode] = useState("");
  const [localStacks, setLocalStacks] = useState<StackDefinitionRecord[]>(stacks);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [localDockerAvailable, setLocalDockerAvailable] = useState(dockerAvailable);
  const [selectedId, setSelectedId] = useState<string>(stacks[0]?.id ?? "");
  const [revisions, setRevisions] = useState<StackRevisionRecord[]>([]);
  const [deployments, setDeployments] = useState<StackDeploymentRecord[]>([]);
  const [reloading, setReloading] = useState(false);

  const [creatingNew, setCreatingNew] = useState(false);
  const [editingStack, setEditingStack] = useState<StackDefinitionRecord | null>(null);
  const [savingDef, setSavingDef] = useState(false);
  const [busySecret, setBusySecret] = useState(false);
  const [busyWebhook, setBusyWebhook] = useState(false);
  const [busyAction, setBusyAction] = useState(false);
  const [busyImport, setBusyImport] = useState(false);
  const [busyDelete, setBusyDelete] = useState(false);

  const [rotatedToken, setRotatedToken] = useState<{ stackId: string; plaintextToken: string; prefix: string } | null>(null);
  const [secretNotice, setSecretNotice] = useState<string | null>(null);
  const [webhookNotice, setWebhookNotice] = useState<string | null>(null);
  const [lifecycleNotice, setLifecycleNotice] = useState<string | null>(null);
  const [importNotice, setImportNotice] = useState<string | null>(null);
  const [pendingRemove, setPendingRemove] = useState<{ stack: StackDefinitionRecord; payload: StackTierApprovalRequest } | null>(null);
  const [pendingDelete, setPendingDelete] = useState<StackDefinitionRecord | null>(null);
  const [approvalResetSeq, setApprovalResetSeq] = useState(0);
  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const editingId = editingStack?.id ?? null;

  useEffect(() => { setLocalStacks(stacks); setLocalModuleAvailable(moduleAvailable); setLocalDockerAvailable(dockerAvailable); }, [stacks, moduleAvailable, dockerAvailable]);
  useEffect(() => {
    if (localStacks.length === 0) { setSelectedId(""); return; }
    if (!localStacks.some((s) => s.id === selectedId)) setSelectedId(localStacks[0].id);
  }, [localStacks, selectedId]);
  useEffect(() => { setRotatedToken(null); setSecretNotice(null); setWebhookNotice(null); setLifecycleNotice(null); }, [selectedId]);
  useEffect(() => () => { setRotatedToken(null); setPendingRemove(null); }, []);
  useEffect(() => {
    if (editingId === null && editOpenerRef.current) { restoreFormFocus(editOpenerRef.current); editOpenerRef.current = null; }
  }, [editingId]);

  const loadPanelData = useCallback(async () => {
    const [statusRes, listRes] = await Promise.allSettled([
      getStacksStatus({ nodeId: filterNode || undefined }),
      listStacks({ projectId: filterProject || undefined, nodeId: filterNode || undefined, limit: 100 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
      setLocalDockerAvailable(Boolean(statusRes.value.docker_available));
    } else onError(statusRes.reason);
    if (listRes.status === "fulfilled") {
      setLocalStacks(listRes.value.stacks || []);
      if (statusRes.status !== "fulfilled") setLocalModuleAvailable(Boolean(listRes.value.module_available));
    } else onError(listRes.reason);
  }, [filterNode, filterProject, onError]);

  const loadStackHistory = useCallback(async (stackId: string) => {
    if (!stackId) { setRevisions([]); setDeployments([]); return; }
    const [revRes, depRes] = await Promise.allSettled([listStackRevisions(stackId, { limit: 50 }), listStackDeployments(stackId, { limit: 50 })]);
    if (revRes.status === "fulfilled") setRevisions(revRes.value.revisions || []); else onError(revRes.reason);
    if (depRes.status === "fulfilled") setDeployments(depRes.value.deployments || []); else onError(depRes.reason);
  }, [onError]);

  useEffect(() => { void loadPanelData(); }, [loadPanelData]);
  useEffect(() => { void loadStackHistory(selectedId); }, [selectedId, loadStackHistory]);

  const projectOptions = useMemo(() => [...new Set(stacks.map((s) => s.project_id))].sort(), [stacks]);
  const nodeOptions = useMemo(() => [...new Set(stacks.map((s) => s.node_id))].sort(), [stacks]);
  const selectedStack = useMemo(() => localStacks.find((s) => s.id === selectedId) ?? null, [localStacks, selectedId]);
  const editInitial = useMemo(() => (editingStack ? stackToForm(editingStack) : undefined), [editingStack]);

  async function refreshAll(targetId?: string): Promise<void> {
    setReloading(true);
    onError(null);
    try { await onReload(); await loadPanelData(); await loadStackHistory(targetId ?? selectedId); } finally { setReloading(false); }
  }

  async function runBusy(setBusy: (v: boolean) => void, fn: () => Promise<void>, onCatch?: () => void): Promise<boolean> {
    setBusy(true);
    onError(null);
    try { await fn(); return true; } catch (err) { onCatch?.(); onError(err); return false; } finally { setBusy(false); }
  }

  const closeRemoveModal = (): void => { setPendingRemove(null); setApprovalResetSeq((prev) => prev + 1); };

  const handleCreate = (payload: CreateStackRequest): Promise<boolean> =>
    runBusy(setSavingDef, async () => {
      const res = await createStack(payload, { csrfToken });
      setCreatingNew(false); setSelectedId(res.stack.id); await refreshAll(res.stack.id);
    });

  const handleUpdate = (id: string, payload: UpdateStackRequest): Promise<boolean> =>
    runBusy(setSavingDef, async () => {
      await updateStack(id, payload, { csrfToken }); setEditingStack(null); await refreshAll(id);
    });

  const handleConfirmDelete = async (): Promise<void> => {
    if (!pendingDelete) return;
    const target = pendingDelete;
    await runBusy(setBusyDelete, async () => {
      await deleteStack(target.id, { csrfToken });
      if (editingStack?.id === target.id) { editOpenerRef.current = null; setEditingStack(null); }
      setPendingDelete(null); await refreshAll(target.id === selectedId ? "" : selectedId);
    }, () => setPendingDelete(null));
  };

  const handleSetSecret = (payload: StackSecretSetRequest): Promise<boolean> =>
    selectedStack
      ? runBusy(setBusySecret, async () => {
          setSecretNotice(null);
          const res = await setStackSecret(selectedStack.id, payload, { csrfToken });
          setSecretNotice(t("stacks.secret_saved_notice", { key: res.secret_key, stack: res.stack_id }));
          await refreshAll(selectedStack.id);
        })
      : Promise.resolve(false);

  const handleDeleteSecret = async (key: string): Promise<void> => {
    if (!selectedStack) return;
    setSecretNotice(null);
    await runBusy(setBusySecret, async () => {
      const res = await deleteStackSecret(selectedStack.id, key, { csrfToken });
      setSecretNotice(t("stacks.secret_deleted_notice", { key: res.deleted_key, stack: res.stack_id }));
      await refreshAll(selectedStack.id);
    });
  };

  const handleRotateWebhook = async (): Promise<void> => {
    if (!selectedStack) return;
    setWebhookNotice(null); setRotatedToken(null);
    await runBusy(setBusyWebhook, async () => {
      const res = await rotateStackWebhook(selectedStack.id, { csrfToken });
      setRotatedToken({ stackId: res.stack_id, plaintextToken: res.plaintext_token, prefix: res.prefix });
      await refreshAll(selectedStack.id);
    });
  };

  const handleDisableWebhook = async (): Promise<void> => {
    if (!selectedStack) return;
    setWebhookNotice(null); setRotatedToken(null);
    await runBusy(setBusyWebhook, async () => {
      await disableStackWebhook(selectedStack.id, { csrfToken });
      setWebhookNotice(t("stacks.webhook_disabled_notice", { stack: selectedStack.id }));
      await refreshAll(selectedStack.id);
    });
  };

  const runLifecycle = async (fn: () => Promise<{ action: string; stackId: string; status: string }>): Promise<void> => {
    setLifecycleNotice(null);
    await runBusy(setBusyAction, async () => {
      const res = await fn();
      setLifecycleNotice(t("stacks.deploy_success_notice", { action: res.action, stack: res.stackId, status: res.status }));
      await refreshAll(res.stackId);
    });
  };

  const handleConfirmRemove = async (): Promise<void> => {
    if (!pendingRemove) return;
    const { stack, payload } = pendingRemove;
    setLifecycleNotice(null);
    await runBusy(setBusyAction, async () => {
      const res = await removeStack(stack.id, payload, { csrfToken });
      closeRemoveModal();
      setLifecycleNotice(t("stacks.deploy_success_notice", { action: "remove", stack: res.stack.id, status: res.stack.current_status }));
      await refreshAll(res.stack.id);
    }, closeRemoveModal);
  };

  const handleRefreshStatus = async (): Promise<void> => {
    if (!selectedStack) return;
    setLifecycleNotice(null);
    await runBusy(setBusyAction, async () => {
      const res = await refreshStackStatus(selectedStack.id, { csrfToken });
      setLifecycleNotice(t("stacks.status_refreshed_notice", { stack: selectedStack.id, status: res.status, reasonSuffix: res.reason ? ` (${res.reason})` : "" }));
      await refreshAll(selectedStack.id);
    });
  };

  const handleImportLegacy = async (projectId: string): Promise<void> => {
    setImportNotice(null);
    await runBusy(setBusyImport, async () => {
      const res = await importLegacyStacks(projectId, { csrfToken });
      setImportNotice(t("stacks.legacy_result_notice", { project: res.project_id, imported: formatNumber(res.imported), skipped: formatNumber(res.skipped) }));
      await refreshAll();
    });
  };

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="stacks-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="stacks-heading" className="syn-title">{t("stacks.title")}</h2>
            <p className="syn-subtitle">{t("stacks.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("stacks.count_badge", { count: formatNumber(localStacks.length) })}</span>
            <span className={`syn-badge ${localDockerAvailable ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
              {localDockerAvailable ? t("stacks.docker_online_badge") : t("stacks.docker_offline_badge")}
            </span>
            {isAdmin ? (
              <button id="stacks-new-btn" className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => { setEditingStack(null); setCreatingNew((v) => !v); }}>
                {t("stacks.action_create_new")}
              </button>
            ) : null}
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("stacks.refreshing") : t("stacks.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("stacks.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("stacks.module_unavailable")}</div> : null}
        {localModuleAvailable && !localDockerAvailable ? <div className="syn-alert syn-alert-warn" role="status">{t("stacks.docker_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("stacks.operator_hint")}</p> : null}
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="stacks-filter-project">{t("stacks.filter_project_label")}</label>
            <select id="stacks-filter-project" name="stack_filter_project" className="syn-input" value={filterProject} onChange={(ev) => setFilterProject(ev.target.value)}>
              <option value="">{t("stacks.filter_all_projects")}</option>
              {projectOptions.map((proj) => <option key={proj} value={proj}>{proj}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="stacks-filter-node">{t("stacks.filter_node_label")}</label>
            <select id="stacks-filter-node" name="stack_filter_node" className="syn-input" value={filterNode} onChange={(ev) => setFilterNode(ev.target.value)}>
              <option value="">{t("stacks.filter_all_nodes")}</option>
              {nodeOptions.map((node) => <option key={node} value={node}>{node}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="stacks-select">{t("stacks.select_label")}</label>
            <select id="stacks-select" name="stack_selected_id" className="syn-input" value={selectedId} onChange={(ev) => setSelectedId(ev.target.value)}>
              {localStacks.length === 0 ? <option value="">{t("stacks.select_none")}</option> : localStacks.map((st) => <option key={st.id} value={st.id}>{st.name} ({st.id})</option>)}
            </select>
          </div>
        </div>
      </section>

      {isAdmin && creatingNew ? <StackDefinitionForm mode="create" busy={savingDef} onSubmitCreate={handleCreate} onCancel={() => setCreatingNew(false)} /> : null}
      {isAdmin && editingStack && editInitial ? (
        <StackDefinitionForm mode="edit" initial={editInitial} editingStack={editingStack} busy={savingDef} onSubmitUpdate={handleUpdate} onCancel={() => setEditingStack(null)} />
      ) : null}

      <section className="syn-card" aria-labelledby="stacks-defs-heading">
        <div className="syn-stack">
          <div>
            <h3 id="stacks-defs-heading" className="syn-title">{t("stacks.defs_title")}</h3>
            <p className="syn-subtitle">{t("stacks.defs_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stacks.defs_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("stacks.defs_col_stack")}</th>
                  <th scope="col">{t("stacks.defs_col_node")}</th>
                  <th scope="col">{t("stacks.defs_col_status")}</th>
                  <th scope="col">{t("stacks.defs_col_webhook")}</th>
                  <th scope="col">{t("stacks.defs_col_updated")}</th>
                  <th scope="col">{t("stacks.defs_col_actions")}</th>
                </tr>
              </thead>
              <tbody>
                {localStacks.length === 0 ? <tr><td colSpan={6}>{t("stacks.defs_empty")}</td></tr> : localStacks.map((st) => (
                  <tr key={st.id}>
                    <td data-label={t("stacks.defs_col_stack")}>
                      <div>{st.name}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{st.id} · {st.project_id}</div>
                    </td>
                    <td data-label={t("stacks.defs_col_node")} className="syn-mono syn-ref syn-project-id">{st.node_id}</td>
                    <td data-label={t("stacks.defs_col_status")}>
                      <div><span className={`${badgeClassForStackStatus(st.current_status)} syn-nowrap`}>{t(stackStatusLabelKey(st.current_status))}</span></div>
                      {st.status_reason ? <div className="syn-subtitle">{st.status_reason}</div> : null}
                    </td>
                    <td data-label={t("stacks.defs_col_webhook")}>
                      <div><span className={`syn-badge ${st.webhook_enabled ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>{st.webhook_enabled ? t("stacks.webhook_enabled") : t("stacks.webhook_disabled")}</span></div>
                      <div className="syn-subtitle syn-nowrap">{t("stacks.secrets_count", { count: formatNumber(st.secret_keys.length) })}</div>
                    </td>
                    <td data-label={t("stacks.defs_col_updated")} className="syn-nowrap">{formatDateTime(st.updated_at)}</td>
                    <td data-label={t("stacks.defs_col_actions")}>
                      <div className="syn-actions">
                        <button className={selectedId === st.id ? "syn-btn syn-btn-sm syn-btn-active" : "syn-btn syn-btn-sm"} type="button" onClick={() => setSelectedId(st.id)}>{t("stacks.action_inspect")}</button>
                        {isAdmin ? (
                          <>
                            <button className="syn-btn syn-btn-sm" type="button" onClick={(ev) => { editOpenerRef.current = ev.currentTarget; setCreatingNew(false); setEditingStack(st); }}>{t("stacks.action_edit")}</button>
                            <button className="syn-btn syn-btn-sm" type="button" disabled={isActiveStackStatus(st.current_status)} onClick={() => setPendingDelete(st)}>{t("stacks.action_delete")}</button>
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

      <section className="syn-card" aria-labelledby="stacks-revs-heading">
        <div className="syn-stack">
          <div>
            <h3 id="stacks-revs-heading" className="syn-title">{t("stacks.revs_title", { stack: selectedId || "—" })}</h3>
            <p className="syn-subtitle">{t("stacks.revs_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stacks.revs_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("stacks.revs_col_rev")}</th>
                  <th scope="col">{t("stacks.revs_col_digest")}</th>
                  <th scope="col">{t("stacks.revs_col_tier")}</th>
                  <th scope="col">{t("stacks.revs_col_env")}</th>
                  <th scope="col">{t("stacks.revs_col_meta")}</th>
                </tr>
              </thead>
              <tbody>
                {revisions.length === 0 ? <tr><td colSpan={5}>{t("stacks.revs_empty")}</td></tr> : revisions.map((rev) => (
                  <tr key={rev.id}>
                    <td data-label={t("stacks.revs_col_rev")}>
                      <div className="syn-actions">
                        <span className="syn-mono syn-nowrap">#{formatNumber(rev.revision_number)}</span>
                        {selectedStack?.active_revision_id === rev.id ? <span className="syn-badge syn-badge-ok syn-nowrap">{t("stacks.revs_active_badge")}</span> : null}
                      </div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{rev.id}</div>
                    </td>
                    <td data-label={t("stacks.revs_col_digest")} className="syn-mono syn-ref syn-project-id">{shortSha(rev.normalized_sha256, 12)}</td>
                    <td data-label={t("stacks.revs_col_tier")}>
                      <span className={`${badgeClassForAutonomyTier(rev.required_autonomy_tier)} syn-nowrap`}>{rev.required_autonomy_tier}</span>
                    </td>
                    <td data-label={t("stacks.revs_col_env")}>
                      {rev.env_scrubbed_preview ? <pre className="syn-pre-wrap syn-mono syn-ref syn-project-id">{rev.env_scrubbed_preview}</pre> : t("stacks.revs_no_preview")}
                    </td>
                    <td data-label={t("stacks.revs_col_meta")}>
                      <div className="syn-mono syn-ref syn-project-id">{rev.created_by}</div>
                      <div className="syn-subtitle syn-nowrap">{formatDateTime(rev.created_at)}</div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="stacks-deps-heading">
        <div className="syn-stack">
          <div>
            <h3 id="stacks-deps-heading" className="syn-title">{t("stacks.deps_title", { stack: selectedId || "—" })}</h3>
            <p className="syn-subtitle">{t("stacks.deps_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("stacks.deps_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("stacks.deps_col_action")}</th>
                  <th scope="col">{t("stacks.deps_col_status")}</th>
                  <th scope="col">{t("stacks.deps_col_tier")}</th>
                  <th scope="col">{t("stacks.deps_col_checkpoint")}</th>
                  <th scope="col">{t("stacks.deps_col_summary")}</th>
                </tr>
              </thead>
              <tbody>
                {deployments.length === 0 ? <tr><td colSpan={5}>{t("stacks.deps_empty")}</td></tr> : deployments.map((dep) => (
                  <tr key={dep.id}>
                    <td data-label={t("stacks.deps_col_action")} className="syn-mono syn-ref syn-project-id">{dep.action}</td>
                    <td data-label={t("stacks.deps_col_status")}>
                      <span className={`${badgeClassForDeploymentStatus(dep.status)} syn-nowrap`}>{t(stackStatusLabelKey(dep.status))}</span>
                    </td>
                    <td data-label={t("stacks.deps_col_tier")}>
                      <div><span className={`${badgeClassForAutonomyTier(dep.autonomy_tier)} syn-nowrap`}>{dep.autonomy_tier}</span></div>
                      {dep.approval_id ? <div className="syn-mono syn-ref syn-project-id syn-subtitle">{dep.approval_id}</div> : null}
                    </td>
                    <td data-label={t("stacks.deps_col_checkpoint")} className="syn-mono syn-ref syn-project-id">{dep.checkpoint_id || "—"}</td>
                    <td data-label={t("stacks.deps_col_summary")}>
                      <div>{dep.summary || "—"}</div>
                      <div className="syn-subtitle syn-nowrap">{formatDateTime(dep.created_at)}</div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin && selectedStack ? (
        <StackSecretsAndWebhookSection
          stack={selectedStack} moduleAvailable={localModuleAvailable} busySecret={busySecret} busyWebhook={busyWebhook}
          rotatedToken={rotatedToken} secretNotice={secretNotice} webhookNotice={webhookNotice}
          onSetSecret={handleSetSecret} onDeleteSecret={handleDeleteSecret} onRotateWebhook={handleRotateWebhook}
          onDisableWebhook={handleDisableWebhook} onDismissToken={() => setRotatedToken(null)}
        />
      ) : null}

      {isAdmin && selectedStack ? (
        <StackDeployAndLifecycleSection
          stack={selectedStack} revisions={revisions} moduleAvailable={localModuleAvailable} dockerAvailable={localDockerAvailable}
          busyAction={busyAction} approvalResetSeq={approvalResetSeq} lifecycleNotice={lifecycleNotice}
          onDeploy={(p: StackDeployRequest) => runLifecycle(async () => { const r = await deployStack(selectedStack.id, p, { csrfToken }); return { action: "deploy", stackId: r.stack.id, status: r.stack.current_status }; })}
          onRedeploy={(p: StackTierApprovalRequest) => runLifecycle(async () => { const r = await redeployStack(selectedStack.id, p, { csrfToken }); return { action: "redeploy", stackId: r.stack.id, status: r.stack.current_status }; })}
          onRollback={(p: StackRollbackRequest) => runLifecycle(async () => { const r = await rollbackStack(selectedStack.id, p, { csrfToken }); return { action: "rollback", stackId: r.stack.id, status: r.stack.current_status }; })}
          onRefreshStatus={handleRefreshStatus}
          onRequestRemove={(payload) => setPendingRemove({ stack: selectedStack, payload })}
        />
      ) : null}

      {isAdmin ? <StackLegacyImportSection busy={busyImport} notice={importNotice} onImportLegacy={handleImportLegacy} /> : null}

      <ConfirmModal
        open={pendingRemove !== null} title={t("stacks.confirm_remove_title")}
        description={pendingRemove ? t("stacks.confirm_remove_body", { name: pendingRemove.stack.name, id: pendingRemove.stack.id, tier: pendingRemove.payload.autonomy_tier ?? "TIER_3_SUPERVISED" }) : ""}
        confirmLabel={t("stacks.confirm_remove_accept")} cancelLabel={t("stacks.confirm_cancel")}
        busy={busyAction} onConfirm={() => void handleConfirmRemove()} onCancel={closeRemoveModal}
      />
      <ConfirmModal
        open={pendingDelete !== null} title={t("stacks.confirm_delete_title")}
        description={pendingDelete ? t("stacks.confirm_delete_body", { name: pendingDelete.name, id: pendingDelete.id }) : ""}
        confirmLabel={t("stacks.confirm_delete_accept")} cancelLabel={t("stacks.confirm_cancel")}
        busy={busyDelete} onConfirm={() => void handleConfirmDelete()} onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
