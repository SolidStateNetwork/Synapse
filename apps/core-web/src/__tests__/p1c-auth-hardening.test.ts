import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { after, before, describe, it } from "node:test";
import { NextRequest } from "next/server";

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-p1c-auth-test-"));
process.env.SYNAPSE_DATA_DIR = tmpRoot;
process.env.SYNAPSE_VAULT_DIR = path.join(tmpRoot, "projects");
process.env.SYNAPSE_MASTER_KEY = "p1c-hardening-test-master-key-2026-aes256gcm";

import {
  constantTimeEqual,
  ensureFirstStartSetupToken,
  hashPassword,
  isInitialSetupRequired,
  loadAuthConfig,
  saveAuthConfig,
  verifyLogin,
  verifySessionToken,
} from "../lib/auth";
import {
  buildNodeInstallCommand,
  buildNodeSwitchCommand,
  normalizeEnrollmentHttpsOrigin,
} from "../lib/enrollmentCommands";
import { gatewayFetchJson } from "../lib/gatewayClient";
import {
  INTERNAL_TOKEN_FILENAME,
  resetInternalTokenCacheForTests,
  resolveInternalToken,
} from "../lib/internalToken";
import { createMcpApiKey, ensureProjectVault } from "../lib/vault";
import { middleware } from "../middleware";
import { GET as getAuth, POST as postAuth } from "../app/api/auth/route";
import { GET as getDebug, POST as postDebug } from "../app/api/debug/route";
import { GET as getHealth } from "../app/api/health/route";
import { GET as getMcp, POST as postMcp } from "../app/api/mcp/route";
import { GET as getMetrics } from "../app/api/metrics/route";
import { POST as postWebhook } from "../app/api/playbooks/webhook/route";

function makeNextReq(
  urlPath: string,
  method: "GET" | "POST" = "GET",
  body?: unknown,
  headers?: Record<string, string>
): NextRequest {
  return new NextRequest(`http://localhost:3000${urlPath}`, {
    method,
    headers: {
      ...(body !== undefined ? { "content-type": "application/json" } : {}),
      ...(headers || {}),
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
}

describe("Synapse P1c — Close Unauthenticated Access (R15, R16, R19, R21, R24)", () => {
  const projId = "p1c-security-project";

  before(() => {
    fs.mkdirSync(path.join(tmpRoot, "projects"), { recursive: true });
    ensureProjectVault(projId);
  });

  after(() => {
    delete process.env.SYNAPSE_INTERNAL_TOKEN;
    delete process.env.SYNAPSE_METRICS_TOKEN;
    delete process.env.SYNAPSE_DEBUG;
    delete process.env.SYNAPSE_SESSION_TTL_SEC;
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  });

  it("1. R15 (TS): resolveInternalToken generates 0600 .synapse-internal.token, rejects short secrets, and gatewayFetchJson attaches internal auth headers", async () => {
    delete process.env.SYNAPSE_INTERNAL_TOKEN;
    resetInternalTokenCacheForTests();

    const tok1 = resolveInternalToken();
    assert.ok(tok1.length >= 32, "generated internal token must be >= 32 chars");
    const tokenFile = path.join(tmpRoot, INTERNAL_TOKEN_FILENAME);
    assert.equal(fs.existsSync(tokenFile), true);
    if (process.platform !== "win32") {
      assert.equal(fs.statSync(tokenFile).mode & 0o777, 0o600);
    }

    resetInternalTokenCacheForTests();
    assert.equal(resolveInternalToken(), tok1, "must reload persisted internal token");

    process.env.SYNAPSE_INTERNAL_TOKEN = "short-token";
    resetInternalTokenCacheForTests();
    assert.throws(() => resolveInternalToken(), /at least 32 characters/);

    delete process.env.SYNAPSE_INTERNAL_TOKEN;
    resetInternalTokenCacheForTests();

    let receivedAuth = "";
    let receivedInternalHdr = "";
    const srv = http.createServer((req, res) => {
      receivedAuth = String(req.headers.authorization || "");
      receivedInternalHdr = String(req.headers["x-synapse-internal-token"] || "");
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ nodes: [] }));
    });
    await new Promise<void>((resolve) => srv.listen(0, "127.0.0.1", () => resolve()));
    const port = (srv.address() as { port: number }).port;
    const prevGw = process.env.CORE_GATEWAY_URL;
    process.env.CORE_GATEWAY_URL = `http://127.0.0.1:${port}`;
    try {
      const res = await gatewayFetchJson("/api/v1/nodes");
      assert.equal(res.ok, true);
      assert.equal(receivedAuth, `Bearer ${tok1}`);
      assert.equal(receivedInternalHdr, tok1);
    } finally {
      process.env.CORE_GATEWAY_URL = prevGw;
      await new Promise<void>((resolve) => srv.close(() => resolve()));
    }
  });

  it("2. R16: Auth defaults to enabled on fresh start, enforces one-time setup token, and restricts POST /api/auth configure to admin sessions", async () => {
    const authFile = path.join(tmpRoot, "projects", ".synapse-auth.json");
    if (fs.existsSync(authFile)) fs.unlinkSync(authFile);

    const initialCfg = loadAuthConfig();
    assert.equal(initialCfg.enabled, true, "Auth must be enabled by default");
    assert.equal(isInitialSetupRequired(initialCfg), true);

    // Password login before setup must be rejected (no free admin session!)
    const preSetupLogin = verifyLogin("anything");
    assert.equal(preSetupLogin.ok, false);
    assert.equal(verifySessionToken("").valid, false);

    const statusBefore = await (await getAuth(makeNextReq("/api/auth"))).json();
    assert.equal(statusBefore.enabled, true);
    assert.equal(statusBefore.setup_required, true);
    assert.equal(statusBefore.authenticated, false);

    const setupToken = ensureFirstStartSetupToken();
    assert.ok(setupToken && setupToken.startsWith("syn_setup_"));

    // Setup or configure without setup_token must fail with 401
    const unauthCfg = await postAuth(
      makeNextReq("/api/auth", "POST", {
        action: "configure",
        enabled: true,
        admin_password: "StrongAdminPassword!2026",
      })
    );
    assert.equal(unauthCfg.status, 401);

    const wrongSetupRes = await postAuth(
      makeNextReq("/api/auth", "POST", {
        action: "setup",
        setup_token: "syn_setup_wrong_token_value_000000",
        admin_password: "StrongAdminPassword!2026",
      })
    );
    assert.equal(wrongSetupRes.status, 401);

    // Valid one-time setup succeeds, issues HttpOnly cookie + 12h session, and consumes setup token
    const validSetupRes = await postAuth(
      makeNextReq("/api/auth", "POST", {
        action: "setup",
        setup_token: setupToken,
        admin_password: "StrongAdminPassword!2026",
        operator_password: "ReadOnlyOperator!2026",
        totp_pin: "246810",
      })
    );
    assert.equal(validSetupRes.status, 200);
    const setCookie = validSetupRes.headers.get("set-cookie") || "";
    assert.ok(setCookie.includes("synapse_session="));
    assert.ok(setCookie.includes("HttpOnly"));
    const validSetupJson = await validSetupRes.json();
    assert.equal(validSetupJson.ok, true);
    const adminToken: string = validSetupJson.session.token;
    assert.ok(adminToken.startsWith("syn_sess_"));
    assert.ok(validSetupJson.session.expires_at);

    // Replaying the consumed setup token must fail
    const replaySetup = await postAuth(
      makeNextReq("/api/auth", "POST", {
        action: "setup",
        setup_token: setupToken,
        admin_password: "AttackerOverwritePassword!2026",
      })
    );
    assert.ok(replaySetup.status === 401 || replaySetup.status === 403);

    // POST /api/auth configure without admin session -> 401
    const noSessCfg = await postAuth(
      makeNextReq("/api/auth", "POST", {
        action: "configure",
        enabled: true,
        admin_password: "AttackerOverwritePassword!2026",
      })
    );
    assert.equal(noSessCfg.status, 401);

    // POST /api/auth configure with operator session -> 403
    const opLogin = verifyLogin("ReadOnlyOperator!2026", "246810");
    assert.equal(opLogin.ok, true);
    assert.equal(opLogin.role, "operator");
    const opCfgRes = await postAuth(
      makeNextReq(
        "/api/auth",
        "POST",
        { action: "configure", enabled: true, totp_pin: "" },
        { "x-synapse-session": opLogin.session!.token }
      )
    );
    assert.equal(opCfgRes.status, 403);

    // POST /api/auth configure attempting enabled: false -> 400
    const disableAttempt = await postAuth(
      makeNextReq(
        "/api/auth",
        "POST",
        { action: "configure", enabled: false },
        { "x-synapse-session": adminToken }
      )
    );
    assert.equal(disableAttempt.status, 400);

    // POST /api/auth configure with valid admin session -> 200
    const adminReCfg = await postAuth(
      makeNextReq(
        "/api/auth",
        "POST",
        {
          action: "configure",
          enabled: true,
          admin_password: "RotatedAdminPassword!2026",
          totp_pin: "135790",
        },
        { cookie: `synapse_session=${adminToken}` }
      )
    );
    assert.equal(adminReCfg.status, 200);
  });

  it("3. R16: Sessions enforce 12h TTL expiration and constant-time comparison", () => {
    assert.equal(constantTimeEqual("same-secret-value", "same-secret-value"), true);
    assert.equal(constantTimeEqual("same-secret-value", "same-secret-valuX"), false);
    assert.equal(constantTimeEqual("same-secret-value", "short"), false);
    assert.equal(constantTimeEqual("", ""), false);

    const cfg = loadAuthConfig();
    cfg.admin_password_hash = hashPassword("TtlAdminPass!2026");
    cfg.totp_pin = "";
    const expiredToken = `syn_sess_${crypto.randomBytes(18).toString("hex")}`;
    cfg.sessions = [
      {
        token: expiredToken,
        role: "admin",
        label: "Expired Admin Session",
        created_at: new Date(Date.now() - 13 * 3600 * 1000).toISOString(),
        last_active_at: new Date(Date.now() - 13 * 3600 * 1000).toISOString(),
        expires_at: new Date(Date.now() - 3600 * 1000).toISOString(),
      },
    ];
    saveAuthConfig(cfg);

    assert.equal(verifySessionToken(expiredToken).valid, false, "Expired session must be rejected");

    const freshLogin = verifyLogin("TtlAdminPass!2026");
    assert.equal(freshLogin.ok, true);
    const ttlDeltaMs =
      Date.parse(freshLogin.session!.expires_at) - Date.parse(freshLogin.session!.created_at);
    assert.ok(
      ttlDeltaMs >= 11.9 * 3600 * 1000 && ttlDeltaMs <= 12.1 * 3600 * 1000,
      `Expected default 12h TTL, got ${ttlDeltaMs}ms`
    );
    assert.equal(verifySessionToken(freshLogin.session!.token).valid, true);
  });

  it("4. R16: Next.js middleware guards all /api/* routes except Login/Setup/Health and enforces operator read-only RBAC", async () => {
    const cfg = loadAuthConfig();
    cfg.admin_password_hash = hashPassword("MwAdminPass!2026");
    cfg.operator_password_hash = hashPassword("MwOperatorPass!2026");
    cfg.totp_pin = "";
    saveAuthConfig(cfg);
    const adminSess = verifyLogin("MwAdminPass!2026").session!;
    const opSess = verifyLogin("MwOperatorPass!2026").session!;

    // Public endpoints allowed without session
    assert.equal((await getHealth()).status, 200);
    assert.notEqual((await middleware(makeNextReq("/api/health", "GET"))).status, 401);
    assert.notEqual((await middleware(makeNextReq("/api/auth", "GET"))).status, 401);
    assert.notEqual(
      (await middleware(makeNextReq("/api/auth", "POST", { action: "login" }))).status,
      401
    );

    // Every protected /api/* endpoint must return 401 without session
    const protectedEndpoints: Array<[string, "GET" | "POST"]> = [
      ["/api/projects", "GET"],
      ["/api/projects", "POST"],
      ["/api/tokens", "POST"],
      ["/api/orchestrator", "POST"],
      ["/api/service-ops", "GET"],
      ["/api/service-ops", "POST"],
      ["/api/firewall", "GET"],
      ["/api/backups", "GET"],
      ["/api/checkpoints", "GET"],
      ["/api/blueprints", "GET"],
      ["/api/alerts", "GET"],
      ["/api/system-update", "GET"],
      ["/api/mcp", "GET"],
      ["/api/mcp", "POST"],
      ["/api/playbooks/webhook", "GET"],
      ["/api/playbooks/webhook", "POST"],
      ["/api/pty/stream?node_id=n1", "GET"],
      ["/api/preview/proj/node/3000", "GET"],
    ];

    for (const [ep, method] of protectedEndpoints) {
      const mwRes = await middleware(
        makeNextReq(ep, method, method === "POST" ? {} : undefined)
      );
      assert.equal(
        mwRes.status,
        401,
        `Expected middleware 401 for unauthenticated ${method} ${ep}, got ${mwRes.status}`
      );
    }

    // Operator role allowed on GET, rejected with 403 on mutating POST
    const opGetMw = await middleware(
      makeNextReq("/api/projects", "GET", undefined, {
        cookie: `synapse_session=${opSess.token}`,
      })
    );
    assert.notEqual(opGetMw.status, 401);
    assert.notEqual(opGetMw.status, 403);

    const opPostMw = await middleware(
      makeNextReq(
        "/api/tokens",
        "POST",
        { tier: "TIER_2_WORKSPACE_JAIL" },
        { cookie: `synapse_session=${opSess.token}` }
      )
    );
    assert.equal(opPostMw.status, 403);

    // Admin session passes middleware on mutating POST
    const admPostMw = await middleware(
      makeNextReq(
        "/api/tokens",
        "POST",
        { tier: "TIER_2_WORKSPACE_JAIL" },
        { cookie: `synapse_session=${adminSess.token}` }
      )
    );
    assert.notEqual(admPostMw.status, 401);
    assert.notEqual(admPostMw.status, 403);
  });

  it("5. R16: /api/mcp removes body.internal_ui_test bypass and /api/playbooks/webhook rejects body.webhook_secret spoofing", async () => {
    const bypassRes = await postMcp(
      makeNextReq("/api/mcp", "POST", {
        jsonrpc: "2.0",
        id: 1,
        project_id: projId,
        internal_ui_test: true,
        method: "tools/list",
      })
    );
    assert.equal(bypassRes.status, 401, "internal_ui_test must not bypass authentication");

    const unauthCreateKey = await postMcp(
      makeNextReq("/api/mcp", "POST", {
        action: "create_key",
        project_id: projId,
        scopes: ["admin"],
      })
    );
    assert.equal(unauthCreateKey.status, 401, "create_key without auth must return 401");

    const unauthGetMcp = await getMcp(makeNextReq(`/api/mcp?project_id=${projId}`));
    assert.equal(unauthGetMcp.status, 401, "GET /api/mcp without auth must return 401");

    // Valid MCP API key succeeds
    const mcpKey = createMcpApiKey(projId, "P1c Valid Key", ["read"]);
    const validMcpRes = await postMcp(
      makeNextReq(
        "/api/mcp",
        "POST",
        { jsonrpc: "2.0", id: 2, project_id: projId, method: "tools/list" },
        { authorization: `Bearer ${mcpKey.plaintext_token}` }
      )
    );
    assert.equal(validMcpRes.status, 200);

    // Spoofed body.webhook_secret in POST /api/playbooks/webhook must fail with 401
    process.env.SYNAPSE_WEBHOOK_SECRET = "real-server-webhook-secret-2026";
    const attackerSecret = "attacker-supplied-body-secret";
    const spoofPayload = JSON.stringify({
      project_id: projId,
      webhook_secret: attackerSecret,
      command: "whoami",
    });
    const ts = String(Date.now());
    const attackerSig = crypto
      .createHmac("sha256", attackerSecret)
      .update(`${ts}.${spoofPayload}`)
      .digest("hex");
    const spoofRes = await postWebhook(
      new Request("http://localhost:3000/api/playbooks/webhook", {
        method: "POST",
        headers: {
          "content-type": "application/json",
          "x-synapse-signature": `sha256=${attackerSig}`,
          "x-synapse-timestamp": ts,
        },
        body: spoofPayload,
      })
    );
    assert.equal(spoofRes.status, 401, "Untrusted body.webhook_secret must not be accepted");
  });

  it("6. R19 + R24: /api/debug requires Admin session AND SYNAPSE_DEBUG=1 (else 404); /api/metrics is 404 unless SYNAPSE_METRICS_TOKEN is set", async () => {
    const cfg = loadAuthConfig();
    cfg.admin_password_hash = hashPassword("DbgAdminPass!2026");
    cfg.operator_password_hash = hashPassword("DbgOperatorPass!2026");
    cfg.totp_pin = "";
    saveAuthConfig(cfg);
    const adminToken = verifyLogin("DbgAdminPass!2026").session!.token;
    const opToken = verifyLogin("DbgOperatorPass!2026").session!.token;

    // R19: SYNAPSE_DEBUG=0 -> 404 even for Admin
    process.env.SYNAPSE_DEBUG = "0";
    assert.equal(
      (await getDebug(makeNextReq("/api/debug", "GET", undefined, { "x-synapse-session": adminToken }))).status,
      404
    );
    assert.equal(
      (await middleware(makeNextReq("/api/debug", "GET", undefined, { "x-synapse-session": adminToken }))).status,
      404
    );

    // R19: SYNAPSE_DEBUG=1 without session -> 404, and with operator session -> 404
    process.env.SYNAPSE_DEBUG = "1";
    assert.equal((await getDebug(makeNextReq("/api/debug"))).status, 404);
    assert.equal(
      (await postDebug(makeNextReq("/api/debug", "POST", { action: "self_test" }))).status,
      404
    );
    assert.equal(
      (await getDebug(makeNextReq("/api/debug", "GET", undefined, { "x-synapse-session": opToken }))).status,
      404
    );

    // R19: SYNAPSE_DEBUG=1 AND valid Admin session -> 200
    const validDbg = await getDebug(
      makeNextReq("/api/debug", "GET", undefined, { "x-synapse-session": adminToken })
    );
    assert.equal(validDbg.status, 200);

    // R24: SYNAPSE_METRICS_TOKEN unset -> 404 (disabled by default)
    delete process.env.SYNAPSE_METRICS_TOKEN;
    assert.equal((await getMetrics(new Request("http://localhost:3000/api/metrics"))).status, 404);
    assert.equal((await middleware(makeNextReq("/api/metrics", "GET"))).status, 404);

    // R24: SYNAPSE_METRICS_TOKEN set -> 401 without token, 200 with valid Bearer token
    process.env.SYNAPSE_METRICS_TOKEN = "metrics-scrape-secret-2026-ok";
    assert.equal((await getMetrics(new Request("http://localhost:3000/api/metrics"))).status, 401);
    const validMetrics = await getMetrics(
      new Request("http://localhost:3000/api/metrics", {
        headers: { Authorization: "Bearer metrics-scrape-secret-2026-ok" },
      })
    );
    assert.equal(validMetrics.status, 200);
  });

  it("7. R21: Enrollment command helpers emit https:// only and pass SYNAPSE_JOIN_TOKEN via interactive env without exposing token in CLI args or shell history", async () => {
    assert.equal(normalizeEnrollmentHttpsOrigin("http://127.0.0.1:8081"), "https://<your-core-domain>");
    assert.equal(normalizeEnrollmentHttpsOrigin("http://core-gateway:8082"), "https://<your-core-domain>");
    assert.equal(normalizeEnrollmentHttpsOrigin("http://synapse.example.org:8081/"), "https://synapse.example.org");
    assert.equal(normalizeEnrollmentHttpsOrigin("https://synapse.example.org:8444/"), "https://synapse.example.org:8444");

    const secretJoinToken = "syn_join_top_secret_not_in_history";
    const installCmd = buildNodeInstallCommand({
      gatewayUrl: "http://synapse.example.org:8081",
      tier: "TIER_2_WORKSPACE_JAIL",
      nodeId: "edge-01",
    });
    const switchCmd = buildNodeSwitchCommand({
      gatewayUrl: "http://synapse.example.org:8081",
      tier: "TIER_2_WORKSPACE_JAIL",
      nodeId: "edge-01",
    });

    for (const cmd of [installCmd, switchCmd]) {
      assert.equal(cmd.includes("http://"), false, "Must never emit plain http://");
      assert.equal(cmd.includes("https://synapse.example.org"), true, "Must emit https:// origin");
      assert.equal(cmd.includes(secretJoinToken), false, "Must not embed literal token in shell history");
      assert.equal(cmd.includes("--token"), false, "Must not pass token via --token CLI flag");
      assert.equal(cmd.includes("SYNAPSE_JOIN_TOKEN"), true, "Must pass token via SYNAPSE_JOIN_TOKEN env var");
      assert.equal(cmd.includes("read -r -s"), true, "Must read token silently without shell history echo");
    }

    // Also verify /api/mcp synapse_create_join_token output conforms to R21
    const adminMcpKey = createMcpApiKey(projId, "R21 Admin MCP", ["read", "execute", "admin"]);
    const mcpTokRes = await postMcp(
      makeNextReq(
        "/api/mcp",
        "POST",
        {
          jsonrpc: "2.0",
          id: 77,
          project_id: projId,
          method: "tools/call",
          params: { name: "synapse_create_join_token", arguments: { tier: "TIER_2_WORKSPACE_JAIL" } },
        },
        { authorization: `Bearer ${adminMcpKey.plaintext_token}` }
      )
    );
    assert.equal(mcpTokRes.status, 200);
    const mcpTokJson = await mcpTokRes.json();
    const parsedOut = JSON.parse(mcpTokJson.result.content[0].text) as {
      token: string;
      install_command: string;
      switch_cli_command: string;
    };
    assert.ok(parsedOut.token);
    assert.equal(parsedOut.install_command.includes("http://"), false);
    assert.equal(parsedOut.install_command.includes("https://"), true);
    assert.equal(parsedOut.install_command.includes(parsedOut.token), false);
    assert.equal(parsedOut.switch_cli_command.includes("--token"), false);
    assert.equal(parsedOut.switch_cli_command.includes("SYNAPSE_JOIN_TOKEN"), true);
  });
});
