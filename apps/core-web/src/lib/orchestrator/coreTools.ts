import {
  appendAuditLog,
  deleteSecret,
  generateRandomSecret,
  listSecretKeys,
  normalizeBrainDocName,
  setSecret,
  syncLexiconDocsToMuscleNode,
  withProjectStateTransaction,
  writeBrainDoc,
  type ProjectState,
  type RegisteredService,
  type ServiceEndpointAction,
} from "../vault";
import { buildDefaultServiceEndpoints, pushNodeHealthTargets } from "./servicePresets";
import { gatewayFetchJson } from "../gatewayClient";
import { dispatchBlueprintDomainAndOtaTool } from "./blueprintDomainAndOtaTools";
import { dispatchCoreGitOpsAndTelemetryTool } from "./coreGitOpsAndTelemetryTools";
import { dispatchDisasterRecoveryTool } from "./disasterRecoveryTools";
import { dispatchFirewallCartridgeAndClusterTool } from "./firewallCartridgeAndClusterTools";
import { dispatchPlaybookAndApprovalTool } from "./playbookAndApprovalTools";
import { dispatchProjectAndDiagnosticTool } from "./projectAndDiagnosticTools";
import { dispatchResilienceAndMeshTool } from "./resilienceAndMeshTools";
import { dispatchSecopsAndWatchdogTool } from "./secopsAndWatchdogTools";
import { dispatchStudioDevOpsTool } from "./studioDevOpsTools";
import { dispatchTopologyAndCanaryTool } from "./topologyAndCanaryTools";
import { dispatchWorkbenchAndAuthTool } from "./workbenchAndAuthTools";
import type { ToolDispatchResult } from "../orchestrator";

export async function dispatchCoreBrainTool(
  coreGatewayUrl: string,
  projectId: string,
  state: ProjectState,
  toolName: string,
  args: Record<string, unknown>
): Promise<ToolDispatchResult | null> {
  if (toolName === "core_update_brain_doc") {
    const rawMode = String(args.mode || args.action || "overwrite_full");
    if (rawMode === "sync_lexicon_to_node") {
      const syncOut = await syncLexiconDocsToMuscleNode(
        projectId,
        state,
        args.node_id ? String(args.node_id) : undefined
      );
      return { tool_name: toolName, status: "executed", output: syncOut };
    }
    const doc = normalizeBrainDocName(args.document);
    const mode = rawMode === "append" ? "append" : rawMode === "replace_section" ? "replace_section" : "overwrite_full";
    const sectionHeader = args.section_header ? String(args.section_header) : undefined;
    const content = String(args.content || "");
    const updated = writeBrainDoc(projectId, doc, content, mode, sectionHeader);
    appendAuditLog(projectId, {
      timestamp: new Date().toISOString(),
      actor: "ai_orchestrator",
      tool_name: toolName,
      status: "executed",
      summary: `Updated ${doc} (${mode}${
        sectionHeader ? ` [${sectionHeader}]` : ""
      }, ${content.length} chars)`,
      args,
    });
    return {
      tool_name: toolName,
      status: "executed",
      output: {
        document: doc,
        mode,
        section_header: sectionHeader,
        length: updated.length,
      },
    };
  }

  if (toolName === "core_register_service") {
    const action = String(args.action || "upsert");
    const serviceId = String(args.service_id || `svc-${Date.now()}`);
    const nodeId = String(
      args.node_id || state.assigned_nodes[0]?.node_id || ""
    );

    if (action === "remove") {
      let removedPort = Number(args.port || 0);
      const updatedState = await withProjectStateTransaction(
        projectId,
        (draft) => {
          const targetSvc = draft.registered_services.find(
            (s) =>
              s.service_id === serviceId ||
              (removedPort > 0 && s.port === removedPort && s.node_id === nodeId)
          );
          if (targetSvc && !removedPort) {
            removedPort = targetSvc.port;
          }
          const dismissed = new Set<string>(draft.dismissed_services || []);
          dismissed.add(serviceId);
          if (targetSvc?.service_id) {
            dismissed.add(targetSvc.service_id);
          }
          if (removedPort > 0) {
            dismissed.add(`port:${removedPort}`);
            dismissed.add(`auto-svc-${removedPort}`);
          }
          draft.dismissed_services = Array.from(dismissed);
          draft.registered_services = draft.registered_services.filter(
            (s) =>
              s.service_id !== serviceId &&
              !(removedPort > 0 && s.port === removedPort && s.node_id === nodeId)
          );
          return draft;
        }
      );
      await pushNodeHealthTargets(updatedState, nodeId);
      if (
        removedPort > 0 &&
        removedPort !== 4070 &&
        removedPort !== 4085 &&
        removedPort !== 4090 &&
        nodeId
      ) {
        void gatewayFetchJson(`${coreGatewayUrl}/api/v1/rpc/pty`, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            node_id: nodeId,
            cmd_id: `stop-svc-${Date.now()}`,
            project_id: projectId,
            session_id: `svc-cleanup-${projectId}`,
            command: `PID_STOP=$(ss -tlnp 2>/dev/null | awk '/:${removedPort} / {match($0, /pid=[0-9]+/); if (RSTART) print substr($0, RSTART+4, RLENGTH-4)}' | head -n1); if [ -n "$PID_STOP" ]; then kill -9 "$PID_STOP" 2>/dev/null || true; fi`,
            wait_timeout_ms: 3000,
          }),
          timeoutMs: 4500,
        });
      }
      appendAuditLog(projectId, {
        timestamp: new Date().toISOString(),
        actor: "ai_orchestrator",
        tool_name: toolName,
        node_id: nodeId,
        status: "executed",
        summary: `Removed service ${serviceId}${removedPort ? ` (:${removedPort})` : ""} from ${nodeId}`,
        args,
      });
      return {
        tool_name: toolName,
        status: "executed",
        output: { removed: serviceId, port: removedPort || undefined, node_id: nodeId },
      };
    }

    const hcRaw = (args.health_check || {}) as Record<string, unknown>;
    const port = Number(args.port || 3000);
    const pathStr = String(args.path || "/");
    const hcType = (
      String(hcRaw.type || args.protocol || "HTTP").toUpperCase() === "TCP"
        ? "TCP"
        : String(hcRaw.type || "").toUpperCase() === "EXEC"
        ? "EXEC"
        : "HTTP"
    ) as "HTTP" | "TCP" | "EXEC";
    const hcTarget = String(
      hcRaw.target ||
        (hcType === "HTTP"
          ? `http://127.0.0.1:${port}${pathStr}`
          : `127.0.0.1:${port}`)
    );

    const existingSvc = state.registered_services.find(
      (s) => s.service_id === serviceId
    );

    const rawName = String(args.name || existingSvc?.name || serviceId);
    const rawCat = String(
      args.category || existingSvc?.category || ""
    ).toLowerCase();
    let category: RegisteredService["category"] = "backend";
    if (
      rawCat === "webui" ||
      rawCat === "backend" ||
      rawCat === "database" ||
      rawCat === "worker"
    ) {
      category = rawCat;
    } else if (
      /db|sqlite|postgres|mysql|redis|mongo|sql/i.test(
        `${serviceId} ${rawName}`
      )
    ) {
      category = "database";
    } else if (
      /web|ui|frontend|dashboard|portal|app|next|vite/i.test(
        `${serviceId} ${rawName}`
      )
    ) {
      category = "webui";
    }

    const dbPath = args.db_path
      ? String(args.db_path)
      : existingSvc?.db_path ||
        (category === "database" ||
        /pulse|sqlite/i.test(`${serviceId} ${rawName}`)
          ? `/opt/axon/workspaces/${projectId}/pulse.db`
          : undefined);

    let endpoints: ServiceEndpointAction[] = [];
    if (Array.isArray(args.endpoints) && args.endpoints.length > 0) {
      endpoints = args.endpoints.map(
        (ep: Record<string, unknown>, idx: number) => ({
          id: String(ep.id || `ep-${idx + 1}`),
          label: String(ep.label || `${ep.method || "GET"} ${ep.path || "/"}`),
          method: (["GET", "POST", "PUT", "DELETE", "SQL"].includes(
            String(ep.method || "GET").toUpperCase()
          )
            ? String(ep.method || "GET").toUpperCase()
            : "GET") as ServiceEndpointAction["method"],
          path: String(ep.path || "/"),
          description: ep.description ? String(ep.description) : undefined,
          sample_payload:
            ep.sample_payload !== undefined
              ? String(ep.sample_payload)
              : undefined,
        })
      );
    } else if (existingSvc?.endpoints && existingSvc.endpoints.length > 0) {
      endpoints = existingSvc.endpoints;
    } else {
      endpoints = buildDefaultServiceEndpoints(
        projectId,
        serviceId,
        rawName,
        category,
        pathStr,
        dbPath
      );
    }

    const description = args.description
      ? String(args.description)
      : existingSvc?.description ||
        (category === "webui"
          ? `Interactive WebUI reachable from outside via Synapse Reverse Proxy (127.0.0.1:${port})`
          : category === "database"
          ? `Interactive Database & Storage Engine on ${nodeId} (127.0.0.1:${port})`
          : `Reachable Backend REST API via Synapse Reverse Proxy (127.0.0.1:${port})`);

    const svc: RegisteredService = {
      service_id: serviceId,
      name: rawName,
      node_id: nodeId,
      category,
      description,
      db_path: dbPath,
      endpoints,
      runtime: (args.runtime as RegisteredService["runtime"]) || "binary",
      unit_or_container: args.unit_or_container
        ? String(args.unit_or_container)
        : undefined,
      bind_address: String(args.bind_address || "127.0.0.1"),
      protocol: hcType.toLowerCase() as "http" | "tcp" | "exec",
      port,
      path: pathStr,
      enable_preview_tunnel:
        args.enable_preview_tunnel !== undefined
          ? Boolean(args.enable_preview_tunnel)
          : true,
      auto_heal:
        args.auto_heal !== undefined
          ? Boolean(args.auto_heal)
          : existingSvc?.auto_heal ?? true,
      consecutive_failures: 0,
      health_check: {
        type: hcType,
        target: hcTarget,
        interval_sec: Number(hcRaw.interval_sec || 15),
        status: "HEALTHY",
        last_checked: new Date().toISOString(),
      },
      healthy: true,
      registered_at: new Date().toISOString(),
    };

    const updatedState = await withProjectStateTransaction(
      projectId,
      (draft) => {
        if (Array.isArray(draft.dismissed_services)) {
          draft.dismissed_services = draft.dismissed_services.filter(
            (d) =>
              d !== svc.service_id &&
              d !== `port:${svc.port}` &&
              d !== `auto-svc-${svc.port}`
          );
        }
        draft.registered_services = [
          ...draft.registered_services.filter(
            (s) => s.service_id !== svc.service_id
          ),
          svc,
        ];
        return draft;
      }
    );
    await pushNodeHealthTargets(updatedState, svc.node_id);

    appendAuditLog(projectId, {
      timestamp: new Date().toISOString(),
      actor: "ai_orchestrator",
      tool_name: toolName,
      node_id: svc.node_id,
      status: "executed",
      summary: `Registered service ${svc.name} (${svc.bind_address}:${svc.port}, ${svc.health_check?.type}, auto_heal=${svc.auto_heal}) on ${svc.node_id}`,
      args,
    });

    return {
      tool_name: toolName,
      status: "executed",
      output: {
        registered: svc,
        live_preview_url: `/preview/${projectId}/${svc.node_id}/${svc.port}`,
      },
    };
  }

  if (toolName === "core_manage_secret" || toolName === "core_manage_secrets") {
    const action = String(args.action || "list");
    const key = String(args.key || args.key_name || "").trim().toUpperCase();
    const value = String(args.value || args.secret_value || "");
    const length = Number(args.length || 32);
    if (action !== "list" && action !== "list_keys" && !key) {
      return {
        tool_name: toolName,
        status: "error",
        output: { error: `Secret key is required for action '${action}'` },
      };
    }
    let keys: string[] = [];

    if (action === "generate_random" && key) {
      keys = generateRandomSecret(projectId, key, length);
    } else if (
      (action === "set_value" || action === "set" || action === "set_secret") &&
      key
    ) {
      keys = setSecret(projectId, key, value);
    } else if ((action === "delete" || action === "delete_secret") && key) {
      keys = deleteSecret(projectId, key);
    } else {
      keys = listSecretKeys(projectId);
    }

    appendAuditLog(projectId, {
      timestamp: new Date().toISOString(),
      actor: "ai_orchestrator",
      tool_name: toolName,
      status: "executed",
      summary: `Secret vault action '${action}' on key '${key || "*"}'`,
      args: {
        action,
        key,
        length: action === "generate_random" ? length : undefined,
      },
    });
    return {
      tool_name: toolName,
      status: "executed",
      output: {
        action,
        key,
        keys,
        secret_keys_available: keys,
        note:
          action === "generate_random"
            ? `Generated ${length}-char secret '${key}' in Secrets.enc (never exposed in plaintext).`
            : undefined,
      },
    };
  }

  return (
    (await dispatchCoreGitOpsAndTelemetryTool(coreGatewayUrl, projectId, state, toolName, args)) ??
    (await dispatchDisasterRecoveryTool(coreGatewayUrl, projectId, state, toolName, args)) ??
    (await dispatchSecopsAndWatchdogTool(coreGatewayUrl, projectId, state, toolName, args)) ??
    (await dispatchStudioDevOpsTool(projectId, state, toolName, args)) ??
    (await dispatchResilienceAndMeshTool(projectId, state, toolName, args)) ??
    (await dispatchBlueprintDomainAndOtaTool(projectId, state, toolName, args)) ??
    (await dispatchFirewallCartridgeAndClusterTool(coreGatewayUrl, projectId, state, toolName, args)) ??
    (await dispatchProjectAndDiagnosticTool(coreGatewayUrl, projectId, state, toolName, args)) ??
    (await dispatchPlaybookAndApprovalTool(projectId, state, toolName, args)) ??
    (await dispatchWorkbenchAndAuthTool(projectId, state, toolName, args)) ??
    (await dispatchTopologyAndCanaryTool(projectId, state, toolName, args))
  );
}
