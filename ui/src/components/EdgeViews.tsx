import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isModuleNotRunningError } from "../api";
import {
  type CreateEdgeAdapterRequest, type EdgeAdapterTargetView, type EdgeCertificateRecord,
  type EdgeDNSRecord, type EdgeRouteRecord, type UpdateEdgeAdapterRequest,
  type UpsertEdgeCertificateRequest, type UpsertEdgeDNSRecordRequest, type UpsertEdgeRouteRequest,
  createEdgeAdapter, deleteEdgeAdapter, deleteEdgeCertificate, deleteEdgeDNSRecord, deleteEdgeRoute,
  evaluateEdgeCertificates, getEdgeStatus, importLegacyEdgeDomains, listEdgeAdapters,
  listEdgeCertificates, listEdgeDNSRecords, listEdgeRoutes, probeEdgeAdapter, renewEdgeCertificate,
  updateEdgeAdapter, upsertEdgeCertificate, upsertEdgeDNSRecord, upsertEdgeRoute,
} from "../edgeApi";
import {
  EDGE_CERT_STATES, badgeClassForEdgeAdapter, badgeClassForEdgeCertState, badgeClassForEdgeStatus,
  edgeAdapterToForm, formatEdgeAdapterSummary, truncateEdgeDigest,
} from "../edgeHelpers";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import { EdgeActionsForms } from "./EdgeActionsForms";
import { EdgeAdapterForm } from "./EdgeForms";

type EdgeDeleteTarget =
  | { kind: "adapter"; id: string } | { kind: "route"; id: string }
  | { kind: "dns"; id: string } | { kind: "certificate"; id: string };

export interface EdgePanelProps {
  routes: EdgeRouteRecord[]; moduleAvailable: boolean; applierAvailable: boolean;
  isAdmin: boolean; csrfToken: string; onReload: () => Promise<void>; onError: (err: unknown) => void;
}

export function EdgePanel({
  routes, moduleAvailable, applierAvailable, isAdmin, csrfToken, onReload, onError,
}: EdgePanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const [filterProject, setFilterProject] = useState("");
  const [filterZone, setFilterZone] = useState("");
  const [filterState, setFilterState] = useState("");

  const [adapters, setAdapters] = useState<EdgeAdapterTargetView[]>([]);
  const [localRoutes, setLocalRoutes] = useState<EdgeRouteRecord[]>(routes);
  const [dnsRecords, setDnsRecords] = useState<EdgeDNSRecord[]>([]);
  const [certs, setCerts] = useState<EdgeCertificateRecord[]>([]);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [localApplierAvailable, setLocalApplierAvailable] = useState(applierAvailable);

  const [reloading, setReloading] = useState(false);
  const [creatingAdapter, setCreatingAdapter] = useState(false);
  const [editingAdapter, setEditingAdapter] = useState<EdgeAdapterTargetView | null>(null);
  const [busySave, setBusySave] = useState(false);
  const [busyAction, setBusyAction] = useState(false);
  const [busyEval, setBusyEval] = useState(false);
  const [busyDelete, setBusyDelete] = useState(false);
  const [renewCertId, setRenewCertId] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [deleteApprovalId, setDeleteApprovalId] = useState("");
  const [pendingDelete, setPendingDelete] = useState<EdgeDeleteTarget | null>(null);
  const editOpenerRef = useRef<HTMLButtonElement | null>(null);
  const editingId = editingAdapter?.id ?? null;

  useEffect(() => {
    setLocalRoutes(routes); setLocalModuleAvailable(moduleAvailable); setLocalApplierAvailable(applierAvailable);
  }, [routes, moduleAvailable, applierAvailable]);
  useEffect(() => {
    if (editingId === null && editOpenerRef.current) { restoreFormFocus(editOpenerRef.current); editOpenerRef.current = null; }
  }, [editingId]);
  useEffect(() => () => { setDeleteApprovalId(""); }, []);

  const loadPanelData = useCallback(async () => {
    const [statusRes, adaptersRes, routesRes, dnsRes, certsRes] = await Promise.allSettled([
      getEdgeStatus(), listEdgeAdapters({ limit: 100 }),
      listEdgeRoutes({ projectId: filterProject || undefined, limit: 100 }),
      listEdgeDNSRecords({ projectId: filterProject || undefined, zone: filterZone || undefined, limit: 100 }),
      listEdgeCertificates({ projectId: filterProject || undefined, state: filterState || undefined, limit: 100 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
      setLocalApplierAvailable(Boolean(statusRes.value.applier_available));
    } else if (isModuleNotRunningError(statusRes.reason)) { setLocalModuleAvailable(false); setLocalApplierAvailable(false); }
    else onError(statusRes.reason);
    if (adaptersRes.status === "fulfilled") setAdapters(adaptersRes.value.adapters || []);
    else if (!isModuleNotRunningError(adaptersRes.reason)) onError(adaptersRes.reason);
    if (routesRes.status === "fulfilled") setLocalRoutes(routesRes.value.routes || []);
    else if (!isModuleNotRunningError(routesRes.reason)) onError(routesRes.reason);
    if (dnsRes.status === "fulfilled") setDnsRecords(dnsRes.value.records || []);
    else if (!isModuleNotRunningError(dnsRes.reason)) onError(dnsRes.reason);
    if (certsRes.status === "fulfilled") setCerts(certsRes.value.certificates || []);
    else if (!isModuleNotRunningError(certsRes.reason)) onError(certsRes.reason);
  }, [filterProject, filterZone, filterState, onError]);

  useEffect(() => { void loadPanelData(); }, [loadPanelData]);

  const projectOptions = useMemo(() => {
    const ids = new Set<string>();
    for (const r of routes) if (r.project_id) ids.add(r.project_id);
    for (const d of dnsRecords) if (d.project_id) ids.add(d.project_id);
    for (const c of certs) if (c.project_id) ids.add(c.project_id);
    return [...ids].sort();
  }, [routes, dnsRecords, certs]);
  const zoneOptions = useMemo(() => [...new Set(dnsRecords.map((d) => d.zone).filter(Boolean))].sort(), [dnsRecords]);
  const editInitial = useMemo(() => (editingAdapter ? edgeAdapterToForm(editingAdapter) : undefined), [editingAdapter]);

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
      if (kind === "adapter") await deleteEdgeAdapter(id, { csrfToken });
      else if (kind === "route") await deleteEdgeRoute(id, apr, { csrfToken });
      else if (kind === "dns") await deleteEdgeDNSRecord(id, apr, { csrfToken });
      else await deleteEdgeCertificate(id, { csrfToken });
      if (kind === "adapter" && editingAdapter?.id === id) { editOpenerRef.current = null; setEditingAdapter(null); }
      closeDeleteModal(); await refreshAll();
    }, closeDeleteModal);
  };

  const handleCreateAdapter = (p: CreateEdgeAdapterRequest): Promise<boolean> => runBusy(setBusySave, async () => {
    const res = await createEdgeAdapter(p, { csrfToken }); setCreatingAdapter(false);
    setActionNotice(t("edge.actions_saved_notice", { kind: "adapter", id: res.adapter.id })); await refreshAll();
  });
  const handleUpdateAdapter = (id: string, p: UpdateEdgeAdapterRequest): Promise<boolean> => runBusy(setBusySave, async () => {
    const res = await updateEdgeAdapter(id, p, { csrfToken }); setEditingAdapter(null);
    setActionNotice(t("edge.actions_saved_notice", { kind: "adapter", id: res.adapter.id })); await refreshAll();
  });
  const handleProbeAdapter = (id: string): void => { void runBusy(setBusyAction, async () => { await probeEdgeAdapter(id, { csrfToken }); await loadPanelData(); }); };
  const handleEvaluateCerts = (): void => { void runBusy(setBusyEval, async () => {
    const s = (await evaluateEdgeCertificates({}, { csrfToken })).evaluation.summary;
    setActionNotice(t("edge.certs_eval_notice", { total: formatNumber(s.total), healthy: formatNumber(s.healthy), due: formatNumber(s.renewal_due), critical: formatNumber(s.critical), expired: formatNumber(s.expired) }));
    await loadPanelData();
  }); };
  const handleUpsertRoute = (p: UpsertEdgeRouteRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await upsertEdgeRoute(p, { csrfToken }); setActionNotice(t("edge.actions_saved_notice", { kind: "route", id: res.route.id })); await refreshAll();
  });
  const handleUpsertDNS = (p: UpsertEdgeDNSRecordRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await upsertEdgeDNSRecord(p, { csrfToken }); setActionNotice(t("edge.actions_saved_notice", { kind: "dns", id: res.record.id })); await refreshAll();
  });
  const handleUpsertCert = (p: UpsertEdgeCertificateRequest): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await upsertEdgeCertificate(p, { csrfToken }); setActionNotice(t("edge.actions_saved_notice", { kind: "certificate", id: res.certificate.id })); await loadPanelData();
  });
  const handleRenewCert = (id: string, notAfter: string): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await renewEdgeCertificate(id, notAfter, { csrfToken }); setActionNotice(t("edge.actions_saved_notice", { kind: "certificate", id: res.certificate.id })); await loadPanelData();
  });
  const handleImportLegacy = (projectId: string): Promise<boolean> => runBusy(setBusyAction, async () => {
    const res = await importLegacyEdgeDomains(projectId, { csrfToken });
    setActionNotice(t("edge.actions_legacy_notice", { project: res.project_id, imported: formatNumber(res.imported), skipped: formatNumber(res.skipped) }));
    await refreshAll();
  });

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="edge-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="edge-heading" className="syn-title">{t("edge.title")}</h2>
            <p className="syn-subtitle">{t("edge.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("edge.count_badge", { count: formatNumber(localRoutes.length) })}</span>
            <span className={`syn-badge ${localApplierAvailable ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
              {localApplierAvailable ? t("edge.applier_online_badge") : t("edge.applier_offline_badge")}
            </span>
            {isAdmin ? (
              <button id="edge-adapter-new-btn" className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => { setEditingAdapter(null); setCreatingAdapter((v) => !v); }}>
                {t("edge.adapter_new")}
              </button>
            ) : null}
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("edge.refreshing") : t("edge.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("edge.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("edge.module_unavailable")}</div> : null}
        {localModuleAvailable && !localApplierAvailable ? <div className="syn-alert syn-alert-warn" role="status">{t("edge.applier_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("edge.operator_hint")}</p> : null}
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="edge-filter-project">{t("edge.filter_project_label")}</label>
            <select id="edge-filter-project" name="edge_filter_project" className="syn-input" value={filterProject} onChange={(e) => setFilterProject(e.target.value)}>
              <option value="">{t("edge.filter_all_projects")}</option>
              {projectOptions.map((p) => <option key={p} value={p}>{p}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="edge-filter-zone">{t("edge.filter_zone_label")}</label>
            <select id="edge-filter-zone" name="edge_filter_zone" className="syn-input" value={filterZone} onChange={(e) => setFilterZone(e.target.value)}>
              <option value="">{t("edge.filter_all")}</option>
              {zoneOptions.map((z) => <option key={z} value={z}>{z}</option>)}
            </select>
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor="edge-filter-cert-state">{t("edge.filter_cert_state_label")}</label>
            <select id="edge-filter-cert-state" name="edge_filter_cert_state" className="syn-input" value={filterState} onChange={(e) => setFilterState(e.target.value)}>
              <option value="">{t("edge.filter_all_states")}</option>
              {EDGE_CERT_STATES.map((s) => <option key={s} value={s}>{s}</option>)}
            </select>
          </div>
          {isAdmin ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor="edge-delete-approval-id">{t("edge.delete_approval_label")}</label>
              <input id="edge-delete-approval-id" name="edge_delete_approval_id" className="syn-input syn-mono" maxLength={128} autoComplete="off" value={deleteApprovalId} onChange={(e) => setDeleteApprovalId(e.target.value)} aria-describedby="edge-delete-approval-hint" />
              <p id="edge-delete-approval-hint" className="syn-subtitle">{t("edge.delete_approval_hint")}</p>
            </div>
          ) : null}
        </div>
      </section>

      {isAdmin && creatingAdapter ? <EdgeAdapterForm mode="create" busy={busySave} onSubmitCreate={handleCreateAdapter} onCancel={() => setCreatingAdapter(false)} /> : null}
      {isAdmin && editingAdapter && editInitial ? <EdgeAdapterForm mode="edit" initial={editInitial} editingAdapter={editingAdapter} busy={busySave} onSubmitUpdate={handleUpdateAdapter} onCancel={() => setEditingAdapter(null)} /> : null}

      <section className="syn-card" aria-labelledby="edge-adapters-heading">
        <div className="syn-stack">
          <div><h3 id="edge-adapters-heading" className="syn-title">{t("edge.adapters_title")}</h3><p className="syn-subtitle">{t("edge.adapters_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("edge.adapters_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("edge.adapters_col_adapter")}</th><th scope="col">{t("edge.adapters_col_kind")}</th><th scope="col">{t("edge.adapters_col_auth")}</th>
                <th scope="col">{t("edge.adapters_col_status")}</th><th scope="col">{t("edge.adapters_col_summary")}</th>{isAdmin ? <th scope="col">{t("edge.adapters_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {adapters.length === 0 ? <tr><td colSpan={isAdmin ? 6 : 5}>{t("edge.adapters_empty")}</td></tr> : adapters.map((a) => (
                  <tr key={a.id}>
                    <td data-label={t("edge.adapters_col_adapter")}><span className="syn-mono syn-ref syn-project-id">{a.id}</span> · {a.name}</td>
                    <td data-label={t("edge.adapters_col_kind")} className="syn-nowrap">{a.kind}</td>
                    <td data-label={t("edge.adapters_col_auth")} className="syn-nowrap">{a.auth_scheme}</td>
                    <td data-label={t("edge.adapters_col_status")}><span className={`${badgeClassForEdgeAdapter(a.enabled, a.last_reachable)} syn-nowrap`}>{!a.enabled ? t("edge.adapter_status_disabled") : a.last_reachable ? t("edge.adapter_status_ok") : t("edge.adapter_status_warn")}</span></td>
                    <td data-label={t("edge.adapters_col_summary")} className="syn-mono syn-ref">{formatEdgeAdapterSummary(a.last_summary)}</td>
                    {isAdmin ? (
                      <td data-label={t("edge.adapters_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" disabled={busyAction || !localModuleAvailable} onClick={() => handleProbeAdapter(a.id)}>{t("edge.adapter_probe")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={(ev) => { editOpenerRef.current = ev.currentTarget; setCreatingAdapter(false); setEditingAdapter(a); }}>{t("edge.action_edit")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "adapter", id: a.id })}>{t("edge.action_delete")}</button>
                      </div></td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="edge-routes-heading">
        <div className="syn-stack">
          <div><h3 id="edge-routes-heading" className="syn-title">{t("edge.routes_title")}</h3><p className="syn-subtitle">{t("edge.routes_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("edge.routes_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("edge.routes_col_route")}</th><th scope="col">{t("edge.routes_col_target")}</th><th scope="col">{t("edge.routes_col_upstream")}</th>
                <th scope="col">{t("edge.routes_col_tls")}</th><th scope="col">{t("edge.routes_col_status")}</th><th scope="col">{t("edge.routes_col_digest")}</th>{isAdmin ? <th scope="col">{t("edge.routes_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {localRoutes.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("edge.routes_empty")}</td></tr> : localRoutes.map((r) => (
                  <tr key={r.id}>
                    <td data-label={t("edge.routes_col_route")}><span className="syn-mono syn-ref syn-project-id">{r.id}</span></td>
                    <td data-label={t("edge.routes_col_target")} className="syn-mono syn-ref">{r.domain}{r.path_prefix}</td>
                    <td data-label={t("edge.routes_col_upstream")} className="syn-mono syn-ref">{r.upstream_service}:{r.upstream_port}</td>
                    <td data-label={t("edge.routes_col_tls")} className="syn-nowrap">{r.tls_mode}</td>
                    <td data-label={t("edge.routes_col_status")}><span className={`${badgeClassForEdgeStatus(r.current_status)} syn-nowrap`}>{r.current_status}</span></td>
                    <td data-label={t("edge.routes_col_digest")} className="syn-mono syn-nowrap">{truncateEdgeDigest(r.plan_sha256)}</td>
                    {isAdmin ? <td data-label={t("edge.routes_col_actions")}><button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "route", id: r.id })}>{t("edge.action_delete")}</button></td> : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="edge-dns-heading">
        <div className="syn-stack">
          <div><h3 id="edge-dns-heading" className="syn-title">{t("edge.dns_title")}</h3><p className="syn-subtitle">{t("edge.dns_subtitle")}</p></div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("edge.dns_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("edge.dns_col_record")}</th><th scope="col">{t("edge.dns_col_zone")}</th><th scope="col">{t("edge.dns_col_type")}</th>
                <th scope="col">{t("edge.dns_col_value")}</th><th scope="col">{t("edge.dns_col_ttl")}</th><th scope="col">{t("edge.dns_col_status")}</th>{isAdmin ? <th scope="col">{t("edge.dns_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {dnsRecords.length === 0 ? <tr><td colSpan={isAdmin ? 7 : 6}>{t("edge.dns_empty")}</td></tr> : dnsRecords.map((d) => (
                  <tr key={d.id}>
                    <td data-label={t("edge.dns_col_record")}><span className="syn-mono syn-ref syn-project-id">{d.id}</span></td>
                    <td data-label={t("edge.dns_col_zone")} className="syn-mono syn-ref">{d.name} · {d.zone}</td>
                    <td data-label={t("edge.dns_col_type")} className="syn-nowrap">{d.record_type}</td>
                    <td data-label={t("edge.dns_col_value")} className="syn-mono syn-ref">{d.value}</td>
                    <td data-label={t("edge.dns_col_ttl")} className="syn-nowrap">{formatNumber(d.ttl_seconds)}s</td>
                    <td data-label={t("edge.dns_col_status")}><span className={`${badgeClassForEdgeStatus(d.current_status)} syn-nowrap`}>{d.current_status}</span></td>
                    {isAdmin ? <td data-label={t("edge.dns_col_actions")}><button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "dns", id: d.id })}>{t("edge.action_delete")}</button></td> : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="edge-certs-heading">
        <div className="syn-stack">
          <div className="syn-section-head">
            <div><h3 id="edge-certs-heading" className="syn-title">{t("edge.certs_title")}</h3><p className="syn-subtitle">{t("edge.certs_subtitle")}</p></div>
            {isAdmin ? (
              <button id="edge-cert-eval-btn" className="syn-btn syn-btn-sm" type="button" disabled={busyEval || !localModuleAvailable} onClick={handleEvaluateCerts}>
                {busyEval ? t("edge.certs_evaluating") : t("edge.certs_evaluate")}
              </button>
            ) : null}
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("edge.certs_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead><tr>
                <th scope="col">{t("edge.certs_col_cert")}</th><th scope="col">{t("edge.certs_col_domain")}</th><th scope="col">{t("edge.certs_col_expiry")}</th>
                <th scope="col">{t("edge.certs_col_state")}</th><th scope="col">{t("edge.certs_col_days")}</th>{isAdmin ? <th scope="col">{t("edge.certs_col_actions")}</th> : null}
              </tr></thead>
              <tbody>
                {certs.length === 0 ? <tr><td colSpan={isAdmin ? 6 : 5}>{t("edge.certs_empty")}</td></tr> : certs.map((c) => (
                  <tr key={c.id}>
                    <td data-label={t("edge.certs_col_cert")}><span className="syn-mono syn-ref syn-project-id">{c.id}</span></td>
                    <td data-label={t("edge.certs_col_domain")} className="syn-mono syn-ref">{c.domain}</td>
                    <td data-label={t("edge.certs_col_expiry")} className="syn-mono syn-nowrap">{c.not_after.slice(0, 10)}</td>
                    <td data-label={t("edge.certs_col_state")}><span className={`${badgeClassForEdgeCertState(c.state)} syn-nowrap`}>{c.state}</span></td>
                    <td data-label={t("edge.certs_col_days")} className="syn-nowrap">{formatNumber(c.days_left)}</td>
                    {isAdmin ? (
                      <td data-label={t("edge.certs_col_actions")}><div className="syn-actions">
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setRenewCertId(c.id)}>{t("edge.action_renew")}</button>
                        <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "certificate", id: c.id })}>{t("edge.action_delete")}</button>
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
        <EdgeActionsForms
          moduleAvailable={localModuleAvailable} busy={busyAction} renewCertId={renewCertId}
          onCancelRenew={() => setRenewCertId(null)} onUpsertRoute={handleUpsertRoute} onUpsertDNS={handleUpsertDNS}
          onUpsertCert={handleUpsertCert} onRenewCert={handleRenewCert} onImportLegacy={handleImportLegacy} actionNotice={actionNotice}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null} title={t("edge.confirm_delete_title")}
        description={pendingDelete ? t("edge.confirm_delete_body", { kind: pendingDelete.kind, id: pendingDelete.id }) : ""}
        confirmLabel={t("edge.confirm_delete_accept")} cancelLabel={t("edge.confirm_cancel")}
        busy={busyDelete} onConfirm={() => void handleConfirmDelete()} onCancel={closeDeleteModal}
      />
    </div>
  );
}
