import React, { useCallback, useEffect, useState } from "react";
import {
  type AuditEntry,
  type AuditIntegrityReport,
  type AuthStatusResponse,
  type JobRecord,
  type JobStats,
  type ModuleStatusRecord,
  type NodeSummary,
  type PublicUser,
  requestApiV2,
} from "./api";
import { FirstStartSetupWizard, LoginView, TOTPManagementCard } from "./components/AuthViews";
import {
  AuditAndJobsAdminPanel,
  ModulesPanel,
  NodesReadOnlyPanel,
} from "./components/DashboardViews";

type TabID = "modules" | "nodes" | "audit" | "security";

export default function App(): React.ReactElement {
  const [loading, setLoading] = useState(true);
  const [setupRequired, setSetupRequired] = useState(false);
  const [user, setUser] = useState<PublicUser | null>(null);
  const [csrfToken, setCsrfToken] = useState("");
  const [activeTab, setActiveTab] = useState<TabID>("modules");

  const [modules, setModules] = useState<ModuleStatusRecord[]>([]);
  const [nodes, setNodes] = useState<NodeSummary[]>([]);
  const [auditIntegrity, setAuditIntegrity] = useState<AuditIntegrityReport | null>(null);
  const [auditEntries, setAuditEntries] = useState<AuditEntry[]>([]);
  const [jobs, setJobs] = useState<JobRecord[]>([]);
  const [jobStats, setJobStats] = useState<JobStats | null>(null);
  const [busyModule, setBusyModule] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const loadDashboardData = useCallback(async (currentUser: PublicUser) => {
    try {
      const [modRes, nodeRes] = await Promise.all([
        requestApiV2<{ ok: boolean; modules: ModuleStatusRecord[] }>("/modules"),
        requestApiV2<{ ok: boolean; nodes: NodeSummary[] }>("/nodes"),
      ]);
      setModules(modRes.modules || []);
      setNodes(nodeRes.nodes || []);

      if (currentUser.role === "admin") {
        const [audRes, jobRes] = await Promise.all([
          requestApiV2<{ ok: boolean; integrity: AuditIntegrityReport; entries: AuditEntry[] }>("/audit?limit=30"),
          requestApiV2<{ ok: boolean; jobs: JobRecord[]; stats: JobStats }>("/jobs?limit=30"),
        ]);
        setAuditIntegrity(audRes.integrity);
        setAuditEntries(audRes.entries || []);
        setJobs(jobRes.jobs || []);
        setJobStats(jobRes.stats);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  const refreshAuthState = useCallback(async () => {
    setError(null);
    try {
      const status = await requestApiV2<AuthStatusResponse>("/auth/status");
      setSetupRequired(status.setup_required);
      if (status.authenticated && status.user && status.csrf_token) {
        setUser(status.user);
        setCsrfToken(status.csrf_token);
        await loadDashboardData(status.user);
      } else {
        setUser(null);
        setCsrfToken("");
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, [loadDashboardData]);

  useEffect(() => {
    void refreshAuthState();
  }, [refreshAuthState]);

  async function handleAuthenticated(authedUser: PublicUser, csrf: string): Promise<void> {
    setSetupRequired(false);
    setUser(authedUser);
    setCsrfToken(csrf);
    setActiveTab("modules");
    await loadDashboardData(authedUser);
  }

  async function handleLogout(): Promise<void> {
    try {
      await requestApiV2<{ ok: boolean }>("/auth/logout", {
        method: "POST",
        csrfToken,
      });
    } catch {
      // Clear local session state regardless of transport error.
    }
    setUser(null);
    setCsrfToken("");
    await refreshAuthState();
  }

  async function handleModuleAction(
    name: string,
    action: "start" | "stop" | "restart"
  ): Promise<void> {
    if (!user) return;
    setBusyModule(name);
    setError(null);
    try {
      await requestApiV2<{ ok: boolean }>("/modules", {
        method: "POST",
        csrfToken,
        body: { name, action },
      });
      await loadDashboardData(user);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyModule(null);
    }
  }

  if (loading) {
    return (
      <div className="syn-auth-wrap">
        <div className="syn-card">Checking Synapse Core /api/v2 session...</div>
      </div>
    );
  }

  if (setupRequired) {
    return (
      <FirstStartSetupWizard
        onSuccess={(u, tok) => {
          void handleAuthenticated(u, tok);
        }}
      />
    );
  }

  if (!user) {
    return (
      <LoginView
        onSuccess={(u, tok) => {
          void handleAuthenticated(u, tok);
        }}
      />
    );
  }

  const isAdmin = user.role === "admin";

  return (
    <div className="syn-shell">
      <header className="syn-topbar">
        <div className="syn-brand">
          <span className="syn-dot" />
          <div>
            <h1 className="syn-title">Synapse Core Cockpit</h1>
            <p className="syn-subtitle">
              Signed in as <strong>{user.username}</strong> ({user.role}) · /api/v2 + __Host- session + CSRF
            </p>
          </div>
        </div>
        <div className="syn-actions">
          <button
            className="syn-btn"
            type="button"
            onClick={() => void loadDashboardData(user)}
          >
            Refresh
          </button>
          <button className="syn-btn" type="button" onClick={() => void handleLogout()}>
            Sign Out
          </button>
        </div>
      </header>

      <nav className="syn-tabs">
        <button
          type="button"
          className={activeTab === "modules" ? "syn-btn syn-btn-active" : "syn-btn"}
          onClick={() => setActiveTab("modules")}
        >
          Modules ({modules.length})
        </button>
        <button
          type="button"
          className={activeTab === "nodes" ? "syn-btn syn-btn-active" : "syn-btn"}
          onClick={() => setActiveTab("nodes")}
        >
          Nodes ({nodes.length})
        </button>
        {isAdmin && (
          <button
            type="button"
            className={activeTab === "audit" ? "syn-btn syn-btn-active" : "syn-btn"}
            onClick={() => setActiveTab("audit")}
          >
            Audit & Jobs
          </button>
        )}
        <button
          type="button"
          className={activeTab === "security" ? "syn-btn syn-btn-active" : "syn-btn"}
          onClick={() => setActiveTab("security")}
        >
          2FA / TOTP
        </button>
      </nav>

      {error && <div className="syn-alert syn-alert-err">{error}</div>}

      {activeTab === "modules" && (
        <ModulesPanel
          modules={modules}
          isAdmin={isAdmin}
          busyModule={busyModule}
          onAction={handleModuleAction}
        />
      )}
      {activeTab === "nodes" && <NodesReadOnlyPanel nodes={nodes} />}
      {activeTab === "audit" && isAdmin && (
        <AuditAndJobsAdminPanel
          integrity={auditIntegrity}
          entries={auditEntries}
          jobs={jobs}
          jobStats={jobStats}
        />
      )}
      {activeTab === "security" && (
        <TOTPManagementCard
          user={user}
          csrfToken={csrfToken}
          onRefreshAuth={refreshAuthState}
        />
      )}
    </div>
  );
}
