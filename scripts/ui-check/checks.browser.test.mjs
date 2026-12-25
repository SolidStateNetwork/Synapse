// Real-browser self-test: proves that checks.mjs detects axe violations, overflow and console errors.
// Skips itself (with a clear message) when the apps/core-web Playwright install or Chromium is missing.
import assert from "node:assert/strict";
import http from "node:http";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { chromiumLaunchOptions, probePlaywright } from "./browser.mjs";
import { classifyRow, createConsoleCollector, evaluateLayout, measureLayout, runAxe } from "./checks.mjs";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
const probe = probePlaywright(REPO_ROOT);
const skip = probe.ok ? false : `Chromium/Playwright unavailable: ${probe.reason}`;

const BROKEN = `<!doctype html><html lang="en"><head><title>broken</title>
<style>
body { margin: 0; font: 16px sans-serif; background: #ffffff; }
.low { color: #bbbbbb; background: #ffffff; }
.wide { width: 620px; height: 20px; background: #003366; }
.wrap { overflow-x: auto; }
.wrap table { width: 900px; }
.clip { width: 60px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; display: inline-block; }
.break { width: 40px; overflow-wrap: anywhere; display: inline-block; }
</style></head><body><main>
<h1>Broken fixture</h1>
<p class="low">Low contrast text that axe must flag.</p>
<div class="wide">wide</div>
<div class="wrap"><table><tr><td>cell</td></tr></table></div>
<span class="clip">A very long badge label</span>
<span class="break">Timestamp2026</span>
<script>console.error("fixture console error");</script>
</main></body></html>`;

const CLEAN = `<!doctype html><html lang="en"><head><title>clean</title>
<style>body { margin: 0; font: 16px sans-serif; background: #ffffff; color: #111111; }</style>
</head><body><main><h1>Clean fixture</h1><p>Readable text.</p></main></body></html>`;

async function withFixtureServer(fn) {
  const server = http.createServer((req, res) => {
    res.setHeader("Content-Type", "text/html; charset=utf-8");
    res.end(req.url === "/clean" ? CLEAN : BROKEN);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    return await fn(`http://127.0.0.1:${server.address().port}`);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

test("checks flag axe, document overflow, scroll containers, text warnings and console errors", { skip }, async () => {
  const { chromium, AxeBuilder } = probe;
  const browser = await chromium.launch(chromiumLaunchOptions(process.env, probe.executablePath));
  try {
    await withFixtureServer(async (base) => {
      const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } });
      const page = await ctx.newPage();
      const collector = createConsoleCollector(page, () => "session");
      await page.goto(`${base}/broken`);
      await page.getByRole("heading", { name: "Broken fixture" }).waitFor();

      const layout = evaluateLayout(await page.evaluate(measureLayout, { maxItems: 10 }), { width: 390 });
      const axe = await runAxe(page, AxeBuilder);
      const consoleRes = collector.drain();
      const row = classifyRow({ axe, layout, console: consoleRes, langOk: true });

      assert.ok(axe.violations.some((v) => v.id === "color-contrast"), JSON.stringify(axe.violations.map((v) => v.id)));
      assert.ok(layout.overflow.documentOverflowPx >= 200, `doc overflow ${layout.overflow.documentOverflowPx}`);
      assert.ok(layout.overflow.offViewport.some((o) => o.selector.includes("wide")), JSON.stringify(layout.overflow.offViewport));
      assert.ok(layout.overflow.scrollContainers.some((c) => c.selector.includes("wrap")), JSON.stringify(layout.overflow.scrollContainers));
      assert.ok(layout.textWarnings.some((w) => w.kind === "clipped"), JSON.stringify(layout.textWarnings));
      assert.ok(layout.textWarnings.some((w) => w.kind === "mid-word"), JSON.stringify(layout.textWarnings));
      assert.ok(consoleRes.errors.some((e) => e.text.includes("fixture console error")));
      assert.equal(row.status, "fail");
      await ctx.close();
    });
  } finally {
    await browser.close();
  }
});

test("a clean fixture passes every check", { skip }, async () => {
  const { chromium, AxeBuilder } = probe;
  const browser = await chromium.launch(chromiumLaunchOptions(process.env, probe.executablePath));
  try {
    await withFixtureServer(async (base) => {
      const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } });
      const page = await ctx.newPage();
      const collector = createConsoleCollector(page, () => "session");
      await page.goto(`${base}/clean`);
      await page.getByRole("heading", { name: "Clean fixture" }).waitFor();
      const layout = evaluateLayout(await page.evaluate(measureLayout, { maxItems: 10 }), { width: 390 });
      const axe = await runAxe(page, AxeBuilder);
      const row = classifyRow({ axe, layout, console: collector.drain(), langOk: true });
      assert.deepEqual(row, { status: "pass", reasons: [] });
      await ctx.close();
    });
  } finally {
    await browser.close();
  }
});
