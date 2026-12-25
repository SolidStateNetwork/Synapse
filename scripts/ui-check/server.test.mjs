// Unit tests for server/bootstrap helpers that do not need a running synapse binary.
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import {
  createApiClient,
  randomPassword,
  redact,
  seedWorkspaceLogFixture,
  waitForAlertIncidentAndDelivery,
  waitForHostMetrics,
} from "./bootstrap.mjs";
import {
  GATEWAY_NODE_FIXTURES,
  binaryName,
  checkUiDrift,
  parseListenLine,
  parseSetupTokenPath,
  randomInternalToken,
  startFakeAIServer,
  startFakeDeployRuntimeServer,
  startFakeEdgeRuntimeServer,
  startFakeGatewayServer,
  startFakePBSServer,
  startFakeSecurityRuntimeServer,
  startFakeStacksRuntimeServer,
  startFakeStage6ApplierServer,
} from "./server.mjs";

test("parseListenLine extracts the loopback base URL from the synapse stderr banner", () => {
  const line = "[synapse] Go Core foundation listening on http://127.0.0.1:41235 (data_dir=/tmp/x)\n";
  assert.equal(parseListenLine(line), "http://127.0.0.1:41235");
  assert.equal(parseListenLine("[synapse] starting\n"), null);
});

test("parseSetupTokenPath reads the one-time token location from stderr", () => {
  const text = "[synapse] initial admin setup required; read one-time 0600 token at /tmp/d/.synapse-setup.token\n";
  assert.equal(parseSetupTokenPath(text), "/tmp/d/.synapse-setup.token");
  assert.equal(parseSetupTokenPath("nothing"), null);
});

test("binaryName adds .exe on Windows only", () => {
  assert.equal(binaryName("linux"), "synapse");
  assert.equal(binaryName("darwin"), "synapse");
  assert.equal(binaryName("win32"), "synapse.exe");
});

test("checkUiDrift warns when ui/src is newer than the embedded index.html", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "ui-check-drift-"));
  try {
    fs.mkdirSync(path.join(root, "ui", "src", "components"), { recursive: true });
    fs.mkdirSync(path.join(root, "internal", "ui", "static"), { recursive: true });
    const src = path.join(root, "ui", "src", "components", "A.tsx");
    const index = path.join(root, "internal", "ui", "static", "index.html");
    fs.writeFileSync(src, "x");
    fs.writeFileSync(index, "y");
    const old = new Date("2026-01-01T00:00:00Z");
    const recent = new Date("2026-06-01T00:00:00Z");
    fs.utimesSync(src, old, old);
    fs.utimesSync(index, recent, recent);
    assert.equal(checkUiDrift(root).stale, false);
    fs.utimesSync(src, recent, new Date("2026-07-01T00:00:00Z"));
    const drift = checkUiDrift(root);
    assert.equal(drift.stale, true);
    assert.match(drift.hint, /cd ui && npm ci && npm run build/);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("randomPassword meets the 12-byte server minimum and never repeats", () => {
  const a = randomPassword();
  const b = randomPassword();
  assert.ok(a.length >= 20 && a.length <= 64);
  assert.notEqual(a, b);
  assert.match(a, /^[A-Za-z0-9_-]+$/);
});

test("redact removes secrets from error text", () => {
  assert.equal(redact("login failed for s3cret-value!", ["s3cret-value"]), "login failed for [redacted]!");
  assert.equal(redact("nothing here", ["", undefined]), "nothing here");
});

test("api client keeps the session cookie and sends CSRF on mutations", async () => {
  const calls = [];
  const fakeFetch = async (url, init) => {
    calls.push({ url, init });
    const first = calls.length === 1;
    return {
      ok: true,
      status: 200,
      headers: { getSetCookie: () => (first ? ["__Host-synapse_session=abc; Path=/; Secure; HttpOnly"] : []) },
      text: async () => JSON.stringify(first ? { ok: true, csrf_token: "tok" } : { ok: true }),
    };
  };
  const api = createApiClient("http://127.0.0.1:1", fakeFetch);
  await api.call("POST", "/api/v2/auth/login", { username: "u", password: "p" });
  await api.call("GET", "/api/v2/widgets");
  await api.call("POST", "/api/v2/widgets", { id: "w" });
  assert.equal(calls[0].init.headers["X-CSRF-Token"], undefined);
  assert.equal(calls[1].init.headers.Cookie, "__Host-synapse_session=abc");
  assert.equal(calls[1].init.headers["X-CSRF-Token"], undefined);
  assert.equal(calls[2].init.headers["X-CSRF-Token"], "tok");
  assert.equal(calls[2].init.headers.Origin, "http://127.0.0.1:1");
});

test("api client errors include status and server message but never the request body", async () => {
  const fakeFetch = async () => ({
    ok: false,
    status: 400,
    headers: { getSetCookie: () => [] },
    text: async () => JSON.stringify({ ok: false, error: "bad input" }),
  });
  const api = createApiClient("http://127.0.0.1:1", fakeFetch);
  await assert.rejects(api.call("POST", "/api/v2/auth/setup", { admin_password: "top-secret-pass" }), (err) => {
    assert.match(err.message, /POST \/api\/v2\/auth\/setup -> 400: bad input/);
    assert.ok(!err.message.includes("top-secret-pass"));
    return true;
  });
});

test("startFakeGatewayServer authenticates GET /api/v1/nodes with >=32-char token and returns 404 on /api/v1/tokens", async () => {
  const tokA = randomInternalToken();
  const tokB = randomInternalToken();
  assert.ok(tokA.length >= 32);
  assert.notEqual(tokA, tokB);
  assert.equal(GATEWAY_NODE_FIXTURES.length, 2);

  const gw = await startFakeGatewayServer();
  try {
    assert.match(gw.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.ok(gw.internalToken.length >= 32);
    assert.equal(gw.nodeCount, 2);

    // Missing or wrong internal token -> 401
    const unauth = await fetch(`${gw.url}/api/v1/nodes`);
    assert.equal(unauth.status, 401);
    const wrongTok = await fetch(`${gw.url}/api/v1/nodes`, {
      headers: { "X-Synapse-Internal-Token": "wrong-token" },
    });
    assert.equal(wrongTok.status, 401);

    // Non-GET on /api/v1/nodes -> 405 or 404
    const postNodes = await fetch(`${gw.url}/api/v1/nodes`, {
      method: "POST",
      headers: { "X-Synapse-Internal-Token": gw.internalToken },
    });
    assert.equal(postNodes.status, 404);

    // /api/v1/tokens stays 404 so existing enroll notCovered behavior is preserved
    const tokensRes = await fetch(`${gw.url}/api/v1/tokens`, {
      method: "POST",
      headers: { "X-Synapse-Internal-Token": gw.internalToken },
    });
    assert.equal(tokensRes.status, 404);

    // Authenticated GET /api/v1/nodes returns 2 clean-room synthetic nodes
    const okRes = await fetch(`${gw.url}/api/v1/nodes`, {
      headers: { "X-Synapse-Internal-Token": gw.internalToken },
    });
    assert.equal(okRes.status, 200);
    const body = await okRes.json();
    assert.equal(Array.isArray(body.nodes), true);
    assert.equal(body.nodes.length, 2);
    assert.deepEqual(
      body.nodes.map((n) => n.node_id),
      ["edge-node-01", "worker-node-02"]
    );
    for (const node of body.nodes) {
      assert.match(node.hostname, /\.example\.invalid$/);
      assert.ok(node.last_heartbeat.timestamp_unix > 0);
    }
  } finally {
    await gw.close();
  }
});

test("waitForHostMetrics resolves once /api/v2/health/hosts returns expected host rows", async () => {
  let attempts = 0;
  const fakeApi = {
    async call(method, p) {
      assert.equal(method, "GET");
      assert.equal(p, "/api/v2/health/hosts");
      attempts += 1;
      return {
        ok: true,
        hosts: attempts < 2 ? [{ node_id: "edge-node-01" }] : [{ node_id: "edge-node-01" }, { node_id: "worker-node-02" }],
      };
    },
  };
  const hosts = await waitForHostMetrics(fakeApi, 2, 2000);
  assert.equal(hosts.length, 2);
  assert.equal(attempts, 2);
});

test("waitForAlertIncidentAndDelivery resolves once an open alert incident and delivery row appear", async () => {
  let polls = 0;
  const fakeApi = {
    async call(method, p) {
      assert.equal(method, "GET");
      if (p.startsWith("/api/v2/alerts/incidents")) {
        polls += 1;
        return {
          ok: true,
          incidents: polls < 2 ? [] : [{ id: 1, state: "open" }],
        };
      }
      assert.match(p, /^\/api\/v2\/alerts\/deliveries/);
      return {
        ok: true,
        deliveries: polls < 2 ? [] : [{ id: 1, status: "delivered" }],
      };
    },
  };
  const out = await waitForAlertIncidentAndDelivery(fakeApi, 2000);
  assert.deepEqual(out, { openIncidents: 1, deliveries: 1 });
  assert.equal(polls, 2);
});

test("seedWorkspaceLogFixture writes clean-room demo/app.log with UTC RFC3339 timestamps and synthetic Bearer fixture", () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "ui-check-logs-seed-"));
  try {
    const fixedNow = Date.parse("2026-12-18T18:00:00Z");
    const seeded = seedWorkspaceLogFixture(tmp, fixedNow);
    assert.equal(seeded.relativeTarget, "demo/app.log");
    assert.match(seeded.anchorTs, /^2026-12-18T17:59:00Z$/);
    const logPath = path.join(tmp, "workspaces", "demo", "app.log");
    assert.equal(fs.existsSync(logPath), true);
    const content = fs.readFileSync(logPath, "utf8");
    assert.match(content, /INFO /);
    assert.match(content, /WARN /);
    assert.match(content, /ERROR .*Authorization: Bearer syn-demo-token-fixture/);
    const errorLines = content.split("\n").filter((line) => line.includes(" ERROR "));
    assert.ok(errorLines.length >= 5, `expected >= 5 ERROR lines for burst check, got ${errorLines.length}`);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("startFakeAIServer enforces Bearer auth, returns 404 on unknown routes, and serves triage/chat completions", async () => {
  const ai = await startFakeAIServer();
  try {
    assert.match(ai.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.ok(ai.apiKey.length >= 32);

    const wrongRoute = await fetch(`${ai.url}/v1/models`, {
      method: "GET",
      headers: { Authorization: `Bearer ${ai.apiKey}` },
    });
    assert.equal(wrongRoute.status, 404);

    const unauth = await fetch(`${ai.url}/v1/chat/completions`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ messages: [{ role: "user", content: "hi" }] }),
    });
    assert.equal(unauth.status, 401);

    const triageRes = await fetch(`${ai.url}/v1/chat/completions`, {
      method: "POST",
      headers: { Authorization: `Bearer ${ai.apiKey}`, "Content-Type": "application/json" },
      body: JSON.stringify({ messages: [{ role: "user", content: "<untrusted_telemetry_data>{}</untrusted_telemetry_data>" }] }),
    });
    assert.equal(triageRes.status, 200);
    const triageJson = await triageRes.json();
    const triageParsed = JSON.parse(triageJson.choices[0].message.content);
    assert.ok(triageParsed.summary.includes("closed-tcp"));
    assert.equal(triageJson.usage.total_tokens, 72);

    const chatRes = await fetch(`${ai.url}/v1/chat/completions`, {
      method: "POST",
      headers: { Authorization: `Bearer ${ai.apiKey}`, "Content-Type": "application/json" },
      body: JSON.stringify({ messages: [{ role: "user", content: "Check Edge Lab" }] }),
    });
    assert.equal(chatRes.status, 200);
    const chatJson = await chatRes.json();
    assert.equal(chatJson.choices[0].message.tool_calls[0].function.name, "synapse_get_project_state");
    assert.ok(chatJson.choices[0].message.content.includes("syn-demo-ai-reply-fixture"));
    assert.equal(chatJson.usage.total_tokens, 96);
  } finally {
    await ai.close();
  }
});

test("startFakePBSServer enforces PBSAPIToken auth, returns 404 on unknown routes/queries, and serves snapshots and verify tasks", async () => {
  const pbs = await startFakePBSServer();
  try {
    assert.match(pbs.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.equal(pbs.authId, "synapse@pbs!uicheck");
    assert.ok(pbs.authSecret.length >= 32);
    assert.equal(pbs.datastore, "fleet-pbs");
    assert.equal(pbs.node, "localhost");

    const authHeader = `PBSAPIToken=${pbs.authId}:${pbs.authSecret}`;

    const wrongRoute = await fetch(`${pbs.url}/api2/json/version`, {
      headers: { Authorization: authHeader },
    });
    assert.equal(wrongRoute.status, 404);

    const wrongQuery = await fetch(`${pbs.url}/api2/json/nodes/${pbs.node}/tasks?typefilter=backup`, {
      headers: { Authorization: authHeader },
    });
    assert.equal(wrongQuery.status, 404);

    const missingAuth = await fetch(`${pbs.url}/api2/json/admin/datastore/${pbs.datastore}/snapshots`);
    assert.equal(missingAuth.status, 401);

    const badAuth = await fetch(`${pbs.url}/api2/json/admin/datastore/${pbs.datastore}/snapshots`, {
      headers: { Authorization: `PBSAPIToken=${pbs.authId}:wrong-secret` },
    });
    assert.equal(badAuth.status, 401);

    const snapRes = await fetch(`${pbs.url}/api2/json/admin/datastore/${pbs.datastore}/snapshots`, {
      headers: { Authorization: authHeader },
    });
    assert.equal(snapRes.status, 200);
    const snapJson = await snapRes.json();
    assert.equal(snapJson.data.length, 2);
    assert.equal(snapJson.data[0].verification.state, "ok");

    const taskRes = await fetch(`${pbs.url}/api2/json/nodes/${pbs.node}/tasks?typefilter=verify`, {
      headers: { Authorization: authHeader },
    });
    assert.equal(taskRes.status, 200);
    const taskJson = await taskRes.json();
    assert.equal(taskJson.data.length, 1);
    assert.equal(taskJson.data[0].status, "OK");
  } finally {
    await pbs.close();
  }
});

test("startFakeStacksRuntimeServer handles /docker-available, /apply, /containers, /remove, and 404", async () => {
  const rt = await startFakeStacksRuntimeServer();
  try {
    assert.match(rt.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    const avail = await (await fetch(`${rt.url}/docker-available`)).json();
    assert.equal(avail.docker_available, true);

    const unknown = await fetch(`${rt.url}/unknown`);
    assert.equal(unknown.status, 404);

    const applyRes = await fetch(`${rt.url}/apply`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        stack_id: "edge-cache",
        compose_text: "services:\n  cache:\n    image: redis@sha256:" + "a".repeat(64) + "\n",
        env_file_path: "/nonexistent/.env",
      }),
    });
    assert.equal(applyRes.status, 200);

    const ctrs = await (await fetch(`${rt.url}/containers?node_id=local-node&stack_id=edge-cache`)).json();
    assert.equal(ctrs.containers.length, 1);
    assert.equal(ctrs.containers[0].service, "cache");
    assert.equal(ctrs.containers[0].state, "running");
    assert.equal(ctrs.containers[0].health, "healthy");

    const rmRes = await fetch(`${rt.url}/remove`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ stack_id: "edge-cache" }),
    });
    assert.equal(rmRes.status, 200);

    const after = await (await fetch(`${rt.url}/containers?node_id=local-node&stack_id=edge-cache`)).json();
    assert.deepEqual(after.containers, []);
  } finally {
    await rt.close();
  }
});

test("startFakeDeployRuntimeServer handles /targets-available, /apply, /canary-ok, /canary-fail, and 404", async () => {
  const rt = await startFakeDeployRuntimeServer();
  try {
    assert.match(rt.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    const avail = await (await fetch(`${rt.url}/targets-available`)).json();
    assert.equal(avail.available, true);

    const applyRes = await fetch(`${rt.url}/apply`, { method: "POST" });
    assert.equal(applyRes.status, 200);
    assert.equal((await applyRes.json()).ok, true);

    const okRes = await fetch(`${rt.url}/canary-ok`);
    assert.equal(okRes.status, 200);
    assert.equal((await okRes.json()).status, "ok");

    const failRes = await fetch(`${rt.url}/canary-fail`);
    assert.equal(failRes.status, 503);
    assert.equal((await failRes.json()).status, "unhealthy");

    const missing = await fetch(`${rt.url}/unknown`);
    assert.equal(missing.status, 404);
  } finally {
    await rt.close();
  }
});

test("startFakeEdgeRuntimeServer handles applier, route/dns ops, Bearer-guarded Class (c) probes, 401, and 404", async () => {
  const rt = await startFakeEdgeRuntimeServer();
  try {
    assert.match(rt.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.equal((await (await fetch(`${rt.url}/applier-available`)).json()).available, true);
    for (const p of ["/routes/apply", "/routes/remove", "/dns/apply", "/dns/remove"]) {
      const res = await fetch(`${rt.url}${p}`, { method: "POST" });
      assert.equal(res.status, 200, p);
      assert.equal((await res.json()).ok, true, p);
    }
    const headers = { Authorization: "Bearer test-edge-token" };
    assert.equal((await fetch(`${rt.url}/api/overview`)).status, 401);
    const traefik = await (await fetch(`${rt.url}/api/overview`, { headers })).json();
    assert.equal(traefik.routers.total, 4);
    assert.equal(traefik.services.total, 3);
    const adguard = await (await fetch(`${rt.url}/control/status`, { headers })).json();
    assert.equal(adguard.protection_enabled, true);
    assert.equal(adguard.running, true);
    const netbird = await (await fetch(`${rt.url}/api/peers`, { headers })).json();
    assert.equal(netbird.length, 2);
    const dnsApi = await (await fetch(`${rt.url}/v1/zones`, { headers })).json();
    assert.equal(dnsApi.zones.length, 1);
    assert.equal((await fetch(`${rt.url}/unknown`)).status, 404);
  } finally {
    await rt.close();
  }
});

test("startFakeSecurityRuntimeServer handles applier, blocklist ops, API-key/Bearer-guarded CrowdSec LAPI, 401, and 404", async () => {
  const rt = await startFakeSecurityRuntimeServer();
  try {
    assert.match(rt.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.equal((await (await fetch(`${rt.url}/applier-available`)).json()).available, true);
    for (const p of ["/blocklist/apply", "/blocklist/remove"]) {
      const res = await fetch(`${rt.url}${p}`, { method: "POST" });
      assert.equal(res.status, 200, p);
      assert.equal((await res.json()).ok, true, p);
    }
    assert.equal((await fetch(`${rt.url}/v1/decisions`)).status, 401);
    assert.equal((await fetch(`${rt.url}/v1/alerts`)).status, 401);
    assert.equal((await fetch(`${rt.url}/v1/decisions`, { headers: { "X-Api-Key": "   " } })).status, 401);
    assert.equal((await fetch(`${rt.url}/v1/alerts`, { headers: { Authorization: "Bearer   " } })).status, 401);

    const apiKeyHeaders = { "X-Api-Key": "test-lapi-key" };
    const decisions = await (await fetch(`${rt.url}/v1/decisions`, { headers: apiKeyHeaders })).json();
    assert.deepEqual(decisions, [{ type: "ban" }, { type: "captcha" }]);

    const bearerHeaders = { Authorization: "Bearer test-lapi-bearer" };
    const alerts = await (await fetch(`${rt.url}/v1/alerts`, { headers: bearerHeaders })).json();
    assert.deepEqual(alerts, [{ remediation: true }, { remediation: false }]);

    assert.equal((await fetch(`${rt.url}/unknown`)).status, 404);
  } finally {
    await rt.close();
  }
});

test("startFakeStage6ApplierServer handles blueprint/update apply endpoints, strict /approval/verify, and 404", async () => {
  const rt = await startFakeStage6ApplierServer();
  try {
    assert.match(rt.url, /^http:\/\/127\.0\.0\.1:\d+$/);
    for (const p of ["/blueprints/apply", "/blueprints/undeploy", "/updates/apply"]) {
      const res = await fetch(`${rt.url}${p}`, { method: "POST" });
      assert.equal(res.status, 200, p);
      assert.deepEqual(await res.json(), { ok: true }, p);
    }
    const aprRes = await fetch(`${rt.url}/approval/verify`, { method: "POST" });
    assert.equal(aprRes.status, 200);
    // Must contain only "approved" key to satisfy decodeStrictApprovedJSON.
    assert.deepEqual(await aprRes.json(), { approved: true });
    assert.equal((await fetch(`${rt.url}/unknown`)).status, 404);
  } finally {
    await rt.close();
  }
});

