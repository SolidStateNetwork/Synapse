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
          <h2 className="syn-title">{t("modules.title")}</h2>
          <p className="syn-subtitle">{t("modules.subtitle")}</p>
        </div>
        <span className="syn-badge">
          {t("modules.registered_count", { count: formatNumber(modules.length) })}
        </span>
      </div>
      <div className="syn-table-wrap">
        <table className="syn-table">
          <thead>
            <tr>
              <th>{t("modules.col_module")}</th>
              <th>{t("modules.col_status")}</th>
              <th>{t("modules.col_contract")}</th>
              <th>{t("modules.col_transport")}</th>
              <th>{t("modules.col_circuit")}</th>
              <th>{t("modules.col_restarts")}</th>
              <th>{t("modules.col_rights")}</th>
              {isAdmin ? <th>{t("modules.col_actions")}</th> : null}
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
                  <td>
                    <strong>{m.name}</strong>
                    {m.version ? <div className="syn-subtitle syn-mono">{m.version}</div> : null}
                    {m.last_error ? <div className="syn-subtitle">{m.last_error}</div> : null}
                  </td>
                  <td>
                    <span className={badgeClassForStatus(m.status)}>{m.status}</span>
                  </td>
                  <td className="syn-mono">{m.contract_version || "module.v1"}</td>
                  <td className="syn-mono">{m.transport || "—"}</td>
                  <td>
                    <span className={badgeClassForStatus(m.circuit_state)}>{m.circuit_state}</span>
                  </td>
                  <td className="syn-mono">{formatNumber(m.restart_count)}</td>
                  <td className="syn-mono">
                    {(m.rights || []).join(", ") || t("modules.rights_none")}
                  </td>
                  {isAdmin ? (
                    <td>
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
          <h2 className="syn-title">{t("nodes.title")}</h2>
          <p className="syn-subtitle">{t("nodes.subtitle")}</p>
        </div>
        <span className="syn-badge">
          {t("nodes.count_badge", { count: formatNumber(nodes.length) })}
        </span>
      </div>
      <div className="syn-table-wrap">
        <table className="syn-table">
          <thead>
            <tr>
              <th>{t("nodes.col_id")}</th>
              <th>{t("nodes.col_connectivity")}</th>
              <th>{t("nodes.col_tier")}</th>
              <th>{t("nodes.col_remote_addr")}</th>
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
                  <td className="syn-mono">{n.node_id}</td>
                  <td>
                    <span
                      className={
                        n.online ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn"
                      }
                    >
                      {n.online ? t("nodes.status_online") : t("nodes.status_offline")}
                    </span>
                  </td>
                  <td className="syn-mono">{n.tier}</td>
                  <td className="syn-mono">{n.remote_addr || "—"}</td>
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
    <div className="syn-grid">
      <div className="syn-card">
        <div className="syn-section-head">
          <div>
            <h2 className="syn-title">{t("audit.title")}</h2>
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
        <div className="syn-table-wrap">
          <table className="syn-table">
            <thead>
              <tr>
                <th>{t("audit.col_seq")}</th>
                <th>{t("audit.col_timestamp")}</th>
                <th>{t("audit.col_actor")}</th>
                <th>{t("audit.col_action")}</th>
                <th>{t("audit.col_status")}</th>
                <th>{t("audit.col_summary")}</th>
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
                    <td className="syn-mono">{formatNumber(e.seq)}</td>
                    <td className="syn-mono">{formatDateTime(e.timestamp)}</td>
                    <td className="syn-mono">{e.actor}</td>
                    <td className="syn-mono">{e.action}</td>
                    <td>
                      <span className={badgeClassForStatus(e.status)}>{e.status}</span>
                    </td>
                    <td>{e.summary}</td>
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
            <h2 className="syn-title">{t("jobs.title")}</h2>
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
        <div className="syn-table-wrap">
          <table className="syn-table">
            <thead>
              <tr>
                <th>{t("jobs.col_id")}</th>
                <th>{t("jobs.col_queue_kind")}</th>
                <th>{t("jobs.col_status")}</th>
                <th>{t("jobs.col_attempts")}</th>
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
                    <td className="syn-mono">{j.id}</td>
                    <td className="syn-mono">
                      {j.queue} / {j.kind}
                    </td>
                    <td>
                      <span className={badgeClassForStatus(j.status)}>{j.status}</span>
                    </td>
                    <td className="syn-mono">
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
