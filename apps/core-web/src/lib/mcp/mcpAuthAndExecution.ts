import crypto from "crypto";
import { NextRequest, NextResponse } from "next/server";
import {
  extractRequestSessionToken,
  verifySessionToken,
} from "@/lib/auth";
import { listCartridges } from "@/lib/cartridges";
import {
  buildNodeInstallCommand,
  buildNodeSwitchCommand,
} from "@/lib/enrollmentCommands";
import { gatewayFetchJson } from "@/lib/gatewayClient";
import {
  fetchGatewayNodes,
  interceptAndExecuteTool,
} from "@/lib/orchestrator";
import {
  appendAuditLog,
  ensureProjectVault,
  getRollbackSnapshot,
  isAdminOnlyMcpToolCall,
  isReadOnlyMcpToolCall,
  listSecretKeys,
  readBrainDoc,
  verifyAuditChain,
  verifyMcpApiKey,
  verifyMcpRequestSignature,
} from "@/lib/vault";

export type McpScope = "read" | "execute" | "admin";

const MCP_RATE_LIMIT_WINDOW_MS = 60_000;
const MCP_RATE_LIMIT_MAX = 120;
const MCP_RATE_LIMIT_MAX_BUCKETS = 512;
const mcpRateLimitBuckets = new Map<string, { count: number; resetAt: number }>();

export function extractApiKey(req: NextRequest): string {
  const authHeader = (req.headers.get("authorization") || "").trim();
  if (authHeader.toLowerCase().startsWith("bearer ")) {
    const bearer = authHeader.slice(7).trim();
    if (bearer && !bearer.startsWith("syn_sess_")) {
      return bearer;
    }
  }
  const customHeader =
    req.headers.get("x-synapse-api-key") || req.headers.get("x-api-key") || "";
  if (customHeader) {
    return customHeader.trim();
  }
  return (req.nextUrl.searchParams.get("api_key") || "").trim();
}

export function authenticateMcpCaller(
  req: NextRequest,
  projectId: string,
  rawBodyText: string,
  rpcId: unknown = null
):
  | { ok: true; scopes: McpScope[]; keyLimitPerMin?: number }
  | { ok: false; response: NextResponse } {
  const rawToken = extractApiKey(req);
  if (rawToken) {
    const verified = verifyMcpApiKey(projectId, rawToken);
    if (!verified) {
      return {
        ok: false,
        response: NextResponse.json(
          {
            jsonrpc: "2.0",
            id: rpcId,
            error: {
              code: -32001,
              message:
                "Unauthorized: Missing or invalid Synapse MCP API Key. Pass 'Authorization: Bearer syn_mcp_...' or 'X-Synapse-Api-Key'.",
            },
          },
          { status: 401 }
        ),
      };
    }
    if (req.method === "POST") {
      const sigCheck = verifyMcpRequestSignature(
        rawToken,
        rawBodyText,
        req.headers.get("x-synapse-signature"),
        req.headers.get("x-synapse-timestamp")
      );
      if (!sigCheck.valid) {
        return {
          ok: false,
          response: NextResponse.json(
            {
              jsonrpc: "2.0",
              id: rpcId,
              error: {
                code: -32002,
                message: `Unauthorized: ${sigCheck.reason || "Invalid HMAC signature"}`,
              },
            },
            { status: 401 }
          ),
        };
      }
    }
    return {
      ok: true,
      scopes: verified.scopes,
      keyLimitPerMin: verified.rate_limit_per_min,
    };
  }

  const sess = verifySessionToken(extractRequestSessionToken(req));
  if (sess.valid) {
    const scopes: McpScope[] =
      sess.role === "admin" ? ["read", "execute", "admin"] : ["read"];
    return { ok: true, scopes };
  }

  return {
    ok: false,
    response: NextResponse.json(
      {
        jsonrpc: "2.0",
        id: rpcId,
        error: {
          code: -32001,
          message:
            "Unauthorized: Valid WebUI session or Synapse MCP API Key ('Authorization: Bearer syn_mcp_...') required.",
        },
      },
      { status: 401 }
    ),
  };
}

export function checkMcpRateLimit(
  req: NextRequest,
  keyLimitPerMin?: number
): { allowed: boolean; limit: number; remaining: number; retryAfterSec: number } {
  const now = Date.now();
  const parsedMax = Math.floor(
    Number(req.headers.get("x-synapse-rate-limit-max") || keyLimitPerMin || 0)
  );
  const limit =
    parsedMax > 0 && parsedMax <= 1200 ? parsedMax : MCP_RATE_LIMIT_MAX;
  const forwardedIp =
    req.headers.get("x-forwarded-for")?.split(",")[0]?.trim() || "local";
  const keyPrefix =
    (extractApiKey(req) || extractRequestSessionToken(req)).slice(0, 20) ||
    "anon";
  const clientId = `${forwardedIp}:${keyPrefix}`;
  if (mcpRateLimitBuckets.size >= MCP_RATE_LIMIT_MAX_BUCKETS) {
    for (const [k, v] of mcpRateLimitBuckets) {
      if (now >= v.resetAt) mcpRateLimitBuckets.delete(k);
    }
    if (mcpRateLimitBuckets.size >= MCP_RATE_LIMIT_MAX_BUCKETS) {
      const oldestKey = mcpRateLimitBuckets.keys().next().value;
      if (oldestKey) mcpRateLimitBuckets.delete(oldestKey);
    }
  }
  const entry = mcpRateLimitBuckets.get(clientId);
  if (!entry || now >= entry.resetAt) {
    mcpRateLimitBuckets.set(clientId, {
      count: 1,
      resetAt: now + MCP_RATE_LIMIT_WINDOW_MS,
    });
    return {
      allowed: true,
      limit,
      remaining: Math.max(0, limit - 1),
      retryAfterSec: 60,
    };
  }
  entry.count += 1;
  const retryAfterSec = Math.max(1, Math.ceil((entry.resetAt - now) / 1000));
  return {
    allowed: entry.count <= limit,
    limit,
    remaining: Math.max(0, limit - entry.count),
    retryAfterSec,
  };
}

export async function executeMcpTool(
  projectId: string,
  toolName: string,
  args: Record<string, unknown>,
  scopes: McpScope[]
): Promise<{ isError: boolean; result: unknown }> {
  const canExecute = scopes.includes("execute") || scopes.includes("admin");
  const isAdmin = scopes.includes("admin");
  const isReadOnlyTool = isReadOnlyMcpToolCall(toolName, args);
  const isAdminTool = isAdminOnlyMcpToolCall(toolName, args);

  if (isAdminTool && !isAdmin) {
    return {
      isError: true,
      result: {
        error: `MCP API Key lacks 'admin' scope required for tool '${toolName}'.`,
      },
    };
  }
  if (!isReadOnlyTool && !canExecute) {
    return {
      isError: true,
      result: {
        error: `MCP API Key lacks 'execute' scope required for tool '${toolName}'.`,
      },
    };
  }

  if (toolName === "synapse_list_peers") {
    const state = ensureProjectVault(projectId);
    const liveNodes = await fetchGatewayNodes();
    return {
      isError: false,
      result: {
        project_id: projectId,
        gateway_nodes: liveNodes,
        live_gateway_nodes: liveNodes,
        assigned_nodes: state.assigned_nodes,
        telemetry: state.telemetry,
      },
    };
  }

  if (toolName === "synapse_get_project_state") {
    const state = ensureProjectVault(projectId);
    return {
      isError: false,
      result: {
        state,
        visibility: state.visibility || "private",
        architecture_md: readBrainDoc(projectId, "Architecture.md"),
        memory_md: readBrainDoc(projectId, "Memory.md"),
        milestones_md: readBrainDoc(projectId, "Milestones.md"),
        agents_md: readBrainDoc(projectId, "AGENTS.md"),
        secret_keys: listSecretKeys(projectId),
        audit_chain: verifyAuditChain(projectId),
        available_cartridges: listCartridges().map((c) => ({
          id: c.id,
          name: c.name,
          category: c.category,
        })),
      },
    };
  }

  if (toolName === "synapse_create_join_token") {
    const tier = String(args.tier || "TIER_2_WORKSPACE_JAIL");
    const ttl = Number(args.ttl_minutes || 30);
    const nodeId = typeof args.node_id === "string" ? args.node_id : undefined;
    let token = `syn_join_${crypto.randomBytes(12).toString("hex")}`;
    try {
      const gwRes = await gatewayFetchJson<{ token?: string }>(
        "/api/v1/tokens",
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            project_id: projectId,
            tier,
            ttl_minutes: ttl,
          }),
          timeoutMs: 3000,
        }
      );
      if (gwRes.ok) {
        const gwTok = await gwRes.json();
        if (gwTok.token) token = gwTok.token;
      }
    } catch {
      // fallback preview token when gateway is offline
    }
    appendAuditLog(projectId, {
      timestamp: new Date().toISOString(),
      actor: "ai_orchestrator",
      tool_name: `mcp:${toolName}`,
      status: "executed",
      summary: `External MCP AI invoked ${toolName} (${tier})`,
    });
    return {
      isError: false,
      result: {
        token,
        tier,
        install_command: buildNodeInstallCommand({ tier, nodeId }),
        switch_cli_command: buildNodeSwitchCommand({ tier, nodeId }),
      },
    };
  }

  if (toolName === "synapse_rollback_snapshot") {
    const snapId = String(args.snapshot_id || "");
    const snap = getRollbackSnapshot(projectId, snapId);
    if (!snap) {
      return {
        isError: true,
        result: { error: `Snapshot '${snapId}' not found` },
      };
    }
    const execRes = await interceptAndExecuteTool(
      projectId,
      "node_fs_operation",
      {
        node_id: snap.node_id,
        operation: snap.existed ? "write_file" : "delete",
        path: snap.path,
        content_or_patch: snap.previous_content,
        file_mode: snap.file_mode || "0644",
      },
      true
    );
    appendAuditLog(projectId, {
      timestamp: new Date().toISOString(),
      actor: "ai_orchestrator",
      tool_name: `mcp:${toolName}`,
      node_id: snap.node_id,
      status: execRes.status === "executed" ? "executed" : "error",
      summary: `External MCP AI invoked ${toolName} (${snapId}) -> ${execRes.status}`,
    });
    return {
      isError: execRes.status === "error",
      result: {
        ...execRes,
        success: execRes.status === "executed",
        snapshot: snap,
      },
    };
  }

  const toolRes = await interceptAndExecuteTool(projectId, toolName, args);
  appendAuditLog(projectId, {
    timestamp: new Date().toISOString(),
    actor: "ai_orchestrator",
    tool_name: `mcp:${toolName}`,
    node_id: typeof args.node_id === "string" ? args.node_id : undefined,
    status: toolRes.status === "executed" ? "executed" : "error",
    summary: `External MCP AI invoked ${toolName} -> ${toolRes.status}`,
  });

  return {
    isError:
      toolRes.status === "error" || toolRes.status === "blocked_planning_mode",
    result: toolRes,
  };
}
