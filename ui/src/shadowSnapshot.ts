// Non-blocking loader aggregating all opt-in shadow modules (extracted from App.tsx to keep headroom < 600 lines).
import {
  type FetchLike,
  type HealthMonitor,
  type StatusPage,
  type WidgetItem,
  requestApiV2,
} from "./api.ts";
import { type AIProviderStatus, listAIProviders } from "./aiApi.ts";
import type { AlertRule, AlertRulesResponse } from "./alertsApi.ts";
import { type BackupPolicyView, listBackupPolicies } from "./backupsApi.ts";
import {
  type LogBookmark,
  type LogSavedQuery,
  listLogBookmarks,
  listLogSavedQueries,
} from "./logsApi.ts";
import { type PanicStateRecord, getPanicStatus } from "./panicApi.ts";
import { type StackDefinitionRecord, getStacksStatus, listStacks } from "./stacksApi.ts";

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

  return snap;
}
