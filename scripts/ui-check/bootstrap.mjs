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
  };
}
