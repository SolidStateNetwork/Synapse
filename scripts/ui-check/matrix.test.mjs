// Unit tests for role-based matrix assertions (widgets, health, alerts, and logs RBAC).
import assert from "node:assert/strict";
import test from "node:test";
import { alertsRoleCheck, healthRoleCheck, logsRoleCheck, widgetRoleCheck } from "./matrix.mjs";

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
});
