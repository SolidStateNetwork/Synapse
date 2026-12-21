import test from "node:test";
import assert from "node:assert/strict";
import {
  activatePanicTOTP,
  enrollPanicTOTP,
  exportPanicBundle,
  getPanicStatus,
  listPanicActions,
  listPanicDrills,
  listPanicVerifications,
  runPanicDrill,
  transitionPanicLevel,
} from "../panicApi.ts";
import {
  DEFCON_LEVELS,
  EMPTY_PANIC_TRANSITION_FORM,
  PANIC_NODE_SLUG_PATTERN,
  PANIC_TOTP_CODE_PATTERN,
  badgeClassForChainIntegrity,
  badgeClassForDefconLevel,
  badgeClassForPanicDrill,
  badgeClassForTOTPVerified,
  buildPanicBundleExportPayload,
  buildPanicDrillPayload,
  buildPanicTOTPActivatePayload,
  buildPanicTOTPEnrollPayload,
  buildPanicTransitionPayload,
  defconLevelLabelKey,
  formatPortList,
  isValidPanicNodeId,
  isValidTOTPCode,
  normalizePanicNodeId,
  normalizeTOTPCode,
  panicActionLabelKey,
  panicListQuery,
  panicPurposeLabelKey,
  panicStatusQuery,
  parsePortList,
  parseSinglePort,
  truncateHash,
  validateBundleTTLHours,
  validatePanicReason,
} from "../panicHelpers.ts";

test("panic node slug and 6-digit TOTP validators and HTML /v patterns match Go rules", () => {
  const nodeRx = new RegExp(`^(?:${PANIC_NODE_SLUG_PATTERN})$`, "v");
  const codeRx = new RegExp(`^(?:${PANIC_TOTP_CODE_PATTERN})$`, "v");

  assert.equal(normalizePanicNodeId(""), "global");
  assert.equal(normalizePanicNodeId("  edge-node-01  "), "edge-node-01");
  assert.equal(normalizePanicNodeId("edge\nnode"), null);
  assert.equal(normalizePanicNodeId("bad..slug"), null);
  assert.equal(normalizePanicNodeId("a"), null);
  assert.equal(normalizePanicNodeId("-lead"), null);
  assert.equal(normalizePanicNodeId("UpperCase"), null);
  assert.equal(isValidPanicNodeId("global"), true);
  assert.equal(isValidPanicNodeId(`a${"0".repeat(63)}`), true);
  assert.equal(isValidPanicNodeId(`a${"0".repeat(64)}`), false);
  assert.equal(nodeRx.test("edge-node-01"), true);
  assert.equal(nodeRx.test("BAD_ID"), false);

  assert.equal(normalizeTOTPCode("123456"), "123456");
  assert.equal(normalizeTOTPCode(" 123 456 "), "123456");
  assert.equal(normalizeTOTPCode("12345"), null);
  assert.equal(normalizeTOTPCode("12345a"), null);
  assert.equal(normalizeTOTPCode("123\n456"), null);
  assert.equal(isValidTOTPCode("000999"), true);
  assert.equal(isValidTOTPCode("1234567"), false);
  assert.equal(codeRx.test("654321"), true);
  assert.equal(codeRx.test("65432a"), false);
});

test("reason, port, port list, and bundle TTL validators enforce strict bounds", () => {
  assert.equal(validatePanicReason("  Scheduled drill  "), "Scheduled drill");
  assert.equal(validatePanicReason(""), null);
  assert.equal(validatePanicReason("bad\x00reason"), null);
  assert.equal(validatePanicReason("a".repeat(280)), "a".repeat(280));
  assert.equal(validatePanicReason("a".repeat(281)), null);

  assert.equal(parseSinglePort("", 22), 22);
  assert.equal(parseSinglePort("2222", 22), 2222);
  assert.equal(parseSinglePort("0", 22), null);
  assert.equal(parseSinglePort("65536", 22), null);
  assert.equal(parseSinglePort("abc", 22), null);

  assert.deepEqual(parsePortList(""), []);
  assert.deepEqual(parsePortList("443, 80, 443 8080"), [80, 443, 8080]);
  assert.equal(parsePortList("80, 99999"), null);
  assert.equal(parsePortList("80, http"), null);
  assert.equal(parsePortList("80\n443"), null);

  assert.equal(validateBundleTTLHours(""), 168);
  assert.equal(validateBundleTTLHours("24"), 24);
  assert.equal(validateBundleTTLHours("2160"), 2160);
  assert.equal(validateBundleTTLHours("0"), null);
  assert.equal(validateBundleTTLHours("2161"), null);
  assert.equal(validateBundleTTLHours("12h"), null);
});

test("payload builders omit actor/source and enforce rotation code and protected port guards", () => {
  const firstEnroll = buildPanicTOTPEnrollPayload({ nodeId: "", currentCode: "", totpConfigured: false });
  assert.equal(firstEnroll.ok, true);
  if (firstEnroll.ok) {
    assert.deepEqual(firstEnroll.payload, { node_id: "global" });
    assert.equal("current_code" in firstEnroll.payload, false);
    assert.equal("actor" in firstEnroll.payload, false);
    assert.equal("source" in firstEnroll.payload, false);
  }

  const badNodeEnroll = buildPanicTOTPEnrollPayload({ nodeId: "BAD", currentCode: "", totpConfigured: false });
  assert.deepEqual(badNodeEnroll, { ok: false, errorKey: "panic.val_node_id" });

  const missingRotateCode = buildPanicTOTPEnrollPayload({ nodeId: "global", currentCode: "", totpConfigured: true });
  assert.deepEqual(missingRotateCode, { ok: false, errorKey: "panic.val_current_totp_required" });

  const badRotateCode = buildPanicTOTPEnrollPayload({ nodeId: "global", currentCode: "123", totpConfigured: false });
  assert.deepEqual(badRotateCode, { ok: false, errorKey: "panic.val_totp_code" });

  const rotateOk = buildPanicTOTPEnrollPayload({ nodeId: "edge-01", currentCode: "123 456", totpConfigured: true });
  assert.equal(rotateOk.ok, true);
  if (rotateOk.ok) {
    assert.deepEqual(rotateOk.payload, { node_id: "edge-01", current_code: "123456" });
  }

  assert.deepEqual(buildPanicTOTPActivatePayload({ nodeId: "BAD", code: "123456" }), { ok: false, errorKey: "panic.val_node_id" });
  assert.deepEqual(buildPanicTOTPActivatePayload({ nodeId: "global", code: "bad" }), { ok: false, errorKey: "panic.val_totp_code" });
  const actOk = buildPanicTOTPActivatePayload({ nodeId: "edge-01", code: "654321" });
  assert.equal(actOk.ok, true);
  if (actOk.ok) {
    assert.deepEqual(actOk.payload, { node_id: "edge-01", code: "654321" });
  }

  assert.deepEqual(buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, nodeId: "BAD" }), { ok: false, errorKey: "panic.val_node_id" });
  assert.deepEqual(buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, projectId: "BAD" }), { ok: false, errorKey: "panic.val_project_id" });
  assert.deepEqual(
    buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, targetLevel: "DEFCON_9" as "DEFCON_5", reason: "ok", totpCode: "123456" }),
    { ok: false, errorKey: "panic.val_target_level" }
  );
  assert.deepEqual(buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "", totpCode: "123456" }), { ok: false, errorKey: "panic.val_reason" });
  assert.deepEqual(buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "drill", totpCode: "12" }), { ok: false, errorKey: "panic.val_totp_code" });
  assert.deepEqual(
    buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "drill", totpCode: "123456", sshPort: "0" }),
    { ok: false, errorKey: "panic.val_port" }
  );
  assert.deepEqual(
    buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "drill", totpCode: "123456", wireguardPort: "70000" }),
    { ok: false, errorKey: "panic.val_port" }
  );
  assert.deepEqual(
    buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "drill", totpCode: "123456", coreTunnelPort: "abc" }),
    { ok: false, errorKey: "panic.val_port" }
  );
  assert.deepEqual(
    buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "drill", totpCode: "123456", candidateAppPorts: "abc" }),
    { ok: false, errorKey: "panic.val_port_list" }
  );
  assert.deepEqual(
    buildPanicTransitionPayload({ ...EMPTY_PANIC_TRANSITION_FORM, reason: "drill", totpCode: "123456", extraShieldPorts: "abc" }),
    { ok: false, errorKey: "panic.val_port_list" }
  );

  // Client-side protected break-glass port guard rejects shielding SSH, WireGuard, or Core tunnel ports.
  for (const blocked of ["22", "51820", "8443"]) {
    assert.deepEqual(
      buildPanicTransitionPayload({
        ...EMPTY_PANIC_TRANSITION_FORM,
        reason: "lockdown",
        totpCode: "123456",
        extraShieldPorts: `9000, ${blocked}`,
      }),
      { ok: false, errorKey: "panic.err_protected_port" }
    );
  }

  const txOk = buildPanicTransitionPayload({
    nodeId: "edge-node-01",
    projectId: "edge-lab",
    targetLevel: "DEFCON_2",
    reason: "Scheduled drill",
    totpCode: "123 456",
    sshPort: "2222",
    wireguardPort: "51820",
    coreTunnelPort: "8443",
    candidateAppPorts: "443, 2222, 80",
    extraShieldPorts: "9001, 9000, 9001",
  });
  assert.equal(txOk.ok, true);
  if (txOk.ok) {
    assert.deepEqual(txOk.payload, {
      node_id: "edge-node-01",
      project_id: "edge-lab",
      target_level: "DEFCON_2",
      reason: "Scheduled drill",
      totp_code: "123456",
      ssh_port: 2222,
      wireguard_port: 51820,
      core_tunnel_port: 8443,
      candidate_app_ports: [80, 443],
      extra_shield_ports: [9000, 9001],
    });
    assert.equal("actor" in txOk.payload, false);
    assert.equal("source" in txOk.payload, false);
  }

  const txMin = buildPanicTransitionPayload({
    ...EMPTY_PANIC_TRANSITION_FORM,
    targetLevel: "DEFCON_5",
    reason: "Release",
    totpCode: "654321",
  });
  assert.equal(txMin.ok, true);
  if (txMin.ok) {
    assert.equal("project_id" in txMin.payload, false);
    assert.equal("candidate_app_ports" in txMin.payload, false);
    assert.equal("extra_shield_ports" in txMin.payload, false);
  }

  assert.deepEqual(buildPanicBundleExportPayload({ nodeId: "BAD", ttlHours: "24" }), { ok: false, errorKey: "panic.val_node_id" });
  assert.deepEqual(buildPanicBundleExportPayload({ nodeId: "global", ttlHours: "9999" }), { ok: false, errorKey: "panic.val_ttl_hours" });
  assert.deepEqual(buildPanicBundleExportPayload({ nodeId: "", ttlHours: "" }), {
    ok: true,
    payload: { node_id: "global", ttl_hours: 168 },
  });

  assert.deepEqual(buildPanicDrillPayload({ nodeId: "BAD" }), { ok: false, errorKey: "panic.val_node_id" });
  assert.deepEqual(buildPanicDrillPayload({ nodeId: "edge-node-01" }), { ok: true, payload: { node_id: "edge-node-01" } });
});

test("badge mappers, label keys, formatters, and query builders cover all states", () => {
  assert.deepEqual(DEFCON_LEVELS, ["DEFCON_5", "DEFCON_4", "DEFCON_3", "DEFCON_2", "DEFCON_1"]);
  assert.equal(badgeClassForDefconLevel("DEFCON_5"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDefconLevel("DEFCON_4"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDefconLevel("DEFCON_3"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForDefconLevel("DEFCON_2"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForDefconLevel("DEFCON_1"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForDefconLevel("UNKNOWN"), "syn-badge syn-badge-muted");

  assert.equal(badgeClassForChainIntegrity(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForChainIntegrity(false), "syn-badge syn-badge-err");
  assert.equal(badgeClassForPanicDrill(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForPanicDrill(false), "syn-badge syn-badge-err");
  assert.equal(badgeClassForTOTPVerified(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForTOTPVerified(false), "syn-badge syn-badge-err");

  assert.equal(defconLevelLabelKey("DEFCON_5"), "panic.level_defcon_5");
  assert.equal(defconLevelLabelKey("DEFCON_4"), "panic.level_defcon_4");
  assert.equal(defconLevelLabelKey("DEFCON_3"), "panic.level_defcon_3");
  assert.equal(defconLevelLabelKey("DEFCON_2"), "panic.level_defcon_2");
  assert.equal(defconLevelLabelKey("DEFCON_1"), "panic.level_defcon_1");

  assert.equal(panicActionLabelKey("totp_activated"), "panic.action_totp_activated");
  assert.equal(panicActionLabelKey("level_changed"), "panic.action_level_changed");
  assert.equal(panicActionLabelKey("lockdown_triggered"), "panic.action_lockdown_triggered");
  assert.equal(panicActionLabelKey("lockdown_released"), "panic.action_lockdown_released");
  assert.equal(panicActionLabelKey("bundle_sealed"), "panic.action_bundle_sealed");
  assert.equal(panicActionLabelKey("drill_completed"), "panic.action_drill_completed");
  assert.equal(panicActionLabelKey("transition_rejected"), "panic.action_transition_rejected");
  assert.equal(panicActionLabelKey("other"), "panic.action_unknown");

  assert.equal(panicPurposeLabelKey("activate_totp"), "panic.purpose_activate_totp");
  assert.equal(panicPurposeLabelKey("transition"), "panic.purpose_transition");
  assert.equal(panicPurposeLabelKey("rotate_totp"), "panic.purpose_rotate_totp");
  assert.equal(panicPurposeLabelKey("other"), "panic.purpose_unknown");

  assert.equal(truncateHash(undefined), "—");
  assert.equal(truncateHash("   "), "—");
  assert.equal(truncateHash("abcdef123456"), "abcdef123456");
  assert.equal(truncateHash("abcdef1234567890", 8), "abcdef12…");
  assert.equal(truncateHash("abcdef1234567890", 2), "abcdef123456…");

  assert.equal(formatPortList(undefined), "—");
  assert.equal(formatPortList([]), "—");
  assert.equal(formatPortList([22, 8443, 51820]), "22, 8443, 51820");

  assert.equal(panicStatusQuery(), "");
  assert.equal(panicStatusQuery("edge node/1"), "?node_id=edge%20node%2F1");
  assert.equal(panicListQuery(), "");
  assert.equal(panicListQuery({ nodeId: "edge-01", limit: 999 }), "?node_id=edge-01&limit=500");
  assert.equal(panicListQuery({ limit: 0 }), "?limit=1");
  assert.equal(panicListQuery({ limit: Number.NaN }), "?limit=50");
});

test("panicApi wrappers call all 9 /api/v2/panic/* endpoints with expected method, path, and CSRF", async () => {
  const calls: Array<{ url: string; init?: RequestInit }> = [];
  const rec = (payload: Record<string, unknown>, status = 200) => async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
  };

  await getPanicStatus({ nodeId: "edge-01", fetchImpl: rec({ ok: true, mode: "shadow", module_available: true, state: { node_id: "edge-01" }, states: [], action_chain_valid: true, action_count: 0 }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/status?node_id=edge-01");

  await listPanicActions({ nodeId: "edge-01", limit: 25, fetchImpl: rec({ ok: true, mode: "shadow", action_chain_valid: true, actions: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/actions?node_id=edge-01&limit=25");

  await listPanicVerifications({ limit: 10, fetchImpl: rec({ ok: true, mode: "shadow", verifications: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/verifications?limit=10");

  await listPanicDrills({ nodeId: "global", fetchImpl: rec({ ok: true, mode: "shadow", drills: [] }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/drills?node_id=global");

  await enrollPanicTOTP({ node_id: "global" }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", enrollment: { node_id: "global", secret_base32: "ABC", otpauth_uri: "otpauth://totp/x" } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/totp/enroll");
  assert.equal(calls.at(-1)?.init?.method, "POST");
  assert.equal((calls.at(-1)?.init?.headers as Record<string, string>)["X-CSRF-Token"], "tok");

  await activatePanicTOTP({ node_id: "global", code: "123456" }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", state: { node_id: "global" } }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/totp/activate");
  assert.equal(calls.at(-1)?.init?.method, "POST");

  await transitionPanicLevel({ node_id: "global", target_level: "DEFCON_3", reason: "drill", totp_code: "123456" }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", state: { node_id: "global" } }) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/transition");
  const txBody = JSON.parse(String(calls.at(-1)?.init?.body)) as Record<string, unknown>;
  assert.equal("actor" in txBody, false);
  assert.equal("source" in txBody, false);

  await exportPanicBundle({ node_id: "global", ttl_hours: 168 }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", bundle: { key_id: "bgk-global" } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/bundle/export");
  assert.equal(calls.at(-1)?.init?.method, "POST");

  await runPanicDrill({ node_id: "global" }, { csrfToken: "tok", fetchImpl: rec({ ok: true, mode: "shadow", drill: { id: "drl-1" } }, 201) });
  assert.equal(calls.at(-1)?.url, "/api/v2/panic/drills");
  assert.equal(calls.at(-1)?.init?.method, "POST");

  assert.equal(calls.length, 9);
});
