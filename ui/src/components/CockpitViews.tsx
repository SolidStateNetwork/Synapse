import React, { useCallback, useEffect, useState } from "react";
import {
  type CockpitChartSeries,
  type CockpitGatewayView,
  type CockpitOverviewResponse,
  applyCockpitUpgrade,
  createCockpitGateway,
  createCockpitUpgrade,
  createUsageExport,
  deleteCockpitGateway,
  deleteCockpitService,
  deleteCockpitUpgrade,
  downloadUsageExportRaw,
  executeCockpitServiceAction,
  getCockpitChart,
  getCockpitOverview,
  patchCockpitGateway,
  probeCockpitGateway,
  registerCockpitService,
} from "../cockpitApi";
import {
  type CockpitMetric,
  type CockpitWindow,
  applyPatchedGateway,
  badgeClassForServiceStatus,
  badgeClassForUpgradeStatus,
  defaultExportWindow,
  formatMicroUsd,
  gatewayAccessibleTarget,
  gatewayToggleKeys,
  gatewayToggleNextState,
  isValidCockpitSlug,
  isValidRfc3339Utc,
  triggerCockpitDownload,
  truncateHash12,
} from "../cockpitHelpers";
import { useI18n } from "../i18n";
import { CockpitChartsSection } from "./CockpitChartsSection";
import { type CockpitConfirmState, CockpitForms } from "./CockpitForms";

export interface CockpitPanelProps {
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function CockpitPanel({ isAdmin, csrfToken, onReload, onError }: CockpitPanelProps): React.ReactElement {
  const { t, formatDateTime, formatNumber, localizeError } = useI18n();
  const [overview, setOverview] = useState<CockpitOverviewResponse | null>(null);
  const [metric, setMetric] = useState<CockpitMetric>("cpu_percent");
  const [windowRange, setWindowRange] = useState<CockpitWindow>("24h");
  const [nodeFilter, setNodeFilter] = useState("");
  const [series, setSeries] = useState<CockpitChartSeries | null>(null);
  const [chartLoading, setChartLoading] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [togglingGatewayId, setTogglingGatewayId] = useState<string | null>(null);
  const [gatewayToggleRawErr, setGatewayToggleRawErr] = useState<unknown>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<CockpitConfirmState>(null);

  const defaults = defaultExportWindow();
  const [expTenant, setExpTenant] = useState("default");
  const [expStart, setExpStart] = useState(defaults.start);
  const [expEnd, setExpEnd] = useState(defaults.end);
  const [expFormat, setExpFormat] = useState<"json" | "csv">("json");
  const [expErr, setExpErr] = useState<string | null>(null);

  const loadOverview = useCallback(async () => {
    try {
      const data = await getCockpitOverview();
      setOverview(data);
    } catch (err) {
      onError(err);
    }
  }, [onError]);

  const loadChart = useCallback(async (m: CockpitMetric, w: CockpitWindow, node: string) => {
    setChartLoading(true);
    try {
      const res = await getCockpitChart({ metric: m, window: w, node_id: node });
      setSeries(res.series);
    } catch (err) {
      onError(err);
    } finally {
      setChartLoading(false);
    }
  }, [onError]);

  useEffect(() => {
    void loadOverview();
    void loadChart("cpu_percent", "24h", "");
  }, [loadOverview, loadChart]);

  async function refreshAll(): Promise<void> {
    setReloading(true);
    onError(null);
    setGatewayToggleRawErr(null);
    setNotice(null);
    try {
      await onReload();
      await loadOverview();
      await loadChart(metric, windowRange, nodeFilter);
    } finally {
      setReloading(false);
    }
  }

  async function runAction(fn: () => Promise<string>): Promise<boolean> {
    setBusy(true);
    setNotice(null);
    setGatewayToggleRawErr(null);
    onError(null);
    try {
      const msg = await fn();
      setNotice(msg);
      await loadOverview();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleGateway(g: CockpitGatewayView): Promise<void> {
    if (!isAdmin || busy || togglingGatewayId !== null) return;
    setTogglingGatewayId(g.id);
    setBusy(true);
    setGatewayToggleRawErr(null);
    setNotice(null);
    onError(null);
    try {
      const nextEnabled = gatewayToggleNextState(g.enabled);
      const keys = gatewayToggleKeys(g.enabled);
      const res = await patchCockpitGateway(g.id, { enabled: nextEnabled }, csrfToken);
      setOverview((prev) => (prev ? { ...prev, gateways: applyPatchedGateway(prev.gateways, res.gateway) } : prev));
      setNotice(t(keys.noticeKey, { name: gatewayAccessibleTarget(res.gateway) }));
      await loadOverview();
    } catch (err) {
      setGatewayToggleRawErr(err);
    } finally {
      setTogglingGatewayId(null);
      setBusy(false);
    }
  }

  async function handleConfirmExecute(target: NonNullable<CockpitConfirmState>, approvalId: string): Promise<void> {
    setConfirm(null);
    if (target.kind === "restart") {
      await runAction(async () => {
        await executeCockpitServiceAction(target.id, { action: "restart", approval_id: approvalId }, csrfToken);
        return t("cockpit.notice_action_ok");
      });
    } else if (target.kind === "apply") {
      await runAction(async () => {
        await applyCockpitUpgrade(target.id, approvalId, csrfToken);
        return t("cockpit.notice_action_ok");
      });
    } else if (target.kind === "delete_service") {
      await runAction(async () => {
        await deleteCockpitService(target.id, csrfToken);
        return t("cockpit.notice_action_ok");
      });
    } else if (target.kind === "delete_upgrade") {
      await runAction(async () => {
        await deleteCockpitUpgrade(target.id, csrfToken);
        return t("cockpit.notice_action_ok");
      });
    } else if (target.kind === "delete_gateway") {
      await runAction(async () => {
        await deleteCockpitGateway(target.id, csrfToken);
        return t("cockpit.notice_action_ok");
      });
    }
  }

  const handleConfirmCancel = useCallback(() => setConfirm(null), []);

  function validateExportInputs(): boolean {
    if (
      !isValidCockpitSlug(expTenant) ||
      !isValidRfc3339Utc(expStart) ||
      !isValidRfc3339Utc(expEnd) ||
      Date.parse(expStart) >= Date.parse(expEnd)
    ) {
      setExpErr(t("cockpit.val_export_window"));
      return false;
    }
    setExpErr(null);
    return true;
  }

  async function handleDownloadExport(fmt: "json" | "csv"): Promise<void> {
    if (!validateExportInputs()) return;
    setBusy(true);
    setGatewayToggleRawErr(null);
    onError(null);
    try {
      const res = await downloadUsageExportRaw({
        tenant_id: expTenant.trim(),
        period_start: expStart.trim(),
        period_end: expEnd.trim(),
        format: fmt,
      });
      triggerCockpitDownload(res);
      setNotice(t("cockpit.notice_export_done", { hash: truncateHash12(res.sha256) }));
    } catch (err) {
      onError(err);
    } finally {
      setBusy(false);
    }
  }

  const st = overview?.status;
  const services = overview?.services ?? [];
  const upgrades = overview?.upgrades ?? [];
  const gateways = overview?.gateways ?? [];
  const exports = overview?.usage_exports ?? [];
  const gatewayToggleErr = gatewayToggleRawErr !== null ? localizeError(gatewayToggleRawErr) : null;

  return (
    <div className="syn-stack">
      <section className="syn-card syn-stack">
        <div className="syn-section-head">
          <div>
            <h1 className="syn-title">{t("cockpit.title")}</h1>
            <p className="syn-subtitle">{t("cockpit.subtitle")}</p>
          </div>
          <button
            type="button"
            className="syn-btn"
            disabled={reloading || busy || togglingGatewayId !== null}
            onClick={() => { void refreshAll(); }}
          >
            {reloading ? t("cockpit.refreshing") : t("cockpit.refresh_button")}
          </button>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("cockpit.boundary_banner")}</div>
        {!isAdmin ? <div className="syn-alert">{t("cockpit.operator_hint")}</div> : null}
        {notice ? <div className="syn-alert syn-alert-ok">{notice}</div> : null}
        <div className="syn-grid">
          <div className="syn-card">
            <div className="syn-label">{t("cockpit.summary_applier")}</div>
            <span className={st?.applier_available ? "syn-badge syn-badge-ok syn-nowrap" : "syn-badge syn-badge-muted syn-nowrap"}>
              {st?.applier_available ? t("cockpit.flag_on") : t("cockpit.flag_off")}
            </span>
          </div>
          <div className="syn-card">
            <div className="syn-label">{t("cockpit.summary_approvals")}</div>
            <span className={st?.approvals_available ? "syn-badge syn-badge-ok syn-nowrap" : "syn-badge syn-badge-muted syn-nowrap"}>
              {st?.approvals_available ? t("cockpit.flag_on") : t("cockpit.flag_off")}
            </span>
          </div>
          <div className="syn-card">
            <div className="syn-label">{t("cockpit.summary_vault")}</div>
            <span className={st?.vault_available ? "syn-badge syn-badge-ok syn-nowrap" : "syn-badge syn-badge-muted syn-nowrap"}>
              {st?.vault_available ? t("cockpit.flag_on") : t("cockpit.flag_off")}
            </span>
          </div>
          <div className="syn-card">
            <div className="syn-label">{t("cockpit.summary_loopback")}</div>
            <span className={st?.loopback_http_allowed ? "syn-badge syn-badge-warn syn-nowrap" : "syn-badge syn-badge-muted syn-nowrap"}>
              {st?.loopback_http_allowed ? t("cockpit.flag_on") : t("cockpit.flag_off")}
            </span>
          </div>
        </div>
      </section>

      <CockpitChartsSection
        metric={metric}
        windowRange={windowRange}
        nodeFilter={nodeFilter}
        series={series}
        loading={chartLoading}
        onMetricChange={(m) => { setMetric(m); void loadChart(m, windowRange, nodeFilter); }}
        onWindowChange={(w) => { setWindowRange(w); void loadChart(metric, w, nodeFilter); }}
        onNodeFilterChange={setNodeFilter}
        onReloadChart={() => { void loadChart(metric, windowRange, nodeFilter); }}
      />

      <section className="syn-card syn-stack" aria-label={t("cockpit.services_title")}>
        <h2 className="syn-title">{t("cockpit.services_title")}</h2>
        <p className="syn-subtitle">{t("cockpit.services_subtitle")}</p>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("cockpit.services_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th>{t("cockpit.services_col_unit")}</th>
                <th>{t("cockpit.services_col_target")}</th>
                <th>{t("cockpit.services_col_guard")}</th>
                <th>{t("cockpit.services_col_status")}</th>
                <th>{t("cockpit.services_col_checkpoint")}</th>
                {isAdmin ? <th>{t("cockpit.services_col_actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {services.length === 0 ? (
                <tr><td colSpan={isAdmin ? 6 : 5}>{t("cockpit.services_empty")}</td></tr>
              ) : services.map((u) => (
                <tr key={u.id}>
                  <td data-label={t("cockpit.services_col_unit")}>
                    <span className="syn-mono syn-ref syn-project-id">{u.unit_name}</span>
                    {u.display_name ? <div className="syn-subtitle">{u.display_name}</div> : null}
                  </td>
                  <td data-label={t("cockpit.services_col_target")} className="syn-mono syn-ref syn-project-id">{`${u.project_id} / ${u.node_id}`}</td>
                  <td data-label={t("cockpit.services_col_guard")}>
                    <span className={u.life_support ? "syn-badge syn-badge-danger syn-nowrap" : "syn-badge syn-badge-muted syn-nowrap"}>
                      {u.life_support ? t("cockpit.life_support_badge") : t("cockpit.standard_badge")}
                    </span>
                    <div className="syn-subtitle syn-mono">{u.autonomy_tier}</div>
                  </td>
                  <td data-label={t("cockpit.services_col_status")}><span className={badgeClassForServiceStatus(u.last_status)}>{u.last_status}</span></td>
                  <td data-label={t("cockpit.services_col_checkpoint")} className="syn-mono syn-nowrap">{u.last_checkpoint_id || "—"}</td>
                  {isAdmin ? (
                    <td data-label={t("cockpit.services_col_actions")}>
                      <div className="syn-actions">
                        <button type="button" className="syn-btn syn-btn-sm" disabled={busy} onClick={() => { void runAction(async () => { await executeCockpitServiceAction(u.id, { action: "reload" }, csrfToken); return t("cockpit.notice_action_ok"); }); }}>{t("cockpit.action_reload")}</button>
                        <button type="button" className="syn-btn syn-btn-sm" disabled={busy} onClick={() => setConfirm({ kind: "restart", id: u.id, label: u.unit_name })}>{t("cockpit.action_restart")}</button>
                        <button type="button" className="syn-btn syn-btn-sm" disabled={busy} onClick={() => setConfirm({ kind: "delete_service", id: u.id, label: u.unit_name })}>{t("cockpit.action_delete")}</button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card syn-stack" aria-label={t("cockpit.upgrades_title")}>
        <h2 className="syn-title">{t("cockpit.upgrades_title")}</h2>
        <p className="syn-subtitle">{t("cockpit.upgrades_subtitle")}</p>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("cockpit.upgrades_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th>{t("cockpit.upgrades_col_id")}</th>
                <th>{t("cockpit.upgrades_col_target")}</th>
                <th>{t("cockpit.upgrades_col_reboot")}</th>
                <th>{t("cockpit.upgrades_col_digest")}</th>
                <th>{t("cockpit.upgrades_col_status")}</th>
                {isAdmin ? <th>{t("cockpit.upgrades_col_actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {upgrades.length === 0 ? (
                <tr><td colSpan={isAdmin ? 6 : 5}>{t("cockpit.upgrades_empty")}</td></tr>
              ) : upgrades.map((p) => (
                <tr key={p.id}>
                  <td data-label={t("cockpit.upgrades_col_id")}>
                    <span className="syn-mono syn-ref syn-project-id">{p.id}</span>
                    <div className="syn-subtitle">{p.mode}</div>
                  </td>
                  <td data-label={t("cockpit.upgrades_col_target")} className="syn-mono syn-ref syn-project-id">{`${p.project_id} / ${p.node_id}`}</td>
                  <td data-label={t("cockpit.upgrades_col_reboot")} className="syn-nowrap">{`${p.reboot_policy} (${formatNumber(p.package_count)})`}</td>
                  <td data-label={t("cockpit.upgrades_col_digest")} className="syn-mono syn-nowrap">{truncateHash12(p.plan_sha256)}</td>
                  <td data-label={t("cockpit.upgrades_col_status")}><span className={badgeClassForUpgradeStatus(p.status)}>{p.status}</span></td>
                  {isAdmin ? (
                    <td data-label={t("cockpit.upgrades_col_actions")}>
                      <div className="syn-actions">
                        <button type="button" className="syn-btn syn-btn-sm" disabled={busy || p.status === "applied"} onClick={() => setConfirm({ kind: "apply", id: p.id, label: p.id })}>{t("cockpit.action_apply")}</button>
                        <button type="button" className="syn-btn syn-btn-sm" disabled={busy || p.status === "applied"} onClick={() => setConfirm({ kind: "delete_upgrade", id: p.id, label: p.id })}>{t("cockpit.action_delete")}</button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card syn-stack" aria-label={t("cockpit.gateways_title")}>
        <h2 className="syn-title">{t("cockpit.gateways_title")}</h2>
        <p className="syn-subtitle">{t("cockpit.gateways_subtitle")}</p>
        {gatewayToggleErr ? <div className="syn-alert syn-alert-err" role="alert">{gatewayToggleErr}</div> : null}
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("cockpit.gateways_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th>{t("cockpit.gateways_col_name")}</th>
                <th>{t("cockpit.gateways_col_key")}</th>
                <th>{t("cockpit.gateways_col_state")}</th>
                <th>{t("cockpit.gateways_col_check")}</th>
                {isAdmin ? <th>{t("cockpit.gateways_col_actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {gateways.length === 0 ? (
                <tr><td colSpan={isAdmin ? 5 : 4}>{t("cockpit.gateways_empty")}</td></tr>
              ) : gateways.map((g) => {
                const toggleKeys = gatewayToggleKeys(g.enabled);
                const gwTarget = gatewayAccessibleTarget(g);
                const isToggling = togglingGatewayId === g.id;
                return (
                  <tr key={g.id}>
                    <td data-label={t("cockpit.gateways_col_name")}>
                      <span className="syn-ref">{g.display_name}</span>
                      <div className="syn-subtitle syn-mono">{g.kind}</div>
                    </td>
                    <td data-label={t("cockpit.gateways_col_key")} className="syn-nowrap">{g.has_api_key ? t("cockpit.key_stored") : t("cockpit.key_none")}</td>
                    <td data-label={t("cockpit.gateways_col_state")}>
                      <span className={g.enabled ? "syn-badge syn-badge-ok syn-nowrap" : "syn-badge syn-badge-muted syn-nowrap"}>
                        {g.enabled ? t("cockpit.gw_enabled") : t("cockpit.gw_disabled")}
                      </span>
                      {g.allow_loopback_http ? <div className="syn-subtitle syn-mono">loopback HTTP</div> : null}
                    </td>
                    <td data-label={t("cockpit.gateways_col_check")} className="syn-nowrap">
                      {g.last_check
                        ? g.last_check.reachable && !g.last_check.error_class
                          ? t("cockpit.gw_ok")
                          : t("cockpit.gw_fail", { error: g.last_check.error_class || "unreachable" })
                        : t("cockpit.gw_unchecked")}
                    </td>
                    {isAdmin ? (
                      <td data-label={t("cockpit.gateways_col_actions")}>
                        <div className="syn-actions">
                          <button
                            type="button"
                            className="syn-btn syn-btn-sm"
                            disabled={busy || togglingGatewayId !== null}
                            aria-busy={isToggling || undefined}
                            aria-label={isToggling ? t("cockpit.gw_toggling_aria", { name: gwTarget }) : t(toggleKeys.ariaKey, { name: gwTarget })}
                            onClick={() => { void handleToggleGateway(g); }}
                          >
                            {isToggling ? t("cockpit.gw_toggling") : t(toggleKeys.actionKey)}
                          </button>
                          <button type="button" className="syn-btn syn-btn-sm" disabled={busy || togglingGatewayId !== null || !g.enabled} onClick={() => { void runAction(async () => { const res = await probeCockpitGateway(g.id, csrfToken); return t("cockpit.notice_probe_done", { status: res.result.ok ? "ok" : res.result.error_class || "failed" }); }); }}>{t("cockpit.action_probe")}</button>
                          <button type="button" className="syn-btn syn-btn-sm" disabled={busy || togglingGatewayId !== null} onClick={() => setConfirm({ kind: "delete_gateway", id: g.id, label: g.display_name })}>{t("cockpit.action_delete")}</button>
                        </div>
                      </td>
                    ) : null}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card syn-stack" aria-label={t("cockpit.usage_title")}>
        <h2 className="syn-title">{t("cockpit.usage_title")}</h2>
        <p className="syn-subtitle">{t("cockpit.usage_subtitle")}</p>
        {expErr ? <div className="syn-alert syn-alert-err">{expErr}</div> : null}
        <div className="syn-grid">
          <label className="syn-field" htmlFor="cockpit-export-tenant">
            <span className="syn-label">{t("cockpit.usage_tenant_label")}</span>
            <input id="cockpit-export-tenant" name="cockpit_export_tenant" type="text" className="syn-input" value={expTenant} onChange={(e) => setExpTenant(e.target.value)} />
          </label>
          <label className="syn-field" htmlFor="cockpit-export-start">
            <span className="syn-label">{t("cockpit.usage_start_label")}</span>
            <input id="cockpit-export-start" name="cockpit_export_start" type="text" className="syn-input syn-mono" value={expStart} onChange={(e) => setExpStart(e.target.value)} />
          </label>
          <label className="syn-field" htmlFor="cockpit-export-end">
            <span className="syn-label">{t("cockpit.usage_end_label")}</span>
            <input id="cockpit-export-end" name="cockpit_export_end" type="text" className="syn-input syn-mono" value={expEnd} onChange={(e) => setExpEnd(e.target.value)} />
          </label>
          {isAdmin ? (
            <label className="syn-field" htmlFor="cockpit-export-format">
              <span className="syn-label">{t("cockpit.usage_format_label")}</span>
              <select id="cockpit-export-format" name="cockpit_export_format" className="syn-input" value={expFormat} onChange={(e) => setExpFormat(e.target.value === "csv" ? "csv" : "json")}>
                <option value="json">JSON</option>
                <option value="csv">CSV</option>
              </select>
            </label>
          ) : null}
        </div>
        <div className="syn-actions">
          <button type="button" className="syn-btn" disabled={busy} onClick={() => { void handleDownloadExport("json"); }}>{t("cockpit.usage_download_json")}</button>
          <button type="button" className="syn-btn" disabled={busy} onClick={() => { void handleDownloadExport("csv"); }}>{t("cockpit.usage_download_csv")}</button>
          {isAdmin ? (
            <button type="button" className="syn-btn syn-btn-primary" disabled={busy} onClick={() => { if (!validateExportInputs()) return; void runAction(async () => { const res = await createUsageExport({ tenant_id: expTenant.trim(), period_start: expStart.trim(), period_end: expEnd.trim(), format: expFormat }, csrfToken); return t("cockpit.notice_export_done", { hash: truncateHash12(res.content_hash) }); }); }}>{t("cockpit.usage_persist_btn")}</button>
          ) : null}
        </div>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("cockpit.usage_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th>{t("cockpit.usage_col_id")}</th>
                <th>{t("cockpit.usage_col_tenant")}</th>
                <th>{t("cockpit.usage_col_window")}</th>
                <th>{t("cockpit.usage_col_units")}</th>
                <th>{t("cockpit.usage_col_hash")}</th>
                <th>{t("cockpit.usage_col_actor")}</th>
              </tr>
            </thead>
            <tbody>
              {exports.length === 0 ? (
                <tr><td colSpan={6}>{t("cockpit.usage_empty")}</td></tr>
              ) : exports.map((ex) => (
                <tr key={ex.id}>
                  <td data-label={t("cockpit.usage_col_id")}>
                    <span className="syn-mono syn-ref syn-project-id">{ex.id}</span>
                    <div className="syn-subtitle syn-mono">{ex.format}</div>
                  </td>
                  <td data-label={t("cockpit.usage_col_tenant")} className="syn-mono syn-ref syn-project-id">{ex.tenant_id}</td>
                  <td data-label={t("cockpit.usage_col_window")} className="syn-mono syn-ref">
                    <div className="syn-nowrap">{formatDateTime(ex.period_start)}</div>
                    <div className="syn-nowrap">{formatDateTime(ex.period_end)}</div>
                  </td>
                  <td data-label={t("cockpit.usage_col_units")} className="syn-mono syn-nowrap">{`${formatNumber(ex.total_ai_units)} / ${formatMicroUsd(ex.total_cost_micro_usd)}`}</td>
                  <td data-label={t("cockpit.usage_col_hash")} className="syn-mono syn-nowrap">{truncateHash12(ex.content_hash)}</td>
                  <td data-label={t("cockpit.usage_col_actor")} className="syn-ref">
                    <div>{ex.actor}</div>
                    <div className="syn-subtitle syn-nowrap">{formatDateTime(ex.created_at)}</div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      {isAdmin ? (
        <CockpitForms
          busy={busy}
          confirm={confirm}
          onConfirmCancel={handleConfirmCancel}
          onConfirmExecute={handleConfirmExecute}
          onCreateService={(body) => runAction(async () => { await registerCockpitService(body, csrfToken); return t("cockpit.notice_saved"); })}
          onCreateUpgrade={(body) => runAction(async () => { await createCockpitUpgrade(body, csrfToken); return t("cockpit.notice_saved"); })}
          onCreateGateway={(body) => runAction(async () => { await createCockpitGateway(body, csrfToken); return t("cockpit.notice_saved"); })}
        />
      ) : null}
    </div>
  );
}
