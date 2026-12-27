import React, { useCallback, useEffect, useState } from "react";
import {
  type AuditEntry,
  type AuditIntegrityReport,
  type AuthStatusResponse,
  type HealthMonitor,
  type JobRecord,
  type JobStats,
  type ModuleStatusRecord,
  type NodeSummary,
  type ProjectRecord,
  type PublicUser,
  type StatusPage,
  type WidgetItem,
  requestApiV2,
} from "./api";
import type { AIProviderStatus } from "./aiApi";
import type { AlertRule } from "./alertsApi";
import type { BackupPolicyView } from "./backupsApi";
import { AppTabPanels } from "./components/AppTabPanels";
import { FirstStartSetupWizard, LoginView } from "./components/AuthViews";
import type { DeployPipelineRecord } from "./deployApi";
import type { EdgeRouteRecord } from "./edgeApi";
import { useI18n } from "./i18n";
import { LanguageSwitcher } from "./i18n/LanguageSwitcher";
import type { LogBookmark, LogSavedQuery } from "./logsApi";
import type { PanicStateRecord } from "./panicApi";
import { fetchShadowModuleSnapshot } from "./shadowSnapshot";
import type { StackDefinitionRecord } from "./stacksApi";

export type TabID =
  | "modules"
  | "projects"
  | "nodes"
  | "widgets"
  | "status"
  | "health"
  | "alerts"
  | "logs"
  | "ai"
  | "backups"
  | "panic"
  | "stacks"
  | "deploy"
  | "edge"
  | "secops"
  | "automation"
  | "archive"
  | "readiness"
  | "cockpit"
  | "enroll"
  | "audit"
  | "security";

export default function App(): React.ReactElement {
  const { t, localizeError } = useI18n();
  const [loading, setLoading] = useState(true);
  const [setupRequired, setSetupRequired] = useState(false);
  const [user, setUser] = useState<PublicUser | null>(null);
  const [csrfToken, setCsrfToken] = useState("");
  const [activeTab, setActiveTab] = useState<TabID>("modules");

  const [modules, setModules] = useState<ModuleStatusRecord[]>([]);
  const [projects, setProjects] = useState<ProjectRecord[]>([]);
  const [nodes, setNodes] = useState<NodeSummary[]>([]);
  const [auditIntegrity, setAuditIntegrity] = useState<AuditIntegrityReport | null>(null);
  const [auditEntries, setAuditEntries] = useState<AuditEntry[]>([]);
  const [jobs, setJobs] = useState<JobRecord[]>([]);
  const [jobStats, setJobStats] = useState<JobStats | null>(null);
  const [widgets, setWidgets] = useState<WidgetItem[]>([]);
  const [widgetsModuleAvailable, setWidgetsModuleAvailable] = useState(false);
  const [statusPages, setStatusPages] = useState<StatusPage[]>([]);
  const [statusModuleAvailable, setStatusModuleAvailable] = useState(false);
  const [healthMonitors, setHealthMonitors] = useState<HealthMonitor[]>([]);
  const [healthModuleAvailable, setHealthModuleAvailable] = useState(false);
  const [alertRules, setAlertRules] = useState<AlertRule[]>([]);
  const [alertsModuleAvailable, setAlertsModuleAvailable] = useState(false);
  const [logQueries, setLogQueries] = useState<LogSavedQuery[]>([]);
  const [logBookmarks, setLogBookmarks] = useState<LogBookmark[]>([]);
  const [logsModuleAvailable, setLogsModuleAvailable] = useState(false);
  const [aiProviders, setAiProviders] = useState<AIProviderStatus[]>([]);
  const [aiModuleAvailable, setAiModuleAvailable] = useState(false);
  const [backupPolicies, setBackupPolicies] = useState<BackupPolicyView[]>([]);
  const [backupsModuleAvailable, setBackupsModuleAvailable] = useState(false);
  const [panicStates, setPanicStates] = useState<PanicStateRecord[]>([]);
  const [panicModuleAvailable, setPanicModuleAvailable] = useState(false);
  const [panicChainValid, setPanicChainValid] = useState(true);
  const [panicActionCount, setPanicActionCount] = useState(0);
  const [stacks, setStacks] = useState<StackDefinitionRecord[]>([]);
  const [stacksModuleAvailable, setStacksModuleAvailable] = useState(false);
  const [stacksDockerAvailable, setStacksDockerAvailable] = useState(false);
  const [deployPipelines, setDeployPipelines] = useState<DeployPipelineRecord[]>([]);
  const [deployModuleAvailable, setDeployModuleAvailable] = useState(false);
  const [deployTargetsAvailable, setDeployTargetsAvailable] = useState(false);
  const [edgeRoutes, setEdgeRoutes] = useState<EdgeRouteRecord[]>([]);
  const [edgeModuleAvailable, setEdgeModuleAvailable] = useState(false);
  const [edgeApplierAvailable, setEdgeApplierAvailable] = useState(false);
  const [secOpenFindings, setSecOpenFindings] = useState(0);
  const [secModuleAvailable, setSecModuleAvailable] = useState(false);
  const [secApplierAvailable, setSecApplierAvailable] = useState(false);
  const [stage6ApplierAvailable, setStage6ApplierAvailable] = useState(false);
  const [, setStage6PlaybookCount] = useState(0);
  const [, setStage6BlueprintCount] = useState(0);
  const [, setStage6UpdatePlanCount] = useState(0);
  const [archiveModuleAvailable, setArchiveModuleAvailable] = useState(false);
  const [archivePolicyCount, setArchivePolicyCount] = useState(0);
  const [cuKeysConfigured, setCuKeysConfigured] = useState(false);
  const [cuPendingConfirm, setCuPendingConfirm] = useState(false);
  const [gatesVerdict, setGatesVerdict] = useState("");
  const [busyModule, setBusyModule] = useState<string | null>(null);
  const [rawError, setRawError] = useState<unknown>(null);

  const loadShadowModuleData = useCallback(async () => {
    const snap = await fetchShadowModuleSnapshot();
    if (snap.widgets !== undefined) setWidgets(snap.widgets);
    if (snap.widgetsModuleAvailable !== undefined) setWidgetsModuleAvailable(snap.widgetsModuleAvailable);
    if (snap.statusPages !== undefined) setStatusPages(snap.statusPages);
    if (snap.statusModuleAvailable !== undefined) setStatusModuleAvailable(snap.statusModuleAvailable);
    if (snap.healthMonitors !== undefined) setHealthMonitors(snap.healthMonitors);
    if (snap.healthModuleAvailable !== undefined) setHealthModuleAvailable(snap.healthModuleAvailable);
    if (snap.alertRules !== undefined) setAlertRules(snap.alertRules);
    if (snap.alertsModuleAvailable !== undefined) setAlertsModuleAvailable(snap.alertsModuleAvailable);
    if (snap.logQueries !== undefined) setLogQueries(snap.logQueries);
    if (snap.logBookmarks !== undefined) setLogBookmarks(snap.logBookmarks);
    if (snap.logsModuleAvailable !== undefined) setLogsModuleAvailable(snap.logsModuleAvailable);
    if (snap.aiProviders !== undefined) setAiProviders(snap.aiProviders);
    if (snap.aiModuleAvailable !== undefined) setAiModuleAvailable(snap.aiModuleAvailable);
    if (snap.backupPolicies !== undefined) setBackupPolicies(snap.backupPolicies);
    if (snap.backupsModuleAvailable !== undefined) setBackupsModuleAvailable(snap.backupsModuleAvailable);
    if (snap.panicStates !== undefined) setPanicStates(snap.panicStates);
    if (snap.panicModuleAvailable !== undefined) setPanicModuleAvailable(snap.panicModuleAvailable);
    if (snap.panicChainValid !== undefined) setPanicChainValid(snap.panicChainValid);
    if (snap.panicActionCount !== undefined) setPanicActionCount(snap.panicActionCount);
    if (snap.stacks !== undefined) setStacks(snap.stacks);
    if (snap.stacksModuleAvailable !== undefined) setStacksModuleAvailable(snap.stacksModuleAvailable);
    if (snap.stacksDockerAvailable !== undefined) setStacksDockerAvailable(snap.stacksDockerAvailable);
    if (snap.deployPipelines !== undefined) setDeployPipelines(snap.deployPipelines);
    if (snap.deployModuleAvailable !== undefined) setDeployModuleAvailable(snap.deployModuleAvailable);
    if (snap.deployTargetsAvailable !== undefined) setDeployTargetsAvailable(snap.deployTargetsAvailable);
    if (snap.edgeRoutes !== undefined) setEdgeRoutes(snap.edgeRoutes);
    if (snap.edgeModuleAvailable !== undefined) setEdgeModuleAvailable(snap.edgeModuleAvailable);
    if (snap.edgeApplierAvailable !== undefined) setEdgeApplierAvailable(snap.edgeApplierAvailable);
    if (snap.securityOpenFindings !== undefined) setSecOpenFindings(snap.securityOpenFindings);
    if (snap.securityModuleAvailable !== undefined) setSecModuleAvailable(snap.securityModuleAvailable);
    if (snap.securityApplierAvailable !== undefined) setSecApplierAvailable(snap.securityApplierAvailable);
    if (snap.stage6ApplierAvailable !== undefined) setStage6ApplierAvailable(snap.stage6ApplierAvailable);
    if (snap.stage6PlaybookCount !== undefined) setStage6PlaybookCount(snap.stage6PlaybookCount);
    if (snap.stage6BlueprintCount !== undefined) setStage6BlueprintCount(snap.stage6BlueprintCount);
    if (snap.stage6UpdatePlanCount !== undefined) setStage6UpdatePlanCount(snap.stage6UpdatePlanCount);
    if (snap.archiveModuleAvailable !== undefined) setArchiveModuleAvailable(snap.archiveModuleAvailable);
    if (snap.archivePolicyCount !== undefined) setArchivePolicyCount(snap.archivePolicyCount);
    if (snap.coreUpdateKeysConfigured !== undefined) setCuKeysConfigured(snap.coreUpdateKeysConfigured);
    if (snap.coreUpdatePendingConfirmation !== undefined) setCuPendingConfirm(snap.coreUpdatePendingConfirmation);
    if (snap.gatesOverallVerdict !== undefined) setGatesVerdict(snap.gatesOverallVerdict);
    if (snap.firstError !== null) setRawError(snap.firstError);
  }, []);

  const loadDashboardData = useCallback(async (currentUser: PublicUser) => {
    try {
      const [modRes, projRes, nodeRes] = await Promise.all([
        requestApiV2<{ ok: boolean; modules: ModuleStatusRecord[] }>("/modules"),
        requestApiV2<{ ok: boolean; projects: ProjectRecord[] }>("/projects"),
        requestApiV2<{ ok: boolean; nodes: NodeSummary[] }>("/nodes"),
      ]);
      setModules(modRes.modules || []);
      setProjects(projRes.projects || []);
      setNodes(nodeRes.nodes || []);
      await loadShadowModuleData();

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
      setRawError(err);
    }
  }, [loadShadowModuleData]);

  const refreshAuthState = useCallback(async () => {
    setRawError(null);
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
      setRawError(err);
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
      await requestApiV2<{ ok: boolean }>("/auth/logout", { method: "POST", csrfToken });
    } catch {
      // Clear local session state regardless of transport error.
    }
    setUser(null);
    setCsrfToken("");
    await refreshAuthState();
  }

  async function handleModuleAction(name: string, action: "start" | "stop" | "restart"): Promise<void> {
    if (!user) return;
    setBusyModule(name);
    setRawError(null);
    try {
      await requestApiV2<{ ok: boolean }>("/modules", { method: "POST", csrfToken, body: { name, action } });
      await loadDashboardData(user);
    } catch (err) {
      setRawError(err);
    } finally {
      setBusyModule(null);
    }
  }

  if (loading) {
    return (
      <div className="syn-auth-wrap">
        <div className="syn-card">{t("app.checking_session")}</div>
      </div>
    );
  }
  if (setupRequired) {
    return <FirstStartSetupWizard onSuccess={(u, tok) => { void handleAuthenticated(u, tok); }} />;
  }
  if (!user) {
    return <LoginView onSuccess={(u, tok) => { void handleAuthenticated(u, tok); }} />;
  }

  const isAdmin = user.role === "admin";
  const errorMessage = rawError !== null ? localizeError(rawError) : null;

  return (
    <div className="syn-shell">
      <header className="syn-topbar">
        <div className="syn-brand">
          <span className="syn-dot" />
          <div>
            <h1 className="syn-title">{t("app.title")}</h1>
            <p className="syn-subtitle">
              {t("app.signed_in_prefix")} <strong>{user.username}</strong>{" "}
              {t("app.signed_in_suffix", { role: user.role })}
            </p>
          </div>
        </div>
        <div className="syn-actions">
          <LanguageSwitcher />
          <button className="syn-btn" type="button" onClick={() => void loadDashboardData(user)}>
            {t("app.refresh")}
          </button>
          <button className="syn-btn" type="button" onClick={() => void handleLogout()}>
            {t("app.sign_out")}
          </button>
        </div>
      </header>

      <AppTabPanels
        activeTab={activeTab}
        onSelectTab={setActiveTab}
        user={user}
        isAdmin={isAdmin}
        csrfToken={csrfToken}
        busyModule={busyModule}
        errorMessage={errorMessage}
        modules={modules}
        projects={projects}
        nodes={nodes}
        auditIntegrity={auditIntegrity}
        auditEntries={auditEntries}
        jobs={jobs}
        jobStats={jobStats}
        widgets={widgets}
        widgetsModuleAvailable={widgetsModuleAvailable}
        statusPages={statusPages}
        statusModuleAvailable={statusModuleAvailable}
        healthMonitors={healthMonitors}
        healthModuleAvailable={healthModuleAvailable}
        alertRules={alertRules}
        alertsModuleAvailable={alertsModuleAvailable}
        logQueries={logQueries}
        logBookmarks={logBookmarks}
        logsModuleAvailable={logsModuleAvailable}
        aiProviders={aiProviders}
        aiModuleAvailable={aiModuleAvailable}
        backupPolicies={backupPolicies}
        backupsModuleAvailable={backupsModuleAvailable}
        panicStates={panicStates}
        panicModuleAvailable={panicModuleAvailable}
        panicChainValid={panicChainValid}
        panicActionCount={panicActionCount}
        stacks={stacks}
        stacksModuleAvailable={stacksModuleAvailable}
        stacksDockerAvailable={stacksDockerAvailable}
        deployPipelines={deployPipelines}
        deployModuleAvailable={deployModuleAvailable}
        deployTargetsAvailable={deployTargetsAvailable}
        edgeRoutes={edgeRoutes}
        edgeModuleAvailable={edgeModuleAvailable}
        edgeApplierAvailable={edgeApplierAvailable}
        secOpenFindings={secOpenFindings}
        secModuleAvailable={secModuleAvailable}
        secApplierAvailable={secApplierAvailable}
        stage6ApplierAvailable={stage6ApplierAvailable}
        archiveModuleAvailable={archiveModuleAvailable}
        archivePolicyCount={archivePolicyCount}
        coreUpdateKeysConfigured={cuKeysConfigured}
        coreUpdatePendingConfirmation={cuPendingConfirm}
        gatesOverallVerdict={gatesVerdict}
        onWidgetsChanged={setWidgets}
        onModuleAction={handleModuleAction}
        onRefreshDashboard={() => loadDashboardData(user)}
        onReloadShadow={loadShadowModuleData}
        onRefreshAuth={refreshAuthState}
        onError={setRawError}
      />
    </div>
  );
}
