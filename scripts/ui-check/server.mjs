// Build, start and stop the synapse binary for a spawned ui-check run; embedded UI drift warning.
import { spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

export class StartupError extends Error {}

/** Per-run >= 32-char internal token for the loopback fake core-gateway; never printed or written to reports. */
export function randomInternalToken() {
  return crypto.randomBytes(32).toString("base64url");
}

export const GATEWAY_NODE_FIXTURES = [
  {
    node_id: "edge-node-01",
    hostname: "edge-node-01.example.invalid",
    os_arch: "linux/amd64",
    online: true,
    last_heartbeat: {
      hostname: "edge-node-01.example.invalid",
      os_arch: "linux/amd64",
      cpu_percent: 21.4,
      ram_percent: 38.8,
      ram_used_bytes: 6_674_378_752,
      ram_total_bytes: 17_179_869_184,
      disk_percent: 40.5,
      disk_used_bytes: 52_183_859_200,
      disk_total_bytes: 128_849_018_880,
      services: [
        { healthy: true, container_name: "traefik-edge" },
        { healthy: true, container_name: "coredns-cache" },
        { healthy: true, container_name: "metrics-exporter" },
        { healthy: true, container_name: "" },
      ],
    },
  },
  {
    node_id: "worker-node-02",
    hostname: "worker-node-02.example.invalid",
    os_arch: "linux/arm64",
    online: false,
    last_heartbeat: {
      hostname: "worker-node-02.example.invalid",
      os_arch: "linux/arm64",
      cpu_percent: 78.6,
      ram_percent: 84.2,
      ram_used_bytes: 7_232_995_328,
      ram_total_bytes: 8_589_934_592,
      disk_percent: 71.3,
      disk_used_bytes: 48_962_627_174,
      disk_total_bytes: 68_719_476_736,
      services: [
        { healthy: true, container_name: "queue-worker" },
        { healthy: false, container_name: "batch-runner" },
        { healthy: true, container_name: "" },
      ],
    },
  },
];

function tokensMatch(expected, actual) {
  if (typeof actual !== "string" || actual.length === 0) return false;
  const a = Buffer.from(expected, "utf8");
  const b = Buffer.from(actual, "utf8");
  return a.length === b.length && crypto.timingSafeEqual(a, b);
}

/**
 * Loopback-only fake core-gateway (127.0.0.1:0) answering exclusively GET /api/v1/nodes.
 * /api/v1/tokens and all other routes return 404 so existing enroll notCovered behavior stays unchanged.
 */
export async function startFakeGatewayServer() {
  const internalToken = randomInternalToken();
  const baseUnix = Math.floor(Date.now() / 1000);
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    if (req.method !== "GET" || pathname !== "/api/v1/nodes") {
      res.writeHead(404, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: "not found" }));
      return;
    }
    const provided = req.headers["x-synapse-internal-token"];
    const headerVal = Array.isArray(provided) ? provided[0] : provided;
    if (!tokensMatch(internalToken, headerVal)) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: "unauthorized" }));
      return;
    }
    const nodes = GATEWAY_NODE_FIXTURES.map((node, idx) => ({
      ...node,
      last_heartbeat: {
        ...node.last_heartbeat,
        timestamp_unix: baseUnix - (idx + 1) * 30,
      },
    }));
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ nodes }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    internalToken,
    nodeCount: GATEWAY_NODE_FIXTURES.length,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/**
 * Loopback-only fake OpenAI-compatible LLM server (127.0.0.1:0) answering POST /v1/chat/completions.
 * Uses a per-run random Bearer API key that is never printed or persisted.
 */
export async function startFakeAIServer() {
  const apiKey = randomInternalToken();
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    if (req.method !== "POST" || pathname !== "/v1/chat/completions") {
      res.writeHead(404, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: "not found" }));
      return;
    }
    const authHeader = Array.isArray(req.headers.authorization) ? req.headers.authorization[0] : req.headers.authorization;
    const provided = typeof authHeader === "string" && authHeader.startsWith("Bearer ") ? authHeader.slice(7) : "";
    if (!tokensMatch(apiKey, provided)) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: { message: "unauthorized" } }));
      return;
    }
    let body = "";
    req.setEncoding("utf8");
    req.on("data", (chunk) => {
      body += chunk;
    });
    req.on("end", () => {
      res.writeHead(200, { "Content-Type": "application/json" });
      if (body.includes("untrusted_telemetry_data")) {
        res.end(
          JSON.stringify({
            model: "synapse-local-gpt",
            choices: [
              {
                finish_reason: "stop",
                message: {
                  content: JSON.stringify({
                    summary: "Loopback TCP probe down on closed-tcp fixture.",
                    probable_causes: ["Loopback port 9 refused TCP handshake"],
                    suggested_readonly_checks: ["systemctl status synapse.service"],
                  }),
                },
              },
            ],
            usage: { prompt_tokens: 48, completion_tokens: 24, total_tokens: 72 },
          })
        );
        return;
      }
      res.end(
        JSON.stringify({
          model: "synapse-local-gpt",
          choices: [
            {
              finish_reason: "tool_calls",
              message: {
                content: "Edge Lab status checked. Diagnostic token Authorization: Bearer syn-demo-ai-reply-fixture was scrubbed.",
                tool_calls: [
                  {
                    id: "call-fixture-1",
                    type: "function",
                    function: {
                      name: "synapse_get_project_state",
                      arguments: JSON.stringify({ project_id: "edge-lab" }),
                    },
                  },
                ],
              },
            },
          ],
          usage: { prompt_tokens: 64, completion_tokens: 32, total_tokens: 96 },
        })
      );
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    apiKey,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/**
 * Loopback-only fake Proxmox Backup Server (127.0.0.1:0) validating Authorization: PBSAPIToken=<id>:<secret>.
 * Answers snapshot list and verify task queries with deterministic synthetic fixtures; secret is never logged.
 */
export async function startFakePBSServer() {
  const authId = "synapse@pbs!uicheck";
  const authSecret = randomInternalToken();
  const datastore = "fleet-pbs";
  const node = "localhost";
  const expectedAuth = `PBSAPIToken=${authId}:${authSecret}`;
  const server = http.createServer((req, res) => {
    const parsed = new URL(req.url || "/", "http://127.0.0.1");
    const isSnapshots = req.method === "GET" && parsed.pathname === `/api2/json/admin/datastore/${datastore}/snapshots`;
    const isVerifyTasks =
      req.method === "GET" &&
      parsed.pathname === `/api2/json/nodes/${node}/tasks` &&
      parsed.searchParams.get("typefilter") === "verify";
    if (!isSnapshots && !isVerifyTasks) {
      res.writeHead(404, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: "not found" }));
      return;
    }
    const rawAuth = Array.isArray(req.headers.authorization) ? req.headers.authorization[0] : req.headers.authorization;
    if (!tokensMatch(expectedAuth, rawAuth)) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: "unauthorized" }));
      return;
    }
    res.writeHead(200, { "Content-Type": "application/json" });
    if (isSnapshots) {
      const nowUnix = Math.floor(Date.now() / 1000);
      res.end(
        JSON.stringify({
          data: [
            { "backup-time": nowUnix - 1800, verification: { state: "ok" } },
            { "backup-time": nowUnix - 3600, verification: { state: "ok" } },
          ],
        })
      );
      return;
    }
    res.end(JSON.stringify({ data: [{ status: "OK" }] }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    authId,
    authSecret,
    datastore,
    node,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

export async function startFakeStacksRuntimeServer() {
  const deployed = new Map();
  const readJson = (req) =>
    new Promise((resolve, reject) => {
      let raw = "";
      req.on("data", (chunk) => {
        raw += chunk;
        if (raw.length > 1024 * 1024) reject(new Error("request body too large"));
      });
      req.on("end", () => {
        try {
          resolve(raw.trim() ? JSON.parse(raw) : {});
        } catch (err) {
          reject(err);
        }
      });
      req.on("error", reject);
    });
  const parseServices = (composeText) => {
    const services = [];
    const lines = String(composeText || "").split(/\r?\n/);
    let inServices = false;
    let current = null;
    for (const line of lines) {
      if (/^services:\s*$/.test(line)) {
        inServices = true;
        continue;
      }
      if (!inServices) continue;
      if (/^[A-Za-z0-9_-]+:/.test(line)) break;
      const svcMatch = /^  ([A-Za-z0-9][A-Za-z0-9._-]*):\s*$/.exec(line);
      if (svcMatch) {
        current = { service: svcMatch[1], image: "app@sha256:fixture" };
        services.push(current);
        continue;
      }
      const imgMatch = /^    image:\s*(.+?)\s*$/.exec(line);
      if (imgMatch && current) current.image = imgMatch[1].replace(/^["']|["']$/g, "");
    }
    return services.length > 0 ? services : [{ service: "app", image: "app@sha256:fixture" }];
  };
  const server = http.createServer(async (req, res) => {
    const parsed = new URL(req.url || "/", "http://127.0.0.1");
    res.setHeader("Content-Type", "application/json");
    if (req.method === "GET" && parsed.pathname === "/docker-available") {
      res.writeHead(200);
      res.end(JSON.stringify({ docker_available: true }));
      return;
    }
    if (req.method === "GET" && parsed.pathname === "/containers") {
      const stackId = parsed.searchParams.get("stack_id") || "";
      const list = deployed.get(stackId) ?? [];
      res.writeHead(200);
      res.end(JSON.stringify({ containers: list }));
      return;
    }
    if (req.method === "POST" && parsed.pathname === "/apply") {
      try {
        // Never read body.env_file_path (INFO-01).
        const body = await readJson(req);
        const stackId = String(body.stack_id || "");
        const containers = parseServices(body.compose_text).map((svc, idx) => ({
          service: svc.service,
          container_id: `ctr-${stackId}-${idx + 1}`,
          image: svc.image,
          state: "running",
          health: "healthy",
          exit_code: 0,
          restart_count: 0,
        }));
        if (stackId) deployed.set(stackId, containers);
        res.writeHead(200);
        res.end(JSON.stringify({ ok: true }));
      } catch {
        res.writeHead(400);
        res.end(JSON.stringify({ ok: false, error: "invalid request" }));
      }
      return;
    }
    if (req.method === "POST" && parsed.pathname === "/remove") {
      try {
        const body = await readJson(req);
        deployed.delete(String(body.stack_id || ""));
        res.writeHead(200);
        res.end(JSON.stringify({ ok: true }));
      } catch {
        res.writeHead(400);
        res.end(JSON.stringify({ ok: false, error: "invalid request" }));
      }
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/** Loopback-only fake deploy runtime and canary probe server (127.0.0.1:0). */
export async function startFakeDeployRuntimeServer() {
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "GET" && pathname === "/targets-available") {
      res.writeHead(200);
      res.end(JSON.stringify({ available: true }));
      return;
    }
    if (req.method === "POST" && pathname === "/apply") {
      res.writeHead(200);
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.method === "GET" && pathname === "/canary-ok") {
      res.writeHead(200);
      res.end(JSON.stringify({ status: "ok" }));
      return;
    }
    if (req.method === "GET" && pathname === "/canary-fail") {
      res.writeHead(503);
      res.end(JSON.stringify({ status: "unhealthy" }));
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/** Loopback-only fake edge applier and Class (c) adapter probe server (127.0.0.1:0). */
export async function startFakeEdgeRuntimeServer() {
  const validBearer = (req) => {
    const auth = Array.isArray(req.headers.authorization) ? req.headers.authorization[0] : req.headers.authorization;
    return typeof auth === "string" && auth.startsWith("Bearer ") && auth.slice(7).trim().length > 0;
  };
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "GET" && pathname === "/applier-available") {
      res.writeHead(200);
      res.end(JSON.stringify({ available: true }));
      return;
    }
    if (req.method === "POST" && (pathname === "/routes/apply" || pathname === "/routes/remove" || pathname === "/dns/apply" || pathname === "/dns/remove")) {
      res.writeHead(200);
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.method === "GET" && (pathname === "/api/overview" || pathname === "/control/status" || pathname === "/api/peers" || pathname === "/v1/zones")) {
      if (!validBearer(req)) {
        res.writeHead(401);
        res.end(JSON.stringify({ ok: false, error: "unauthorized" }));
        return;
      }
      res.writeHead(200);
      if (pathname === "/api/overview") res.end(JSON.stringify({ routers: { total: 4 }, services: { total: 3 } }));
      else if (pathname === "/control/status") res.end(JSON.stringify({ protection_enabled: true, running: true }));
      else if (pathname === "/api/peers") res.end(JSON.stringify([{ connected: true }, { connected: true }]));
      else res.end(JSON.stringify({ zones: [{ id: "z1" }] }));
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/** Loopback-only fake security applier and CrowdSec LAPI probe server (127.0.0.1:0). */
export async function startFakeSecurityRuntimeServer() {
  const validAuth = (req) => {
    const apiKey = Array.isArray(req.headers["x-api-key"]) ? req.headers["x-api-key"][0] : req.headers["x-api-key"];
    if (typeof apiKey === "string" && apiKey.trim().length > 0) return true;
    const auth = Array.isArray(req.headers.authorization) ? req.headers.authorization[0] : req.headers.authorization;
    return typeof auth === "string" && auth.startsWith("Bearer ") && auth.slice(7).trim().length > 0;
  };
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "GET" && pathname === "/applier-available") {
      res.writeHead(200);
      res.end(JSON.stringify({ available: true }));
      return;
    }
    if (req.method === "POST" && (pathname === "/blocklist/apply" || pathname === "/blocklist/remove")) {
      res.writeHead(200);
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.method === "GET" && (pathname === "/v1/decisions" || pathname === "/v1/alerts")) {
      if (!validAuth(req)) {
        res.writeHead(401);
        res.end(JSON.stringify({ ok: false, error: "unauthorized" }));
        return;
      }
      res.writeHead(200);
      if (pathname === "/v1/decisions") res.end(JSON.stringify([{ type: "ban" }, { type: "captcha" }]));
      else res.end(JSON.stringify([{ remediation: true }, { remediation: false }]));
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/** Loopback-only fake Stage 6 applier and strict approval verifier server (127.0.0.1:0). */
export async function startFakeStage6ApplierServer() {
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "POST" && (pathname === "/blueprints/apply" || pathname === "/blueprints/undeploy" || pathname === "/updates/apply")) {
      res.writeHead(200);
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.method === "POST" && pathname === "/approval/verify") {
      res.writeHead(200);
      // decodeStrictApprovedJSON requires {"approved": <bool>} with no extra keys.
      res.end(JSON.stringify({ approved: true }));
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/**
 * Loopback-only fake Core A/B release server (127.0.0.1:0) using an ephemeral Ed25519 minisign keypair.
 * Serves /channel.json, /SHA256SUMS.txt, /SHA256SUMS.txt.minisig, /synapse-2.5.2, and /healthz.
 */
export async function startFakeCoreUpdateServer() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync("ed25519");
  const rawPub32 = publicKey.export({ type: "spki", format: "der" }).subarray(-32);
  const keyIdBytes = crypto.randomBytes(8);
  const keyIdHex = keyIdBytes.readBigUInt64LE(0).toString(16).padStart(16, "0").toUpperCase();
  const pubWire = Buffer.concat([Buffer.from("Ed"), keyIdBytes, rawPub32]).toString("base64");
  const pubKey = `untrusted comment: ui-check ephemeral key\n${pubWire}\n`;

  const goos = process.platform === "darwin" ? "darwin" : process.platform === "win32" ? "windows" : "linux";
  const goarch = process.arch === "arm64" ? "arm64" : process.arch === "x64" ? "amd64" : process.arch;
  const candidateBuf = Buffer.from('#!/bin/sh\nif [ "$1" = "--version" ]; then echo "synapse 2.5.2"; exit 0; fi\necho \'{"valid":true}\'\n', "utf8");
  const candidateSha = crypto.createHash("sha256").update(candidateBuf).digest("hex");
  const sumsBuf = Buffer.from(`${candidateSha}  synapse-2.5.2\n`, "utf8");

  const sigBytes = crypto.sign(null, sumsBuf, privateKey);
  const primaryWire = Buffer.concat([Buffer.from("Ed"), keyIdBytes, sigBytes]).toString("base64");
  const trustedComment = "version=2.5.2 channel=stable";
  const globalSig = crypto.sign(null, Buffer.concat([sigBytes, Buffer.from(trustedComment, "utf8")]), privateKey).toString("base64");
  const minisigText = [
    "untrusted comment: signature for synapse-2.5.2",
    primaryWire,
    `trusted comment: ${trustedComment}`,
    globalSig,
    "",
  ].join("\n");

  let baseUrl = "";
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    if (req.method === "GET" && pathname === "/channel.json") {
      const nowIso = new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
      const manifest = {
        schema_version: "synapse.core-update.manifest.v1",
        channel: "stable",
        generated_at: nowIso,
        releases: [
          {
            version: "2.5.2",
            published_at: nowIso,
            sums_url: `${baseUrl}/SHA256SUMS.txt`,
            sums_sig_url: `${baseUrl}/SHA256SUMS.txt.minisig`,
            artifacts: [
              {
                os: goos,
                arch: goarch,
                name: "synapse-2.5.2",
                url: `${baseUrl}/synapse-2.5.2`,
                sha256: candidateSha,
                size_bytes: candidateBuf.length,
              },
            ],
          },
        ],
      };
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(manifest));
      return;
    }
    if (req.method === "GET" && pathname === "/SHA256SUMS.txt") {
      res.writeHead(200, { "Content-Type": "text/plain; charset=utf-8" });
      res.end(sumsBuf);
      return;
    }
    if (req.method === "GET" && pathname === "/SHA256SUMS.txt.minisig") {
      res.writeHead(200, { "Content-Type": "text/plain; charset=utf-8" });
      res.end(minisigText);
      return;
    }
    if (req.method === "GET" && pathname === "/synapse-2.5.2") {
      res.writeHead(200, { "Content-Type": "application/octet-stream" });
      res.end(candidateBuf);
      return;
    }
    if (req.method === "GET" && pathname === "/healthz") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: true, status: "ok", service: "synapse-core", version: "2.5.2" }));
      return;
    }
    res.writeHead(404, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  baseUrl = `http://127.0.0.1:${server.address().port}`;
  return {
    url: baseUrl,
    manifestUrl: `${baseUrl}/channel.json`,
    healthzUrl: `${baseUrl}/healthz`,
    pubKey,
    keyIdHex,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/** Loopback-only fake Cockpit applier and strict approval verifier server (127.0.0.1:0). */
export async function startFakeCockpitRuntimeServer() {
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "POST" && pathname === "/approval/verify") {
      res.writeHead(200);
      // parseCockpitApprovedJSON requires strict single-key {"approved": <bool>}.
      res.end(JSON.stringify({ approved: true }));
      return;
    }
    if (req.method === "POST" && (pathname === "/services/apply" || pathname === "/upgrades/apply")) {
      res.writeHead(200);
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ ok: false, error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

/** Loopback-only fake LiteLLM OpenAI-compat gateway server (127.0.0.1:0) with per-run secret token. */
export async function startFakeLiteLLMServer() {
  const apiKey = `sk-litellm-uicheck-${crypto.randomBytes(12).toString("hex")}`;
  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://127.0.0.1").pathname;
    res.setHeader("Content-Type", "application/json");
    if (req.method === "GET" && pathname === "/health") {
      res.writeHead(200);
      res.end(JSON.stringify({ status: "ok" }));
      return;
    }
    if (req.method === "GET" && pathname === "/v1/models") {
      const auth = Array.isArray(req.headers.authorization) ? req.headers.authorization[0] : req.headers.authorization;
      if (auth !== `Bearer ${apiKey}`) {
        res.writeHead(401);
        res.end(JSON.stringify({ error: "unauthorized" }));
        return;
      }
      res.writeHead(200);
      res.end(JSON.stringify({ data: [{ id: "gpt-4o-mini" }, { id: "claude-sonnet" }] }));
      return;
    }
    res.writeHead(404);
    res.end(JSON.stringify({ error: "not found" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    apiKey,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

export function binaryName(platform = process.platform) {
  return platform === "win32" ? "synapse.exe" : "synapse";
}

export function parseListenLine(text) {
  const m = /listening on (https?:\/\/(?:127\.0\.0\.1|\[::1\]|localhost):\d+)/.exec(text);
  return m ? m[1] : null;
}

export function parseSetupTokenPath(text) {
  const m = /read one-time 0600 token at (\S+)/.exec(text);
  return m ? m[1] : null;
}

function run(cmd, args, opts) {
  return new Promise((resolve, reject) => {
    const child = spawn(cmd, args, { stdio: ["ignore", "pipe", "pipe"], ...opts });
    let output = "";
    child.stdout.on("data", (d) => (output += d));
    child.stderr.on("data", (d) => (output += d));
    child.on("error", reject);
    child.on("close", (code) => (code === 0 ? resolve(output) : reject(new StartupError(`${cmd} ${args.join(" ")} exited ${code}\n${output.slice(-2000)}`))));
  });
}

/** CGO_ENABLED=0 go build -o <outDir>/synapse ./cmd/synapse (binary lands outside the repository). */
export async function buildBinary(repoRoot, outDir) {
  const out = path.join(outDir, binaryName());
  await run("go", ["build", "-o", out, "./cmd/synapse"], { cwd: repoRoot, env: { ...process.env, CGO_ENABLED: "0" } });
  return out;
}

function newestMtime(dir) {
  let newest = 0;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, entry.name);
    if (entry.isDirectory()) newest = Math.max(newest, newestMtime(p));
    else newest = Math.max(newest, fs.statSync(p).mtimeMs);
  }
  return newest;
}

/** Warns (never builds) when ui/src was modified after internal/ui/static/index.html was generated. */
export function checkUiDrift(repoRoot) {
  const srcDir = path.join(repoRoot, "ui", "src");
  const index = path.join(repoRoot, "internal", "ui", "static", "index.html");
  if (!fs.existsSync(srcDir) || !fs.existsSync(index)) {
    return { stale: true, hint: "internal/ui/static/index.html or ui/src missing; run: cd ui && npm ci && npm run build" };
  }
  const stale = newestMtime(srcDir) > fs.statSync(index).mtimeMs + 1000;
  return {
    stale,
    hint: stale ? "ui/src is newer than internal/ui/static; the binary embeds the old UI. Rebuild with: cd ui && npm ci && npm run build" : "",
  };
}

export async function buildUi(repoRoot) {
  const npm = process.platform === "win32" ? "npm.cmd" : "npm";
  const cwd = path.join(repoRoot, "ui");
  await run(npm, ["ci"], { cwd, shell: process.platform === "win32" });
  await run(npm, ["run", "build"], { cwd, shell: process.platform === "win32" });
}

export function stopChild(child, timeoutMs = 5000) {
  return new Promise((resolve) => {
    if (!child || child.exitCode !== null || child.signalCode !== null) return resolve();
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
    }, timeoutMs);
    child.once("exit", () => {
      clearTimeout(timer);
      resolve();
    });
    child.kill("SIGTERM");
  });
}

/** Starts synapse on 127.0.0.1:0 and resolves once the listen banner reports the bound port. */
export function startServer({
  binary,
  dataDir,
  modules,
  gatewayControlUrl = "",
  internalToken = "",
  stacksFakeRuntimeUrl = "",
  deployFakeRuntimeUrl = "",
  edgeFakeRuntimeUrl = "",
  securityFakeRuntimeUrl = "",
  stage6FakeApplierUrl = "",
  coreUpdatePubKey = "",
  cockpitFakeRuntimeUrl = "",
  timeoutMs = 20000,
}) {
  return new Promise((resolve, reject) => {
    // An empty SYNAPSE_ENABLED_MODULES keeps the explicit --modules flag authoritative.
    const env = {
      ...process.env,
      SYNAPSE_ENABLED_MODULES: "",
      SYNAPSE_CORE_HTTP_ADDR: "",
      SYNAPSE_INTERNAL_TOKEN: internalToken || "",
      SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP: "1",
      SYNAPSE_STACKS_FAKE_RUNTIME_URL: stacksFakeRuntimeUrl || "",
      SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER: "",
      SYNAPSE_DEPLOY_FAKE_RUNTIME_URL: deployFakeRuntimeUrl || "",
      SYNAPSE_EDGE_FAKE_RUNTIME_URL: edgeFakeRuntimeUrl || "",
      SYNAPSE_EDGE_ALLOW_LOOPBACK_HTTP: edgeFakeRuntimeUrl ? "1" : "",
      SYNAPSE_SECURITY_FAKE_RUNTIME_URL: securityFakeRuntimeUrl || "",
      SYNAPSE_SECURITY_ALLOW_LOOPBACK_HTTP: securityFakeRuntimeUrl ? "1" : "",
      SYNAPSE_STAGE6_FAKE_APPLIER_URL: stage6FakeApplierUrl || "",
      SYNAPSE_STAGE6_LOCAL_MANIFEST_DIR: "",
      SYNAPSE_COREUPDATE_MINISIGN_PUB: coreUpdatePubKey || "",
      SYNAPSE_COREUPDATE_ALLOW_LOOPBACK_HTTP: coreUpdatePubKey ? "1" : "",
      SYNAPSE_COCKPIT_FAKE_RUNTIME_URL: cockpitFakeRuntimeUrl || "",
      SYNAPSE_COCKPIT_LOCAL_MANIFEST_DIR: "",
      SYNAPSE_COCKPIT_ALLOW_LOOPBACK_HTTP: cockpitFakeRuntimeUrl ? "1" : "",
    };
    const args = ["--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", modules.join(",")];
    if (gatewayControlUrl) {
      args.push("--gateway-control-url", gatewayControlUrl);
    }
    const child = spawn(binary, args, {
      env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    const scrub = (text) => {
      let out = String(text);
      if (internalToken) out = out.split(internalToken).join("[redacted]");
      if (coreUpdatePubKey) out = out.split(coreUpdatePubKey.trim()).join("[redacted]");
      return out;
    };
    let stderr = "";
    let settled = false;
    const fail = (msg) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      void stopChild(child).then(() =>
        reject(new StartupError(`${msg}\n--- synapse stderr (tail) ---\n${scrub(stderr.slice(-2000))}`))
      );
    };
    const timer = setTimeout(() => fail(`synapse did not report "listening on" within ${timeoutMs} ms`), timeoutMs);
    child.stdout.on("data", () => {});
    child.stderr.on("data", (d) => {
      stderr += d;
      const base = parseListenLine(stderr);
      if (base && !settled) {
        settled = true;
        clearTimeout(timer);
        resolve({
          base,
          child,
          setupTokenPath: parseSetupTokenPath(stderr) ?? path.join(dataDir, ".synapse-setup.token"),
          stderrTail: () => scrub(stderr.slice(-2000)),
          stop: () => stopChild(child),
        });
      }
    });
    child.on("error", (err) => fail(`cannot start ${binary}: ${err.message}`));
    child.on("exit", (code, signal) => fail(`synapse exited early (code ${code}, signal ${signal})`));
  });
}
