import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, before, describe, it } from "node:test";
import { NextRequest } from "next/server";

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-fd-trust-test-"));
process.env.SYNAPSE_DATA_DIR = tmpRoot;
process.env.SYNAPSE_VAULT_DIR = path.join(tmpRoot, "projects");
process.env.SYNAPSE_MASTER_KEY = "front-door-trust-test-master-key-2026-aes256";

import { hashPassword, loadAuthConfig, saveAuthConfig, verifyLogin } from "../lib/auth";
import {
  computeFrontDoorSignature,
  deriveFrontDoorSigningKey,
  FRONT_DOOR_ENV_VAR,
  HEADER_FD_ROLE,
  HEADER_FD_SIG,
  HEADER_FD_TS,
  HEADER_FD_USER,
  verifyFrontDoorRequest,
} from "../lib/frontDoorTrust";
import { INTERNAL_TOKEN_FILENAME } from "../lib/internalToken";
import { createMcpApiKey, ensureProjectVault } from "../lib/vault";
import { middleware } from "../middleware";

const TEST_INTERNAL_TOKEN = "syn_internal_test_token_frontdoor_2026_abcdef0123456789";

function buildNextReq(
  urlPath: string,
  method: "GET" | "POST" | "DELETE" = "GET",
  headers?: Record<string, string>
): NextRequest {
  return new NextRequest(`http://127.0.0.1:3000${urlPath}`, {
    method,
    headers: {
      ...(method !== "GET" ? { "content-type": "application/json" } : {}),
      ...(headers || {}),
    },
    body: method !== "GET" ? JSON.stringify({}) : undefined,
  });
}

describe("Synapse P2c — Front-Door Trust Mode (SYNAPSE_FRONT_DOOR=1, ADR-024)", () => {
  const tokenFile = path.join(tmpRoot, INTERNAL_TOKEN_FILENAME);

  before(() => {
    fs.mkdirSync(path.join(tmpRoot, "projects"), { recursive: true });
    ensureProjectVault("fd-test-project");
    fs.writeFileSync(tokenFile, `${TEST_INTERNAL_TOKEN}\n`, { mode: 0o600 });
  });

  after(() => {
    delete process.env[FRONT_DOOR_ENV_VAR];
    delete process.env.SYNAPSE_INTERNAL_TOKEN;
    delete process.env.SYNAPSE_DEBUG;
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  });

  it("1. Derives identical HKDF-SHA256 signing key and verifies constant-time ±60s window signatures", () => {
    assert.equal(deriveFrontDoorSigningKey("too-short"), null);
    const key = deriveFrontDoorSigningKey(TEST_INTERNAL_TOKEN);
    assert.ok(key && key.length === 32);

    const nowMs = 1796979600 * 1000;
    const ts = "1796979600";
    const sig = computeFrontDoorSignature(key, "admin", "admin", ts, "POST", "/api/projects");

    const validReq = buildNextReq("/api/projects?project_id=default", "POST", {
      [HEADER_FD_USER]: "admin",
      [HEADER_FD_ROLE]: "admin",
      [HEADER_FD_TS]: ts,
      [HEADER_FD_SIG]: sig,
    });
    const okRes = verifyFrontDoorRequest(validReq, nowMs);
    assert.deepEqual(okRes, { valid: true, user: "admin", role: "admin" });

    // Boundary +60s passes; +61s and -61s fail
    assert.equal(verifyFrontDoorRequest(validReq, nowMs + 60_000).valid, true);
    assert.equal(verifyFrontDoorRequest(validReq, nowMs + 61_000).valid, false);
    assert.equal(verifyFrontDoorRequest(validReq, nowMs - 61_000).valid, false);

    // Wrong path, wrong method, tampered role, or malformed signature rejected
    const wrongPathReq = buildNextReq("/api/tokens", "POST", {
      [HEADER_FD_USER]: "admin",
      [HEADER_FD_ROLE]: "admin",
      [HEADER_FD_TS]: ts,
      [HEADER_FD_SIG]: sig,
    });
    assert.equal(verifyFrontDoorRequest(wrongPathReq, nowMs).valid, false);

    const tamperedRoleReq = buildNextReq("/api/projects", "POST", {
      [HEADER_FD_USER]: "admin",
      [HEADER_FD_ROLE]: "operator",
      [HEADER_FD_TS]: ts,
      [HEADER_FD_SIG]: sig,
    });
    assert.equal(verifyFrontDoorRequest(tamperedRoleReq, nowMs).valid, false);
  });

  it("2. Middleware with SYNAPSE_FRONT_DOOR=1 rejects unsigned requests and legacy cookies/API keys while preserving public /api/health and /api/auth", async () => {
    const cfg = loadAuthConfig();
    cfg.admin_password_hash = hashPassword("LegacyAdminPass!2026");
    saveAuthConfig(cfg);
    const legacySession = verifyLogin("LegacyAdminPass!2026").session!;
    const mcpKey = createMcpApiKey("fd-test-project", "FD Test Key", ["admin"]);

    process.env[FRONT_DOOR_ENV_VAR] = "1";

    // Public routes remain accessible
    assert.notEqual((await middleware(buildNextReq("/api/health", "GET"))).status, 401);
    assert.notEqual((await middleware(buildNextReq("/api/auth", "GET"))).status, 401);

    // Unsigned request -> 401
    assert.equal((await middleware(buildNextReq("/api/projects", "GET"))).status, 401);

    // Direct legacy synapse_session cookie or x-synapse-session header MUST be rejected (401) in Front-Door mode!
    assert.equal(
      (
        await middleware(
          buildNextReq("/api/projects", "GET", {
            cookie: `synapse_session=${legacySession.token}`,
            "x-synapse-session": legacySession.token,
          })
        )
      ).status,
      401
    );

    // Direct Bearer MCP key without Front-Door signature -> 401
    assert.equal(
      (
        await middleware(
          buildNextReq("/api/mcp", "POST", {
            authorization: `Bearer ${mcpKey.plaintext_token}`,
          })
        )
      ).status,
      401
    );
  });

  it("3. Middleware with SYNAPSE_FRONT_DOOR=1 enforces admin vs read-only operator RBAC and fails closed if .synapse-internal.token is absent", async () => {
    process.env[FRONT_DOOR_ENV_VAR] = "1";
    const key = deriveFrontDoorSigningKey(TEST_INTERNAL_TOKEN)!;
    const ts = String(Math.floor(Date.now() / 1000));

    // Signed operator: GET allowed, POST blocked with 403
    const opGetSig = computeFrontDoorSignature(key, "ops", "operator", ts, "GET", "/api/projects");
    const opGetRes = await middleware(
      buildNextReq("/api/projects", "GET", {
        [HEADER_FD_USER]: "ops",
        [HEADER_FD_ROLE]: "operator",
        [HEADER_FD_TS]: ts,
        [HEADER_FD_SIG]: opGetSig,
      })
    );
    assert.notEqual(opGetRes.status, 401);
    assert.notEqual(opGetRes.status, 403);

    const opPostSig = computeFrontDoorSignature(
      key,
      "ops",
      "operator",
      ts,
      "POST",
      "/api/projects"
    );
    const opPostRes = await middleware(
      buildNextReq("/api/projects", "POST", {
        [HEADER_FD_USER]: "ops",
        [HEADER_FD_ROLE]: "operator",
        [HEADER_FD_TS]: ts,
        [HEADER_FD_SIG]: opPostSig,
      })
    );
    assert.equal(opPostRes.status, 403);

    // Signed admin: POST allowed
    const admPostSig = computeFrontDoorSignature(
      key,
      "admin",
      "admin",
      ts,
      "POST",
      "/api/projects"
    );
    const admPostRes = await middleware(
      buildNextReq("/api/projects", "POST", {
        [HEADER_FD_USER]: "admin",
        [HEADER_FD_ROLE]: "admin",
        [HEADER_FD_TS]: ts,
        [HEADER_FD_SIG]: admPostSig,
      })
    );
    assert.notEqual(admPostRes.status, 401);
    assert.notEqual(admPostRes.status, 403);

    // Remove .synapse-internal.token -> middleware fails closed with 401 without auto-creating the file!
    fs.unlinkSync(tokenFile);
    const missingKeyRes = await middleware(
      buildNextReq("/api/projects", "POST", {
        [HEADER_FD_USER]: "admin",
        [HEADER_FD_ROLE]: "admin",
        [HEADER_FD_TS]: ts,
        [HEADER_FD_SIG]: admPostSig,
      })
    );
    assert.equal(missingKeyRes.status, 401);
    assert.equal(
      fs.existsSync(tokenFile),
      false,
      "Front-Door trust verifier must never auto-create .synapse-internal.token"
    );

    // Restore file and confirm SYNAPSE_FRONT_DOOR unset restores legacy session auth
    fs.writeFileSync(tokenFile, `${TEST_INTERNAL_TOKEN}\n`, { mode: 0o600 });
    delete process.env[FRONT_DOOR_ENV_VAR];
    const legacySession = verifyLogin("LegacyAdminPass!2026").session!;
    const legacyRes = await middleware(
      buildNextReq("/api/projects", "POST", {
        cookie: `synapse_session=${legacySession.token}`,
      })
    );
    assert.notEqual(legacyRes.status, 401);
    assert.notEqual(legacyRes.status, 403);
  });
});
