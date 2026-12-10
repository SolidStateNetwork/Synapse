import { NextRequest, NextResponse } from "next/server";
import { OFFICIAL_STACK_BLUEPRINTS } from "@/lib/cartridges";
import {
  authenticateMcpCaller,
  checkMcpRateLimit,
  executeMcpTool,
  type McpScope,
} from "@/lib/mcp/mcpAuthAndExecution";
import { getRegisteredMcpToolDefinitions } from "@/lib/mcp/registeredTools";
import {
  resolveActiveProjectId,
  safeParseRequestJson,
} from "@/lib/runtimeResolver";
import {
  createMcpApiKey,
  ensureProjectVault,
  readAuditLogs,
  readBrainDoc,
  revokeMcpApiKey,
  verifyAuditChain,
} from "@/lib/vault";
import { SYNAPSE_SEMVER } from "@/lib/version";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  try {
    const projectId = resolveActiveProjectId(
      req.nextUrl.searchParams.get("project_id")
    );
    const state = ensureProjectVault(projectId);
    const authCheck = authenticateMcpCaller(req, projectId, "");
    if (!authCheck.ok) {
      return authCheck.response;
    }
    const tools = getRegisteredMcpToolDefinitions();

    return NextResponse.json({
      protocol: "Model Context Protocol (MCP) Streamable HTTP + REST Tool API",
      protocolVersion: "2024-11-05",
      serverInfo: {
        name: "synapse-core-mcp",
        version: SYNAPSE_SEMVER,
      },
      endpoint: "/api/mcp",
      project_id: projectId,
      audit_chain: verifyAuditChain(projectId),
      active_keys_count: (state.mcp_api_keys || []).length,
      keys: (state.mcp_api_keys || []).map((k) => ({
        key_id: k.key_id,
        name: k.name,
        token_prefix: k.token_prefix,
        scopes: k.scopes,
        rate_limit_per_min: k.rate_limit_per_min || 120,
        created_at: k.created_at,
        last_used_at: k.last_used_at,
      })),
      tools,
    });
  } catch (err) {
    const msg = err instanceof Error ? err.message : "MCP API error";
    return NextResponse.json({ ok: false, error: msg }, { status: 500 });
  }
}

export async function POST(req: NextRequest) {
  try {
    const rawBodyText = await req.clone().text().catch(() => "");
    const body = await safeParseRequestJson(req);
    const projectId = resolveActiveProjectId(
      String(
        body.project_id ||
          body.projectId ||
          req.nextUrl.searchParams.get("project_id") ||
          ""
      )
    );
    ensureProjectVault(projectId);

    const authCheck = authenticateMcpCaller(
      req,
      projectId,
      rawBodyText || JSON.stringify(body),
      body.id ?? null
    );
    if (!authCheck.ok) {
      return authCheck.response;
    }
    const activeScopes = authCheck.scopes;

    if (body.action === "verify_audit_chain") {
      return NextResponse.json(verifyAuditChain(projectId));
    }

    if (body.action === "create_key") {
      if (!activeScopes.includes("admin")) {
        return NextResponse.json(
          { ok: false, error: "Forbidden: admin scope or session required." },
          { status: 403 }
        );
      }
      const scopes = Array.isArray(body.scopes)
        ? (body.scopes as McpScope[])
        : (["read", "execute"] as McpScope[]);
      const created = createMcpApiKey(
        projectId,
        String(body.name || "External AI / MCP Client"),
        scopes,
        Number(body.rate_limit_per_min || 120)
      );
      return NextResponse.json({ ...created.key, ...created }, { status: 201 });
    }

    if (body.action === "revoke_key") {
      if (!activeScopes.includes("admin")) {
        return NextResponse.json(
          { ok: false, error: "Forbidden: admin scope or session required." },
          { status: 403 }
        );
      }
      const remaining = revokeMcpApiKey(projectId, String(body.key_id || ""));
      return NextResponse.json({ keys: remaining });
    }

    const rateLimit = checkMcpRateLimit(req, authCheck.keyLimitPerMin);
    if (!rateLimit.allowed) {
      return NextResponse.json(
        {
          jsonrpc: "2.0",
          id: null,
          error: {
            code: -32005,
            message: "Too Many Requests: MCP rate limit exceeded.",
          },
        },
        {
          status: 429,
          headers: {
            "Retry-After": String(rateLimit.retryAfterSec),
            "X-RateLimit-Limit": String(rateLimit.limit),
            "X-RateLimit-Remaining": "0",
          },
        }
      );
    }

    if (body.jsonrpc === "2.0" || typeof body.method === "string") {
      const rpcId = body.id ?? 1;
      const method = String(body.method || "");
      const params = (body.params || {}) as Record<string, unknown>;

      if (method === "initialize") {
        return NextResponse.json({
          jsonrpc: "2.0",
          id: rpcId,
          result: {
            protocolVersion: "2024-11-05",
            capabilities: {
              tools: { listChanged: true },
              resources: { listChanged: true },
              prompts: { listChanged: true },
            },
            serverInfo: {
              name: "synapse-core-mcp",
              version: SYNAPSE_SEMVER,
            },
          },
        });
      }

      if (method === "notifications/initialized" || method === "ping") {
        return NextResponse.json({ jsonrpc: "2.0", id: rpcId, result: {} });
      }

      if (method === "tools/list") {
        return NextResponse.json({
          jsonrpc: "2.0",
          id: rpcId,
          result: { tools: getRegisteredMcpToolDefinitions() },
        });
      }

      if (method === "tools/call") {
        const toolName = String(params.name || "");
        const toolArgs = (params.arguments || {}) as Record<string, unknown>;
        const execOut = await executeMcpTool(
          projectId,
          toolName,
          toolArgs,
          activeScopes
        );
        return NextResponse.json({
          jsonrpc: "2.0",
          id: rpcId,
          result: {
            isError: execOut.isError,
            content: [
              {
                type: "text",
                text: JSON.stringify(execOut.result, null, 2),
              },
            ],
          },
        });
      }

      if (method === "resources/list") {
        return NextResponse.json({
          jsonrpc: "2.0",
          id: rpcId,
          result: {
            resources: [
              { uri: `synapse://${projectId}/Architecture.md`, name: "Architecture.md (System Blueprint & Mermaid Topology)", mimeType: "text/markdown" },
              { uri: `synapse://${projectId}/Memory.md`, name: "Memory.md (Blackbox [BB-XXX] Engineering Journal)", mimeType: "text/markdown" },
              { uri: `synapse://${projectId}/Milestones.md`, name: "Milestones.md (Project Roadmap & Phases)", mimeType: "text/markdown" },
              { uri: `synapse://${projectId}/AGENTS.md`, name: "AGENTS.md (5-Step SolidState AI Governance)", mimeType: "text/markdown" },
              { uri: `synapse://${projectId}/State.json`, name: "State.json (Live Peers, Services & Telemetry)", mimeType: "application/json" },
              { uri: `synapse://${projectId}/Audit.jsonl`, name: "Audit.jsonl (Immutable Security & Tool Trail)", mimeType: "application/json" },
            ],
          },
        });
      }

      if (method === "resources/read") {
        const uri = String(params.uri || "");
        let textContent = "";
        let mimeType = "text/plain";
        if (uri.endsWith("Architecture.md")) {
          textContent = readBrainDoc(projectId, "Architecture.md");
          mimeType = "text/markdown";
        } else if (uri.endsWith("Memory.md")) {
          textContent = readBrainDoc(projectId, "Memory.md");
          mimeType = "text/markdown";
        } else if (uri.endsWith("Milestones.md")) {
          textContent = readBrainDoc(projectId, "Milestones.md");
          mimeType = "text/markdown";
        } else if (uri.endsWith("AGENTS.md")) {
          textContent = readBrainDoc(projectId, "AGENTS.md");
          mimeType = "text/markdown";
        } else if (uri.endsWith("Audit.jsonl")) {
          textContent = JSON.stringify(readAuditLogs(projectId, 50), null, 2);
          mimeType = "application/json";
        } else {
          textContent = JSON.stringify(ensureProjectVault(projectId), null, 2);
          mimeType = "application/json";
        }
        return NextResponse.json({
          jsonrpc: "2.0",
          id: rpcId,
          result: { contents: [{ uri, mimeType, text: textContent }] },
        });
      }

      if (method === "prompts/list") {
        return NextResponse.json({
          jsonrpc: "2.0",
          id: rpcId,
          result: {
            prompts: OFFICIAL_STACK_BLUEPRINTS.map((bp) => ({
              name: bp.id,
              description: `${bp.name} — ${bp.description}`,
            })),
          },
        });
      }

      return NextResponse.json({
        jsonrpc: "2.0",
        id: rpcId,
        error: { code: -32601, message: `Unsupported MCP method: ${method}` },
      });
    }

    if (typeof body.tool === "string") {
      const execOut = await executeMcpTool(
        projectId,
        body.tool,
        (body.arguments || {}) as Record<string, unknown>,
        activeScopes
      );
      return NextResponse.json(
        {
          ok: !execOut.isError,
          isError: execOut.isError,
          tool: body.tool,
          result: execOut.result,
        },
        { status: 200 }
      );
    }

    return NextResponse.json(
      {
        error:
          "Invalid request. Send a JSON-RPC 2.0 MCP payload ({ jsonrpc: '2.0', method: 'tools/list' | 'tools/call', ... }) or REST tool payload ({ tool: '<name>', arguments: {...} }).",
      },
      { status: 400 }
    );
  } catch (err) {
    const msg = err instanceof Error ? err.message : "MCP API error";
    return NextResponse.json(
      { ok: false, error: msg, jsonrpc: "2.0", id: null },
      { status: 500 }
    );
  }
}
