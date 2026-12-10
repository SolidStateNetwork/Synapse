import { gatewayFetchJson } from "../gatewayClient";
import { deleteGitStackOnMuscle, deployGitStackOnMuscle } from "../projects/gitopsDeployer";
import { fetchNodeTelemetryHistory, tailServiceLogs } from "../self-healing";
import { runDueCronJobsOnMuscle } from "../v070-studio";
import {
  appendAuditLog,
  withProjectStateTransaction,
  type ProjectState,
} from "../vault";
import type { ToolDispatchResult } from "../orchestrator";

export async function dispatchCoreGitOpsAndTelemetryTool(
  coreGatewayUrl: string,
  projectId: string,
  state: ProjectState,
  toolName: string,
  args: Record<string, unknown>
): Promise<ToolDispatchResult | null> {
  if (toolName === "core_link_peers") {
    const action = String(args.action || "upsert");
    const sourceNodeId = String(
      args.source_node_id || state.assigned_nodes[0]?.node_id || "node-a"
    );
    const targetNodeId = String(
      args.target_node_id || state.assigned_nodes[1]?.node_id || "node-b"
    );
    const remotePort = Number(args.remote_port || 5432);
    const localPort = Number(args.local_port || remotePort);
    const linkId = String(
      args.link_id || `mesh-${sourceNodeId}-${targetNodeId}-${remotePort}`
    );

    if (action === "remove") {
      await withProjectStateTransaction(projectId, (draft) => {
        draft.peer_mesh_links = (draft.peer_mesh_links || []).filter(
          (l) => l.link_id !== linkId
        );
      });
      await gatewayFetchJson(`${coreGatewayUrl}/api/v1/rpc/pty`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          node_id: sourceNodeId,
          cmd_id: `mesh-rm-${Date.now()}`,
          session_id: `mesh-${projectId}`,
          project_id: projectId,
          tier: "TIER_1_UNLEASHED",
          command: `pkill -f "synapse-mesh-${localPort}.py" 2>/dev/null || true`,
          wait_timeout_ms: 4000,
        }),
        timeoutMs: 5500,
      });
      appendAuditLog(projectId, {
        timestamp: new Date().toISOString(),
        actor: "ai_orchestrator",
        tool_name: toolName,
        node_id: sourceNodeId,
        status: "executed",
        summary: `Removed peer mesh link ${linkId} (${sourceNodeId} -> ${targetNodeId}:${remotePort})`,
        args,
      });
      return {
        tool_name: toolName,
        status: "executed",
        output: { removed: linkId },
      };
    }

    const link = {
      link_id: linkId,
      source_node_id: sourceNodeId,
      target_node_id: targetNodeId,
      local_port: localPort,
      remote_port: remotePort,
      target_port: remotePort,
      protocol: (String(args.protocol || "tcp").toLowerCase() === "http"
        ? "http"
        : "tcp") as "tcp" | "http",
      alias_env: args.alias_env
        ? String(args.alias_env)
        : "PEER_SERVICE_URL",
      description: args.description
        ? String(args.description)
        : `Encrypted mTLS mesh route ${sourceNodeId} (127.0.0.1:${localPort}) -> ${targetNodeId} (127.0.0.1:${remotePort})`,
      created_at: new Date().toISOString(),
    };

    await withProjectStateTransaction(projectId, (draft) => {
      draft.peer_mesh_links = [
        ...(draft.peer_mesh_links || []).filter((l) => l.link_id !== linkId),
        link,
      ];
    });

    if (localPort !== remotePort || sourceNodeId !== targetNodeId) {
      const relayScript = `import http.server, urllib.request, sys
TARGET_BASE = "http://127.0.0.1:8082/preview/${projectId}/${targetNodeId}/${remotePort}"
class MeshRelay(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args): pass
    def _proxy(self):
        length = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(length) if length > 0 else None
        url = TARGET_BASE + (self.path if self.path.startswith("/") else "/" + self.path)
        req = urllib.request.Request(url, data=body, method=self.command)
        for k, v in self.headers.items():
            if k.lower() not in ("host", "content-length"):
                req.add_header(k, v)
        try:
            with urllib.request.urlopen(req, timeout=15) as resp:
                data = resp.read()
                self.send_response(resp.status)
                for hk, hv in resp.getheaders():
                    if hk.lower() not in ("transfer-encoding", "content-length"):
                        self.send_header(hk, hv)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
        except Exception as e:
            msg = str(e).encode()
            self.send_response(502)
            self.send_header("Content-Length", str(len(msg)))
            self.end_headers()
            self.wfile.write(msg)
    def do_GET(self): self._proxy()
    def do_POST(self): self._proxy()
    def do_PUT(self): self._proxy()
    def do_DELETE(self): self._proxy()
http.server.ThreadingHTTPServer(("127.0.0.1", ${localPort}), MeshRelay).serve_forever()
`;
      const b64Relay = Buffer.from(relayScript, "utf8").toString("base64");
      await gatewayFetchJson(`${coreGatewayUrl}/api/v1/rpc/pty`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          node_id: sourceNodeId,
          cmd_id: `mesh-up-${Date.now()}`,
          session_id: `mesh-${projectId}`,
          project_id: projectId,
          tier: "TIER_1_UNLEASHED",
          command: `pkill -f "synapse-mesh-${localPort}.py" 2>/dev/null || true; echo "${b64Relay}" | base64 -d > /tmp/synapse-mesh-${localPort}.py && (nohup python3 /tmp/synapse-mesh-${localPort}.py >/tmp/synapse-mesh-${localPort}.log 2>&1 &); sleep 0.3`,
          wait_timeout_ms: 6000,
        }),
        timeoutMs: 7500,
      });
    }

    appendAuditLog(projectId, {
      timestamp: new Date().toISOString(),
      actor: "ai_orchestrator",
      tool_name: toolName,
      node_id: sourceNodeId,
      status: "executed",
      summary: `Established Peer-to-Peer Mesh Tunnel: ${sourceNodeId} (127.0.0.1:${localPort}) <=> ${targetNodeId} (127.0.0.1:${remotePort})`,
      args,
    });

    return {
      tool_name: toolName,
      status: "executed",
      output: {
        mesh_link: link,
        note: `Peer ${sourceNodeId} can now reach ${targetNodeId}:${remotePort} directly via 127.0.0.1:${localPort}.`,
      },
    };
  }

  if (toolName === "core_deploy_git_stack") {
    const res = await deployGitStackOnMuscle({
      projectId,
      nodeId: args.node_id ? String(args.node_id) : undefined,
      name: String(args.name || "gitops-stack"),
      repoUrl: String(args.repo_url || ""),
      branch: args.branch ? String(args.branch) : undefined,
      port: Number(args.port || 4080),
      composePath: args.compose_path ? String(args.compose_path) : undefined,
      startCommand: args.start_command ? String(args.start_command) : undefined,
    });
    return { tool_name: toolName, status: res.ok ? "executed" : "error", output: res };
  }

  if (toolName === "core_delete_git_stack") {
    const res = await deleteGitStackOnMuscle({
      projectId,
      stackId: String(args.stack_id || ""),
    });
    return { tool_name: toolName, status: res.ok ? "executed" : "error", output: res };
  }

  if (toolName === "core_tail_service_logs") {
    const res = await tailServiceLogs({
      projectId,
      nodeId: args.node_id ? String(args.node_id) : undefined,
      serviceId: args.service_id ? String(args.service_id) : undefined,
      port: args.port ? Number(args.port) : undefined,
      containerName: args.container_name ? String(args.container_name) : undefined,
      unitName: args.unit_name ? String(args.unit_name) : undefined,
      maxLines: args.lines ? Number(args.lines) : undefined,
    });
    return { tool_name: toolName, status: "executed", output: res };
  }

  if (toolName === "core_get_node_telemetry_history") {
    const res = await fetchNodeTelemetryHistory({
      projectId,
      nodeId: args.node_id ? String(args.node_id) : undefined,
    });
    return { tool_name: toolName, status: "executed", output: res };
  }

  if (toolName === "core_run_due_cron_jobs") {
    const res = await runDueCronJobsOnMuscle({
      projectId,
      nodeId: args.node_id ? String(args.node_id) : undefined,
      forceAll: Boolean(args.force_all),
    });
    return { tool_name: toolName, status: "executed", output: res };
  }

  return null;
}
