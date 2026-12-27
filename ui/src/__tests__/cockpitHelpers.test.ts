import test from "node:test";
import assert from "node:assert/strict";
import { ApiV2Error } from "../api.ts";
import {
  COCKPIT_METRICS,
  COCKPIT_WINDOWS,
  applyPatchedGateway,
  badgeClassForServiceStatus,
  badgeClassForUpgradeStatus,
  buildSvgChartGeometry,
  defaultExportWindow,
  formatChartValue,
  formatMicroUsd,
  gatewayAccessibleTarget,
  gatewayToggleKeys,
  gatewayToggleNextState,
  isValidCockpitSlug,
  isValidRfc3339Utc,
  isValidUnitName,
  parsePackagesList,
  sanitizeCockpitFilename,
  truncateHash12,
} from "../cockpitHelpers.ts";
import {
  type CockpitGatewayView,
  applyCockpitUpgrade,
  createCockpitGateway,
  createCockpitUpgrade,
  createUsageExport,
  deleteCockpitGateway,
  deleteCockpitService,
  deleteCockpitUpgrade,
  downloadUsageExportRaw,
  executeCockpitServiceAction,
  getCockpitChart,
  getCockpitOverview,
  patchCockpitGateway,
  probeCockpitGateway,
  registerCockpitService,
} from "../cockpitApi.ts";
import { de } from "../i18n/de.ts";
import { en } from "../i18n/en.ts";
import { localizeApiError, translate } from "../i18n/runtime.ts";

test("cockpit constants and validators enforce clean-room slugs, .service names, packages, and UTC timestamps", () => {
  assert.equal(COCKPIT_METRICS.length, 6);
  assert.equal(COCKPIT_WINDOWS.length, 5);
  assert.equal(isValidCockpitSlug("node-1"), true);
  assert.equal(isValidCockpitSlug("proj_1.a"), true);
  assert.equal(isValidCockpitSlug("../bad"), false);
  assert.equal(isValidCockpitSlug("BAD"), false);

  assert.equal(isValidUnitName("nginx.service"), true);
  assert.equal(isValidUnitName("sshd@inst.service"), true);
  assert.equal(isValidUnitName("nginx"), false);
  assert.equal(isValidUnitName("../evil.service"), false);

  assert.deepEqual(parsePackagesList(""), []);
  assert.deepEqual(parsePackagesList("nginx, openssl"), ["nginx", "openssl"]);
  assert.equal(parsePackagesList("nginx, nginx"), null);
  assert.equal(parsePackagesList("BAD;rm"), null);
  assert.equal(parsePackagesList(Array.from({ length: 65 }, (_, i) => `pkg${i}`).join(",")), null);

  assert.equal(isValidRfc3339Utc("2026-12-27T10:00:00Z"), true);
  assert.equal(isValidRfc3339Utc("2026-12-27T10:00:00.123Z"), true);
  assert.equal(isValidRfc3339Utc("not-a-timestamp"), false);
  assert.equal(isValidRfc3339Utc("2026-12-27T10:00:00+02:00"), false);

  const win = defaultExportWindow();
  assert.equal(isValidRfc3339Utc(win.start), true);
  assert.equal(isValidRfc3339Utc(win.end), true);
  assert.ok(win.start < win.end);
});

test("cockpit formatters and status badge helpers handle edge inputs safely", () => {
  assert.equal(truncateHash12("A".repeat(64)), "aaaaaaaaaaaa");
  assert.equal(truncateHash12(""), "—");
  assert.equal(truncateHash12("short"), "short");

  assert.equal(formatMicroUsd(1_250_000), "$1.250000");
  assert.equal(formatMicroUsd(-1), "$0.000000");
  assert.equal(formatMicroUsd(null), "$0.000000");

  assert.equal(formatChartValue(null, "%"), "—");
  assert.equal(formatChartValue(42.34, "%"), "42.3%");
  assert.equal(formatChartValue(0.75, "ratio"), "75.0%");
  assert.equal(formatChartValue(18.5, "ms"), "18.5 ms");
  assert.equal(formatChartValue(0.1234, "usd"), "$0.1234");
  assert.equal(formatChartValue(3.1415, "units"), "3.14");

  assert.match(badgeClassForServiceStatus("reloaded"), /syn-badge-ok/);
  assert.match(badgeClassForServiceStatus("restarted"), /syn-badge-ok/);
  assert.match(badgeClassForServiceStatus("blocked"), /syn-badge-err/);
  assert.match(badgeClassForServiceStatus("registered"), /syn-badge-muted/);

  assert.match(badgeClassForUpgradeStatus("applied"), /syn-badge-ok/);
  assert.match(badgeClassForUpgradeStatus("failed"), /syn-badge-err/);
  assert.match(badgeClassForUpgradeStatus("planned"), /syn-badge-warn/);
  assert.equal(sanitizeCockpitFilename("../evil/export report?.csv", "fallback.csv"), "export-report-.csv");
  assert.equal(sanitizeCockpitFilename("...", "fallback.csv"), "fallback.csv");
});

test("buildSvgChartGeometry handles percent caps, ratio caps, dynamic maxima, and null gaps", () => {
  const buckets = [
    { bucket_start: "t1", bucket_end: "t2", value: 50, sample_count: 2 },
    { bucket_start: "t2", bucket_end: "t3", value: null, sample_count: 0 },
    { bucket_start: "t3", bucket_end: "t4", value: 0, sample_count: 1 },
  ];
  const cpu = buildSvgChartGeometry(buckets, "cpu_percent");
  assert.equal(cpu.maxValue, 100);
  assert.equal(cpu.populatedCount, 2);
  assert.equal(cpu.bars.length, 2);
  assert.equal(cpu.bars[1].height, 1);

  const ratio = buildSvgChartGeometry(
    [{ bucket_start: "t1", bucket_end: "t2", value: 0.5, sample_count: 1 }],
    "containers_healthy_ratio"
  );
  assert.equal(ratio.maxValue, 1);

  const empty = buildSvgChartGeometry([], "ai_cost_usd");
  assert.equal(empty.maxValue, 1);
  assert.equal(empty.bars.length, 0);

  const cost = buildSvgChartGeometry(
    [{ bucket_start: "t1", bucket_end: "t2", value: 4, sample_count: 1 }],
    "ai_cost_usd"
  );
  assert.equal(cost.maxValue, 4);
  assert.equal(cost.bars.length, 1);
});

test("cockpit error localization never maps 422 to 401 and disambiguates clean-room errors", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  const antiLockout = new ApiV2Error("life-support unit protected by anti-lockout guard", {
    status: 422,
    serverError: "life-support unit protected by anti-lockout guard",
  });
  assert.equal(localizeApiError(antiLockout, tDe), de["cockpit.err_anti_lockout"]);
  assert.notEqual(localizeApiError(antiLockout, tDe), de["error.http_401"]);

  const gwDisabled = new ApiV2Error("gateway is disabled", { status: 422, serverError: "gateway is disabled" });
  assert.equal(localizeApiError(gwDisabled, tEn), en["cockpit.err_gateway_disabled"]);

  assert.equal(
    localizeApiError(new ApiV2Error("public clean-room policy violation", { status: 422, serverError: "public clean-room policy violation" }), tEn),
    en["stage6.err_clean_room"]
  );
  assert.equal(
    localizeApiError(new ApiV2Error("archive clean-room policy violation", { status: 422, serverError: "archive clean-room policy violation" }), tEn),
    en["archive.err_clean_room"]
  );

  for (const [status, msg, key] of [
    [422, "clean-room policy violation", "cockpit.err_clean_room"],
    [422, "numeric accumulation overflow", "cockpit.err_overflow"],
    [409, "TIER_3_SUPERVISED approval required", "cockpit.err_approval_required"],
    [409, "cockpit state conflict", "cockpit.err_conflict"],
    [409, "cockpit capacity limit reached", "cockpit.err_capacity"],
    [400, "invalid cockpit request input", "cockpit.err_invalid_input"],
    [404, "cockpit resource not found", "cockpit.err_not_found"],
    [503, "cockpit service unavailable", "cockpit.err_service_unavailable"],
    [503, "cockpit runtime applier unavailable", "cockpit.err_runtime_unavailable"],
    [503, "cockpit pre-flight checkpoint unavailable", "cockpit.err_checkpoint_unavailable"],
    [503, "vault secret store unavailable", "cockpit.err_vault_unavailable"],
    [502, "cockpit runtime applier failed", "cockpit.err_applier_failed"],
    [500, "cockpit operation failed", "cockpit.err_internal"],
  ] as const) {
    assert.equal(
      localizeApiError(new ApiV2Error(msg, { status, serverError: msg }), tEn),
      en[key]
    );
  }
});

test("cockpitApi encodes chart queries, sanitizes downloads, preserves 422, and wraps network errors", async () => {
  let seenUrl = "";
  await getCockpitChart(
    { metric: "cpu_percent", window: "24h", node_id: "edge node-1" },
    {
      fetchImpl: async (url) => {
        seenUrl = String(url);
        return new Response(JSON.stringify({ ok: true, series: { buckets: [], summary: { min: null, max: null, avg: null, latest: null, sum: 0, count: 0 } } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      },
    }
  );
  assert.match(seenUrl, /\/api\/v2\/cockpit\/charts\?metric=cpu_percent&window=24h&node_id=edge\+node-1$/);

  const dl = await downloadUsageExportRaw(
    { tenant_id: "default", period_start: "2026-12-26T00:00:00Z", period_end: "2026-12-27T00:00:00Z", format: "csv" },
    {
      fetchImpl: async () =>
        new Response("a,b\n", {
          status: 200,
          headers: {
            "Content-Type": "text/csv; charset=utf-8",
            "Content-Disposition": 'attachment; filename="../bad/synapse usage.csv"',
            "X-Synapse-Content-SHA256": "a".repeat(64),
          },
        }),
    }
  );
  assert.equal(dl.filename, "synapse-usage.csv");
  assert.equal(dl.sha256, "a".repeat(64));

  await assert.rejects(
    downloadUsageExportRaw(
      { tenant_id: "default", period_start: "2026-12-26T00:00:00Z", period_end: "2026-12-27T00:00:00Z", format: "json" },
      { fetchImpl: async () => new Response("plain error", { status: 422 }) }
    ),
    (err: unknown) => err instanceof ApiV2Error && err.status === 422
  );

  await assert.rejects(
    downloadUsageExportRaw(
      { tenant_id: "default", period_start: "2026-12-26T00:00:00Z", period_end: "2026-12-27T00:00:00Z", format: "json" },
      { fetchImpl: async () => { throw new TypeError("offline"); } }
    ),
    (err: unknown) => err instanceof ApiV2Error && err.isNetworkError === true && err.status === 0
  );
});

test("patchCockpitGateway sends PATCH { enabled } only with CSRF and propagates 422 without mapping to 401", async () => {
  let seenUrl = "";
  let seenMethod = "";
  let seenCsrf = "";
  let seenBody = "";
  const updated: CockpitGatewayView = {
    id: "gw/test 1",
    kind: "litellm",
    display_name: "Local LiteLLM",
    has_api_key: true,
    allow_loopback_http: true,
    enabled: false,
    updated_at: "2026-12-27T12:00:00Z",
  };
  const res = await patchCockpitGateway(
    "gw/test 1",
    { enabled: false },
    "csrf-token-123",
    {
      fetchImpl: async (url, init) => {
        seenUrl = String(url);
        seenMethod = init?.method ?? "";
        const headers = new Headers(init?.headers);
        seenCsrf = headers.get("X-CSRF-Token") ?? "";
        seenBody = String(init?.body ?? "");
        return new Response(JSON.stringify({ ok: true, gateway: updated }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      },
    }
  );
  assert.equal(seenUrl, "/api/v2/cockpit/gateways/gw%2Ftest%201");
  assert.equal(seenMethod, "PATCH");
  assert.equal(seenCsrf, "csrf-token-123");
  assert.deepEqual(JSON.parse(seenBody), { enabled: false });
  assert.equal(res.gateway.enabled, false);

  await assert.rejects(
    patchCockpitGateway(
      "gw-1",
      { enabled: true },
      "csrf-token-123",
      {
        fetchImpl: async () =>
          new Response(JSON.stringify({ error: "clean-room policy violation" }), {
            status: 422,
            headers: { "Content-Type": "application/json" },
          }),
      }
    ),
    (err: unknown) => {
      if (!(err instanceof ApiV2Error) || err.status !== 422) return false;
      const msg = localizeApiError(err, (k, v) => translate("en", k, v));
      assert.notEqual(msg, en["error.http_401"]);
      assert.equal(msg, en["cockpit.err_clean_room"]);
      return true;
    }
  );

  await assert.rejects(
    patchCockpitGateway(
      "gw-1",
      { enabled: false },
      "csrf-token-123",
      {
        fetchImpl: async () =>
          new Response(JSON.stringify({ error: "insufficient permissions" }), {
            status: 403,
            headers: { "Content-Type": "application/json" },
          }),
      }
    ),
    (err: unknown) => err instanceof ApiV2Error && err.status === 403
  );
});

test("gateway toggle helpers, German copy, and WCAG 2.5.3 Label-in-Name stay consistent", () => {
  assert.equal(gatewayToggleNextState(true), false);
  assert.equal(gatewayToggleNextState(false), true);
  assert.equal(gatewayAccessibleTarget({ id: "gw-1", display_name: "  Primary  " }), "Primary");
  assert.equal(gatewayAccessibleTarget({ id: "gw-1", display_name: "   " }), "gw-1");
  assert.equal(gatewayAccessibleTarget({ id: "gw-2", display_name: null }), "gw-2");

  const whenEnabled = gatewayToggleKeys(true);
  assert.equal(whenEnabled.actionKey, "cockpit.action_disable");
  assert.equal(whenEnabled.ariaKey, "cockpit.gw_disable_aria");
  assert.equal(whenEnabled.noticeKey, "cockpit.notice_gw_disabled");

  const whenDisabled = gatewayToggleKeys(false);
  assert.equal(whenDisabled.actionKey, "cockpit.action_enable");
  assert.equal(whenDisabled.ariaKey, "cockpit.gw_enable_aria");
  assert.equal(whenDisabled.noticeKey, "cockpit.notice_gw_enabled");

  const gwA: CockpitGatewayView = {
    id: "gw-a",
    kind: "litellm",
    display_name: "GW A",
    has_api_key: true,
    allow_loopback_http: false,
    enabled: true,
    updated_at: "2026-12-27T12:00:00Z",
  };
  const gwB: CockpitGatewayView = { ...gwA, id: "gw-b", display_name: "GW B", enabled: false };
  const replaced = applyPatchedGateway([gwA, gwB], { ...gwA, enabled: false });
  assert.equal(replaced.length, 2);
  assert.equal(replaced[0].enabled, false);
  assert.equal(replaced[1].enabled, false);
  assert.equal(gwA.enabled, true);

  const formalRe = /\b(?:Sie|Ihr|Ihre|Ihrem|Ihren|Ihrer|Ihres|Ihnen)\b/;
  for (const key of [
    "cockpit.action_enable",
    "cockpit.action_disable",
    "cockpit.gw_toggling",
    "cockpit.gw_enable_aria",
    "cockpit.gw_disable_aria",
    "cockpit.gw_toggling_aria",
    "cockpit.notice_gw_enabled",
    "cockpit.notice_gw_disabled",
    "cockpit.err_gateway_disabled",
  ] as const) {
    assert.equal(formalRe.test(de[key]), false, `formal salutation forbidden in de['${key}']`);
  }

  for (const lang of ["en", "de"] as const) {
    const enableVisible = translate(lang, "cockpit.action_enable").toLowerCase();
    const enableAria = translate(lang, "cockpit.gw_enable_aria", { name: "GW A" }).toLowerCase();
    assert.ok(enableAria.includes(enableVisible), `${lang}: enable aria-label must contain visible label`);

    const disableVisible = translate(lang, "cockpit.action_disable").toLowerCase();
    const disableAria = translate(lang, "cockpit.gw_disable_aria", { name: "GW A" }).toLowerCase();
    assert.ok(disableAria.includes(disableVisible), `${lang}: disable aria-label must contain visible label`);

    const togglingVisible = translate(lang, "cockpit.gw_toggling")
      .toLowerCase()
      .replace(/[.…]+$/u, "")
      .trim();
    const togglingAria = translate(lang, "cockpit.gw_toggling_aria", { name: "GW A" }).toLowerCase();
    assert.ok(
      togglingAria.includes(togglingVisible),
      `${lang}: toggling aria-label must contain visible label without trailing ellipsis`
    );
  }
});

test("remaining cockpitApi wrappers construct expected methods, URLs, bodies, and CSRF headers", async () => {
  const calls: Array<{ url: string; method: string; csrf: string | null; body: string | null }> = [];
  const origFetch = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const hdrs = new Headers(init?.headers);
    calls.push({
      url: String(input),
      method: init?.method ?? "GET",
      csrf: hdrs.get("X-CSRF-Token"),
      body: typeof init?.body === "string" ? init.body : null,
    });
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  }) as typeof fetch;

  try {
    await getCockpitOverview();
    await registerCockpitService(
      { project_id: "default", node_id: "node-1", unit_name: "nginx.service", display_name: "Nginx" },
      "csrf-a"
    );
    await deleteCockpitService("svc/1", "csrf-a");
    await executeCockpitServiceAction("svc/1", { action: "reload" }, "csrf-a");
    await createCockpitUpgrade(
      { project_id: "default", node_id: "node-1", mode: "security_only", reboot_policy: "never", packages: ["openssl"] },
      "csrf-a"
    );
    await deleteCockpitUpgrade("upg/1", "csrf-a");
    await applyCockpitUpgrade("upg/1", "apr-123", "csrf-a");
    await createCockpitGateway(
      { kind: "litellm", display_name: "GW", base_url: "http://127.0.0.1:4000", allow_loopback_http: true },
      "csrf-a"
    );
    await deleteCockpitGateway("gw/1", "csrf-a");
    await probeCockpitGateway("gw/1", "csrf-a");
    await createUsageExport(
      { tenant_id: "default", period_start: "2026-12-01T00:00:00Z", period_end: "2026-12-02T00:00:00Z", format: "json" },
      "csrf-a"
    );
  } finally {
    globalThis.fetch = origFetch;
  }

  assert.equal(calls.length, 11);
  assert.deepEqual(
    calls.map((c) => `${c.method} ${c.url}`),
    [
      "GET /api/v2/cockpit",
      "POST /api/v2/cockpit/services",
      "DELETE /api/v2/cockpit/services/svc%2F1",
      "POST /api/v2/cockpit/services/svc%2F1/action",
      "POST /api/v2/cockpit/upgrades",
      "DELETE /api/v2/cockpit/upgrades/upg%2F1",
      "POST /api/v2/cockpit/upgrades/upg%2F1/apply",
      "POST /api/v2/cockpit/gateways",
      "DELETE /api/v2/cockpit/gateways/gw%2F1",
      "POST /api/v2/cockpit/gateways/gw%2F1/probe",
      "POST /api/v2/usage-export",
    ]
  );
  assert.equal(calls[0].csrf, null);
  for (const c of calls.slice(1)) assert.equal(c.csrf, "csrf-a");
  assert.deepEqual(JSON.parse(calls[6].body ?? "{}"), { approval_id: "apr-123" });
});
