import React from "react";
import type { TabID } from "../App";
import type {
  AuditEntry,
  AuditIntegrityReport,
  HealthMonitor,
  JobRecord,
  JobStats,
  ModuleStatusRecord,
  NodeSummary,
  ProjectRecord,
  PublicUser,
  StatusPage,
  WidgetItem,
} from "../api";
import type { AIProviderStatus } from "../aiApi";
import type { AlertRule } from "../alertsApi";
import type { BackupPolicyView } from "../backupsApi";
import type { DeployPipelineRecord } from "../deployApi";
import type { EdgeRouteRecord } from "../edgeApi";
import { useI18n } from "../i18n";
import type { LogBookmark, LogSavedQuery } from "../logsApi";
import type { PanicStateRecord } from "../panicApi";
import type { StackDefinitionRecord } from "../stacksApi";
import { AIPanel } from "./AIViews";
import { AlertsPanel } from "./AlertsViews";
import { ArchivePanel } from "./ArchiveViews";
import { TOTPManagementCard } from "./AuthViews";
import { AutomationPanel } from "./AutomationViews";
import { BackupsPanel } from "./BackupsViews";
import { CockpitPanel } from "./CockpitViews";
import { AuditAndJobsAdminPanel, ModulesPanel, NodesReadOnlyPanel } from "./DashboardViews";
import { DeployPanel } from "./DeployViews";
import { EdgePanel } from "./EdgeViews";
import { HealthPanel } from "./HealthViews";
import { LogsPanel } from "./LogsViews";
import { PanicPanel } from "./PanicViews";
import { ConnectServerPanel, ProjectsPanel } from "./ProjectsAndTokensViews";
import { ReadinessPanel } from "./ReadinessViews";
import { SecurityPanel } from "./SecurityViews";
import { StacksPanel } from "./StacksViews";
import { StatusPanel } from "./StatusViews";
import { WidgetsPanel } from "./WidgetsViews";

export interface AppTabPanelsProps {
  activeTab: TabID;
  onSelectTab: (tab: TabID) => void;
  user: PublicUser;
  isAdmin: boolean;
  csrfToken: string;
  busyModule: string | null;
  errorMessage: string | null;
  modules: ModuleStatusRecord[];
  projects: ProjectRecord[];
  nodes: NodeSummary[];
  auditIntegrity: AuditIntegrityReport | null;
  auditEntries: AuditEntry[];
  jobs: JobRecord[];
  jobStats: JobStats | null;
  widgets: WidgetItem[];
  widgetsModuleAvailable: boolean;
  statusPages: StatusPage[];
  statusModuleAvailable: boolean;
  healthMonitors: HealthMonitor[];
  healthModuleAvailable: boolean;
  alertRules: AlertRule[];
  alertsModuleAvailable: boolean;
  logQueries: LogSavedQuery[];
  logBookmarks: LogBookmark[];
  logsModuleAvailable: boolean;
  aiProviders: AIProviderStatus[];
  aiModuleAvailable: boolean;
  backupPolicies: BackupPolicyView[];
  backupsModuleAvailable: boolean;
  panicStates: PanicStateRecord[];
  panicModuleAvailable: boolean;
  panicChainValid: boolean;
  panicActionCount: number;
  stacks: StackDefinitionRecord[];
  stacksModuleAvailable: boolean;
  stacksDockerAvailable: boolean;
  deployPipelines: DeployPipelineRecord[];
  deployModuleAvailable: boolean;
  deployTargetsAvailable: boolean;
  edgeRoutes: EdgeRouteRecord[];
  edgeModuleAvailable: boolean;
  edgeApplierAvailable: boolean;
  secOpenFindings: number;
  secModuleAvailable: boolean;
  secApplierAvailable: boolean;
  stage6ApplierAvailable: boolean;
  archiveModuleAvailable: boolean;
  archivePolicyCount: number;
  coreUpdateKeysConfigured: boolean;
  coreUpdatePendingConfirmation: boolean;
  gatesOverallVerdict: string;
  onWidgetsChanged: (items: WidgetItem[]) => void;
  onModuleAction: (name: string, action: "start" | "stop" | "restart") => Promise<void>;
  onRefreshDashboard: () => Promise<void>;
  onReloadShadow: () => Promise<void>;
  onRefreshAuth: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function AppTabPanels(p: AppTabPanelsProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const tabs: Array<[TabID, string]> = [
    ["modules", t("tabs.modules", { count: formatNumber(p.modules.length) })],
    ["projects", t("tabs.projects", { count: formatNumber(p.projects.length) })],
    ["nodes", t("tabs.nodes", { count: formatNumber(p.nodes.length) })],
    ["widgets", t("tabs.widgets", { count: formatNumber(p.widgets.length) })],
    ["status", t("tabs.status", { count: formatNumber(p.statusPages.length) })],
    ["health", t("tabs.health", { count: formatNumber(p.healthMonitors.length) })],
    ["alerts", t("tabs.alerts", { count: formatNumber(p.alertRules.length) })],
    ["logs", t("tabs.logs")],
    ["ai", t("tabs.ai", { count: formatNumber(p.aiProviders.length) })],
    ["backups", t("tabs.backups", { count: formatNumber(p.backupPolicies.length) })],
    ["panic", t("tabs.panic", { count: formatNumber(p.panicStates.length) })],
    ["stacks", t("tabs.stacks", { count: formatNumber(p.stacks.length) })],
    ["deploy", t("tabs.deploy", { count: formatNumber(p.deployPipelines.length) })],
    ["edge", t("tabs.edge", { count: formatNumber(p.edgeRoutes.length) })],
    ["secops", t("tabs.secops")],
    ["automation", t("tabs.automation")],
    ["archive", t("tabs.archive", { count: formatNumber(p.archivePolicyCount) })],
    ["readiness", t("tabs.readiness")],
    ["cockpit", t("tabs.cockpit")],
    ...(p.isAdmin ? ([["enroll", t("tabs.connect_server")], ["audit", t("tabs.audit_jobs")]] as Array<[TabID, string]>) : []),
    ["security", t("tabs.security_totp")],
  ];

  return (
    <>
      <nav className="syn-tabs" aria-label={t("app.nav_label")}>
        {tabs.map(([id, label]) => (
          <button
            key={id}
            type="button"
            className={p.activeTab === id ? "syn-btn syn-btn-active" : "syn-btn"}
            onClick={() => p.onSelectTab(id)}
          >
            {label}
          </button>
        ))}
      </nav>

      {p.errorMessage ? <div className="syn-alert syn-alert-err">{p.errorMessage}</div> : null}

      {p.activeTab === "modules" ? (
        <ModulesPanel modules={p.modules} isAdmin={p.isAdmin} busyModule={p.busyModule} onAction={p.onModuleAction} />
      ) : null}
      {p.activeTab === "projects" ? (
        <ProjectsPanel projects={p.projects} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onRefresh={p.onRefreshDashboard} onError={p.onError} />
      ) : null}
      {p.activeTab === "nodes" ? <NodesReadOnlyPanel nodes={p.nodes} /> : null}
      {p.activeTab === "widgets" ? (
        <WidgetsPanel items={p.widgets} moduleAvailable={p.widgetsModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onItemsChanged={p.onWidgetsChanged} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "status" ? (
        <StatusPanel pages={p.statusPages} moduleAvailable={p.statusModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "health" ? (
        <HealthPanel monitors={p.healthMonitors} moduleAvailable={p.healthModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "alerts" ? (
        <AlertsPanel rules={p.alertRules} moduleAvailable={p.alertsModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "logs" ? (
        <LogsPanel queries={p.logQueries} bookmarks={p.logBookmarks} moduleAvailable={p.logsModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "ai" ? (
        <AIPanel providers={p.aiProviders} projects={p.projects} moduleAvailable={p.aiModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "backups" ? (
        <BackupsPanel policies={p.backupPolicies} moduleAvailable={p.backupsModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "panic" ? (
        <PanicPanel states={p.panicStates} moduleAvailable={p.panicModuleAvailable} actionChainValid={p.panicChainValid} actionCount={p.panicActionCount} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "stacks" ? (
        <StacksPanel stacks={p.stacks} moduleAvailable={p.stacksModuleAvailable} dockerAvailable={p.stacksDockerAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "deploy" ? (
        <DeployPanel pipelines={p.deployPipelines} moduleAvailable={p.deployModuleAvailable} targetsAvailable={p.deployTargetsAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "edge" ? (
        <EdgePanel routes={p.edgeRoutes} moduleAvailable={p.edgeModuleAvailable} applierAvailable={p.edgeApplierAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "secops" ? (
        <SecurityPanel openFindingCount={p.secOpenFindings} moduleAvailable={p.secModuleAvailable} applierAvailable={p.secApplierAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "automation" ? (
        <AutomationPanel projects={p.projects} applierAvailable={p.stage6ApplierAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "archive" ? (
        <ArchivePanel policyCount={p.archivePolicyCount} moduleAvailable={p.archiveModuleAvailable} isAdmin={p.isAdmin} csrfToken={p.csrfToken} onReload={p.onReloadShadow} onError={p.onError} />
      ) : null}
      {p.activeTab === "readiness" ? (
        <ReadinessPanel
          isAdmin={p.isAdmin}
          csrfToken={p.csrfToken}
          initialKeysConfigured={p.coreUpdateKeysConfigured}
          initialPendingConfirmation={p.coreUpdatePendingConfirmation}
          initialVerdict={p.gatesOverallVerdict}
          onReload={p.onReloadShadow}
          onError={p.onError}
        />
      ) : null}
      {p.activeTab === "cockpit" ? (
        <CockpitPanel
          isAdmin={p.isAdmin}
          csrfToken={p.csrfToken}
          onReload={p.onReloadShadow}
          onError={p.onError}
        />
      ) : null}
      {p.activeTab === "enroll" && p.isAdmin ? (
        <ConnectServerPanel projects={p.projects} csrfToken={p.csrfToken} onError={p.onError} />
      ) : null}
      {p.activeTab === "audit" && p.isAdmin ? (
        <AuditAndJobsAdminPanel integrity={p.auditIntegrity} entries={p.auditEntries} jobs={p.jobs} jobStats={p.jobStats} />
      ) : null}
      {p.activeTab === "security" ? (
        <TOTPManagementCard user={p.user} csrfToken={p.csrfToken} onRefreshAuth={p.onRefreshAuth} />
      ) : null}
    </>
  );
}
