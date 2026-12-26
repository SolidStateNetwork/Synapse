import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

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
const logsViews = readFileSync(new URL("../components/LogsViews.tsx", import.meta.url), "utf8");
const logsForms = readFileSync(new URL("../components/LogsForms.tsx", import.meta.url), "utf8");
const aiViews = readFileSync(new URL("../components/AIViews.tsx", import.meta.url), "utf8");
const aiForms = readFileSync(new URL("../components/AIForms.tsx", import.meta.url), "utf8");
const aiChatSection = readFileSync(new URL("../components/AIChatSection.tsx", import.meta.url), "utf8");
const backupsViews = readFileSync(new URL("../components/BackupsViews.tsx", import.meta.url), "utf8");
const backupsForms = readFileSync(new URL("../components/BackupsForms.tsx", import.meta.url), "utf8");
const panicViews = readFileSync(new URL("../components/PanicViews.tsx", import.meta.url), "utf8");
const panicForms = readFileSync(new URL("../components/PanicForms.tsx", import.meta.url), "utf8");
const stacksViews = readFileSync(new URL("../components/StacksViews.tsx", import.meta.url), "utf8");
const stacksForms = readFileSync(new URL("../components/StacksForms.tsx", import.meta.url), "utf8");
const deployViews = readFileSync(new URL("../components/DeployViews.tsx", import.meta.url), "utf8");
const deployForms = readFileSync(new URL("../components/DeployForms.tsx", import.meta.url), "utf8");
const deployActionsForms = readFileSync(new URL("../components/DeployActionsForms.tsx", import.meta.url), "utf8");
const edgeViews = readFileSync(new URL("../components/EdgeViews.tsx", import.meta.url), "utf8");
const edgeForms = readFileSync(new URL("../components/EdgeForms.tsx", import.meta.url), "utf8");
const edgeActionsForms = readFileSync(new URL("../components/EdgeActionsForms.tsx", import.meta.url), "utf8");
const secViews = readFileSync(new URL("../components/SecurityViews.tsx", import.meta.url), "utf8");
const secForms = readFileSync(new URL("../components/SecurityForms.tsx", import.meta.url), "utf8");
const secActionsForms = readFileSync(new URL("../components/SecurityActionsForms.tsx", import.meta.url), "utf8");
const automationViews = readFileSync(new URL("../components/AutomationViews.tsx", import.meta.url), "utf8");
const automationForms = readFileSync(new URL("../components/AutomationForms.tsx", import.meta.url), "utf8");
const automationProjects = readFileSync(new URL("../components/AutomationProjectsSection.tsx", import.meta.url), "utf8");
const archiveViews = readFileSync(new URL("../components/ArchiveViews.tsx", import.meta.url), "utf8");
const archiveForms = readFileSync(new URL("../components/ArchiveForms.tsx", import.meta.url), "utf8");
const archiveActionsForms = readFileSync(new URL("../components/ArchiveActionsForms.tsx", import.meta.url), "utf8");
const dashboardViews = readFileSync(new URL("../components/DashboardViews.tsx", import.meta.url), "utf8");
const projectViews = readFileSync(new URL("../components/ProjectsAndTokensViews.tsx", import.meta.url), "utf8");
const tableSources: Record<string, string> = {
  "StatusViews.tsx": statusViews,
  "HealthViews.tsx": healthViews,
  "HealthHostsSection.tsx": healthHostsSection,
  "AlertsViews.tsx": alertsViews,
  "LogsViews.tsx": logsViews,
  "AIViews.tsx": aiViews,
  "BackupsViews.tsx": backupsViews,
  "PanicViews.tsx": panicViews,
  "StacksViews.tsx": stacksViews,
  "DeployViews.tsx": deployViews,
  "EdgeViews.tsx": edgeViews,
  "SecurityViews.tsx": secViews,
  "AutomationViews.tsx": automationViews,
  "ArchiveViews.tsx": archiveViews,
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

test("LogsViews and LogsForms enforce stacked tables, focusable scroll regions, /v-valid slug patterns, zero raw hex colors, and zero window.confirm", () => {
  assert.doesNotMatch(logsViews, /\bconfirm\s*\(/);
  assert.doesNotMatch(logsForms, /\bconfirm\s*\(/);
  assert.doesNotMatch(logsViews, /#[0-9a-fA-F]{3,8}\b/);
  assert.doesNotMatch(logsForms, /#[0-9a-fA-F]{3,8}\b/);

  const tables = logsViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 3, "expected live entries, saved queries, and bookmarks tables in LogsViews");
  for (const table of tables) {
    assert.match(table, /syn-table\s+syn-table-stack/);
  }

  const wraps = logsViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 3, "expected three focusable scroll wrappers in LogsViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }

  assert.match(logsViews, /syn-mono syn-pre-wrap/);
  assert.match(logsViews, /syn-mono syn-ref syn-project-id/);
  assert.match(logsViews, /<ConfirmModal\b/);
  assert.match(css, /\.syn-badge-danger\b/);
  assert.match(css, /\.syn-badge-muted\b/);

  const patterns = [...logsForms.matchAll(/pattern="([^"]+)"/g)].map((m) => m[1]);
  assert.ok(patterns.length >= 2, "expected HTML pattern attributes on saved-query and bookmark ID inputs");
  for (const pattern of patterns) {
    const expression = new RegExp(`^(?:${pattern})$`, "v");
    assert.equal(expression.test("demo-workspace-errors"), true);
    assert.equal(expression.test("BAD_ID"), false);
  }

  // Regression guard: never clobber HTMLFormElement / Node prototype properties (e.g. form.contains, form.id, form.name, form.target)
  assert.doesNotMatch(
    logsForms,
    /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
    "LogsForms inputs must use prefixed log_* names to avoid clobbering HTMLFormElement DOM methods"
  );
});

test("AIViews, AIForms, and AIChatSection enforce stacked tables, focusable regions, /v-valid patterns, admin-only mcp-keys fetch guard, zero HTML injection, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["AIViews.tsx", aiViews],
    ["AIForms.tsx", aiForms],
    ["AIChatSection.tsx", aiChatSection],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(
      src,
      /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
      `${name}: inputs must use prefixed ai_* names`
    );
  }

  const tables = aiViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4, "expected providers, budgets, usage, and admin-only MCP keys tables in AIViews");
  for (const table of tables) {
    assert.match(table, /syn-table\s+syn-table-stack/);
  }
  const wraps = aiViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4, "expected four focusable scroll wrappers in AIViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(aiViews, /isAdmin \? listAIMCPKeys\(\) : Promise\.resolve\(null\)/);
  assert.match(aiViews, /<ConfirmModal\b/);
  assert.match(aiChatSection, /role="log"/);
  assert.match(aiChatSection, /syn-pre-wrap/);

  const patterns = [...aiForms.matchAll(/pattern="([^"]+)"/g)].map((m) => m[1]);
  assert.ok(patterns.length >= 2, "expected HTML pattern attributes on provider ID and budget scope inputs");
  for (const pattern of patterns) {
    const expression = new RegExp(`^(?:${pattern})$`, "v");
    assert.equal(expression.test("local-openai"), true);
    assert.equal(expression.test("BAD_ID"), false);
  }
});

test("BackupsViews and BackupsForms enforce stacked tables, focusable regions, /v-valid patterns, prefixed names, ConfirmModal, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["BackupsViews.tsx", backupsViews],
    ["BackupsForms.tsx", backupsForms],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(
      src,
      /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
      `${name}: inputs must use prefixed backup_* names`
    );
  }

  const tables = backupsViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4, "expected policies, runs, PBS verify results, and restore drills tables in BackupsViews");
  for (const table of tables) {
    assert.match(table, /syn-table\s+syn-table-stack/);
  }
  const wraps = backupsViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4, "expected four focusable scroll wrappers in BackupsViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(backupsViews, /syn-mono syn-ref syn-project-id/);
  assert.match(backupsViews, /<ConfirmModal\b/);
  assert.match(backupsForms, /pattern=\{BACKUP_POLICY_ID_PATTERN\}/);
  assert.match(backupsForms, /pattern=\{BACKUP_PBS_SLUG_PATTERN\}/);
});

test("PanicViews and PanicForms enforce stacked tables, focusable regions, /v-valid patterns, prefixed names, ConfirmModal, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["PanicViews.tsx", panicViews],
    ["PanicForms.tsx", panicForms],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(
      src,
      /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
      `${name}: inputs must use prefixed panic_* names`
    );
  }
  const tables = panicViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4, "expected states, actions, drills, and verifications tables in PanicViews");
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = panicViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4, "expected four focusable scroll wrappers in PanicViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(panicViews, /syn-mono syn-ref syn-project-id/);
  assert.match(panicViews, /<ConfirmModal\b/);
  assert.match(panicForms, /pattern=\{PANIC_NODE_SLUG_PATTERN\}/);
  assert.match(panicForms, /pattern=\{PANIC_TOTP_CODE_PATTERN\}/);
});

test("StacksViews and StacksForms enforce stacked tables, focusable regions, /v-valid patterns, prefixed names, ConfirmModal, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["StacksViews.tsx", stacksViews],
    ["StacksForms.tsx", stacksForms],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(
      src,
      /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
      `${name}: inputs must use prefixed stack_* names`
    );
  }
  const tables = stacksViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 3, "expected definitions, revisions, and deployments tables in StacksViews");
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = stacksViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 3, "expected three focusable scroll wrappers in StacksViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(stacksViews, /syn-mono syn-ref syn-project-id/);
  assert.match(stacksViews, /<ConfirmModal\b/);
  assert.match(stacksForms, /pattern=\{STACK_SLUG_PATTERN\}/);
  assert.match(stacksForms, /pattern=\{STACK_ENV_KEY_PATTERN\}/);
});

test("DeployViews, DeployForms, and DeployActionsForms enforce 4 stacked tables, focusable regions, /v-valid patterns, prefixed names, ConfirmModal, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["DeployViews.tsx", deployViews],
    ["DeployForms.tsx", deployForms],
    ["DeployActionsForms.tsx", deployActionsForms],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(
      src,
      /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
      `${name}: inputs must use prefixed deploy_* names`
    );
  }
  const tables = deployViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4, "expected pipelines, releases, canary checks, and rollbacks tables in DeployViews");
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = deployViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4, "expected four focusable scroll wrappers in DeployViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(deployViews, /syn-mono syn-ref syn-project-id/);
  assert.match(deployViews, /<ConfirmModal\b/);
  assert.match(deployForms, /pattern=\{DEPLOY_SLUG_PATTERN\}/);
  assert.match(deployActionsForms, /pattern=\{DEPLOY_SHA256_PATTERN\}/);
});

test("EdgeViews, EdgeForms, and EdgeActionsForms enforce 4 stacked tables, focusable regions, /v patterns, zero HTML injection, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["EdgeViews.tsx", edgeViews],
    ["EdgeForms.tsx", edgeForms],
    ["EdgeActionsForms.tsx", edgeActionsForms],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(
      src,
      /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/,
      `${name}: inputs must use prefixed edge_* names`
    );
  }
  const tables = edgeViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4, "expected adapters, routes, dns, and certs tables in EdgeViews");
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = edgeViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4, "expected four focusable scroll wrappers in EdgeViews");
  for (const wrap of wraps) {
    assert.match(wrap, /role="region"/);
    assert.match(wrap, /tabIndex=\{0\}/);
    assert.match(wrap, /aria-label=/);
  }
  assert.match(edgeViews, /syn-mono syn-ref syn-project-id/);
  assert.match(edgeViews, /<ConfirmModal\b/);
  assert.match(edgeViews, /id="edge-delete-approval-id"/);
  assert.match(edgeForms, /pattern=\{EDGE_SLUG_PATTERN\}/);
  assert.match(edgeActionsForms, /pattern=\{EDGE_SLUG_PATTERN\}/);
});

test("SecurityViews, SecurityForms, and SecurityActionsForms enforce 4 stacked tables, focusable regions, /v patterns, prefixed names, ConfirmModal, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [["SecurityViews.tsx", secViews], ["SecurityForms.tsx", secForms], ["SecurityActionsForms.tsx", secActionsForms]] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    assert.doesNotMatch(src, /\bname="(?:contains|id|name|target|action|method|elements|submit|reset)"/, `${name}: inputs must use prefixed secops_* names`);
  }
  const tables = secViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4);
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = secViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4);
  for (const wrap of wraps) assert.match(wrap, /role="region" tabIndex=\{0\} aria-label=/);
  assert.match(secViews, /<ConfirmModal\b/);
  assert.match(secViews, /id="secops-delete-approval-id"/);
  assert.match(secForms, /pattern=\{SECURITY_SLUG_PATTERN\}/);
  assert.match(secActionsForms, /pattern=\{SECURITY_SLUG_PATTERN\}/);
});

test("AutomationViews, AutomationForms, and AutomationProjectsSection enforce 4 stacked tables, focusable regions, prefixed stage6_ names, patterns, ConfirmModal, zero hex, and zero window.confirm", () => {
  for (const [name, src] of [
    ["AutomationViews.tsx", automationViews],
    ["AutomationForms.tsx", automationForms],
    ["AutomationProjectsSection.tsx", automationProjects],
  ] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    const names = [...src.matchAll(/\bname="([^"]+)"/g)].map((m) => m[1]);
    for (const inputName of names) {
      assert.match(inputName, /^stage6_/, `${name}: input name ${inputName} must be prefixed stage6_`);
    }
  }
  assert.doesNotMatch(automationProjects, /<table\b/, "AutomationProjectsSection must not add extra tables");
  const tables = automationViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4);
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = automationViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4);
  for (const wrap of wraps) assert.match(wrap, /role="region" tabIndex=\{0\} aria-label=/);
  assert.match(automationViews, /<ConfirmModal\b/);
  assert.match(automationViews, /id="automation-delete-approval-id"/);
  assert.match(automationForms, /pattern=\{STAGE6_SLUG_PATTERN\}/);
  assert.match(automationForms, /pattern=\{STAGE6_SHA256_PATTERN\}/);
});

test("ArchiveViews, ArchiveForms, and ArchiveActionsForms enforce 4 stacked tables, archive_ names, patterns, ConfirmModal, admin-only snapshot export, 0 hex/confirm/HTML", () => {
  for (const [name, src] of [["ArchiveViews.tsx", archiveViews], ["ArchiveForms.tsx", archiveForms], ["ArchiveActionsForms.tsx", archiveActionsForms]] as const) {
    assert.doesNotMatch(src, /\bconfirm\s*\(/, `${name}: window.confirm forbidden`);
    assert.doesNotMatch(src, /#[0-9a-fA-F]{3,8}\b/, `${name}: raw hex forbidden`);
    assert.doesNotMatch(src, /dangerouslySetInnerHTML/, `${name}: raw HTML injection forbidden`);
    for (const m of src.matchAll(/\bname="([^"]+)"/g)) {
      assert.match(m[1], /^archive_/, `${name}: input name ${m[1]} must be prefixed archive_`);
    }
  }
  const tables = archiveViews.match(/<table className="[^"]*"/g) ?? [];
  assert.equal(tables.length, 4);
  for (const table of tables) assert.match(table, /syn-table\s+syn-table-stack/);
  const wraps = archiveViews.match(/<div className="syn-table-wrap"[^>]*>/g) ?? [];
  assert.equal(wraps.length, 4);
  for (const wrap of wraps) assert.match(wrap, /role="region" tabIndex=\{0\} aria-label=/);
  assert.match(archiveViews, /<ConfirmModal\b/);
  assert.match(archiveViews, /if \(!isAdmin\) return;/);
  assert.match(archiveForms, /pattern=\{ARCHIVE_SLUG_PATTERN\}/);
  assert.match(archiveActionsForms, /pattern=\{ARCHIVE_SHA256_PATTERN\}/);
});

test("every file in ui/src stays strictly < 600 lines with 0 raw hex literals in TS/TSX and frozen CSS hex ceiling", () => {
  const srcRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  const hexRe = /(?<![A-Za-z0-9_-])#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})(?![0-9a-fA-F_-])/g;

  function walk(dir: string): string[] {
    const out: string[] = [];
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) out.push(...walk(full));
      else if (/\.(?:ts|tsx|css)$/.test(entry.name)) out.push(full);
    }
    return out;
  }

  for (const file of walk(srcRoot)) {
    const rel = path.relative(srcRoot, file).split(path.sep).join("/");
    const text = readFileSync(file, "utf8");
    const lines = text.length === 0 ? 0 : text.endsWith("\n") ? text.split("\n").length - 1 : text.split("\n").length;
    assert.ok(lines < 600, `ui/src/${rel} has ${lines} lines (must stay < 600)`);
    const hexCount = (text.match(hexRe) ?? []).length;
    if (rel === "styles.css") {
      assert.ok(hexCount <= 18, `ui/src/styles.css hex literal ceiling exceeded (${hexCount} > 18)`);
    } else {
      assert.equal(hexCount, 0, `ui/src/${rel} must contain 0 raw hex colors, found ${hexCount}`);
    }
  }
});
