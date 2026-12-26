// Non-blocking loader aggregating all opt-in shadow modules (extracted from App.tsx to keep headroom < 600 lines).
import {
  ApiV2Error,
  type FetchLike,
  type HealthMonitor,
  type StatusPage,
  type WidgetItem,
  isModuleNotRunningError,
  requestApiV2,
} from "./api.ts";
import { type AIProviderStatus, listAIProviders } from "./aiApi.ts";
import type { AlertRule, AlertRulesResponse } from "./alertsApi.ts";
import { getArchiveStatus } from "./archiveApi.ts";
import { type BackupPolicyView, listBackupPolicies } from "./backupsApi.ts";
import {
  type DeployPipelineRecord,
  getDeployStatus,
  listDeployPipelines,
} from "./deployApi.ts";
import {
  type EdgeRouteRecord,
  getEdgeStatus,
  listEdgeRoutes,
} from "./edgeApi.ts";
import {
  type LogBookmark,
  type LogSavedQuery,
  listLogBookmarks,
  listLogSavedQueries,
} from "./logsApi.ts";
import { type PanicStateRecord, getPanicStatus } from "./panicApi.ts";
import { getCoreUpdateStatus, getGatesStatus } from "./readinessApi.ts";
import { getSecurityStatus } from "./securityApi.ts";
import { type StackDefinitionRecord, getStacksStatus, listStacks } from "./stacksApi.ts";
import { getStage6Blueprints, getStage6UpdateStatus, listStage6Playbooks } from "./stage6Api.ts";

export interface ShadowModuleSnapshot {
  widgets?: WidgetItem[];
  widgetsModuleAvailable?: boolean;
  statusPages?: StatusPage[];
  statusModuleAvailable?: boolean;
  healthMonitors?: HealthMonitor[];
  healthModuleAvailable?: boolean;
  alertRules?: AlertRule[];
  alertsModuleAvailable?: boolean;
  logQueries?: LogSavedQuery[];
  logsModuleAvailable?: boolean;
  logBookmarks?: LogBookmark[];
  aiProviders?: AIProviderStatus[];
  aiModuleAvailable?: boolean;
  backupPolicies?: BackupPolicyView[];
  backupsModuleAvailable?: boolean;
  panicStates?: PanicStateRecord[];
  panicModuleAvailable?: boolean;
  panicChainValid?: boolean;
  panicActionCount?: number;
  stacks?: StackDefinitionRecord[];
  stacksModuleAvailable?: boolean;
  stacksDockerAvailable?: boolean;
  deployPipelines?: DeployPipelineRecord[];
  deployModuleAvailable?: boolean;
  deployTargetsAvailable?: boolean;
  edgeRoutes?: EdgeRouteRecord[];
  edgeModuleAvailable?: boolean;
  edgeApplierAvailable?: boolean;
  securityModuleAvailable?: boolean;
  securityApplierAvailable?: boolean;
  securityOpenFindings?: number;
  stage6ApplierAvailable?: boolean;
  stage6PlaybookCount?: number;
  stage6BlueprintCount?: number;
  stage6UpdatePlanCount?: number;
  archiveModuleAvailable?: boolean;
  archivePolicyCount?: number;
  coreUpdateKeysConfigured?: boolean;
  coreUpdatePendingConfirmation?: boolean;
  gatesOverallVerdict?: string;
  firstError: unknown;
}

export interface ShadowModuleSnapshotOptions {
  fetchImpl?: FetchLike;
}

export async function fetchShadowModuleSnapshot(
  opts: ShadowModuleSnapshotOptions = {}
): Promise<ShadowModuleSnapshot> {
  const { fetchImpl } = opts;
  const [
    widgetRes,
    statusRes,
    healthRes,
    alertsRes,
    logQueriesRes,
    logBookmarksRes,
    aiProvidersRes,
    backupsRes,
    panicRes,
    stacksStatusRes,
    stacksListRes,
    deployStatusRes,
    deployListRes,
    edgeStatusRes,
    edgeRoutesRes,
    securityStatusRes,
    stage6BlueprintsRes,
    stage6PlaybooksRes,
    stage6UpdatesRes,
    archiveStatusRes,
    coreUpdateRes,
    gatesStatusRes,
  ] = await Promise.allSettled([
    requestApiV2<{ ok: boolean; items: WidgetItem[]; module_available: boolean }>("/widgets", {
      fetchImpl,
    }),
    requestApiV2<{ ok: boolean; pages: StatusPage[]; module_available: boolean }>(
      "/status/pages",
      { fetchImpl }
    ),
    requestApiV2<{ ok: boolean; monitors: HealthMonitor[]; module_available: boolean }>(
      "/health/monitors",
      { fetchImpl }
    ),
    requestApiV2<AlertRulesResponse>("/alerts/rules", { fetchImpl }),
    listLogSavedQueries({ fetchImpl }),
    listLogBookmarks({ fetchImpl }),
    listAIProviders({ fetchImpl }),
    listBackupPolicies({ fetchImpl }),
    getPanicStatus({ fetchImpl }),
    getStacksStatus({ fetchImpl }),
    listStacks({ fetchImpl }),
    getDeployStatus({ fetchImpl }),
    listDeployPipelines({ fetchImpl }),
    getEdgeStatus({ fetchImpl }),
    listEdgeRoutes({ fetchImpl }),
    getSecurityStatus({ fetchImpl }),
    getStage6Blueprints({ limit: 50 }, { fetchImpl }),
    listStage6Playbooks({ limit: 50 }, { fetchImpl }),
    getStage6UpdateStatus({ limit: 50 }, { fetchImpl }),
    getArchiveStatus({ fetchImpl }),
    getCoreUpdateStatus({ limit: 10, fetchImpl }),
    getGatesStatus({ limit: 10, fetchImpl }),
  ]);

  const snap: ShadowModuleSnapshot = { firstError: null };
  const recordErr = (reason: unknown): void => {
    if (snap.firstError === null) snap.firstError = reason;
  };

  if (widgetRes.status === "fulfilled") {
    snap.widgets = widgetRes.value.items || [];
    snap.widgetsModuleAvailable = Boolean(widgetRes.value.module_available);
  } else recordErr(widgetRes.reason);

  if (statusRes.status === "fulfilled") {
    snap.statusPages = statusRes.value.pages || [];
    snap.statusModuleAvailable = Boolean(statusRes.value.module_available);
  } else recordErr(statusRes.reason);

  if (healthRes.status === "fulfilled") {
    snap.healthMonitors = healthRes.value.monitors || [];
    snap.healthModuleAvailable = Boolean(healthRes.value.module_available);
  } else recordErr(healthRes.reason);

  if (alertsRes.status === "fulfilled") {
    snap.alertRules = alertsRes.value.rules || [];
    snap.alertsModuleAvailable = Boolean(alertsRes.value.module_available);
  } else recordErr(alertsRes.reason);

  if (logQueriesRes.status === "fulfilled") {
    snap.logQueries = logQueriesRes.value.queries || [];
    snap.logsModuleAvailable = Boolean(logQueriesRes.value.module_available);
  } else recordErr(logQueriesRes.reason);

  if (logBookmarksRes.status === "fulfilled") {
    snap.logBookmarks = logBookmarksRes.value.bookmarks || [];
    if (logQueriesRes.status !== "fulfilled") {
      snap.logsModuleAvailable = Boolean(logBookmarksRes.value.module_available);
    }
  } else recordErr(logBookmarksRes.reason);

  if (aiProvidersRes.status === "fulfilled") {
    snap.aiProviders = aiProvidersRes.value.providers || [];
    snap.aiModuleAvailable = Boolean(aiProvidersRes.value.module_available);
  } else recordErr(aiProvidersRes.reason);

  if (backupsRes.status === "fulfilled") {
    snap.backupPolicies = backupsRes.value.policies || [];
    snap.backupsModuleAvailable = Boolean(backupsRes.value.module_available);
  } else recordErr(backupsRes.reason);

  if (panicRes.status === "fulfilled") {
    snap.panicStates = panicRes.value.states || [];
    snap.panicModuleAvailable = Boolean(panicRes.value.module_available);
    snap.panicChainValid = Boolean(panicRes.value.action_chain_valid);
    snap.panicActionCount = panicRes.value.action_count ?? 0;
  } else recordErr(panicRes.reason);

  if (stacksStatusRes.status === "fulfilled") {
    snap.stacksModuleAvailable = Boolean(stacksStatusRes.value.module_available);
    snap.stacksDockerAvailable = Boolean(stacksStatusRes.value.docker_available);
  } else recordErr(stacksStatusRes.reason);

  if (stacksListRes.status === "fulfilled") {
    snap.stacks = stacksListRes.value.stacks || [];
    if (stacksStatusRes.status !== "fulfilled") {
      snap.stacksModuleAvailable = Boolean(stacksListRes.value.module_available);
    }
  } else recordErr(stacksListRes.reason);

  if (deployStatusRes.status === "fulfilled") {
    snap.deployModuleAvailable = Boolean(deployStatusRes.value.module_available);
    snap.deployTargetsAvailable = Boolean(deployStatusRes.value.targets_available);
  } else if (isModuleNotRunningError(deployStatusRes.reason)) {
    snap.deployModuleAvailable = false;
    snap.deployTargetsAvailable = false;
  } else recordErr(deployStatusRes.reason);

  if (deployListRes.status === "fulfilled") {
    snap.deployPipelines = deployListRes.value.pipelines || [];
    if (deployStatusRes.status !== "fulfilled") {
      snap.deployModuleAvailable = Boolean(deployListRes.value.module_available);
    }
  } else if (!isModuleNotRunningError(deployListRes.reason)) {
    recordErr(deployListRes.reason);
  }

  if (edgeStatusRes.status === "fulfilled") {
    snap.edgeModuleAvailable = Boolean(edgeStatusRes.value.module_available);
    snap.edgeApplierAvailable = Boolean(edgeStatusRes.value.applier_available);
  } else if (isModuleNotRunningError(edgeStatusRes.reason)) {
    snap.edgeModuleAvailable = false;
    snap.edgeApplierAvailable = false;
  } else recordErr(edgeStatusRes.reason);

  if (edgeRoutesRes.status === "fulfilled") {
    snap.edgeRoutes = edgeRoutesRes.value.routes || [];
    if (edgeStatusRes.status !== "fulfilled") {
      snap.edgeModuleAvailable = Boolean(edgeRoutesRes.value.module_available);
    }
  } else if (!isModuleNotRunningError(edgeRoutesRes.reason)) {
    recordErr(edgeRoutesRes.reason);
  }

  if (securityStatusRes.status === "fulfilled") {
    snap.securityModuleAvailable = Boolean(securityStatusRes.value.module_available);
    snap.securityApplierAvailable = Boolean(securityStatusRes.value.applier_available);
    snap.securityOpenFindings = securityStatusRes.value.open_finding_count ?? 0;
  } else if (isModuleNotRunningError(securityStatusRes.reason)) {
    snap.securityModuleAvailable = false;
    snap.securityApplierAvailable = false;
    snap.securityOpenFindings = 0;
  } else recordErr(securityStatusRes.reason);

  const isStage6Unavailable = (err: unknown): boolean =>
    isModuleNotRunningError(err) || (err instanceof ApiV2Error && err.status === 503);

  if (stage6BlueprintsRes.status === "fulfilled") {
    snap.stage6ApplierAvailable = Boolean(stage6BlueprintsRes.value.status?.applier_available);
    snap.stage6BlueprintCount = stage6BlueprintsRes.value.catalog?.length ?? 0;
  } else if (isStage6Unavailable(stage6BlueprintsRes.reason)) {
    snap.stage6ApplierAvailable = false;
    snap.stage6BlueprintCount = 0;
  } else recordErr(stage6BlueprintsRes.reason);

  if (stage6PlaybooksRes.status === "fulfilled") {
    snap.stage6PlaybookCount = stage6PlaybooksRes.value.playbooks?.length ?? 0;
  } else if (isStage6Unavailable(stage6PlaybooksRes.reason)) {
    snap.stage6PlaybookCount = 0;
  } else recordErr(stage6PlaybooksRes.reason);

  if (stage6UpdatesRes.status === "fulfilled") {
    snap.stage6UpdatePlanCount = stage6UpdatesRes.value.status?.plan_count ?? 0;
  } else if (isStage6Unavailable(stage6UpdatesRes.reason)) {
    snap.stage6UpdatePlanCount = 0;
  } else recordErr(stage6UpdatesRes.reason);

  if (archiveStatusRes.status === "fulfilled") {
    snap.archiveModuleAvailable = Boolean(archiveStatusRes.value.module_available);
    snap.archivePolicyCount = archiveStatusRes.value.policy_count ?? 0;
  } else if (isStage6Unavailable(archiveStatusRes.reason)) {
    snap.archiveModuleAvailable = false;
    snap.archivePolicyCount = 0;
  } else recordErr(archiveStatusRes.reason);

  if (coreUpdateRes.status === "fulfilled") {
    snap.coreUpdateKeysConfigured = Boolean(coreUpdateRes.value.keys_configured);
    snap.coreUpdatePendingConfirmation = Boolean(coreUpdateRes.value.state?.pending_confirmation);
  } else if (isStage6Unavailable(coreUpdateRes.reason)) {
    snap.coreUpdateKeysConfigured = false;
    snap.coreUpdatePendingConfirmation = false;
  } else recordErr(coreUpdateRes.reason);

  if (gatesStatusRes.status === "fulfilled") {
    snap.gatesOverallVerdict = gatesStatusRes.value.latest?.overall_verdict ?? "";
  } else if (!isStage6Unavailable(gatesStatusRes.reason)) {
    recordErr(gatesStatusRes.reason);
  }

  return snap;
}
