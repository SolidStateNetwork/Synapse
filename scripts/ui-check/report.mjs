// Result aggregation, Markdown summary, console line and exit-code logic (pure, unit-tested).

export function shotName({ id, role, width, lang }) {
  return `${id}-${role}-${width}-${lang}.png`;
}

export function utcStamp(date = new Date()) {
  return date.toISOString().replace(/[-:]/g, "").replace(/\.\d{3}Z$/, "Z");
}

function overflowCount(row) {
  const o = row.overflow || {};
  return (o.documentOverflowPx > 1 ? 1 : 0) + (o.offViewportTotal ?? (o.offViewport || []).length) + (o.scrollContainers || []).length;
}

export function computeTotals(rows, expectedAbsent = [], roleChecks = []) {
  const count = (status) => rows.filter((r) => r.status === status).length;
  return {
    views: rows.length,
    pass: count("pass"),
    fail: count("fail"),
    warn: count("warn"),
    axeViolations: rows.reduce((n, r) => n + (r.axe?.violations?.length || 0), 0),
    axeNodes: rows.reduce((n, r) => n + (r.axe?.nodes || 0), 0),
    overflowFindings: rows.reduce((n, r) => n + overflowCount(r), 0),
    consoleErrors: rows.reduce((n, r) => n + (r.console?.errors?.length || 0) + (r.console?.failedRequests?.length || 0), 0),
    textWarnings: rows.reduce((n, r) => n + (r.textWarnings?.length || 0), 0),
    expectedAbsentFailures: expectedAbsent.filter((e) => !e.absent).length,
    roleCheckFailures: roleChecks.filter((c) => !c.ok).length,
  };
}

export function buildResult({ meta, rows, expectedAbsent = [], roleChecks = [], notCovered = [] }) {
  return { meta, totals: computeTotals(rows, expectedAbsent, roleChecks), views: rows, expectedAbsent, roleChecks, notCovered };
}

function hasFindings(result) {
  const t = result.totals;
  return t.views === 0 || t.fail > 0 || t.expectedAbsentFailures > 0 || t.roleCheckFailures > 0;
}

/** 0 = clean (warnings allowed) or --warn-only; 1 = findings. Usage/start errors (2) are handled by run.mjs. */
export function exitCodeFor(result, { warnOnly }) {
  if (warnOnly) return 0;
  return hasFindings(result) ? 1 : 0;
}

export function overallLabel(result) {
  if (hasFindings(result)) return "FAIL";
  return result.totals.warn > 0 ? "PASS (with warnings)" : "PASS";
}

function cell(value) {
  return String(value ?? "").replace(/\|/g, "\\|").replace(/\r?\n/g, " ");
}

function axeCell(row) {
  const v = row.axe?.violations || [];
  if (v.length === 0) return "0 / 0";
  return `${v.map((x) => x.id).join(", ")} / ${row.axe.nodes}`;
}

function findingLines(row) {
  const lines = [];
  for (const reason of row.reasons || []) lines.push(`- ${cell(reason)}`);
  for (const v of row.axe?.violations || []) {
    lines.push(`- axe \`${v.id}\` (${v.impact ?? "n/a"}, ${v.nodes} node(s)): ${cell(v.help)}`);
    for (const t of v.targets || []) lines.push(`  - \`${cell(t.selector)}\` — \`${cell(t.html)}\``);
  }
  const o = row.overflow || {};
  for (const e of o.offViewport || []) lines.push(`- beyond viewport by ${e.overflowPx}px: \`${cell(e.selector)}\` ${cell(e.text)}`);
  for (const c of o.scrollContainers || []) lines.push(`- scrolls horizontally (${c.scrollWidth}px in ${c.clientWidth}px): \`${cell(c.selector)}\``);
  for (const w of row.textWarnings || []) lines.push(`- text ${w.kind}: \`${cell(w.selector)}\` "${cell(w.text)}"`);
  for (const e of row.console?.errors || []) lines.push(`- ${e.type}: ${cell(e.text)}`);
  for (const r of row.console?.failedRequests || []) lines.push(`- request ${r.method ?? ""} ${cell(r.url)} -> ${r.status ?? r.error}`);
  if (row.error) lines.push(`- error: ${cell(row.error)}`);
  return lines;
}

export function renderSummary(result) {
  const { meta, totals } = result;
  const out = [];
  out.push("# Embedded UI browser check", "");
  out.push(`- Date: ${meta.timestamp}`);
  out.push(`- Commit: \`${meta.gitSha}\` (${meta.branch ?? "unknown branch"}), mode: \`${meta.mode}\``);
  out.push(`- Matrix: widths ${meta.widths.join("/")} · languages ${meta.langs.join("/")} · roles ${meta.roles.join("/")} · modules ${(meta.modules || []).join(",") || "n/a"}`);
  if (meta.browser) out.push(`- Tooling: ${meta.browser}`);
  if (meta.durationMs != null) out.push(`- Duration: ${(meta.durationMs / 1000).toFixed(1)} s`);
  if (meta.phasesMs && Object.keys(meta.phasesMs).length) {
    out.push(`- Phases: ${Object.entries(meta.phasesMs).map(([k, v]) => `${k.replace(/Ms$/, "")} ${(v / 1000).toFixed(1)} s`).join(" · ")}`);
  }
  out.push(`- Result: **${overallLabel(result)}** — ${totals.pass}/${totals.views} clean, ${totals.fail} failing, ${totals.warn} warnings`);
  out.push(`- axe (WCAG 2.1 AA): ${totals.axeViolations} violation(s), ${totals.axeNodes} node(s) · overflow findings: ${totals.overflowFindings} · console/request errors: ${totals.consoleErrors} · text warnings: ${totals.textWarnings}`);
  out.push("");
  out.push("| id | role | width | lang | status | axe rules/nodes | overflow px | warnings | screenshot |");
  out.push("| :-- | :-- | --: | :-- | :-- | :-- | --: | --: | :-- |");
  for (const r of result.views) {
    out.push(
      `| ${cell(r.id)} | ${r.role} | ${r.width} | ${r.lang} | ${r.status} | ${cell(axeCell(r))} | ${r.overflow?.documentOverflowPx ?? 0} | ${r.textWarnings?.length ?? 0} | ${cell(r.screenshot ?? "")} |`
    );
  }
  out.push("", "## Findings", "");
  const bad = result.views.filter((r) => r.status !== "pass");
  if (bad.length === 0) out.push("No failing or warning views.");
  for (const r of bad) {
    out.push(`### ${r.id} · ${r.role} · ${r.width} · ${r.lang} — ${r.status}`, "", ...findingLines(r), "");
  }
  if (result.expectedAbsent.length) {
    out.push("", "## Expected absent", "", "| tab | role | result |", "| :-- | :-- | :-- |");
    for (const e of result.expectedAbsent) out.push(`| ${e.view} | ${e.role} | ${e.absent ? "absent (expected)" : "PRESENT (unexpected)"} |`);
  }
  if (result.roleChecks.length) {
    out.push("", "## Role checks", "");
    for (const c of result.roleChecks) out.push(`- ${c.ok ? "ok" : "FAILED"} \`${c.id}\`: ${cell(c.detail)}`);
  }
  out.push("", "## Not covered", "");
  if (result.notCovered.length === 0) out.push("- Nothing recorded.");
  for (const n of result.notCovered) out.push(`- ${cell(n)}`);
  out.push("");
  return out.join("\n");
}

export function consoleLine(result, reportPath) {
  const t = result.totals;
  return `UI CHECK: ${t.pass}/${t.views} clean, ${t.fail} failing, ${t.warn} warnings; report: ${reportPath}`;
}
