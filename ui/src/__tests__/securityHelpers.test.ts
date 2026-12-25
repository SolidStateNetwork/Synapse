import assert from "node:assert/strict";
import test from "node:test";
import { ApiV2Error } from "../api.ts";
import { securityDe } from "../i18n/securityDe.ts";
import { securityEn } from "../i18n/securityEn.ts";
import { extractPlaceholders, localizeApiError, translate } from "../i18n/runtime.ts";
import {
  createSecurityLAPITarget, deleteSecurityBlocklistEntry, deleteSecurityFIMBaseline,
  deleteSecurityFinding, deleteSecurityLAPITarget, deleteSecurityScore,
  evaluateSecurityFIMBaseline, evaluateSecurityIntrusion, evaluateSecurityScore,
  getSecurityBlocklistEntry, getSecurityFIMBaseline, getSecurityLAPITarget,
  getSecurityStatus, listSecurityBlocklist, listSecurityFIMBaselines,
  listSecurityFindings, listSecurityLAPITargets, listSecurityScores,
  probeSecurityLAPITarget, publishSecurityAnomaly, resolveSecurityFinding,
  updateSecurityLAPITarget, upsertSecurityBlocklistEntry, upsertSecurityFIMBaseline,
} from "../securityApi.ts";
import {
  EMPTY_SECURITY_LAPI_FORM,
  PROTECTED_SECURITY_PORTS,
  SECURITY_BLOCKLIST_PROTOCOLS,
  SECURITY_FINDING_CATEGORIES,
  SECURITY_FINDING_STATUSES,
  SECURITY_LAPI_AUTH_SCHEMES,
  SECURITY_LAPI_ENDPOINT_MODES,
  SECURITY_SEVERITIES,
  SECURITY_SLUG_PATTERN,
  badgeClassForBlocklistStatus,
  badgeClassForFIMStatus,
  badgeClassForFindingSeverity,
  badgeClassForFindingStatus,
  badgeClassForLAPI,
  badgeClassForScoreGrade,
  blocklistToForm,
  buildCreateLAPIPayload,
  buildEvaluateFIMPayload,
  buildEvaluateIntrusionPayload,
  buildEvaluateScorePayload,
  buildPublishAnomalyPayload,
  buildUpdateLAPIPayload,
  buildUpsertBlocklistPayload,
  buildUpsertFIMPayload,
  formatLAPISummary,
  formatScorePenalties,
  hasSecurityControlChars,
  isValidCIDROrIP,
  isValidOctalMode,
  isValidPOSIXAbsPath,
  isValidSHA256Hex,
  isValidSecurityLAPIBaseURL,
  isValidSecuritySlug,
  lapiTargetToForm,
  parseFIMEntriesText,
  parseIntrusionEventsText,
  parseProtectedCIDRsText,
  securityBlocklistQuery,
  securityFIMQuery,
  securityFindingsQuery,
  securityLAPIQuery,
  securityScoresQuery,
  securityStatusQuery,
  truncateSecurityDigest,
} from "../securityHelpers.ts";

const DIGEST_A = "a".repeat(64);
const DIGEST_B = "B".repeat(64);

test("security constants and slug validator enforce lowercase slugs, /v pattern, and control char checks", () => {
  assert.deepEqual(SECURITY_LAPI_ENDPOINT_MODES, ["both", "decisions", "alerts"]);
  assert.deepEqual(SECURITY_LAPI_AUTH_SCHEMES, ["none", "api_key", "bearer"]);
  assert.deepEqual(SECURITY_BLOCKLIST_PROTOCOLS, ["any", "tcp", "udp"]);
  assert.deepEqual(SECURITY_FINDING_CATEGORIES, ["intrusion", "fim", "lapi", "blocklist"]);
  assert.deepEqual(SECURITY_FINDING_STATUSES, ["open", "resolved"]);
  assert.deepEqual(SECURITY_SEVERITIES, ["low", "medium", "high", "critical"]);
  assert.deepEqual([...PROTECTED_SECURITY_PORTS].sort((a, b) => a - b), [22, 8443, 51820]);

  const re = new RegExp(`^(?:${SECURITY_SLUG_PATTERN})$`, "v");
  for (const ok of ["crowdsec-main", "sec01", "a.b_c-1", `a${"0".repeat(63)}`]) {
    assert.equal(isValidSecuritySlug(ok), true, ok);
    assert.equal(re.test(ok), true, ok);
  }
  for (const bad of ["", "Upper", "-bad", "a..b", "a/b", "a\nb", " bad", "bad ", `a${"0".repeat(64)}`]) {
    assert.equal(isValidSecuritySlug(bad), false, JSON.stringify(bad));
  }
  assert.equal(hasSecurityControlChars("ok"), false);
  assert.equal(hasSecurityControlChars("bad\x00"), true);
  assert.equal(hasSecurityControlChars("bad\n"), true);
  assert.equal(hasSecurityControlChars("bad\x85"), true);
});

test("security LAPI base URL allows https and strict loopback http while blocking userinfo/query/fragment/path", () => {
  assert.equal(isValidSecurityLAPIBaseURL("https://lapi.example.invalid"), true);
  assert.equal(isValidSecurityLAPIBaseURL("https://lapi.example.invalid:8443/"), true);
  assert.equal(isValidSecurityLAPIBaseURL("http://127.0.0.1:8080"), true);
  assert.equal(isValidSecurityLAPIBaseURL("http://[::1]:8080/"), true);
  assert.equal(isValidSecurityLAPIBaseURL("http://localhost:8080"), true);
  for (const bad of [
    "",
    "http://lapi.example.invalid",
    "ftp://lapi.example.invalid",
    "https://user:pass@lapi.example.invalid",
    "https://lapi.example.invalid?x=1",
    "https://lapi.example.invalid#frag",
    "https://lapi.example.invalid/v1",
    "http://127.0.0.2:8080",
    "https://[::1%25eth0]:8443",
    "https://lapi.example.invalid\n",
  ]) {
    assert.equal(isValidSecurityLAPIBaseURL(bad), false, JSON.stringify(bad));
  }
});

test("POSIX path, SHA-256 hex, octal mode, and CIDR/IP validators enforce backend constraints", () => {
  for (const ok of ["/etc/ssh/sshd_config", "/usr/local/bin/app"]) {
    assert.equal(isValidPOSIXAbsPath(ok), true, ok);
  }
  for (const bad of ["", "/", "etc/passwd", "/etc/", "/etc//passwd", "/etc/../passwd", "/etc/./passwd", "/etc\\bad", "/etc/a\nb", `/${"a".repeat(512)}`]) {
    assert.equal(isValidPOSIXAbsPath(bad), false, JSON.stringify(bad));
  }

  assert.equal(isValidSHA256Hex(DIGEST_A), true);
  assert.equal(isValidSHA256Hex(DIGEST_B), true);
  assert.equal(isValidSHA256Hex("abc"), false);
  assert.equal(isValidSHA256Hex("g".repeat(64)), false);

  for (const ok of ["0644", "644", "0755", "750"]) assert.equal(isValidOctalMode(ok), true, ok);
  for (const bad of ["", "0899", "64", "00644", "rwx"]) assert.equal(isValidOctalMode(bad), false, bad);

  for (const ok of ["192.0.2.10", "198.51.100.0/24", "203.0.113.5/32", "2001:db8::1", "2001:db8::/32"]) {
    assert.equal(isValidCIDROrIP(ok), true, ok);
  }
  for (const bad of ["", "999.0.0.1", "192.0.2.0/33", "2001:db8::/129", "not-an-ip", "192.0.2.1\n"]) {
    assert.equal(isValidCIDROrIP(bad), false, bad);
  }
});

test("FIM, protected CIDRs, and intrusion JSON parsers accept valid input and reject malformed rows", () => {
  const fromLines = parseFIMEntriesText(`/etc/hosts,${DIGEST_A},644\n\n/etc/ssh/sshd_config,${DIGEST_B}`);
  assert.equal(fromLines.ok, true);
  if (fromLines.ok) {
    assert.deepEqual(fromLines.payload, [
      { path: "/etc/hosts", sha256: DIGEST_A, mode: "0644" },
      { path: "/etc/ssh/sshd_config", sha256: DIGEST_B.toLowerCase() },
    ]);
  }

  const fromJson = parseFIMEntriesText(JSON.stringify([{ path: "/etc/a", sha256: DIGEST_B, mode: "755" }]));
  assert.equal(fromJson.ok, true);
  if (fromJson.ok) assert.deepEqual(fromJson.payload, [{ path: "/etc/a", sha256: DIGEST_B.toLowerCase(), mode: "0755" }]);

  assert.equal(parseFIMEntriesText(`/etc/a,${DIGEST_A}\n/etc/a,${DIGEST_A}`).ok, false);
  assert.equal(parseFIMEntriesText("relative/path,bad").ok, false);
  assert.equal(parseFIMEntriesText("[{bad json").ok, false);
  assert.equal(parseFIMEntriesText(JSON.stringify([{ path: "/etc/a", sha256: "short" }])).ok, false);
  assert.equal(parseFIMEntriesText("").ok, true);

  const cidrs = parseProtectedCIDRsText("192.0.2.0/24, 198.51.100.1\n2001:db8::/32");
  assert.equal(cidrs.ok, true);
  if (cidrs.ok) assert.deepEqual(cidrs.payload, ["192.0.2.0/24", "198.51.100.1", "2001:db8::/32"]);
  assert.equal(parseProtectedCIDRsText("bad-cidr").ok, false);

  const evOk = parseIntrusionEventsText(JSON.stringify([{ kind: "ssh_failed", severity: "high", username: "root", message: "auth fail" }]));
  assert.equal(evOk.ok, true);
  if (evOk.ok) assert.equal(evOk.payload.length, 1);
  assert.equal(parseIntrusionEventsText("[]").ok, false);
  assert.equal(parseIntrusionEventsText("{}").ok, false);
  assert.equal(parseIntrusionEventsText("not-json").ok, false);
  assert.equal(parseIntrusionEventsText(JSON.stringify([{ kind: "bad\nline" }])).ok, false);
});

test("security payload builders omit actor/tenant_id/source and form mappers strip secrets/approvals", () => {
  const createLapi = buildCreateLAPIPayload({
    ...EMPTY_SECURITY_LAPI_FORM,
    id: "crowdsec-local",
    name: "Local LAPI",
    nodeId: "local-node",
    endpointMode: "both",
    authScheme: "api_key",
    baseUrl: "http://127.0.0.1:8080",
    authToken: "tok-fixture-123",
  });
  assert.equal(createLapi.ok, true);
  if (createLapi.ok) {
    assert.equal("actor" in createLapi.payload, false);
    assert.equal("tenant_id" in createLapi.payload, false);
    assert.equal("source" in createLapi.payload, false);
    assert.equal(createLapi.payload.auth_token, "tok-fixture-123");
  }
  assert.equal(buildCreateLAPIPayload({ ...EMPTY_SECURITY_LAPI_FORM, id: "c1", name: "C", authScheme: "bearer", baseUrl: "https://lapi.example.invalid", authToken: "" }).ok, false);
  assert.equal(buildCreateLAPIPayload({ ...EMPTY_SECURITY_LAPI_FORM, id: "c1", name: "C", authScheme: "none", baseUrl: "https://lapi.example.invalid", authToken: "unexpected" }).ok, false);

  const editForm = lapiTargetToForm({
    id: "crowdsec-local", tenant_id: "default", name: "Local LAPI", node_id: "local-node",
    endpoint_mode: "both", auth_scheme: "api_key", enabled: true, endpoint_configured: true,
    credentials_configured: true, last_reachable: true, last_error_class: "",
    last_checked_at: "2026-12-25T10:00:00Z", created_at: "2026-12-25T09:00:00Z", updated_at: "2026-12-25T10:00:00Z",
  });
  assert.equal(editForm.baseUrl, "");
  assert.equal(editForm.authToken, "");

  const updLapi = buildUpdateLAPIPayload({ ...editForm, name: "Updated LAPI" });
  assert.equal(updLapi.ok, true);
  if (updLapi.ok) {
    assert.equal("id" in updLapi.payload, false);
    assert.equal("base_url" in updLapi.payload, false);
    assert.equal("auth_token" in updLapi.payload, false);
    assert.equal("actor" in updLapi.payload, false);
  }
  assert.equal(buildUpdateLAPIPayload({ ...editForm, authScheme: "bearer", clearCredentials: true }).ok, false);
  const cleared = buildUpdateLAPIPayload({ ...editForm, authScheme: "none", clearCredentials: true });
  assert.equal(cleared.ok, true);
  if (cleared.ok) assert.equal(cleared.payload.clear_credentials, true);

  const blForm = blocklistToForm({
    id: "bl-1", tenant_id: "default", project_id: "sec-lab", node_id: "local-node",
    cidr_or_ip: "203.0.113.10", protocol: "tcp", port: 443, reason: "abuse",
    autonomy_tier: "TIER_3_SUPERVISED", approval_id: "apr-secret-999",
    checkpoint_id: "chk-1", plan_sha256: DIGEST_A, current_status: "applied",
    status_reason: "", created_at: "2026-12-25T09:00:00Z", updated_at: "2026-12-25T10:00:00Z",
  });
  assert.equal(blForm.approvalId, "");

  const fimOk = buildUpsertFIMPayload({ id: "fim-1", projectId: "sec-lab", nodeId: "local-node", name: "Core files", filesText: `/etc/hosts,${DIGEST_A},644` });
  assert.equal(fimOk.ok, true);
  if (fimOk.ok) assert.equal("actor" in fimOk.payload, false);
  assert.equal(buildUpsertFIMPayload({ id: "BAD", projectId: "sec-lab", nodeId: "", name: "x", filesText: "" }).ok, false);
  assert.equal(buildEvaluateFIMPayload(`/etc/hosts,${DIGEST_A}`).ok, true);
  assert.equal(buildEvaluateFIMPayload("bad").ok, false);

  assert.equal(
    buildUpsertBlocklistPayload({
      entryId: "bl-1", projectId: "sec-lab", nodeId: "local-node", cidrOrIp: "203.0.113.10",
      protocol: "tcp", port: 443, sshPort: 70000, reason: "burst", protectedCidrsText: "", approvalId: "apr-1",
    }).ok,
    false
  );
  const blOk = buildUpsertBlocklistPayload({
    entryId: "bl-1", projectId: "sec-lab", nodeId: "local-node", cidrOrIp: "203.0.113.10",
    protocol: "tcp", port: 443, sshPort: 22, reason: "burst", protectedCidrsText: "192.0.2.0/24", approvalId: "apr-1",
  });
  assert.equal(blOk.ok, true);
  if (blOk.ok) {
    assert.deepEqual(blOk.payload.protected_cidrs, ["192.0.2.0/24"]);
    assert.equal("actor" in blOk.payload, false);
  }
  assert.equal(buildUpsertBlocklistPayload({ entryId: "bl-1", projectId: "sec-lab", nodeId: "local-node", cidrOrIp: "203.0.113.10", protocol: "tcp", port: 443, sshPort: 22, reason: "", protectedCidrsText: "", approvalId: "" }).ok, false);
  assert.equal(buildUpsertBlocklistPayload({ entryId: "bl-1", projectId: "sec-lab", nodeId: "local-node", cidrOrIp: "bad", protocol: "tcp", port: 443, sshPort: 22, reason: "", protectedCidrsText: "", approvalId: "apr-1" }).ok, false);
  assert.equal(buildUpsertBlocklistPayload({ entryId: "bl-1", projectId: "sec-lab", nodeId: "local-node", cidrOrIp: "203.0.113.10", protocol: "tcp", port: 22, sshPort: 22, reason: "", protectedCidrsText: "", approvalId: "apr-1" }).ok, false);

  const intOk = buildEvaluateIntrusionPayload({
    projectId: "sec-lab", nodeId: "local-node", windowSeconds: 300, burstThreshold: 5, criticalThreshold: 10,
    eventsText: JSON.stringify([{ kind: "ssh_failed", severity: "medium", username: "admin" }]),
  });
  assert.equal(intOk.ok, true);
  assert.equal(buildEvaluateIntrusionPayload({ projectId: "BAD", nodeId: "", windowSeconds: 0, burstThreshold: 0, criticalThreshold: 0, eventsText: "[]" }).ok, false);

  const anomOk = buildPublishAnomalyPayload({ topic: "", projectId: "sec-lab", nodeId: "local-node", code: "cpu_spike", severity: "high", message: "load high" });
  assert.equal(anomOk.ok, true);
  assert.equal(buildPublishAnomalyPayload({ topic: "", projectId: "sec-lab", nodeId: "local-node", code: "", severity: "high", message: "" }).ok, false);

  const scoreOk = buildEvaluateScorePayload({ projectId: "sec-lab", nodeId: "local-node", antiLockoutActive: true });
  assert.equal(scoreOk.ok, true);
  assert.equal(buildEvaluateScorePayload({ projectId: "BAD", nodeId: "local-node", antiLockoutActive: true }).ok, false);
});

test("security query builders, formatters, and badge helpers produce expected outputs", () => {
  assert.equal(securityStatusQuery("local-node"), "?node_id=local-node");
  assert.equal(securityLAPIQuery({ nodeId: "n1", limit: 999 }), "?node_id=n1&limit=500");
  assert.equal(securityFIMQuery({ projectId: "p1", nodeId: "n1", limit: 0 }), "?project_id=p1&node_id=n1&limit=1");
  assert.equal(securityBlocklistQuery({ projectId: "p1", nodeId: "n1", status: "applied", limit: 25 }), "?project_id=p1&node_id=n1&status=applied&limit=25");
  assert.equal(securityFindingsQuery({ projectId: "p1", nodeId: "n1", category: "fim", status: "open", limit: 10 }), "?project_id=p1&node_id=n1&category=fim&status=open&limit=10");
  assert.equal(securityScoresQuery({ projectId: "p1", nodeId: "n1", limit: 5 }), "?project_id=p1&node_id=n1&limit=5");

  assert.equal(formatLAPISummary({ active_decisions: 3, ban_decisions: 2, captcha_decisions: 1, alert_count: 5, remediation_alerts: 2 }), "decisions: 3 (ban 2, captcha 1), alerts: 5");
  assert.equal(formatLAPISummary(undefined), "—");
  assert.equal(formatScorePenalties(JSON.stringify({ fim: 10, intrusion: 5, lapi: 0, anti_lockout: 0, blocklist: 0 })), "FIM -10, intrusion -5");
  assert.equal(formatScorePenalties("{}"), "0");
  assert.equal(formatScorePenalties("bad-json"), "—");

  assert.equal(badgeClassForLAPI(true, true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForLAPI(true, false), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForLAPI(false, true), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForFIMStatus("clean"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForFIMStatus("drift_detected"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForFIMStatus("unknown"), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForBlocklistStatus("applied"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForBlocklistStatus("failed"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForFindingSeverity("critical"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForFindingSeverity("high"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForFindingSeverity("medium"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForFindingSeverity("low"), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForFindingStatus("resolved"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForFindingStatus("open"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForScoreGrade("A"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForScoreGrade("C"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForScoreGrade("F"), "syn-badge syn-badge-danger");
  assert.equal(truncateSecurityDigest(DIGEST_A), `${"a".repeat(12)}…`);
  assert.equal(truncateSecurityDigest(""), "—");
});

test("security i18n parity and informal German salutation check", () => {
  const enKeys = Object.keys(securityEn).sort();
  const deKeys = Object.keys(securityDe).sort();
  assert.deepEqual(deKeys, enKeys);
  assert.equal(securityEn["tabs.secops"], "SecOps");
  assert.equal(securityDe["tabs.secops"], "SecOps");

  const formalRe = /\b(?:Sie|Ihr|Ihre|Ihrem|Ihren|Ihrer|Ihres|Ihnen)\b/;
  for (const key of enKeys) {
    const k = key as keyof typeof securityEn;
    assert.deepEqual(extractPlaceholders(securityDe[k]), extractPlaceholders(securityEn[k]), key);
    assert.equal(formalRe.test(securityDe[k]), false, `formal salutation in securityDe['${key}']`);
  }
});

test("localizeApiError maps all writeSecurityError strings accurately and never confuses 422 with 401", () => {
  const cases: Array<[number, string, string]> = [
    [400, "invalid security request input", "secops.err_invalid_input"],
    [404, "security resource not found", "secops.err_not_found"],
    [409, "approval required for TIER_3_SUPERVISED security operation", "secops.err_approval_required"],
    [409, "security resource conflict", "secops.err_conflict"],
    [409, "security resource limit reached", "secops.err_capacity"],
    [422, "security anti-lockout guard blocked target", "secops.err_anti_lockout"],
    [422, "security validation failed", "secops.err_validation_failed"],
    [413, "request body too large", "secops.err_body_too_large"],
    [500, "internal server error", "secops.err_internal"],
    [502, "security applier operation failed", "secops.err_applier_failed"],
    [503, "security applier unavailable", "secops.err_applier_unavailable"],
    [503, "security vault credentials unavailable", "secops.err_vault_unavailable"],
    [503, "security module unavailable", "error.module_not_running"],
    [503, "pre-flight checkpoint unavailable", "stacks.err_checkpoint_unavailable"],
  ];
  for (const [status, serverError, expectedKey] of cases) {
    const err = new ApiV2Error(serverError, { status, serverError });
    for (const locale of ["en", "de"] as const) {
      const msg = localizeApiError(err, (k, p) => translate(locale, k, p));
      assert.equal(msg, translate(locale, expectedKey), `${locale} ${status} ${serverError}`);
      if (status === 422) {
        assert.notEqual(msg, translate(locale, "error.http_401"));
      }
    }
  }
});

test("securityApi covers all 24 endpoints, strips id/kind on PATCH, and sends approval_id only when non-empty", async () => {
  const calls: Array<{ url: string; method: string; body: string | undefined }> = [];
  const fetchImpl: typeof fetch = async (input, init) => {
    calls.push({ url: String(input), method: init?.method ?? "GET", body: typeof init?.body === "string" ? init.body : undefined });
    return new Response(JSON.stringify({ ok: true, mode: "shadow" }), { status: 200, headers: { "Content-Type": "application/json" } });
  };
  const o = { csrfToken: "csrf", fetchImpl };
  await getSecurityStatus({ ...o, nodeId: "n1" });
  await listSecurityLAPITargets({ ...o, nodeId: "n1", limit: 10 });
  await getSecurityLAPITarget("lapi/1", o);
  assert.ok(calls[calls.length - 1].url.includes("/security/lapi/lapi%2F1"));
  await createSecurityLAPITarget({ id: "l1", name: "L1", enabled: true }, o);
  await updateSecurityLAPITarget("l1", { name: "L2", id: "evil", kind: "evil" } as Parameters<typeof updateSecurityLAPITarget>[1], o);
  const patchBody = JSON.parse(calls[calls.length - 1].body ?? "{}");
  assert.equal("id" in patchBody, false);
  assert.equal("kind" in patchBody, false);
  await probeSecurityLAPITarget("l1", o);
  await deleteSecurityLAPITarget("l1", o);
  await listSecurityFIMBaselines(o);
  await getSecurityFIMBaseline("f1", o);
  await upsertSecurityFIMBaseline({ id: "f1", project_id: "p1", name: "F1", files: [] }, o);
  await evaluateSecurityFIMBaseline("f1", [], o);
  await deleteSecurityFIMBaseline("f1", o);
  await listSecurityBlocklist(o);
  await getSecurityBlocklistEntry("b1", o);
  await upsertSecurityBlocklistEntry({ entry_id: "b1", project_id: "p1", cidr_or_ip: "203.0.113.10" }, o);
  await deleteSecurityBlocklistEntry("b1", "", o);
  assert.equal(calls[calls.length - 1].body, undefined);
  await deleteSecurityBlocklistEntry("b1", " apr-7 ", o);
  assert.deepEqual(JSON.parse(calls[calls.length - 1].body ?? "{}"), { approval_id: "apr-7" });
  await listSecurityFindings(o);
  await resolveSecurityFinding("fin-1", o);
  await deleteSecurityFinding("fin-1", o);
  await evaluateSecurityIntrusion({ events: [] }, o);
  await publishSecurityAnomaly({ code: "anom" }, o);
  await listSecurityScores(o);
  await evaluateSecurityScore({ project_id: "p1" }, o);
  await deleteSecurityScore("s1", o);
  assert.equal(calls.length, 25); // 24 methods (deleteSecurityBlocklistEntry called twice)
});
