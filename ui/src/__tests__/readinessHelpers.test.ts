import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { ApiV2Error } from "../api.ts";
import { readinessDe } from "../i18n/readinessDe.ts";
import { readinessEn } from "../i18n/readinessEn.ts";
import { extractPlaceholders, localizeApiError, translate } from "../i18n/runtime.ts";
import {
  ReadinessApiError,
  applyCoreUpdate,
  checkCoreUpdate,
  confirmCoreUpdate,
  evaluateGates,
  exportGatesReport,
  getCoreUpdateStatus,
  getGatesStatus,
  listCoreUpdateEvents,
  rollbackCoreUpdate,
  stageCoreUpdate,
} from "../readinessApi.ts";
import {
  CORE_UPDATE_REASON_CLASSES,
  badgeClassForCriterionStatus,
  badgeClassForUpdateOutcome,
  badgeClassForVerdict,
  parseOptionalInt,
  parseTracksJson,
  readinessErrorKeyForReasonClass,
  safeCheckpointId,
  sanitizeReadinessFilename,
  truncateDigest12,
  validateChannel,
  validateDayTarget,
  validateHealthzUrl,
  validateManifestOrHealthzUrl,
  validateRollbackReason,
  validateTimeoutMs,
} from "../readinessHelpers.ts";

const FULL_HEX = "0123456789abcdef".repeat(4);

test("readiness digest, checkpoint, channel, URL, reason, timeout, and day-target validators", () => {
  assert.equal(truncateDigest12(FULL_HEX), "0123456789ab");
  assert.equal(truncateDigest12("ABCDEF0123456789"), "abcdef012345");
  assert.equal(truncateDigest12("short"), "—");
  assert.equal(truncateDigest12("not-hex-value!!"), "—");
  assert.equal(truncateDigest12(""), "—");
  assert.equal(truncateDigest12(null), "—");

  assert.equal(safeCheckpointId("chk-core-20261226T120000Z-abcdef012345"), "chk-core-20261226T120000Z-abcdef012345");
  assert.equal(safeCheckpointId("chk-core-../evil"), "—");
  assert.equal(safeCheckpointId("chk-core-a/b"), "—");
  assert.equal(safeCheckpointId("chk-other-123"), "—");
  assert.equal(safeCheckpointId(""), "—");

  assert.equal(validateChannel("stable"), true);
  assert.equal(validateChannel("beta"), true);
  assert.equal(validateChannel("canary"), true);
  assert.equal(validateChannel("nightly"), false);

  assert.equal(validateManifestOrHealthzUrl("https://releases.example.invalid/channel.json", false), true);
  assert.equal(validateManifestOrHealthzUrl("http://127.0.0.1:8080/channel.json", false), false);
  assert.equal(validateManifestOrHealthzUrl("http://127.0.0.1:8080/channel.json", true), true);
  assert.equal(validateManifestOrHealthzUrl("http://localhost:8080/healthz", true), true);
  assert.equal(validateManifestOrHealthzUrl("http://[::1]:8080/healthz", true), true);
  assert.equal(validateManifestOrHealthzUrl("http://localhost.:8080/healthz", true), false);
  assert.equal(validateManifestOrHealthzUrl("http://example.invalid/channel.json", true), false);
  assert.equal(validateManifestOrHealthzUrl("https://user:pass@example.invalid/channel.json", true), false);
  assert.equal(validateManifestOrHealthzUrl("https://example.invalid/channel.json#frag", true), false);
  assert.equal(validateManifestOrHealthzUrl("https://example.invalid/channel\n.json", true), false);
  assert.equal(validateManifestOrHealthzUrl("https://[::ffff:127.0.0.1]/channel.json", true), false);
  assert.equal(validateManifestOrHealthzUrl("http://[::ffff:7f00:1]/channel.json", true), false);
  assert.equal(validateManifestOrHealthzUrl("ftp://example.invalid/channel.json", true), false);
  assert.equal(validateManifestOrHealthzUrl("", true), false);

  assert.equal(validateHealthzUrl("https://127.0.0.1:8080/healthz", false), true);
  assert.equal(validateHealthzUrl("https://localhost:8080/healthz", false), true);
  assert.equal(validateHealthzUrl("https://[::1]:8080/healthz", false), true);
  assert.equal(validateHealthzUrl("https://example.invalid/healthz", true), false);
  assert.equal(validateHealthzUrl("http://127.0.0.1:8080/healthz", false), false);
  assert.equal(validateHealthzUrl("http://127.0.0.1:8080/healthz", true), true);
  assert.equal(validateHealthzUrl("http://[::ffff:127.0.0.1]:8080/healthz", true), false);
  assert.equal(validateHealthzUrl("https://[::ffff:127.0.0.1]:8080/healthz", true), false);

  assert.equal(validateRollbackReason(""), true);
  assert.equal(validateRollbackReason("Planned verification check"), true);
  assert.equal(validateRollbackReason("a".repeat(512)), true);
  assert.equal(validateRollbackReason("a".repeat(513)), false);
  assert.equal(validateRollbackReason("é".repeat(257)), false);
  assert.equal(validateRollbackReason("bad\nreason"), false);
  assert.equal(validateRollbackReason("see https://example.invalid"), false);
  assert.equal(validateRollbackReason("bad //path"), false);

  assert.equal(validateTimeoutMs(""), true);
  assert.equal(validateTimeoutMs("100"), true);
  assert.equal(validateTimeoutMs("25000"), true);
  assert.equal(validateTimeoutMs("99"), false);
  assert.equal(validateTimeoutMs("25001"), false);
  assert.equal(validateTimeoutMs("100.5"), false);
  assert.equal(validateTimeoutMs("abc"), false);

  assert.equal(validateDayTarget(""), true);
  assert.equal(validateDayTarget("1"), true);
  assert.equal(validateDayTarget("3650"), true);
  assert.equal(validateDayTarget("0"), false);
  assert.equal(validateDayTarget("3651"), false);
  assert.equal(validateDayTarget("14.5"), false);
  assert.equal(parseOptionalInt(""), undefined);
  assert.equal(parseOptionalInt("42"), 42);
  assert.equal(parseOptionalInt("bad"), undefined);
});

test("parseTracksJson, badges, and filename sanitizer handle valid and malformed inputs", () => {
  const sample = [
    {
      id: "track-1-widgets",
      phase: "P3",
      verdict: "ready_for_owner_review",
      rollback_anchor: "git:v2.5.1",
      observed_shadow_days: 14,
      shadow_days_target: 14,
      reason_codes: [],
      criteria: [{ name: "live_drill", status: "passed", summary: "ok" }],
      table_counts: { widgets: 3 },
      notes: ["note"],
    },
    { invalid: true },
  ];
  const parsed = parseTracksJson(JSON.stringify(sample));
  assert.equal(parsed.length, 1);
  assert.equal(parsed[0].id, "track-1-widgets");
  assert.equal(parsed[0].criteria[0].status, "passed");
  assert.deepEqual(parseTracksJson("not-json"), []);
  assert.deepEqual(parseTracksJson("{}"), []);
  assert.deepEqual(parseTracksJson(""), []);

  assert.equal(badgeClassForVerdict("ready_for_owner_review"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForVerdict("blocked"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForVerdict("other"), "syn-badge syn-badge-muted");

  assert.equal(badgeClassForCriterionStatus("passed"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForCriterionStatus("blocked"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForCriterionStatus("pending_owner_signoff"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForCriterionStatus("parallel_active"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForCriterionStatus("other"), "syn-badge syn-badge-muted");

  assert.equal(badgeClassForUpdateOutcome("ok"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForUpdateOutcome("noop"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForUpdateOutcome("rolled_back"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForUpdateOutcome("rejected"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForUpdateOutcome("failed"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForUpdateOutcome("other"), "syn-badge syn-badge-muted");

  assert.equal(sanitizeReadinessFilename("../evil/report.json", "fallback.json"), "report.json");
  assert.equal(sanitizeReadinessFilename("replacement-gates-latest.md", "fallback.md"), "replacement-gates-latest.md");
  assert.equal(sanitizeReadinessFilename("", "fallback.json"), "fallback.json");
});

test("readinessEn and readinessDe have 1:1 key/placeholder parity, single-line catalog format, and informal German", () => {
  const enKeys = Object.keys(readinessEn).sort();
  const deKeys = Object.keys(readinessDe).sort();
  assert.deepEqual(deKeys, enKeys);
  const formalRe = /\b(?:Sie|Ihr|Ihre|Ihrem|Ihren|Ihrer|Ihres|Ihnen)\b/;
  for (const key of enKeys) {
    const k = key as keyof typeof readinessEn;
    assert.deepEqual(extractPlaceholders(readinessDe[k]), extractPlaceholders(readinessEn[k]), key);
    assert.equal(formalRe.test(readinessDe[k]), false, `formal salutation in readinessDe['${key}']`);
  }

  const entryRe = /"([A-Za-z0-9_.-]+)"\s*:\s*"((?:[^"\\]|\\.)*)"/g;
  for (const file of ["readinessEn.ts", "readinessDe.ts"] as const) {
    const src = readFileSync(new URL(`../i18n/${file}`, import.meta.url), "utf8");
    const parsedKeys = [...src.matchAll(entryRe)].map((m) => m[1]).sort();
    assert.deepEqual(parsedKeys, enKeys, `${file} must keep every entry single-line double-quoted for catalog.mjs`);
  }
});

test("localizeApiError maps all 25 coreupdate reason_class codes and 422 never maps to 401", () => {
  assert.equal(CORE_UPDATE_REASON_CLASSES.length, 25);
  assert.ok(CORE_UPDATE_REASON_CLASSES.includes("manual_rollback"));
  for (const reasonClass of CORE_UPDATE_REASON_CLASSES) {
    const key = readinessErrorKeyForReasonClass(reasonClass);
    assert.ok(key, `missing mapping for reason_class=${reasonClass}`);
    const status =
      reasonClass === "pending_confirmation" ||
      reasonClass === "no_rollback_slot" ||
      reasonClass === "no_staged_update" ||
      reasonClass === "lock_busy" ||
      reasonClass === "state_missing"
        ? 409
        : reasonClass === "internal_error"
          ? 500
          : 422;
    const err = new ReadinessApiError(`err ${reasonClass}`, {
      status,
      serverError: `err ${reasonClass}`,
      reasonClass,
    });
    for (const locale of ["en", "de"] as const) {
      const msg = localizeApiError(err, (k, p) => translate(locale, k, p));
      assert.equal(msg, translate(locale, key), `${locale} ${status} ${reasonClass}`);
      if (status === 422) {
        assert.notEqual(msg, translate(locale, "error.http_401"));
        assert.equal(msg.includes("401"), false, `422 message must never say 401 for ${reasonClass}`);
      }
    }
  }

  const fallbackCases: Array<[number, string, string]> = [
    [422, "invalid gate evaluation configuration", "readiness.err_gates_invalid_config"],
    [422, "core update signing keys are not configured", "readiness.err_keys_not_configured"],
    [422, "core update signature verification failed", "readiness.err_signature_invalid"],
    [422, "core update checksum verification failed", "readiness.err_checksum_mismatch"],
    [422, "core update transport URL is not permitted", "readiness.err_insecure_transport"],
    [422, "core update HTTP redirect was blocked", "readiness.err_redirect_blocked"],
    [422, "core update payload exceeds size limit", "readiness.err_download_too_large"],
    [422, "candidate core binary self-test failed", "readiness.err_candidate_validation_failed"],
    [422, "health check failed; automatic rollback failed", "readiness.err_rollback_failed"],
    [422, "health check failed", "readiness.err_health_check_failed"],
    [422, "upstream release server returned an error", "readiness.err_upstream_http_error"],
    [422, "core update path policy violation", "readiness.err_path_violation"],
    [422, "core update state is corrupt", "readiness.err_corrupt_state"],
    [422, "rollback reason is invalid or contains forbidden URL syntax", "readiness.err_invalid_reason"],
    [422, "core update configuration is invalid", "readiness.err_invalid_config"],
    [422, "core update channel manifest is invalid", "readiness.err_invalid_manifest"],
    [422, "no eligible core release matches this platform", "readiness.err_no_eligible_release"],
    [422, "active version does not meet minimum upgrade requirement", "readiness.err_min_version_not_met"],
    [422, "core update downgrade is blocked", "readiness.err_downgrade_blocked"],
    [409, "core update is awaiting confirmation or rollback", "readiness.err_pending_confirmation"],
    [409, "no previous core slot is available for rollback", "readiness.err_no_rollback_slot"],
    [409, "no staged core update is available to apply", "readiness.err_no_staged_update"],
    [409, "core update lock is currently held by another operation", "readiness.err_lock_busy"],
    [409, "core update state is not initialized", "readiness.err_state_missing"],
    [404, "replacement gate evaluation not found", "readiness.err_gates_not_found"],
    [503, "core update manager unavailable", "readiness.err_manager_unavailable"],
    [500, "core update operation failed", "readiness.err_internal_error"],
  ];
  for (const [status, serverError, expectedKey] of fallbackCases) {
    const err = new ApiV2Error(serverError, { status, serverError });
    for (const locale of ["en", "de"] as const) {
      const msg = localizeApiError(err, (k, p) => translate(locale, k, p));
      assert.equal(msg, translate(locale, expectedKey));
      if (status === 422) {
        assert.notEqual(msg, translate(locale, "error.http_401"));
        assert.equal(msg.includes("401"), false);
      }
    }
  }
});

test("readinessApi covers all endpoints, captures reason_class errors, and sanitizes export downloads", async () => {
  const calls: Array<{ url: string; method: string }> = [];
  const okFetch: typeof fetch = async (input, init) => {
    calls.push({ url: String(input), method: init?.method ?? "GET" });
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };
  const o = { csrfToken: "csrf-1", fetchImpl: okFetch };
  await getCoreUpdateStatus({ ...o, limit: 25 });
  await listCoreUpdateEvents({ ...o, action: "stage", outcome: "ok", limit: 10 });
  await checkCoreUpdate({ manifest_url: "https://releases.example.invalid/channel.json", channel: "stable" }, o);
  await stageCoreUpdate({ manifest_url: "https://releases.example.invalid/channel.json", channel: "stable" }, o);
  await applyCoreUpdate(o);
  await confirmCoreUpdate({ healthz_url: "http://127.0.0.1:8080/healthz", timeout_ms: 5000 }, o);
  await rollbackCoreUpdate({ reason: "Planned verification check" }, o);
  await getGatesStatus({ ...o, verdict: "blocked", limit: 10 });
  await evaluateGates({ shadow_days: 14, panic_shadow_days: 28, standby_days: 30, persist: true }, o);
  assert.equal(calls.length, 9);

  await assert.rejects(
    () =>
      stageCoreUpdate(
        { manifest_url: "https://releases.example.invalid/channel.json", channel: "stable" },
        {
          fetchImpl: async () =>
            new Response(
              JSON.stringify({
                ok: false,
                error: "health check failed; update rolled back",
                reason_class: "health_check_failed",
                rolled_back: true,
                outcome: "rolled_back",
                state: {
                  channel: "stable",
                  active_slot: "a",
                  active_version: "2.5.1",
                  active_sha256: FULL_HEX,
                  pending_confirmation: false,
                  updated_at: "2026-12-26T12:00:00Z",
                },
              }),
              { status: 422, headers: { "Content-Type": "application/json" } }
            ),
        }
      ),
    (err: unknown) =>
      err instanceof ReadinessApiError &&
      err.status === 422 &&
      err.reasonClass === "health_check_failed" &&
      err.rolledBack === true &&
      err.outcome === "rolled_back" &&
      err.state?.active_slot === "a" &&
      err.state?.pending_confirmation === false
  );

  const dl = await exportGatesReport("markdown", {
    fetchImpl: async (url) => {
      assert.equal(String(url), "/api/v2/gates/export?format=markdown");
      return new Response("# Gate Report\n", {
        status: 200,
        headers: {
          "Content-Type": "text/markdown; charset=utf-8",
          "Content-Disposition": 'attachment; filename="../replacement-gates-latest.md"',
        },
      });
    },
  });
  assert.equal(dl.filename, "replacement-gates-latest.md");
  assert.equal(dl.text, "# Gate Report\n");
});

test("ReadinessViews, ReadinessTracksTable, and ReadinessForms satisfy table, a11y, clean-room, and typing invariants", () => {
  const viewsSrc = readFileSync(new URL("../components/ReadinessViews.tsx", import.meta.url), "utf8");
  const tracksSrc = readFileSync(new URL("../components/ReadinessTracksTable.tsx", import.meta.url), "utf8");
  const formsSrc = readFileSync(new URL("../components/ReadinessForms.tsx", import.meta.url), "utf8");
  const tablesCombined = `${viewsSrc}\n${tracksSrc}`;
  const combined = `${tablesCombined}\n${formsSrc}`;

  assert.equal((tablesCombined.match(/className="syn-table syn-table-stack"/g) ?? []).length, 3);
  const wrapMatches = tablesCombined.match(/<div className="syn-table-wrap" role="region" tabIndex=\{0\} aria-label=\{[^}]+\}>/g) ?? [];
  assert.equal(wrapMatches.length, 3);

  for (const tag of tablesCombined.match(/<th\b[^>]*>/g) ?? []) {
    assert.ok(tag.includes('scope="col"'), `missing scope="col" on ${tag}`);
  }
  for (const tag of tablesCombined.match(/<td\b[^>]*>/g) ?? []) {
    assert.ok(tag.includes("data-label=") || tag.includes("colSpan="), `missing data-label or colSpan on ${tag}`);
  }

  for (const m of formsSrc.matchAll(/name="([^"]+)"/g)) {
    assert.ok(m[1].startsWith("readiness_"), `input/select name must start with readiness_: ${m[1]}`);
  }

  assert.ok(viewsSrc.includes("summary_audit_empty") && viewsSrc.includes("audit_entry_count === 0"));
  assert.ok(tracksSrc.includes("syn-mono syn-ref syn-nowrap"));
  for (const crit of ["shadow_run", "live_drill", "rollback_plan", "owner_signoff", "warm_standby", "blackbox_audit"]) {
    assert.ok(tracksSrc.includes(`"${crit}"`), `ReadinessTracksTable must render criterion ${crit}`);
  }
  assert.ok(tracksSrc.includes("tr.reason_codes") && tracksSrc.includes("tr.notes"));

  assert.equal(/window\.confirm/.test(combined), false);
  assert.equal(/dangerouslySetInnerHTML/.test(combined), false);
  assert.equal(/#[0-9a-fA-F]{3,8}\b/.test(combined), false);
  assert.equal(/\bany\b/.test(combined), false);
  assert.ok(viewsSrc.split(/\r?\n/).length < 450);
  assert.ok(tracksSrc.split(/\r?\n/).length < 300);
  assert.ok(formsSrc.split(/\r?\n/).length < 600);
});
