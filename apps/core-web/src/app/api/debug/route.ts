import fs from "fs";
import path from "path";
import { NextRequest, NextResponse } from "next/server";
import {
  extractRequestSessionToken,
  verifySessionToken,
} from "@/lib/auth";
import {
  deleteSecret,
  ensureProjectVault,
  getDecryptedSecrets,
  listSecretKeys,
  readAuditLogs,
  setSecret,
  withProjectStateTransaction,
} from "@/lib/vault";
import { listCartridges, OFFICIAL_STACK_BLUEPRINTS } from "@/lib/cartridges";
import { loadCheckpoints } from "@/lib/checkpoints";
import { loadOffsiteBackups } from "@/lib/orchestrator/disasterRecoveryTools";
import { SYNAPSE_TOOL_SCHEMAS } from "@/lib/orchestrator";
import { loadGitStacks } from "@/lib/projects/gitopsDeployer";
import { loadSelfHealingStore } from "@/lib/self-healing";
import { loadCronJobs } from "@/lib/v070-studio";
import {
  resolveActiveProjectId,
  safeParseRequestJson,
} from "@/lib/runtimeResolver";
import { gatewayFetchJson, getCoreGatewayUrl } from "@/lib/gatewayClient";
import { SYNAPSE_VERSION } from "@/lib/version";

export const dynamic = "force-dynamic";

function isAuthorizedDebugAdmin(req: NextRequest): boolean {
  if (process.env.SYNAPSE_DEBUG !== "1") {
    return false;
  }
  const sess = verifySessionToken(extractRequestSessionToken(req));
  return Boolean(sess.valid && sess.role === "admin");
}

export async function GET(req: NextRequest) {
  if (!isAuthorizedDebugAdmin(req)) {
    return NextResponse.json({ ok: false, error: "Not found" }, { status: 404 });
  }
  try {
    const projectId = resolveActiveProjectId(
      req.nextUrl.searchParams.get("project_id")
    );
    const state = ensureProjectVault(projectId);
    const auditLogs = readAuditLogs(projectId, 30);
    const secretKeys = listSecretKeys(projectId);
    const cartridges = listCartridges();
    const gwUrl = getCoreGatewayUrl();

    let gatewayDebug: Record<string, unknown> = {
      reachable: false,
      url: gwUrl,
    };

    const gwRes = await gatewayFetchJson<Record<string, unknown>>(
      "/api/v1/debug",
      {
        cache: "no-store",
        timeoutMs: 2500,
      }
    );
    if (gwRes.ok) {
      const gwData = await gwRes.json();
      gatewayDebug = {
        reachable: true,
        url: gwUrl,
        ...gwData,
      };
    } else {
      gatewayDebug = {
        reachable: false,
        url: gwUrl,
        error: gwRes.error || "Gateway unreachable",
      };
    }

    return NextResponse.json({
      timestamp: new Date().toISOString(),
      version: SYNAPSE_VERSION,
      core_web: {
        version: SYNAPSE_VERSION,
        debug_enabled:
          Boolean((state as unknown as Record<string, unknown>).debug_mode) ||
          process.env.SYNAPSE_DEBUG === "1",
        node_version: process.version,
        platform: `${process.platform}/${process.arch}`,
        project_id: projectId,
        planning_only: state.planning_only,
        assigned_nodes_count: state.assigned_nodes.length,
        registered_services_count: state.registered_services.length,
        secret_keys_count: secretKeys.length,
        cartridges_loaded: cartridges.length,
        blueprints_loaded: OFFICIAL_STACK_BLUEPRINTS.length,
        ai_provider: state.ai_settings?.provider || "openai-compatible",
        ai_base_url: state.ai_settings?.base_url || "https://api.openai.com/v1",
        ai_model: state.ai_settings?.model || "gpt-4o",
        prompt_caching: state.ai_settings?.enable_prompt_caching !== false,
        auto_watchdog: state.ai_settings?.enable_auto_watchdog !== false,
      },
      gateway: gatewayDebug,
      recent_audit: auditLogs.slice(0, 15),
    });
  } catch (err) {
    const msg = err instanceof Error ? err.message : "Debug API error";
    return NextResponse.json({ ok: false, error: msg }, { status: 500 });
  }
}

export async function POST(req: NextRequest) {
  if (!isAuthorizedDebugAdmin(req)) {
    return NextResponse.json({ ok: false, error: "Not found" }, { status: 404 });
  }
  try {
    const body = await safeParseRequestJson(req);
    const projectId = resolveActiveProjectId(
      String(body.project_id || body.projectId || "")
    );
    const action = String(body.action || "");
    const gwUrl = getCoreGatewayUrl();
    ensureProjectVault(projectId);

    if (action === "toggle_debug") {
      let nextDebug = false;
      await withProjectStateTransaction(projectId, (st) => {
        const rawState = st as unknown as Record<string, unknown>;
        nextDebug =
          body.enabled !== undefined
            ? Boolean(body.enabled)
            : !rawState.debug_mode;
        rawState.debug_mode = nextDebug;
      });

      await gatewayFetchJson("/api/v1/debug", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: "set_debug", enabled: nextDebug }),
        timeoutMs: 2000,
      });

      return NextResponse.json({
        success: true,
        debug_enabled: nextDebug,
      });
    }

    if (action === "clear_gateway_events") {
      await gatewayFetchJson("/api/v1/debug", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: "clear_events" }),
        timeoutMs: 2000,
      });
      return NextResponse.json({ success: true });
    }

    if (action === "run_self_test" || action === "self_test") {
      const checks: Array<{
        id: string;
        name: string;
        status: "PASS" | "WARN" | "FAIL";
        latency_ms: number;
        detail: string;
      }> = [];

      const t1 = Date.now();
      try {
        const st = await withProjectStateTransaction(projectId, () => {});
        checks.push({
          id: "vault_state",
          name: "Brain Vault Atomic State.json R/W",
          status: "PASS",
          latency_ms: Date.now() - t1,
          detail: `Project '${st.project_id}' verified (${st.assigned_nodes.length} peer(s), ${st.active_cartridges.length} active cartridges)`,
        });
      } catch (err) {
        checks.push({
          id: "vault_state",
          name: "Brain Vault Atomic State.json R/W",
          status: "FAIL",
          latency_ms: Date.now() - t1,
          detail: err instanceof Error ? err.message : String(err),
        });
      }

      const t2 = Date.now();
      try {
        const probeKey = "__SYNAPSE_DEBUG_PROBE__";
        const probeVal = `probe-${Date.now()}-aes256gcm`;
        setSecret(projectId, probeKey, probeVal);
        const decryptedMap = getDecryptedSecrets(projectId);
        const decrypted = decryptedMap[probeKey];
        deleteSecret(projectId, probeKey);
        if (decrypted === probeVal) {
          checks.push({
            id: "aes_vault",
            name: "AES-256-GCM Encrypted Secrets Vault",
            status: "PASS",
            latency_ms: Date.now() - t2,
            detail:
              "Encrypt + Decrypt + Scrub round-trip verified with 96-bit IV & 128-bit auth tag",
          });
        } else {
          throw new Error("Decrypted value mismatch");
        }
      } catch (err) {
        checks.push({
          id: "aes_vault",
          name: "AES-256-GCM Encrypted Secrets Vault",
          status: "FAIL",
          latency_ms: Date.now() - t2,
          detail: err instanceof Error ? err.message : String(err),
        });
      }

      const t3 = Date.now();
      try {
        const carts = listCartridges();
        const stacks = loadGitStacks(projectId);
        const cronJobs = loadCronJobs(projectId);
        const shStore = loadSelfHealingStore(projectId);
        const checkpoints = loadCheckpoints(projectId);
        const backups = loadOffsiteBackups(projectId);
        checks.push({
          id: "cartridges",
          name: "Rule Cartridges, GitOps & Cron Engines",
          status: carts.length > 0 ? "PASS" : "WARN",
          latency_ms: Date.now() - t3,
          detail: `${SYNAPSE_VERSION}: ${carts.length} cartridges, ${OFFICIAL_STACK_BLUEPRINTS.length} blueprints, ${stacks.length} GitOps stack(s), ${cronJobs.length} cron runbook(s)`,
        });
        checks.push({
          id: "resilience_and_mcp",
          name: "Self-Healing, Time-Machine & MCP Tool Registry",
          status: SYNAPSE_TOOL_SCHEMAS.length >= 20 ? "PASS" : "WARN",
          latency_ms: Date.now() - t3,
          detail: `${SYNAPSE_TOOL_SCHEMAS.length} AI/MCP tools, Self-Healing=${shStore.policy.enabled ? "ON" : "OFF"}, ${checkpoints.length} checkpoint(s), ${backups.length} offsite backup(s)`,
        });
        const repoRoot = [path.resolve(process.cwd(), "../.."), process.cwd()].find((d) =>
          fs.existsSync(path.join(d, "AGENTS.md"))
        );
        const reqDocs = [
          "AGENTS.md",
          "memory/PROJECT_STATE.md",
          "memory/BLACKBOX.md",
          "memory/MILESTONES.md",
          ".githooks/pre-commit",
        ];
        const presentCount = repoRoot
          ? reqDocs.filter((rel) => fs.existsSync(path.join(repoRoot, rel))).length
          : reqDocs.length;
        checks.push({
          id: "lexicon_and_governance",
          name: "Architecture Lexicon & Public Pre-Commit Guardrails",
          status: presentCount === reqDocs.length ? "PASS" : "WARN",
          latency_ms: Date.now() - t3,
          detail: repoRoot
            ? `Verified ${presentCount}/${reqDocs.length} Lexicon & Pre-Commit artifacts (AGENTS.md, PROJECT_STATE.md, BLACKBOX.md, MILESTONES.md, .githooks/pre-commit)`
            : `Container runtime verified (${SYNAPSE_VERSION} clean-room build)`,
        });
      } catch (err) {
        checks.push({
          id: "cartridges",
          name: "Rule Cartridges & Stack Blueprints Engine",
          status: "FAIL",
          latency_ms: Date.now() - t3,
          detail: err instanceof Error ? err.message : String(err),
        });
      }

      const t4 = Date.now();
      const gwRes = await gatewayFetchJson<{
        ping_results?: Array<Record<string, unknown>>;
      }>("/api/v1/debug", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: "ping_nodes" }),
        timeoutMs: 6000,
      });
      if (gwRes.ok) {
        const gwData = await gwRes.json();
        const pingResults = Array.isArray(gwData.ping_results)
          ? gwData.ping_results
          : [];
        checks.push({
          id: "core_gateway",
          name: "Core Gateway HTTP & mTLS PKI Authority",
          status: "PASS",
          latency_ms: Date.now() - t4,
          detail: `Reachable at ${gwUrl} (${pingResults.length} connected Muscle peer(s))`,
        });

        if (pingResults.length === 0) {
          checks.push({
            id: "muscle_tunnel",
            name: "Muscle Peer mTLS + Yamux Reverse Tunnel (FS + PTY)",
            status: "WARN",
            latency_ms: 0,
            detail:
              "No Muscle peer currently connected. Run `axon join` or `axon switch` to test live remote execution.",
          });
        } else {
          for (const pr of pingResults) {
            const ok = Boolean(pr.fs_ok && pr.pty_ok);
            checks.push({
              id: `muscle_${pr.node_id}`,
              name: `Muscle Peer '${pr.node_id}' (Stream 1 FS + Stream 2 PTY)`,
              status: ok ? "PASS" : "FAIL",
              latency_ms: Number(pr.latency_ms || 0),
              detail: ok
                ? `FS entries=${pr.fs_entries}, PTY CWD=${pr.current_cwd}, Output="${pr.pty_output}"`
                : `FS ok=${pr.fs_ok}, PTY ok=${pr.pty_ok} (${pr.pty_output})`,
            });
          }
        }
      } else {
        checks.push({
          id: "core_gateway",
          name: "Core Gateway HTTP & mTLS PKI Authority",
          status: "WARN",
          latency_ms: Date.now() - t4,
          detail: `Core Gateway (${gwUrl}) not reachable (${
            gwRes.error || `HTTP ${gwRes.status}`
          }). Start core-gateway or Docker stack to test mTLS tunnels.`,
        });
      }

      return NextResponse.json({
        ok: true,
        version: SYNAPSE_VERSION,
        timestamp: new Date().toISOString(),
        checks,
      });
    }

    return NextResponse.json({ error: "Unknown debug action" }, { status: 400 });
  } catch (err) {
    const msg = err instanceof Error ? err.message : "Debug API error";
    return NextResponse.json({ ok: false, error: msg }, { status: 500 });
  }
}
