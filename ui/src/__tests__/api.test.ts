import test from "node:test";
import assert from "node:assert/strict";
import {
  API_V2_BASE,
  ApiV2Error,
  CSRF_HEADER,
  assertApiV2Path,
  badgeClassForStatus,
  requestApiV2,
} from "../api.ts";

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
