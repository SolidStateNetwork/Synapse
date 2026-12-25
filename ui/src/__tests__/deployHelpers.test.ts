import test from "node:test";
import assert from "node:assert/strict";
import { fetchShadowModuleSnapshot } from "../shadowSnapshot.ts";
import {
  createDeployPipeline,
  deleteDeployPipeline,
  executeDeployRollout,
  executeManualDeployRollback,
  getDeployPipeline,
  getDeployRelease,
  getDeployStatus,
  listDeployCanaryChecks,
  listDeployPipelines,
  listDeployReleases,
  listDeployRollbacks,
  signDeployTopology,
  updateDeployPipeline,
  verifyDeployTopologyDrift,
  type DeployPipelineRecord,
} from "../deployApi.ts";
import {
  DEPLOY_SHA256_PATTERN,
  DEPLOY_SLUG_PATTERN,
  EMPTY_DEPLOY_FORM,
  badgeClassForCanaryPassed,
  badgeClassForDeployStatus,
  buildCreateDeployPipelinePayload,
  buildDeployRolloutPayload,
  buildManualDeployRollbackPayload,
  buildUpdateDeployPipelinePayload,
  canDeleteDeployPipeline,
  deployLimitQuery,
  deployPipelineToForm,
  deployPipelinesQuery,
  deployStatusLabelKey,
  deployStatusQuery,
  formatDeployArtifactRef,
  hasDeployControlChars,
  parseCanaryProbeJson,
  parseDeployNodeList,
  parseDeployTopologyDraft,
  requiresDeployTier3Approval,
  truncateDeployDigest,
  validateCanaryProbe,
  validateDeployArtifactRef,
  validateDeployPipelineNodes,
  validateDeploySha256,
  validateDeploySlug,
} from "../deployHelpers.ts";

function samplePipeline(overrides: Partial<DeployPipelineRecord> = {}): DeployPipelineRecord {
  return {
    id: "core-portal-prod",
    project_id: "observability",
    name: "Core Portal Prod",
    environment: "prod",
    strategy: "canary",
    target_nodes: ["edge-node-01", "app-node-02"],
    canary_nodes: ["edge-node-01"],
    canary_count: 1,
    canary_probe_json: JSON.stringify({
      url: "https://example.invalid/healthz",
      method: "GET",
      expected_status: 200,
      timeout_ms: 2500,
      max_latency_ms: 500,
      sample_count: 2,
      expected_body_contains: "ok",
    }),
    auto_rollback: true,
    require_topology_verify: false,
    active_release_id: "rel-02",
    last_known_good_release_id: "rel-01",
    current_status: "healthy",
    status_reason: "",
    created_at: "2026-12-24T10:00:00Z",
    updated_at: "2026-12-24T10:05:00Z",
    ...overrides,
  };
}

const GOOD_SHA = "a".repeat(64);

test("deploy query builders encode params and clamp limits 1..500 with default 50", () => {
  assert.equal(deployStatusQuery(), "");
  assert.equal(deployStatusQuery("   "), "");
  assert.equal(deployStatusQuery("edge node/1"), "?node_id=edge%20node%2F1");

  assert.equal(deployPipelinesQuery(), "");
  assert.equal(
    deployPipelinesQuery({ projectId: "edge-lab", environment: "prod", limit: 25 }),
    "?project_id=edge-lab&environment=prod&limit=25"
  );
  assert.equal(deployPipelinesQuery({ limit: 0 }), "?limit=1");
  assert.equal(deployPipelinesQuery({ limit: 999 }), "?limit=500");
  assert.equal(deployPipelinesQuery({ limit: Number.NaN }), "?limit=50");

  assert.equal(deployLimitQuery(), "");
  assert.equal(deployLimitQuery(15), "?limit=15");
  assert.equal(deployLimitQuery(-5), "?limit=1");
  assert.equal(deployLimitQuery(1200), "?limit=500");
  assert.equal(deployLimitQuery(Number.POSITIVE_INFINITY), "?limit=50");
});

test("control-char rejection and slug validator enforce strict bounds", () => {
  assert.equal(hasDeployControlChars("clean-slug"), false);
  for (const ch of ["\u0000", "\u0007", "\n", "\r", "\t", "\u001f", "\u007f"]) {
    assert.equal(hasDeployControlChars(`a${ch}b`), true);
  }

  const slugRx = new RegExp(`^(?:${DEPLOY_SLUG_PATTERN})$`, "v");
  assert.equal(slugRx.test("Edge_Node-01.a"), true);
  assert.equal(slugRx.test("-bad"), false);

  assert.equal(validateDeploySlug("Edge_Node-01.a"), "Edge_Node-01.a");
  for (const bad of ["", " padded ", "bad..slug", "bad\nslug", "bad\x00", "-lead", `a${"0".repeat(64)}`, "a/b"]) {
    assert.equal(validateDeploySlug(bad), null, `expected reject for ${JSON.stringify(bad)}`);
  }
});

test("node list parser and pipeline node validator enforce uniqueness and canary subset rules", () => {
  assert.deepEqual(parseDeployNodeList("edge-node-01, app-node-02\nworker-03"), {
    ok: true,
    nodes: ["edge-node-01", "app-node-02", "worker-03"],
  });
  assert.deepEqual(parseDeployNodeList("", { required: false }), { ok: true, nodes: [] });
  assert.equal(parseDeployNodeList("").ok, false);
  assert.equal(parseDeployNodeList("edge-01, edge-01").ok, false);
  assert.equal(parseDeployNodeList("edge-01, bad..node").ok, false);
  assert.equal(parseDeployNodeList("edge-01\x00").ok, false);
  const thirtyThree = Array.from({ length: 33 }, (_, i) => `n-${i}`).join(",");
  assert.equal(parseDeployNodeList(thirtyThree).ok, false);

  assert.deepEqual(validateDeployPipelineNodes("canary", ["n1", "n2"], ["n1"], 1), { ok: true });
  assert.deepEqual(validateDeployPipelineNodes("canary", ["n1"], [], 0), { ok: true });
  assert.deepEqual(validateDeployPipelineNodes("canary", ["n1", "n2"], [], 1), { ok: true });
  assert.deepEqual(validateDeployPipelineNodes("canary", ["n1"], ["n1"], 1), { ok: true });

  // Multi-node canary violations: not strict subset, count >= targets, length mismatch, missing target
  const badCases: Array<[string, string[], string[], number]> = [
    ["canary", [], [], 0],
    ["canary", ["n1", "n1"], [], 0],
    ["canary", ["n1", "n2"], ["n3"], 0],
    ["canary", ["n1", "n2"], ["n1", "n2"], 0],
    ["canary", ["n1", "n2"], [], 2],
    ["canary", ["n1", "n2"], ["n1"], 2],
    ["canary", ["n1", "n2"], ["n1"], -1],
    ["canary", ["n1", "n2"], ["n1"], 1.5],
    ["canary", ["n1", "n2"], ["n1", "n1"], 0],
    ["rolling", ["n1", "n2"], ["n1", "n2"], 0],
    ["all_at_once", ["n1", "n2"], [], 2],
  ];
  for (const [strat, targets, canaries, count] of badCases) {
    assert.equal(validateDeployPipelineNodes(strat, targets, canaries, count).ok, false, `${strat} ${targets} ${canaries} ${count}`);
  }
});

test("canary_probe validator and parseCanaryProbeJson enforce URL, method, bounds, and no NUL", () => {
  const valid = validateCanaryProbe({
    url: "https://example.invalid/healthz",
    method: "HEAD",
    expected_status: 204,
    timeout_ms: 1500,
    max_latency_ms: 300,
    sample_count: 3,
    expected_body_contains: "ok",
  });
  assert.equal(valid.ok, true);
  if (valid.ok) {
    assert.equal(valid.probe.method, "HEAD");
    assert.equal(valid.probe.expected_status, 204);
  }

  const defaults = validateCanaryProbe({ url: "http://127.0.0.1:8080/ok" });
  assert.equal(defaults.ok, true);
  if (defaults.ok) {
    assert.equal(defaults.probe.method, "GET");
    assert.equal(defaults.probe.expected_status, 200);
  }

  const invalidProbes = [
    { url: "" },
    { url: "ftp://example.invalid/healthz" },
    { url: "https://user:pass@example.invalid/healthz" },
    { url: "https://example.invalid/healthz\n" },
    { url: "not-a-url" },
    { url: "https://example.invalid/h", method: "POST" as "GET" },
    { url: "https://example.invalid/h", expected_status: 99 },
    { url: "https://example.invalid/h", expected_status: 600 },
    { url: "https://example.invalid/h", timeout_ms: 499 },
    { url: "https://example.invalid/h", timeout_ms: 15001 },
    { url: "https://example.invalid/h", max_latency_ms: -1 },
    { url: "https://example.invalid/h", sample_count: 6 },
    { url: "https://example.invalid/h", sample_count: -1 },
    { url: "https://example.invalid/h", expected_body_contains: "x".repeat(257) },
    { url: "https://example.invalid/h", expected_body_contains: "a\x00b" },
  ];
  for (const probe of invalidProbes) {
    assert.equal(validateCanaryProbe(probe).ok, false, JSON.stringify(probe));
  }

  const parsed = parseCanaryProbeJson(JSON.stringify({ url: "https://example.invalid/ok", method: "HEAD", expected_status: 201 }));
  assert.equal(parsed.url, "https://example.invalid/ok");
  assert.equal(parsed.method, "HEAD");
  assert.equal(parsed.expected_status, 201);
  assert.deepEqual(parseCanaryProbeJson("{"), { url: "" });
  assert.deepEqual(parseCanaryProbeJson("[]"), { url: "" });
  assert.deepEqual(parseCanaryProbeJson(""), { url: "" });
});

test("artifact ref, sha256, TIER_3 approval check, badges, digest truncation, and delete guard", () => {
  assert.equal(
    validateDeployArtifactRef(`ghcr.io/example/app@sha256:${GOOD_SHA}`),
    `ghcr.io/example/app@sha256:${GOOD_SHA}`
  );
  assert.equal(validateDeployArtifactRef("ghcr.io/example/app:1.2.3"), "ghcr.io/example/app:1.2.3");
  for (const bad of [
    "",
    "   ",
    "app\nref",
    "app;rm -rf /",
    "app|cat",
    "app&bg",
    "app$HOME",
    "app`id`",
    "app<in",
    "app>out",
    "app(sub)",
    "https://user:pass@registry.invalid/app:1.0",
    "registry.invalid/app:latest",
    "registry.invalid/app:LATEST",
    "registry.invalid/app@",
    "registry.invalid/app@sha256:",
    `a${"b".repeat(512)}`,
  ]) {
    assert.equal(validateDeployArtifactRef(bad), null, `expected reject for ${bad}`);
  }

  const shaRx = new RegExp(`^(?:${DEPLOY_SHA256_PATTERN})$`, "v");
  assert.equal(shaRx.test(GOOD_SHA), true);
  assert.equal(validateDeploySha256(GOOD_SHA), GOOD_SHA);
  for (const bad of ["", "A".repeat(64), "a".repeat(63), "a".repeat(65), `${"a".repeat(63)}g`, ` ${GOOD_SHA}`]) {
    assert.equal(validateDeploySha256(bad), null, `expected reject for ${bad}`);
  }

  assert.equal(requiresDeployTier3Approval("prod", "canary", 1), true);
  assert.equal(requiresDeployTier3Approval("staging", "canary", 2), true);
  assert.equal(requiresDeployTier3Approval("dev", "all_at_once", 1), true);
  assert.equal(requiresDeployTier3Approval("staging", "canary", 1), false);
  assert.equal(requiresDeployTier3Approval("dev", "rolling", 1), false);

  assert.equal(canDeleteDeployPipeline("healthy"), true);
  assert.equal(canDeleteDeployPipeline("idle"), true);
  assert.equal(canDeleteDeployPipeline("deploying"), false);
  assert.equal(canDeleteDeployPipeline(undefined), true);

  assert.equal(badgeClassForDeployStatus("healthy"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDeployStatus("promoted"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDeployStatus("succeeded"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDeployStatus("deploying"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForDeployStatus("rolled_back"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForDeployStatus("failed"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForDeployStatus("idle"), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForDeployStatus(undefined), "syn-badge syn-badge-muted");

  assert.equal(badgeClassForCanaryPassed(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForCanaryPassed(false), "syn-badge syn-badge-err");
  assert.equal(badgeClassForCanaryPassed(undefined), "syn-badge syn-badge-muted");

  assert.equal(deployStatusLabelKey("healthy"), "deploy.status_healthy");
  assert.equal(deployStatusLabelKey("rolled_back"), "deploy.status_rolled_back");
  assert.equal(deployStatusLabelKey("unknown-state"), "deploy.status_unknown");

  assert.equal(truncateDeployDigest(undefined), "—");
  assert.equal(truncateDeployDigest("  "), "—");
  assert.equal(truncateDeployDigest("abcdef123456"), "abcdef123456");
  assert.equal(truncateDeployDigest("abcdef1234567890", 8), "abcdef12…");
  assert.equal(truncateDeployDigest("abcdef1234567890", 2), "abcdef123456…");
});

test("create/update/rollout/rollback/topology payload builders strip immutable and forbidden fields", () => {
  const rec = samplePipeline();
  const form = deployPipelineToForm(rec);
  assert.equal(form.id, "core-portal-prod");
  assert.equal(form.targetNodes, "edge-node-01, app-node-02");
  assert.equal(form.canaryNodes, "edge-node-01");
  assert.equal(form.probeUrl, "https://example.invalid/healthz");
  assert.equal(form.probeTimeoutMs, "2500");

  const createOk = buildCreateDeployPipelinePayload(form);
  assert.equal(createOk.ok, true);
  if (createOk.ok) {
    assert.equal(createOk.payload.id, "core-portal-prod");
    assert.equal(createOk.payload.project_id, "observability");
    assert.equal("actor" in createOk.payload, false);
    assert.equal("active_release_id" in createOk.payload, false);
  }
  assert.equal(buildCreateDeployPipelinePayload({ ...EMPTY_DEPLOY_FORM, id: "BAD ID" }).ok, false);
  assert.equal(buildCreateDeployPipelinePayload({ ...form, projectId: "bad..proj" }).ok, false);
  assert.equal(buildCreateDeployPipelinePayload({ ...form, name: "bad\nname" }).ok, false);
  assert.equal(buildCreateDeployPipelinePayload({ ...form, canaryNodes: "unknown-node" }).ok, false);
  assert.equal(buildCreateDeployPipelinePayload({ ...form, probeUrl: "ftp://bad" }).ok, false);

  const updateOk = buildUpdateDeployPipelinePayload(form);
  assert.equal(updateOk.ok, true);
  if (updateOk.ok) {
    for (const forbidden of [
      "id",
      "project_id",
      "active_release_id",
      "last_known_good_release_id",
      "current_status",
      "status_reason",
      "created_at",
      "updated_at",
      "actor",
    ]) {
      assert.equal(forbidden in updateOk.payload, false, `${forbidden} must be omitted from PATCH`);
    }
  }
  assert.equal(buildUpdateDeployPipelinePayload({ ...form, name: "" }).ok, false);

  const rolloutBadApproval = buildDeployRolloutPayload({
    artifactRef: "ghcr.io/example/app:1.0.0",
    artifactSha256: GOOD_SHA,
    approvalId: "",
    requireTier3Approval: true,
  });
  assert.equal(rolloutBadApproval.ok, false);

  const rolloutOk = buildDeployRolloutPayload({
    artifactRef: "ghcr.io/example/app:1.0.0",
    artifactSha256: GOOD_SHA,
    approvalId: "apr-01",
    autonomyTier: "TIER_3_SUPERVISED",
    requireTier3Approval: true,
    allowSameDigest: true,
    summary: "Release 1.0",
  });
  assert.equal(rolloutOk.ok, true);
  if (rolloutOk.ok) {
    assert.equal("actor" in rolloutOk.payload, false);
    assert.equal("pipeline_id" in rolloutOk.payload, false);
    assert.equal("signing_key_b64" in rolloutOk.payload, false);
    assert.equal(rolloutOk.payload.approval_id, "apr-01");
  }
  assert.equal(buildDeployRolloutPayload({ artifactRef: "app:latest", artifactSha256: GOOD_SHA, approvalId: "" }).ok, false);
  assert.equal(buildDeployRolloutPayload({ artifactRef: "app:1.0", artifactSha256: "bad", approvalId: "" }).ok, false);
  assert.equal(buildDeployRolloutPayload({ artifactRef: "app:1.0", artifactSha256: GOOD_SHA, approvalId: "bad\x00" }).ok, false);

  const rbOk = buildManualDeployRollbackPayload({
    targetReleaseId: "rel-01",
    approvalId: "apr-rb-01",
    autonomyTier: "TIER_3_SUPERVISED",
    reason: "Manual recovery",
    verifyCanary: true,
    requireTier3Approval: true,
  });
  assert.equal(rbOk.ok, true);
  if (rbOk.ok) {
    assert.equal("actor" in rbOk.payload, false);
    assert.equal("pipeline_id" in rbOk.payload, false);
    assert.equal("signing_key_b64" in rbOk.payload, false);
    assert.equal(rbOk.payload.verify_canary, true);
  }
  assert.equal(buildManualDeployRollbackPayload({ requireTier3Approval: true, approvalId: "" }).ok, false);
  assert.equal(buildManualDeployRollbackPayload({ targetReleaseId: "bad..rel" }).ok, false);

  const draft = JSON.stringify({
    schema_version: "synapse-topology/v1",
    project_id: "edge-lab",
    services: [{ service_id: "api", name: "API", port: 8080, protocol: "http" }],
    active_cartridges: ["cart-a"],
    routes: [{ route_id: "rt-api", service_id: "api", path: "/api" }],
    signing_key_b64: "should-be-stripped",
  });
  const parsedTopo = parseDeployTopologyDraft(draft);
  assert.equal(parsedTopo.ok, true);
  if (parsedTopo.ok) {
    assert.equal("signing_key_b64" in (parsedTopo.bundle as unknown as Record<string, unknown>), false);
    assert.equal(parsedTopo.bundle.project_id, "edge-lab");
  }
  for (const badJson of [
    "",
    "{",
    "[]",
    JSON.stringify({ schema_version: "", project_id: "edge-lab", services: [], active_cartridges: [], routes: [] }),
    JSON.stringify({ schema_version: "v1", project_id: "BAD!", services: [], active_cartridges: [], routes: [] }),
    JSON.stringify({ schema_version: "v1", project_id: "edge-lab", services: "nope", active_cartridges: [], routes: [] }),
    JSON.stringify({ schema_version: "v1", project_id: "edge-lab", services: [], active_cartridges: "nope", routes: [] }),
    JSON.stringify({ schema_version: "v1", project_id: "edge-lab", services: [], active_cartridges: [], routes: "nope" }),
  ]) {
    assert.equal(parseDeployTopologyDraft(badJson).ok, false, badJson);
  }
});

test("deployApi wraps all 14 /api/v2/deploy/* endpoints and shadowSnapshot handles deploy", async () => {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const rec = (payload: Record<string, unknown>, status = 200) => async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
  };
  const opts = { csrfToken: "csrf-1", fetchImpl: rec({ ok: true, mode: "shadow" }) };
  const p = samplePipeline();
  await getDeployStatus({ nodeId: "local-node", fetchImpl: rec({ ok: true, mode: "shadow", node_id: "local-node", module_available: true, targets_available: true, pipeline_count: 1 }) });
  await listDeployPipelines({ projectId: "observability", environment: "prod", limit: 20, fetchImpl: rec({ ok: true, mode: "shadow", module_available: true, pipelines: [p] }) });
  await getDeployPipeline("core-portal-prod", { fetchImpl: rec({ ok: true, mode: "shadow", pipeline: p }) });
  await createDeployPipeline({ id: "p1", project_id: "edge-lab", name: "P1", environment: "staging", strategy: "canary", target_nodes: ["n1"], canary_probe: { url: "https://example.invalid/ok" } }, opts);
  await updateDeployPipeline("core-portal-prod", { name: "Updated" }, opts);
  await deleteDeployPipeline("core-portal-prod", opts);
  await listDeployReleases("core-portal-prod", { limit: 10, fetchImpl: rec({ ok: true, mode: "shadow", releases: [] }) });
  await getDeployRelease("core-portal-prod", "rel-01", { fetchImpl: rec({ ok: true, mode: "shadow", release: {} }) });
  await listDeployCanaryChecks("core-portal-prod", { limit: 10, fetchImpl: rec({ ok: true, mode: "shadow", canary_checks: [] }) });
  await listDeployRollbacks("core-portal-prod", { limit: 10, fetchImpl: rec({ ok: true, mode: "shadow", rollbacks: [] }) });
  await executeDeployRollout("core-portal-prod", { artifact_ref: "app:1.0", artifact_sha256: GOOD_SHA }, opts);
  await executeManualDeployRollback("core-portal-prod", { reason: "test" }, opts);
  const bundle = { schema_version: "synapse-topology/v1", project_id: "edge-lab", services: [], active_cartridges: [], routes: [] };
  await signDeployTopology({ project_id: "edge-lab", bundle }, opts);
  await verifyDeployTopologyDrift({ project_id: "edge-lab", desired_bundle: bundle }, opts);
  assert.equal(calls.length, 14);
  for (const call of calls) {
    if (call.init?.body) {
      const body = JSON.parse(String(call.init.body)) as Record<string, unknown>;
      assert.equal("actor" in body, false, `actor leaked in ${call.url}`);
      assert.equal("pipeline_id" in body, false, `pipeline_id leaked in ${call.url}`);
      assert.equal("signing_key_b64" in body, false, `signing_key_b64 leaked in ${call.url}`);
    }
  }

  const snap = await fetchShadowModuleSnapshot({
    fetchImpl: async (url: string) => {
      if (url.includes("/deploy/status")) {
        return new Response(JSON.stringify({ ok: true, mode: "shadow", node_id: "local-node", module_available: true, targets_available: true, pipeline_count: 1 }), { status: 200 });
      }
      if (url.includes("/deploy/pipelines")) {
        return new Response(JSON.stringify({ ok: true, mode: "shadow", module_available: true, pipelines: [p] }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "deploy module unavailable" }), { status: 503 });
    },
  });
  assert.equal(snap.deployModuleAvailable, true);
  assert.equal(snap.deployTargetsAvailable, true);
  assert.equal(snap.deployPipelines?.length, 1);
  assert.equal(formatDeployArtifactRef(undefined), "—");
  assert.equal(formatDeployArtifactRef("ghcr.io/example/app:v1"), "ghcr.io/example/app:v1");
  assert.equal(formatDeployArtifactRef(`ghcr.io/example/app@sha256:${"3".repeat(64)}`), "ghcr.io/example/app@sha256:33333333…");
});
