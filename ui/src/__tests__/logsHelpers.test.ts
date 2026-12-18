import test from "node:test";
import assert from "node:assert/strict";
import type { LogBookmark, LogQueryEntry, LogSavedQuery } from "../logsApi.ts";
import {
  DEFAULT_BURST_THRESHOLD, DEFAULT_BURST_WINDOW_SECONDS, DEFAULT_LOG_BURST_FORM, DEFAULT_LOG_EXPLORER_FILTER,
  DEFAULT_LOG_QUERY_LIMIT, EMPTY_BOOKMARK_FORM, EMPTY_SAVED_QUERY_FORM, LOG_LEVELS, LOG_SOURCES,
  applyBookmarkToFilter, applySavedQueryToFilter, buildBookmarkCreatePayload, buildDetectBurstPayload,
  buildLiveQueryPayload, buildSavedQueryCreatePayload, buildSavedQueryPatchPayload, burstBadgeClass,
  containsSecretMarker, hasControlChars, isValidBookmarkNote, isValidLogLevel, isValidLogName,
  isValidLogSlugId, isValidLogSource, isValidLogTarget, isValidSavedQueryContains, logErrorClassKey,
  logLevelBadgeClass, logLevelLabelKey, logSourceLabelKey, logTargetHintKey, logTargetPlaceholderKey,
  mergePaginatedEntries, parseBurstParams, parseLogLimitLines, parseUtcRfc3339, prefillBookmarkFromEntry,
  savedQueryToForm,
} from "../logsHelpers.ts";

function sampleSavedQuery(overrides: Partial<LogSavedQuery> = {}): LogSavedQuery {
  return {
    id: "demo-workspace-errors", name: "Demo Workspace Errors", source: "workspace", target: "demo/app.log",
    level: "error", contains: "upstream", limit_lines: 120, created_by: "user:admin",
    created_at: "2026-12-18T12:00:00Z", updated_at: "2026-12-18T12:05:00Z", ...overrides,
  };
}

function sampleBookmark(overrides: Partial<LogBookmark> = {}): LogBookmark {
  return {
    id: "demo-incident-anchor", name: "Demo Incident Anchor", source: "workspace", target: "demo/app.log",
    anchor_ts: "2026-12-18T12:00:00Z", note: "First upstream gateway failure", created_by: "user:admin",
    created_at: "2026-12-18T12:01:00Z", ...overrides,
  };
}

test("constants and basic slug/name/source/level validators mirror internal/logsvc/validate.go", () => {
  assert.deepEqual(LOG_SOURCES, ["journald", "docker", "workspace"]);
  assert.deepEqual(LOG_LEVELS, ["", "info", "warn", "error"]);
  assert.equal(DEFAULT_LOG_QUERY_LIMIT, 100);
  assert.equal(DEFAULT_BURST_WINDOW_SECONDS, 300);
  assert.equal(DEFAULT_BURST_THRESHOLD, 5);

  assert.equal(isValidLogSlugId("demo-workspace-errors"), true);
  assert.equal(isValidLogSlugId("ab"), true);
  assert.equal(isValidLogSlugId(`a${"0".repeat(47)}`), true);
  assert.equal(isValidLogSlugId("a"), false);
  assert.equal(isValidLogSlugId("-bad"), false);
  assert.equal(isValidLogSlugId("Upper-Case"), false);
  assert.equal(isValidLogSlugId("bad_id"), false);
  assert.equal(isValidLogSlugId(`a${"0".repeat(48)}`), false);

  assert.equal(hasControlChars("clean text"), false);
  assert.equal(hasControlChars("line\nbreak"), true);
  assert.equal(hasControlChars("tab\there"), true);
  assert.equal(hasControlChars("del\u007fchar"), true);
  assert.equal(hasControlChars("c1\u0085char"), true);

  assert.equal(isValidLogName("  Demo Errors  "), true);
  assert.equal(isValidLogName("x".repeat(128)), true);
  assert.equal(isValidLogName("   "), false);
  assert.equal(isValidLogName("x".repeat(129)), false);
  assert.equal(isValidLogName("bad\u0000name"), false);

  assert.equal(isValidLogSource("journald"), true);
  assert.equal(isValidLogSource("docker"), true);
  assert.equal(isValidLogSource("workspace"), true);
  assert.equal(isValidLogSource("syslog"), false);

  assert.equal(isValidLogLevel(""), true);
  assert.equal(isValidLogLevel("info"), true);
  assert.equal(isValidLogLevel("warn"), true);
  assert.equal(isValidLogLevel("error"), true);
  assert.equal(isValidLogLevel("debug"), false);
});

test("isValidLogTarget enforces per-source allowlists and rejects flag/path traversal", () => {
  // Invalid source or shared guards
  assert.equal(isValidLogTarget("invalid" as "workspace", "demo/app.log"), false);
  assert.equal(isValidLogTarget("journald", ""), false);
  assert.equal(isValidLogTarget("journald", "bad\nunit"), false);
  assert.equal(isValidLogTarget("journald", "unit..service"), false);

  // journald: ^[a-zA-Z0-9@_.:-]{1,128}$ without leading '-'
  assert.equal(isValidLogTarget("journald", "synapse.service"), true);
  assert.equal(isValidLogTarget("journald", "synapse@node-01:main_1.service"), true);
  assert.equal(isValidLogTarget("journald", "-f"), false);
  assert.equal(isValidLogTarget("journald", "synapse/bad.service"), false);
  assert.equal(isValidLogTarget("journald", "u".repeat(129)), false);

  // docker: ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$
  assert.equal(isValidLogTarget("docker", "synapse-core_1.prod"), true);
  assert.equal(isValidLogTarget("docker", "a"), true);
  assert.equal(isValidLogTarget("docker", "-container"), false);
  assert.equal(isValidLogTarget("docker", ".hidden"), false);
  assert.equal(isValidLogTarget("docker", "bad/container"), false);
  assert.equal(isValidLogTarget("docker", "c".repeat(129)), false);

  // workspace: relative slash path <= 256, no leading '-', '/', '\\', ':', empty, '.', or '..' segments
  assert.equal(isValidLogTarget("workspace", "demo/app.log"), true);
  assert.equal(isValidLogTarget("workspace", "app-01_test.log"), true);
  assert.equal(isValidLogTarget("workspace", "-leading-dash.log"), false);
  assert.equal(isValidLogTarget("workspace", "/etc/passwd"), false);
  assert.equal(isValidLogTarget("workspace", "demo\\app.log"), false);
  assert.equal(isValidLogTarget("workspace", "C:demo/app.log"), false);
  assert.equal(isValidLogTarget("workspace", "demo//app.log"), false);
  assert.equal(isValidLogTarget("workspace", "demo/./app.log"), false);
  assert.equal(isValidLogTarget("workspace", "demo/../app.log"), false);
  assert.equal(isValidLogTarget("workspace", "demo/"), false);
  assert.equal(isValidLogTarget("workspace", "demo/bad space.log"), false);
  assert.equal(isValidLogTarget("workspace", `${"a".repeat(253)}.log`), false);
});

test("secret-marker detectors reject tokens, Bearer headers, key-value credentials, and PEM blocks", () => {
  const markers = [
    "Authorization: Bearer abcdef123",
    "token syn_setup_12345",
    "join syn_join_12345",
    "cookie syn_sess_12345",
    "mcp syn_mcp_12345",
    "pat ghp_1234567890",
    "pat github_pat_1234567890",
    "openai sk-proj-12345678",
    "db password=supersecret",
    "db passwd=supersecret",
    "app secret=mysecret",
    "query token=mytoken",
    "hdr api_key=mykey",
    "hdr apikey=mykey",
    "-----BEGIN" + " PRIVATE KEY-----",
  ];
  for (const sample of markers) {
    assert.equal(containsSecretMarker(sample), true, `expected secret marker in: ${sample}`);
    assert.equal(isValidSavedQueryContains(sample), false);
    assert.equal(isValidBookmarkNote(sample), false);
  }

  assert.equal(containsSecretMarker("upstream timeout (HTTP 502)"), false);
  assert.equal(isValidSavedQueryContains("  upstream timeout  "), true);
  assert.equal(isValidSavedQueryContains("x".repeat(257)), false);
  assert.equal(isValidSavedQueryContains("bad\nfilter"), false);

  assert.equal(isValidBookmarkNote(""), true);
  assert.equal(isValidBookmarkNote("Anchor before deploy retry"), true);
  assert.equal(isValidBookmarkNote("x".repeat(281)), false);
  assert.equal(isValidBookmarkNote("bad\u0007note"), false);
});

test("parseLogLimitLines, parseUtcRfc3339, and parseBurstParams enforce exact bounds and calendar validity", () => {
  assert.equal(parseLogLimitLines(""), 100);
  assert.equal(parseLogLimitLines("   "), 100);
  assert.equal(parseLogLimitLines(0), 100);
  assert.equal(parseLogLimitLines("1"), 1);
  assert.equal(parseLogLimitLines("500"), 500);
  assert.equal(parseLogLimitLines(250), 250);
  assert.equal(parseLogLimitLines("0"), null);
  assert.equal(parseLogLimitLines("-1"), null);
  assert.equal(parseLogLimitLines(-1), null);
  assert.equal(parseLogLimitLines("501"), null);
  assert.equal(parseLogLimitLines(501), null);
  assert.equal(parseLogLimitLines(12.5), null);
  assert.equal(parseLogLimitLines("10abc"), null);

  // Strict UTC RFC3339 parsing (including leap-year vs invalid calendar day checks)
  const zTs = parseUtcRfc3339(" 2026-12-18T18:30:45Z ");
  assert.ok(zTs);
  assert.equal(zTs.utc, "2026-12-18T18:30:45Z");

  const nanoTs = parseUtcRfc3339("2024-02-29T23:59:59.123456789Z");
  assert.ok(nanoTs);
  assert.equal(nanoTs.utc, "2024-02-29T23:59:59.123456789Z");

  const offsetTs = parseUtcRfc3339("2026-12-18T19:30:00+01:00");
  assert.ok(offsetTs);
  assert.equal(offsetTs.utc, "2026-12-18T18:30:00.000Z");

  const negOffsetTs = parseUtcRfc3339("2026-04-30T10:00:00-02:30");
  assert.ok(negOffsetTs);
  assert.equal(negOffsetTs.utc, "2026-04-30T12:30:00.000Z");

  // Century non-leap year 2100 vs 2000 leap year and 30-day months (04, 06, 09, 11)
  assert.ok(parseUtcRfc3339("2000-02-29T00:00:00Z"));
  assert.equal(parseUtcRfc3339("2100-02-29T00:00:00Z"), null);
  assert.equal(parseUtcRfc3339("2026-06-31T00:00:00Z"), null);
  assert.equal(parseUtcRfc3339("2026-09-31T00:00:00Z"), null);
  assert.equal(parseUtcRfc3339("2026-11-31T00:00:00Z"), null);

  for (const invalid of [
    "", "2026-12-18", "2026-12-18 18:00:00Z", "2026-00-10T00:00:00Z", "2026-13-10T00:00:00Z",
    "2026-05-00T00:00:00Z", "2026-02-29T00:00:00Z", "2026-04-31T00:00:00Z", "2026-12-18T24:00:00Z",
    "2026-12-18T12:60:00Z", "2026-12-18T12:00:60Z", "2026-12-18T12:00:00+24:00", "2026-12-18T12:00:00+01:60",
  ]) {
    assert.equal(parseUtcRfc3339(invalid), null, `expected invalid timestamp: ${invalid}`);
  }

  assert.deepEqual(parseBurstParams("", ""), { ok: true, windowSeconds: 300, threshold: 5 });
  assert.deepEqual(parseBurstParams(0, 0), { ok: true, windowSeconds: 300, threshold: 5 });
  assert.deepEqual(parseBurstParams("10", "1"), { ok: true, windowSeconds: 10, threshold: 1 });
  assert.deepEqual(parseBurstParams(86400, 500), { ok: true, windowSeconds: 86400, threshold: 500 });
  assert.deepEqual(parseBurstParams("9", "5"), { ok: false, errorKey: "logs.err_invalid_burst_window" });
  assert.deepEqual(parseBurstParams("86401", "5"), { ok: false, errorKey: "logs.err_invalid_burst_window" });
  assert.deepEqual(parseBurstParams(-1, 5), { ok: false, errorKey: "logs.err_invalid_burst_window" });
  assert.deepEqual(parseBurstParams("abc", "5"), { ok: false, errorKey: "logs.err_invalid_burst_window" });
  assert.deepEqual(parseBurstParams("300", "0"), { ok: false, errorKey: "logs.err_invalid_burst_threshold" });
  assert.deepEqual(parseBurstParams("300", "501"), { ok: false, errorKey: "logs.err_invalid_burst_threshold" });
  assert.deepEqual(parseBurstParams(300, -5), { ok: false, errorKey: "logs.err_invalid_burst_threshold" });
  assert.deepEqual(parseBurstParams(300, 1.5), { ok: false, errorKey: "logs.err_invalid_burst_threshold" });
});

test("buildLiveQueryPayload and buildDetectBurstPayload validate inputs and never emit redact_secrets", () => {
  const okQuery = buildLiveQueryPayload(
    {
      source: "workspace",
      target: " demo/app.log ",
      level: "error",
      contains: " [REDACTED_SECRET] ",
      since: "2026-12-18T10:00:00Z",
      until: "2026-12-18T12:00:00Z",
      limit: "50",
      cursor: "",
    },
    "v1-cursor-token"
  );
  assert.equal(okQuery.ok, true);
  if (okQuery.ok) {
    assert.equal("redact_secrets" in okQuery.payload, false);
    assert.deepEqual(okQuery.payload, {
      source: "workspace",
      target: "demo/app.log",
      limit: 50,
      level: "error",
      contains: "[REDACTED_SECRET]",
      since: "2026-12-18T10:00:00Z",
      until: "2026-12-18T12:00:00Z",
      cursor: "v1-cursor-token",
    });
  }

  const minimalQuery = buildLiveQueryPayload({
    ...DEFAULT_LOG_EXPLORER_FILTER,
    target: "demo/app.log",
    limit: "",
  });
  assert.equal(minimalQuery.ok, true);
  if (minimalQuery.ok) {
    assert.deepEqual(minimalQuery.payload, {
      source: "workspace",
      target: "demo/app.log",
      limit: 100,
    });
  }

  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, source: "bad" as "workspace", target: "demo/app.log" }),
    { ok: false, errorKey: "logs.err_invalid_source" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "../etc/passwd" }),
    { ok: false, errorKey: "logs.err_invalid_target" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "demo/app.log", level: "trace" as "" }),
    { ok: false, errorKey: "logs.err_invalid_level" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "demo/app.log", contains: "bad\nline" }),
    { ok: false, errorKey: "logs.err_invalid_contains" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "demo/app.log", contains: "x".repeat(257) }),
    { ok: false, errorKey: "logs.err_invalid_contains" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "demo/app.log", limit: "999" }),
    { ok: false, errorKey: "logs.err_invalid_limit" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "demo/app.log", since: "not-a-date" }),
    { ok: false, errorKey: "logs.err_invalid_timestamp" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({ ...DEFAULT_LOG_EXPLORER_FILTER, target: "demo/app.log", until: "not-a-date" }),
    { ok: false, errorKey: "logs.err_invalid_timestamp" }
  );
  assert.deepEqual(
    buildLiveQueryPayload({
      ...DEFAULT_LOG_EXPLORER_FILTER,
      target: "demo/app.log",
      since: "2026-12-18T14:00:00Z",
      until: "2026-12-18T12:00:00Z",
    }),
    { ok: false, errorKey: "logs.err_since_after_until" }
  );

  const okBurst = buildDetectBurstPayload("workspace", " demo/app.log ", DEFAULT_LOG_BURST_FORM);
  assert.equal(okBurst.ok, true);
  if (okBurst.ok) {
    assert.equal("redact_secrets" in okBurst.payload, false);
    assert.deepEqual(okBurst.payload, {
      source: "workspace",
      target: "demo/app.log",
      window_seconds: 300,
      threshold: 5,
    });
  }
  assert.deepEqual(buildDetectBurstPayload("bad" as "workspace", "demo/app.log", DEFAULT_LOG_BURST_FORM), {
    ok: false,
    errorKey: "logs.err_invalid_source",
  });
  assert.deepEqual(buildDetectBurstPayload("workspace", "", DEFAULT_LOG_BURST_FORM), {
    ok: false,
    errorKey: "logs.err_invalid_target",
  });
  assert.deepEqual(buildDetectBurstPayload("workspace", "demo/app.log", { windowSeconds: "5", threshold: "5" }), {
    ok: false,
    errorKey: "logs.err_invalid_burst_window",
  });
});

test("buildSavedQueryCreatePayload, buildSavedQueryPatchPayload, and buildBookmarkCreatePayload enforce clean-room constraints", () => {
  const created = buildSavedQueryCreatePayload({
    ...EMPTY_SAVED_QUERY_FORM,
    id: " synapse-unit-errors ",
    name: " Synapse Unit Errors ",
    source: "journald",
    target: " synapse.service ",
    level: "error",
    contains: " handshake ",
    limitLines: "200",
  });
  assert.equal(created.ok, true);
  if (created.ok) {
    assert.deepEqual(created.payload, {
      id: "synapse-unit-errors",
      name: "Synapse Unit Errors",
      source: "journald",
      target: "synapse.service",
      level: "error",
      contains: "handshake",
      limit_lines: 200,
    });
  }

  const formFromSaved = savedQueryToForm(sampleSavedQuery());
  const patched = buildSavedQueryPatchPayload({
    ...formFromSaved,
    name: " Updated Demo Errors ",
    contains: "",
    limitLines: "",
  });
  assert.equal(patched.ok, true);
  if (patched.ok) {
    assert.equal("id" in patched.payload, false);
    assert.deepEqual(patched.payload, {
      name: "Updated Demo Errors",
      source: "workspace",
      target: "demo/app.log",
      level: "error",
      contains: "",
      limit_lines: 100,
    });
  }

  assert.deepEqual(buildSavedQueryCreatePayload({ ...EMPTY_SAVED_QUERY_FORM, id: "BAD_ID", name: "X", target: "demo/app.log" }), {
    ok: false,
    errorKey: "logs.err_invalid_id",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, name: "   " }), {
    ok: false,
    errorKey: "logs.err_invalid_name",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, source: "bad" as "workspace" }), {
    ok: false,
    errorKey: "logs.err_invalid_source",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, target: "/abs/path" }), {
    ok: false,
    errorKey: "logs.err_invalid_target",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, level: "fatal" as "error" }), {
    ok: false,
    errorKey: "logs.err_invalid_level",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, contains: "Bearer topsecret123" }), {
    ok: false,
    errorKey: "logs.err_secret_in_text",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, contains: "x".repeat(257) }), {
    ok: false,
    errorKey: "logs.err_invalid_contains",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, contains: "bad\u0000text" }), {
    ok: false,
    errorKey: "logs.err_invalid_contains",
  });
  assert.deepEqual(buildSavedQueryCreatePayload({ ...EMPTY_SAVED_QUERY_FORM, id: "valid-id", name: "", target: "demo/app.log" }), {
    ok: false,
    errorKey: "logs.err_invalid_name",
  });
  assert.deepEqual(buildSavedQueryPatchPayload({ ...formFromSaved, limitLines: "0" }), {
    ok: false,
    errorKey: "logs.err_invalid_limit",
  });

  const bookmarkOk = buildBookmarkCreatePayload({
    ...EMPTY_BOOKMARK_FORM,
    id: " anchor-01 ",
    name: " Incident Start ",
    source: "docker",
    target: " synapse-core ",
    anchorTs: "2026-12-18T15:00:00Z",
    note: " First error spike ",
  });
  assert.equal(bookmarkOk.ok, true);
  if (bookmarkOk.ok) {
    assert.deepEqual(bookmarkOk.payload, {
      id: "anchor-01",
      name: "Incident Start",
      source: "docker",
      target: "synapse-core",
      anchor_ts: "2026-12-18T15:00:00Z",
      note: "First error spike",
    });
  }

  assert.deepEqual(buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "x" }), {
    ok: false,
    errorKey: "logs.err_invalid_id",
  });
  assert.deepEqual(buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "" }), {
    ok: false,
    errorKey: "logs.err_invalid_name",
  });
  assert.deepEqual(
    buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "A", source: "bad" as "workspace", target: "a" }),
    { ok: false, errorKey: "logs.err_invalid_source" }
  );
  assert.deepEqual(
    buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "A", target: "../escape" }),
    { ok: false, errorKey: "logs.err_invalid_target" }
  );
  assert.deepEqual(
    buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "A", target: "demo/app.log", anchorTs: "bad" }),
    { ok: false, errorKey: "logs.err_invalid_timestamp" }
  );
  assert.deepEqual(
    buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "A", target: "demo/app.log", anchorTs: "2026-12-18T15:00:00Z", note: "token=abc123456" }),
    { ok: false, errorKey: "logs.err_secret_in_text" }
  );
  assert.deepEqual(
    buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "A", target: "demo/app.log", anchorTs: "2026-12-18T15:00:00Z", note: "x".repeat(281) }),
    { ok: false, errorKey: "logs.err_invalid_note" }
  );
  assert.deepEqual(
    buildBookmarkCreatePayload({ ...EMPTY_BOOKMARK_FORM, id: "anchor-01", name: "A", target: "demo/app.log", anchorTs: "2026-12-18T15:00:00Z", note: "bad\u0007note" }),
    { ok: false, errorKey: "logs.err_invalid_note" }
  );
});

test("filter hydration, bookmark prefill, pagination deduplication, and badge/key helpers work deterministically", () => {
  const hydrated = applySavedQueryToFilter(sampleSavedQuery());
  assert.deepEqual(hydrated, {
    source: "workspace",
    target: "demo/app.log",
    level: "error",
    contains: "upstream",
    since: "",
    until: "",
    limit: "120",
    cursor: "",
  });

  const jumped = applyBookmarkToFilter(sampleBookmark(), {
    ...hydrated,
    until: "2026-12-18T23:00:00Z",
    cursor: "v1-old",
  });
  assert.deepEqual(jumped, {
    source: "workspace",
    target: "demo/app.log",
    level: "",
    contains: "",
    since: "2026-12-18T12:00:00Z",
    until: "",
    limit: "120",
    cursor: "",
  });
  const jumpedDefault = applyBookmarkToFilter(sampleBookmark(), { ...hydrated, limit: "" });
  assert.equal(jumpedDefault.limit, "100");
  const jumpedNoSecondArg = applyBookmarkToFilter(sampleBookmark());
  assert.equal(jumpedNoSecondArg.limit, "100");

  const entryA: LogQueryEntry = { ts: "2026-12-18T12:00:01Z", level: "info", message: "started", redacted_count: 0 };
  const entryB: LogQueryEntry = {
    ts: "2026-12-18T12:00:02Z",
    level: "error",
    message: "Bearer [REDACTED_SECRET]",
    redacted_count: 1,
  };
  const entryC: LogQueryEntry = { ts: "2026-12-18T12:00:03Z", level: "warn", message: "slow", redacted_count: 0 };

  assert.deepEqual(mergePaginatedEntries([entryA], [entryB], false), [entryB]);
  assert.deepEqual(mergePaginatedEntries([entryA, entryB], [entryB, entryC], true), [entryA, entryB, entryC]);

  const prefilled = prefillBookmarkFromEntry(entryB, "workspace", "demo/app.log");
  assert.equal(prefilled.source, "workspace");
  assert.equal(prefilled.target, "demo/app.log");
  assert.equal(prefilled.anchorTs, "2026-12-18T12:00:02Z");

  const prefilledKeep = prefillBookmarkFromEntry(entryB, "docker", "synapse-core", {
    ...EMPTY_BOOKMARK_FORM,
    id: "custom-id",
    name: "Custom Name",
    note: "Keep note",
  });
  assert.equal(prefilledKeep.id, "custom-id");
  assert.equal(prefilledKeep.name, "Custom Name");
  assert.equal(prefilledKeep.note, "Keep note");
  assert.equal(prefilledKeep.source, "docker");
  assert.equal(prefilledKeep.target, "synapse-core");

  assert.equal(logLevelBadgeClass("error"), "syn-badge syn-badge-danger");
  assert.equal(logLevelBadgeClass("warn"), "syn-badge syn-badge-warn");
  assert.equal(logLevelBadgeClass("info"), "syn-badge syn-badge-muted");
  assert.equal(logLevelBadgeClass("other"), "syn-badge syn-badge-muted");

  assert.equal(burstBadgeClass(true), "syn-badge syn-badge-danger");
  assert.equal(burstBadgeClass(false), "syn-badge syn-badge-ok");

  assert.equal(logSourceLabelKey("journald"), "logs.source_journald");
  assert.equal(logSourceLabelKey("docker"), "logs.source_docker");
  assert.equal(logSourceLabelKey("workspace"), "logs.source_workspace");

  assert.equal(logTargetPlaceholderKey("journald"), "logs.target_placeholder_journald");
  assert.equal(logTargetPlaceholderKey("docker"), "logs.target_placeholder_docker");
  assert.equal(logTargetPlaceholderKey("workspace"), "logs.target_placeholder_workspace");

  assert.equal(logTargetHintKey("journald"), "logs.target_hint_journald");
  assert.equal(logTargetHintKey("docker"), "logs.target_hint_docker");
  assert.equal(logTargetHintKey("workspace"), "logs.target_hint_workspace");

  assert.equal(logLevelLabelKey(""), "logs.level_all");
  assert.equal(logLevelLabelKey("info"), "logs.level_info");
  assert.equal(logLevelLabelKey("warn"), "logs.level_warn");
  assert.equal(logLevelLabelKey("error"), "logs.level_error");

  assert.equal(logErrorClassKey("invalid_request"), "logs.err_class_invalid_request");
  assert.equal(logErrorClassKey("invalid_source"), "logs.err_class_invalid_source");
  assert.equal(logErrorClassKey("invalid_target"), "logs.err_class_invalid_target");
  assert.equal(logErrorClassKey("not_found"), "logs.err_class_not_found");
  assert.equal(logErrorClassKey("unavailable"), "logs.err_class_unavailable");
  assert.equal(logErrorClassKey("timeout"), "logs.err_class_timeout");
  assert.equal(logErrorClassKey("module_unavailable"), "logs.err_class_module_unavailable");
  assert.equal(logErrorClassKey("read_error"), "logs.err_class_read_error");
  assert.equal(logErrorClassKey(undefined), "logs.err_class_read_error");
});
