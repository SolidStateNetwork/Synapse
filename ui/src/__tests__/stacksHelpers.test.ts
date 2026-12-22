import test from "node:test";
import assert from "node:assert/strict";
import { fetchShadowModuleSnapshot } from "../shadowSnapshot.ts";
import {
  createStack, deleteStack, deleteStackSecret, deployStack, disableStackWebhook,
  getStack, getStacksStatus, importLegacyStacks, listStackDeployments,
  listStackRevisions, listStacks, redeployStack, refreshStackStatus, removeStack,
  rollbackStack, rotateStackWebhook, setStackSecret, updateStack,
  type StackDefinitionRecord,
} from "../stacksApi.ts";
import {
  EMPTY_STACK_FORM, FORBIDDEN_STACK_ENV_KEYS, STACK_AUTONOMY_TIERS,
  STACK_ENV_KEY_PATTERN, STACK_SLUG_PATTERN, badgeClassForAutonomyTier,
  badgeClassForDeploymentStatus, badgeClassForStackStatus, buildCreateStackPayload,
  buildDeployStackPayload, buildRollbackStackPayload, buildStackSecretPayload,
  buildTierApprovalPayload, buildUpdateStackPayload, formatNonSecretEnvText,
  isActiveStackStatus, parseNonSecretEnvText, parsePolicyJson, shortSha,
  stackStatusLabelKey, stackToForm, stacksLimitQuery, stacksListQuery,
  stacksStatusQuery, validateEnvKey, validateNodeOrProjectSlug,
  validateRelativeComposePath, validateStackFilename, validateStackSlug,
} from "../stacksHelpers.ts";

function sampleStack(overrides: Partial<StackDefinitionRecord> = {}): StackDefinitionRecord {
  return {
    id: "edge-cache", project_id: "demo-lab", node_id: "local-node", name: "Edge Cache",
    filename: "compose.yaml", repo_url: "https://example.invalid/repo.git", branch: "main",
    compose_path: "compose.yaml", active_revision_id: "rev-01", current_status: "deployed",
    status_reason: "", policy_json: "{\"allow_bind_mounts\":false}",
    non_secret_env: { APP_PORT: "8080" }, secret_keys: ["CACHE_AUTH_TOKEN"],
    webhook_enabled: true, webhook_key_prefix: "syn_whk_abcd", source: "core",
    created_at: "2026-12-22T10:00:00Z", updated_at: "2026-12-22T10:05:00Z", ...overrides,
  };
}

test("stack slug, env key, filename, and relative path validators match Go rules", () => {
  const slugRx = new RegExp(`^(?:${STACK_SLUG_PATTERN})$`, "v");
  const envRx = new RegExp(`^(?:${STACK_ENV_KEY_PATTERN})$`, "v");
  assert.equal(validateStackSlug("edge-cache_01.a"), "edge-cache_01.a");
  for (const bad of ["", " edge-cache ", "edge\ncache", "bad..slug", "Upper", `a${"0".repeat(64)}`]) {
    assert.equal(validateStackSlug(bad), null, bad);
  }
  assert.equal(validateNodeOrProjectSlug("demo-lab"), "demo-lab");
  assert.equal(validateNodeOrProjectSlug("bad\x00node"), null);
  assert.equal(slugRx.test("edge-cache_01.a"), true);
  assert.equal(slugRx.test("BAD"), false);

  assert.equal(FORBIDDEN_STACK_ENV_KEYS.length, 10);
  for (const key of FORBIDDEN_STACK_ENV_KEYS) assert.equal(validateEnvKey(key), null, key);
  assert.equal(validateEnvKey("APP_PORT"), "APP_PORT");
  for (const bad of [" APP_PORT ", "APP\nPORT", "lower"]) assert.equal(validateEnvKey(bad), null, bad);
  assert.equal(envRx.test("APP_PORT_2"), true);
  assert.equal(envRx.test("2BAD"), false);

  assert.deepEqual(validateStackFilename(""), { ok: true, value: "compose.yaml", legacyHint: false });
  assert.deepEqual(validateStackFilename("stacks/compose.yaml"), { ok: true, value: "stacks/compose.yaml", legacyHint: false });
  assert.deepEqual(validateStackFilename("docker-compose.yml"), { ok: true, value: "docker-compose.yml", legacyHint: true });
  assert.deepEqual(validateStackFilename("sub/DOCKER-COMPOSE.YAML"), { ok: true, value: "sub/DOCKER-COMPOSE.YAML", legacyHint: true });
  for (const bad of ["/etc/compose.yaml", "\\win\\compose.yaml", "../compose.yaml", "bad\x00.yaml"]) {
    assert.deepEqual(validateStackFilename(bad), { ok: false, errorKey: "stacks.val_filename" });
  }
  assert.equal(validateRelativeComposePath("", "custom.yaml"), "custom.yaml");
  assert.equal(validateRelativeComposePath("dir\\compose.yaml"), "dir/compose.yaml");
  for (const bad of ["/abs/compose.yaml", "a/../b.yaml", "bad\tpath"]) {
    assert.equal(validateRelativeComposePath(bad), null);
  }
});

test("non-secret env parser, formatter, and policy JSON parser enforce strict safety guards", () => {
  assert.deepEqual(parseNonSecretEnvText(""), { ok: true, env: {} });
  assert.deepEqual(parseNonSecretEnvText("  # comment\nAPP_PORT=8080\nLOG_LEVEL = info\n"), {
    ok: true, env: { APP_PORT: "8080", LOG_LEVEL: "info" },
  });
  for (const bad of [
    "NO_EQUALS", "PATH=/bin", "API_TOKEN=abc", "MY_KEY=syn_whk_123456",
    "MY_KEY=ghp_12345678", "MY_KEY=sk-proj-12345678", "MY_KEY=AKIA0123456789ABCDEF",
    `MY_KEY=-----BEGIN ${"PRIVATE"} KEY-----`, "APP_PORT=1\x002",
    Array.from({ length: 129 }, (_, idx) => `VAR_${idx}=1`).join("\n"),
  ]) {
    assert.deepEqual(parseNonSecretEnvText(bad), { ok: false, errorKey: "stacks.val_non_secret_env" }, bad);
  }
  assert.equal(formatNonSecretEnvText(undefined), "");
  assert.equal(formatNonSecretEnvText({ B_KEY: "2", A_KEY: "1" }), "A_KEY=1\nB_KEY=2");

  assert.deepEqual(parsePolicyJson(""), { ok: true });
  for (const bad of [
    "{invalid", "[]", "{\"unknown\":true}", "{\"allow_bind_mounts\":\"yes\"}",
    "{\"allowed_bind_prefixes\":\"nope\"}", "{\"allowed_bind_prefixes\":[1]}",
  ]) {
    assert.deepEqual(parsePolicyJson(bad), { ok: false, errorKey: "stacks.val_policy_json" }, bad);
  }
  assert.deepEqual(parsePolicyJson("{\"allow_bind_mounts\":true,\"allowed_bind_prefixes\":[\"/srv\"]}"), {
    ok: true, policy: { allow_bind_mounts: true, allowed_bind_prefixes: ["/srv"] },
  });
  assert.deepEqual(parsePolicyJson("{\"allow_unpinned_images\":false,\"allow_privileged_ports\":true}"), {
    ok: true, policy: { allow_unpinned_images: false, allow_privileged_ports: true },
  });
});

test("stack payload builders round-trip edits with pointer-field semantics and omit actor/stack_id", () => {
  const rec = sampleStack();
  const form = stackToForm(rec);
  assert.equal(form.id, "edge-cache");
  assert.equal(form.nonSecretEnvText, "APP_PORT=8080");
  assert.equal(stackToForm(sampleStack({ policy_json: "{}" })).policyJson, "");
  assert.equal(stackToForm(sampleStack({ policy_json: "" })).policyJson, "");

  const createBad: Array<[Partial<typeof EMPTY_STACK_FORM>, string]> = [
    [{ id: "BAD" }, "stacks.val_stack_id"],
    [{ id: "a", projectId: "BAD" }, "stacks.val_project_id"],
    [{ id: "a", projectId: "p", nodeId: "BAD" }, "stacks.val_node_id"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "" }, "stacks.val_name"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "x".repeat(121) }, "stacks.val_name"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "N", filename: "../x" }, "stacks.val_filename"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "N", composePath: "/x" }, "stacks.val_compose_path"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "N", repoUrl: "a".repeat(301) }, "stacks.val_repo_url"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "N", branch: "b".repeat(121) }, "stacks.val_branch"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "N", policyJson: "{" }, "stacks.val_policy_json"],
    [{ id: "a", projectId: "p", nodeId: "n", name: "N", nonSecretEnvText: "PATH=/bin" }, "stacks.val_non_secret_env"],
  ];
  for (const [patch, errorKey] of createBad) {
    assert.deepEqual(buildCreateStackPayload({ ...EMPTY_STACK_FORM, ...patch }), { ok: false, errorKey });
  }

  const createOk = buildCreateStackPayload({
    ...EMPTY_STACK_FORM, id: "edge-cache", projectId: "demo-lab", nodeId: "local-node",
    name: "Edge Cache", repoUrl: "https://example.invalid/repo.git",
    policyJson: "{\"allow_bind_mounts\":true}", nonSecretEnvText: "APP_PORT=8080",
  });
  assert.equal(createOk.ok, true);
  if (createOk.ok) {
    assert.equal("actor" in createOk.payload, false);
    assert.deepEqual(createOk.payload.policy, { allow_bind_mounts: true });
    assert.deepEqual(createOk.payload.non_secret_env, { APP_PORT: "8080" });
  }

  const minCreate = buildCreateStackPayload({ ...EMPTY_STACK_FORM, id: "s1", projectId: "p1", nodeId: "n1", name: "Min", branch: "" });
  assert.equal(minCreate.ok, true);
  if (minCreate.ok) {
    assert.equal(minCreate.payload.branch, "main");
    assert.equal("repo_url" in minCreate.payload, false);
    assert.equal("policy" in minCreate.payload, false);
    assert.equal("non_secret_env" in minCreate.payload, false);
  }

  assert.deepEqual(buildUpdateStackPayload(form, rec), { ok: true, payload: {} });
  assert.deepEqual(buildUpdateStackPayload({ ...form, branch: "" }, rec), { ok: true, payload: {} });
  const changedPatch = buildUpdateStackPayload({
    ...form, name: "Edge Cache v2", filename: "docker-compose.yaml", repoUrl: "",
    branch: "release", composePath: "sub/compose.yaml",
    policyJson: "{\"allow_unpinned_images\":true}", nonSecretEnvText: "LOG_LEVEL=debug",
  }, rec);
  assert.equal(changedPatch.ok, true);
  if (changedPatch.ok) {
    assert.deepEqual(changedPatch.payload, {
      name: "Edge Cache v2", filename: "docker-compose.yaml", repo_url: "", branch: "release",
      compose_path: "sub/compose.yaml", policy: { allow_unpinned_images: true },
      non_secret_env: { LOG_LEVEL: "debug" },
    });
    assert.equal("id" in changedPatch.payload, false);
    assert.equal("actor" in changedPatch.payload, false);
  }
  assert.deepEqual(buildUpdateStackPayload({ ...form, policyJson: "" }, rec), { ok: true, payload: { policy: {} } });
  assert.deepEqual(buildUpdateStackPayload({ ...form, policyJson: "" }, sampleStack({ policy_json: "{}" })), { ok: true, payload: {} });
  assert.deepEqual(buildUpdateStackPayload({ ...form, policyJson: "{invalid}" }, sampleStack({ policy_json: "{bad" })), { ok: false, errorKey: "stacks.val_policy_json" });
  assert.deepEqual(buildUpdateStackPayload({ ...form, policyJson: "{\"allow_bind_mounts\":false}" }, sampleStack({ policy_json: "{bad" })), { ok: true, payload: { policy: { allow_bind_mounts: false } } });
  for (const [patch, errorKey] of [
    [{ name: "bad\nname" }, "stacks.val_name"],
    [{ filename: "../bad" }, "stacks.val_filename"],
    [{ repoUrl: "bad\x00url" }, "stacks.val_repo_url"],
    [{ branch: "bad\x00br" }, "stacks.val_branch"],
    [{ composePath: "/abs" }, "stacks.val_compose_path"],
    [{ policyJson: "{" }, "stacks.val_policy_json"],
    [{ nonSecretEnvText: "BAD" }, "stacks.val_non_secret_env"],
  ] as const) {
    assert.deepEqual(buildUpdateStackPayload({ ...form, ...patch }, rec), { ok: false, errorKey });
  }
});

test("secret, tier/approval, deploy, and rollback builders enforce constraints", () => {
  assert.deepEqual(buildStackSecretPayload("PATH", "x"), { ok: false, errorKey: "stacks.val_env_key" });
  assert.deepEqual(buildStackSecretPayload("TOKEN_A", "bad\x00val"), { ok: false, errorKey: "stacks.val_secret_value" });
  assert.deepEqual(buildStackSecretPayload("TOKEN_A", ""), { ok: false, errorKey: "stacks.val_secret_value" });
  assert.deepEqual(buildStackSecretPayload("TOKEN_A", "secret-val"), { ok: true, payload: { key: "TOKEN_A", value: "secret-val" } });

  assert.deepEqual(buildTierApprovalPayload("TIER_9", ""), { ok: false, errorKey: "stacks.val_autonomy_tier" });
  assert.deepEqual(buildTierApprovalPayload("", "bad\x00apr"), { ok: false, errorKey: "stacks.val_control_chars" });
  assert.deepEqual(buildTierApprovalPayload("", "", true), { ok: false, errorKey: "stacks.val_approval_required" });
  assert.deepEqual(buildTierApprovalPayload("TIER_3_SUPERVISED", "", false), { ok: false, errorKey: "stacks.val_approval_required" });
  assert.deepEqual(buildTierApprovalPayload("", ""), { ok: true, payload: {} });
  assert.deepEqual(buildTierApprovalPayload("TIER_2_WORKSPACE_JAIL", " apr-1 "), { ok: true, payload: { autonomy_tier: "TIER_2_WORKSPACE_JAIL", approval_id: "apr-1" } });

  assert.deepEqual(buildDeployStackPayload({ compose: "  ", autonomyTier: "", approvalId: "" }), { ok: false, errorKey: "stacks.val_compose_required" });
  assert.deepEqual(buildDeployStackPayload({ compose: "bad\x00yaml", autonomyTier: "", approvalId: "" }), { ok: false, errorKey: "stacks.val_control_chars" });
  assert.deepEqual(buildDeployStackPayload({ compose: "services: {}", autonomyTier: "TIER_3_SUPERVISED", approvalId: "" }), { ok: false, errorKey: "stacks.val_approval_required" });
  const depOk = buildDeployStackPayload({ compose: "services:\n  web:\n    image: nginx:1.27\n", autonomyTier: "TIER_3_SUPERVISED", approvalId: "apr-01" });
  assert.equal(depOk.ok, true);
  if (depOk.ok) {
    assert.equal("actor" in depOk.payload, false);
    assert.equal("stack_id" in depOk.payload, false);
    assert.equal(depOk.payload.approval_id, "apr-01");
  }
  assert.deepEqual(buildRollbackStackPayload({ revisionId: "", autonomyTier: "", approvalId: "" }), { ok: false, errorKey: "stacks.val_revision_required" });
  assert.deepEqual(buildRollbackStackPayload({ revisionId: "bad\x00rev", autonomyTier: "", approvalId: "" }), { ok: false, errorKey: "stacks.val_control_chars" });
  assert.deepEqual(buildRollbackStackPayload({ revisionId: "rev-01", autonomyTier: "TIER_9", approvalId: "" }), { ok: false, errorKey: "stacks.val_autonomy_tier" });
  assert.deepEqual(buildRollbackStackPayload({ revisionId: " rev-01 ", autonomyTier: "TIER_2_WORKSPACE_JAIL", approvalId: "" }), { ok: true, payload: { revision_id: "rev-01", autonomy_tier: "TIER_2_WORKSPACE_JAIL" } });
});

test("status badges, labels, shortSha, and query builders cover every branch", () => {
  assert.deepEqual(STACK_AUTONOMY_TIERS, ["TIER_1_UNLEASHED", "TIER_2_WORKSPACE_JAIL", "TIER_3_SUPERVISED"]);
  for (const s of ["deployed", "starting", "degraded"]) assert.equal(isActiveStackStatus(s), true);
  for (const s of ["removed", undefined]) assert.equal(isActiveStackStatus(s), false);
  assert.equal(badgeClassForStackStatus("deployed"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForStackStatus("degraded"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForStackStatus("starting"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForStackStatus("failed"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForStackStatus("pending"), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForStackStatus(undefined), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForDeploymentStatus("succeeded"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDeploymentStatus("failed"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForDeploymentStatus("running"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForDeploymentStatus(undefined), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForAutonomyTier("TIER_1_UNLEASHED"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForAutonomyTier("TIER_2_WORKSPACE_JAIL"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForAutonomyTier("TIER_3_SUPERVISED"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForAutonomyTier(undefined), "syn-badge syn-badge-muted");
  for (const [status, key] of [
    ["pending", "stacks.status_pending"], ["starting", "stacks.status_starting"],
    ["deployed", "stacks.status_deployed"], ["degraded", "stacks.status_degraded"],
    ["stopped", "stacks.status_stopped"], ["removed", "stacks.status_removed"],
    ["failed", "stacks.status_failed"], ["succeeded", "stacks.status_succeeded"],
    ["other", "stacks.status_unknown"], [undefined, "stacks.status_unknown"],
  ] as const) assert.equal(stackStatusLabelKey(status), key);
  assert.equal(shortSha(undefined), "—");
  assert.equal(shortSha("  "), "—");
  assert.equal(shortSha("abcdef123456"), "abcdef123456");
  assert.equal(shortSha("abcdef1234567890", 8), "abcdef12…");
  assert.equal(shortSha("abcdef1234567890", 2), "abcdef123456…");
  assert.equal(stacksStatusQuery(), "");
  assert.equal(stacksStatusQuery("edge node/1"), "?node_id=edge%20node%2F1");
  assert.equal(stacksListQuery(), "");
  assert.equal(stacksListQuery({ projectId: "p1", nodeId: "n1", limit: 999 }), "?project_id=p1&node_id=n1&limit=500");
  assert.equal(stacksListQuery({ limit: 0 }), "?limit=1");
  assert.equal(stacksListQuery({ limit: Number.NaN }), "?limit=50");
  assert.equal(stacksLimitQuery(), "");
  assert.equal(stacksLimitQuery(25), "?limit=25");
  assert.equal(stacksLimitQuery(900), "?limit=500");
  assert.equal(stacksLimitQuery(0), "?limit=1");
  assert.equal(stacksLimitQuery(Number.NaN), "?limit=50");
});

test("stacksApi wraps all 18 /api/v2/stacks/* endpoints without actor, stack_id, or legacy_path", async () => {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const rec = (payload: Record<string, unknown>, status = 200) => async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
  };
  const opts = { csrfToken: "csrf-1", fetchImpl: rec({ ok: true, mode: "shadow" }) };
  const s = sampleStack();
  await getStacksStatus({ nodeId: "local-node", fetchImpl: rec({ ok: true, mode: "shadow", module_available: true, docker_available: true, stack_count: 1 }) });
  await listStacks({ projectId: "demo-lab", nodeId: "local-node", limit: 20, fetchImpl: rec({ ok: true, mode: "shadow", module_available: true, stacks: [s] }) });
  await getStack("edge-cache", { fetchImpl: rec({ ok: true, mode: "shadow", stack: s }) });
  await createStack({ id: "edge-cache", project_id: "demo-lab", node_id: "local-node", name: "Edge Cache" }, { csrfToken: "csrf-1", fetchImpl: rec({ ok: true, mode: "shadow", stack: s }, 201) });
  await updateStack("edge-cache", { name: "Updated" }, { csrfToken: "csrf-1", fetchImpl: rec({ ok: true, mode: "shadow", stack: s }) });
  await deleteStack("edge-cache", opts);
  await listStackRevisions("edge-cache", { limit: 15, fetchImpl: rec({ ok: true, mode: "shadow", revisions: [] }) });
  await listStackDeployments("edge-cache", { limit: 15, fetchImpl: rec({ ok: true, mode: "shadow", deployments: [] }) });
  await setStackSecret("edge-cache", { key: "CACHE_AUTH_TOKEN", value: "v1" }, opts);
  await deleteStackSecret("edge-cache", "CACHE_AUTH_TOKEN", opts);
  await deployStack("edge-cache", { compose: "services: {}", autonomy_tier: "TIER_2_WORKSPACE_JAIL" }, opts);
  await redeployStack("edge-cache", { autonomy_tier: "TIER_2_WORKSPACE_JAIL" }, opts);
  await rollbackStack("edge-cache", { revision_id: "rev-01" }, opts);
  await removeStack("edge-cache", { approval_id: "apr-1" }, opts);
  await refreshStackStatus("edge-cache", opts);
  await rotateStackWebhook("edge-cache", opts);
  await disableStackWebhook("edge-cache", opts);
  await importLegacyStacks("demo-lab", opts);
  const impBody = JSON.parse(String(calls.at(-1)?.init?.body)) as Record<string, unknown>;
  assert.deepEqual(impBody, { project_id: "demo-lab" });
  assert.equal("legacy_path" in impBody, false);
  for (const call of calls) {
    if (call.init?.body) {
      const parsed = JSON.parse(String(call.init.body)) as Record<string, unknown>;
      assert.equal("actor" in parsed, false, `actor leaked in ${call.url}`);
      assert.equal("stack_id" in parsed, false, `stack_id leaked in ${call.url}`);
    }
  }
  assert.equal(calls.length, 18);
});

test("fetchShadowModuleSnapshot aggregates all shadow modules including stacks without blocking on failures", async () => {
  const routes: Array<[string, Record<string, unknown>]> = [
    ["/widgets", { ok: true, items: [], module_available: true }],
    ["/status/pages", { ok: true, pages: [], module_available: true }],
    ["/health/monitors", { ok: true, monitors: [], module_available: true }],
    ["/alerts/rules", { ok: true, rules: [], module_available: true }],
    ["/logs/queries", { ok: true, queries: [], module_available: true }],
    ["/logs/bookmarks", { ok: true, bookmarks: [], module_available: true }],
    ["/ai/providers", { ok: true, providers: [], module_available: true }],
    ["/backups/policies", { ok: true, policies: [], module_available: true }],
    ["/panic/status", { ok: true, mode: "shadow", module_available: true, states: [], action_chain_valid: true, action_count: 2 }],
    ["/stacks/status", { ok: true, mode: "shadow", module_available: true, docker_available: true, stack_count: 1 }],
  ];
  const snap = await fetchShadowModuleSnapshot({
    fetchImpl: async (url: string) => {
      const hit = routes.find(([suffix]) => url.includes(suffix));
      return new Response(JSON.stringify(hit ? hit[1] : { ok: true, mode: "shadow", module_available: true, stacks: [sampleStack()] }), { status: 200 });
    },
  });
  assert.equal(snap.stacks?.length, 1);
  assert.equal(snap.stacksModuleAvailable, true);
  assert.equal(snap.stacksDockerAvailable, true);
  assert.equal(snap.panicActionCount, 2);
  assert.equal(snap.firstError, null);

  const partial = await fetchShadowModuleSnapshot({
    fetchImpl: async (url: string) => {
      if (url.includes("/logs/bookmarks")) return new Response(JSON.stringify({ ok: true, bookmarks: [], module_available: true }), { status: 200 });
      if (url.endsWith("/stacks")) return new Response(JSON.stringify({ ok: true, mode: "shadow", module_available: true, stacks: [] }), { status: 200 });
      return new Response(JSON.stringify({ error: "boom" }), { status: 503 });
    },
  });
  assert.equal(partial.logsModuleAvailable, true);
  assert.equal(partial.stacksModuleAvailable, true);
  assert.ok(partial.firstError !== null);

  const allFail = await fetchShadowModuleSnapshot({ fetchImpl: async () => new Response(JSON.stringify({ error: "down" }), { status: 500 }) });
  assert.ok(allFail.firstError !== null);
  assert.equal(allFail.stacks, undefined);
});
