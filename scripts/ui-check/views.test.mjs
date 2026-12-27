// Registry drift tests: every App.tsx tab needs a registered view, and every view is well-formed.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { loadCatalogs } from "./catalog.mjs";
import { aiRoleCheck, alertsRoleCheck, archiveRoleCheck, automationRoleCheck, backupsRoleCheck, cockpitRoleCheck, deployRoleCheck, edgeRoleCheck, healthRoleCheck, logsRoleCheck, panicRoleCheck, readinessRoleCheck, secopsRoleCheck, stacksRoleCheck } from "./matrix.mjs";
import { ADMIN_ONLY_TABS, ALL_ROLES, TAB_LABELS, VIEWS, planViews } from "./views.mjs";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");

function tabIdsFromApp() {
  const src = fs.readFileSync(path.join(REPO_ROOT, "ui", "src", "App.tsx"), "utf8");
  const m = src.match(/type\s+TabID\s*=\s*([^;]+);/);
  assert.ok(m, "ui/src/App.tsx must declare `type TabID = ...;`");
  const ids = [...m[1].matchAll(/"([a-z0-9_-]+)"/g)].map((x) => x[1]);
  assert.ok(ids.length > 0, "TabID union must list string literals");
  return ids;
}

test("every TabID in ui/src/App.tsx has at least one registered view", () => {
  const registered = new Set(VIEWS.filter((v) => v.tab).map((v) => v.tab));
  const missing = tabIdsFromApp().filter((id) => !registered.has(id));
  assert.deepEqual(missing, [], `register a view in scripts/ui-check/views.mjs for: ${missing.join(", ")}`);
});

test("TAB_LABELS covers exactly the TabID union", () => {
  assert.deepEqual(Object.keys(TAB_LABELS).sort(), tabIdsFromApp().sort());
});

test("view ids are unique and every view declares roles, phase, description and prepare()", () => {
  const ids = VIEWS.map((v) => v.id);
  assert.equal(new Set(ids).size, ids.length, `duplicate ids: ${ids.filter((id, i) => ids.indexOf(id) !== i)}`);
  for (const v of VIEWS) {
    assert.match(v.id, /^[a-z0-9-]+$/, `${v.id}: id must be lowercase kebab-case`);
    assert.ok(Array.isArray(v.roles) && v.roles.length > 0, `${v.id}: roles required`);
    for (const r of v.roles) assert.ok(ALL_ROLES.includes(r), `${v.id}: unknown role ${r}`);
    assert.ok(["pre-setup", "anonymous", "session"].includes(v.phase), `${v.id}: phase`);
    if (v.phase !== "session") assert.deepEqual(v.roles, ["anonymous"], `${v.id}: signed-out views use role anonymous`);
    if (v.phase === "session") assert.ok(!v.roles.includes("anonymous"), `${v.id}: session views need a signed-in role`);
    assert.equal(typeof v.description, "string");
    assert.ok(v.description.length > 10, `${v.id}: description`);
    assert.equal(typeof v.prepare, "function", `${v.id}: prepare()`);
    if (v.tab) assert.ok(v.tab in TAB_LABELS, `${v.id}: tab ${v.tab} unknown`);
  }
});

test("admin-only tabs are never registered for the operator role", () => {
  for (const v of VIEWS.filter((x) => ADMIN_ONLY_TABS.includes(x.tab))) {
    assert.deepEqual(v.roles, ["admin"], `${v.id} must be admin-only`);
  }
});

test("every catalog key a view relies on exists in both de and en", () => {
  const { en, de } = loadCatalogs(REPO_ROOT);
  const keys = new Set([...Object.values(TAB_LABELS), ...VIEWS.flatMap((v) => v.labels || [])]);
  for (const key of keys) {
    assert.ok(key in en, `en catalog lacks ${key}`);
    assert.ok(key in de, `de catalog lacks ${key}`);
  }
});

test("planViews filters by view id and role, and skips seeded/mutating views in --url mode", () => {
  const spawned = planViews(VIEWS, { views: null, roles: ["admin", "operator"], mode: "spawned", haveCreds: { admin: true, operator: true } });
  assert.ok(spawned.planned.some((p) => p.view.id === "setup" && p.role === "anonymous"));
  assert.ok(spawned.planned.some((p) => p.view.id === "widgets" && p.role === "operator"));
  assert.ok(!spawned.planned.some((p) => p.view.id === "audit" && p.role === "operator"));
  assert.deepEqual(spawned.skipped, []);

  const filtered = planViews(VIEWS, { views: ["widgets", "status"], roles: ["admin"], mode: "spawned", haveCreds: { admin: true, operator: true } });
  assert.deepEqual([...new Set(filtered.planned.map((p) => `${p.view.id}:${p.role}`))].sort(), ["status:admin", "widgets:admin"]);

  const url = planViews(VIEWS, { views: null, roles: ["admin", "operator"], mode: "url", haveCreds: { admin: true, operator: false } });
  assert.ok(!url.planned.some((p) => p.view.id === "setup"));
  assert.ok(!url.planned.some((p) => p.view.seeded || p.view.mutates));
  assert.ok(!url.planned.some((p) => p.role === "operator"));
  assert.ok(url.skipped.some((s) => s.id === "setup" && /--url/.test(s.reason)));
  assert.ok(url.skipped.some((s) => s.role === "operator" && /credentials/.test(s.reason)));
});

test("planViews rejects unknown view ids", () => {
  assert.throws(() => planViews(VIEWS, { views: ["nope"], roles: ["admin"], mode: "spawned", haveCreds: { admin: true, operator: true } }), /unknown view/);
});

test("health views cover health, health-host-history, health-edit, health-edit-save, and health-confirm, and healthRoleCheck enforces operator read-only", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["health", "health-host-history", "health-edit", "health-edit-save", "health-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  const historyView = VIEWS.find((v) => v.id === "health-host-history");
  assert.deepEqual(historyView?.roles, ["admin", "operator"]);
  assert.equal(historyView?.seeded, true);

  const rows = [
    { id: "health", role: "admin", facts: { monitors: 4, hosts: 2, createForms: 1, editButtons: 4, deleteButtons: 4, readOnlyHint: 0 } },
    { id: "health", role: "operator", facts: { monitors: 4, hosts: 2, createForms: 0, editButtons: 0, deleteButtons: 0, readOnlyHint: 1 } },
  ];
  const okCheck = healthRoleCheck(rows, { healthMonitors: 4, healthHosts: 2 });
  assert.ok(okCheck);
  assert.equal(okCheck.ok, true);

  const missingHosts = healthRoleCheck(
    [
      rows[0],
      { id: "health", role: "operator", facts: { monitors: 4, hosts: 0, createForms: 0, editButtons: 0, deleteButtons: 0, readOnlyHint: 1 } },
    ],
    { healthMonitors: 4, healthHosts: 2 }
  );
  assert.ok(missingHosts);
  assert.equal(missingHosts.ok, false);

  const leakedEdit = healthRoleCheck(
    [
      rows[0],
      { id: "health", role: "operator", facts: { monitors: 4, hosts: 2, createForms: 0, editButtons: 1, deleteButtons: 0, readOnlyHint: 1 } },
    ],
    { healthMonitors: 4, healthHosts: 2 }
  );
  assert.ok(leakedEdit);
  assert.equal(leakedEdit.ok, false);
});

test("alerts views cover alerts, alerts-edit, and alerts-confirm, and alertsRoleCheck verifies operator read+ack with zero admin forms", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["alerts", "alerts-edit", "alerts-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  const alertsView = VIEWS.find((v) => v.id === "alerts");
  assert.deepEqual(alertsView?.roles, ["admin", "operator"]);

  const adminFacts = {
    rules: 2,
    silences: 1,
    incidents: 1,
    ackButtons: 1,
    generateBriefingButtons: 1,
    ruleCreateForms: 1,
    silenceForms: 1,
    channelForms: 1,
    ruleEditButtons: 2,
    ruleDeleteButtons: 2,
    silenceDeleteButtons: 1,
    channelActionButtons: 4,
    operatorHint: 0,
  };
  const operatorFacts = {
    rules: 2,
    silences: 1,
    incidents: 1,
    ackButtons: 1,
    generateBriefingButtons: 0,
    ruleCreateForms: 0,
    silenceForms: 0,
    channelForms: 0,
    ruleEditButtons: 0,
    ruleDeleteButtons: 0,
    silenceDeleteButtons: 0,
    channelActionButtons: 0,
    operatorHint: 1,
  };
  const okCheck = alertsRoleCheck(
    [
      { id: "alerts", role: "admin", facts: adminFacts },
      { id: "alerts", role: "operator", facts: operatorFacts },
    ],
    { alertRules: 2, alertSilences: 1 }
  );
  assert.ok(okCheck);
  assert.equal(okCheck.ok, true);

  const missingOperatorAck = alertsRoleCheck(
    [
      { id: "alerts", role: "admin", facts: adminFacts },
      { id: "alerts", role: "operator", facts: { ...operatorFacts, ackButtons: 0 } },
    ],
    { alertRules: 2, alertSilences: 1 }
  );
  assert.ok(missingOperatorAck);
  assert.equal(missingOperatorAck.ok, false);

  const leakedAdminControl = alertsRoleCheck(
    [
      { id: "alerts", role: "admin", facts: adminFacts },
      { id: "alerts", role: "operator", facts: { ...operatorFacts, generateBriefingButtons: 1 } },
    ],
    { alertRules: 2, alertSilences: 1 }
  );
  assert.ok(leakedAdminControl);
  assert.equal(leakedAdminControl.ok, false);
});

test("logs views cover logs, logs-edit, and logs-confirm, expanding the full spawned matrix to 372 checks", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["logs", "logs-edit", "logs-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  const logsView = VIEWS.find((v) => v.id === "logs");
  assert.deepEqual(logsView?.roles, ["admin", "operator"]);
  assert.equal(typeof logsRoleCheck, "function");

  const spawned = planViews(VIEWS, {
    views: null,
    roles: ["admin", "operator"],
    mode: "spawned",
    haveCreds: { admin: true, operator: true },
  });
  // 93 planned (view, role) pairs x 2 widths (1440, 390) x 2 langs (de, en) = 372 checks
  assert.equal(spawned.planned.length * 4, 372);
});

test("ai views cover ai, ai-provider-edit, and ai-confirm, with aiRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["ai", "ai-provider-edit", "ai-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  const aiView = VIEWS.find((v) => v.id === "ai");
  assert.deepEqual(aiView?.roles, ["admin", "operator"]);
  assert.equal(typeof aiRoleCheck, "function");
});

test("backups views cover backups, backups-edit, and backups-confirm, with backupsRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["backups", "backups-edit", "backups-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  const backupsView = VIEWS.find((v) => v.id === "backups");
  assert.deepEqual(backupsView?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "backups-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "backups-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "backups-confirm")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "backups-confirm")?.roles, ["admin"]);
  assert.equal(typeof backupsRoleCheck, "function");
});

test("panic views cover panic, panic-totp-enroll, and panic-confirm, with panicRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["panic", "panic-totp-enroll", "panic-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "panic")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "panic-totp-enroll")?.mutates, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "panic-totp-enroll")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "panic-confirm")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "panic-confirm")?.roles, ["admin"]);
  assert.equal(typeof panicRoleCheck, "function");
});

test("stacks views cover stacks, stacks-edit, and stacks-confirm, with stacksRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["stacks", "stacks-edit", "stacks-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "stacks")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "stacks")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "stacks-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "stacks-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "stacks-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "stacks-confirm")?.seeded, true);
  assert.equal(typeof stacksRoleCheck, "function");
});

test("deploy views cover deploy, deploy-edit, and deploy-confirm, with deployRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["deploy", "deploy-edit", "deploy-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "deploy")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "deploy")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "deploy-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "deploy-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "deploy-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "deploy-confirm")?.seeded, true);
  assert.equal(typeof deployRoleCheck, "function");
});

test("edge views cover edge, edge-edit, and edge-confirm, with edgeRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["edge", "edge-edit", "edge-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "edge")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "edge")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "edge-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "edge-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "edge-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "edge-confirm")?.seeded, true);
  assert.equal(typeof edgeRoleCheck, "function");
});

test("secops views cover secops, secops-edit, and secops-confirm, with secopsRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["secops", "secops-edit", "secops-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "secops")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "secops")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "secops-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "secops-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "secops-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "secops-confirm")?.seeded, true);
  assert.equal(typeof secopsRoleCheck, "function");
});

test("automation views cover automation, automation-edit, and automation-confirm, with automationRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["automation", "automation-edit", "automation-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "automation")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "automation")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "automation-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "automation-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "automation-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "automation-confirm")?.seeded, true);
  assert.equal(typeof automationRoleCheck, "function");
});

test("archive views cover archive, archive-edit, and archive-confirm, with archiveRoleCheck exported", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["archive", "archive-edit", "archive-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "archive")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "archive")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "archive-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "archive-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "archive-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "archive-confirm")?.seeded, true);
  assert.equal(typeof archiveRoleCheck, "function");
});

test("readiness views cover readiness, readiness-stage, and readiness-confirm, and readinessRoleCheck enforces RBAC and HTTP probes", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["readiness", "readiness-stage", "readiness-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "readiness")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "readiness")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "readiness-stage")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "readiness-stage")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "readiness-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "readiness-confirm")?.seeded, true);

  const adminFacts = {
    tracks: 8,
    slots: 2,
    history: 3,
    exportButtons: 2,
    stageForms: 1,
    evalForms: 1,
    applyButtons: 1,
    rollbackButtons: 1,
    operatorHint: 0,
    advisoryBanner: 1,
    rawSecretLeaks: 0,
  };
  const operatorFacts = {
    tracks: 8,
    slots: 2,
    history: 3,
    exportButtons: 2,
    stageForms: 0,
    evalForms: 0,
    applyButtons: 0,
    rollbackButtons: 0,
    operatorHint: 1,
    advisoryBanner: 1,
    rawSecretLeaks: 0,
  };
  const rows = [
    { id: "readiness", role: "admin", facts: adminFacts },
    { id: "readiness", role: "operator", facts: operatorFacts },
  ];
  assert.equal(readinessRoleCheck(rows, { readinessHttpChecks: { ok: true } })?.ok, true);
  assert.equal(readinessRoleCheck(rows, { readinessHttpChecks: { ok: false } })?.ok, false);
  assert.equal(
    readinessRoleCheck(
      [rows[0], { id: "readiness", role: "operator", facts: { ...operatorFacts, applyButtons: 1 } }],
      { readinessHttpChecks: { ok: true } }
    )?.ok,
    false
  );
});

test("cockpit views cover cockpit, cockpit-edit, and cockpit-confirm, and cockpitRoleCheck enforces RBAC, dual-role downloads, and zero leaks", () => {
  const ids = new Set(VIEWS.map((v) => v.id));
  for (const id of ["cockpit", "cockpit-edit", "cockpit-confirm"]) {
    assert.ok(ids.has(id), `expected view ${id} in VIEWS`);
  }
  assert.deepEqual(VIEWS.find((v) => v.id === "cockpit")?.roles, ["admin", "operator"]);
  assert.equal(VIEWS.find((v) => v.id === "cockpit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "cockpit-edit")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "cockpit-edit")?.seeded, true);
  assert.deepEqual(VIEWS.find((v) => v.id === "cockpit-confirm")?.roles, ["admin"]);
  assert.equal(VIEWS.find((v) => v.id === "cockpit-confirm")?.seeded, true);

  const seed = {
    cockpitServices: 2,
    cockpitUpgrades: 1,
    cockpitGateways: 1,
    cockpitExports: 1,
    cockpitHttpChecks: { ok: true },
  };
  const adminFacts = {
    svgCharts: 1,
    services: 2,
    upgrades: 1,
    gateways: 1,
    exports: 1,
    downloadButtons: 2,
    persistExportButtons: 1,
    serviceForms: 1,
    upgradeForms: 1,
    gatewayForms: 1,
    serviceActionButtons: 6,
    upgradeActionButtons: 2,
    gatewayToggleButtons: 1,
    gatewayActionButtons: 3,
    boundaryBanner: 1,
    operatorHint: 0,
    rawSecretLeaks: 0,
  };
  const operatorFacts = {
    svgCharts: 1,
    services: 2,
    upgrades: 1,
    gateways: 1,
    exports: 1,
    downloadButtons: 2,
    persistExportButtons: 0,
    serviceForms: 0,
    upgradeForms: 0,
    gatewayForms: 0,
    serviceActionButtons: 0,
    upgradeActionButtons: 0,
    gatewayToggleButtons: 0,
    gatewayActionButtons: 0,
    boundaryBanner: 1,
    operatorHint: 1,
    rawSecretLeaks: 0,
  };
  const rows = [
    { id: "cockpit", role: "admin", facts: adminFacts },
    { id: "cockpit", role: "operator", facts: operatorFacts },
  ];
  assert.equal(cockpitRoleCheck(rows, seed)?.ok, true);
  assert.equal(cockpitRoleCheck(rows, { ...seed, cockpitHttpChecks: { ok: false } })?.ok, false);
  assert.equal(
    cockpitRoleCheck([rows[0], { id: "cockpit", role: "operator", facts: { ...operatorFacts, downloadButtons: 1 } }], seed)?.ok,
    false
  );
  assert.equal(
    cockpitRoleCheck([rows[0], { id: "cockpit", role: "operator", facts: { ...operatorFacts, serviceForms: 1 } }], seed)?.ok,
    false
  );
  assert.equal(
    cockpitRoleCheck([rows[0], { id: "cockpit", role: "operator", facts: { ...operatorFacts, gatewayToggleButtons: 1 } }], seed)?.ok,
    false
  );
  assert.equal(
    cockpitRoleCheck([rows[0], { id: "cockpit", role: "operator", facts: { ...operatorFacts, rawSecretLeaks: 1 } }], seed)?.ok,
    false
  );
});
