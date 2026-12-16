import test from "node:test";
import assert from "node:assert/strict";
import type { HealthMonitor } from "../api.ts";
import {
  EMPTY_HEALTH_FORM,
  HEALTH_EXPORT_PRESETS,
  buildHealthExportHref,
  buildHealthExportWindow,
  buildHealthMonitorPayload,
  certExpiryWarning,
  formatAvailability24h,
  healthErrorClassKey,
  healthKindKey,
  healthMonitorToForm,
  healthStateKey,
  parseCertWarnDays,
} from "../healthHelpers.ts";

function sampleMonitor(overrides: Partial<HealthMonitor> = {}): HealthMonitor {
  return {
    id: "core-http",
    name: "Core HTTP Probe",
    kind: "http",
    expected_status: 200,
    timeout_ms: 3000,
    interval_s: 60,
    failure_threshold: 3,
    recovery_threshold: 1,
    cert_warn_days: [14, 7, 3, 1],
    enabled: true,
    created_at: "2026-12-16T10:00:00Z",
    updated_at: "2026-12-16T10:00:00Z",
    state: "up",
    observation: {
      state: "up",
      consecutive_failures: 0,
      consecutive_successes: 4,
      checked_at: "2026-12-16T10:05:00Z",
      last_change_at: "2026-12-16T10:00:00Z",
    },
    availability_24h: 1,
    ...overrides,
  };
}

test("parseCertWarnDays parses, deduplicates, sorts descending, and rejects invalid thresholds", () => {
  assert.deepEqual(parseCertWarnDays("7, 14, 1, 7, 3"), [14, 7, 3, 1]);
  assert.deepEqual(parseCertWarnDays("  30  14 "), [30, 14]);
  assert.deepEqual(parseCertWarnDays("   "), []);
  assert.equal(parseCertWarnDays("0, 7"), null);
  assert.equal(parseCertWarnDays("-5"), null);
  assert.equal(parseCertWarnDays("3651"), null);
  assert.equal(parseCertWarnDays("14, days"), null);
  const thirtyThree = Array.from({ length: 33 }, (_, idx) => String(idx + 1)).join(",");
  assert.equal(parseCertWarnDays(thirtyThree), null);
});

test("buildHealthMonitorPayload includes id and target on create", () => {
  const payload = buildHealthMonitorPayload(
    {
      ...EMPTY_HEALTH_FORM,
      id: " local-http ",
      name: " Local Endpoint ",
      kind: "http",
      target: " http://127.0.0.1:8080/healthz ",
      expectedStatus: "204",
      timeoutMs: "2500",
      intervalS: "30",
      failureThreshold: "2",
      recoveryThreshold: "2",
      certWarnDays: "14, 7, 1",
      enabled: false,
    },
    "create"
  );
  assert.deepEqual(payload, {
    id: "local-http",
    name: "Local Endpoint",
    kind: "http",
    target: "http://127.0.0.1:8080/healthz",
    expected_status: 204,
    timeout_ms: 2500,
    interval_s: 30,
    failure_threshold: 2,
    recovery_threshold: 2,
    cert_warn_days: [14, 7, 1],
    enabled: false,
  });
});

test("buildHealthMonitorPayload omits id and empty target on edit so stored target is preserved", () => {
  const unchangedTarget = buildHealthMonitorPayload(
    {
      ...EMPTY_HEALTH_FORM,
      id: "local-http",
      name: "Renamed Monitor",
      target: "   ",
      expectedStatus: "abc",
      timeoutMs: "",
      intervalS: "",
      failureThreshold: "",
      recoveryThreshold: "",
      certWarnDays: "invalid",
    },
    "edit"
  );
  assert.equal("id" in unchangedTarget, false);
  assert.equal("target" in unchangedTarget, false);
  assert.equal(unchangedTarget.name, "Renamed Monitor");
  assert.equal(unchangedTarget.expected_status, 200);
  assert.equal(unchangedTarget.timeout_ms, 3000);
  assert.equal(unchangedTarget.interval_s, 60);
  assert.equal(unchangedTarget.failure_threshold, 3);
  assert.equal(unchangedTarget.recovery_threshold, 1);
  assert.deepEqual(unchangedTarget.cert_warn_days, [14, 7, 3, 1]);

  const updatedTarget = buildHealthMonitorPayload(
    {
      ...EMPTY_HEALTH_FORM,
      id: "local-http",
      name: "Updated Target Monitor",
      kind: "tcp",
      target: " 127.0.0.1:9000 ",
    },
    "edit"
  );
  assert.equal("id" in updatedTarget, false);
  assert.equal(updatedTarget.target, "127.0.0.1:9000");
});

test("healthMonitorToForm restores configuration with an empty write-only target field", () => {
  const form = healthMonitorToForm(
    sampleMonitor({
      id: "edge-tls",
      name: "Edge TLS",
      kind: "tls",
      expected_status: 0,
      timeout_ms: 0,
      interval_s: 0,
      failure_threshold: 0,
      recovery_threshold: 0,
      cert_warn_days: [30, 7],
      enabled: false,
    })
  );
  assert.equal(form.id, "edge-tls");
  assert.equal(form.name, "Edge TLS");
  assert.equal(form.kind, "tls");
  assert.equal(form.target, "");
  assert.equal(form.expectedStatus, "200");
  assert.equal(form.timeoutMs, "3000");
  assert.equal(form.intervalS, "60");
  assert.equal(form.failureThreshold, "3");
  assert.equal(form.recoveryThreshold, "1");
  assert.equal(form.certWarnDays, "30, 7");
  assert.equal(form.enabled, false);
});

test("formatAvailability24h formats valid ratios per locale and preserves null when unsampled", () => {
  assert.equal(formatAvailability24h(null, "en"), null);
  assert.equal(formatAvailability24h(undefined, "de"), null);
  assert.equal(formatAvailability24h(Number.NaN, "en"), null);
  assert.equal(formatAvailability24h(-0.01, "en"), null);
  assert.equal(formatAvailability24h(1.01, "en"), null);
  assert.equal(formatAvailability24h(1, "en"), "100%");
  assert.equal(formatAvailability24h(0, "en"), "0%");
  assert.equal(formatAvailability24h(0.985, "en"), "98.5%");
  assert.match(formatAvailability24h(0.985, "de") ?? "", /98,5/);
});

test("buildHealthExportWindow and buildHealthExportHref build target-free UTC RFC3339 queries", () => {
  assert.deepEqual(HEALTH_EXPORT_PRESETS, ["24h", "7d", "30d"]);
  const now = new Date("2026-12-16T12:00:00.000Z");

  const w24 = buildHealthExportWindow("24h", now);
  assert.equal(w24.from, "2026-12-15T12:00:00.000Z");
  assert.equal(w24.to, "2026-12-16T12:00:00.000Z");

  const w7 = buildHealthExportWindow("7d", now);
  assert.equal(w7.from, "2026-12-09T12:00:00.000Z");
  assert.equal(w7.to, "2026-12-16T12:00:00.000Z");

  const w30 = buildHealthExportWindow("30d", now);
  assert.equal(w30.from, "2026-11-16T12:00:00.000Z");
  assert.equal(w30.to, "2026-12-16T12:00:00.000Z");

  const csvHref = buildHealthExportHref("7d", "csv", now);
  const parsed = new URL(csvHref, "http://127.0.0.1:8090");
  assert.equal(parsed.pathname, "/api/v2/health/export");
  assert.equal(parsed.searchParams.get("from"), "2026-12-09T12:00:00.000Z");
  assert.equal(parsed.searchParams.get("to"), "2026-12-16T12:00:00.000Z");
  assert.equal(parsed.searchParams.get("format"), "csv");
  assert.equal(parsed.searchParams.has("target"), false);

  const jsonHref = buildHealthExportHref("24h", "json", now);
  assert.equal(new URL(jsonHref, "http://127.0.0.1:8090").searchParams.get("format"), "json");
});

test("health state, kind, error-class, and TLS expiry helpers map all contract variants", () => {
  assert.equal(healthStateKey("up"), "health.state_up");
  assert.equal(healthStateKey("down"), "health.state_down");
  assert.equal(healthStateKey("degraded"), "health.state_degraded");
  assert.equal(healthStateKey("unknown"), "health.state_unknown");
  assert.equal(healthStateKey(undefined), "health.state_unknown");

  assert.equal(healthKindKey("http"), "health.kind_http");
  assert.equal(healthKindKey("tcp"), "health.kind_tcp");
  assert.equal(healthKindKey("tls"), "health.kind_tls");

  assert.equal(healthErrorClassKey(""), null);
  assert.equal(healthErrorClassKey(undefined), null);
  assert.equal(healthErrorClassKey("dns"), "health.err_dns");
  assert.equal(healthErrorClassKey("connect"), "health.err_connect");
  assert.equal(healthErrorClassKey("timeout"), "health.err_timeout");
  assert.equal(healthErrorClassKey("tls"), "health.err_tls");
  assert.equal(healthErrorClassKey("status_mismatch"), "health.err_status_mismatch");
  assert.equal(healthErrorClassKey("blocked"), "health.err_blocked");
  assert.equal(healthErrorClassKey("invalid"), "health.err_invalid");
  assert.equal(healthErrorClassKey("other"), "health.err_other");
  assert.equal(healthErrorClassKey("unexpected_code"), "health.err_other");

  assert.equal(certExpiryWarning(sampleMonitor({ kind: "http" })), null);
  assert.equal(certExpiryWarning(sampleMonitor({ kind: "tls" })), null);
  assert.deepEqual(
    certExpiryWarning(
      sampleMonitor({
        kind: "tls",
        cert_warn_days: [14, 7, 3, 1],
        last_sample: {
          id: 1,
          monitor_id: "edge-tls",
          ts: "2026-12-16T10:05:00Z",
          state: "up",
          latency_ms: 14,
          http_status: 0,
          error_class: "",
          cert_days_left: 45,
        },
      })
    ),
    { daysLeft: 45, warnThreshold: null }
  );
  assert.deepEqual(
    certExpiryWarning(
      sampleMonitor({
        kind: "tls",
        cert_warn_days: [14, 7, 3, 1],
        last_sample: {
          id: 2,
          monitor_id: "edge-tls",
          ts: "2026-12-16T10:05:00Z",
          state: "up",
          latency_ms: 14,
          http_status: 0,
          error_class: "",
          cert_days_left: 5,
        },
      })
    ),
    { daysLeft: 5, warnThreshold: 7 }
  );
});
