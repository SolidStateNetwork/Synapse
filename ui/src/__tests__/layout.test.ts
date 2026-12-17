import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// Source-level layout ratchets for the 390 px browser verification (P3a widgets/status views).
const css = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
const statusViews = readFileSync(new URL("../components/StatusViews.tsx", import.meta.url), "utf8");
const healthViews = readFileSync(new URL("../components/HealthViews.tsx", import.meta.url), "utf8");
const healthForms = readFileSync(new URL("../components/HealthForms.tsx", import.meta.url), "utf8");
const healthHostsSection = readFileSync(
  new URL("../components/HealthHostsSection.tsx", import.meta.url),
  "utf8"
);
const alertsViews = readFileSync(new URL("../components/AlertsViews.tsx", import.meta.url), "utf8");
const alertsForms = readFileSync(new URL("../components/AlertsForms.tsx", import.meta.url), "utf8");
const dashboardViews = readFileSync(new URL("../components/DashboardViews.tsx", import.meta.url), "utf8");
const projectViews = readFileSync(new URL("../components/ProjectsAndTokensViews.tsx", import.meta.url), "utf8");
const tableSources: Record<string, string> = {
  "StatusViews.tsx": statusViews,
  "HealthViews.tsx": healthViews,
  "HealthHostsSection.tsx": healthHostsSection,
  "AlertsViews.tsx": alertsViews,
  "DashboardViews.tsx": dashboardViews,
  "ProjectsAndTokensViews.tsx": projectViews,
};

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

// scripts/ui-check found modules/projects/nodes/audit/jobs tables scrolling horizontally at 390 px.
test("every data table stacks on compact viewports and labels its cells", () => {
  for (const [file, source] of Object.entries(tableSources)) {
    const tables = source.match(/<table className="[^"]*"/g) ?? [];
    assert.ok(tables.length > 0, `${file}: expected tables`);
    for (const table of tables) {
      assert.match(table, /syn-table-stack/, `${file}: ${table}`);
    }
    for (const cell of source.match(/<td\b[^>]*>/g) ?? []) {
      assert.ok(/data-label=|colSpan=/.test(cell), `${file}: cell without data-label: ${cell}`);
    }
  }
});

test("scrollable table wrappers are keyboard-focusable named regions", () => {
  for (const [file, source] of Object.entries(tableSources)) {
    const wraps = source.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
    assert.ok(wraps.length > 0, `${file}: expected table wrappers`);
    for (const wrap of wraps) {
      assert.match(wrap, /role="region"/, `${file}: ${wrap}`);
      assert.match(wrap, /tabIndex=\{0\}/, `${file}: ${wrap}`);
      assert.match(wrap, /aria-label(?:ledby)?=/, `${file}: ${wrap}`);
    }
  }
});

test("monospace table cells never use break-all on their own", () => {
  for (const [file, source] of Object.entries(tableSources)) {
    assert.doesNotMatch(source, /<td className="syn-mono"/, `${file}: use syn-mono syn-ref or syn-mono syn-nowrap`);
  }
});

test("the audit table gets the full card width instead of sharing a grid row", () => {
  const panel = dashboardViews.slice(dashboardViews.indexOf("export function AuditAndJobsAdminPanel"));
  assert.match(panel, /return \(\s*<div className="syn-stack">/);
});

test("snapshot preview renders an empty-state text instead of an empty list", () => {
  assert.match(statusViews, /snapshot\.components\.length === 0/);
  assert.match(ruleBody(".syn-snapshot p", css), /margin:\s*0/);
});

test("projects inline rename keeps project ID slugs unbroken on desktop without starving sibling columns", () => {
  const projectIdRule = ruleBody(".syn-project-id", css);
  assert.match(projectIdRule, /word-break:\s*normal/);
  assert.match(projectIdRule, /overflow-wrap:\s*break-word/);
  assert.doesNotMatch(projectIdRule, /overflow-wrap:\s*anywhere/);
  assert.ok(
    css.indexOf(".syn-project-id {") > css.indexOf(".syn-ref {"),
    ".syn-project-id must override .syn-ref min-content collapse"
  );

  const tableInputRule = ruleBody(".syn-table-input", css);
  assert.match(tableInputRule, /min-width:\s*8rem/);

  assert.match(projectViews, /className="syn-mono syn-ref syn-project-id"/);
  const renameInputs = projectViews.match(/className="syn-input syn-table-input"/g) ?? [];
  assert.equal(renameInputs.length, 2, "expected both inline project rename inputs to use syn-table-input");
  assert.match(projectViews, /className="syn-nowrap">\{slugPatternToken\}/);
});

test("health monitor ID HTML pattern compiles with Unicode sets and never uses window.confirm", () => {
  assert.doesNotMatch(healthViews, /\bconfirm\s*\(/);
  assert.doesNotMatch(healthForms, /\bconfirm\s*\(/);
  const idInput = healthForms.match(/<input\s+id=\{fid\("id"\)\}[^>]*>/)?.[0];
  assert.ok(idInput, "health monitor id input exists");
  const pattern = idInput.match(/pattern="([^"]+)"/)?.[1];
  assert.ok(pattern, "health monitor id input declares a pattern");
  const expression = new RegExp(`^(?:${pattern})$`, "v");
  for (const value of ["local-http", "edge-01", "ab", `a${"0".repeat(47)}`]) {
    assert.equal(expression.test(value), true, value);
  }
  for (const value of ["a", "-bad", "Upper", "bad_id", `a${"0".repeat(48)}`]) {
    assert.equal(expression.test(value), false, value);
  }
});

test("HealthHostsSection enforces stacked tables, data-labels, aria-label scroll regions, non-wrapping badges, unbroken slugs, and zero window.confirm", () => {
  assert.doesNotMatch(healthHostsSection, /\bconfirm\s*\(/);
  const tables = healthHostsSection.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 2, "expected hosts summary table and host metrics history table");
  for (const table of tables) {
    assert.match(table, /syn-table\s+syn-table-stack/);
  }
  const wraps = healthHostsSection.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 2, "expected two focusable scroll wrappers");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(healthHostsSection, /badgeClassForHostOnline\([^)]+\)\}\s+syn-nowrap/);
  assert.match(healthHostsSection, /syn-mono syn-ref syn-project-id/);
  assert.match(healthViews, /<HealthHostsSection\b/);
});

test("AlertsViews and AlertsForms enforce stacked tables, focusable scroll regions, /v-valid slug patterns, badge nowrap, unbroken slugs, and zero window.confirm", () => {
  assert.doesNotMatch(alertsViews, /\bconfirm\s*\(/);
  assert.doesNotMatch(alertsForms, /\bconfirm\s*\(/);

  const tables = alertsViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4, "expected incidents, rules, silences, and deliveries tables");
  for (const table of tables) {
    assert.match(table, /syn-table\s+syn-table-stack/);
  }

  const wraps = alertsViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4, "expected four focusable scroll wrappers in AlertsViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }

  assert.match(alertsViews, /syn-mono syn-ref syn-project-id/);
  assert.match(alertsViews, /syn-nowrap/);
  assert.match(alertsViews, /<ConfirmModal\b/);

  const patterns = [...alertsForms.matchAll(/pattern="([^"]+)"/g)].map((m) => m[1]);
  assert.ok(patterns.length >= 2, "expected HTML pattern attributes on rule and silence ID inputs");
  for (const pattern of patterns) {
    const expression = new RegExp(`^(?:${pattern})$`, "v");
    assert.equal(expression.test("health-down-01"), true);
    assert.equal(expression.test("BAD_ID"), false);
  }
});
