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
  return (
    <div className="syn-card">
      <div className="syn-section-head">
        <div>
          <h2 className="syn-title">Supervised Modules (module.v1)</h2>
          <p className="syn-subtitle">
            Isolated child processes supervised over local Unix domain sockets (with 127.0.0.1 HTTP fallback).
          </p>
        </div>
        <span className="syn-badge">{modules.length} registered</span>
      </div>
      <div className="syn-table-wrap">
        <table className="syn-table">
          <thead>
            <tr>
              <th>Module</th>
              <th>Status</th>
              <th>Contract</th>
              <th>Transport</th>
              <th>Circuit</th>
              <th>Restarts</th>
              <th>Rights</th>
              {isAdmin && <th>Actions</th>}
            </tr>
          </thead>
          <tbody>
            {modules.length === 0 ? (
              <tr>
                <td colSpan={isAdmin ? 8 : 7}>No supervised modules registered.</td>
              </tr>
            ) : (
              modules.map((m) => (
                <tr key={m.name}>
                  <td>
                    <strong>{m.name}</strong>
                    {m.version && <div className="syn-subtitle syn-mono">{m.version}</div>}
                    {m.last_error && <div className="syn-subtitle">{m.last_error}</div>}
                  </td>
                  <td>
                    <span className={badgeClassForStatus(m.status)}>{m.status}</span>
                  </td>
                  <td className="syn-mono">{m.contract_version || "module.v1"}</td>
                  <td className="syn-mono">{m.transport || "—"}</td>
                  <td>
                    <span className={badgeClassForStatus(m.circuit_state)}>{m.circuit_state}</span>
                  </td>
                  <td className="syn-mono">{m.restart_count}</td>
                  <td className="syn-mono">{(m.rights || []).join(", ") || "none"}</td>
                  {isAdmin && (
                    <td>
                      <div className="syn-actions">
                        <button
                          className="syn-btn syn-btn-sm"
                          type="button"
                          disabled={busyModule === m.name}
                          onClick={() => void onAction(m.name, "start")}
                        >
                          Start
                        </button>
                        <button
                          className="syn-btn syn-btn-sm"
                          type="button"
                          disabled={busyModule === m.name}
                          onClick={() => void onAction(m.name, "restart")}
                        >
                          Restart
                        </button>
                        <button
                          className="syn-btn syn-btn-sm"
                          type="button"
                          disabled={busyModule === m.name}
                          onClick={() => void onAction(m.name, "stop")}
                        >
                          Stop
                        </button>
                      </div>
                    </td>
                  )}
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
  return (
    <div className="syn-card">
      <div className="syn-section-head">
        <div>
          <h2 className="syn-title">Enrolled Muscle Nodes (Read-Only)</h2>
          <p className="syn-subtitle">Outbound mTLS 1.3 + Yamux node snapshot via /api/v2/nodes.</p>
        </div>
        <span className="syn-badge">{nodes.length} nodes</span>
      </div>
      <div className="syn-table-wrap">
        <table className="syn-table">
          <thead>
            <tr>
              <th>Node ID</th>
              <th>Connectivity</th>
              <th>Autonomy Tier</th>
              <th>Remote Address</th>
            </tr>
          </thead>
          <tbody>
            {nodes.length === 0 ? (
              <tr>
                <td colSpan={4}>No enrolled Muscle nodes detected in the current store snapshot.</td>
              </tr>
            ) : (
              nodes.map((n) => (
                <tr key={n.node_id}>
                  <td className="syn-mono">{n.node_id}</td>
                  <td>
                    <span className={n.online ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn"}>
                      {n.online ? "online" : "offline"}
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
  return (
    <div className="syn-grid">
      <div className="syn-card">
        <div className="syn-section-head">
          <div>
            <h2 className="syn-title">SHA-256 Hash-Chained Audit Trail</h2>
            <p className="syn-subtitle">Admin-only verification across SQLite audit_logs.</p>
          </div>
          {integrity && (
            <span className={integrity.valid ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-err"}>
              {integrity.valid ? `CHAIN VALID (${integrity.total_entries})` : "CHAIN BROKEN"}
            </span>
          )}
        </div>
        {integrity && (
          <div className="syn-alert syn-mono">
            Tip Hash: {integrity.last_hash}
          </div>
        )}
        <div className="syn-table-wrap">
          <table className="syn-table">
            <thead>
              <tr>
                <th>#</th>
                <th>Timestamp</th>
                <th>Actor</th>
                <th>Action</th>
                <th>Status</th>
                <th>Summary</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((e) => (
                <tr key={e.seq}>
                  <td className="syn-mono">{e.seq}</td>
                  <td className="syn-mono">{e.timestamp}</td>
                  <td className="syn-mono">{e.actor}</td>
                  <td className="syn-mono">{e.action}</td>
                  <td>
                    <span className={badgeClassForStatus(e.status)}>{e.status}</span>
                  </td>
                  <td>{e.summary}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      <div className="syn-card">
        <div className="syn-section-head">
          <div>
            <h2 className="syn-title">Durable Job Queue (Read-Only)</h2>
            <p className="syn-subtitle">SQLite leased background jobs (/api/v2/jobs).</p>
          </div>
          {jobStats && (
            <span className="syn-badge">
              queued {jobStats.queued} · leased {jobStats.leased} · ok {jobStats.succeeded} · dlq {jobStats.dead_letter}
            </span>
          )}
        </div>
        <div className="syn-table-wrap">
          <table className="syn-table">
            <thead>
              <tr>
                <th>ID</th>
                <th>Queue / Kind</th>
                <th>Status</th>
                <th>Attempts</th>
              </tr>
            </thead>
            <tbody>
              {jobs.length === 0 ? (
                <tr>
                  <td colSpan={4}>No background jobs queued.</td>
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
                      {j.attempts}/{j.max_attempts}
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
