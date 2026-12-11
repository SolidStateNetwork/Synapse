import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, before, describe, it } from "node:test";
import { NextRequest } from "next/server";

const tmpTestRoot = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-api-routes-test-"));
process.env.SYNAPSE_VAULT_DIR = path.join(tmpTestRoot, "projects");
process.env.SYNAPSE_MASTER_KEY = "api-routes-test-master-key-2026-aes256gcm";
process.env.CORE_GATEWAY_URL = "http://127.0.0.1:59998"; // Unreachable port -> ECONNREFUSED

import { GET as getProjects, POST as postProjects } from "../app/api/projects/route";
import { GET as getAuth, POST as postAuth } from "../app/api/auth/route";
import { GET as getAlerts, POST as postAlerts } from "../app/api/alerts/route";
import { GET as getCheckpoints, POST as postCheckpoints } from "../app/api/checkpoints/route";
import { GET as getBackups, POST as postBackups } from "../app/api/backups/route";
import { GET as getServiceOps, POST as postServiceOps } from "../app/api/service-ops/route";
import { GET as getFirewall, POST as postFirewall } from "../app/api/firewall/route";
import { GET as getBlueprints, POST as postBlueprints } from "../app/api/blueprints/route";
import { POST as postTokens } from "../app/api/tokens/route";
import { GET as getDebug, POST as postDebug } from "../app/api/debug/route";
import { GET as getSystemUpdate, POST as postSystemUpdate } from "../app/api/system-update/route";
import { GET as getMcp, POST as postMcp } from "../app/api/mcp/route";
import { POST as postOrchestrator } from "../app/api/orchestrator/route";
import { ensureFirstStartSetupToken } from "../lib/auth";

function makeGetReq(urlPath: string, headers?: Record<string, string>): NextRequest {
  return new NextRequest(`http://localhost:3000${urlPath}`, {
    method: "GET",
    headers,
  });
}

function makePostReq(
  urlPath: string,
  body: unknown,
  headers?: Record<string, string>,
  rawBody = false
): NextRequest {
  return new NextRequest(`http://localhost:3000${urlPath}`, {
    method: "POST",
    headers: {
      "content-type": "application/json",
      ...(headers || {}),
    },
    body: rawBody ? String(body) : JSON.stringify(body),
  });
}

describe("Synapse Next.js API-Route Integration & v0.5.0 Release Readiness Suite", () => {
  const projId = "api-test-project";
  let adminSessionToken = "";

  before(() => {
    fs.mkdirSync(tmpTestRoot, { recursive: true });
  });

  after(() => {
    fs.rmSync(tmpTestRoot, { recursive: true, force: true });
  });

  it("21. Core Project, Auth, Alerts, Checkpoints & Backups API Routes handle offline Gateway and malformed bodies gracefully", async () => {
    // 1. /api/projects
    const pCreateRes = await postProjects(
      makePostReq("/api/projects", {
        action: "create_project",
        new_project_id: projId,
        name: "API Integration Project",
      })
    );
    assert.equal(pCreateRes.status, 200);
    const pCreateJson = await pCreateRes.json();
    assert.equal(pCreateJson.project.project_id, projId);

    const pGetRes = await getProjects(makeGetReq(`/api/projects?project_id=${projId}`));
    assert.equal(pGetRes.status, 200);
    const pGetJson = await pGetRes.json();
    assert.equal(pGetJson.active_project.project_id, projId);

    const pMalformedRes = await postProjects(
      makePostReq("/api/projects", "{invalid-json", undefined, true)
    );
    assert.equal(pMalformedRes.status, 400);

    // 2. /api/auth (default-on first-start setup + admin-gated configure)
    const authGetRes = await getAuth(makeGetReq("/api/auth"));
    assert.equal(authGetRes.status, 200);
    const authGetJson = await authGetRes.json();
    assert.equal(authGetJson.enabled, true);
    assert.equal(authGetJson.setup_required, true);

    const unauthCfgRes = await postAuth(
      makePostReq("/api/auth", {
        action: "configure",
        enabled: true,
        admin_password: "ApiAdminPassword!2026",
      })
    );
    assert.equal(unauthCfgRes.status, 401);

    const setupToken = ensureFirstStartSetupToken();
    assert.ok(setupToken && setupToken.startsWith("syn_setup_"));
    const authSetupRes = await postAuth(
      makePostReq("/api/auth", {
        action: "setup",
        setup_token: setupToken,
        admin_password: "ApiAdminPassword!2026",
        totp_pin: "654321",
      })
    );
    assert.equal(authSetupRes.status, 200);
    const authSetupJson = await authSetupRes.json();
    assert.equal(authSetupJson.ok, true);
    adminSessionToken = authSetupJson.session.token;

    const authCfgRes = await postAuth(
      makePostReq(
        "/api/auth",
        {
          action: "configure",
          enabled: true,
          admin_password: "ApiAdminPassword!2026",
          totp_pin: "654321",
        },
        { "x-synapse-session": adminSessionToken }
      )
    );
    assert.equal(authCfgRes.status, 200);
    const authCfgJson = await authCfgRes.json();
    assert.equal(authCfgJson.ok, true);

    const authLoginRes = await postAuth(
      makePostReq("/api/auth", {
        action: "login",
        password: "ApiAdminPassword!2026",
        pin: "654321",
      })
    );
    assert.equal(authLoginRes.status, 200);
    const authLoginJson = await authLoginRes.json();
    assert.equal(authLoginJson.ok, true);
    assert.equal(authLoginJson.role, "admin");
    adminSessionToken = authLoginJson.session.token;

    const authMalformedRes = await postAuth(
      makePostReq("/api/auth", "{not-valid-json", undefined, true)
    );
    assert.equal(authMalformedRes.status, 400);

    // 3. /api/alerts
    const alertsGetRes = await getAlerts(makeGetReq(`/api/alerts?project_id=${projId}`));
    assert.equal(alertsGetRes.status, 200);

    const alertsEvalRes = await postAlerts(
      makePostReq("/api/alerts", { action: "evaluate", project_id: projId })
    );
    assert.equal(alertsEvalRes.status, 200);
    const alertsEvalJson = await alertsEvalRes.json();
    assert.equal(alertsEvalJson.ok, true);

    const alertsTestRes = await postAlerts(
      makePostReq("/api/alerts", {
        action: "test_alert",
        project_id: projId,
        message: "API Route Integration Test Alert",
      })
    );
    assert.equal(alertsTestRes.status, 200);

    // 4. /api/checkpoints
    const chkCreateRes = await postCheckpoints(
      makePostReq("/api/checkpoints", {
        action: "create",
        project_id: projId,
        title: "API Route Checkpoint",
      })
    );
    assert.equal(chkCreateRes.status, 200);
    const chkCreateJson = await chkCreateRes.json();
    assert.equal(chkCreateJson.ok, true);
    const chkId = chkCreateJson.checkpoint.id;

    const chkGetRes = await getCheckpoints(makeGetReq(`/api/checkpoints?project_id=${projId}`));
    assert.equal(chkGetRes.status, 200);

    const chkRollbackRes = await postCheckpoints(
      makePostReq("/api/checkpoints", {
        action: "rollback",
        project_id: projId,
        checkpoint_id: chkId,
      })
    );
    assert.equal(chkRollbackRes.status, 200);
    const chkRollbackJson = await chkRollbackRes.json();
    assert.equal(chkRollbackJson.ok, true);

    // 5. /api/backups
    const bkpCreateRes = await postBackups(
      makePostReq("/api/backups", {
        action: "create",
        project_id: projId,
        title: "API Route Offsite Backup",
      })
    );
    assert.equal(bkpCreateRes.status, 200);
    const bkpCreateJson = await bkpCreateRes.json();
    assert.equal(bkpCreateJson.ok, true);
    const bkpId = bkpCreateJson.backup.id;

    const bkpGetRes = await getBackups(makeGetReq(`/api/backups?project_id=${projId}`));
    assert.equal(bkpGetRes.status, 200);

    const bkpRestoreRes = await postBackups(
      makePostReq("/api/backups", {
        action: "restore",
        project_id: projId,
        backup_id: bkpId,
      })
    );
    assert.equal(bkpRestoreRes.status, 200);
    const bkpRestoreJson = await bkpRestoreRes.json();
    assert.equal(bkpRestoreJson.ok, true);
  });

  it("22. Service-Ops, Firewall, Blueprints, Tokens, Debug, System-Update & MCP API Routes respond deterministically under offline Gateway", async () => {
    // 1. /api/service-ops
    const opsGetRes = await getServiceOps(makeGetReq(`/api/service-ops?project_id=${projId}`));
    assert.equal(opsGetRes.status, 200);

    for (const payload of [
      { action: "tail_logs", project_id: projId, port: 4050, service_id: "svc-4050" },
      { action: "intrusion_scan", project_id: projId },
      { action: "block_attacker", project_id: projId, ip: "198.51.100.42" },
      { action: "configure_domain", project_id: projId, service_id: "svc-4050", port: 4050, domain: "api.example.org" },
      { action: "chaos_test", project_id: projId, service_id: "svc-4050", port: 4050 },
      { action: "self_heal", project_id: projId, service_id: "svc-4050", port: 4050 },
      { action: "probe_service", project_id: projId, service_id: "svc-4050", port: 4050 },
      { action: "deploy_custom_service", project_id: projId, name: "API Test Service", port: 4096, category: "backend" },
      { action: "get_service_code", project_id: projId, service_id: "svc-4096", port: 4096 },
      { action: "hot_reload_service_code", project_id: projId, service_id: "svc-4096", port: 4096, code: "print('ok')\n" },
      { action: "sqlite_studio", project_id: projId, table: "events" },
      { action: "run_cron_job", project_id: projId, id: "cron-health-audit" },
    ]) {
      const res = await postServiceOps(makePostReq("/api/service-ops", payload));
      assert.equal(res.status, 200, `Expected 200 for service-ops action=${payload.action}`);
      const data = await res.json();
      assert.equal(data.ok, true, `Expected ok=true for service-ops action=${payload.action}`);
    }

    // 2. /api/firewall
    const fwGetRes = await getFirewall(makeGetReq(`/api/firewall?project_id=${projId}`));
    assert.equal(fwGetRes.status, 200);

    const fwProfileRes = await postFirewall(
      makePostReq("/api/firewall", {
        action: "apply_profile",
        project_id: projId,
        profile: "zero_trust_tunnel",
      })
    );
    assert.equal(fwProfileRes.status, 200);
    const fwProfileJson = await fwProfileRes.json();
    assert.ok(String(fwProfileJson.checkpoint_id || "").startsWith("chk-"));

    const fwToggleRes = await postFirewall(
      makePostReq("/api/firewall", {
        action: "toggle_port_shield",
        project_id: projId,
        port: 4050,
      })
    );
    assert.equal(fwToggleRes.status, 200);
    const fwToggleJson = await fwToggleRes.json();
    assert.ok(String(fwToggleJson.checkpoint_id || "").startsWith("chk-"));

    const fwLockoutRes = await postFirewall(
      makePostReq("/api/firewall", {
        action: "shield_port",
        project_id: projId,
        port: 22,
      })
    );
    assert.equal(fwLockoutRes.status, 400);

    // 3. /api/blueprints
    const bpGetRes = await getBlueprints();
    assert.equal(bpGetRes.status, 200);
    const bpGetJson = await bpGetRes.json();
    assert.ok(Array.isArray(bpGetJson.blueprints) && bpGetJson.blueprints.length > 0);

    const bpDeployRes = await postBlueprints(
      makePostReq("/api/blueprints", {
        action: "deploy",
        project_id: projId,
        blueprint_id: bpGetJson.blueprints[0].id,
      })
    );
    assert.equal(bpDeployRes.status, 200);

    // 4. /api/tokens
    const tokRes = await postTokens(
      makePostReq("/api/tokens", { project_id: projId, tier: "TIER_2_WORKSPACE_JAIL" })
    );
    assert.ok(tokRes.status === 200 || tokRes.status === 201);
    const tokJson = await tokRes.json();
    assert.ok(String(tokJson.token || "").startsWith("syn_join_"));

    // 5. /api/debug (requires admin session AND SYNAPSE_DEBUG=1)
    const adminHeaders = { "x-synapse-session": adminSessionToken };
    const prevDebug = process.env.SYNAPSE_DEBUG;
    process.env.SYNAPSE_DEBUG = "1";
    try {
      const dbgGetRes = await getDebug(makeGetReq(`/api/debug?project_id=${projId}`, adminHeaders));
      assert.equal(dbgGetRes.status, 200);
      const dbgGetJson = await dbgGetRes.json();
      assert.equal(typeof dbgGetJson.gateway.reachable, "boolean");
      assert.equal(dbgGetJson.version, "v2.5.1");

      const dbgSelfTestRes = await postDebug(
        makePostReq("/api/debug", { action: "run_self_test", project_id: projId }, adminHeaders)
      );
      assert.equal(dbgSelfTestRes.status, 200);
      const dbgSelfTestJson = await dbgSelfTestRes.json();
      assert.equal(dbgSelfTestJson.ok, true);
      assert.equal(dbgSelfTestJson.version, "v2.5.1");
      assert.ok(dbgSelfTestJson.checks.some((c: { id: string }) => c.id === "resilience_and_mcp"));
      assert.ok(
        dbgSelfTestJson.checks.some(
          (c: { id: string; status: string }) =>
            c.id === "lexicon_and_governance" && c.status === "PASS"
        ),
        "self_test must include passing lexicon_and_governance check"
      );
    } finally {
      if (prevDebug === undefined) delete process.env.SYNAPSE_DEBUG;
      else process.env.SYNAPSE_DEBUG = prevDebug;
    }

    // 6. /api/system-update
    const sysGetRes = await getSystemUpdate(makeGetReq("/api/system-update", adminHeaders));
    assert.equal(sysGetRes.status, 200);
    const sysGetJson = await sysGetRes.json();
    assert.equal(sysGetJson.version, "v2.5.1");

    const sysPostRes = await postSystemUpdate(
      makePostReq("/api/system-update", { action: "check", project_id: projId }, adminHeaders)
    );
    assert.equal(sysPostRes.status, 200);

    // 7. /api/mcp
    const mcpGetRes = await getMcp(makeGetReq(`/api/mcp?project_id=${projId}`, adminHeaders));
    assert.equal(mcpGetRes.status, 200);
    const mcpGetJson = await mcpGetRes.json();
    assert.equal(mcpGetJson.serverInfo.version, "2.5.1");

    const mcpKeyRes = await postMcp(
      makePostReq(
        "/api/mcp",
        {
          action: "create_key",
          project_id: projId,
          name: "Integration Test Key",
          scopes: ["read", "execute", "admin"],
        },
        adminHeaders
      )
    );
    assert.equal(mcpKeyRes.status, 201);
    const mcpKeyJson = await mcpKeyRes.json();
    const apiKey = mcpKeyJson.plaintext_token;

    const mcpToolsListRes = await postMcp(
      makePostReq(
        "/api/mcp",
        { jsonrpc: "2.0", id: 41, project_id: projId, method: "tools/list", params: {} },
        { authorization: `Bearer ${apiKey}` }
      )
    );
    assert.equal(mcpToolsListRes.status, 200);
    const mcpToolsListJson = await mcpToolsListRes.json();
    assert.equal(mcpToolsListJson.result.tools.length, 42);
    for (const tool of mcpToolsListJson.result.tools) {
      assert.ok(tool.annotations, `Tool ${tool.name} missing annotations`);
      assert.equal(typeof tool.annotations.readOnlyHint, "boolean", `Tool ${tool.name} readOnlyHint must be boolean`);
      assert.equal(typeof tool.annotations.destructiveHint, "boolean", `Tool ${tool.name} destructiveHint must be boolean`);
      assert.equal(typeof tool.annotations.idempotentHint, "boolean", `Tool ${tool.name} idempotentHint must be boolean`);
      assert.equal(typeof tool.annotations.openWorldHint, "boolean", `Tool ${tool.name} openWorldHint must be boolean`);
    }

    const mcpCallRes = await postMcp(
      makePostReq(
        "/api/mcp",
        {
          jsonrpc: "2.0",
          id: 42,
          project_id: projId,
          method: "tools/call",
          params: {
            name: "synapse_create_join_token",
            arguments: { tier: "TIER_2_WORKSPACE_JAIL" },
          },
        },
        { authorization: `Bearer ${apiKey}` }
      )
    );
    assert.equal(mcpCallRes.status, 200);
    const mcpCallJson = await mcpCallRes.json();
    assert.equal(mcpCallJson.result.isError, false);

    const mcpResList = await postMcp(
      makePostReq(
        "/api/mcp",
        { jsonrpc: "2.0", id: 43, project_id: projId, method: "resources/list", params: {} },
        { authorization: `Bearer ${apiKey}` }
      )
    );
    const mcpResListJson = await mcpResList.json();
    assert.ok(mcpResListJson.result.resources.some((r: { uri: string }) => r.uri.endsWith("Milestones.md")));
    assert.ok(mcpResListJson.result.resources.some((r: { uri: string }) => r.uri.endsWith("AGENTS.md")));

    const mcpReadMs = await postMcp(
      makePostReq(
        "/api/mcp",
        { jsonrpc: "2.0", id: 44, project_id: projId, method: "resources/read", params: { uri: `synapse://${projId}/Milestones.md` } },
        { authorization: `Bearer ${apiKey}` }
      )
    );
    const mcpReadMsJson = await mcpReadMs.json();
    assert.ok(String(mcpReadMsJson.result.contents[0].text || "").includes("MILESTONES"));

    const mcpReadAgents = await postMcp(
      makePostReq(
        "/api/mcp",
        { jsonrpc: "2.0", id: 45, project_id: projId, method: "resources/read", params: { uri: `synapse://${projId}/AGENTS.md` } },
        { authorization: `Bearer ${apiKey}` }
      )
    );
    const mcpReadAgentsJson = await mcpReadAgents.json();
    assert.ok(String(mcpReadAgentsJson.result.contents[0].text || "").includes("AGENTS.md"));

    // Verify MCP sliding-window rate limiting (429 Too Many Requests when window limit is exceeded)
    const rlFirstRes = await postMcp(
      makePostReq(
        "/api/mcp",
        { jsonrpc: "2.0", id: 46, project_id: projId, method: "ping" },
        { authorization: `Bearer ${apiKey}`, "x-forwarded-for": "198.51.100.77", "x-synapse-rate-limit-max": "1" }
      )
    );
    assert.equal(rlFirstRes.status, 200);
    const rlSecondRes = await postMcp(
      makePostReq(
        "/api/mcp",
        { jsonrpc: "2.0", id: 47, project_id: projId, method: "ping" },
        { authorization: `Bearer ${apiKey}`, "x-forwarded-for": "198.51.100.77", "x-synapse-rate-limit-max": "1.9" }
      )
    );
    assert.equal(rlSecondRes.status, 429);
    assert.equal(rlSecondRes.headers.get("X-RateLimit-Limit"), "1");
    assert.ok(Number(rlSecondRes.headers.get("Retry-After") || 0) >= 1);

    const syncLexRes = await postProjects(
      makePostReq("/api/projects", { action: "sync_lexicon_to_node", project_id: projId })
    );
    assert.equal(syncLexRes.status, 200);
    const syncLexJson = await syncLexRes.json();
    assert.equal(syncLexJson.ok, true);
    assert.ok(String(syncLexJson.checkpoint_id || "").startsWith("chk-"));
    assert.equal(syncLexJson.synced_files.length, 4);

    // 8. /api/orchestrator (13th App Router Route: malformed body, list_models offline, rollback_snapshot error, direct_tool & autonomous workflow)
    const orchBadBodyRes = await postOrchestrator(
      makePostReq("/api/orchestrator", "{invalid-json", undefined, true)
    );
    assert.equal(orchBadBodyRes.status, 200);

    const orchModelsRes = await postOrchestrator(
      makePostReq("/api/orchestrator", {
        action: "list_models",
        project_id: projId,
        base_url: "http://127.0.0.1:59998/v1",
      })
    );
    assert.equal(orchModelsRes.status, 200);
    const orchModelsJson = await orchModelsRes.json();
    assert.deepEqual(orchModelsJson.models, []);

    const orchRollbackRes = await postOrchestrator(
      makePostReq("/api/orchestrator", {
        action: "rollback_snapshot",
        project_id: projId,
        snapshot_id: "non-existent-snap",
      })
    );
    assert.equal(orchRollbackRes.status, 400);

    const orchDirectRes = await postOrchestrator(
      makePostReq("/api/orchestrator", {
        project_id: projId,
        direct_tool: {
          name: "core_manage_secret",
          arguments: { action: "list", key: "ALL" },
        },
      })
    );
    assert.equal(orchDirectRes.status, 200);
    const orchDirectJson = await orchDirectRes.json();
    assert.equal(orchDirectJson.execution.status, "executed");

    const orchChatRes = await postOrchestrator(
      makePostReq("/api/orchestrator", {
        project_id: projId,
        prompt: "Check system status",
      })
    );
    assert.equal(orchChatRes.status, 200);
    const orchChatJson = await orchChatRes.json();
    assert.ok(typeof orchChatJson.reply === "string" && orchChatJson.reply.length > 0);
  });

  it("23. v2.3.0 Single-Source Version Synchronization & Hardened Installer Script Parity across Core & Muscle", () => {
    const repoRoot = path.resolve(process.cwd(), "../..");
    const gwMain = fs.readFileSync(path.join(repoRoot, "apps/core-gateway/main.go"), "utf8");
    const axonMain = fs.readFileSync(path.join(repoRoot, "agents/axon/cmd/axon/main.go"), "utf8");
    const pkgJson = JSON.parse(
      fs.readFileSync(path.join(repoRoot, "apps/core-web/package.json"), "utf8")
    );
    const securityMd = fs.readFileSync(path.join(repoRoot, "SECURITY.md"), "utf8");
    const privacyMd = fs.readFileSync(path.join(repoRoot, "PRIVACY.md"), "utf8");
    const readmeEn = fs.readFileSync(path.join(repoRoot, "README.md"), "utf8");
    const agentsMd = fs.readFileSync(path.join(repoRoot, "AGENTS.md"), "utf8");
    const changelogMd = fs.readFileSync(path.join(repoRoot, "CHANGELOG.md"), "utf8");
    const installAxonSh = fs.readFileSync(path.join(repoRoot, "scripts/install-axon.sh"), "utf8");
    const deployCoreSh = fs.readFileSync(path.join(repoRoot, "scripts/deploy-core.sh"), "utf8");
    const releaseYml = fs.readFileSync(path.join(repoRoot, ".github/workflows/release.yml"), "utf8");
    const versionTs = fs.readFileSync(
      path.join(repoRoot, "apps/core-web/src/lib/version.ts"),
      "utf8"
    );

    assert.ok(gwMain.includes('const gatewayVersion = "v2.5.1"'), "core-gateway /healthz must report v2.5.1");
    assert.ok(axonMain.includes('version = "v2.5.1"'), "axon main.go must default to v2.5.1");
    assert.equal(pkgJson.version, "2.5.1", "core-web package.json must report 2.5.1");
    assert.ok(securityMd.includes("2.5.x"), "SECURITY.md must list 2.5.x");
    assert.ok(privacyMd.includes("Zero-Telemetry"), "PRIVACY.md must document Zero-Telemetry policy");
    assert.ok(
      readmeEn.includes("actions/workflows/ci.yml/badge.svg") &&
        readmeEn.includes("actions/workflows/release.yml/badge.svg"),
      "README.md must include GitHub-native CI and Release workflow badges (G2)"
    );
    assert.ok(
      agentsMd.includes("Strict Single-Repository Isolation") &&
        agentsMd.includes("sibling directories"),
      "AGENTS.md must document Strict Single-Repository Isolation"
    );
    assert.ok(changelogMd.includes("## [v2.5.1]"), "CHANGELOG.md must document v2.5.1");
    assert.ok(versionTs.includes('SYNAPSE_SEMVER = "2.5.1"'), "version.ts must export SYNAPSE_SEMVER = 2.5.1");

    for (const relPath of [
      "apps/core-web/src/components/layout/ControlCenterChrome.tsx",
      "apps/core-web/src/components/modals/CommandPaletteModal.tsx",
      "apps/core-web/src/components/canvas/CanvasModalsAndToolbar.tsx",
      "apps/core-web/src/components/views/reverse-proxy/ReverseProxyCodeAndSqliteStudios.tsx",
      "apps/core-web/src/components/views/AccessRulesView.tsx",
      "apps/core-web/src/components/views/AuditLogView.tsx",
      "apps/core-web/src/components/views/reverse-proxy/GitOpsStudioPanel.tsx",
    ]) {
      const content = fs.readFileSync(path.join(repoRoot, relPath), "utf8");
      assert.ok(content.includes("SYNAPSE_VERSION"), `${relPath} must use SYNAPSE_VERSION`);
    }

    assert.ok(installAxonSh.includes("download_url()"), "install-axon.sh must include curl/wget fallback");
    assert.ok(installAxonSh.includes("verify_sha256()"), "install-axon.sh must include SHA-256 verification");
    assert.ok(installAxonSh.includes("#!/sbin/openrc-run"), "install-axon.sh must support OpenRC (Alpine)");
    assert.ok(installAxonSh.includes("SYNAPSE_ALLOW_INSECURE_HTTP"), "install-axon.sh must gate non-loopback HTTP behind SYNAPSE_ALLOW_INSECURE_HTTP");
    assert.ok(installAxonSh.includes("SHA256SUMS.txt"), "install-axon.sh GitHub fallback must verify SHA256SUMS.txt");
    assert.ok(installAxonSh.includes("TODO(P2)"), "install-axon.sh must retain TODO(P2) signature verification hook");
    assert.ok(
      installAxonSh.includes('SYNAPSE_JOIN_TOKEN="$TOKEN" "$INSTALL_DIR/axon" "$@"'),
      "install-axon.sh must pass SYNAPSE_JOIN_TOKEN via environment variable instead of CLI argument"
    );
    assert.ok(deployCoreSh.includes("http_get()"), "deploy-core.sh must include curl/wget fallback");
    const legacyDockerPipeDomain = ["get", "docker", "com"].join(".");
    assert.equal(deployCoreSh.includes(legacyDockerPipeDomain), false, "deploy-core.sh must not pipe external Docker installer into sh");
    assert.equal(readmeEn.includes("http://<YOUR_CORE_IP>:8081/install.sh"), false, "README.md must not instruct plain-HTTP /install.sh");
    assert.equal(readmeEn.includes("| bash"), false, "README.md must not instruct unverified curl | bash");
    assert.equal(releaseYml.includes("http://<CORE_HOST>:8081/install.sh"), false, "release.yml must not instruct plain-HTTP /install.sh");
  });
});
