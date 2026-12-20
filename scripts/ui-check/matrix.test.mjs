// Unit tests for role-based matrix assertions (widgets, health, alerts, logs, ai, and backups RBAC).
import assert from "node:assert/strict";
import test from "node:test";
import { aiRoleCheck, alertsRoleCheck, backupsRoleCheck, healthRoleCheck, logsRoleCheck, widgetRoleCheck } from "./matrix.mjs";

test("widgetRoleCheck verifies admin sees all tiles while operator sees non-admin-restricted subset", () => {
  const rows = [
    { id: "widgets", role: "admin", facts: { widgetTiles: 6 } },
    { id: "widgets", role: "operator", facts: { widgetTiles: 4 } },
  ];
  const res = widgetRoleCheck(rows, { widgets: 6, adminOnlyWidgets: 2 });
  assert.ok(res);
  assert.equal(res.id, "widgets-role-filter");
  assert.equal(res.ok, true);
  assert.equal(widgetRoleCheck([], { widgets: 6, adminOnlyWidgets: 2 }), null);
});

test("logsRoleCheck verifies admin CRUD + live query/burst vs operator read/query/burst with 0 admin controls", () => {
  const adminFacts = {
    queries: 2,
    bookmarks: 1,
    runQueryButtons: 1,
    evaluateBurstButtons: 1,
    loadQueryButtons: 2,
    jumpBookmarkButtons: 1,
    scrubbedEntries: 6,
    rawSecretLeaks: 0,
    queryCreateForms: 1,
    bookmarkForms: 1,
    queryEditButtons: 2,
    queryDeleteButtons: 2,
    bookmarkDeleteButtons: 1,
    bookmarkTimestampButtons: 6,
    operatorHint: 0,
  };
  const operatorFacts = {
    queries: 2,
    bookmarks: 1,
    runQueryButtons: 1,
    evaluateBurstButtons: 1,
    loadQueryButtons: 2,
    jumpBookmarkButtons: 1,
    scrubbedEntries: 6,
    rawSecretLeaks: 0,
    queryCreateForms: 0,
    bookmarkForms: 0,
    queryEditButtons: 0,
    queryDeleteButtons: 0,
    bookmarkDeleteButtons: 0,
    bookmarkTimestampButtons: 0,
    operatorHint: 1,
  };

  const okRes = logsRoleCheck(
    [
      { id: "logs", role: "admin", facts: adminFacts },
      { id: "logs", role: "operator", facts: operatorFacts },
    ],
    { logQueries: 2, logBookmarks: 1 }
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "logs-role-rbac");
  assert.equal(okRes.ok, true);

  // Operator leaking an edit/delete/create form or missing live Run Query fails logsRoleCheck
  const leakedEdit = logsRoleCheck(
    [
      { id: "logs", role: "admin", facts: adminFacts },
      { id: "logs", role: "operator", facts: { ...operatorFacts, queryEditButtons: 1 } },
    ],
    { logQueries: 2, logBookmarks: 1 }
  );
  assert.ok(leakedEdit);
  assert.equal(leakedEdit.ok, false);

  const leakedRawSecret = logsRoleCheck(
    [
      { id: "logs", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
      { id: "logs", role: "operator", facts: operatorFacts },
    ],
    { logQueries: 2, logBookmarks: 1 }
  );
  assert.ok(leakedRawSecret);
  assert.equal(leakedRawSecret.ok, false);

  assert.equal(logsRoleCheck([], { logQueries: 2, logBookmarks: 1 }), null);
  assert.equal(healthRoleCheck([], { healthMonitors: 4 }), null);
  assert.equal(alertsRoleCheck([], { alertRules: 2 }), null);
  assert.equal(aiRoleCheck([], { aiProviders: 1 }), null);
});

test("aiRoleCheck verifies admin CRUD + MCP keys vs operator read-only with zero MCP keys or secret leaks", () => {
  const adminFacts = {
    providers: 1,
    budgets: 1,
    usageRows: 1,
    messages: 2,
    rawSecretLeaks: 0,
    chatSendButtons: 1,
    newConvForms: 1,
    convDeleteButtons: 1,
    providerCreateForms: 1,
    providerEditButtons: 1,
    providerDeleteButtons: 1,
    budgetForms: 1,
    budgetDeleteButtons: 1,
    mcpKeysSection: 1,
    mcpKeyRows: 1,
    mcpKeyCreateForms: 1,
    mcpKeyRevokeButtons: 1,
    operatorHint: 0,
  };
  const operatorFacts = {
    providers: 1,
    budgets: 1,
    usageRows: 1,
    messages: 2,
    rawSecretLeaks: 0,
    chatSendButtons: 1,
    newConvForms: 1,
    convDeleteButtons: 0,
    providerCreateForms: 0,
    providerEditButtons: 0,
    providerDeleteButtons: 0,
    budgetForms: 0,
    budgetDeleteButtons: 0,
    mcpKeysSection: 0,
    mcpKeyRows: 0,
    mcpKeyCreateForms: 0,
    mcpKeyRevokeButtons: 0,
    operatorHint: 1,
  };
  const okRes = aiRoleCheck(
    [
      { id: "ai", role: "admin", facts: adminFacts },
      { id: "ai", role: "operator", facts: operatorFacts },
    ],
    { aiProviders: 1, aiBudgets: 1, aiMcpKeys: 1 }
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "ai-role-rbac");
  assert.equal(okRes.ok, true);

  const leakedMcp = aiRoleCheck(
    [
      { id: "ai", role: "admin", facts: adminFacts },
      { id: "ai", role: "operator", facts: { ...operatorFacts, mcpKeysSection: 1 } },
    ],
    { aiProviders: 1, aiBudgets: 1, aiMcpKeys: 1 }
  );
  assert.equal(leakedMcp?.ok, false);

  const leakedSecret = aiRoleCheck(
    [
      { id: "ai", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
      { id: "ai", role: "operator", facts: operatorFacts },
    ],
    { aiProviders: 1, aiBudgets: 1, aiMcpKeys: 1 }
  );
  assert.equal(leakedSecret?.ok, false);
});

test("backupsRoleCheck verifies admin CRUD/run/verify/drill controls vs operator read-only and zero leaked PBS secrets", () => {
  const adminFacts = {
    policies: 2,
    runs: 1,
    verifyResults: 1,
    drills: 1,
    rawSecretLeaks: 0,
    evaluateDueButtons: 1,
    policyCreateForms: 1,
    policyEditButtons: 2,
    policyDeleteButtons: 2,
    runButtons: 1,
    verifyButtons: 1,
    drillButtons: 1,
    operatorHint: 0,
  };
  const operatorFacts = {
    policies: 2,
    runs: 1,
    verifyResults: 1,
    drills: 1,
    rawSecretLeaks: 0,
    evaluateDueButtons: 0,
    policyCreateForms: 0,
    policyEditButtons: 0,
    policyDeleteButtons: 0,
    runButtons: 0,
    verifyButtons: 0,
    drillButtons: 0,
    operatorHint: 1,
  };
  const seed = { backupPolicies: 2, backupRuns: 1, backupVerifyResults: 1, backupDrills: 1 };
  const okRes = backupsRoleCheck(
    [
      { id: "backups", role: "admin", facts: adminFacts },
      { id: "backups", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "backups-role-rbac");
  assert.equal(okRes.ok, true);

  const leakedRunButton = backupsRoleCheck(
    [
      { id: "backups", role: "admin", facts: adminFacts },
      { id: "backups", role: "operator", facts: { ...operatorFacts, runButtons: 1 } },
    ],
    seed
  );
  assert.equal(leakedRunButton?.ok, false);

  const leakedSecret = backupsRoleCheck(
    [
      { id: "backups", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
      { id: "backups", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.equal(leakedSecret?.ok, false);

  assert.equal(backupsRoleCheck([], seed), null);
});
