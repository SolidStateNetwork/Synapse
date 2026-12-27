// Visits planned views per (width, language, role) context and records one result row per capture.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { loginViaForm, newViewContext } from "./browser.mjs";
import { createTranslator } from "./catalog.mjs";
import { classifyRow, createConsoleCollector, evaluateLayout, measureLayout, runAxe, truncate } from "./checks.mjs";
import { shotName } from "./report.mjs";
import { ADMIN_ONLY_TABS, TAB_LABELS } from "./views.mjs";

const VIEW_TIMEOUT_MS = 15000;

function displayPath(repoRoot, file) {
  const rel = path.relative(repoRoot, file);
  return rel.startsWith("..") || path.isAbsolute(rel) ? file : rel.split(path.sep).join("/");
}

function makeHelpers({
  page,
  base,
  catalogs,
  lang,
  seeded,
  hostsSeeded,
  alertsSeeded,
  logsSeeded,
  aiSeeded,
  backupsSeeded,
  panicSeeded,
  stacksSeeded,
  deploySeeded,
  edgeSeeded,
  securitySeeded,
  stage6Seeded,
  archiveSeeded,
  checkBackupSecretLeak,
  checkPanicSecretLeak,
  checkStacksSecretLeak,
  checkDeploySecretLeak,
  checkEdgeSecretLeak,
  checkSecuritySecretLeak,
  checkStage6SecretLeak,
  checkArchiveSecretLeak,
  checkReadinessSecretLeak,
  checkCockpitSecretLeak,
}) {
  const tr = createTranslator(catalogs, lang);
  const nav = () => page.getByRole("navigation", { name: tr.re("app.nav_label") });
  return {
    page,
    seeded,
    hostsSeeded,
    alertsSeeded,
    logsSeeded,
    aiSeeded,
    backupsSeeded,
    panicSeeded,
    stacksSeeded,
    deploySeeded,
    edgeSeeded,
    securitySeeded,
    stage6Seeded,
    archiveSeeded,
    hasBackupSecretLeak: async () =>
      Boolean(
        checkBackupSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasPanicSecretLeak: async () =>
      Boolean(
        checkPanicSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasStacksSecretLeak: async () =>
      Boolean(
        checkStacksSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasDeploySecretLeak: async () =>
      Boolean(
        checkDeploySecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasEdgeSecretLeak: async () =>
      Boolean(
        checkEdgeSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasSecuritySecretLeak: async () =>
      Boolean(
        checkSecuritySecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasStage6SecretLeak: async () =>
      Boolean(
        checkStage6SecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasArchiveSecretLeak: async () =>
      Boolean(
        checkArchiveSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasReadinessSecretLeak: async () =>
      Boolean(
        checkReadinessSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    hasCockpitSecretLeak: async () =>
      Boolean(
        checkCockpitSecretLeak?.(
          await page.evaluate(() => `${document.documentElement.outerHTML}\n${document.body.textContent}`)
        )
      ),
    t: tr.t,
    re: tr.re,
    goto: (p) => page.goto(base + p),
    tab: (id) => nav().getByRole("button", { name: tr.re(TAB_LABELS[id]) }).click(),
    tabCount: (id) => nav().getByRole("button", { name: tr.re(TAB_LABELS[id]) }).count(),
    throwawaySecret: () => crypto.randomBytes(12).toString("base64url"),
  };
}

async function capture(h, { view, role, width, lang, ctx }) {
  const started = performance.now();
  const file = path.join(ctx.shotsDir, shotName({ id: view.id, role: role === "anonymous" ? "anon" : role, width, lang }));
  const row = { id: view.id, role, width, lang, status: "pass", reasons: [], screenshot: displayPath(ctx.repoRoot, file) };
  let axe = { violations: [], nodes: 0 };
  let layout = evaluateLayout({ innerWidth: width, scrollWidth: width }, { width });
  let langOk = true;
  let error = null;
  try {
    await view.prepare(h);
    await h.page.waitForLoadState("networkidle");
    await h.page.screenshot({ path: file, fullPage: true });
    axe = await runAxe(h.page, ctx.AxeBuilder);
    if (axe.engine) ctx.versions.axeCore = axe.engine;
    layout = evaluateLayout(await h.page.evaluate(measureLayout, { maxItems: 10 }), { width });
    langOk = (await h.page.evaluate(() => document.documentElement.lang)) === lang;
    if (view.facts) row.facts = await view.facts(h);
  } catch (err) {
    error = truncate(err?.message || String(err), 500);
    await h.page.screenshot({ path: file, fullPage: true }).catch(() => {});
  }
  try {
    if (!error && view.cleanup) await view.cleanup(h);
  } catch (err) {
    error = `cleanup failed: ${truncate(err?.message || String(err), 300)}`;
  }
  if (error) await h.goto("/").catch(() => {});
  const consoleRes = ctx.collector.drain();
  const cls = classifyRow({ axe, layout, console: consoleRes, langOk, error });
  Object.assign(row, {
    status: cls.status,
    reasons: cls.reasons,
    axe: { violations: axe.violations, nodes: axe.nodes },
    overflow: layout.overflow,
    textWarnings: layout.textWarnings,
    console: consoleRes,
    langOk,
    durationMs: Math.round(performance.now() - started),
  });
  if (error) row.error = error;
  ctx.log(`[ui-check] ${row.status.padEnd(4)} ${view.id} · ${role} · ${width} · ${lang}${row.reasons.length ? ` — ${row.reasons.join("; ")}` : ""}`);
  return row;
}

/**
 * Runs one browser context: optional UI login for `role`, operator admin-tab absence checks, then every
 * planned view in registry order. Returns { rows, expectedAbsent }.
 */
export async function runGroup(ctx, { width, lang, role, items, creds }) {
  const context = await newViewContext(ctx.browser, { width, lang });
  context.setDefaultTimeout(VIEW_TIMEOUT_MS);
  const page = await context.newPage();
  // Signed out until the UI login succeeds; expected 401s are only tolerated in this phase.
  let phase = "anonymous";
  const collector = createConsoleCollector(page, () => phase);
  const h = makeHelpers({
    page,
    base: ctx.base,
    catalogs: ctx.catalogs,
    lang,
    seeded: ctx.seeded,
    hostsSeeded: ctx.hostsSeeded,
    alertsSeeded: ctx.alertsSeeded,
    logsSeeded: ctx.logsSeeded,
    aiSeeded: ctx.aiSeeded,
    backupsSeeded: ctx.backupsSeeded,
    panicSeeded: ctx.panicSeeded,
    stacksSeeded: ctx.stacksSeeded,
    deploySeeded: ctx.deploySeeded,
    edgeSeeded: ctx.edgeSeeded,
    securitySeeded: ctx.securitySeeded,
    stage6Seeded: ctx.stage6Seeded,
    archiveSeeded: ctx.archiveSeeded,
    checkBackupSecretLeak: ctx.checkBackupSecretLeak,
    checkPanicSecretLeak: ctx.checkPanicSecretLeak,
    checkStacksSecretLeak: ctx.checkStacksSecretLeak,
    checkDeploySecretLeak: ctx.checkDeploySecretLeak,
    checkEdgeSecretLeak: ctx.checkEdgeSecretLeak,
    checkSecuritySecretLeak: ctx.checkSecuritySecretLeak,
    checkStage6SecretLeak: ctx.checkStage6SecretLeak,
    checkArchiveSecretLeak: ctx.checkArchiveSecretLeak,
    checkReadinessSecretLeak: ctx.checkReadinessSecretLeak,
    checkCockpitSecretLeak: ctx.checkCockpitSecretLeak,
  });
  const local = { ...ctx, collector };
  const rows = [];
  const expectedAbsent = [];
  try {
    if (role !== "anonymous") {
      try {
        await loginViaForm(h, creds);
      } catch (err) {
        const message = `login as ${role} failed: ${truncate(err?.message || String(err), 300)}`;
        for (const { view } of items) {
          rows.push({ id: view.id, role, width, lang, status: "fail", reasons: [message], error: message, axe: { violations: [], nodes: 0 }, overflow: {}, textWarnings: [], console: collector.drain() });
        }
        ctx.log(`[ui-check] fail ${message} (${width} · ${lang})`);
        return { rows, expectedAbsent };
      }
      phase = "session";
      if (role === "operator") {
        for (const tab of ADMIN_ONLY_TABS) expectedAbsent.push({ role, view: tab, width, lang, absent: (await h.tabCount(tab)) === 0 });
      }
    }
    for (const { view } of items) rows.push(await capture(h, { view, role, width, lang, ctx: local }));
  } finally {
    await context.close().catch(() => {});
  }
  return { rows, expectedAbsent };
}

/** Admin must see every seeded widget, the operator only those without an admin-only role restriction. */
export function widgetRoleCheck(rows, seedFacts) {
  const tiles = (role) => rows.filter((r) => r.id === "widgets" && r.role === role && r.facts).map((r) => r.facts.widgetTiles);
  const admin = tiles("admin");
  const operator = tiles("operator");
  if (!seedFacts || admin.length === 0 || operator.length === 0) return null;
  const expectAdmin = seedFacts.widgets;
  const expectOperator = seedFacts.widgets - seedFacts.adminOnlyWidgets;
  const ok = admin.every((n) => n === expectAdmin) && operator.every((n) => n === expectOperator) && expectOperator < expectAdmin;
  return {
    id: "widgets-role-filter",
    ok,
    admin: [...new Set(admin)],
    operator: [...new Set(operator)],
    detail: `admin sees ${[...new Set(admin)].join("/")} tile(s) (expected ${expectAdmin}), operator sees ${[...new Set(operator)].join("/")} (expected ${expectOperator})`,
  };
}

/** Admin sees monitor CRUD forms/buttons; operator sees identical monitor & host telemetry rows with zero create/edit/delete controls. */
export function healthRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "health" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.healthMonitors || admin.length === 0 || operator.length === 0) return null;
  const expectMonitors = seedFacts.healthMonitors;
  const expectHosts = seedFacts.healthHosts;
  const hostsMatch = (f) => expectHosts === undefined || f.hosts === expectHosts;
  const adminOk = admin.every(
    (f) =>
      f.monitors === expectMonitors &&
      hostsMatch(f) &&
      f.createForms === 1 &&
      f.editButtons === expectMonitors &&
      f.deleteButtons === expectMonitors &&
      f.readOnlyHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      f.monitors === expectMonitors &&
      hostsMatch(f) &&
      f.createForms === 0 &&
      f.editButtons === 0 &&
      f.deleteButtons === 0 &&
      f.readOnlyHint === 1
  );
  const hostNote = expectHosts === undefined ? "" : ` and ${expectHosts} host(s)`;
  return {
    id: "health-role-readonly",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectMonitors} monitor(s)${hostNote} + create/edit/delete controls (${adminOk ? "ok" : "mismatch"}), operator sees ${expectMonitors} monitor(s)${hostNote} read-only with 0 create/edit/delete controls (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees Alerts CRUD/channel/briefing controls + Ack; operator sees identical rules/silences/incidents + Ack and 0 admin controls. */
export function alertsRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "alerts" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.alertRules || admin.length === 0 || operator.length === 0) return null;
  const expectRules = seedFacts.alertRules;
  const expectSilences = seedFacts.alertSilences ?? 0;
  const adminOk = admin.every(
    (f) =>
      f.rules === expectRules &&
      f.silences === expectSilences &&
      f.incidents >= 1 &&
      f.ackButtons >= 1 &&
      f.generateBriefingButtons === 1 &&
      f.ruleCreateForms === 1 &&
      f.silenceForms === 1 &&
      f.channelForms === 1 &&
      f.ruleEditButtons === expectRules &&
      f.ruleDeleteButtons === expectRules &&
      f.silenceDeleteButtons === expectSilences &&
      f.channelActionButtons >= 3 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      f.rules === expectRules &&
      f.silences === expectSilences &&
      f.incidents >= 1 &&
      f.ackButtons >= 1 &&
      f.generateBriefingButtons === 0 &&
      f.ruleCreateForms === 0 &&
      f.silenceForms === 0 &&
      f.channelForms === 0 &&
      f.ruleEditButtons === 0 &&
      f.ruleDeleteButtons === 0 &&
      f.silenceDeleteButtons === 0 &&
      f.channelActionButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "alerts-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectRules} rule(s), ${expectSilences} silence(s), Ack + CRUD/channel/briefing controls (${adminOk ? "ok" : "mismatch"}); operator sees read-only tables + Ack and 0 admin forms/buttons (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees saved-query & bookmark CRUD controls + live query/burst; operator sees identical rows + live query/burst and 0 CRUD controls. */
export function logsRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "logs" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.logQueries || admin.length === 0 || operator.length === 0) return null;
  const expectQueries = seedFacts.logQueries;
  const expectBookmarks = seedFacts.logBookmarks ?? 0;
  const sharedOk = (f) =>
    f.queries === expectQueries &&
    f.bookmarks === expectBookmarks &&
    f.runQueryButtons === 1 &&
    f.evaluateBurstButtons === 1 &&
    f.loadQueryButtons === expectQueries &&
    f.jumpBookmarkButtons === expectBookmarks &&
    f.scrubbedEntries >= 1 &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.queryCreateForms === 1 &&
      f.bookmarkForms === 1 &&
      f.queryEditButtons === expectQueries &&
      f.queryDeleteButtons === expectQueries &&
      f.bookmarkDeleteButtons === expectBookmarks &&
      f.bookmarkTimestampButtons >= 1 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.queryCreateForms === 0 &&
      f.bookmarkForms === 0 &&
      f.queryEditButtons === 0 &&
      f.queryDeleteButtons === 0 &&
      f.bookmarkDeleteButtons === 0 &&
      f.bookmarkTimestampButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "logs-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectQueries} saved query(ies), ${expectBookmarks} bookmark(s), scrubbed query/burst + CRUD controls (${adminOk ? "ok" : "mismatch"}); operator sees identical rows + live query/burst and 0 CRUD controls (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees AI CRUD + MCP Keys section; operator sees chat/providers/budgets/usage read-only with 0 MCP keys or admin forms. */
export function aiRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "ai" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.aiProviders || admin.length === 0 || operator.length === 0) return null;
  const expectProviders = seedFacts.aiProviders;
  const expectBudgets = seedFacts.aiBudgets ?? 0;
  const expectKeys = seedFacts.aiMcpKeys ?? 0;
  const sharedOk = (f) =>
    f.providers === expectProviders &&
    f.budgets === expectBudgets &&
    f.usageRows >= 1 &&
    f.messages >= 2 &&
    f.chatSendButtons === 1 &&
    f.newConvForms === 1 &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.convDeleteButtons === 1 &&
      f.providerCreateForms === 1 &&
      f.providerEditButtons === expectProviders &&
      f.providerDeleteButtons === expectProviders &&
      f.budgetForms === 1 &&
      f.budgetDeleteButtons === expectBudgets &&
      f.mcpKeysSection === 1 &&
      f.mcpKeyRows === expectKeys &&
      f.mcpKeyCreateForms === 1 &&
      f.mcpKeyRevokeButtons === expectKeys &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.convDeleteButtons === 0 &&
      f.providerCreateForms === 0 &&
      f.providerEditButtons === 0 &&
      f.providerDeleteButtons === 0 &&
      f.budgetForms === 0 &&
      f.budgetDeleteButtons === 0 &&
      f.mcpKeysSection === 0 &&
      f.mcpKeyRows === 0 &&
      f.mcpKeyCreateForms === 0 &&
      f.mcpKeyRevokeButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "ai-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectProviders} provider(s), ${expectBudgets} budget(s), ${expectKeys} MCP key(s) + CRUD controls (${adminOk ? "ok" : "mismatch"}); operator sees chat/providers/budgets/usage read-only with 0 MCP keys and 0 admin controls (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees Backups CRUD/run/verify/drill/evaluate-due controls; operator sees identical rows read-only with 0 mutating controls or PBS secret leaks. */
export function backupsRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "backups" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.backupPolicies || admin.length === 0 || operator.length === 0) return null;
  const expectPolicies = seedFacts.backupPolicies;
  const expectRuns = seedFacts.backupRuns ?? 0;
  const expectVerify = seedFacts.backupVerifyResults ?? 0;
  const expectDrills = seedFacts.backupDrills ?? 0;
  const sharedOk = (f) =>
    f.policies === expectPolicies &&
    f.runs >= expectRuns &&
    f.verifyResults >= expectVerify &&
    f.drills >= expectDrills &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.evaluateDueButtons === 1 &&
      f.policyCreateForms === 1 &&
      f.policyEditButtons === expectPolicies &&
      f.policyDeleteButtons === expectPolicies &&
      f.runButtons >= 1 &&
      f.verifyButtons >= (expectVerify > 0 ? 1 : 0) &&
      f.drillButtons >= (expectRuns > 0 ? 1 : 0) &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.evaluateDueButtons === 0 &&
      f.policyCreateForms === 0 &&
      f.policyEditButtons === 0 &&
      f.policyDeleteButtons === 0 &&
      f.runButtons === 0 &&
      f.verifyButtons === 0 &&
      f.drillButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "backups-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectPolicies} policy(ies), ${expectRuns} run(s), ${expectVerify} PBS result(s), ${expectDrills} drill(s) + CRUD/run/verify/drill controls and 0 leaked secrets (${adminOk ? "ok" : "mismatch"}); operator sees identical rows read-only with 0 mutating controls and 0 leaked secrets (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees Panic TOTP/transition/bundle/drill controls; operator sees identical tables read-only with 0 mutating controls or TOTP secret leaks. */
export function panicRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "panic" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.panicStates || admin.length === 0 || operator.length === 0) return null;
  const expectStates = seedFacts.panicStates;
  const expectActions = seedFacts.panicActions ?? 0;
  const expectDrills = seedFacts.panicDrills ?? 0;
  const expectVerifications = seedFacts.panicVerifications ?? 0;
  const sharedOk = (f) =>
    f.states >= expectStates &&
    f.actions >= expectActions &&
    f.drills >= expectDrills &&
    f.verifications >= expectVerifications &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.totpEnrollForms === 1 &&
      f.totpEnrollButtons === 1 &&
      f.transitionForms === 1 &&
      f.transitionButtons === 1 &&
      f.bundleExportButtons === 1 &&
      f.drillRunButtons === 1 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.totpEnrollForms === 0 &&
      f.totpEnrollButtons === 0 &&
      f.transitionForms === 0 &&
      f.transitionButtons === 0 &&
      f.bundleExportButtons === 0 &&
      f.drillRunButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "panic-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectStates} state(s), ${expectActions} action(s), ${expectDrills} drill(s), ${expectVerifications} verification(s) + TOTP/transition/bundle/drill controls and 0 leaked seeds (${adminOk ? "ok" : "mismatch"}); operator sees identical tables read-only with 0 mutating controls and 0 leaked seeds (${operatorOk ? "ok" : "mismatch"})`,
  };
}

export function stacksRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "stacks" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.stacks || admin.length === 0 || operator.length === 0) return null;
  const expectDefs = seedFacts.stacks;
  const expectRevs = seedFacts.stackRevisions ?? 0;
  const expectDeps = seedFacts.stackDeployments ?? 0;
  const sharedOk = (f) =>
    f.definitions >= expectDefs &&
    f.revisions >= expectRevs &&
    f.deployments >= expectDeps &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.newButtons === 1 &&
      f.editButtons === expectDefs &&
      f.deleteButtons === expectDefs &&
      f.secretSaveButtons === 1 &&
      f.deployButtons === 1 &&
      f.webhookRotateButtons === 1 &&
      f.legacyImportButtons === 1 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.newButtons === 0 &&
      f.editButtons === 0 &&
      f.deleteButtons === 0 &&
      f.secretSaveButtons === 0 &&
      f.deployButtons === 0 &&
      f.webhookRotateButtons === 0 &&
      f.legacyImportButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "stacks-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectDefs} stack(s), >=${expectRevs} rev(s), >=${expectDeps} deploy(s) + CRUD/secret/deploy/webhook/legacy controls and 0 leaked secrets (${adminOk ? "ok" : "mismatch"}); operator sees identical tables read-only with 0 mutating controls and 0 leaked secrets (${operatorOk ? "ok" : "mismatch"})`,
  };
}

export function deployRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "deploy" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.deployPipelines || admin.length === 0 || operator.length === 0) return null;
  const expectPipes = seedFacts.deployPipelines;
  const expectRels = seedFacts.deployReleases ?? 0;
  const expectChks = seedFacts.deployCanaryChecks ?? 0;
  const expectRbs = seedFacts.deployRollbacks ?? 0;
  const sharedOk = (f) =>
    f.pipelines >= expectPipes &&
    f.releases >= expectRels &&
    f.canaryChecks >= expectChks &&
    f.rollbacks >= expectRbs &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.newButtons === 1 &&
      f.editButtons === expectPipes &&
      f.deleteButtons === expectPipes &&
      f.rolloutButtons === 1 &&
      f.rollbackButtons === 1 &&
      f.topologySignButtons === 1 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.newButtons === 0 &&
      f.editButtons === 0 &&
      f.deleteButtons === 0 &&
      f.rolloutButtons === 0 &&
      f.rollbackButtons === 0 &&
      f.topologySignButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "deploy-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectPipes} pipeline(s), >=${expectRels} release(s), >=${expectChks} canary(s), >=${expectRbs} rollback(s) + CRUD/rollout/rollback/topology controls and 0 leaked secrets (${adminOk ? "ok" : "mismatch"}); operator sees identical tables read-only with 0 mutating controls and 0 leaked secrets (${operatorOk ? "ok" : "mismatch"})`,
  };
}

export function edgeRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "edge" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.edgeAdapters || admin.length === 0 || operator.length === 0) return null;
  const expectAdapters = seedFacts.edgeAdapters;
  const expectRoutes = seedFacts.edgeRoutes ?? 0;
  const expectDns = seedFacts.edgeDnsRecords ?? 0;
  const expectCerts = seedFacts.edgeCertificates ?? 0;
  const expectDeletes = expectAdapters + expectRoutes + expectDns + expectCerts;
  const sharedOk = (f) =>
    f.adapters === expectAdapters &&
    f.routes === expectRoutes &&
    f.dnsRecords === expectDns &&
    f.certificates === expectCerts &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.newAdapterButtons === 1 &&
      f.probeButtons === expectAdapters &&
      f.editButtons === expectAdapters &&
      f.deleteButtons === expectDeletes &&
      f.evalCertButtons === 1 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.newAdapterButtons === 0 &&
      f.probeButtons === 0 &&
      f.editButtons === 0 &&
      f.deleteButtons === 0 &&
      f.evalCertButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "edge-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectAdapters} adapter(s), ${expectRoutes} route(s), ${expectDns} dns, ${expectCerts} cert(s) + CRUD/probe/eval controls and 0 leaked secrets/URLs (${adminOk ? "ok" : "mismatch"}); operator sees identical tables read-only with 0 mutating controls and 0 leaked secrets/URLs (${operatorOk ? "ok" : "mismatch"})`,
  };
}

export function secopsRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "secops" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.securityLapiTargets || admin.length === 0 || operator.length === 0) return null;
  const expectTargets = seedFacts.securityLapiTargets;
  const expectFim = seedFacts.securityFimBaselines ?? 0;
  const expectBlocklist = seedFacts.securityBlocklist ?? 0;
  const expectFindings = seedFacts.securityFindings ?? 0;
  const expectOpenFindings = seedFacts.securityOpenFindings ?? expectFindings;
  const expectScores = seedFacts.securityScores ?? 0;
  const expectDeletes = expectScores + expectTargets + expectFim + expectBlocklist + expectFindings;
  const sharedOk = (f) =>
    f.scores === expectScores &&
    f.lapiTargets === expectTargets &&
    f.fimBaselines === expectFim &&
    f.blocklist === expectBlocklist &&
    f.findings === expectFindings &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.newLapiButtons === 1 &&
      f.probeButtons === expectTargets &&
      f.editButtons === expectTargets &&
      f.deleteButtons === expectDeletes &&
      f.evalFimButtons === expectFim &&
      f.resolveFindingButtons === expectOpenFindings &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.newLapiButtons === 0 &&
      f.probeButtons === 0 &&
      f.editButtons === 0 &&
      f.deleteButtons === 0 &&
      f.evalFimButtons === 0 &&
      f.resolveFindingButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "secops-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectScores} score(s), ${expectTargets} LAPI target(s), ${expectFim} FIM baseline(s), ${expectBlocklist} blocklist, ${expectFindings} finding(s) + CRUD/probe/eval/resolve controls and 0 leaked secrets/URLs (${adminOk ? "ok" : "mismatch"}); operator sees identical tables/scores read-only with 0 mutating controls and 0 leaked secrets/URLs (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees Automation CRUD/run/rotate/deploy/apply/governance controls; operator sees identical tables read-only with 0 mutating controls or webhook/blueprint secret leaks. */
export function automationRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "automation" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  const s6 = seedFacts?.stage6;
  if (!s6?.playbooks || admin.length === 0 || operator.length === 0) return null;
  const expectDeps = s6.blueprints ?? 1;
  const expectPbs = s6.playbooks;
  const expectUpds = s6.updatePlans ?? 0;
  const expectProjRows = 1 + (s6.projectNodes ?? 0) + (s6.cartridges ?? 0) + (s6.lexiconDocs ?? 0);
  const sharedOk = (f) =>
    f.blueprints >= expectDeps &&
    f.playbooks === expectPbs &&
    f.updatePlans === expectUpds &&
    f.projectRows >= expectProjRows &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.newPlaybookButtons === 1 &&
      f.runButtons === expectPbs &&
      f.rotateButtons === expectPbs &&
      f.editButtons === expectPbs &&
      f.deleteButtons >= expectPbs &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.newPlaybookButtons === 0 &&
      f.runButtons === 0 &&
      f.rotateButtons === 0 &&
      f.editButtons === 0 &&
      f.deleteButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "automation-role-rbac",
    ok: adminOk && operatorOk,
    detail: `admin sees ${expectDeps} blueprint dep(s), ${expectPbs} playbook(s), ${expectUpds} update plan(s), >=${expectProjRows} project governance row(s) + CRUD/run/rotate/apply controls and 0 leaked secrets (${adminOk ? "ok" : "mismatch"}); operator sees identical tables read-only with 0 mutating controls and 0 leaked secrets (${operatorOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees Archive CRUD/prune/verify/snapshot-export controls; operator sees identical tables + report export and 0 snapshot export or mutating controls. */
export function archiveRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "archive" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.archivePolicies || admin.length === 0 || operator.length === 0) return null;
  const expectPolicies = seedFacts.archivePolicies;
  const expectRollups = seedFacts.archiveRollups ?? 0;
  const expectSnapshots = seedFacts.archiveSnapshots ?? 0;
  const expectReports = seedFacts.archiveReports ?? 0;
  const sharedOk = (f) =>
    f.policies === expectPolicies &&
    f.rollups === expectRollups &&
    f.snapshots === expectSnapshots &&
    f.reports >= expectReports &&
    f.reportExportButtons === f.reports * 2 &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.newPolicyButtons === 1 &&
      f.pruneButtons === 1 + expectPolicies &&
      f.editButtons === expectPolicies &&
      f.verifyButtons === expectSnapshots &&
      f.snapshotExportButtons === expectSnapshots &&
      f.deleteButtons === expectPolicies + expectRollups + expectSnapshots + f.reports &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.newPolicyButtons === 0 &&
      f.pruneButtons === 0 &&
      f.editButtons === 0 &&
      f.verifyButtons === 0 &&
      f.snapshotExportButtons === 0 &&
      f.deleteButtons === 0 &&
      f.operatorHint === 1
  );
  const adminRepCounts = [...new Set(admin.map((f) => f.reports))];
  const opRepCounts = [...new Set(operator.map((f) => f.reports))];
  const parityOk = adminRepCounts.length === 1 && opRepCounts.length === 1 && adminRepCounts[0] === opRepCounts[0];
  return {
    id: "archive-role-rbac",
    ok: adminOk && operatorOk && parityOk,
    detail: `admin sees ${expectPolicies} policy(ies), ${expectRollups} rollup(s), ${expectSnapshots} snapshot(s), ${adminRepCounts.join("/")} report(s) + CRUD/prune/verify/export controls and 0 leaked secrets (${adminOk ? "ok" : "mismatch"}); operator sees identical tables + report export with 0 snapshot exports/mutating controls and 0 leaked secrets (${operatorOk && parityOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees 8-track matrix, slots/checkpoints, history, exports, and update/eval forms; operator is read-only with exports and 0 forms/controls. */
export function readinessRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "readiness" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.readinessHttpChecks || admin.length === 0 || operator.length === 0) return null;
  const httpOk = seedFacts.readinessHttpChecks.ok === true;
  const sharedOk = (f) =>
    f.tracks === 8 &&
    f.slots >= 1 &&
    f.history >= 1 &&
    f.exportButtons === 2 &&
    f.advisoryBanner === 1 &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.stageForms === 1 &&
      f.evalForms === 1 &&
      f.applyButtons === 1 &&
      f.rollbackButtons === 1 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.stageForms === 0 &&
      f.evalForms === 0 &&
      f.applyButtons === 0 &&
      f.rollbackButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "readiness-role-rbac",
    ok: httpOk && adminOk && operatorOk,
    detail: `admin sees 8 tracks, slots/history, 2 exports, advisory banner + stage/eval/apply/rollback controls (${adminOk ? "ok" : "mismatch"}); operator sees read-only tables + 2 exports and 0 mutating controls (${operatorOk ? "ok" : "mismatch"}); live HTTP security probes (${httpOk ? "ok" : "mismatch"})`,
  };
}

/** Admin sees Cockpit SVG chart, tables, dual-role downloads, and mutating forms/actions; operator is read-only with dual-role downloads and 0 mutating controls. */
export function cockpitRoleCheck(rows, seedFacts) {
  const byRole = (role) => rows.filter((r) => r.id === "cockpit" && r.role === role && r.facts).map((r) => r.facts);
  const admin = byRole("admin");
  const operator = byRole("operator");
  if (!seedFacts?.cockpitHttpChecks || admin.length === 0 || operator.length === 0) return null;
  const httpOk = seedFacts.cockpitHttpChecks.ok === true;
  const expectSvcs = seedFacts.cockpitServices ?? 0;
  const expectUpgs = seedFacts.cockpitUpgrades ?? 0;
  const expectGws = seedFacts.cockpitGateways ?? 0;
  const expectExps = seedFacts.cockpitExports ?? 0;
  const sharedOk = (f) =>
    f.svgCharts >= 1 &&
    f.services >= expectSvcs &&
    f.upgrades >= expectUpgs &&
    f.gateways >= expectGws &&
    f.exports >= expectExps &&
    f.downloadButtons === 2 &&
    f.boundaryBanner === 1 &&
    f.rawSecretLeaks === 0;
  const adminOk = admin.every(
    (f) =>
      sharedOk(f) &&
      f.persistExportButtons === 1 &&
      f.serviceForms === 1 &&
      f.upgradeForms === 1 &&
      f.gatewayForms === 1 &&
      f.serviceActionButtons === expectSvcs * 3 &&
      f.upgradeActionButtons === expectUpgs * 2 &&
      f.gatewayToggleButtons === expectGws &&
      f.gatewayActionButtons === expectGws * 3 &&
      f.operatorHint === 0
  );
  const operatorOk = operator.every(
    (f) =>
      sharedOk(f) &&
      f.persistExportButtons === 0 &&
      f.serviceForms === 0 &&
      f.upgradeForms === 0 &&
      f.gatewayForms === 0 &&
      f.serviceActionButtons === 0 &&
      f.upgradeActionButtons === 0 &&
      f.gatewayToggleButtons === 0 &&
      f.gatewayActionButtons === 0 &&
      f.operatorHint === 1
  );
  return {
    id: "cockpit-role-rbac",
    ok: httpOk && adminOk && operatorOk,
    detail: `admin sees SVG chart, ${expectSvcs} svc/${expectUpgs} upg/${expectGws} gw/${expectExps} exp, 2 downloads, boundary banner + 3 forms/actions incl. toggle and 0 secret leaks (${adminOk ? "ok" : "mismatch"}); operator sees read-only tables + 2 downloads and 0 mutating controls (${operatorOk ? "ok" : "mismatch"}); live HTTP security probes (${httpOk ? "ok" : "mismatch"})`,
  };
}

export function ensureDir(dir) {
  fs.mkdirSync(dir, { recursive: true });
  return dir;
}
