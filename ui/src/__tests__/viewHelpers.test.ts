import test from "node:test";
import assert from "node:assert/strict";
import type { WidgetItem } from "../api.ts";
import {
  EMPTY_WIDGET_FORM,
  STATUS_STATES,
  buildWidgetPayload,
  groupWidgetsByCategory,
  widgetLinkProps,
  widgetToForm,
} from "../viewHelpers.ts";

function tile(id: string, category: string, sortOrder: number, title = id): WidgetItem {
  return {
    id,
    title,
    url: `https://${id}.example.com/`,
    icon: "",
    category,
    sort_order: sortOrder,
    open_mode: "new_tab",
    auth_hint: "none",
    roles: [],
    status_check: { kind: "none", expected_status: 200, timeout_ms: 3000, interval_s: 60 },
    status: { state: "unknown", http_status: 0, latency_ms: 0 },
    created_at: "2026-12-13T12:00:00Z",
    updated_at: "2026-12-13T12:00:00Z",
  };
}

test("groupWidgetsByCategory sorts categories alphabetically, puts uncategorized last, and orders tiles", () => {
  const groups = groupWidgetsByCategory([
    tile("zeta", "", 0),
    tile("b2", "observability", 2),
    tile("a1", "infra", 5),
    tile("b1", "observability", 1),
    tile("b0", "observability", 1, "Alpha"),
  ]);
  assert.deepEqual(
    groups.map((g) => g.category),
    ["infra", "observability", ""]
  );
  assert.deepEqual(
    groups[1].items.map((i) => i.id),
    ["b0", "b1", "b2"]
  );
  assert.deepEqual(groupWidgetsByCategory([]), []);
});

test("widgetLinkProps never omits noopener for new tabs and keeps same-tab links referrer-free", () => {
  assert.deepEqual(widgetLinkProps("new_tab"), { target: "_blank", rel: "noopener noreferrer" });
  assert.deepEqual(widgetLinkProps("same_tab"), { rel: "noreferrer" });
});

test("buildWidgetPayload maps form state to the API body and round-trips via widgetToForm", () => {
  const form = {
    ...EMPTY_WIDGET_FORM,
    id: " grafana ",
    title: " Grafana ",
    url: " https://grafana.example.com/ ",
    category: "observability",
    sortOrder: "abc",
    operatorVisible: false,
    checkKind: "api" as const,
    checkUrl: "https://grafana.example.com/api/health",
    expectedStatus: "204",
    timeoutMs: "",
    intervalS: "120",
  };
  const payload = buildWidgetPayload(form, true);
  assert.equal(payload.id, "grafana");
  assert.equal(payload.title, "Grafana");
  assert.equal(payload.sort_order, 0);
  assert.deepEqual(payload.roles, ["admin"]);
  assert.deepEqual(payload.status_check, {
    kind: "api",
    url: "https://grafana.example.com/api/health",
    expected_status: 204,
    timeout_ms: 3000,
    interval_s: 120,
  });
  const noCheck = buildWidgetPayload(EMPTY_WIDGET_FORM, false);
  assert.equal("id" in noCheck, false);
  assert.deepEqual(noCheck.status_check, { kind: "none" });
  assert.deepEqual(noCheck.roles, []);

  const item = tile("pve", "infra", 3);
  item.roles = ["admin"];
  item.status_check = { kind: "http", url: "https://pve.example.com/", expected_status: 0, timeout_ms: 0, interval_s: 0 };
  const restored = widgetToForm(item);
  assert.equal(restored.operatorVisible, false);
  assert.equal(restored.expectedStatus, "200");
  assert.equal(restored.timeoutMs, "3000");
  assert.equal(restored.intervalS, "60");
  assert.equal(restored.checkUrl, "https://pve.example.com/");
  item.status_check = { kind: "none", expected_status: 200, timeout_ms: 3000, interval_s: 60 };
  item.roles = ["operator"];
  assert.equal(widgetToForm(item).checkUrl, "");
  assert.equal(widgetToForm(item).operatorVisible, true);
});

test("STATUS_STATES lists every status-page state exactly once", () => {
  assert.equal(new Set(STATUS_STATES).size, 6);
  assert.ok(STATUS_STATES.includes("partial_outage"));
});

// Uptime presentation must preserve missing observations and UTC dates.
const { uptimePercent, uptimeTone, uptimeDate } = await import("../uptime.ts");

test("uptime presentation distinguishes unknown, outage, partial and healthy samples", () => {
  for (const ratio of [null, undefined, NaN, Infinity, -0.1, 1.1]) {
    assert.equal(uptimePercent(ratio, "en"), null);
    assert.equal(uptimeTone(ratio), "unknown");
  }
  assert.equal(uptimePercent(0, "en"), "0%");
  assert.equal(uptimePercent(1, "en"), "100%");
  assert.equal(uptimePercent(0.875, "en"), "87.5%");
  assert.match(uptimePercent(0.875, "de") ?? "", /87,5/);
  assert.equal(uptimeTone(0), "down");
  assert.equal(uptimeTone(0.99), "partial");
  assert.equal(uptimeTone(1), "up");
});

test("uptime dates stay on their UTC calendar day", () => {
  assert.equal(uptimeDate("2026-12-01", "en"), "Dec 1, 2026");
  assert.equal(uptimeDate("2026-12-01", "de"), "1. Dez. 2026");
});

import "./backupsHelpers.test.ts";
import "./panicHelpers.test.ts";
import "./stacksHelpers.test.ts";
import "./deployHelpers.test.ts";
import "./edgeHelpers.test.ts";
import "./securityHelpers.test.ts";
import "./stage6Helpers.test.ts";
import "./archiveHelpers.test.ts";
import "./readinessHelpers.test.ts";
import "./cockpitHelpers.test.ts";
