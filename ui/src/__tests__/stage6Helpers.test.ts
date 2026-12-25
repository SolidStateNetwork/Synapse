import assert from "node:assert/strict";
import test from "node:test";
import { ApiV2Error } from "../api.ts";
import { extractPlaceholders, localizeApiError, translate } from "../i18n/runtime.ts";
import { stage6De } from "../i18n/stage6De.ts";
import { stage6En } from "../i18n/stage6En.ts";
import {
  applyStage6SystemUpdate,
  checkStage6SystemUpdate,
  createStage6Cartridge,
  deleteStage6CustomCartridge,
  deleteStage6Playbook,
  deployStage6Blueprint,
  getStage6Blueprints,
  getStage6LexiconDocs,
  getStage6Playbook,
  getStage6UpdateStatus,
  getStage6WebhookMetadata,
  listStage6Cartridges,
  listStage6Playbooks,
  listStage6ProjectNodes,
  planStage6SystemUpdate,
  rotateStage6PlaybookWebhook,
  runStage6Playbook,
  saveStage6Playbook,
  toggleStage6Cartridge,
  undeployStage6Blueprint,
  unassignStage6ProjectNode,
  updateStage6LexiconDoc,
  updateStage6Playbook,
  assignStage6ProjectNode,
  getStage6ProjectVisibility,
  setStage6ProjectVisibility,
} from "../stage6Api.ts";
import {
  STAGE6_AUTONOMY_TIERS,
  STAGE6_BIND_ADDRESSES,
  STAGE6_CORS_POLICIES,
  STAGE6_LEXICON_DOCS,
  STAGE6_PLAYBOOK_ACTIONS,
  STAGE6_SHA256_PATTERN,
  STAGE6_SLUG_PATTERN,
  STAGE6_UPDATE_KINDS,
  badgeClassForAutonomyTier,
  badgeClassForBlueprintStatus,
  badgeClassForPlaybookStatus,
  badgeClassForUpdateStatus,
  badgeClassForVisibility,
  buildBlueprintDeployPayload,
  buildBlueprintUndeployPayload,
  buildCartridgeCreatePayload,
  buildCartridgeTogglePayload,
  buildLexiconUpdatePayload,
  buildPlaybookSavePayload,
  buildProjectNodeAssignPayload,
  buildProjectVisibilityPayload,
  buildUpdateApplyPayload,
  buildUpdatePlanPayload,
  hasControlChars,
  isValidSha256,
  isValidStage6Slug,
  parsePlaybookStepsInput,
  truncateStage6Digest,
  validateCronExpr,
  validateHttpsArtifactUrl,
} from "../stage6Helpers.ts";

const VALID_SHA = "a".repeat(64);
const ALT_SHA = "0123456789abcdef".repeat(4);

test("STAGE6_SLUG_PATTERN compiles with RegExp v flag and rejects traversal or invalid slugs", () => {
  const re = new RegExp(`^(?:${STAGE6_SLUG_PATTERN})$`, "v");
  for (const valid of ["edge-lab", "pb.01", "My_Plan-1", "a", "a".repeat(64), "0.1_2-3"]) {
    assert.equal(re.test(valid), true, `pattern should accept ${valid}`);
    assert.equal(isValidStage6Slug(valid), true, `helper should accept ${valid}`);
  }
  for (const invalid of ["", "..", "-bad", "_bad", ".bad", "a..b", "a".repeat(65), "bad slug", "bad\n", "bad\x00", "bad\x85"]) {
    assert.equal(re.test(invalid), false, `pattern should reject ${JSON.stringify(invalid)}`);
    assert.equal(isValidStage6Slug(invalid), false, `helper should reject ${JSON.stringify(invalid)}`);
  }
});

test("hasControlChars detects C0, DEL, and C1 control characters", () => {
  assert.equal(hasControlChars("normal text 123_.-/"), false);
  assert.equal(hasControlChars(""), false);
  for (const ch of ["\x00", "\x07", "\x0a", "\x0d", "\x1f", "\x7f", "\x80", "\x85", "\x9f"]) {
    assert.equal(hasControlChars(`a${ch}b`), true, `should flag control char ${ch.charCodeAt(0)}`);
  }
});

test("validateCronExpr matches Go 5-field cron rules", () => {
  for (const ok of ["", "   ", "* * * * *", "0 */2 * * *", "15,45 9-17 1,15 1-12 0-7", "0 0 1 1 0", "5/10 * * * *"]) {
    assert.equal(validateCronExpr(ok), true, `cron should accept ${JSON.stringify(ok)}`);
  }
  for (const bad of [
    "* * * *",
    "* * * * * *",
    "60 * * * *",
    "* 24 * * *",
    "* * 0 * *",
    "* * 32 * *",
    "* * * 0 *",
    "* * * 13 *",
    "* * * * 8",
    "*/0 * * * *",
    "*/60 * * * *",
    "1+2 * * * *",
    "10-5 * * * *",
    "1,,2 * * * *",
    "0 0 * * *\n",
    "0 ".repeat(33).trim(),
    "abc * * * *",
    "*/-1 * * * *",
  ]) {
    assert.equal(validateCronExpr(bad), false, `cron should reject ${JSON.stringify(bad)}`);
  }
});

test("validateHttpsArtifactUrl enforces public https:// URLs and rejects SSRF targets", () => {
  assert.equal(validateHttpsArtifactUrl("https://releases.example.com/synapse.tar.gz"), true);
  assert.equal(validateHttpsArtifactUrl("https://203.0.113.10/synapse.tar.gz"), true);
  assert.equal(validateHttpsArtifactUrl("https://[2001:4860:4860::8888]/synapse.tar.gz"), true);

  for (const bad of [
    "",
    "http://releases.example.com/synapse.tar.gz",
    "ftp://releases.example.com/synapse.tar.gz",
    "https://user:pass@releases.example.com/synapse.tar.gz",
    "https://user@releases.example.com/synapse.tar.gz",
    "https://localhost/a.tar.gz",
    "https://localhost./a.tar.gz",
    "https://sub.localhost/a.tar.gz",
    "https://sub.localhost./a.tar.gz",
    "https://127.0.0.1/a.tar.gz",
    "https://127.255.0.1/a.tar.gz",
    "https://[::1]/a.tar.gz",
    "https://0.0.0.0/a.tar.gz",
    "https://10.0.0.5/a.tar.gz",
    "https://172.16.0.1/a.tar.gz",
    "https://172.31.255.254/a.tar.gz",
    "https://192.168.1.10/a.tar.gz",
    "https://100.64.0.1/a.tar.gz",
    "https://100.127.255.254/a.tar.gz",
    "https://169.254.169.254/latest/meta-data",
    "https://[fe80::1]/a.tar.gz",
    "https://[fc00::1]/a.tar.gz",
    "https://[fd12:3456::1]/a.tar.gz",
    "https://2130706433/a.tar.gz",
    "https://0x7f000001/a.tar.gz",
    "https://0177.0.0.1/a.tar.gz",
    "https://127.1/a.tar.gz",
    "https://0x7f.0.0.1/a.tar.gz",
    "https://releases.example.com/\x00bad",
    "https://[::ffff:127.0.0.1]/a.tar.gz",
    "https://[::ffff:10.0.0.1]/a.tar.gz",
    "https://[::]/a.tar.gz",
  ]) {
    assert.equal(validateHttpsArtifactUrl(bad), false, `URL should be rejected: ${bad}`);
  }
});

test("STAGE6_SHA256_PATTERN and isValidSha256 accept only 64 lowercase hex characters", () => {
  const re = new RegExp(`^(?:${STAGE6_SHA256_PATTERN})$`, "v");
  assert.equal(re.test(VALID_SHA), true);
  assert.equal(re.test(ALT_SHA), true);
  assert.equal(isValidSha256(VALID_SHA), true);
  assert.equal(isValidSha256(ALT_SHA), true);
  for (const bad of ["", "A".repeat(64), "a".repeat(63), "a".repeat(65), "g".repeat(64), ` ${VALID_SHA}`]) {
    assert.equal(re.test(bad), false, `SHA pattern should reject ${bad}`);
    assert.equal(isValidSha256(bad), false, `SHA helper should reject ${bad}`);
  }
});

test("parsePlaybookStepsInput validates JSON/CSV, allowlist, limits, unique IDs, self-edges, and cycles", () => {
  const csv = parsePlaybookStepsInput([
    "step1,audit_note,step2,step3,initial check",
    "step2,verify_lexicon,,,done",
    "step3,noop_gate",
  ].join("\n"));
  assert.equal(csv.ok, true);
  if (csv.ok) {
    assert.equal(csv.payload.length, 3);
    assert.deepEqual(csv.payload[0], {
      id: "step1",
      action: "audit_note",
      on_success: "step2",
      on_failure: "step3",
      note: "initial check",
    });
  }

  const json = parsePlaybookStepsInput(JSON.stringify([
    { id: "a", action: "emit_event", on_success: "b" },
    { id: "b", action: "check_blueprint", on_failure: "c" },
    { id: "c", action: "fail_gate" },
  ]));
  assert.equal(json.ok, true);

  assert.equal(parsePlaybookStepsInput("").ok, false);
  assert.equal(parsePlaybookStepsInput("[]").ok, false);
  assert.equal(parsePlaybookStepsInput("[bad json").ok, false);
  assert.equal(parsePlaybookStepsInput("s1,exec_shell").ok, false);
  assert.equal(parsePlaybookStepsInput("s1,audit_note\ns1,noop_gate").ok, false);
  assert.equal(parsePlaybookStepsInput("s1,audit_note,missing").ok, false);
  assert.equal(parsePlaybookStepsInput("..bad,audit_note").ok, false);

  // Self-edge
  const selfEdge = parsePlaybookStepsInput("s1,audit_note,s1");
  assert.equal(selfEdge.ok, false);
  if (!selfEdge.ok) assert.equal(selfEdge.errorKey, "stage6.val_steps_cycle");

  // Multi-node cycle
  const cycle = parsePlaybookStepsInput("a,audit_note,b\nb,verify_lexicon,c\nc,noop_gate,,a");
  assert.equal(cycle.ok, false);
  if (!cycle.ok) assert.equal(cycle.errorKey, "stage6.val_steps_cycle");

  // Disconnected cycle (tests full 3-color DFS across all nodes)
  const disconnected = parsePlaybookStepsInput("entry,audit_note\nx,noop_gate,y\ny,noop_gate,x");
  assert.equal(disconnected.ok, false);
  if (!disconnected.ok) assert.equal(disconnected.errorKey, "stage6.val_steps_cycle");

  // Diamond DAG (NOT a cycle!)
  const diamond = parsePlaybookStepsInput("a,audit_note,b,c\nb,noop_gate,d\nc,noop_gate,d\nd,emit_event");
  assert.equal(diamond.ok, true);

  // > 32 steps rejected
  const tooMany = Array.from({ length: 33 }, (_, i) => `s${i},noop_gate`).join("\n");
  assert.equal(parsePlaybookStepsInput(tooMany).ok, false);

  // Long note > 200 chars or control char rejected
  assert.equal(parsePlaybookStepsInput(`s1,audit_note,,,${"x".repeat(201)}`).ok, false);
  assert.equal(parsePlaybookStepsInput("s1,audit_note,,,bad\x00note").ok, false);
});

test("Stage 6 constants match Go allowlists and badge/digest helpers stay consistent", () => {
  assert.deepEqual([...STAGE6_PLAYBOOK_ACTIONS], ["audit_note", "verify_lexicon", "check_blueprint", "emit_event", "noop_gate", "fail_gate"]);
  assert.deepEqual([...STAGE6_LEXICON_DOCS], ["Architecture.md", "Memory.md", "Milestones.md", "AGENTS.md"]);
  assert.deepEqual([...STAGE6_AUTONOMY_TIERS], ["TIER_1_UNLEASHED", "TIER_2_WORKSPACE_JAIL", "TIER_3_SUPERVISED"]);
  assert.deepEqual([...STAGE6_BIND_ADDRESSES], ["127.0.0.1", "::1", "0.0.0.0"]);
  assert.deepEqual([...STAGE6_CORS_POLICIES], ["same-origin", "none"]);
  assert.deepEqual([...STAGE6_UPDATE_KINDS], ["core", "axon", "fleet"]);

  assert.equal(badgeClassForBlueprintStatus("deployed"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForBlueprintStatus("failed"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForBlueprintStatus("disabled"), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForBlueprintStatus("undeployed"), "syn-badge syn-badge-warn");

  assert.equal(badgeClassForPlaybookStatus("succeeded"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForPlaybookStatus("rolled_back"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForPlaybookStatus("failed"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForPlaybookStatus("never"), "syn-badge syn-badge-muted");

  assert.equal(badgeClassForUpdateStatus("applied"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForUpdateStatus("canary_applied"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForUpdateStatus("planned"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForUpdateStatus("failed"), "syn-badge syn-badge-danger");

  assert.equal(badgeClassForAutonomyTier("TIER_1_UNLEASHED"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForAutonomyTier("TIER_2_WORKSPACE_JAIL"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForAutonomyTier("TIER_3_SUPERVISED"), "syn-badge syn-badge-warn");

  assert.equal(badgeClassForVisibility("public"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForVisibility("private"), "syn-badge syn-badge-ok");

  assert.equal(truncateStage6Digest(""), "—");
  assert.equal(truncateStage6Digest("short"), "short");
  assert.equal(truncateStage6Digest(ALT_SHA), "01234567…cdef");
  assert.equal(truncateStage6Digest(`sha256:${ALT_SHA}`), "01234567…cdef");
});

test("Stage 6 payload builders validate strictly and never emit actor, tenant_id, or webhook_secret", () => {
  const assertNoSpoof = (obj: object): void => {
    assert.equal("actor" in obj, false);
    assert.equal("tenant_id" in obj, false);
    assert.equal("webhook_secret" in obj, false);
  };

  const bpDeploy = buildBlueprintDeployPayload({
    blueprintId: "health-beacon-4060",
    projectId: "edge-lab",
    nodeId: "node-1",
    port: "4060",
    bindAddress: "127.0.0.1",
    corsPolicy: "same-origin",
    approvalId: "apr-1",
  });
  assert.equal(bpDeploy.ok, true);
  if (bpDeploy.ok) {
    assertNoSpoof(bpDeploy.payload);
    assert.equal(bpDeploy.payload.port, 4060);
    assert.equal(bpDeploy.payload.approval_id, "apr-1");
  }
  assert.equal(buildBlueprintDeployPayload({ blueprintId: "bad..id", projectId: "", nodeId: "", port: "99999", bindAddress: "127.0.0.1", corsPolicy: "same-origin", approvalId: "" }).ok, false);
  for (const badPort of ["80", "1023", "22", "8090", "51820", "8443"]) {
    assert.equal(buildBlueprintDeployPayload({ blueprintId: "health-beacon-4060", projectId: "", nodeId: "", port: badPort, bindAddress: "127.0.0.1", corsPolicy: "same-origin", approvalId: "" }).ok, false, `port ${badPort} must be rejected`);
  }

  const bpUndep = buildBlueprintUndeployPayload("edge-lab", "node-1", "apr-2");
  assert.equal(bpUndep.ok, true);
  if (bpUndep.ok) assertNoSpoof(bpUndep.payload);

  const pb = buildPlaybookSavePayload({
    id: "daily-audit",
    projectId: "edge-lab",
    name: "Daily Audit",
    cronExpr: "0 3 * * *",
    enabled: true,
    stepsText: "check,audit_note",
  });
  assert.equal(pb.ok, true);
  if (pb.ok) assertNoSpoof(pb.payload);
  assert.equal(buildPlaybookSavePayload({ id: "webhook", projectId: "edge-lab", name: "Bad", cronExpr: "", enabled: true, stepsText: "a,audit_note" }).ok, false);

  const updPlan = buildUpdatePlanPayload({
    id: "plan-1",
    projectId: "edge-lab",
    targetKind: "fleet",
    targetVersion: "2.6.0",
    targetNodesText: "node-1, node-2",
    canaryNodeId: "node-1",
    artifactUrl: "https://releases.example.com/synapse.tar.gz",
    artifactSha256: VALID_SHA,
    signature: "",
    payloadText: "",
  });
  assert.equal(updPlan.ok, true);
  if (updPlan.ok) {
    assertNoSpoof(updPlan.payload);
    assert.deepEqual(updPlan.payload.target_nodes, ["node-1", "node-2"]);
  }
  // Signature without payload fails locally instead of hitting HTTP 422.
  const sigNoPayload = buildUpdatePlanPayload({
    id: "plan-sig-missing",
    projectId: "edge-lab",
    targetKind: "core",
    targetVersion: "2.6.0",
    targetNodesText: "node-1",
    canaryNodeId: "node-1",
    artifactUrl: "https://releases.example.com/synapse.tar.gz",
    artifactSha256: VALID_SHA,
    signature: "untrusted comment: test\nsig\ntrusted comment: t\ngsig",
    payloadText: "",
  });
  assert.equal(sigNoPayload.ok, false);
  if (!sigNoPayload.ok) assert.equal(sigNoPayload.errorKey, "stage6.val_payload_required");
  // Signature with payload encodes payload UTF-8 -> standard base64 for Go []byte.
  const sigWithPayload = buildUpdatePlanPayload({
    id: "plan-sig-ok",
    projectId: "edge-lab",
    targetKind: "core",
    targetVersion: "2.6.0",
    targetNodesText: "node-1",
    canaryNodeId: "node-1",
    artifactUrl: "https://releases.example.com/synapse.tar.gz",
    artifactSha256: VALID_SHA,
    signature: "untrusted comment: test\nsig\ntrusted comment: t\ngsig",
    payloadText: `${VALID_SHA}  synapse.tar.gz\n`,
  });
  assert.equal(sigWithPayload.ok, true);
  if (sigWithPayload.ok) {
    assert.equal(Buffer.from(sigWithPayload.payload.payload ?? "", "base64").toString("utf8"), `${VALID_SHA}  synapse.tar.gz\n`);
  }
  // Fleet without canary fails
  assert.equal(buildUpdatePlanPayload({
    id: "plan-2",
    projectId: "edge-lab",
    targetKind: "fleet",
    targetVersion: "2.6.0",
    targetNodesText: "node-1",
    canaryNodeId: "",
    artifactUrl: "https://releases.example.com/synapse.tar.gz",
    artifactSha256: VALID_SHA,
    signature: "",
    payloadText: "",
  }).ok, false);

  const updApply = buildUpdateApplyPayload("plan-1", "canary", "apr-9");
  assert.equal(updApply.ok, true);
  if (updApply.ok) assertNoSpoof(updApply.payload);
  assert.equal(buildUpdateApplyPayload("plan-1", "canary", "").ok, false);

  const cartCreate = buildCartridgeCreatePayload("custom-rule", "# Title\nSafe rule.");
  assert.equal(cartCreate.ok, true);
  if (cartCreate.ok) assertNoSpoof(cartCreate.payload);
  assert.equal(buildCartridgeCreatePayload("UpperBad", "ok").ok, false);

  const cartToggle = buildCartridgeTogglePayload("docker-first", true);
  assert.equal(cartToggle.ok, true);
  if (cartToggle.ok) assertNoSpoof(cartToggle.payload);

  const lex = buildLexiconUpdatePayload("Architecture.md", "replace_section", "body", "<!--S-->", "<!--E-->");
  assert.equal(lex.ok, true);
  if (lex.ok) assertNoSpoof(lex.payload);
  assert.equal(buildLexiconUpdatePayload("Secret.md", "overwrite", "body", "", "").ok, false);

  const nodeAssign = buildProjectNodeAssignPayload("node-1", "TIER_2_WORKSPACE_JAIL", "");
  assert.equal(nodeAssign.ok, true);
  if (nodeAssign.ok) assertNoSpoof(nodeAssign.payload);

  const vis = buildProjectVisibilityPayload("public");
  assert.equal(vis.ok, true);
  if (vis.ok) assertNoSpoof(vis.payload);
});

test("stage6Api uses exact routes, query encoding, and omits spoofable fields", async () => {
  const calls: Array<{ url: string; method: string; body?: string }> = [];
  const fakeFetch = async (input: string, init?: RequestInit): Promise<Response> => {
    calls.push({ url: String(input), method: init?.method ?? "GET", body: init?.body ? String(init.body) : undefined });
    return new Response(JSON.stringify({ ok: true, mode: "stage6" }), { status: 200, headers: { "Content-Type": "application/json" } });
  };
  const opts = { fetchImpl: fakeFetch, csrfToken: "csrf-test" };

  await getStage6Blueprints({ projectId: "edge-lab", nodeId: "n1", limit: 20 }, opts);
  await deployStage6Blueprint("health-beacon-4060", { project_id: "edge-lab", port: 4060 }, opts);
  await undeployStage6Blueprint("health-beacon-4060", { project_id: "edge-lab" }, opts);
  await listStage6Playbooks({ projectId: "edge-lab", limit: 10 }, opts);
  await saveStage6Playbook({ id: "pb1", name: "PB", enabled: true, steps: [{ id: "s1", action: "audit_note" }] }, opts);
  await getStage6Playbook("pb1", { limit: 5 }, opts);
  await updateStage6Playbook("pb1", { name: "PB2", enabled: false, steps: [{ id: "s1", action: "noop_gate" }] }, opts);
  await deleteStage6Playbook("pb1", opts);
  await runStage6Playbook("pb1", opts);
  await rotateStage6PlaybookWebhook("pb1", opts);
  await getStage6WebhookMetadata(opts);
  await getStage6UpdateStatus({ projectId: "edge-lab", limit: 15 }, opts);
  await checkStage6SystemUpdate({ artifact_url: "https://releases.example.com/a.tar.gz", artifact_sha256: VALID_SHA }, opts);
  await planStage6SystemUpdate({ id: "u1", target_kind: "core", target_version: "2.6.0", artifact_url: "https://releases.example.com/a.tar.gz", artifact_sha256: VALID_SHA }, opts);
  await applyStage6SystemUpdate({ plan_id: "u1", stage: "fleet", approval_id: "apr-1" }, opts);
  await getStage6LexiconDocs("edge-lab", "Architecture.md", opts);
  await updateStage6LexiconDoc("edge-lab", { name: "Architecture.md", mode: "overwrite", content: "hi" }, opts);
  await listStage6Cartridges("edge-lab", opts);
  await createStage6Cartridge("edge-lab", { id: "c1", content: "md" }, opts);
  await toggleStage6Cartridge("edge-lab", "c1", true, opts);
  await deleteStage6CustomCartridge("edge-lab", "c1", opts);
  await listStage6ProjectNodes("edge-lab", 12, opts);
  await assignStage6ProjectNode("edge-lab", { node_id: "n1", autonomy_tier: "TIER_2_WORKSPACE_JAIL" }, opts);
  await unassignStage6ProjectNode("edge-lab", "n1", opts);
  await getStage6ProjectVisibility("edge-lab", opts);
  await setStage6ProjectVisibility("edge-lab", "public", opts);

  assert.equal(calls.length, 26);
  assert.equal(calls[0].url, "/api/v2/blueprints?project_id=edge-lab&node_id=n1&limit=20");
  assert.equal(calls[1].url, "/api/v2/blueprints/health-beacon-4060/deploy");
  assert.equal(calls[2].url, "/api/v2/blueprints/health-beacon-4060/undeploy");
  assert.equal(calls[3].url, "/api/v2/playbooks?project_id=edge-lab&limit=10");
  assert.equal(calls[4].url, "/api/v2/playbooks");
  assert.equal(calls[5].url, "/api/v2/playbooks/pb1?limit=5");
  assert.equal(calls[6].method, "PUT");
  assert.equal(calls[7].method, "DELETE");
  assert.equal(calls[8].url, "/api/v2/playbooks/pb1/run");
  assert.equal(calls[9].url, "/api/v2/playbooks/pb1/webhook/rotate");
  assert.equal(calls[10].url, "/api/v2/playbooks/webhook");
  assert.equal(calls[11].url, "/api/v2/system-update?project_id=edge-lab&limit=15");
  assert.equal(calls[12].url, "/api/v2/system-update");
  assert.equal(JSON.parse(calls[12].body ?? "{}").action, "check");
  assert.equal(JSON.parse(calls[13].body ?? "{}").action, "plan");
  assert.equal(JSON.parse(calls[14].body ?? "{}").action, "apply");
  assert.equal(calls[15].url, "/api/v2/projects/edge-lab/lexicon?name=Architecture.md");
  assert.equal(calls[16].method, "PUT");
  assert.equal(calls[18].url, "/api/v2/projects/edge-lab/cartridges");
  assert.equal(JSON.parse(calls[18].body ?? "{}").action, "create");
  assert.equal(JSON.parse(calls[19].body ?? "{}").action, "toggle");
  assert.equal(calls[20].url, "/api/v2/projects/edge-lab/cartridges/c1");
  assert.equal(calls[21].url, "/api/v2/projects/edge-lab/nodes?limit=12");
  assert.equal(calls[23].url, "/api/v2/projects/edge-lab/nodes/n1");
  assert.equal(calls[25].method, "PUT");
});

test("stage6En and stage6De stay 1:1 with matching placeholders and informal German", () => {
  const enKeys = Object.keys(stage6En).sort();
  const deKeys = Object.keys(stage6De).sort();
  assert.deepEqual(deKeys, enKeys);
  const formalRe = /\b(?:Sie|Ihr|Ihre|Ihrem|Ihren|Ihrer|Ihres|Ihnen)\b/;
  for (const key of enKeys) {
    assert.ok(key.startsWith("stage6."), `key must start with stage6.: ${key}`);
    const k = key as keyof typeof stage6En;
    assert.deepEqual(extractPlaceholders(stage6De[k]), extractPlaceholders(stage6En[k]), key);
    assert.equal(formalRe.test(stage6De[k]), false, `formal German forbidden in ${key}: ${stage6De[k]}`);
  }
  assert.match(stage6En["stage6.shadow_banner"], /ADR-038/);
  assert.match(stage6En["stage6.shadow_banner"], /P7c/);
  assert.match(stage6En["stage6.shadow_banner"], /TIER_3_SUPERVISED/);
  assert.match(stage6En["stage6.shadow_banner"], /apps\/core-web/);
  assert.doesNotMatch(stage6En["stage6.confirm_delete_body"], /\{(?:approval|secret|token|key)/i);
});

test("localizeApiError maps every Stage 6 server error and never turns 422 into 401", () => {
  const cases: Array<[number, string, keyof typeof stage6En]> = [
    [400, "invalid stage6 request input", "stage6.err_invalid_input"],
    [400, "reserved playbook id", "stage6.err_reserved_playbook_id"],
    [400, "conflicting id and plan_id", "stage6.err_conflicting_plan_id"],
    [404, "stage6 resource not found", "stage6.err_not_found"],
    [409, "approval required for TIER_3_SUPERVISED operation", "stage6.err_approval_required"],
    [409, "stage6 resource conflict", "stage6.err_conflict"],
    [409, "stage6 resource limit reached", "stage6.err_capacity"],
    [409, "built-in cartridge is read-only", "stage6.err_protected_cartridge"],
    [409, "canary verification required before fleet apply", "stage6.err_canary_required"],
    [422, "public clean-room policy violation", "stage6.err_clean_room"],
    [422, "signature verification failed", "stage6.err_signature_invalid"],
    [422, "cycle detected in playbook DAG", "stage6.err_cycle_detected"],
    [422, "invalid system update input", "stage6.err_update_invalid_input"],
    [422, "invalid system update plan", "stage6.err_update_invalid_plan"],
    [503, "stage6 applier unavailable", "stage6.err_applier_unavailable"],
    [503, "stage6 vault unavailable", "stage6.err_vault_unavailable"],
  ];

  for (const [status, msg, expectedKey] of cases) {
    const err = new ApiV2Error(msg, { status, serverError: msg });
    const enMsg = localizeApiError(err, (k, p) => translate("en", k, p));
    const deMsg = localizeApiError(err, (k, p) => translate("de", k, p));
    assert.equal(enMsg, stage6En[expectedKey], `en mapping for ${status} ${msg}`);
    assert.equal(deMsg, stage6De[expectedKey], `de mapping for ${status} ${msg}`);
    if (status === 422) {
      assert.notEqual(enMsg, translate("en", "error.http_401"));
      assert.notEqual(deMsg, translate("de", "error.http_401"));
    }
  }
});
