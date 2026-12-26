// Unit tests for role-based matrix assertions (widgets, health, alerts, logs, ai, and backups RBAC).
import assert from "node:assert/strict";
import test from "node:test";
import { computeTOTPAtStep, decodeBase32 } from "./bootstrap.mjs";
import { aiRoleCheck, alertsRoleCheck, archiveRoleCheck, automationRoleCheck, backupsRoleCheck, deployRoleCheck, edgeRoleCheck, healthRoleCheck, logsRoleCheck, panicRoleCheck, secopsRoleCheck, stacksRoleCheck, widgetRoleCheck } from "./matrix.mjs";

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

test("panicRoleCheck verifies admin TOTP/transition/bundle/drill controls vs operator read-only and zero leaked seeds", () => {
  const adminFacts = {
    states: 2,
    actions: 5,
    drills: 1,
    verifications: 3,
    rawSecretLeaks: 0,
    totpEnrollForms: 1,
    totpEnrollButtons: 1,
    transitionForms: 1,
    transitionButtons: 1,
    bundleExportButtons: 1,
    drillRunButtons: 1,
    operatorHint: 0,
  };
  const operatorFacts = {
    states: 2,
    actions: 5,
    drills: 1,
    verifications: 3,
    rawSecretLeaks: 0,
    totpEnrollForms: 0,
    totpEnrollButtons: 0,
    transitionForms: 0,
    transitionButtons: 0,
    bundleExportButtons: 0,
    drillRunButtons: 0,
    operatorHint: 1,
  };
  const seed = { panicStates: 2, panicActions: 5, panicDrills: 1, panicVerifications: 3 };
  const okRes = panicRoleCheck(
    [
      { id: "panic", role: "admin", facts: adminFacts },
      { id: "panic", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "panic-role-rbac");
  assert.equal(okRes.ok, true);

  const leakedTransition = panicRoleCheck(
    [
      { id: "panic", role: "admin", facts: adminFacts },
      { id: "panic", role: "operator", facts: { ...operatorFacts, transitionButtons: 1 } },
    ],
    seed
  );
  assert.equal(leakedTransition?.ok, false);

  const leakedSecret = panicRoleCheck(
    [
      { id: "panic", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
      { id: "panic", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.equal(leakedSecret?.ok, false);
  assert.equal(panicRoleCheck([], seed), null);
});

test("decodeBase32 and computeTOTPAtStep match RFC 6238 SHA-1 test vectors", () => {
  const seedB32 = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ";
  assert.equal(decodeBase32(seedB32).toString("ascii"), "12345678901234567890");
  assert.equal(computeTOTPAtStep(seedB32, 1), "287082");
  assert.equal(computeTOTPAtStep(seedB32, 37037036), "081804");
  assert.throws(() => decodeBase32(""));
  assert.throws(() => decodeBase32("BAD!SEED"));
  assert.throws(() => computeTOTPAtStep(seedB32, -1));
});

test("stacksRoleCheck verifies admin CRUD/secret/deploy/webhook/legacy controls vs operator read-only and zero leaked secrets", () => {
  const adminFacts = {
    definitions: 2,
    revisions: 1,
    deployments: 1,
    rawSecretLeaks: 0,
    newButtons: 1,
    editButtons: 2,
    deleteButtons: 2,
    secretSaveButtons: 1,
    deployButtons: 1,
    webhookRotateButtons: 1,
    legacyImportButtons: 1,
    operatorHint: 0,
  };
  const operatorFacts = {
    definitions: 2,
    revisions: 1,
    deployments: 1,
    rawSecretLeaks: 0,
    newButtons: 0,
    editButtons: 0,
    deleteButtons: 0,
    secretSaveButtons: 0,
    deployButtons: 0,
    webhookRotateButtons: 0,
    legacyImportButtons: 0,
    operatorHint: 1,
  };
  const seed = { stacks: 2, stackRevisions: 1, stackDeployments: 1 };
  const okRes = stacksRoleCheck(
    [
      { id: "stacks", role: "admin", facts: adminFacts },
      { id: "stacks", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "stacks-role-rbac");
  assert.equal(okRes.ok, true);

  const leakedDeploy = stacksRoleCheck(
    [
      { id: "stacks", role: "admin", facts: adminFacts },
      { id: "stacks", role: "operator", facts: { ...operatorFacts, deployButtons: 1 } },
    ],
    seed
  );
  assert.equal(leakedDeploy?.ok, false);

  const leakedSecret = stacksRoleCheck(
    [
      { id: "stacks", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
      { id: "stacks", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.equal(leakedSecret?.ok, false);
  assert.equal(stacksRoleCheck([], seed), null);
});

test("deployRoleCheck verifies admin CRUD/rollout/rollback/topology controls vs operator read-only and zero leaked secrets", () => {
  const adminFacts = {
    pipelines: 2,
    releases: 2,
    canaryChecks: 2,
    rollbacks: 1,
    rawSecretLeaks: 0,
    newButtons: 1,
    editButtons: 2,
    deleteButtons: 2,
    rolloutButtons: 1,
    rollbackButtons: 1,
    topologySignButtons: 1,
    operatorHint: 0,
  };
  const operatorFacts = {
    pipelines: 2,
    releases: 2,
    canaryChecks: 2,
    rollbacks: 1,
    rawSecretLeaks: 0,
    newButtons: 0,
    editButtons: 0,
    deleteButtons: 0,
    rolloutButtons: 0,
    rollbackButtons: 0,
    topologySignButtons: 0,
    operatorHint: 1,
  };
  const seed = { deployPipelines: 2, deployReleases: 2, deployCanaryChecks: 2, deployRollbacks: 1 };
  const okRes = deployRoleCheck(
    [
      { id: "deploy", role: "admin", facts: adminFacts },
      { id: "deploy", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "deploy-role-rbac");
  assert.equal(okRes.ok, true);

  const leakedRollout = deployRoleCheck(
    [
      { id: "deploy", role: "admin", facts: adminFacts },
      { id: "deploy", role: "operator", facts: { ...operatorFacts, rolloutButtons: 1 } },
    ],
    seed
  );
  assert.equal(leakedRollout?.ok, false);

  const leakedSecret = deployRoleCheck(
    [
      { id: "deploy", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
      { id: "deploy", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.equal(leakedSecret?.ok, false);
  assert.equal(deployRoleCheck([], seed), null);
});

test("edgeRoleCheck verifies admin CRUD/probe/eval controls vs operator read-only and zero leaked secrets", () => {
  const adminFacts = {
    adapters: 2,
    routes: 2,
    dnsRecords: 2,
    certificates: 2,
    rawSecretLeaks: 0,
    newAdapterButtons: 1,
    probeButtons: 2,
    editButtons: 2,
    deleteButtons: 8,
    evalCertButtons: 1,
    operatorHint: 0,
  };
  const operatorFacts = {
    adapters: 2,
    routes: 2,
    dnsRecords: 2,
    certificates: 2,
    rawSecretLeaks: 0,
    newAdapterButtons: 0,
    probeButtons: 0,
    editButtons: 0,
    deleteButtons: 0,
    evalCertButtons: 0,
    operatorHint: 1,
  };
  const seed = { edgeAdapters: 2, edgeRoutes: 2, edgeDnsRecords: 2, edgeCertificates: 2 };
  const okRes = edgeRoleCheck(
    [
      { id: "edge", role: "admin", facts: adminFacts },
      { id: "edge", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "edge-role-rbac");
  assert.equal(okRes.ok, true);
  assert.equal(
    edgeRoleCheck(
      [
        { id: "edge", role: "admin", facts: adminFacts },
        { id: "edge", role: "operator", facts: { ...operatorFacts, probeButtons: 1 } },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(
    edgeRoleCheck(
      [
        { id: "edge", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
        { id: "edge", role: "operator", facts: operatorFacts },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(edgeRoleCheck([], seed), null);
});

test("secopsRoleCheck verifies admin CRUD/probe/eval/resolve controls vs operator read-only and zero leaked secrets", () => {
  const adminFacts = {
    scores: 1,
    lapiTargets: 1,
    fimBaselines: 1,
    blocklist: 1,
    findings: 2,
    rawSecretLeaks: 0,
    newLapiButtons: 1,
    probeButtons: 1,
    editButtons: 1,
    deleteButtons: 6,
    evalFimButtons: 1,
    resolveFindingButtons: 2,
    operatorHint: 0,
  };
  const operatorFacts = {
    scores: 1,
    lapiTargets: 1,
    fimBaselines: 1,
    blocklist: 1,
    findings: 2,
    rawSecretLeaks: 0,
    newLapiButtons: 0,
    probeButtons: 0,
    editButtons: 0,
    deleteButtons: 0,
    evalFimButtons: 0,
    resolveFindingButtons: 0,
    operatorHint: 1,
  };
  const seed = {
    securityLapiTargets: 1,
    securityFimBaselines: 1,
    securityBlocklist: 1,
    securityFindings: 2,
    securityOpenFindings: 2,
    securityScores: 1,
  };
  const okRes = secopsRoleCheck(
    [
      { id: "secops", role: "admin", facts: adminFacts },
      { id: "secops", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "secops-role-rbac");
  assert.equal(okRes.ok, true);
  assert.equal(
    secopsRoleCheck(
      [
        { id: "secops", role: "admin", facts: adminFacts },
        { id: "secops", role: "operator", facts: { ...operatorFacts, resolveFindingButtons: 1 } },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(
    secopsRoleCheck(
      [
        { id: "secops", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
        { id: "secops", role: "operator", facts: operatorFacts },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(secopsRoleCheck([], seed), null);
});

test("automationRoleCheck verifies admin CRUD/run/rotate controls vs operator read-only and zero leaked secrets", () => {
  const adminFacts = {
    blueprints: 7,
    playbooks: 1,
    updatePlans: 1,
    projectRows: 14,
    rawSecretLeaks: 0,
    newPlaybookButtons: 1,
    runButtons: 1,
    rotateButtons: 1,
    editButtons: 1,
    deleteButtons: 2,
    operatorHint: 0,
  };
  const operatorFacts = {
    blueprints: 7,
    playbooks: 1,
    updatePlans: 1,
    projectRows: 14,
    rawSecretLeaks: 0,
    newPlaybookButtons: 0,
    runButtons: 0,
    rotateButtons: 0,
    editButtons: 0,
    deleteButtons: 0,
    operatorHint: 1,
  };
  const seed = {
    stage6: { blueprints: 1, playbooks: 1, updatePlans: 1, projectNodes: 1, cartridges: 8, lexiconDocs: 4 },
  };
  const okRes = automationRoleCheck(
    [
      { id: "automation", role: "admin", facts: adminFacts },
      { id: "automation", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "automation-role-rbac");
  assert.equal(okRes.ok, true);
  assert.equal(
    automationRoleCheck(
      [
        { id: "automation", role: "admin", facts: adminFacts },
        { id: "automation", role: "operator", facts: { ...operatorFacts, rotateButtons: 1 } },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(
    automationRoleCheck(
      [
        { id: "automation", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
        { id: "automation", role: "operator", facts: operatorFacts },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(automationRoleCheck([], seed), null);
});

test("archiveRoleCheck verifies admin CRUD/prune/verify/snapshot-export vs operator read-only + report export and zero secret leaks", () => {
  const adminFacts = {
    policies: 2,
    rollups: 2,
    snapshots: 1,
    reports: 1,
    rawSecretLeaks: 0,
    newPolicyButtons: 1,
    pruneButtons: 3,
    editButtons: 2,
    verifyButtons: 1,
    snapshotExportButtons: 1,
    reportExportButtons: 2,
    deleteButtons: 6,
    operatorHint: 0,
  };
  const operatorFacts = {
    policies: 2,
    rollups: 2,
    snapshots: 1,
    reports: 1,
    rawSecretLeaks: 0,
    newPolicyButtons: 0,
    pruneButtons: 0,
    editButtons: 0,
    verifyButtons: 0,
    snapshotExportButtons: 0,
    reportExportButtons: 2,
    deleteButtons: 0,
    operatorHint: 1,
  };
  const seed = { archivePolicies: 2, archiveRollups: 2, archiveSnapshots: 1, archiveReports: 1 };
  const okRes = archiveRoleCheck(
    [
      { id: "archive", role: "admin", facts: adminFacts },
      { id: "archive", role: "operator", facts: operatorFacts },
    ],
    seed
  );
  assert.ok(okRes);
  assert.equal(okRes.id, "archive-role-rbac");
  assert.equal(okRes.ok, true);
  assert.equal(
    archiveRoleCheck(
      [
        { id: "archive", role: "admin", facts: adminFacts },
        { id: "archive", role: "operator", facts: { ...operatorFacts, snapshotExportButtons: 1 } },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(
    archiveRoleCheck(
      [
        { id: "archive", role: "admin", facts: { ...adminFacts, rawSecretLeaks: 1 } },
        { id: "archive", role: "operator", facts: operatorFacts },
      ],
      seed
    )?.ok,
    false
  );
  assert.equal(archiveRoleCheck([], seed), null);
});

