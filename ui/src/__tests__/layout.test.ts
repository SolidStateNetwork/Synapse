import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// Source-level layout ratchets for the 390 px browser verification (P3a widgets/status views).
const css = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
const statusViews = readFileSync(new URL("../components/StatusViews.tsx", import.meta.url), "utf8");

function ruleBody(selector: string, source: string): string {
  const start = source.indexOf(`${selector} {`);
  assert.notEqual(start, -1, `missing CSS rule ${selector}`);
  return source.slice(start, source.indexOf("}", start));
}

function compactMediaBlock(source: string): string {
  const start = source.indexOf("@media (max-width: 640px)");
  assert.notEqual(start, -1, "missing compact (max-width: 640px) media block");
  return source.slice(start);
}

test("status badges never wrap inside their pill", () => {
  assert.match(ruleBody(".syn-badge", css), /white-space:\s*nowrap/);
});

test("compact viewports stack status tables instead of hiding columns behind horizontal scroll", () => {
  const compact = compactMediaBlock(css);
  assert.match(compact, /\.syn-table-stack td\s*\{[^}]*display:\s*block/);
  assert.match(compact, /\.syn-table-stack td\[data-label\]::before\s*\{[^}]*content:\s*attr\(data-label\)/);
  const tables = statusViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 2);
  for (const table of tables) {
    assert.match(table, /syn-table-stack/);
  }
});

test("every status table data cell carries a stacked-layout label", () => {
  const cells = statusViews.match(/<td\b[^>]*>/g) ?? [];
  assert.ok(cells.length >= 8, `expected status table cells, found ${cells.length}`);
  for (const cell of cells) {
    assert.ok(/data-label=|colSpan=/.test(cell), `cell without data-label: ${cell}`);
  }
});

test("timestamps and internal references do not break mid-word", () => {
  assert.match(ruleBody(".syn-nowrap", css), /white-space:\s*nowrap/);
  assert.match(ruleBody(".syn-ref", css), /word-break:\s*normal/);
  assert.ok(css.indexOf(".syn-nowrap {") > css.indexOf(".syn-mono {"), ".syn-nowrap must override .syn-mono");
  assert.ok(css.indexOf(".syn-ref {") > css.indexOf(".syn-mono {"), ".syn-ref must override .syn-mono");
  assert.doesNotMatch(statusViews, /<td className="syn-mono">/);
  assert.match(statusViews, /className="syn-mono syn-ref"/);
});

test("snapshot preview renders an empty-state text instead of an empty list", () => {
  assert.match(statusViews, /snapshot\.components\.length === 0/);
  assert.match(ruleBody(".syn-snapshot p", css), /margin:\s*0/);
});
