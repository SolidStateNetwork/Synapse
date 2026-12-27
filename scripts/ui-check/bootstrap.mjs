// First-start setup and deterministic fixture seeding over /api/v2 for a spawned ui-check run.
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

export class SeedError extends Error {}

/** 24 url-safe random characters per run (server policy: 12..256 bytes); never written to any output. */
export function randomPassword() {
  return crypto.randomBytes(18).toString("base64url");
}

export function redact(text, secrets) {
  let out = String(text);
  for (const s of secrets) if (s) out = out.split(s).join("[redacted]");
  return out;
}

const BASE32_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

/** Decodes RFC 4648 Base32 (with or without padding) into a mutable Buffer (caller must zero after use). */
export function decodeBase32(raw) {
  const clean = String(raw ?? "").toUpperCase().replace(/[ \t=]+/g, "");
  if (!clean) throw new SeedError("empty base32 TOTP seed");
  let bits = 0;
  let value = 0;
  const out = [];
  for (const ch of clean) {
    const idx = BASE32_ALPHABET.indexOf(ch);
    if (idx < 0) throw new SeedError("invalid base32 character in TOTP seed");
    value = (value << 5) | idx;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      out.push((value >>> bits) & 0xff);
    }
  }
  return Buffer.from(out);
}

/** Computes a 6-digit RFC 6238 HMAC-SHA1 TOTP code for an explicit 30-second integer step. */
export function computeTOTPAtStep(secretBase32, step) {
  if (!Number.isInteger(step) || step < 0) throw new SeedError("invalid TOTP step");
  const key = decodeBase32(secretBase32);
  try {
    const counter = Buffer.alloc(8);
    counter.writeBigUInt64BE(BigInt(step), 0);
    const mac = crypto.createHmac("sha1", key).update(counter).digest();
    const offset = mac[mac.length - 1] & 0x0f;
    const bin =
      ((mac[offset] & 0x7f) << 24) |
      ((mac[offset + 1] & 0xff) << 16) |
      ((mac[offset + 2] & 0xff) << 8) |
      (mac[offset + 3] & 0xff);
    return String(bin % 1_000_000).padStart(6, "0");
  } finally {
    key.fill(0);
  }
}

/** Minimal fetch client: keeps the __Host- session cookie and sends X-CSRF-Token + Origin on mutations. */
export function createApiClient(base, fetchImpl = fetch) {
  let cookie = "";
  let csrf = "";
  return {
    async call(method, path, body) {
      const headers = { "Content-Type": "application/json", Origin: base };
      if (cookie) headers.Cookie = cookie;
      if (csrf && method !== "GET") headers["X-CSRF-Token"] = csrf;
      const res = await fetchImpl(base + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
      const setCookies = res.headers.getSetCookie?.() ?? [];
      const session = setCookies.map((c) => c.split(";")[0]).filter((c) => c.startsWith("__Host-"));
      if (session.length) cookie = session.join("; ");
      const text = await res.text();
      let json = null;
      try {
        json = JSON.parse(text);
      } catch {
        json = null;
      }
      if (json?.csrf_token) csrf = json.csrf_token;
      if (!res.ok) throw new SeedError(`${method} ${path} -> ${res.status}: ${json?.error ?? text.slice(0, 200)}`);
      return json;
    },
    async rawCall(method, path, opts = {}) {
      const headers = { Origin: base, ...(opts.headers ?? {}) };
      if (opts.body !== undefined && !headers["Content-Type"]) {
        headers["Content-Type"] = "application/json";
      }
      if (opts.includeCookie !== false && cookie && !headers.Cookie) {
        headers.Cookie = cookie;
      }
      if (opts.includeCsrf !== false && csrf && method !== "GET" && !headers["X-CSRF-Token"]) {
        headers["X-CSRF-Token"] = csrf;
      }
      const res = await fetchImpl(base + path, {
        method,
        headers,
        body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
      });
      const text = await res.text();
      return { status: res.status, headers: res.headers, text };
    },
    base,
    fetchImpl,
  };
}

/** Local widget probe target on 127.0.0.1 (answers 200 "ok"). */
export async function startTargetServer() {
  const server = http.createServer((_req, res) => {
    res.writeHead(200, { "Content-Type": "text/plain" });
    res.end("ok");
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    url: `http://127.0.0.1:${server.address().port}/`,
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}

export async function waitForModules(api, names, timeoutMs = 20000) {
  const deadline = performance.now() + timeoutMs;
  let last = [];
  while (performance.now() < deadline) {
    const res = await api.call("GET", "/api/v2/modules");
    last = res.modules || [];
    if (names.every((n) => last.some((m) => m.name === n && m.status === "healthy"))) return last;
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new SeedError(`modules not healthy after ${timeoutMs} ms: ${last.map((m) => `${m.name}=${m.status}`).join(", ") || "none"}`);
}

/** Polls GET /api/v2/health/hosts until GatewayHostSource has persisted at least expectedCount rows. */
export async function waitForHostMetrics(api, expectedCount, timeoutMs = 15000) {
  const deadline = performance.now() + timeoutMs;
  let last = [];
  while (performance.now() < deadline) {
    const res = await api.call("GET", "/api/v2/health/hosts");
    last = res.hosts || [];
    if (last.length >= expectedCount) return last;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new SeedError(`expected >= ${expectedCount} host telemetry row(s) after ${timeoutMs} ms, got ${last.length}`);
}

/** Polls /api/v2/alerts/incidents and /api/v2/alerts/deliveries until outbox evaluation opens an incident and records a delivery. */
export async function waitForAlertIncidentAndDelivery(api, timeoutMs = 15000) {
  const deadline = performance.now() + timeoutMs;
  let openIncidents = 0;
  let deliveries = 0;
  while (performance.now() < deadline) {
    const [incRes, delRes] = await Promise.all([
      api.call("GET", "/api/v2/alerts/incidents?limit=50"),
      api.call("GET", "/api/v2/alerts/deliveries?limit=50"),
    ]);
    const incList = incRes.incidents || [];
    const delList = delRes.deliveries || [];
    openIncidents = incList.filter((inc) => inc.state === "open").length;
    deliveries = delList.length;
    if (openIncidents >= 1 && deliveries >= 1) {
      return { openIncidents, deliveries };
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new SeedError(
    `expected >= 1 open alert incident and >= 1 delivery after ${timeoutMs} ms, got open=${openIncidents}, deliveries=${deliveries}`
  );
}

/** POST /api/v2/auth/setup with the one-time token; creates admin + operator with random passwords. */
export async function bootstrapInstance({ base, setupTokenPath, fetchImpl }) {
  const setupToken = fs.readFileSync(setupTokenPath, "utf8").trim();
  const admin = { username: "admin", password: randomPassword() };
  const operator = { username: "operator", password: randomPassword() };
  const api = createApiClient(base, fetchImpl);
  try {
    await api.call("POST", "/api/v2/auth/setup", {
      setup_token: setupToken,
      admin_username: admin.username,
      admin_password: admin.password,
      operator_username: operator.username,
      operator_password: operator.password,
    });
  } catch (err) {
    throw new SeedError(redact(err.message, [setupToken, admin.password, operator.password]));
  }
  return { api, admin, operator };
}

export const WIDGET_FIXTURES = (targetUrl) => [
  { id: "local-target", title: "Local Dashboard", url: targetUrl, icon: "chart", category: "Monitoring", sort_order: 1, auth_hint: "sso", status_check: { kind: "http", timeout_ms: 1500 } },
  { id: "uptime-legacy", title: "Uptime Monitor (legacy)", url: "http://192.0.2.10:3001/", icon: "pulse", category: "Monitoring", sort_order: 2, auth_hint: "login", status_check: { kind: "http", timeout_ms: 1000 } },
  { id: "metrics-hub", title: "Metrics Hub", url: "https://metrics.invalid/", icon: "server", category: "Monitoring", sort_order: 3, auth_hint: "vpn", status_check: { kind: "api", url: "https://metrics.invalid/api/health", timeout_ms: 1000 } },
  { id: "wiki", title: "Team Wiki with a deliberately long title to test wrapping", url: "https://wiki.example.com/spaces/operations/overview", icon: "book", category: "Documentation", sort_order: 1, open_mode: "same_tab", roles: ["admin", "operator"] },
  { id: "edge-router", title: "Edge Router", url: "https://192.0.2.1/", icon: "router", category: "Network", sort_order: 1, auth_hint: "login", roles: ["admin"], status_check: { kind: "http", expected_status: 200, timeout_ms: 1000, interval_s: 30 } },
  { id: "closed-port", title: "Offline Service", url: "http://127.0.0.1:9/", icon: "server", category: "Network", sort_order: 2, roles: ["admin"], status_check: { kind: "http", timeout_ms: 1000 } },
];

export const STATUS_COMPONENTS = [
  { name: "Web Portal", sort_order: 1, source_kind: "manual", manual_state: "operational" },
  { name: "Monitoring Stack", sort_order: 2, source_kind: "widget", source_ref: "local-target" },
  { name: "Edge Network", sort_order: 3, source_kind: "widget", source_ref: "edge-router" },
  { name: "Backup Jobs", sort_order: 4, source_kind: "manual", manual_state: "degraded" },
  { name: "Mail Relay", sort_order: 5, source_kind: "manual", manual_state: "maintenance" },
  { name: "Health Probe Feed", sort_order: 6, source_kind: "health", source_ref: "probe-1" },
];

export const PROJECT_FIXTURES = [
  { id: "edge-lab", name: "Edge Lab", description: "Staging hosts behind the example.com edge" },
  { id: "observability", name: "Observability", description: "Dashboards, probes and alert routing for every node in the fleet" },
];

export const HEALTH_FIXTURES = (targetUrl) => [
  { id: "local-http", name: "Local HTTP Endpoint", kind: "http", target: targetUrl, expected_status: 200, timeout_ms: 1500, interval_s: 60, failure_threshold: 2, recovery_threshold: 1, enabled: true },
  { id: "closed-tcp", name: "Closed Loopback Port", kind: "tcp", target: "127.0.0.1:9", timeout_ms: 1000, interval_s: 60, failure_threshold: 1, recovery_threshold: 1, enabled: true },
  { id: "edge-tls", name: "Invalid TLS Upstream", kind: "tls", target: "tls.invalid:443", timeout_ms: 1000, interval_s: 60, failure_threshold: 3, recovery_threshold: 1, cert_warn_days: [14, 7, 3, 1], enabled: true },
  { id: "standby-http", name: "Paused Maintenance Target", kind: "http", target: "http://192.0.2.10:8080/healthz", expected_status: 200, timeout_ms: 1500, interval_s: 120, failure_threshold: 3, recovery_threshold: 1, enabled: false },
];

export const ALERT_RULE_FIXTURES = [
  {
    id: "health-down-critical",
    name: "Health Probe Down",
    enabled: true,
    event_types: ["health.check.down", "health.check.recovered"],
    severities: ["critical", "info"],
    channels: ["webhook"],
  },
  {
    id: "cert-expiry-warn",
    name: "TLS Certificate Expiry",
    enabled: true,
    event_types: ["health.cert.expiring"],
    severities: ["warning"],
    channels: ["webhook"],
    quiet_hours: { start: "22:00", end: "06:00", bypass_severities: ["critical"] },
  },
];

export const LOG_SAVED_QUERY_FIXTURES = [
  {
    id: "demo-workspace-errors",
    name: "Demo Workspace Errors",
    source: "workspace",
    target: "demo/app.log",
    level: "error",
    contains: "",
    limit_lines: 100,
  },
  {
    id: "synapse-unit-warnings",
    name: "Synapse Unit Warnings",
    source: "journald",
    target: "synapse.service",
    level: "warn",
    contains: "",
    limit_lines: 50,
  },
];

export const LOG_BOOKMARK_FIXTURES = (anchorTs) => [
  {
    id: "demo-incident-anchor",
    name: "Demo Incident Anchor",
    source: "workspace",
    target: "demo/app.log",
    anchor_ts: anchorTs,
    note: "First upstream gateway failure in demo workspace",
  },
];

function utcSecondIso(ms) {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");
}

/**
 * Writes a deterministic clean-room workspace log fixture at <dataDir>/workspaces/demo/app.log
 * so live queries, ScrubLine redaction, and error-burst evaluation run offline without systemd or Docker.
 */
export function seedWorkspaceLogFixture(dataDir, nowMs = Date.now()) {
  const demoDir = path.join(dataDir, "workspaces", "demo");
  fs.mkdirSync(demoDir, { recursive: true, mode: 0o700 });
  const anchorTs = utcSecondIso(nowMs - 60_000);
  const lines = [
    `${utcSecondIso(nowMs - 180_000)} INFO worker pool initialized for demo workspace`,
    `${utcSecondIso(nowMs - 150_000)} WARN slow upstream cache response (412 ms)`,
    `${anchorTs} ERROR upstream request failed with Authorization: Bearer syn-demo-token-fixture`,
    `${utcSecondIso(nowMs - 50_000)} ERROR retry 1 rejected by upstream gateway (HTTP 502)`,
    `${utcSecondIso(nowMs - 40_000)} ERROR retry 2 rejected by upstream gateway (HTTP 502)`,
    `${utcSecondIso(nowMs - 30_000)} ERROR retry 3 rejected by upstream gateway (HTTP 503)`,
    `${utcSecondIso(nowMs - 20_000)} ERROR circuit breaker opened for demo worker queue`,
    `${utcSecondIso(nowMs - 10_000)} ERROR fallback queue dropped request with Authorization: Bearer syn-demo-fallback-fixture`,
    "",
  ];
  fs.writeFileSync(path.join(demoDir, "app.log"), lines.join("\n"), { mode: 0o600 });
  return { relativeTarget: "demo/app.log", anchorTs };
}

/** Seeds every view with data; returns facts used by role checks (widgets, health, alerts, logs, ai, and backups counts). */
export async function seedInstance(
  api,
  {
    targetUrl,
    dataDir = null,
    modules = ["echo", "widgets", "status", "health", "alerts", "logs", "ai", "backup"],
    expectedHosts = 0,
    aiBaseUrl = "",
    aiApiKey = "",
    pbsBaseUrl = "",
    pbsAuthId = "",
    pbsAuthSecret = "",
    fakeDeployUrl = "",
    fakeEdgeUrl = "",
    fakeSecurityUrl = "",
    fakeStage6Url = "",
    onPanicSecrets = null,
    onStacksSecrets = null,
    onDeploySecrets = null,
    onEdgeSecrets = null,
    onSecuritySecrets = null,
    onStage6Secrets = null,
    onArchiveSecrets = null,
    coreUpdateUrl = "",
    coreUpdateManifestUrl = "",
    coreUpdatePubKey = "",
    fakeCockpitUrl = "",
    fakeLiteLLMUrl = "",
    fakeLiteLLMApiKey = "",
    operatorCreds = null,
    onReadinessSecrets = null,
    onCockpitSecrets = null,
  }
) {
  for (const p of PROJECT_FIXTURES) await api.call("POST", "/api/v2/projects", p);
  const widgets = WIDGET_FIXTURES(targetUrl);
  for (const w of widgets) await api.call("POST", "/api/v2/widgets", w);
  await api.call("POST", "/api/v2/widgets/refresh");

  const alertsEnabled = !modules || modules.includes("alerts");
  const healthEnabled = !modules || modules.includes("health");
  const logsEnabled = !modules || modules.includes("logs");
  const aiEnabled = !modules || modules.includes("ai");
  const backupEnabled = !modules || modules.includes("backup");
  const panicEnabled = !modules || modules.includes("panic");
  const stacksEnabled = !modules || modules.includes("stacks");
  const deployEnabled = !modules || modules.includes("deploy");
  const edgeEnabled = !modules || modules.includes("edge");
  const securityEnabled = !modules || modules.includes("security");
  const archiveEnabled = !modules || modules.includes("archive");
  let alertRules = 0;
  let alertSilences = 0;
  let logQueries = 0;
  let logBookmarks = 0;
  let aiProviders = 0;
  let aiBudgets = 0;
  let aiConversations = 0;
  let aiMcpKeys = 0;
  let backupPolicies = 0;
  let backupRuns = 0;
  let backupVerifyResults = 0;
  let backupDrills = 0;
  let panicStates = 0;
  let panicActions = 0;
  let panicDrills = 0;
  let panicVerifications = 0;
  let stacks = 0;
  let stackRevisions = 0;
  let stackDeployments = 0;
  let deployPipelines = 0;
  let deployReleases = 0;
  let deployCanaryChecks = 0;
  let deployRollbacks = 0;
  let edgeAdapters = 0;
  let edgeRoutes = 0;
  let edgeDnsRecords = 0;
  let edgeCertificates = 0;
  let securityLapiTargets = 0;
  let securityFimBaselines = 0;
  let securityBlocklist = 0;
  let securityFindings = 0;
  let securityOpenFindings = 0;
  let securityScores = 0;
  let archivePolicies = 0;
  let archiveRollups = 0;
  let archiveSnapshots = 0;
  let archiveReports = 0;

  // Seed write-only webhook channel + rules + non-overlapping silence BEFORE health refresh so closed-tcp triggers an open incident + delivery.
  if (alertsEnabled) {
    const webhookSecret = randomPassword();
    const webhookUrl = `${targetUrl.replace(/\/+$/, "")}/alerts-webhook`;
    try {
      await api.call("PUT", "/api/v2/alerts/channels/webhook", {
        url: webhookUrl,
        signing_secret: webhookSecret,
        timeout_ms: 2000,
      });
    } catch (err) {
      throw new SeedError(redact(err.message, [webhookSecret, webhookUrl]));
    }
    for (const rule of ALERT_RULE_FIXTURES) {
      await api.call("POST", "/api/v2/alerts/rules", rule);
    }
    const nowMs = Date.now();
    await api.call("POST", "/api/v2/alerts/silences", {
      id: "maint-standby-03",
      reason: "Planned standby node maintenance window",
      starts_at: new Date(nowMs - 10 * 60_000).toISOString(),
      ends_at: new Date(nowMs + 2 * 3600_000).toISOString(),
      matcher: { node_id: "standby-node-03" },
    });
    alertRules = ALERT_RULE_FIXTURES.length;
    alertSilences = 1;
  }

  const healthMonitors = HEALTH_FIXTURES(targetUrl);
  for (const m of healthMonitors) await api.call("POST", "/api/v2/health/monitors", m);
  if (healthEnabled) {
    await api.call("POST", "/api/v2/health/refresh");
  }

  if (alertsEnabled) {
    if (healthEnabled) {
      await waitForAlertIncidentAndDelivery(api);
    }
    await api.call("POST", "/api/v2/alerts/briefings", { window_hours: 24 });
  }

  if (logsEnabled) {
    const anchorTs = dataDir ? seedWorkspaceLogFixture(dataDir).anchorTs : utcSecondIso(Date.now() - 60_000);
    for (const q of LOG_SAVED_QUERY_FIXTURES) {
      await api.call("POST", "/api/v2/logs/queries", q);
    }
    const bookmarks = LOG_BOOKMARK_FIXTURES(anchorTs);
    for (const bm of bookmarks) {
      await api.call("POST", "/api/v2/logs/bookmarks", bm);
    }
    logQueries = LOG_SAVED_QUERY_FIXTURES.length;
    logBookmarks = bookmarks.length;
  }

  if (aiEnabled && aiBaseUrl) {
    try {
      await api.call("PUT", "/api/v2/ai/providers/local-openai", {
        kind: "openai_compat",
        base_url: `${aiBaseUrl}/v1`,
        model: "synapse-local-gpt",
        api_key: aiApiKey,
        priority: 1,
        enabled: true,
        input_cost_per_million_usd: 1.5,
        output_cost_per_million_usd: 3.0,
      });
      await api.call("PUT", "/api/v2/ai/budgets/global", {
        scope: "global",
        max_tokens_daily: 500000,
        max_cost_usd_daily: 25,
        max_requests_per_min: 120,
        enabled: true,
      });
      await api.call("POST", "/api/v2/ai/chat", {
        conversation_id: "ops-fleet-check",
        project_id: "edge-lab",
        title: "Edge Lab Readiness",
        message: "Check Edge Lab health with Authorization: Bearer syn-demo-ai-prompt-fixture",
      });
      // Discard created plaintext_key immediately so it is never stored or logged.
      await api.call("POST", "/api/v2/ai/mcp-keys", {
        label: "ops-ci-reader",
        scopes: ["read", "execute"],
      });
      aiProviders = 1;
      aiBudgets = 1;
      aiConversations = 1;
      aiMcpKeys = 1;
    } catch (err) {
      throw new SeedError(redact(err.message, [aiApiKey, aiBaseUrl]));
    }
  }

  if (backupEnabled) {
    try {
      await api.call("POST", "/api/v2/backups/policies", {
        id: "core-daily-state",
        name: "Core Daily State",
        kind: "core_archive",
        enabled: true,
        interval_s: 86400,
        drill_interval_s: 604800,
        retain_count: 7,
        include_lexicon: true,
      });
      backupPolicies += 1;
      const runRes = await api.call("POST", "/api/v2/backups/policies/core-daily-state/run");
      const runId = runRes?.run?.id;
      if (!runId) throw new SeedError("backup run response lacks run.id");
      backupRuns += 1;
      await api.call("POST", `/api/v2/backups/runs/${encodeURIComponent(runId)}/drill`);
      backupDrills += 1;
      if (pbsBaseUrl) {
        await api.call("POST", "/api/v2/backups/policies", {
          id: "pbs-fleet-verify",
          name: "Fleet PBS Verify",
          kind: "pbs_monitor",
          enabled: true,
          interval_s: 86400,
          drill_interval_s: 0,
          retain_count: 30,
          pbs_datastore: "fleet-pbs",
          pbs_node: "localhost",
          pbs_stale_hours: 26,
          pbs_timeout_ms: 5000,
          pbs_base_url: pbsBaseUrl,
          pbs_auth_id: pbsAuthId,
          pbs_auth_secret: pbsAuthSecret,
        });
        backupPolicies += 1;
        await api.call("POST", "/api/v2/backups/policies/pbs-fleet-verify/verify-pbs");
        backupVerifyResults += 1;
      }
    } catch (err) {
      throw new SeedError(redact(err.message, [pbsAuthSecret, pbsAuthId, pbsBaseUrl]));
    }
  }

  if (panicEnabled) {
    const redactions = [];
    try {
      // Wait briefly only if a 30s RFC 6238 step boundary is imminent so step-1 -> step never rolls over mid-seed.
      if (Date.now() % 30_000 > 28_200) {
        await new Promise((r) => setTimeout(r, 2_000));
      }
      const globalEnroll = await api.call("POST", "/api/v2/panic/totp/enroll", { node_id: "global" });
      const globalSecret = globalEnroll?.enrollment?.secret_base32;
      if (!globalSecret) throw new SeedError("global panic enroll response lacks secret_base32");
      redactions.push(globalSecret, globalEnroll?.enrollment?.otpauth_uri ?? "");
      const globalStep = Math.floor(Date.now() / 30_000);
      const globalActCode = computeTOTPAtStep(globalSecret, globalStep - 1);
      redactions.push(globalActCode);
      await api.call("POST", "/api/v2/panic/totp/activate", { node_id: "global", code: globalActCode });
      await api.call("POST", "/api/v2/panic/bundle/export", { node_id: "global", ttl_hours: 168 });
      const drillRes = await api.call("POST", "/api/v2/panic/drills", { node_id: "global" });
      if (drillRes?.drill?.verified !== true) throw new SeedError("seeded global break-glass drill failed verification");

      if (Date.now() % 30_000 > 28_500) {
        await new Promise((r) => setTimeout(r, 2_000));
      }
      const edgeEnroll = await api.call("POST", "/api/v2/panic/totp/enroll", { node_id: "edge-node-01" });
      const edgeSecret = edgeEnroll?.enrollment?.secret_base32;
      if (!edgeSecret) throw new SeedError("edge-node-01 panic enroll response lacks secret_base32");
      redactions.push(edgeSecret, edgeEnroll?.enrollment?.otpauth_uri ?? "");
      const edgeStep = Math.floor(Date.now() / 30_000);
      const edgeActCode = computeTOTPAtStep(edgeSecret, edgeStep - 1);
      const edgeTxCode = computeTOTPAtStep(edgeSecret, edgeStep);
      redactions.push(edgeActCode, edgeTxCode);
      await api.call("POST", "/api/v2/panic/totp/activate", { node_id: "edge-node-01", code: edgeActCode });
      await api.call("POST", "/api/v2/panic/transition", {
        node_id: "edge-node-01",
        target_level: "DEFCON_2",
        reason: "Seeded perimeter drill",
        totp_code: edgeTxCode,
      });
      onPanicSecrets?.([globalSecret, edgeSecret]);
      panicStates = 2;
      panicActions = 5;
      panicDrills = 1;
      panicVerifications = 3;
    } catch (err) {
      throw new SeedError(redact(err.message, redactions));
    }
  }

  if (stacksEnabled) {
    const cacheSecret = randomPassword();
    let rotatedWebhookToken = "";
    try {
      await api.call("POST", "/api/v2/stacks", {
        id: "edge-cache",
        project_id: "edge-lab",
        node_id: "local-node",
        name: "Edge Cache",
      });
      await api.call("PUT", "/api/v2/stacks/edge-cache/secrets", {
        key: "CACHE_AUTH_TOKEN",
        value: cacheSecret,
      });
      const rotRes = await api.call("POST", "/api/v2/stacks/edge-cache/webhook/rotate");
      rotatedWebhookToken = String(rotRes?.plaintext_token ?? "");
      if (!rotatedWebhookToken.startsWith("syn_whk_")) {
        throw new SeedError("edge-cache webhook rotate did not return syn_whk_ token");
      }
      await api.call("POST", "/api/v2/stacks/edge-cache/deploy", {
        compose: [
          "services:",
          "  cache:",
          `    image: redis@sha256:${"a".repeat(64)}`,
          "    restart: unless-stopped",
          "    environment:",
          '      CACHE_AUTH_TOKEN: "${CACHE_AUTH_TOKEN}"',
          "",
        ].join("\n"),
        autonomy_tier: "TIER_2_WORKSPACE_JAIL",
      });
      const edgeStatus = await api.call("POST", "/api/v2/stacks/edge-cache/refresh-status");
      if (edgeStatus?.status !== "deployed") {
        throw new SeedError(`edge-cache expected status deployed, got ${edgeStatus?.status}`);
      }

      await api.call("POST", "/api/v2/stacks", {
        id: "app-proxy",
        project_id: "observability",
        node_id: "local-node",
        name: "App Proxy",
      });
      await api.call("POST", "/api/v2/stacks/app-proxy/deploy", {
        compose: [
          "services:",
          "  proxy:",
          `    image: nginx@sha256:${"b".repeat(64)}`,
          "    restart: unless-stopped",
          "    ports:",
          '      - "127.0.0.1:8088:8080"',
          "",
        ].join("\n"),
        autonomy_tier: "TIER_3_SUPERVISED",
        approval_id: "apr-seed-stacks-01",
      });
      const proxyStatus = await api.call("POST", "/api/v2/stacks/app-proxy/refresh-status");
      if (proxyStatus?.status !== "deployed") {
        throw new SeedError(`app-proxy expected status deployed, got ${proxyStatus?.status}`);
      }

      onStacksSecrets?.([cacheSecret, rotatedWebhookToken]);
      stacks = 2;
      stackRevisions = 1;
      stackDeployments = 1;
    } catch (err) {
      throw new SeedError(redact(err.message, [cacheSecret, rotatedWebhookToken]));
    }
  }

  if (deployEnabled && fakeDeployUrl) {
    const edgeDeploySecret = randomPassword();
    const prodDeploySecret = randomPassword();
    try {
      await api.call("POST", "/api/v2/deploy/pipelines", {
        id: "edge-web-stage",
        project_id: "edge-lab",
        name: "Edge Web Stage",
        environment: "staging",
        strategy: "canary",
        target_nodes: ["edge-node-01"],
        canary_probe: { url: `${fakeDeployUrl}/canary-ok`, method: "GET", expected_status: 200 },
        auto_rollback: true,
      });
      const edgeRel = await api.call("POST", "/api/v2/deploy/pipelines/edge-web-stage/rollout", {
        artifact_ref: `ghcr.io/example/edge-web@sha256:${"1".repeat(64)}`,
        artifact_sha256: "1".repeat(64),
        summary: `deploy v1 token=${edgeDeploySecret}`,
      });
      const edgeSummary = String(edgeRel?.release?.summary ?? "");
      if (!edgeSummary.includes("[REDACTED_SECRET]") || edgeSummary.includes(edgeDeploySecret)) {
        throw new SeedError("edge-web-stage release summary was not scrubbed");
      }

      await api.call("POST", "/api/v2/deploy/pipelines", {
        id: "core-portal-prod",
        project_id: "observability",
        name: "Core Portal Prod",
        environment: "prod",
        strategy: "canary",
        target_nodes: ["edge-node-01", "app-node-02"],
        canary_nodes: ["edge-node-01"],
        canary_count: 1,
        canary_probe: { url: `${fakeDeployUrl}/canary-ok`, method: "GET", expected_status: 200 },
        auto_rollback: true,
      });
      const prodRel1 = await api.call("POST", "/api/v2/deploy/pipelines/core-portal-prod/rollout", {
        artifact_ref: `ghcr.io/example/core-portal@sha256:${"2".repeat(64)}`,
        artifact_sha256: "2".repeat(64),
        autonomy_tier: "TIER_3_SUPERVISED",
        approval_id: "apr-seed-deploy-01",
        summary: `deploy prod v1 token=${prodDeploySecret}`,
      });
      const prodSummary = String(prodRel1?.release?.summary ?? "");
      if (!prodSummary.includes("[REDACTED_SECRET]") || prodSummary.includes(prodDeploySecret)) {
        throw new SeedError("core-portal-prod release summary was not scrubbed");
      }
      await api.call("PATCH", "/api/v2/deploy/pipelines/core-portal-prod", {
        canary_probe: { url: `${fakeDeployUrl}/canary-fail`, method: "GET", expected_status: 200 },
      });
      await api.call("POST", "/api/v2/deploy/pipelines/core-portal-prod/rollout", {
        artifact_ref: `ghcr.io/example/core-portal@sha256:${"3".repeat(64)}`,
        artifact_sha256: "3".repeat(64),
        autonomy_tier: "TIER_3_SUPERVISED",
        approval_id: "apr-seed-deploy-02",
        summary: "deploy prod v2 canary failure drill",
      });

      onDeploySecrets?.([edgeDeploySecret, prodDeploySecret]);
      deployPipelines = 2;
      deployReleases = 2;
      deployCanaryChecks = 2;
      deployRollbacks = 1;
    } catch (err) {
      throw new SeedError(redact(err.message, [edgeDeploySecret, prodDeploySecret]));
    }
  }

  if (edgeEnabled && fakeEdgeUrl) {
    const traefikSecret = randomPassword();
    const adguardSecret = randomPassword();
    try {
      await api.call("POST", "/api/v2/edge/adapters", {
        id: "traefik-ingress",
        name: "Traefik Ingress",
        kind: "traefik",
        auth_scheme: "bearer",
        base_url: fakeEdgeUrl,
        auth_token: traefikSecret,
        enabled: true,
      });
      const traefikProbe = await api.call("POST", "/api/v2/edge/adapters/traefik-ingress/probe");
      if (!traefikProbe?.adapter?.last_reachable) {
        throw new SeedError("traefik-ingress probe did not report last_reachable=true");
      }
      await api.call("POST", "/api/v2/edge/adapters", {
        id: "adguard-resolver",
        name: "AdGuard Resolver",
        kind: "adguard",
        auth_scheme: "bearer",
        base_url: fakeEdgeUrl,
        auth_token: adguardSecret,
        enabled: true,
      });
      const adguardProbe = await api.call("POST", "/api/v2/edge/adapters/adguard-resolver/probe");
      if (!adguardProbe?.adapter?.last_reachable) {
        throw new SeedError("adguard-resolver probe did not report last_reachable=true");
      }
      await api.call("POST", "/api/v2/edge/routes", {
        route_id: "portal-edge",
        project_id: "edge-lab",
        domain: "portal.example.invalid",
        path_prefix: "/",
        upstream_service: "portal",
        upstream_port: 8080,
        tls_mode: "auto_tls",
        approval_id: "apr-seed-edge-01",
      });
      await api.call("POST", "/api/v2/edge/routes", {
        route_id: "metrics-internal",
        project_id: "observability",
        domain: "metrics.example.invalid",
        path_prefix: "/metrics",
        upstream_service: "metrics",
        upstream_port: 9090,
        tls_mode: "internal_only",
      });
      await api.call("POST", "/api/v2/edge/dns", {
        record_id: "portal-a",
        project_id: "edge-lab",
        zone: "example.invalid",
        name: "portal",
        record_type: "A",
        value: "192.0.2.10",
        ttl_seconds: 300,
        proxied: false,
      });
      await api.call("POST", "/api/v2/edge/dns", {
        record_id: "status-cname",
        project_id: "edge-lab",
        zone: "example.invalid",
        name: "status",
        record_type: "CNAME",
        value: "portal.example.invalid",
        ttl_seconds: 300,
        proxied: false,
      });
      const nowMs = Date.now();
      await api.call("POST", "/api/v2/edge/certificates", {
        id: "portal-tls",
        project_id: "edge-lab",
        domain: "portal.example.invalid",
        not_after: utcSecondIso(nowMs + 60 * 86400_000),
        auto_renew: true,
      });
      await api.call("POST", "/api/v2/edge/certificates", {
        id: "legacy-tls",
        project_id: "edge-lab",
        domain: "legacy.example.invalid",
        not_after: utcSecondIso(nowMs + 18 * 86400_000),
        auto_renew: false,
      });
      await api.call("POST", "/api/v2/edge/certificates/evaluate", { warn_days: 30, critical_days: 7 });
      onEdgeSecrets?.([traefikSecret, adguardSecret]);
      edgeAdapters = 2;
      edgeRoutes = 2;
      edgeDnsRecords = 2;
      edgeCertificates = 2;
    } catch (err) {
      throw new SeedError(redact(err.message, [traefikSecret, adguardSecret]));
    }
  }

  if (securityEnabled && fakeSecurityUrl) {
    const lapiApiKey = randomPassword();
    try {
      await api.call("POST", "/api/v2/security/lapi", {
        id: "crowdsec-local",
        name: "CrowdSec Local LAPI",
        node_id: "local-node",
        endpoint_mode: "both",
        auth_scheme: "api_key",
        base_url: fakeSecurityUrl,
        auth_token: lapiApiKey,
        enabled: true,
      });
      const probeRes = await api.call("POST", "/api/v2/security/lapi/crowdsec-local/probe");
      if (!probeRes?.target?.last_reachable) {
        throw new SeedError("crowdsec-local probe did not report last_reachable=true");
      }
      await api.call("POST", "/api/v2/security/fim", {
        id: "core-etc-baseline",
        project_id: "edge-lab",
        node_id: "local-node",
        name: "Core Etc Baseline",
        files: [
          { path: "/etc/hosts", sha256: "a".repeat(64), mode: "0644" },
          { path: "/etc/resolv.conf", sha256: "b".repeat(64), mode: "0644" },
        ],
      });
      await api.call("POST", "/api/v2/security/fim/core-etc-baseline/evaluate", {
        observed: [
          { path: "/etc/hosts", sha256: "c".repeat(64), mode: "0644" },
          { path: "/etc/resolv.conf", sha256: "b".repeat(64), mode: "0644" },
        ],
      });
      await api.call("POST", "/api/v2/security/blocklist", {
        entry_id: "bl-scanner-01",
        project_id: "edge-lab",
        node_id: "local-node",
        cidr_or_ip: "203.0.113.42",
        protocol: "tcp",
        port: 8444,
        reason: "Automated scanner burst",
        approval_id: "apr-seed-secops-01",
      });
      const nowMs = Date.now();
      await api.call("POST", "/api/v2/security/intrusion/evaluate", {
        project_id: "edge-lab",
        node_id: "local-node",
        window_seconds: 300,
        burst_threshold: 3,
        events: [
          { kind: "ssh_auth_failure", username: "root", message: "Failed SSH login from 203.0.113.42", occurred_at: utcSecondIso(nowMs - 30_000) },
          { kind: "ssh_auth_failure", username: "root", message: "Failed SSH login from 203.0.113.42", occurred_at: utcSecondIso(nowMs - 20_000) },
          { kind: "ssh_auth_failure", username: "admin", message: "Failed SSH login from 203.0.113.42", occurred_at: utcSecondIso(nowMs - 10_000) },
        ],
      });
      await api.call("POST", "/api/v2/security/scores/evaluate", {
        project_id: "edge-lab",
        node_id: "local-node",
        anti_lockout_active: true,
      });
      const findingsRes = await api.call("GET", "/api/v2/security/findings?limit=100");
      const findingsList = findingsRes?.findings || [];
      onSecuritySecrets?.([lapiApiKey]);
      securityLapiTargets = 1;
      securityFimBaselines = 1;
      securityBlocklist = 1;
      securityFindings = findingsList.length;
      securityOpenFindings = findingsList.filter((f) => f.status === "open").length;
      securityScores = 1;
    } catch (err) {
      throw new SeedError(redact(err.message, [lapiApiKey, fakeSecurityUrl]));
    }
  }

  if (archiveEnabled) {
    const archiveSecret = ["syn", "archive", "seed", randomPassword()].join("_");
    try {
      await api.call("POST", "/api/v2/archive/policies", {
        id: "pol-cpu-hourly",
        project_id: "edge-lab",
        node_id: "local-node",
        name: "Edge CPU Hourly",
        metric_kind: "cpu_pct",
        window_kind: "hourly",
        retention_days: 90,
        enabled: true,
      });
      await api.call("POST", "/api/v2/archive/policies", {
        id: "pol-avail-daily",
        project_id: "observability",
        node_id: "local-node",
        name: "Observability Availability Daily",
        metric_kind: "availability_pct",
        window_kind: "daily",
        retention_days: 365,
        enabled: true,
      });
      await api.call("POST", "/api/v2/archive/rollups/compact", {
        id: "rl-edge-cpu-01",
        project_id: "edge-lab",
        node_id: "local-node",
        policy_id: "pol-cpu-hourly",
        metric_kind: "cpu_pct",
        window_kind: "hourly",
        bucket_start: "2026-12-26T00:00:00Z",
        bucket_end: "2026-12-26T01:00:00Z",
        samples: [{ value: 18.5 }, { value: 42.0 }, { value: 76.2 }],
      });
      await api.call("POST", "/api/v2/archive/rollups/compact", {
        id: "rl-obs-avail-01",
        project_id: "observability",
        node_id: "local-node",
        policy_id: "pol-avail-daily",
        metric_kind: "availability_pct",
        window_kind: "daily",
        bucket_start: "2026-12-25T00:00:00Z",
        bucket_end: "2026-12-26T00:00:00Z",
        samples: [{ value: 99.5 }, { value: 99.9 }, { value: 100.0 }],
      });
      // Taboo internal/auth logs raw client IP in auth.setup/auth.login; seal starting at earliest archive.policy.created.
      const audRes = await api.call("GET", "/api/v2/audit?limit=500");
      const audEntries = audRes?.entries || [];
      const cleanMatches = audEntries.filter((e) => e.action === "archive.policy.created" && e.seq > 0);
      if (cleanMatches.length === 0) {
        throw new SeedError("missing archive.policy.created audit entry before snapshot seal");
      }
      const cleanFromSeq = Math.min(...cleanMatches.map((e) => e.seq));
      await api.call("POST", "/api/v2/archive/snapshots/seal", {
        snapshot_id: "snap-archive-01",
        project_id: "edge-lab",
        policy_id: "pol-cpu-hourly",
        from_seq: cleanFromSeq,
      });
      const verRes = await api.call("POST", "/api/v2/archive/snapshots/snap-archive-01/verify", {});
      if (!verRes?.verification?.valid) {
        throw new SeedError("seeded archive snapshot failed verification");
      }
      const repRes = await api.call("POST", "/api/v2/archive/reports/generate", {
        report_id: "rep-archive-q4",
        project_id: "edge-lab",
        policy_id: "pol-cpu-hourly",
        period_label: "2026-Q4",
        notes: `Quarterly review token=${archiveSecret}`,
      });
      const repMd = String(repRes?.report?.markdown ?? "");
      if (!repMd.includes("[REDACTED_SECRET]") || repMd.includes(archiveSecret)) {
        throw new SeedError("seeded archive compliance report was not scrubbed with [REDACTED_SECRET]");
      }
      const repsListRes = await api.call("GET", "/api/v2/archive/reports?limit=100");
      const totalReports = (repsListRes?.reports || []).length;
      onArchiveSecrets?.([archiveSecret]);
      archivePolicies = 2;
      archiveRollups = 2;
      archiveSnapshots = 1;
      archiveReports = Math.max(1, totalReports);
    } catch (err) {
      throw new SeedError(redact(err.message, [archiveSecret]));
    }
  }

  let stage6 = null;
  if (fakeStage6Url) {
    let rotatedWebhookSecret = "";
    try {
      await api.call("POST", "/api/v2/blueprints/health-beacon-4060/deploy", {
        project_id: "edge-lab",
        node_id: "local-node",
        port: 4060,
        bind_address: "127.0.0.1",
        cors_policy: "same-origin",
      });
      await api.call("POST", "/api/v2/playbooks", {
        id: "pb-nightly-audit",
        project_id: "edge-lab",
        name: "Nightly Audit Check",
        cron_expr: "0 3 * * *",
        enabled: true,
        steps: [
          { id: "step-note", action: "audit_note", note: "Start nightly check", on_success: "step-lex" },
          { id: "step-lex", action: "verify_lexicon", note: "Verify clean-room lexicon" },
        ],
      });
      const rot = await api.call("POST", "/api/v2/playbooks/pb-nightly-audit/webhook/rotate", {});
      rotatedWebhookSecret = rot?.secret || "";
      if (!rotatedWebhookSecret) throw new SeedError("playbook webhook rotate response lacks secret");
      await api.call("POST", "/api/v2/playbooks/pb-nightly-audit/run", {});
      await api.call("POST", "/api/v2/system-update", {
        action: "plan",
        id: "upd-edge-canary-01",
        project_id: "edge-lab",
        target_kind: "axon",
        target_version: "2.5.2",
        target_nodes: ["edge-node-01", "worker-node-02"],
        canary_node_id: "edge-node-01",
        artifact_url: "https://releases.example.com/axon-2.5.2.tar.gz",
        artifact_sha256: "a".repeat(64),
      });
      await api.call("POST", "/api/v2/projects/edge-lab/nodes", {
        node_id: "edge-node-01",
        autonomy_tier: "TIER_2_WORKSPACE_JAIL",
      });
      await api.call("POST", "/api/v2/projects/edge-lab/cartridges", {
        action: "create",
        id: "edge-cleanroom",
        content: "# Edge Cleanroom\n\nBaseline guardrails for staging hosts.\n",
      });
      await api.call("POST", "/api/v2/projects/edge-lab/cartridges", {
        action: "toggle",
        id: "edge-cleanroom",
        active: true,
      });
      await api.call("PUT", "/api/v2/projects/edge-lab/lexicon", {
        name: "Architecture.md",
        mode: "overwrite",
        content: "# Architecture\n\nClean-room topology for edge-lab.\n",
      });
      const cartsRes = await api.call("GET", "/api/v2/projects/edge-lab/cartridges");
      const lexRes = await api.call("GET", "/api/v2/projects/edge-lab/lexicon");
      onStage6Secrets?.([rotatedWebhookSecret]);
      stage6 = {
        blueprints: 1,
        playbooks: 1,
        updatePlans: 1,
        projectNodes: 1,
        customCartridges: 1,
        cartridges: (cartsRes?.cartridges || []).length,
        lexiconDocs: (lexRes?.docs || []).length,
      };
    } catch (err) {
      throw new SeedError(redact(err.message, [rotatedWebhookSecret, fakeStage6Url]));
    }
  }

  let readiness = null;
  let readinessHttpChecks = null;
  if (dataDir && coreUpdateManifestUrl) {
    const pubLine = coreUpdatePubKey.split(/\r?\n/).map((l) => l.trim()).find((l) => l && !l.startsWith("untrusted comment:")) ?? "";
    const redactions = [coreUpdatePubKey, pubLine, coreUpdateUrl, coreUpdateManifestUrl];
    try {
      const cuDir = path.join(dataDir, "core-updates");
      const slotADir = path.join(cuDir, "slots", "slot-a");
      fs.mkdirSync(slotADir, { recursive: true, mode: 0o700 });
      const slotABin = path.join(slotADir, "synapse");
      const slotABuf = Buffer.from('#!/bin/sh\necho "synapse 2.5.1"\n', "utf8");
      const slotASha = crypto.createHash("sha256").update(slotABuf).digest("hex");
      fs.writeFileSync(slotABin, slotABuf, { mode: 0o700 });
      fs.writeFileSync(path.join(cuDir, "current"), "slots/slot-a/synapse\n", { mode: 0o600 });
      const initState = {
        channel: "stable",
        active_slot: "a",
        active_version: "2.5.1",
        active_sha256: slotASha,
        pending_confirmation: false,
        updated_at: utcSecondIso(Date.now()),
      };
      fs.writeFileSync(path.join(cuDir, "update-state.json"), `${JSON.stringify(initState, null, 2)}\n`, { mode: 0o600 });

      await api.call("POST", "/api/v2/gates/evaluate", { persist: true });
      await api.call("POST", "/api/v2/core-update/check", { manifest_url: coreUpdateManifestUrl, channel: "stable" });
      await api.call("POST", "/api/v2/core-update/stage", { manifest_url: coreUpdateManifestUrl, channel: "stable" });

      const hasNoStore = (res) => (res.headers.get("cache-control") ?? "").includes("no-store");
      const isAttachmentExport = (res) =>
        res.status === 200 &&
        (res.headers.get("content-disposition") ?? "").toLowerCase().includes("attachment") &&
        res.headers.get("x-content-type-options") === "nosniff" &&
        hasNoStore(res);

      const adminCuGet = await api.rawCall("GET", "/api/v2/core-update");
      const adminGatesGet = await api.rawCall("GET", "/api/v2/gates");
      const unauthCu = await api.rawCall("GET", "/api/v2/core-update", { includeCookie: false, includeCsrf: false });
      const unauthGates = await api.rawCall("GET", "/api/v2/gates", { includeCookie: false, includeCsrf: false });
      const noCsrfGates = await api.rawCall("POST", "/api/v2/gates/evaluate", { includeCsrf: false, body: { persist: false } });
      const noCsrfCu = await api.rawCall("POST", "/api/v2/core-update/check", {
        includeCsrf: false,
        body: { manifest_url: coreUpdateManifestUrl, channel: "stable" },
      });
      const bearerCu = await api.rawCall("GET", "/api/v2/core-update", { headers: { Authorization: "Bearer ui-check-forbidden" } });
      const bearerGates = await api.rawCall("GET", "/api/v2/gates", { headers: { Authorization: "Bearer ui-check-forbidden" } });
      const invalidTransport = await api.rawCall("POST", "/api/v2/core-update/check", {
        body: { manifest_url: "http://example.invalid/channel.json", channel: "stable" },
      });
      const expJson = await api.rawCall("GET", "/api/v2/gates/export?format=json");
      const expMd = await api.rawCall("GET", "/api/v2/gates/export?format=markdown");

      let operatorOk = true;
      let opStatuses = {};
      if (operatorCreds && api.base) {
        const opApi = createApiClient(api.base, api.fetchImpl);
        await opApi.call("POST", "/api/v2/auth/login", { username: operatorCreds.username, password: operatorCreds.password });
        const opCuGet = await opApi.rawCall("GET", "/api/v2/core-update");
        const opGatesGet = await opApi.rawCall("GET", "/api/v2/gates");
        const opExpJson = await opApi.rawCall("GET", "/api/v2/gates/export?format=json");
        const opExpMd = await opApi.rawCall("GET", "/api/v2/gates/export?format=markdown");
        const opCheck = await opApi.rawCall("POST", "/api/v2/core-update/check", { body: { manifest_url: coreUpdateManifestUrl, channel: "stable" } });
        const opStage = await opApi.rawCall("POST", "/api/v2/core-update/stage", { body: { manifest_url: coreUpdateManifestUrl, channel: "stable" } });
        const opApply = await opApi.rawCall("POST", "/api/v2/core-update/apply", { body: {} });
        const opConfirm = await opApi.rawCall("POST", "/api/v2/core-update/confirm", { body: {} });
        const opRollback = await opApi.rawCall("POST", "/api/v2/core-update/rollback", { body: {} });
        const opEval = await opApi.rawCall("POST", "/api/v2/gates/evaluate", { body: { persist: false } });
        opStatuses = {
          cuGet: opCuGet.status,
          gatesGet: opGatesGet.status,
          expJson: opExpJson.status,
          expMd: opExpMd.status,
          check: opCheck.status,
          stage: opStage.status,
          apply: opApply.status,
          confirm: opConfirm.status,
          rollback: opRollback.status,
          eval: opEval.status,
        };
        operatorOk =
          opCuGet.status === 200 &&
          hasNoStore(opCuGet) &&
          opGatesGet.status === 200 &&
          hasNoStore(opGatesGet) &&
          isAttachmentExport(opExpJson) &&
          isAttachmentExport(opExpMd) &&
          opCheck.status === 403 &&
          opStage.status === 403 &&
          opApply.status === 403 &&
          opConfirm.status === 403 &&
          opRollback.status === 403 &&
          opEval.status === 403;
      }
      const statusNoStoreOk = adminCuGet.status === 200 && hasNoStore(adminCuGet) && adminGatesGet.status === 200 && hasNoStore(adminGatesGet);
      const expJsonOk = isAttachmentExport(expJson);
      const expMdOk = isAttachmentExport(expMd);
      const invalid422Ok = invalidTransport.status === 422;
      readinessHttpChecks = {
        ok:
          statusNoStoreOk &&
          unauthCu.status === 401 &&
          unauthGates.status === 401 &&
          noCsrfGates.status === 403 &&
          noCsrfCu.status === 403 &&
          bearerCu.status === 401 &&
          bearerGates.status === 401 &&
          invalid422Ok &&
          expJsonOk &&
          expMdOk &&
          operatorOk,
        statusNoStoreOk,
        unauthCu: unauthCu.status,
        unauthGates: unauthGates.status,
        noCsrfGates: noCsrfGates.status,
        noCsrfCu: noCsrfCu.status,
        bearerCu: bearerCu.status,
        bearerGates: bearerGates.status,
        invalidTransport: invalidTransport.status,
        expJsonOk,
        expMdOk,
        operatorOk,
        opStatuses,
      };
      readiness = { seeded: true, httpChecksOk: readinessHttpChecks.ok };
      onReadinessSecrets?.([coreUpdatePubKey, pubLine, coreUpdateManifestUrl, coreUpdateUrl].filter(Boolean));
    } catch (err) {
      throw new SeedError(redact(err.message, redactions));
    }
  }

  let cockpitServices = 0;
  let cockpitUpgrades = 0;
  let cockpitGateways = 0;
  let cockpitExports = 0;
  let cockpitHttpChecks = null;
  if (fakeLiteLLMUrl && fakeLiteLLMApiKey) {
    const redactions = [fakeLiteLLMApiKey, fakeLiteLLMUrl, fakeCockpitUrl].filter(Boolean);
    try {
      const sshdRes = await api.call("POST", "/api/v2/cockpit/services", {
        project_id: "default",
        node_id: "edge-node-01",
        unit_name: "sshd.service",
        display_name: "OpenSSH Daemon",
      });
      if (!sshdRes?.service?.life_support) {
        throw new SeedError("sshd.service must be server-marked life_support=true");
      }
      const nginxRes = await api.call("POST", "/api/v2/cockpit/services", {
        project_id: "default",
        node_id: "edge-node-01",
        unit_name: "nginx.service",
        display_name: "Edge Nginx Proxy",
      });
      const nginxId = nginxRes?.service?.id;
      if (!nginxId) throw new SeedError("nginx.service response lacks service.id");
      if (fakeCockpitUrl) {
        const reloadRes = await api.call("POST", `/api/v2/cockpit/services/${encodeURIComponent(nginxId)}/action`, {
          action: "reload",
        });
        if (!String(reloadRes?.result?.checkpoint_id ?? "").startsWith("chk-")) {
          throw new SeedError("nginx reload did not record an ADR-004 chk- checkpoint");
        }
      }
      cockpitServices = 2;

      const upgRes = await api.call("POST", "/api/v2/cockpit/upgrades", {
        project_id: "default",
        node_id: "edge-node-01",
        mode: "security_only",
        reboot_policy: "never",
        packages: ["nginx", "openssl"],
      });
      if (!upgRes?.upgrade?.id) throw new SeedError("upgrade create response lacks upgrade.id");
      cockpitUpgrades = 1;

      const gwRes = await api.call("POST", "/api/v2/cockpit/gateways", {
        kind: "litellm",
        display_name: "Local LiteLLM Proxy",
        base_url: fakeLiteLLMUrl,
        api_key: fakeLiteLLMApiKey,
        allow_loopback_http: true,
      });
      const gwId = gwRes?.gateway?.id;
      if (!gwId) throw new SeedError("gateway create response lacks gateway.id");
      const probeRes = await api.call("POST", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}/probe`, {});
      if (!probeRes?.result?.reachable || probeRes?.result?.model_count !== 2) {
        throw new SeedError(`LiteLLM probe unexpected result: ${JSON.stringify(probeRes?.result ?? null)}`);
      }
      const disableGw = await api.rawCall("PATCH", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}`, {
        body: { enabled: false },
      });
      const disabledProbe = await api.rawCall("POST", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}/probe`, {});
      const reenableGw = await api.rawCall("PATCH", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}`, {
        body: { enabled: true },
      });
      if (reenableGw.status !== 200) {
        throw new SeedError(`gateway re-enable PATCH returned unexpected HTTP ${reenableGw.status}`);
      }
      const parseJsonSafe = (text) => {
        try {
          return JSON.parse(text);
        } catch {
          return null;
        }
      };
      const disableBody = disableGw.status === 200 ? parseJsonSafe(disableGw.text) : null;
      const reenableBody = parseJsonSafe(reenableGw.text);
      const patchLeakFree =
        !disableGw.text.includes(fakeLiteLLMApiKey) &&
        !disableGw.text.includes(fakeLiteLLMUrl) &&
        !reenableGw.text.includes(fakeLiteLLMApiKey) &&
        !reenableGw.text.includes(fakeLiteLLMUrl);
      const reprobeRes = await api.call("POST", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}/probe`, {});
      const toggleRoundTripOk =
        disableGw.status === 200 &&
        disableBody?.gateway?.enabled === false &&
        disableBody?.gateway?.has_api_key === true &&
        disabledProbe.status === 422 &&
        reenableGw.status === 200 &&
        reenableBody?.gateway?.enabled === true &&
        reenableBody?.gateway?.has_api_key === true &&
        patchLeakFree &&
        reprobeRes?.result?.reachable === true &&
        reprobeRes?.result?.model_count === 2;
      cockpitGateways = 1;

      const nowMs = Date.now();
      const expStart = utcSecondIso(nowMs - 24 * 3600_000);
      const expEnd = utcSecondIso(nowMs + 3600_000);
      const expRes = await api.call("POST", "/api/v2/usage-export", {
        tenant_id: "default",
        period_start: expStart,
        period_end: expEnd,
        format: "json",
      });
      if (!expRes?.export?.id || !expRes?.content_hash) {
        throw new SeedError("usage export response lacks export.id or content_hash");
      }
      cockpitExports = 1;

      const hasNoStore = (res) => /no-store/i.test(res.headers.get("cache-control") ?? "");
      const hasNosniff = (res) => /nosniff/i.test(res.headers.get("x-content-type-options") ?? "");
      const adminOverview = await api.rawCall("GET", "/api/v2/cockpit");
      const adminChart = await api.rawCall("GET", "/api/v2/cockpit/charts?metric=cpu_percent&window=24h");
      const dlPath = `/api/v2/usage-export/download?tenant_id=default&period_start=${encodeURIComponent(expStart)}&period_end=${encodeURIComponent(expEnd)}`;
      const adminDlJson = await api.rawCall("GET", `${dlPath}&format=json`);
      const unauthGet = await api.rawCall("GET", "/api/v2/cockpit", { includeCookie: false });
      const bearerGet = await api.rawCall("GET", "/api/v2/cockpit", {
        includeCookie: false,
        headers: { Authorization: "Bearer forged-cockpit-token" },
      });
      const noCsrfPost = await api.rawCall("POST", "/api/v2/cockpit/services", {
        includeCsrf: false,
        body: { project_id: "default", node_id: "edge-node-01", unit_name: "caddy.service", display_name: "NoCSRF" },
      });
      const noCsrfPatch = await api.rawCall("PATCH", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}`, {
        includeCsrf: false,
        body: { enabled: true },
      });
      const sshdId = sshdRes?.service?.id;
      if (!sshdId) throw new SeedError("sshd.service response lacks service.id");
      const antiLockout = await api.rawCall("POST", `/api/v2/cockpit/services/${encodeURIComponent(sshdId)}/action`, {
        body: { action: "restart", approval_id: "apr-bypass-attempt" },
      });
      const invalidTransport = await api.rawCall("POST", "/api/v2/cockpit/gateways", {
        body: {
          kind: "litellm",
          display_name: "Bad HTTP Remote",
          base_url: "http://198.51.100.10:4000",
          allow_loopback_http: false,
        },
      });
      let operatorOk = true;
      if (operatorCreds) {
        const opApi = createApiClient(api.base, api.fetchImpl);
        await opApi.call("POST", "/api/v2/auth/login", {
          username: operatorCreds.username,
          password: operatorCreds.password,
        });
        const opOverview = await opApi.rawCall("GET", "/api/v2/cockpit");
        const opChart = await opApi.rawCall("GET", "/api/v2/cockpit/charts?metric=cpu_percent&window=24h");
        const opExports = await opApi.rawCall("GET", "/api/v2/usage-export");
        const opDlJson = await opApi.rawCall("GET", `${dlPath}&format=json`);
        const opDlCsv = await opApi.rawCall("GET", `${dlPath}&format=csv`);
        const opPostSvc = await opApi.rawCall("POST", "/api/v2/cockpit/services", {
          body: { project_id: "default", node_id: "edge-node-01", unit_name: "caddy.service", display_name: "Op" },
        });
        const opPostUpg = await opApi.rawCall("POST", "/api/v2/cockpit/upgrades", {
          body: { project_id: "default", node_id: "edge-node-01", mode: "security_only", reboot_policy: "never", packages: ["curl"] },
        });
        const opPostGw = await opApi.rawCall("POST", "/api/v2/cockpit/gateways", {
          body: { kind: "litellm", display_name: "OpGw", base_url: fakeLiteLLMUrl, allow_loopback_http: true },
        });
        const opPostExp = await opApi.rawCall("POST", "/api/v2/usage-export", {
          body: { tenant_id: "default", period_start: expStart, period_end: expEnd, format: "json" },
        });
        const opSvcAction = await opApi.rawCall("POST", `/api/v2/cockpit/services/${encodeURIComponent(nginxId)}/action`, {
          body: { action: "reload" },
        });
        const opUpgApply = await opApi.rawCall("POST", `/api/v2/cockpit/upgrades/${encodeURIComponent(upgRes.upgrade.id)}/apply`, {
          body: { approval_id: "apr-op-blocked" },
        });
        const opPatchGw = await opApi.rawCall("PATCH", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}`, {
          body: { enabled: false },
        });
        const opGwProbe = await opApi.rawCall("POST", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}/probe`, {});
        const opDelSvc = await opApi.rawCall("DELETE", `/api/v2/cockpit/services/${encodeURIComponent(nginxId)}`);
        const opDelUpg = await opApi.rawCall("DELETE", `/api/v2/cockpit/upgrades/${encodeURIComponent(upgRes.upgrade.id)}`);
        const opDelGw = await opApi.rawCall("DELETE", `/api/v2/cockpit/gateways/${encodeURIComponent(gwId)}`);
        const sha256Hex = (body) => crypto.createHash("sha256").update(body, "utf8").digest("hex");
        const adminJsonSha = adminDlJson.headers.get("x-synapse-content-sha256") ?? "";
        const opJsonSha = opDlJson.headers.get("x-synapse-content-sha256") ?? "";
        const opCsvSha = opDlCsv.headers.get("x-synapse-content-sha256") ?? "";
        const shaOk =
          adminJsonSha === expRes.content_hash &&
          sha256Hex(adminDlJson.text) === adminJsonSha &&
          opJsonSha === expRes.content_hash &&
          sha256Hex(opDlJson.text) === opJsonSha &&
          /^[0-9a-f]{64}$/.test(opCsvSha) &&
          sha256Hex(opDlCsv.text) === opCsvSha;
        operatorOk =
          opOverview.status === 200 && hasNoStore(opOverview) &&
          opChart.status === 200 && hasNoStore(opChart) &&
          opExports.status === 200 && hasNoStore(opExports) &&
          opDlJson.status === 200 && hasNoStore(opDlJson) && hasNosniff(opDlJson) &&
          opDlCsv.status === 200 && hasNoStore(opDlCsv) && hasNosniff(opDlCsv) &&
          shaOk &&
          opPostSvc.status === 403 && opPostUpg.status === 403 && opPostGw.status === 403 && opPostExp.status === 403 &&
          opSvcAction.status === 403 && opUpgApply.status === 403 && opPatchGw.status === 403 && opGwProbe.status === 403 &&
          opDelSvc.status === 403 && opDelUpg.status === 403 && opDelGw.status === 403;
      }
      cockpitHttpChecks = {
        ok:
          toggleRoundTripOk &&
          adminOverview.status === 200 && hasNoStore(adminOverview) &&
          adminChart.status === 200 && hasNoStore(adminChart) &&
          adminDlJson.status === 200 && hasNoStore(adminDlJson) && hasNosniff(adminDlJson) && Boolean(adminDlJson.headers.get("x-synapse-content-sha256")) &&
          unauthGet.status === 401 &&
          bearerGet.status === 401 &&
          noCsrfPost.status === 403 &&
          noCsrfPatch.status === 403 &&
          antiLockout.status === 422 &&
          invalidTransport.status === 400 &&
          operatorOk,
        antiLockout: antiLockout.status,
        invalidTransport: invalidTransport.status,
        toggleRoundTripOk,
        operatorOk,
      };
      onCockpitSecrets?.([fakeLiteLLMApiKey, fakeLiteLLMUrl]);
    } catch (err) {
      throw new SeedError(redact(err.message, redactions));
    }
  }

  await api.call("POST", "/api/v2/status/pages", { slug: "operations", title: "Operations Status" });
  for (const c of STATUS_COMPONENTS) await api.call("POST", "/api/v2/status/pages/operations/components", c);
  await api.call("POST", "/api/v2/status/pages/operations/incidents", {
    title: "Backup window overrun",
    body: "Nightly backups are taking longer than usual. We are investigating the storage throughput.",
    severity: "minor",
  });
  const resolved = await api.call("POST", "/api/v2/status/pages/operations/incidents", {
    title: "Mail relay maintenance",
    body: "Planned maintenance of the outbound mail relay.",
    severity: "maintenance",
  });
  const resolvedId = resolved?.incident?.id;
  if (!resolvedId) throw new SeedError("incident create response lacks incident.id");
  await api.call("PATCH", `/api/v2/status/pages/operations/incidents/${encodeURIComponent(resolvedId)}`, { state: "resolved" });
  await api.call("POST", "/api/v2/status/pages", { slug: "customer-portal", title: "Customer Portal" });

  const adminOnly = widgets.filter((w) => w.roles && !w.roles.includes("operator")).length;
  const healthHosts = healthEnabled ? expectedHosts : 0;
  return {
    widgets: widgets.length,
    adminOnlyWidgets: adminOnly,
    healthMonitors: healthMonitors.length,
    healthHosts,
    alertRules,
    alertSilences,
    logQueries,
    logBookmarks,
    aiProviders,
    aiBudgets,
    aiConversations,
    aiMcpKeys,
    backupPolicies,
    backupRuns,
    backupVerifyResults,
    backupDrills,
    panicStates,
    panicActions,
    panicDrills,
    panicVerifications,
    stacks,
    stackRevisions,
    stackDeployments,
    deployPipelines,
    deployReleases,
    deployCanaryChecks,
    deployRollbacks,
    edgeAdapters,
    edgeRoutes,
    edgeDnsRecords,
    edgeCertificates,
    securityLapiTargets,
    securityFimBaselines,
    securityBlocklist,
    securityFindings,
    securityOpenFindings,
    securityScores,
    archivePolicies,
    archiveRollups,
    archiveSnapshots,
    archiveReports,
    stage6,
    readiness,
    readinessHttpChecks,
    cockpitServices,
    cockpitUpgrades,
    cockpitGateways,
    cockpitExports,
    cockpitHttpChecks,
  };
}
