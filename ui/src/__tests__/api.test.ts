import test from "node:test";
import assert from "node:assert/strict";
import {
  API_V2_BASE,
  ApiV2Error,
  CSRF_HEADER,
  type HealthHostMetricsResponse,
  type HealthHostsResponse,
  assertApiV2Path,
  badgeClassForHostOnline,
  badgeClassForState,
  badgeClassForStatus,
  isAIBudgetExceededError,
  isAIRateLimitError,
  isModuleNotRunningError,
  requestApiV2,
} from "../api.ts";
import {
  createAIConversation,
  createAIMCPKey,
  deleteAIBudget,
  deleteAIConversation,
  deleteAIProvider,
  listAIBudgets,
  listAIConversations,
  listAIMCPKeys,
  listAIMessages,
  listAIProviders,
  listAIUsage,
  putAIBudget,
  putAIProvider,
  revokeAIMCPKey,
  sendAIChat,
} from "../aiApi.ts";
import {
  createLogBookmark,
  createLogSavedQuery,
  deleteLogBookmark,
  deleteLogSavedQuery,
  detectLogsBurst,
  listLogBookmarks,
  listLogSavedQueries,
  runLogsQuery,
  updateLogSavedQuery,
} from "../logsApi.ts";

test("assertApiV2Path scopes every UI call strictly under /api/v2", () => {
  assert.equal(assertApiV2Path("/auth/status"), `${API_V2_BASE}/auth/status`);
  assert.equal(assertApiV2Path("modules"), `${API_V2_BASE}/modules`);
  assert.equal(assertApiV2Path("/api/v2/nodes"), "/api/v2/nodes");
});

test("requestApiV2 attaches same-origin credentials and X-CSRF-Token on POST", async () => {
  let capturedUrl = "";
  let capturedInit: RequestInit | undefined;

  const mockFetch = async (url: string, init?: RequestInit): Promise<Response> => {
    capturedUrl = url;
    capturedInit = init;
    return new Response(JSON.stringify({ ok: true, value: 42 }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  const out = await requestApiV2<{ ok: boolean; value: number }>("/modules", {
    method: "POST",
    csrfToken: "csrf-tok-abc",
    body: { name: "echo", action: "restart" },
    fetchImpl: mockFetch,
  });

  assert.equal(out.value, 42);
  assert.equal(capturedUrl, "/api/v2/modules");
  assert.equal(capturedInit?.credentials, "same-origin");
  assert.equal(capturedInit?.method, "POST");
  const hdrs = capturedInit?.headers as Record<string, string>;
  assert.equal(hdrs[CSRF_HEADER], "csrf-tok-abc");
  assert.equal(hdrs["Content-Type"], "application/json");
});

test("requestApiV2 surfaces structured API errors, non-JSON HTTP failures, and network errors", async () => {
  await assert.rejects(
    () =>
      requestApiV2("/audit", {
        fetchImpl: async () =>
          new Response(JSON.stringify({ ok: false, error: "insufficient role permissions" }), {
            status: 403,
          }),
      }),
    (err: unknown) =>
      err instanceof ApiV2Error &&
      err.status === 403 &&
      err.isNetworkError === false &&
      /insufficient role permissions/.test(err.message)
  );

  await assert.rejects(
    () =>
      requestApiV2("/jobs", {
        fetchImpl: async () => new Response("bad gateway", { status: 502 }),
      }),
    (err: unknown) => err instanceof ApiV2Error && err.status === 502 && /HTTP 502/.test(err.message)
  );

  await assert.rejects(
    () =>
      requestApiV2("/nodes", {
        fetchImpl: async () => {
          throw new TypeError("Failed to fetch");
        },
      }),
    (err: unknown) =>
      err instanceof ApiV2Error && err.status === 0 && err.isNetworkError === true
  );
});

test("badgeClassForStatus maps health, circuit, and job states accurately", () => {
  assert.equal(badgeClassForStatus("healthy"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForStatus("degraded"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForStatus("circuit_open"), "syn-badge syn-badge-err");
});

test("requestApiV2 sends DELETE with X-CSRF-Token and supports JSON array bodies for imports", async () => {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const mockFetch = async (url: string, init?: RequestInit): Promise<Response> => {
    calls.push({ url, init });
    return new Response(JSON.stringify({ ok: true }), { status: 200 });
  };

  await requestApiV2<{ ok: boolean }>("/widgets/grafana", {
    method: "DELETE",
    csrfToken: "csrf-del",
    fetchImpl: mockFetch,
  });
  const delHeaders = calls[0].init?.headers as Record<string, string>;
  assert.equal(calls[0].url, "/api/v2/widgets/grafana");
  assert.equal(calls[0].init?.method, "DELETE");
  assert.equal(delHeaders[CSRF_HEADER], "csrf-del");
  assert.equal(delHeaders["Content-Type"], undefined);
  assert.equal(calls[0].init?.body, undefined);

  await requestApiV2<{ ok: boolean }>("/widgets/import", {
    method: "POST",
    csrfToken: "csrf-imp",
    body: [{ id: "a1", title: "A", url: "https://a.example.com" }],
    fetchImpl: mockFetch,
  });
  assert.equal(calls[1].init?.body, JSON.stringify([{ id: "a1", title: "A", url: "https://a.example.com" }]));

  // GET never carries the CSRF header even if a token is supplied.
  await requestApiV2<{ ok: boolean }>("/widgets", { csrfToken: "csrf-get", fetchImpl: mockFetch });
  const getHeaders = calls[2].init?.headers as Record<string, string>;
  assert.equal(getHeaders[CSRF_HEADER], undefined);

  // PUT carries X-CSRF-Token and JSON body for write-only channel configuration.
  await requestApiV2<{ ok: boolean }>("/alerts/channels/webhook", {
    method: "PUT",
    csrfToken: "csrf-put",
    body: { url: "http://127.0.0.1:9090/hook", timeout_ms: 2000 },
    fetchImpl: mockFetch,
  });
  const putHeaders = calls[3].init?.headers as Record<string, string>;
  assert.equal(calls[3].url, "/api/v2/alerts/channels/webhook");
  assert.equal(calls[3].init?.method, "PUT");
  assert.equal(putHeaders[CSRF_HEADER], "csrf-put");
  assert.equal(putHeaders["Content-Type"], "application/json");
});

test("badgeClassForState maps widget, status, and health states without relying on color alone", () => {
  assert.equal(badgeClassForState("up"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForState("online"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForState("operational"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForState("degraded"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForState("maintenance"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForState("partial_outage"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForState("down"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForState("offline"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForState("major_outage"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForState("unknown"), "syn-badge");
  assert.equal(badgeClassForState("anything-else"), "syn-badge");
});

test("isModuleNotRunningError only matches 503 shadow-module unavailable API errors", () => {
  assert.equal(
    isModuleNotRunningError(new ApiV2Error("x", { status: 503, serverError: "status module not running" })),
    true
  );
  assert.equal(
    isModuleNotRunningError(new ApiV2Error("x", { status: 503, serverError: "health module unavailable" })),
    true
  );
  assert.equal(
    isModuleNotRunningError(new ApiV2Error("x", { status: 503, serverError: "alerts module unavailable" })),
    true
  );
  assert.equal(
    isModuleNotRunningError(new ApiV2Error("x", { status: 503, serverError: "status service is not configured" })),
    false
  );
  assert.equal(isModuleNotRunningError(new ApiV2Error("x", { status: 500, serverError: "module not running" })), false);
  assert.equal(isModuleNotRunningError(new Error("module not running")), false);
});

test("badgeClassForHostOnline and typed /health/hosts* responses match shadow contract", async () => {
  assert.equal(badgeClassForHostOnline(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForHostOnline(false), "syn-badge syn-badge-err");

  const sampleHost = {
    id: 1,
    node_id: "edge-node-01",
    ts: "2026-12-16T15:00:00Z",
    online: true,
    cpu_percent: 21.4,
    ram_percent: 38.75,
    ram_used_bytes: 6_657_199_308,
    ram_total_bytes: 17_179_869_184,
    disk_percent: 40.5,
    disk_used_bytes: 52_076_478_464,
    disk_total_bytes: 128_849_018_880,
    services_total: 4,
    services_healthy: 4,
    containers_total: 3,
    containers_healthy: 3,
    os_arch: "linux/amd64",
    hostname: "edge-node-01.example.invalid",
  };

  const hostsRes = await requestApiV2<HealthHostsResponse>("/health/hosts", {
    fetchImpl: async () =>
      new Response(
        JSON.stringify({ ok: true, mode: "shadow", hosts: [sampleHost], module_available: true }),
        { status: 200, headers: { "Content-Type": "application/json" } }
      ),
  });
  assert.equal(hostsRes.mode, "shadow");
  assert.equal(hostsRes.hosts[0].node_id, "edge-node-01");

  const metricsRes = await requestApiV2<HealthHostMetricsResponse>(
    "/health/hosts/edge-node-01/metrics?limit=25",
    {
      fetchImpl: async () =>
        new Response(
          JSON.stringify({
            ok: true,
            mode: "shadow",
            node_id: "edge-node-01",
            metrics: [sampleHost],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        ),
    }
  );
  assert.equal(metricsRes.node_id, "edge-node-01");
  assert.equal(metricsRes.metrics.length, 1);
});

test("logsApi wrappers call /api/v2/logs/* with CSRF, omit redact_secrets, preserve 200 error_class, and map 503 offline", async () => {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const jsonRes = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const queriesOut = await listLogSavedQueries({
    fetchImpl: async (url, init) => {
      calls.push({ url, init });
      return jsonRes({ ok: true, mode: "shadow", module_available: true, queries: [] });
    },
  });
  assert.equal(queriesOut.mode, "shadow");
  assert.equal(calls[0].url, "/api/v2/logs/queries");

  const createdQ = await createLogSavedQuery(
    {
      id: "demo-q",
      name: "Demo",
      source: "workspace",
      target: "demo/app.log",
      level: "error",
      contains: "",
      limit_lines: 100,
    },
    {
      csrfToken: "csrf-logs",
      fetchImpl: async (url, init) => {
        calls.push({ url, init });
        return jsonRes({
          ok: true,
          mode: "shadow",
          query: {
            id: "demo-q",
            name: "Demo",
            source: "workspace",
            target: "demo/app.log",
            level: "error",
            contains: "",
            limit_lines: 100,
            created_by: "user:admin",
            created_at: "2026-12-18T12:00:00Z",
            updated_at: "2026-12-18T12:00:00Z",
          },
        }, 201);
      },
    }
  );
  assert.equal(createdQ.query.id, "demo-q");
  assert.equal((calls[1].init?.headers as Record<string, string>)[CSRF_HEADER], "csrf-logs");

  await updateLogSavedQuery(
    "demo/q",
    { name: "Renamed", limit_lines: 50 },
    {
      csrfToken: "csrf-logs",
      fetchImpl: async (url, init) => {
        calls.push({ url, init });
        return jsonRes({ ok: true, mode: "shadow", query: createdQ.query });
      },
    }
  );
  assert.equal(calls[2].url, "/api/v2/logs/queries/demo%2Fq");
  assert.equal(calls[2].init?.method, "PATCH");

  await deleteLogSavedQuery("demo/q", {
    csrfToken: "csrf-logs",
    fetchImpl: async (url, init) => {
      calls.push({ url, init });
      return jsonRes({ ok: true, mode: "shadow", deleted: "demo/q" });
    },
  });
  assert.equal(calls[3].url, "/api/v2/logs/queries/demo%2Fq");
  assert.equal(calls[3].init?.method, "DELETE");

  const bmList = await listLogBookmarks({
    fetchImpl: async (url, init) => {
      calls.push({ url, init });
      return jsonRes({ ok: true, mode: "shadow", module_available: true, bookmarks: [] });
    },
  });
  assert.equal(bmList.bookmarks.length, 0);

  await createLogBookmark(
    {
      id: "bm-1",
      name: "Anchor",
      source: "workspace",
      target: "demo/app.log",
      anchor_ts: "2026-12-18T12:00:00Z",
    },
    {
      csrfToken: "csrf-logs",
      fetchImpl: async (url, init) => {
        calls.push({ url, init });
        return jsonRes({
          ok: true,
          mode: "shadow",
          bookmark: {
            id: "bm-1",
            name: "Anchor",
            source: "workspace",
            target: "demo/app.log",
            anchor_ts: "2026-12-18T12:00:00Z",
            note: "",
            created_by: "user:admin",
            created_at: "2026-12-18T12:00:00Z",
          },
        }, 201);
      },
    }
  );
  await deleteLogBookmark("bm/1", {
    csrfToken: "csrf-logs",
    fetchImpl: async (url, init) => {
      calls.push({ url, init });
      return jsonRes({ ok: true, mode: "shadow", deleted: "bm/1" });
    },
  });
  assert.equal(calls[6].url, "/api/v2/logs/bookmarks/bm%2F1");

  // Verify redact_secrets is stripped even if injected via untrusted object keys, and 200 ok:false error_class is preserved
  const untrustedQuery = Object.assign(
    { source: "workspace" as const, target: "missing/app.log", limit: 25 },
    { redact_secrets: ["never-send-this"] }
  );
  const softErrRes = await runLogsQuery(untrustedQuery, {
    csrfToken: "csrf-logs",
    fetchImpl: async (url, init) => {
      calls.push({ url, init });
      return jsonRes({
        ok: false,
        mode: "shadow",
        module_available: true,
        source: "workspace",
        target: "missing/app.log",
        entries: [],
        truncated: false,
        redacted_total: 0,
        next_cursor: "",
        error_class: "not_found",
        error: "log target not found",
      });
    },
  });
  const sentQueryBody = JSON.parse(String(calls[7].init?.body));
  assert.equal("redact_secrets" in sentQueryBody, false);
  assert.equal(softErrRes.ok, false);
  assert.equal(softErrRes.module_available, true);
  assert.equal(softErrRes.error_class, "not_found");

  // Verify 503 "logs module unavailable" maps cleanly to offline/unavailable response without throwing
  const offlineQuery = await runLogsQuery(
    { source: "workspace", target: "demo/app.log" },
    {
      csrfToken: "csrf-logs",
      fetchImpl: async () => jsonRes({ ok: false, mode: "shadow", error: "logs module unavailable" }, 503),
    }
  );
  assert.equal(offlineQuery.ok, false);
  assert.equal(offlineQuery.module_available, false);
  assert.equal(offlineQuery.error_class, "module_unavailable");

  const untrustedBurst = Object.assign(
    { source: "workspace" as const, target: "demo/app.log", window_seconds: 300, threshold: 5 },
    { redact_secrets: ["never-send-this"] }
  );
  const offlineBurst = await detectLogsBurst(untrustedBurst, {
    csrfToken: "csrf-logs",
    fetchImpl: async (_url, init) => {
      const parsed = JSON.parse(String(init?.body));
      assert.equal("redact_secrets" in parsed, false);
      return jsonRes({ ok: false, mode: "shadow", error: "logs module unavailable" }, 503);
    },
  });
  assert.equal(offlineBurst.ok, false);
  assert.equal(offlineBurst.module_available, false);
  assert.equal(offlineBurst.error_class, "module_unavailable");

  // Non-module-unavailable errors (400 / 503 secret store / invalid JSON 200) rethrow ApiV2Error cleanly
  await assert.rejects(
    () =>
      runLogsQuery(
        { source: "workspace", target: "demo/app.log" },
        { fetchImpl: async () => new Response("not-json", { status: 200 }) }
      ),
    (err: unknown) => err instanceof ApiV2Error
  );
  await assert.rejects(
    () =>
      detectLogsBurst(
        { source: "workspace", target: "demo/app.log" },
        { fetchImpl: async () => jsonRes({ ok: false, mode: "shadow", error: "log secret store unavailable" }, 503) }
      ),
    (err: unknown) => err instanceof ApiV2Error && err.status === 503
  );
});

test("aiApi wrappers cover all /api/v2/ai/* endpoints, strip redact_secrets, preserve soft errors, and match 429 predicates", async () => {
  const jsonRes = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), {
      status,
      headers: { "Content-Type": "application/json" },
    });
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const rec =
    (body: unknown, status = 200) =>
    async (url: string, init?: RequestInit) => {
      calls.push({ url, init });
      return jsonRes(body, status);
    };

  await listAIConversations({ projectId: "edge lab", limit: 25, fetchImpl: rec({ ok: true, mode: "shadow", conversations: [], module_available: true }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/conversations?project_id=edge+lab&limit=25");

  await listAIConversations({ fetchImpl: rec({ ok: true, mode: "shadow", conversations: [], module_available: true }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/conversations");

  await createAIConversation({ title: "Ops Check", project_id: "edge-lab" }, { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", conversation: { id: "c1" } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/conversations");
  assert.equal(calls.at(-1)?.init?.method, "POST");

  await listAIMessages("conv/1", { limit: 100, fetchImpl: rec({ ok: true, mode: "shadow", conversation: { id: "conv/1" }, messages: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/conversations/conv%2F1/messages?limit=100");

  await deleteAIConversation("conv/1", { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", deleted: "conv/1" }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/conversations/conv%2F1");
  assert.equal(calls.at(-1)?.init?.method, "DELETE");

  await listAIProviders({ fetchImpl: rec({ ok: true, mode: "shadow", providers: [], module_available: true }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/providers");

  await putAIProvider("local-openai", { kind: "openai_compat", base_url: "http://127.0.0.1:11434/v1", model: "m", priority: 1, enabled: true }, { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", provider: { id: "local-openai" } }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/providers/local-openai");
  assert.equal(calls.at(-1)?.init?.method, "PUT");

  await deleteAIProvider("local-openai", { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", deleted: "local-openai" }) });
  assert.equal(calls.at(-1)?.init?.method, "DELETE");

  await listAIBudgets({ fetchImpl: rec({ ok: true, mode: "shadow", budgets: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/budgets");

  await putAIBudget("global", { scope: "global", max_tokens_daily: 1000, max_cost_usd_daily: 5, max_requests_per_min: 30, enabled: true }, { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", budget: { scope: "global" } }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/budgets/global");
  assert.equal(calls.at(-1)?.init?.method, "PUT");

  await deleteAIBudget("global", { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", deleted: "global" }) });
  assert.equal(calls.at(-1)?.init?.method, "DELETE");

  await listAIUsage({ scope: "chat", limit: 50, fetchImpl: rec({ ok: true, mode: "shadow", usage: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/usage?scope=chat&limit=50");

  await listAIUsage({ fetchImpl: rec({ ok: true, mode: "shadow", usage: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/usage");

  await listAIMCPKeys({ fetchImpl: rec({ ok: true, mode: "shadow", keys: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/mcp-keys");

  await createAIMCPKey({ label: "ci-reader", scopes: ["read"] }, { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", key: { key: { id: "k1" }, plaintext_key: "syn_mcp_x" } }, 201) });
  assert.equal(calls.at(-1)?.init?.method, "POST");

  await revokeAIMCPKey("k/1", { csrfToken: "c", fetchImpl: rec({ ok: true, mode: "shadow", revoked: "k/1" }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/ai/mcp-keys/k%2F1");
  assert.equal(calls.at(-1)?.init?.method, "DELETE");

  // Verify redact_secrets is stripped and HTTP 200 ok:false soft domain result is preserved without throwing.
  const untrustedChat = Object.assign(
    { message: "hello", conversation_id: "ops-1", max_tokens: 128, temperature: 0.2 },
    { redact_secrets: ["never-send"] }
  );
  const softChat = await sendAIChat(untrustedChat, {
    csrfToken: "c",
    fetchImpl: rec({
      ok: false,
      mode: "shadow",
      result: {
        ok: false,
        conversation_id: "ops-1",
        user_message_id: 1,
        content: "",
        tool_calls: [],
        prompt_tokens: 0,
        completion_tokens: 0,
        total_tokens: 0,
        estimated_cost_usd: 0,
        redacted_total: 0,
        error_class: "upstream_error",
        error: "ai completion failed",
      },
    }),
  });
  const sentBody = JSON.parse(String(calls.at(-1)?.init?.body));
  assert.equal("redact_secrets" in sentBody, false);
  assert.equal(softChat.ok, false);
  assert.equal(softChat.result.error_class, "upstream_error");

  // Invalid JSON 200 rethrows ApiV2Error cleanly.
  await assert.rejects(
    () => sendAIChat({ message: "hi" }, { fetchImpl: async () => new Response("bad-json", { status: 200 }) }),
    (err: unknown) => err instanceof ApiV2Error
  );

  // Verify 429 & 503 predicates.
  assert.equal(isAIBudgetExceededError(new ApiV2Error("ai daily budget exceeded", { status: 429, serverError: "ai daily budget exceeded" })), true);
  assert.equal(isAIBudgetExceededError(new ApiV2Error("ai rate limit exceeded", { status: 429, serverError: "ai rate limit exceeded" })), false);
  assert.equal(isAIRateLimitError(new ApiV2Error("ai rate limit exceeded", { status: 429, serverError: "ai rate limit exceeded" })), true);
  assert.equal(isAIRateLimitError(new ApiV2Error("too many requests", { status: 429, serverError: "too many requests" })), false);
  assert.equal(isModuleNotRunningError(new ApiV2Error("ai module unavailable", { status: 503, serverError: "ai module unavailable" })), true);
});

