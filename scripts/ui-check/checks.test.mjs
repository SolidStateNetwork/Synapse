// Unit tests for the pure evaluation logic in checks.mjs, driven by fabricated measurements.
import assert from "node:assert/strict";
import test from "node:test";
import {
  AXE_TAGS,
  classifyRow,
  evaluateLayout,
  isExpectedConsoleError,
  isExpectedHttpFailure,
  summarizeAxe,
  truncate,
} from "./checks.mjs";

const cleanRaw = { innerWidth: 390, scrollWidth: 390, offViewport: [], offViewportTotal: 0, scrollContainers: [], textClips: [], midWordBreaks: [] };

test("AXE_TAGS is exactly the WCAG 2.1 AA tag set", () => {
  assert.deepEqual(AXE_TAGS, ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]);
});

test("clean layout yields no findings", () => {
  const res = evaluateLayout(cleanRaw, { width: 390 });
  assert.equal(res.overflow.documentOverflowPx, 0);
  assert.deepEqual(res.overflow.offViewport, []);
  assert.deepEqual(res.overflow.scrollContainers, []);
  assert.deepEqual(res.textWarnings, []);
  assert.deepEqual(res.failReasons, []);
  assert.deepEqual(res.warnReasons, []);
});

test("document overflow beyond the 1 px tolerance fails", () => {
  assert.deepEqual(evaluateLayout({ ...cleanRaw, scrollWidth: 391 }, { width: 390 }).failReasons, []);
  const res = evaluateLayout({ ...cleanRaw, scrollWidth: 512 }, { width: 390 });
  assert.equal(res.overflow.documentOverflowPx, 122);
  assert.match(res.failReasons.join(" "), /document overflow 122px/);
});

test("elements beyond the viewport fail and are capped at 10", () => {
  const offViewport = Array.from({ length: 14 }, (_, i) => ({ selector: `div.x${i}`, overflowPx: 20 + i, text: "x" }));
  const res = evaluateLayout({ ...cleanRaw, offViewport, offViewportTotal: 14 }, { width: 390 });
  assert.equal(res.overflow.offViewport.length, 10);
  assert.equal(res.overflow.offViewportTotal, 14);
  assert.match(res.failReasons.join(" "), /14 element\(s\) beyond the viewport/);
});

test("horizontally scrolling containers fail at compact widths and warn on desktop", () => {
  const scrollContainers = [
    { selector: "div.syn-table-wrap", scrollWidth: 700, clientWidth: 358, allowScroll: false },
    { selector: "pre.code", scrollWidth: 900, clientWidth: 358, allowScroll: true },
  ];
  const compact = evaluateLayout({ ...cleanRaw, scrollContainers }, { width: 390 });
  assert.equal(compact.overflow.scrollContainers.length, 1);
  assert.equal(compact.overflow.scrollContainers[0].overflowPx, 342);
  assert.match(compact.failReasons.join(" "), /1 horizontally scrolling container/);

  const desktop = evaluateLayout({ ...cleanRaw, innerWidth: 1440, scrollWidth: 1440, scrollContainers }, { width: 1440 });
  assert.deepEqual(desktop.failReasons, []);
  assert.match(desktop.warnReasons.join(" "), /1 horizontally scrolling container/);
});

test("clipped text and mid-word breaks are warnings, not failures", () => {
  const res = evaluateLayout(
    {
      ...cleanRaw,
      textClips: [{ selector: "span.syn-badge", text: "Degraded", kind: "ellipsis" }],
      midWordBreaks: [{ selector: "td.syn-mono", word: "23:13:00" }],
    },
    { width: 390 }
  );
  assert.deepEqual(res.failReasons, []);
  assert.equal(res.textWarnings.length, 2);
  assert.match(res.warnReasons.join(" "), /2 text warning/);
});

test("summarizeAxe keeps rule, impact, help, node count and at most 3 truncated targets", () => {
  const longHtml = `<div class="${"a".repeat(400)}">`;
  const results = {
    violations: [
      {
        id: "color-contrast",
        impact: "serious",
        help: "Elements must meet minimum color contrast ratio thresholds",
        helpUrl: "https://dequeuniversity.com/rules/axe/4.10/color-contrast",
        nodes: [1, 2, 3, 4].map((i) => ({ target: [`#n${i}`], html: longHtml })),
      },
    ],
  };
  const sum = summarizeAxe(results);
  assert.equal(sum.nodes, 4);
  assert.equal(sum.violations.length, 1);
  const v = sum.violations[0];
  assert.equal(v.id, "color-contrast");
  assert.equal(v.impact, "serious");
  assert.equal(v.nodes, 4);
  assert.equal(v.targets.length, 3);
  assert.equal(v.targets[0].selector, "#n1");
  assert.ok(v.targets[0].html.length <= 200);
  assert.deepEqual(summarizeAxe({ violations: [] }), { violations: [], nodes: 0 });
});

test("truncate shortens long strings with an ellipsis", () => {
  assert.equal(truncate("abc", 10), "abc");
  assert.equal(truncate("abcdefghij", 5).length, 5);
  assert.ok(truncate("abcdefghij", 5).endsWith("…"));
});

test("401 on /api/ is expected only while signed out", () => {
  assert.match(isExpectedHttpFailure({ url: "http://127.0.0.1:1/api/v2/auth/login", status: 401 }, { phase: "anonymous" }), /signed out/);
  assert.equal(isExpectedHttpFailure({ url: "http://127.0.0.1:1/api/v2/modules", status: 401 }, { phase: "session" }), null);
  assert.equal(isExpectedHttpFailure({ url: "http://127.0.0.1:1/api/v2/modules", status: 500 }, { phase: "anonymous" }), null);
  assert.equal(isExpectedHttpFailure({ url: "http://127.0.0.1:1/assets/app.js", status: 401 }, { phase: "anonymous" }), null);
});

test("browser 'Failed to load resource' console noise for expected 401s is filtered", () => {
  const text = "Failed to load resource: the server responded with a status of 401 (Unauthorized)";
  assert.ok(isExpectedConsoleError(text, { phase: "anonymous" }));
  assert.ok(!isExpectedConsoleError(text, { phase: "session" }));
  assert.ok(!isExpectedConsoleError("Uncaught TypeError: x is undefined", { phase: "anonymous" }));
});

test("classifyRow maps findings to pass / warn / fail", () => {
  const layout = evaluateLayout(cleanRaw, { width: 390 });
  const noConsole = { errors: [], failedRequests: [] };
  const axeClean = { violations: [], nodes: 0 };
  assert.deepEqual(classifyRow({ axe: axeClean, layout, console: noConsole, langOk: true }), { status: "pass", reasons: [] });

  const warnLayout = evaluateLayout({ ...cleanRaw, textClips: [{ selector: "b", text: "t", kind: "clipped" }] }, { width: 390 });
  assert.equal(classifyRow({ axe: axeClean, layout: warnLayout, console: noConsole, langOk: true }).status, "warn");

  const axeBad = { violations: [{ id: "color-contrast", nodes: 2 }], nodes: 2 };
  const failed = classifyRow({ axe: axeBad, layout: warnLayout, console: noConsole, langOk: true });
  assert.equal(failed.status, "fail");
  assert.match(failed.reasons.join(" "), /axe: color-contrast \(2\)/);

  const consoleBad = { errors: [{ type: "pageerror", text: "boom" }], failedRequests: [{ url: "/api/v2/x", status: 500 }] };
  assert.match(classifyRow({ axe: axeClean, layout, console: consoleBad, langOk: true }).reasons.join(" "), /1 console error.*1 failed request/);
  assert.match(classifyRow({ axe: axeClean, layout, console: noConsole, langOk: false }).reasons.join(" "), /lang/);
  assert.equal(classifyRow({ error: "Timeout 10000ms exceeded" }).status, "fail");
});
