// Unit tests for result totals, Markdown summary, console line and exit-code logic.
import assert from "node:assert/strict";
import test from "node:test";
import { buildResult, computeTotals, consoleLine, exitCodeFor, renderSummary, shotName, utcStamp } from "./report.mjs";

function row(over = {}) {
  return {
    id: "widgets",
    role: "admin",
    width: 390,
    lang: "de",
    status: "pass",
    reasons: [],
    axe: { violations: [], nodes: 0 },
    overflow: { documentOverflowPx: 0, offViewport: [], offViewportTotal: 0, scrollContainers: [] },
    textWarnings: [],
    console: { errors: [], failedRequests: [] },
    screenshot: "test-results/ui-check/x/shots/widgets-admin-390-de.png",
    ...over,
  };
}

const meta = {
  timestamp: "2026-12-14T03:00:00.000Z",
  gitSha: "e98d931",
  branch: "feat/x",
  mode: "spawned",
  widths: [1440, 390],
  langs: ["de", "en"],
  roles: ["admin", "operator"],
  modules: ["echo", "widgets", "status"],
};

const failing = row({
  id: "status",
  status: "fail",
  reasons: ["axe: color-contrast (2)", "1 horizontally scrolling container(s)"],
  axe: { violations: [{ id: "color-contrast", impact: "serious", help: "Contrast", nodes: 2, targets: [{ selector: ".syn-badge", html: "<span>" }] }], nodes: 2 },
  overflow: {
    documentOverflowPx: 12,
    offViewport: [{ selector: "div.a", overflowPx: 12, text: "" }],
    offViewportTotal: 1,
    scrollContainers: [{ selector: "div.syn-table-wrap", scrollWidth: 700, clientWidth: 358, overflowPx: 342 }],
  },
  console: { errors: [{ type: "console", text: "boom" }], failedRequests: [] },
});
const warning = row({ id: "modules", status: "warn", reasons: ["1 text warning(s)"], textWarnings: [{ kind: "mid-word", selector: "td", text: "23:13" }] });

test("shotName and utcStamp produce flat, sortable names", () => {
  assert.equal(shotName({ id: "widgets-edit", role: "admin", width: 390, lang: "en" }), "widgets-edit-admin-390-en.png");
  assert.equal(utcStamp(new Date("2026-12-14T03:04:05.678Z")), "20261214T030405Z");
});

test("computeTotals counts statuses, axe and overflow findings", () => {
  const totals = computeTotals([row(), failing, warning], [{ role: "operator", view: "audit", absent: true }], []);
  assert.deepEqual(totals, {
    views: 3,
    pass: 1,
    fail: 1,
    warn: 1,
    axeViolations: 1,
    axeNodes: 2,
    overflowFindings: 3,
    consoleErrors: 1,
    textWarnings: 1,
    expectedAbsentFailures: 0,
    roleCheckFailures: 0,
  });
});

test("buildResult embeds meta, rows, totals, expectedAbsent and notCovered", () => {
  const result = buildResult({ meta, rows: [row()], expectedAbsent: [], roleChecks: [], notCovered: ["Light theme"] });
  assert.equal(result.meta.mode, "spawned");
  assert.equal(result.views.length, 1);
  assert.equal(result.totals.views, 1);
  assert.deepEqual(result.notCovered, ["Light theme"]);
});

test("exit code: 0 when clean or warn-only, 1 on any failing row or failed role checks", () => {
  const clean = buildResult({ meta, rows: [row(), warning], expectedAbsent: [], roleChecks: [], notCovered: [] });
  assert.equal(exitCodeFor(clean, { warnOnly: false }), 0);
  const bad = buildResult({ meta, rows: [row(), failing], expectedAbsent: [], roleChecks: [], notCovered: [] });
  assert.equal(exitCodeFor(bad, { warnOnly: false }), 1);
  assert.equal(exitCodeFor(bad, { warnOnly: true }), 0);
  const absentBad = buildResult({ meta, rows: [row()], expectedAbsent: [{ role: "operator", view: "audit", absent: false }], roleChecks: [], notCovered: [] });
  assert.equal(exitCodeFor(absentBad, { warnOnly: false }), 1);
  const roleBad = buildResult({ meta, rows: [row()], expectedAbsent: [], roleChecks: [{ id: "widgets-role-filter", ok: false, detail: "x" }], notCovered: [] });
  assert.equal(exitCodeFor(roleBad, { warnOnly: false }), 1);
  const empty = buildResult({ meta, rows: [], expectedAbsent: [], roleChecks: [], notCovered: [] });
  assert.equal(exitCodeFor(empty, { warnOnly: false }), 1, "an empty run never counts as clean");
});

test("renderSummary has header, per-view table, findings and not-covered sections", () => {
  const result = buildResult({
    meta,
    rows: [row(), failing, warning],
    expectedAbsent: [{ role: "operator", view: "enroll", absent: true }],
    roleChecks: [{ id: "widgets-role-filter", ok: true, detail: "admin 6 > operator 4" }],
    notCovered: ["Light theme (the embedded UI ships a single dark theme)"],
  });
  const md = renderSummary(result);
  assert.match(md, /^# Embedded UI browser check/m);
  assert.match(md, /e98d931/);
  assert.match(md, /Result: \*\*FAIL\*\*/);
  assert.match(md, /\| id \| role \| width \| lang \| status \| axe rules\/nodes \| overflow px \| warnings \| screenshot \|/);
  assert.match(md, /\| status \| admin \| 390 \| de \| fail \| color-contrast \/ 2 \| 12 \| 0 \|/);
  assert.match(md, /## Findings/);
  assert.match(md, /div\.syn-table-wrap/);
  assert.match(md, /\.syn-badge/);
  assert.match(md, /## Expected absent/);
  assert.match(md, /enroll.*operator.*absent/);
  assert.match(md, /## Role checks/);
  assert.match(md, /## Not covered/);
  assert.match(md, /Light theme/);
  assert.ok(!/### widgets · admin/.test(md), "passing rows are not repeated in Findings");
});

test("renderSummary escapes pipes in cell content", () => {
  const r = row({ status: "warn", reasons: ["a|b"], textWarnings: [{ kind: "clipped", selector: "td", text: "x|y" }] });
  const md = renderSummary(buildResult({ meta, rows: [r], expectedAbsent: [], roleChecks: [], notCovered: [] }));
  assert.ok(md.includes("x\\|y"));
});

test("consoleLine follows the documented format", () => {
  const result = buildResult({ meta, rows: [row(), failing, warning], expectedAbsent: [], roleChecks: [], notCovered: [] });
  assert.equal(consoleLine(result, "test-results/ui-check/x/summary.md"), "UI CHECK: 1/3 clean, 1 failing, 1 warnings; report: test-results/ui-check/x/summary.md");
});
