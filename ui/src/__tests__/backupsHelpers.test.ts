import test from "node:test";
import assert from "node:assert/strict";
import {
  createBackupPolicy,
  deleteBackupPolicy,
  getBackupPolicy,
  getBackupRun,
  getBackupsStatus,
  listBackupPolicies,
  listBackupRestoreDrills,
  listBackupRuns,
  listBackupVerifyResults,
  triggerBackupEvaluateDue,
  triggerBackupRestoreDrill,
  triggerBackupRun,
  triggerBackupVerifyPBS,
  updateBackupPolicy,
  type BackupPolicyView,
} from "../backupsApi.ts";
import {
  BACKUP_PBS_SLUG_PATTERN,
  BACKUP_POLICY_ID_PATTERN,
  BACKUP_POLICY_KINDS,
  EMPTY_BACKUP_POLICY_FORM,
  backupPolicyKindKey,
  backupRunStatusKey,
  backupsListQuery,
  badgeClassForDrillResult,
  badgeClassForPBHealth,
  badgeClassForRunStatus,
  buildBackupPolicyCreatePayload,
  buildBackupPolicyPatchPayload,
  formatBackupInterval,
  isLoopbackPBSHostname,
  isValidBackupPolicyId,
  isValidPBSAuthId,
  isValidPBSAuthSecret,
  isValidPBSBaseUrl,
  isValidPBSSlug,
  pbsHealthLabelKey,
  policyToForm,
  truncateDigest,
} from "../backupsHelpers.ts";

const CORE_POLICY: BackupPolicyView = {
  id: "core-daily",
  name: "Core Daily State",
  kind: "core_archive",
  enabled: true,
  interval_s: 86400,
  drill_interval_s: 86400,
  retain_count: 7,
  include_lexicon: true,
  created_at: "2026-12-19T00:00:00Z",
  updated_at: "2026-12-19T00:00:00Z",
  pbs_configured: false,
};

const PBS_POLICY: BackupPolicyView = {
  id: "pbs-fleet",
  name: "PBS Fleet Verify",
  kind: "pbs_monitor",
  enabled: true,
  interval_s: 3600,
  drill_interval_s: 0,
  retain_count: 14,
  include_lexicon: false,
  pbs_datastore: "fleet-pbs",
  pbs_node: "localhost",
  pbs_stale_hours: 26,
  pbs_timeout_ms: 5000,
  created_at: "2026-12-19T00:00:00Z",
  updated_at: "2026-12-19T00:00:00Z",
  pbs_configured: true,
  pbs_host: "https://pbs.example.com:8007",
};

test("backup policy ID and PBS slug validators and HTML /v patterns match Go rules", () => {
  assert.deepEqual(BACKUP_POLICY_KINDS, ["core_archive", "pbs_monitor"]);
  const idRx = new RegExp(`^(?:${BACKUP_POLICY_ID_PATTERN})$`, "v");
  const slugRx = new RegExp(`^(?:${BACKUP_PBS_SLUG_PATTERN})$`, "v");

  for (const ok of ["ab", "core-daily-01", `a${"0".repeat(47)}`]) {
    assert.equal(isValidBackupPolicyId(` ${ok} `), true, ok);
    assert.equal(idRx.test(ok), true, ok);
  }
  for (const bad of ["a", "-lead", "Upper", "has_under", `a${"0".repeat(48)}`]) {
    assert.equal(isValidBackupPolicyId(bad), false, bad);
    assert.equal(idRx.test(bad), false, bad);
  }
  for (const ok of ["a", "fleet-pbs", "node_01.local"]) {
    assert.equal(isValidPBSSlug(` ${ok} `), true, ok);
    assert.equal(slugRx.test(ok), true, ok);
  }
  for (const bad of ["", ".dot", "-dash", "bad/slash", "a".repeat(65)]) {
    assert.equal(isValidPBSSlug(bad), false, bad);
    assert.equal(slugRx.test(bad), false, bad);
  }
});

test("isValidPBSBaseUrl allows https and loopback-only http while rejecting unsafe URLs", () => {
  for (const h of ["127.0.0.1", "[::1]", "::1", "localhost", "LOCALHOST"]) {
    assert.equal(isLoopbackPBSHostname(h), true, h);
  }
  for (const h of ["10.0.0.5", "pbs.example.com", "127.0.0.2"]) {
    assert.equal(isLoopbackPBSHostname(h), false, h);
  }
  for (const ok of [
    "https://pbs.example.com:8007",
    "https://pbs.example.com:8007/",
    "http://127.0.0.1:8007",
    "http://[::1]:8007/",
    "http://LOCALHOST:8007",
  ]) {
    assert.equal(isValidPBSBaseUrl(ok), true, ok);
  }
  for (const bad of [
    "",
    `https://pbs.example.com/${"a".repeat(2050)}`,
    "https://pbs.example.com/path\n",
    "https://pbs.example.com/has space",
    "https://pbs.example.com:8007?foo=bar",
    "https://pbs.example.com:8007#frag",
    "not-a-url",
    "https://user:pass@pbs.example.com:8007",
    "https://user@pbs.example.com:8007",
    "ftp://pbs.example.com:8007",
    "http://10.0.0.5:8007",
    "http://pbs.example.com:8007",
    "https://pbs.example.com:99999",
    "https://0.0.0.0:8007",
    "https://[::]:8007",
    "https://255.255.255.255:8007",
    "https://169.254.169.254:8007",
    "https://[fe80::1]:8007",
    "https://[fe80::1%25eth0]:8007",
  ]) {
    assert.equal(isValidPBSBaseUrl(bad), false, bad);
  }
});

test("PBS auth ID and auth secret validators enforce length, charset, and colon rules", () => {
  assert.equal(isValidPBSAuthId("synapse@pbs!mon"), true);
  assert.equal(isValidPBSAuthId(""), false);
  assert.equal(isValidPBSAuthId("synapse:bad"), false);
  assert.equal(isValidPBSAuthId("bad id"), false);
  assert.equal(isValidPBSAuthId("bad\tid"), false);
  assert.equal(isValidPBSAuthId("bad\nid"), false);
  assert.equal(isValidPBSAuthId("a".repeat(257)), false);

  assert.equal(isValidPBSAuthSecret("tok-value-123"), true);
  assert.equal(isValidPBSAuthSecret(""), false);
  assert.equal(isValidPBSAuthSecret("has space"), false);
  assert.equal(isValidPBSAuthSecret("has\ttab"), false);
  assert.equal(isValidPBSAuthSecret("has\nctrl"), false);
  assert.equal(isValidPBSAuthSecret("a".repeat(513)), false);
});

test("policyToForm maps metadata cleanly and never pre-fills write-only PBS credentials", () => {
  const coreForm = policyToForm(CORE_POLICY);
  assert.equal(coreForm.id, "core-daily");
  assert.equal(coreForm.pbsDatastore, "");
  assert.equal(coreForm.pbsNode, "localhost");
  assert.equal(coreForm.pbsStaleHours, "26");
  assert.equal(coreForm.pbsTimeoutMs, "10000");

  const pbsForm = policyToForm(PBS_POLICY);
  assert.equal(pbsForm.pbsDatastore, "fleet-pbs");
  assert.equal(pbsForm.pbsTimeoutMs, "5000");
  assert.equal(pbsForm.pbsBaseUrl, "");
  assert.equal(pbsForm.pbsAuthId, "");
  assert.equal(pbsForm.pbsAuthSecret, "");
  assert.equal(pbsForm.clearPbsCredentials, false);
});

test("buildBackupPolicyCreatePayload validates core_archive and pbs_monitor policies", () => {
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...EMPTY_BACKUP_POLICY_FORM, id: "X" }), {
    ok: false,
    errorKey: "backups.policy_err_id",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...EMPTY_BACKUP_POLICY_FORM, id: "ok-id", name: "" }), {
    ok: false,
    errorKey: "backups.policy_err_name",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...EMPTY_BACKUP_POLICY_FORM, id: "ok-id", name: "N", intervalS: "59" }), {
    ok: false,
    errorKey: "backups.policy_err_interval",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...EMPTY_BACKUP_POLICY_FORM, id: "ok-id", name: "N", retainCount: "0" }), {
    ok: false,
    errorKey: "backups.policy_err_retain",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...EMPTY_BACKUP_POLICY_FORM, id: "ok-id", name: "N", drillIntervalS: "120" }), {
    ok: false,
    errorKey: "backups.policy_err_drill_interval",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...EMPTY_BACKUP_POLICY_FORM, id: "ok-id", name: "N", intervalS: "abc" }), {
    ok: false,
    errorKey: "backups.policy_err_interval",
  });

  const coreOk = buildBackupPolicyCreatePayload({
    ...EMPTY_BACKUP_POLICY_FORM,
    id: " core-ok ",
    name: " Core OK ",
    drillIntervalS: "",
  });
  assert.equal(coreOk.ok, true);
  if (coreOk.ok) {
    assert.equal(coreOk.payload.drill_interval_s, 0);
    assert.equal("pbs_base_url" in coreOk.payload, false);
  }

  const pbsBase = {
    ...EMPTY_BACKUP_POLICY_FORM,
    id: "pbs-ok",
    name: "PBS OK",
    kind: "pbs_monitor" as const,
    pbsDatastore: "fleet-pbs",
    pbsNode: "",
  };
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...pbsBase, pbsDatastore: ".bad" }), {
    ok: false,
    errorKey: "backups.policy_err_pbs_datastore",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...pbsBase, pbsNode: "-bad" }), {
    ok: false,
    errorKey: "backups.policy_err_pbs_node",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...pbsBase, pbsStaleHours: "0" }), {
    ok: false,
    errorKey: "backups.policy_err_pbs_stale",
  });
  assert.deepEqual(buildBackupPolicyCreatePayload({ ...pbsBase, pbsTimeoutMs: "999" }), {
    ok: false,
    errorKey: "backups.policy_err_pbs_timeout",
  });

  const pbsUnconfigured = buildBackupPolicyCreatePayload(pbsBase);
  assert.equal(pbsUnconfigured.ok, true);
  if (pbsUnconfigured.ok) {
    assert.equal(pbsUnconfigured.payload.pbs_node, "localhost");
    assert.equal("pbs_base_url" in pbsUnconfigured.payload, false);
  }

  assert.deepEqual(buildBackupPolicyCreatePayload({ ...pbsBase, pbsBaseUrl: "https://pbs.example.com:8007" }), {
    ok: false,
    errorKey: "backups.policy_err_pbs_creds_incomplete",
  });
  assert.deepEqual(
    buildBackupPolicyCreatePayload({ ...pbsBase, pbsBaseUrl: "http://10.0.0.5:8007", pbsAuthId: "u@pbs!t", pbsAuthSecret: "sec" }),
    { ok: false, errorKey: "backups.policy_err_pbs_url" }
  );
  assert.deepEqual(
    buildBackupPolicyCreatePayload({ ...pbsBase, pbsBaseUrl: "https://pbs.example.com:8007", pbsAuthId: "u:bad", pbsAuthSecret: "sec" }),
    { ok: false, errorKey: "backups.policy_err_pbs_auth_id" }
  );
  assert.deepEqual(
    buildBackupPolicyCreatePayload({ ...pbsBase, pbsBaseUrl: "https://pbs.example.com:8007", pbsAuthId: "u@pbs!t", pbsAuthSecret: "bad sec" }),
    { ok: false, errorKey: "backups.policy_err_pbs_auth_secret" }
  );
  const pbsWithCreds = buildBackupPolicyCreatePayload({
    ...pbsBase,
    pbsBaseUrl: "https://pbs.example.com:8007///",
    pbsAuthId: "u@pbs!t",
    pbsAuthSecret: "sec-value",
  });
  assert.equal(pbsWithCreds.ok, true);
  if (pbsWithCreds.ok) {
    assert.equal(pbsWithCreds.payload.pbs_base_url, "https://pbs.example.com:8007");
    assert.equal(pbsWithCreds.payload.pbs_auth_id, "u@pbs!t");
    assert.equal(pbsWithCreds.payload.pbs_auth_secret, "sec-value");
  }
});

test("buildBackupPolicyPatchPayload omits id/kind and preserves blank write-only PBS creds", () => {
  assert.deepEqual(
    buildBackupPolicyPatchPayload({ ...policyToForm(CORE_POLICY), name: "" }, CORE_POLICY),
    { ok: false, errorKey: "backups.policy_err_name" }
  );
  const corePatch = buildBackupPolicyPatchPayload(
    { ...policyToForm(CORE_POLICY), kind: "pbs_monitor", name: "Renamed Core", drillIntervalS: "0" },
    CORE_POLICY
  );
  assert.equal(corePatch.ok, true);
  if (corePatch.ok) {
    assert.equal("id" in corePatch.payload, false);
    assert.equal("kind" in corePatch.payload, false);
    assert.equal(corePatch.payload.name, "Renamed Core");
  }

  const preservePatch = buildBackupPolicyPatchPayload(policyToForm(PBS_POLICY), PBS_POLICY);
  assert.equal(preservePatch.ok, true);
  if (preservePatch.ok) {
    assert.equal("id" in preservePatch.payload, false);
    assert.equal("kind" in preservePatch.payload, false);
    assert.equal("pbs_base_url" in preservePatch.payload, false);
    assert.equal("pbs_auth_id" in preservePatch.payload, false);
    assert.equal("pbs_auth_secret" in preservePatch.payload, false);
    assert.equal("clear_pbs_credentials" in preservePatch.payload, false);
  }

  const clearPatch = buildBackupPolicyPatchPayload(
    { ...policyToForm(PBS_POLICY), clearPbsCredentials: true, pbsAuthSecret: "ignored" },
    PBS_POLICY
  );
  assert.equal(clearPatch.ok, true);
  if (clearPatch.ok) {
    assert.equal(clearPatch.payload.clear_pbs_credentials, true);
    assert.equal("pbs_auth_secret" in clearPatch.payload, false);
  }

  assert.deepEqual(
    buildBackupPolicyPatchPayload({ ...policyToForm(PBS_POLICY), pbsAuthSecret: "only-sec" }, { kind: "pbs_monitor", pbs_configured: false }),
    { ok: false, errorKey: "backups.policy_err_pbs_creds_incomplete" }
  );
  assert.deepEqual(
    buildBackupPolicyPatchPayload({ ...policyToForm(PBS_POLICY), pbsBaseUrl: "http://pbs.example.com" }, PBS_POLICY),
    { ok: false, errorKey: "backups.policy_err_pbs_url" }
  );
  assert.deepEqual(
    buildBackupPolicyPatchPayload({ ...policyToForm(PBS_POLICY), pbsAuthId: "bad:id" }, PBS_POLICY),
    { ok: false, errorKey: "backups.policy_err_pbs_auth_id" }
  );
  assert.deepEqual(
    buildBackupPolicyPatchPayload({ ...policyToForm(PBS_POLICY), pbsAuthSecret: "bad secret" }, PBS_POLICY),
    { ok: false, errorKey: "backups.policy_err_pbs_auth_secret" }
  );

  const rotatePatch = buildBackupPolicyPatchPayload(
    {
      ...policyToForm(PBS_POLICY),
      pbsBaseUrl: "https://pbs.example.com:8007/",
      pbsAuthId: "rot@pbs!tok",
      pbsAuthSecret: "new-secret",
    },
    PBS_POLICY
  );
  assert.equal(rotatePatch.ok, true);
  if (rotatePatch.ok) {
    assert.equal(rotatePatch.payload.pbs_base_url, "https://pbs.example.com:8007");
    assert.equal(rotatePatch.payload.pbs_auth_id, "rot@pbs!tok");
    assert.equal(rotatePatch.payload.pbs_auth_secret, "new-secret");
  }
});

test("formatters, badge mappers, label keys, and backupsListQuery handle all branches", () => {
  assert.equal(formatBackupInterval(0, "en"), "0 s");
  assert.equal(formatBackupInterval(Number.NaN, "de"), "0 s");
  assert.equal(formatBackupInterval(86400, "en"), "1 d");
  assert.equal(formatBackupInterval(172800, "de"), "2 T.");
  assert.equal(formatBackupInterval(3600, "en"), "1 h");
  assert.equal(formatBackupInterval(7200, "de"), "2 Std.");
  assert.equal(formatBackupInterval(300, "en"), "5 min");
  assert.equal(formatBackupInterval(90, "de"), "90 s");

  assert.equal(truncateDigest(undefined), "—");
  assert.equal(truncateDigest("   "), "—");
  assert.equal(truncateDigest("abcdef123456"), "abcdef123456");
  assert.equal(truncateDigest("abcdef1234567890", 8), "abcdef12…");
  assert.equal(truncateDigest("abcdef1234567890", 2), "abcdef123456…");

  assert.equal(badgeClassForRunStatus("succeeded"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForRunStatus("running"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForRunStatus("failed"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForRunStatus("other"), "syn-badge syn-badge-muted");

  const okPbs = { healthy: true, stale: false, error_class: "", failed_verify_count: 0, unverified_count: 0 };
  assert.equal(badgeClassForPBHealth(okPbs), "syn-badge syn-badge-ok");
  assert.equal(pbsHealthLabelKey(okPbs), "backups.pbs_state_healthy");
  assert.equal(badgeClassForPBHealth({ ...okPbs, healthy: false, stale: true }), "syn-badge syn-badge-warn");
  assert.equal(pbsHealthLabelKey({ ...okPbs, healthy: false, stale: true }), "backups.pbs_state_stale");
  assert.equal(badgeClassForPBHealth({ ...okPbs, healthy: false, unverified_count: 2 }), "syn-badge syn-badge-warn");
  assert.equal(pbsHealthLabelKey({ ...okPbs, healthy: false, unverified_count: 2 }), "backups.pbs_state_unverified");
  assert.equal(badgeClassForPBHealth({ ...okPbs, healthy: false }), "syn-badge syn-badge-err");
  assert.equal(pbsHealthLabelKey({ ...okPbs, healthy: false }), "backups.pbs_state_unhealthy");
  assert.equal(badgeClassForPBHealth({ ...okPbs, error_class: "auth_error" }), "syn-badge syn-badge-err");
  assert.equal(pbsHealthLabelKey({ ...okPbs, failed_verify_count: 1 }), "backups.pbs_state_unhealthy");

  assert.equal(badgeClassForDrillResult({ verified: true, sqlite_header_ok: true }), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDrillResult({ verified: true, sqlite_header_ok: false }), "syn-badge syn-badge-err");

  assert.equal(backupPolicyKindKey("core_archive"), "backups.kind_core_archive");
  assert.equal(backupPolicyKindKey("pbs_monitor"), "backups.kind_pbs_monitor");
  assert.equal(backupRunStatusKey("succeeded"), "backups.run_status_succeeded");
  assert.equal(backupRunStatusKey("running"), "backups.run_status_running");
  assert.equal(backupRunStatusKey("failed"), "backups.run_status_failed");
  assert.equal(backupRunStatusKey("unknown"), "backups.run_status_unknown");

  assert.equal(backupsListQuery(), "");
  assert.equal(backupsListQuery({ policyId: "core/daily", runId: "run 1", limit: 999 }), "?policy_id=core%2Fdaily&run_id=run%201&limit=500");
  assert.equal(backupsListQuery({ limit: 0 }), "?limit=1");
  assert.equal(backupsListQuery({ limit: Number.NaN }), "?limit=50");
});

test("backupsApi wrappers call all 14 /api/v2/backups/* endpoints with expected method, path, and CSRF", async () => {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const rec = (payload: Record<string, unknown>, status = 200) => async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
  };

  await getBackupsStatus({ fetchImpl: rec({ ok: true, mode: "shadow", module_available: true }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/status");

  await listBackupPolicies({ fetchImpl: rec({ ok: true, mode: "shadow", module_available: true, policies: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/policies");

  await getBackupPolicy("core/1", { fetchImpl: rec({ ok: true, mode: "shadow", policy: CORE_POLICY }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/policies/core%2F1");

  await createBackupPolicy({ id: "c1", name: "C1", kind: "core_archive", enabled: true, interval_s: 3600, retain_count: 5 }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", policy: CORE_POLICY }, 201) });
  assert.equal(calls.at(-1)?.init?.method, "POST");
  assert.equal((calls.at(-1)?.init?.headers as Record<string, string>)["X-CSRF-Token"], "tok");

  await updateBackupPolicy("core/1", { name: "Updated" }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", policy: CORE_POLICY }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/policies/core%2F1");
  assert.equal(calls.at(-1)?.init?.method, "PATCH");

  await deleteBackupPolicy("core/1", { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", deleted: "core/1" }) });
  assert.equal(calls.at(-1)?.init?.method, "DELETE");

  await listBackupRuns({ policyId: "core-daily", limit: 25, fetchImpl: rec({ ok: true, mode: "shadow", runs: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/runs?policy_id=core-daily&limit=25");

  await getBackupRun("run/1", { fetchImpl: rec({ ok: true, mode: "shadow", run: { id: "run/1" } }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/runs/run%2F1");

  await listBackupVerifyResults({ policyId: "pbs-fleet", limit: 10, fetchImpl: rec({ ok: true, mode: "shadow", verify_results: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/verify-results?policy_id=pbs-fleet&limit=10");

  await listBackupRestoreDrills({ policyId: "core-daily", runId: "r1", limit: 10, fetchImpl: rec({ ok: true, mode: "shadow", drills: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/drills?policy_id=core-daily&run_id=r1&limit=10");

  await triggerBackupRun("core/1", { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", run: { id: "r1" } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/policies/core%2F1/run");
  assert.equal(calls.at(-1)?.init?.method, "POST");

  await triggerBackupVerifyPBS("pbs/1", { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", verify_result: { id: 1 } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/policies/pbs%2F1/verify-pbs");

  await triggerBackupRestoreDrill("run/1", { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", drill: { id: 1 } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/runs/run%2F1/drill");

  await triggerBackupEvaluateDue({ csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", summary: { due_runs: 0, due_drills: 0, runs_executed: 0, verifies_executed: 0, drills_executed: 0, pruned_run_ids: [] } }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/backups/evaluate-due");
  assert.equal(calls.length, 14);
});
