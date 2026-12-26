import assert from "node:assert/strict";
import test from "node:test";
import { ApiV2Error } from "../api.ts";
import {
  compactArchiveRollup,
  createArchivePolicy,
  deleteArchivePolicy,
  deleteArchiveReport,
  deleteArchiveRollup,
  deleteArchiveSnapshot,
  exportArchiveReport,
  exportArchiveSnapshot,
  generateArchiveReport,
  getArchivePolicy,
  getArchiveReport,
  getArchiveStatus,
  listArchivePolicies,
  listArchiveReports,
  listArchiveRollups,
  listArchiveSnapshots,
  pruneArchivePolicies,
  sealArchiveSnapshot,
  updateArchivePolicy,
  verifyArchiveSnapshot,
} from "../archiveApi.ts";
import {
  ARCHIVE_COMPLIANCE_STATUSES,
  ARCHIVE_MAX_NOTES_RUNES,
  ARCHIVE_MAX_RETENTION_DAYS,
  ARCHIVE_MIN_RETENTION_DAYS,
  ARCHIVE_METRIC_KINDS,
  ARCHIVE_PERIOD_PATTERN,
  ARCHIVE_SHA256_PATTERN,
  ARCHIVE_SLUG_PATTERN,
  ARCHIVE_WINDOW_KINDS,
  EMPTY_ARCHIVE_POLICY_FORM,
  archivePoliciesQuery,
  archiveReportsQuery,
  archiveRollupsQuery,
  archiveSnapshotsQuery,
  badgeClassForComplianceStatus,
  badgeClassForPolicyEnabled,
  badgeClassForVerified,
  buildCompactRollupPayload,
  buildCreateArchivePolicyPayload,
  buildGenerateReportPayload,
  buildPruneArchivePayload,
  buildSealSnapshotPayload,
  buildUpdateArchivePolicyPayload,
  buildVerifySnapshotPayload,
  hasArchiveControlChars,
  isValidArchivePeriodLabel,
  isValidArchiveRetentionDays,
  isValidArchiveSHA256,
  isValidArchiveSlug,
  isValidArchiveUTCTimestamp,
  parseArchiveSamplesText,
  parseReportSummaryCounts,
  policyToForm,
  sanitizeArchiveFilename,
  truncateArchiveHash,
} from "../archiveHelpers.ts";
import { archiveDe } from "../i18n/archiveDe.ts";
import { archiveEn } from "../i18n/archiveEn.ts";
import { extractPlaceholders, localizeApiError, translate } from "../i18n/runtime.ts";
import { readFileSync } from "node:fs";

const HASH_A = "a".repeat(64);
const HASH_B = "b".repeat(64);

test("archive constants, /v patterns, slugs, hashes, retention, and period validators", () => {
  assert.deepEqual(ARCHIVE_METRIC_KINDS, ["cpu_pct", "ram_pct", "disk_pct", "availability_pct", "latency_ms"]);
  assert.deepEqual(ARCHIVE_WINDOW_KINDS, ["hourly", "daily", "monthly"]);
  assert.deepEqual(ARCHIVE_COMPLIANCE_STATUSES, ["compliant", "attention_required", "non_compliant"]);
  assert.equal(ARCHIVE_MIN_RETENTION_DAYS, 1);
  assert.equal(ARCHIVE_MAX_RETENTION_DAYS, 3650);
  assert.equal(ARCHIVE_MAX_NOTES_RUNES, 1000);

  const slugRe = new RegExp(`^(?:${ARCHIVE_SLUG_PATTERN})$`, "v");
  for (const ok of ["pol-01", "CPU_Daily.v2", "A", `a${"0".repeat(63)}`]) {
    assert.equal(slugRe.test(ok), true, ok);
    assert.equal(isValidArchiveSlug(ok), true, ok);
  }
  for (const bad of ["", "-bad", "a..b", "a/b", "a b", "bad\n", `a${"0".repeat(64)}`]) {
    assert.equal(isValidArchiveSlug(bad), false, JSON.stringify(bad));
  }

  const shaRe = new RegExp(`^(?:${ARCHIVE_SHA256_PATTERN})$`, "v");
  assert.equal(shaRe.test(HASH_A), true);
  assert.equal(isValidArchiveSHA256(HASH_A), true);
  assert.equal(isValidArchiveSHA256("A".repeat(64)), false);
  assert.equal(isValidArchiveSHA256("abc"), false);

  const periodRe = new RegExp(`^(?:${ARCHIVE_PERIOD_PATTERN})$`, "v");
  assert.equal(periodRe.test("2026-Q4"), true);
  assert.equal(periodRe.test("2026-12 monthly (SLA)"), true);
  assert.equal(isValidArchivePeriodLabel("2026-Q4"), true);
  assert.equal(isValidArchivePeriodLabel("2026-12 SLA"), true);
  for (const bad of [
    "", "   ", "bad\nlabel", "https://example.invalid", "ref foo://bar",
    "203.0.113.10", "run 2001:db8::1", "host [::1]", "a:b:c:d",
    "/etc/passwd", "file /home/" + "alice/x", "mac /Users/" + "bob/y", "Q4-über", "x".repeat(65),
  ]) {
    assert.equal(isValidArchivePeriodLabel(bad), false, JSON.stringify(bad));
  }

  assert.equal(isValidArchiveUTCTimestamp("2026-12-01T00:00:00Z"), true);
  assert.equal(isValidArchiveUTCTimestamp("2026-12-01T00:00:00.123456Z"), true);
  assert.equal(isValidArchiveUTCTimestamp("2026-12-01T00:00:00+02:00"), false);
  assert.equal(isValidArchiveUTCTimestamp("2026-12-01"), false);
  assert.equal(isValidArchiveUTCTimestamp(""), false);

  assert.equal(hasArchiveControlChars("clean"), false);
  assert.equal(hasArchiveControlChars("x\x00y"), true);
  assert.equal(hasArchiveControlChars("x\x85y"), true);

  assert.equal(isValidArchiveRetentionDays(1), true);
  assert.equal(isValidArchiveRetentionDays(90), true);
  assert.equal(isValidArchiveRetentionDays(3650), true);
  for (const bad of [0, -1, 3651, 1.5, NaN, Infinity]) {
    assert.equal(isValidArchiveRetentionDays(bad), false, String(bad));
  }
});

test("parseArchiveSamplesText accepts value and ts,value lines, enforces pct bounds and limits", () => {
  const plain = parseArchiveSamplesText("12.5\n\n42\n99.9", "cpu_pct");
  assert.equal(plain.ok, true);
  if (plain.ok) assert.deepEqual(plain.payload, [{ value: 12.5 }, { value: 42 }, { value: 99.9 }]);

  const stamped = parseArchiveSamplesText("2026-12-01T00:00:00Z, 10\n2026-12-01T00:05:00Z,25.5", "latency_ms");
  assert.equal(stamped.ok, true);
  if (stamped.ok) {
    assert.deepEqual(stamped.payload, [
      { ts: "2026-12-01T00:00:00Z", value: 10 },
      { ts: "2026-12-01T00:05:00Z", value: 25.5 },
    ]);
  }

  assert.equal(parseArchiveSamplesText("250.5", "latency_ms").ok, true);
  assert.equal(parseArchiveSamplesText("101", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("-1", "latency_ms").ok, false);
  assert.equal(parseArchiveSamplesText("", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("not-a-num", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("not-a-date,10", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("a,b,c", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("1\n".repeat(5001), "latency_ms").ok, false);

  const jsonOk = parseArchiveSamplesText(JSON.stringify([10, { value: 20 }, { ts: "2026-12-01T00:00:00Z", value: 30 }]), "cpu_pct");
  assert.equal(jsonOk.ok, true);
  if (jsonOk.ok) assert.equal(jsonOk.payload.length, 3);
  assert.equal(parseArchiveSamplesText("[{bad json", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("[]", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText("{}", "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText('["bad"]', "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText('[101]', "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText('[{"value":10,"extra":1}]', "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText('[{"value":-1}]', "cpu_pct").ok, false);
  assert.equal(parseArchiveSamplesText('[{"ts":"bad","value":10}]', "cpu_pct").ok, false);
});

test("archive payload builders omit spoofable fields and strip immutable fields on update", () => {
  const createOk = buildCreateArchivePolicyPayload({
    ...EMPTY_ARCHIVE_POLICY_FORM,
    id: "pol-cpu-daily",
    tenantId: "default",
    projectId: "core-ops",
    nodeId: "edge-01",
    name: "CPU Daily Retention",
    metricKind: "cpu_pct",
    windowKind: "daily",
    retentionDays: "90",
    enabled: true,
  });
  assert.equal(createOk.ok, true);
  if (createOk.ok) {
    assert.equal("actor" in createOk.payload, false);
    assert.equal("signing_key_b64" in createOk.payload, false);
    assert.equal(createOk.payload.retention_days, 90);
  }
  assert.equal(buildCreateArchivePolicyPayload({ ...EMPTY_ARCHIVE_POLICY_FORM, id: "prune", projectId: "p", name: "n" }).ok, false);
  assert.equal(buildCreateArchivePolicyPayload({ ...EMPTY_ARCHIVE_POLICY_FORM, id: "p1", tenantId: "bad..t", projectId: "p", name: "n" }).ok, false);
  assert.equal(buildCreateArchivePolicyPayload({ ...EMPTY_ARCHIVE_POLICY_FORM, id: "p1", projectId: "p", name: "x".repeat(121) }).ok, false);
  assert.equal(buildCreateArchivePolicyPayload({ ...EMPTY_ARCHIVE_POLICY_FORM, id: "p1", projectId: "p", name: "n", retentionDays: "0" }).ok, false);
  assert.equal(buildCreateArchivePolicyPayload({ ...EMPTY_ARCHIVE_POLICY_FORM, id: "p1", projectId: "p", name: "n", metricKind: "bad" as never }).ok, false);

  const form = policyToForm({
    id: "pol-cpu-daily", tenant_id: "default", project_id: "core-ops", node_id: "edge-01",
    name: "CPU Daily", metric_kind: "cpu_pct", window_kind: "daily", retention_days: 90,
    enabled: true, last_pruned_at: "", created_at: "2026-12-01T00:00:00Z", updated_at: "2026-12-01T00:00:00Z",
  });
  const updOk = buildUpdateArchivePolicyPayload({ ...form, retentionDays: "180" });
  assert.equal(updOk.ok, true);
  if (updOk.ok) {
    assert.equal("id" in updOk.payload, false);
    assert.equal("tenant_id" in updOk.payload, false);
    assert.equal("project_id" in updOk.payload, false);
    assert.equal("actor" in updOk.payload, false);
    assert.equal(updOk.payload.retention_days, 180);
  }
  assert.equal(buildUpdateArchivePolicyPayload({ ...form, nodeId: "bad..n" }).ok, false);
  assert.equal(buildUpdateArchivePolicyPayload({ ...form, name: "a".repeat(121) }).ok, false);
  assert.equal(buildUpdateArchivePolicyPayload({ ...form, metricKind: "bad" as never }).ok, false);
  assert.equal(buildUpdateArchivePolicyPayload({ ...form, retentionDays: "abc" }).ok, false);

  assert.deepEqual(buildPruneArchivePayload(""), { ok: true, payload: {} });
  assert.deepEqual(buildPruneArchivePayload(" pol-1 "), { ok: true, payload: { policy_id: "pol-1" } });
  assert.equal(buildPruneArchivePayload("prune").ok, false);
  assert.equal(buildPruneArchivePayload("bad..id").ok, false);

  const rollOk = buildCompactRollupPayload({
    id: "rol-1", tenantId: "t1", projectId: "core-ops", nodeId: "edge-01", policyId: "pol-1",
    metricKind: "cpu_pct", windowKind: "hourly",
    bucketStart: "2026-12-01T00:00:00Z", bucketEnd: "2026-12-01T01:00:00Z", samplesText: "10\n20\n30",
  });
  assert.equal(rollOk.ok, true);
  if (rollOk.ok) {
    assert.equal(rollOk.payload.samples.length, 3);
    assert.equal(rollOk.payload.tenant_id, "t1");
  }
  assert.equal(
    buildCompactRollupPayload({
      id: "compact", tenantId: "", projectId: "core-ops", nodeId: "", policyId: "",
      metricKind: "cpu_pct", windowKind: "hourly",
      bucketStart: "2026-12-01T00:00:00Z", bucketEnd: "2026-12-01T01:00:00Z", samplesText: "10",
    }).ok,
    false
  );
  assert.equal(
    buildCompactRollupPayload({
      id: "", tenantId: "bad..t", projectId: "core-ops", nodeId: "", policyId: "",
      metricKind: "cpu_pct", windowKind: "hourly",
      bucketStart: "2026-12-01T00:00:00Z", bucketEnd: "2026-12-01T01:00:00Z", samplesText: "10",
    }).ok,
    false
  );
  assert.equal(
    buildCompactRollupPayload({
      id: "", tenantId: "", projectId: "core-ops", nodeId: "", policyId: "",
      metricKind: "bad" as never, windowKind: "hourly",
      bucketStart: "2026-12-01T00:00:00Z", bucketEnd: "2026-12-01T01:00:00Z", samplesText: "10",
    }).ok,
    false
  );
  assert.equal(
    buildCompactRollupPayload({
      id: "", tenantId: "", projectId: "core-ops", nodeId: "", policyId: "",
      metricKind: "cpu_pct", windowKind: "hourly",
      bucketStart: "2026-12-01T00:00:00.100Z", bucketEnd: "2026-12-01T00:00:00.900Z", samplesText: "10",
    }).ok,
    false
  );
  assert.equal(
    buildCompactRollupPayload({
      id: "", tenantId: "", projectId: "core-ops", nodeId: "", policyId: "",
      metricKind: "cpu_pct", windowKind: "hourly",
      bucketStart: "2026-12-01T00:00:00+02:00", bucketEnd: "2026-12-01T01:00:00Z", samplesText: "10",
    }).ok,
    false
  );
  assert.equal(
    buildCompactRollupPayload({
      id: "", tenantId: "", projectId: "core-ops", nodeId: "", policyId: "",
      metricKind: "cpu_pct", windowKind: "hourly",
      bucketStart: "2026-12-01T00:00:00Z", bucketEnd: "2026-12-01T01:00:00Z", samplesText: "bad",
    }).ok,
    false
  );

  const sealOk = buildSealSnapshotPayload({
    snapshotId: "snap-01", tenantId: "t1", projectId: "core-ops", policyId: "pol-1",
    fromSeq: "1", toSeq: "10", prevSnapshotSha256: HASH_A,
  });
  assert.equal(sealOk.ok, true);
  if (sealOk.ok) {
    assert.equal(sealOk.payload.tenant_id, "t1");
    assert.equal(sealOk.payload.from_seq, 1);
    assert.equal(sealOk.payload.to_seq, 10);
    assert.equal(sealOk.payload.prev_snapshot_sha256, HASH_A);
    assert.equal("entries" in sealOk.payload, false);
    assert.equal("signing_key_b64" in sealOk.payload, false);
  }
  assert.equal(buildSealSnapshotPayload({ snapshotId: "seal", tenantId: "", projectId: "", policyId: "", fromSeq: "", toSeq: "", prevSnapshotSha256: "" }).ok, false);
  assert.equal(buildSealSnapshotPayload({ snapshotId: "s1", tenantId: "bad..t", projectId: "", policyId: "", fromSeq: "", toSeq: "", prevSnapshotSha256: "" }).ok, false);
  assert.equal(buildSealSnapshotPayload({ snapshotId: "s1", tenantId: "", projectId: "", policyId: "", fromSeq: "-1", toSeq: "", prevSnapshotSha256: "" }).ok, false);
  assert.equal(buildSealSnapshotPayload({ snapshotId: "s1", tenantId: "", projectId: "", policyId: "", fromSeq: "10", toSeq: "2", prevSnapshotSha256: "" }).ok, false);
  assert.equal(buildSealSnapshotPayload({ snapshotId: "s1", tenantId: "", projectId: "", policyId: "", fromSeq: "", toSeq: "", prevSnapshotSha256: "bad" }).ok, false);

  const verOk = buildVerifySnapshotPayload({ expectedSnapshotSha256: HASH_A, expectedPrevSnapshotSha256: HASH_B });
  assert.equal(verOk.ok, true);
  assert.equal(buildVerifySnapshotPayload({ expectedSnapshotSha256: "bad", expectedPrevSnapshotSha256: "" }).ok, false);

  const repOk = buildGenerateReportPayload({
    reportId: "rep-01", tenantId: "t1", projectId: "core-ops", policyId: "pol-1",
    periodLabel: "2026-Q4", notes: "a".repeat(1000),
  });
  assert.equal(repOk.ok, true);
  if (repOk.ok) {
    assert.equal(repOk.payload.tenant_id, "t1");
    assert.equal("sla_rollups" in repOk.payload, false);
    assert.equal("known_secrets" in repOk.payload, false);
    assert.equal("ignore_dup" in repOk.payload, false);
  }
  assert.equal(buildGenerateReportPayload({ reportId: "generate", tenantId: "", projectId: "p", policyId: "", periodLabel: "2026-Q4", notes: "" }).ok, false);
  assert.equal(buildGenerateReportPayload({ reportId: "r1", tenantId: "bad..t", projectId: "p", policyId: "", periodLabel: "2026-Q4", notes: "" }).ok, false);
  assert.equal(buildGenerateReportPayload({ reportId: "r1", tenantId: "", projectId: "p", policyId: "", periodLabel: "https://bad.invalid", notes: "" }).ok, false);
  assert.equal(buildGenerateReportPayload({ reportId: "r1", tenantId: "", projectId: "p", policyId: "", periodLabel: "2026-Q4", notes: "n".repeat(1001) }).ok, false);
  assert.equal(buildGenerateReportPayload({ reportId: "r1", tenantId: "", projectId: "p", policyId: "", periodLabel: "2026-Q4", notes: "bad\x00note" }).ok, false);
  assert.equal(buildGenerateReportPayload({ reportId: "r1", tenantId: "", projectId: "p", policyId: "", periodLabel: "2026-Q4", notes: "\u{1F600}".repeat(1001) }).ok, false);
});

test("archive query builders, badges, hash truncation, summary parser, and filename sanitizer", () => {
  assert.equal(archivePoliciesQuery({ tenantId: "t1", projectId: "p1", limit: 999 }), "?tenant_id=t1&project_id=p1&limit=500");
  assert.equal(archiveRollupsQuery({ projectId: "p1", nodeId: "n1", metricKind: "cpu_pct", windowKind: "daily", limit: 0 }), "?project_id=p1&node_id=n1&metric_kind=cpu_pct&window_kind=daily&limit=1");
  assert.equal(archiveSnapshotsQuery({ projectId: "p1", limit: 20 }), "?project_id=p1&limit=20");
  assert.equal(archiveReportsQuery({ projectId: "p1", status: "compliant", limit: 10 }), "?project_id=p1&status=compliant&limit=10");

  assert.equal(badgeClassForPolicyEnabled(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForPolicyEnabled(false), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForVerified(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForVerified(false), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForComplianceStatus("compliant"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForComplianceStatus("attention_required"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForComplianceStatus("non_compliant"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForComplianceStatus("unknown"), "syn-badge syn-badge-muted");

  assert.equal(truncateArchiveHash(HASH_A), `${"a".repeat(12)}…`);
  assert.equal(truncateArchiveHash("short"), "short");
  assert.equal(truncateArchiveHash(""), "—");

  assert.equal(
    parseReportSummaryCounts(JSON.stringify({ audit_total_entries: 12, audit_verified_snapshots: 2, backup_drills_passed: 1, backup_drills_total: 1, panic_drills_passed: 1, panic_drills_total: 2, sla_rollups_count: 5 })),
    "audit 12 (2 snap) · backups 1/1 · panic 1/2 · rollups 5"
  );
  assert.equal(parseReportSummaryCounts("[]"), "—");
  assert.equal(parseReportSummaryCounts("bad-json"), "—");
  assert.equal(parseReportSummaryCounts(""), "—");

  assert.equal(sanitizeArchiveFilename("../evil/snap.json", "fallback.json"), "snap.json");
  assert.equal(sanitizeArchiveFilename("rep-1.compliance.md", "fallback.md"), "rep-1.compliance.md");
  assert.equal(sanitizeArchiveFilename("", "fallback.json"), "fallback.json");
});

test("archiveEn and archiveDe have 1:1 key/placeholder parity, single-line catalog.mjs format, and informal German", () => {
  const enKeys = Object.keys(archiveEn).sort();
  const deKeys = Object.keys(archiveDe).sort();
  assert.deepEqual(deKeys, enKeys);
  const formalRe = /\b(?:Sie|Ihr|Ihre|Ihrem|Ihren|Ihrer|Ihres|Ihnen)\b/;
  for (const key of enKeys) {
    const k = key as keyof typeof archiveEn;
    assert.deepEqual(extractPlaceholders(archiveDe[k]), extractPlaceholders(archiveEn[k]), key);
    assert.equal(formalRe.test(archiveDe[k]), false, `formal salutation in archiveDe['${key}']`);
  }

  const entryRe = /"([A-Za-z0-9_.-]+)"\s*:\s*"((?:[^"\\]|\\.)*)"/g;
  for (const file of ["archiveEn.ts", "archiveDe.ts"] as const) {
    const src = readFileSync(new URL(`../i18n/${file}`, import.meta.url), "utf8");
    const parsedKeys = [...src.matchAll(entryRe)].map((m) => m[1]).sort();
    assert.deepEqual(parsedKeys, enKeys, `${file} must keep every entry single-line double-quoted for catalog.mjs`);
  }
});

test("localizeApiError maps all archive error strings accurately and 422 never maps to 401", () => {
  const cases: Array<[number, string, string]> = [
    [400, "invalid archive request input", "archive.err_invalid_input"],
    [404, "archive resource not found", "archive.err_not_found"],
    [409, "archive resource conflict", "archive.err_conflict"],
    [409, "archive resource limit reached", "archive.err_capacity"],
    [413, "request body too large", "secops.err_body_too_large"],
    [422, "archive audit snapshot signature verification failed", "archive.err_signature_invalid"],
    [422, "archive audit snapshot chain integrity failed", "archive.err_chain_broken"],
    [422, "archive clean-room policy violation", "archive.err_clean_room"],
    [422, "archive path policy violation", "archive.err_path_violation"],
    [422, "archive validation failed", "archive.err_validation_failed"],
    [500, "internal server error", "secops.err_internal"],
    [503, "archive module unavailable", "archive.err_module_unavailable"],
    [503, "archive vault unavailable", "archive.err_vault_unavailable"],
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

test("archiveApi covers all endpoints, strips immutable fields on PATCH, and handles raw JSON/Markdown exports", async () => {
  const calls: Array<{ url: string; method: string; body: string | undefined }> = [];
  const fetchJson: typeof fetch = async (input, init) => {
    calls.push({ url: String(input), method: init?.method ?? "GET", body: typeof init?.body === "string" ? init.body : undefined });
    return new Response(JSON.stringify({ ok: true, mode: "shadow" }), { status: 200, headers: { "Content-Type": "application/json" } });
  };
  const o = { csrfToken: "csrf-1", fetchImpl: fetchJson };

  await getArchiveStatus(o);
  await listArchivePolicies({ ...o, projectId: "p1", limit: 10 });
  await getArchivePolicy("pol/1", o);
  assert.ok(calls[calls.length - 1].url.includes("/archive/policies/pol%2F1"));
  await createArchivePolicy({ id: "pol-1", project_id: "p1", name: "N", metric_kind: "cpu_pct", window_kind: "daily", retention_days: 30, enabled: true }, o);
  await updateArchivePolicy("pol-1", { name: "N2", id: "evil", tenant_id: "evil", project_id: "evil" } as Parameters<typeof updateArchivePolicy>[1], o);
  const patchBody = JSON.parse(calls[calls.length - 1].body ?? "{}");
  assert.equal("id" in patchBody, false);
  assert.equal("tenant_id" in patchBody, false);
  assert.equal("project_id" in patchBody, false);
  await deleteArchivePolicy("pol-1", o);
  await pruneArchivePolicies({}, o);
  assert.deepEqual(JSON.parse(calls[calls.length - 1].body ?? "{}"), {});
  await pruneArchivePolicies({ policy_id: "pol-1" }, o);
  await listArchiveRollups(o);
  await compactArchiveRollup({ project_id: "p1", metric_kind: "cpu_pct", window_kind: "hourly", bucket_start: "2026-12-01T00:00:00Z", bucket_end: "2026-12-01T01:00:00Z", samples: [{ value: 1 }] }, o);
  await deleteArchiveRollup("rol-1", o);
  await listArchiveSnapshots(o);
  await sealArchiveSnapshot({ project_id: "p1" }, o);
  await verifyArchiveSnapshot("snap-1", {}, o);
  await deleteArchiveSnapshot("snap-1", o);
  await listArchiveReports(o);
  await getArchiveReport("rep-1", o);
  await generateArchiveReport({ project_id: "p1", period_label: "2026-Q4" }, o);
  await deleteArchiveReport("rep-1", o);
  assert.equal(calls.length, 19);

  const rawJson = await exportArchiveSnapshot("snap-1", {
    fetchImpl: async (url) => {
      assert.equal(String(url), "/api/v2/archive/snapshots/snap-1/export");
      return new Response('{"snapshot_id":"snap-1","entries":[]}', {
        status: 200,
        headers: {
          "Content-Type": "application/json; charset=utf-8",
          "Content-Disposition": 'attachment; filename="snap-1.AuditSnapshot.json"',
        },
      });
    },
  });
  assert.equal(rawJson.filename, "snap-1.AuditSnapshot.json");
  assert.ok(rawJson.text.includes('"snapshot_id":"snap-1"'));

  const rawMd = await exportArchiveReport("rep-1", "markdown", {
    fetchImpl: async (url) => {
      assert.equal(String(url), "/api/v2/archive/reports/rep-1/export?format=markdown");
      return new Response("# Compliance Report\n", {
        status: 200,
        headers: { "Content-Type": "text/markdown; charset=utf-8" },
      });
    },
  });
  assert.equal(rawMd.filename, "rep-1.compliance.md");
  assert.equal(rawMd.text, "# Compliance Report\n");

  await assert.rejects(
    () =>
      exportArchiveSnapshot("missing", {
        fetchImpl: async () =>
          new Response(JSON.stringify({ ok: false, error: "archive resource not found" }), {
            status: 404,
            headers: { "Content-Type": "application/json" },
          }),
      }),
    (err: unknown) => err instanceof ApiV2Error && err.status === 404 && err.serverError === "archive resource not found"
  );
  await assert.rejects(
    () =>
      exportArchiveSnapshot("offline", {
        fetchImpl: async () => {
          throw new Error("socket closed");
        },
      }),
    (err: unknown) => err instanceof ApiV2Error && err.isNetworkError
  );
});
