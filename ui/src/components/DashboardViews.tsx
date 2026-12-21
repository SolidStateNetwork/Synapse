import React from "react";
import {
  type AuditEntry,
  type AuditIntegrityReport,
  type JobRecord,
  type JobStats,
  type ModuleStatusRecord,
  type NodeSummary,
  badgeClassForStatus,
} from "../api";
import { useI18n } from "../i18n";

export interface ModulesPanelProps {
  modules: ModuleStatusRecord[];
  isAdmin: boolean;
  busyModule: string | null;
  onAction: (name: string, action: "start" | "stop" | "restart") => Promise<void>;
}

export function ModulesPanel({
  modules,
  isAdmin,
  busyModule,
  onAction,
}: ModulesPanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();

  return (
    <div className="syn-card">
      <div className="syn-section-head">
        <div>
          <h2 id="modules-heading" className="syn-title">{t("modules.title")}</h2>
          <p className="syn-subtitle">{t("modules.subtitle")}</p>
        </div>
        <span className="syn-badge">
          {t("modules.registered_count", { count: formatNumber(modules.length) })}
        </span>
      </div>
      <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="modules-heading">
        <table className="syn-table syn-table-stack">
          <thead>
            <tr>
              <th scope="col">{t("modules.col_module")}</th>
              <th scope="col">{t("modules.col_status")}</th>
              <th scope="col">{t("modules.col_contract")}</th>
              <th scope="col">{t("modules.col_transport")}</th>
              <th scope="col">{t("modules.col_circuit")}</th>
              <th scope="col">{t("modules.col_restarts")}</th>
              <th scope="col">{t("modules.col_rights")}</th>
              {isAdmin ? <th scope="col">{t("modules.col_actions")}</th> : null}
            </tr>
          </thead>
          <tbody>
            {modules.length === 0 ? (
              <tr>
                <td colSpan={isAdmin ? 8 : 7}>{t("modules.empty")}</td>
              </tr>
            ) : (
              modules.map((m) => (
                <tr key={m.name}>
                  <td data-label={t("modules.col_module")}>
                    <strong>{m.name}</strong>
                    {m.version ? <div className="syn-subtitle syn-mono syn-ref">{m.version}</div> : null}
                    {m.last_error ? <div className="syn-subtitle">{m.last_error}</div> : null}
                  </td>
                  <td data-label={t("modules.col_status")}>
                    <span className={badgeClassForStatus(m.status)}>{m.status}</span>
                  </td>
                  <td className="syn-mono syn-ref" data-label={t("modules.col_contract")}>
                    {m.contract_version || "module.v1"}
                  </td>
                  <td className="syn-mono syn-ref" data-label={t("modules.col_transport")}>
                    {m.transport || "—"}
                  </td>
                  <td data-label={t("modules.col_circuit")}>
                    <span className={badgeClassForStatus(m.circuit_state)}>{m.circuit_state}</span>
                  </td>
                  <td className="syn-mono syn-ref" data-label={t("modules.col_restarts")}>
                    {formatNumber(m.restart_count)}
                  </td>
                  <td className="syn-mono syn-ref" data-label={t("modules.col_rights")}>
                    {(m.rights || []).join(", ") || t("modules.rights_none")}
                  </td>
                  {isAdmin ? (
                    <td data-label={t("modules.col_actions")}>
                      <div className="syn-actions">
                        <button
                          className="syn-btn syn-btn-sm"
                          type="button"
                          disabled={busyModule === m.name}
                          onClick={() => void onAction(m.name, "start")}
                        >
                          {t("modules.action_start")}
                        </button>
                        <button
                          className="syn-btn syn-btn-sm"
                          type="button"
                          disabled={busyModule === m.name}
                          onClick={() => void onAction(m.name, "restart")}
                        >
                          {t("modules.action_restart")}
                        </button>
                        <button
                          className="syn-btn syn-btn-sm"
                          type="button"
                          disabled={busyModule === m.name}
                          onClick={() => void onAction(m.name, "stop")}
                        >
                          {t("modules.action_stop")}
                        </button>
                      </div>
                    </td>
                  ) : null}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function NodesReadOnlyPanel({ nodes }: { nodes: NodeSummary[] }): React.ReactElement {
  const { t, formatNumber } = useI18n();

  return (
    <div className="syn-card">
      <div className="syn-section-head">
        <div>
          <h2 id="nodes-heading" className="syn-title">{t("nodes.title")}</h2>
          <p className="syn-subtitle">{t("nodes.subtitle")}</p>
        </div>
        <span className="syn-badge">
          {t("nodes.count_badge", { count: formatNumber(nodes.length) })}
        </span>
      </div>
      <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="nodes-heading">
        <table className="syn-table syn-table-stack">
          <thead>
            <tr>
              <th scope="col">{t("nodes.col_id")}</th>
              <th scope="col">{t("nodes.col_connectivity")}</th>
              <th scope="col">{t("nodes.col_tier")}</th>
              <th scope="col">{t("nodes.col_remote_addr")}</th>
            </tr>
          </thead>
          <tbody>
            {nodes.length === 0 ? (
              <tr>
                <td colSpan={4}>{t("nodes.empty")}</td>
              </tr>
            ) : (
              nodes.map((n) => (
                <tr key={n.node_id}>
                  <td className="syn-mono syn-ref" data-label={t("nodes.col_id")}>
                    {n.node_id}
                  </td>
                  <td data-label={t("nodes.col_connectivity")}>
                    <span
                      className={
                        n.online ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn"
                      }
                    >
                      {n.online ? t("nodes.status_online") : t("nodes.status_offline")}
                    </span>
                  </td>
                  <td className="syn-mono syn-ref" data-label={t("nodes.col_tier")}>
                    {n.tier}
                  </td>
                  <td className="syn-mono syn-ref" data-label={t("nodes.col_remote_addr")}>
                    {n.remote_addr || "—"}
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export interface AuditAndJobsPanelProps {
  integrity: AuditIntegrityReport | null;
  entries: AuditEntry[];
  jobs: JobRecord[];
  jobStats: JobStats | null;
}

export function AuditAndJobsAdminPanel({
  integrity,
  entries,
  jobs,
  jobStats,
}: AuditAndJobsPanelProps): React.ReactElement {
  const { t, formatNumber, formatDateTime } = useI18n();

  return (
    <div className="syn-stack">
      <div className="syn-card">
        <div className="syn-section-head">
          <div>
            <h2 id="audit-heading" className="syn-title">{t("audit.title")}</h2>
            <p className="syn-subtitle">{t("audit.subtitle")}</p>
          </div>
          {integrity ? (
            <span
              className={integrity.valid ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-err"}
            >
              {integrity.valid
                ? t("audit.chain_valid", { count: formatNumber(integrity.total_entries) })
                : t("audit.chain_broken")}
            </span>
          ) : null}
        </div>
        {integrity ? (
          <div className="syn-alert syn-mono">
            {t("audit.tip_hash", { hash: integrity.last_hash })}
          </div>
        ) : null}
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="audit-heading">
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("audit.col_seq")}</th>
                <th scope="col">{t("audit.col_timestamp")}</th>
                <th scope="col">{t("audit.col_actor")}</th>
                <th scope="col">{t("audit.col_action")}</th>
                <th scope="col">{t("audit.col_status")}</th>
                <th scope="col">{t("audit.col_summary")}</th>
              </tr>
            </thead>
            <tbody>
              {entries.length === 0 ? (
                <tr>
                  <td colSpan={6}>{t("audit.empty")}</td>
                </tr>
              ) : (
                entries.map((e) => (
                  <tr key={e.seq}>
                    <td className="syn-mono syn-nowrap" data-label={t("audit.col_seq")}>
                      {formatNumber(e.seq)}
                    </td>
                    <td className="syn-mono syn-nowrap" data-label={t("audit.col_timestamp")}>
                      {formatDateTime(e.timestamp)}
                    </td>
                    <td className="syn-mono syn-ref syn-project-id" data-label={t("audit.col_actor")}>
                      {e.actor}
                    </td>
                    <td className="syn-mono syn-ref syn-project-id" data-label={t("audit.col_action")}>
                      {e.action}
                    </td>
                    <td data-label={t("audit.col_status")}>
                      <span className={badgeClassForStatus(e.status)}>{e.status}</span>
                    </td>
                    <td data-label={t("audit.col_summary")}>{e.summary}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      <div className="syn-card">
        <div className="syn-section-head">
          <div>
            <h2 id="jobs-heading" className="syn-title">{t("jobs.title")}</h2>
            <p className="syn-subtitle">{t("jobs.subtitle")}</p>
          </div>
          {jobStats ? (
            <span className="syn-badge">
              {t("jobs.stats_summary", {
                queued: formatNumber(jobStats.queued),
                leased: formatNumber(jobStats.leased),
                succeeded: formatNumber(jobStats.succeeded),
                dead_letter: formatNumber(jobStats.dead_letter),
              })}
            </span>
          ) : null}
        </div>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="jobs-heading">
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("jobs.col_id")}</th>
                <th scope="col">{t("jobs.col_queue_kind")}</th>
                <th scope="col">{t("jobs.col_status")}</th>
                <th scope="col">{t("jobs.col_attempts")}</th>
              </tr>
            </thead>
            <tbody>
              {jobs.length === 0 ? (
                <tr>
                  <td colSpan={4}>{t("jobs.empty")}</td>
                </tr>
              ) : (
                jobs.map((j) => (
                  <tr key={j.id}>
                    <td className="syn-mono syn-ref" data-label={t("jobs.col_id")}>
                      {j.id}
                    </td>
                    <td className="syn-mono syn-ref" data-label={t("jobs.col_queue_kind")}>
                      {j.queue} / {j.kind}
                    </td>
                    <td data-label={t("jobs.col_status")}>
                      <span className={badgeClassForStatus(j.status)}>{j.status}</span>
                    </td>
                    <td className="syn-mono syn-nowrap" data-label={t("jobs.col_attempts")}>
                      {formatNumber(j.attempts)}/{formatNumber(j.max_attempts)}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
