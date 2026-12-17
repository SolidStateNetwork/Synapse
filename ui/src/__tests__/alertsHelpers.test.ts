import test from "node:test";
import assert from "node:assert/strict";
import type { AlertRule } from "../alertsApi.ts";
import {
  EMPTY_ALERT_RULE_FORM,
  EMPTY_ALERT_SILENCE_FORM,
  EMPTY_NTFY_CHANNEL_FORM,
  EMPTY_SMTP_CHANNEL_FORM,
  EMPTY_WEBHOOK_CHANNEL_FORM,
  alertChannelLabelKey,
  alertDeliveryErrorKey,
  alertDeliveryStatusKey,
  alertIncidentStateKey,
  alertRuleToForm,
  alertSeverityKey,
  badgeClassForAlertSeverity,
  badgeClassForBriefingSeverity,
  badgeClassForChannelConfigured,
  badgeClassForDeliveryStatus,
  badgeClassForIncidentState,
  buildAlertChannelPayload,
  buildAlertRulePayload,
  buildAlertSilencePayload,
  countOpenAlertIncidents,
  defaultSilenceWindow,
  formatSilenceMatcher,
  parseAlertEventTypes,
} from "../alertsHelpers.ts";

function sampleRule(overrides: Partial<AlertRule> = {}): AlertRule {
  return {
    id: "health-down-critical",
    name: "Health Probe Down",
    enabled: true,
    event_types: ["health.check.down", "health.check.recovered"],
    severities: ["critical", "warning"],
    entity_filter: "monitor:local-http",
    channels: ["webhook", "ntfy"],
    quiet_hours: { start: "22:00", end: "06:00", bypass_severities: ["critical"] },
    escalation: [{ step: 1, escalate_after_s: 300, channels: ["smtp"] }],
    created_at: "2026-12-17T10:00:00Z",
    updated_at: "2026-12-17T10:05:00Z",
    ...overrides,
  };
}

test("parseAlertEventTypes deduplicates dotted events and rejects empty, malformed, or alerts.* loop topics", () => {
  assert.deepEqual(
    parseAlertEventTypes(" health.check.down, backup.run.failed  health.check.down "),
    { ok: true, events: ["health.check.down", "backup.run.failed"] }
  );
  assert.deepEqual(parseAlertEventTypes("   "), { ok: false, errorKey: "alerts.err_invalid_events" });
  assert.deepEqual(parseAlertEventTypes("health.check.down, alerts.incident.opened"), {
    ok: false,
    errorKey: "alerts.err_self_event_forbidden",
  });
  assert.deepEqual(parseAlertEventTypes("InvalidEvent"), { ok: false, errorKey: "alerts.err_invalid_events" });
  assert.deepEqual(parseAlertEventTypes(`a.${"b".repeat(64)}`), { ok: false, errorKey: "alerts.err_invalid_events" });
  const tooMany = Array.from({ length: 33 }, (_, i) => `health.ev_${i}`).join(", ");
  assert.deepEqual(parseAlertEventTypes(tooMany), { ok: false, errorKey: "alerts.err_invalid_events" });
});

test("buildAlertRulePayload builds create and ID-omitted PATCH payloads and enforces client-side validation", () => {
  const created = buildAlertRulePayload(
    {
      ...EMPTY_ALERT_RULE_FORM,
      id: " disk-critical ",
      name: " Disk Full Alert ",
      enabled: true,
      eventTypes: "health.node.anomaly, backup.run.failed",
      severities: ["critical", "critical"],
      entityFilter: " node:edge-node-01 ",
      channels: ["webhook", "ntfy", "webhook"],
      quietHoursEnabled: true,
      quietStart: "23:00",
      quietEnd: "06:30",
      quietBypassCritical: true,
    },
    "create"
  );
  assert.equal(created.ok, true);
  if (created.ok) {
    assert.deepEqual(created.payload, {
      id: "disk-critical",
      name: "Disk Full Alert",
      enabled: true,
      event_types: ["health.node.anomaly", "backup.run.failed"],
      severities: ["critical"],
      entity_filter: "node:edge-node-01",
      channels: ["webhook", "ntfy"],
      quiet_hours: { start: "23:00", end: "06:30", bypass_severities: ["critical"] },
    });
  }

  const patched = buildAlertRulePayload(
    {
      ...EMPTY_ALERT_RULE_FORM,
      id: "disk-critical",
      name: "Renamed Rule",
      enabled: false,
      eventTypes: "health.check.down",
      severities: [],
      entityFilter: "local-http",
      channels: ["smtp"],
      quietHoursEnabled: false,
    },
    "edit"
  );
  assert.equal(patched.ok, true);
  if (patched.ok) {
    assert.equal("id" in patched.payload, false);
    assert.equal(patched.payload.name, "Renamed Rule");
    assert.equal(patched.payload.enabled, false);
    assert.equal(patched.payload.quiet_hours, null);
    assert.equal(patched.payload.entity_filter, "local-http");
  }

  const quietNoBypass = buildAlertRulePayload(
    {
      ...EMPTY_ALERT_RULE_FORM,
      id: "quiet-rule",
      name: "Quiet Rule",
      eventTypes: "health.check.down",
      quietHoursEnabled: true,
      quietStart: "01:00",
      quietEnd: "05:00",
      quietBypassCritical: false,
    },
    "create"
  );
  assert.equal(quietNoBypass.ok, true);
  if (quietNoBypass.ok) {
    assert.deepEqual(quietNoBypass.payload.quiet_hours, { start: "01:00", end: "05:00" });
  }

  const createNoQuiet = buildAlertRulePayload(
    { ...EMPTY_ALERT_RULE_FORM, id: "plain-rule", name: "Plain Rule", eventTypes: "health.check.down", quietHoursEnabled: false },
    "create"
  );
  assert.equal(createNoQuiet.ok, true);
  if (createNoQuiet.ok) assert.equal("quiet_hours" in createNoQuiet.payload, false);

  assert.deepEqual(buildAlertRulePayload({ ...EMPTY_ALERT_RULE_FORM, id: "BAD_ID", name: "X" }, "create"), {
    ok: false,
    errorKey: "alerts.err_invalid_id",
  });
  assert.deepEqual(buildAlertRulePayload({ ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "   " }, "create"), {
    ok: false,
    errorKey: "alerts.err_invalid_name",
  });
  assert.deepEqual(buildAlertRulePayload({ ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "x".repeat(81) }, "create"), {
    ok: false,
    errorKey: "alerts.err_invalid_name",
  });
  assert.deepEqual(
    buildAlertRulePayload({ ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "Loop", eventTypes: "alerts.notification.queued" }, "create"),
    { ok: false, errorKey: "alerts.err_self_event_forbidden" }
  );
  assert.deepEqual(
    buildAlertRulePayload({ ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "Bad", eventTypes: "health.check.down", entityFilter: "unknown:foo" }, "create"),
    { ok: false, errorKey: "alerts.err_invalid_entity_filter" }
  );
  assert.deepEqual(
    buildAlertRulePayload({ ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "Bad", eventTypes: "health.check.down", entityFilter: "-bad!" }, "create"),
    { ok: false, errorKey: "alerts.err_invalid_entity_filter" }
  );
  assert.deepEqual(
    buildAlertRulePayload(
      { ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "Quiet", eventTypes: "health.check.down", quietHoursEnabled: true, quietStart: "22:00", quietEnd: "22:00" },
      "create"
    ),
    { ok: false, errorKey: "alerts.err_invalid_quiet_hours" }
  );
  assert.deepEqual(
    buildAlertRulePayload(
      { ...EMPTY_ALERT_RULE_FORM, id: "good-id", name: "Quiet", eventTypes: "health.check.down", quietHoursEnabled: true, quietStart: "25:00", quietEnd: "06:00" },
      "create"
    ),
    { ok: false, errorKey: "alerts.err_invalid_quiet_hours" }
  );
});

test("alertRuleToForm maps existing rules with and without quiet hours cleanly", () => {
  const withQuiet = alertRuleToForm(sampleRule());
  assert.equal(withQuiet.id, "health-down-critical");
  assert.equal(withQuiet.quietHoursEnabled, true);
  assert.equal(withQuiet.quietStart, "22:00");
  assert.equal(withQuiet.quietEnd, "06:00");
  assert.equal(withQuiet.quietBypassCritical, true);
  assert.equal(withQuiet.eventTypes, "health.check.down, health.check.recovered");

  const withoutQuiet = alertRuleToForm(sampleRule({ quiet_hours: undefined }));
  assert.equal(withoutQuiet.quietHoursEnabled, false);
  assert.equal(withoutQuiet.quietStart, "22:00");
  assert.equal(withoutQuiet.quietEnd, "07:00");
  assert.equal(withoutQuiet.quietBypassCritical, true);
});

test("defaultSilenceWindow and buildAlertSilencePayload validate starts_at < ends_at, matchers, and alerts.* loop rejection", () => {
  const win = defaultSilenceWindow(new Date("2026-12-17T12:00:00.000Z"));
  assert.equal(win.startsAt, "2026-12-17T12:00:00.000Z");
  assert.equal(win.endsAt, "2026-12-17T14:00:00.000Z");

  const valid = buildAlertSilencePayload({
    ...EMPTY_ALERT_SILENCE_FORM,
    id: " maint-edge-01 ",
    reason: " Planned kernel reboot ",
    startsAt: "2026-12-17T12:00:00Z",
    endsAt: "2026-12-17T13:30:00Z",
    ruleId: "health-down-critical",
    eventType: "health.check.down",
    nodeId: "edge-node-01",
    monitorId: "local-http",
    severity: "warning",
  });
  assert.equal(valid.ok, true);
  if (valid.ok) {
    assert.deepEqual(valid.payload, {
      id: "maint-edge-01",
      reason: "Planned kernel reboot",
      starts_at: "2026-12-17T12:00:00.000Z",
      ends_at: "2026-12-17T13:30:00.000Z",
      matcher: {
        rule_id: "health-down-critical",
        event_type: "health.check.down",
        node_id: "edge-node-01",
        monitor_id: "local-http",
        severity: "warning",
      },
    });
  }

  assert.deepEqual(buildAlertSilencePayload({ ...EMPTY_ALERT_SILENCE_FORM, id: "x" }), {
    ok: false,
    errorKey: "alerts.err_invalid_id",
  });
  assert.deepEqual(buildAlertSilencePayload({ ...EMPTY_ALERT_SILENCE_FORM, id: "maint-01", reason: "  " }), {
    ok: false,
    errorKey: "alerts.err_invalid_reason",
  });
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Reversed",
      startsAt: "2026-12-17T14:00:00Z",
      endsAt: "2026-12-17T14:00:00Z",
      nodeId: "edge-01",
    }),
    { ok: false, errorKey: "alerts.err_invalid_window" }
  );
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Bad date",
      startsAt: "not-a-date",
      endsAt: "2026-12-17T14:00:00Z",
      nodeId: "edge-01",
    }),
    { ok: false, errorKey: "alerts.err_invalid_window" }
  );
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Empty matcher",
      startsAt: "2026-12-17T12:00:00Z",
      endsAt: "2026-12-17T14:00:00Z",
    }),
    { ok: false, errorKey: "alerts.err_empty_matcher" }
  );
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Loop",
      startsAt: "2026-12-17T12:00:00Z",
      endsAt: "2026-12-17T14:00:00Z",
      eventType: "alerts.incident.opened",
    }),
    { ok: false, errorKey: "alerts.err_self_event_forbidden" }
  );
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Bad event",
      startsAt: "2026-12-17T12:00:00Z",
      endsAt: "2026-12-17T14:00:00Z",
      eventType: "bad_event",
    }),
    { ok: false, errorKey: "alerts.err_invalid_events" }
  );
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Bad rule",
      startsAt: "2026-12-17T12:00:00Z",
      endsAt: "2026-12-17T14:00:00Z",
      ruleId: "BAD",
    }),
    { ok: false, errorKey: "alerts.err_invalid_id" }
  );
  assert.deepEqual(
    buildAlertSilencePayload({
      ...EMPTY_ALERT_SILENCE_FORM,
      id: "maint-01",
      reason: "Bad node",
      startsAt: "2026-12-17T12:00:00Z",
      endsAt: "2026-12-17T14:00:00Z",
      nodeId: "bad:slug",
    }),
    { ok: false, errorKey: "alerts.err_invalid_entity_filter" }
  );
});

test("buildAlertChannelPayload enforces write-only non-empty targets and omits empty optional credentials", () => {
  assert.deepEqual(buildAlertChannelPayload("ntfy", EMPTY_NTFY_CHANNEL_FORM), { ok: false, errorKey: "alerts.err_channel_required" });
  assert.deepEqual(buildAlertChannelPayload("webhook", EMPTY_WEBHOOK_CHANNEL_FORM), { ok: false, errorKey: "alerts.err_channel_required" });
  assert.deepEqual(buildAlertChannelPayload("smtp", EMPTY_SMTP_CHANNEL_FORM), { ok: false, errorKey: "alerts.err_channel_required" });
  assert.deepEqual(buildAlertChannelPayload("ntfy", { ...EMPTY_NTFY_CHANNEL_FORM, url: "https://ntfy.example.com", timeoutMs: "abc" }), {
    ok: false,
    errorKey: "alerts.err_channel_required",
  });

  const ntfyMinimal = buildAlertChannelPayload("ntfy", {
    url: " https://ntfy.example.com/ops-alerts ",
    topic: "  ",
    bearerToken: "   ",
    timeoutMs: "3000",
  });
  assert.equal(ntfyMinimal.ok, true);
  if (ntfyMinimal.ok) {
    assert.deepEqual(ntfyMinimal.payload, { url: "https://ntfy.example.com/ops-alerts", timeout_ms: 3000 });
    assert.equal("bearer_token" in ntfyMinimal.payload, false);
    assert.equal("topic" in ntfyMinimal.payload, false);
  }

  const ntfyFull = buildAlertChannelPayload("ntfy", {
    url: "https://ntfy.example.com",
    topic: "synapse-ops",
    bearerToken: "tk_example_token",
    timeoutMs: "4500",
  });
  assert.equal(ntfyFull.ok, true);
  if (ntfyFull.ok) {
    assert.deepEqual(ntfyFull.payload, {
      url: "https://ntfy.example.com",
      topic: "synapse-ops",
      bearer_token: "tk_example_token",
      timeout_ms: 4500,
    });
  }
  assert.deepEqual(
    buildAlertChannelPayload("ntfy", { url: "ftp://ntfy.example.com", topic: "", bearerToken: "", timeoutMs: "3000" }),
    { ok: false, errorKey: "alerts.err_channel_required" }
  );
  assert.deepEqual(
    buildAlertChannelPayload("ntfy", { url: "https://ntfy.example.com", topic: "", bearerToken: "bad space", timeoutMs: "3000" }),
    { ok: false, errorKey: "alerts.err_channel_required" }
  );
  assert.deepEqual(
    buildAlertChannelPayload("ntfy", { url: "https://ntfy.example.com", topic: "", bearerToken: "", timeoutMs: "500" }),
    { ok: false, errorKey: "alerts.err_channel_required" }
  );

  const hookUnsigned = buildAlertChannelPayload("webhook", { url: " http://127.0.0.1:9090/hook ", signingSecret: "   ", timeoutMs: "2000" });
  assert.equal(hookUnsigned.ok, true);
  if (hookUnsigned.ok) {
    assert.deepEqual(hookUnsigned.payload, { url: "http://127.0.0.1:9090/hook", timeout_ms: 2000 });
    assert.equal("signing_secret" in hookUnsigned.payload, false);
  }

  const hookSigned = buildAlertChannelPayload("webhook", { url: "http://127.0.0.1:9090/hook", signingSecret: "whsec-clean-test", timeoutMs: "2500" });
  assert.equal(hookSigned.ok, true);
  if (hookSigned.ok) assert.equal(hookSigned.payload.signing_secret, "whsec-clean-test");

  assert.deepEqual(
    buildAlertChannelPayload("smtp", { ...EMPTY_SMTP_CHANNEL_FORM, host: "mail.example.com", port: "587", from: "a@example.com", to: "b@example.com", username: "mailer", password: "" }),
    { ok: false, errorKey: "alerts.err_smtp_auth_pair" }
  );
  assert.deepEqual(
    buildAlertChannelPayload("smtp", { ...EMPTY_SMTP_CHANNEL_FORM, host: "mail.example.com", port: "abc", from: "a@example.com", to: "b@example.com" }),
    { ok: false, errorKey: "alerts.err_channel_required" }
  );
  assert.deepEqual(
    buildAlertChannelPayload("smtp", { ...EMPTY_SMTP_CHANNEL_FORM, host: "mail.example.com", port: "70000", from: "a@example.com", to: "b@example.com" }),
    { ok: false, errorKey: "alerts.err_channel_required" }
  );

  const smtpRelay = buildAlertChannelPayload("smtp", {
    ...EMPTY_SMTP_CHANNEL_FORM,
    host: " mail.example.com ",
    port: "587",
    implicitTls: false,
    username: "  ",
    password: "",
    from: " alerts@example.com ",
    to: " ops@example.com, oncall@example.com , ops@example.com ",
    subject: " ",
    timeoutMs: "5000",
  });
  assert.equal(smtpRelay.ok, true);
  if (smtpRelay.ok) {
    assert.deepEqual(smtpRelay.payload, {
      host: "mail.example.com",
      port: 587,
      implicit_tls: false,
      from: "alerts@example.com",
      to: ["ops@example.com", "oncall@example.com"],
      timeout_ms: 5000,
    });
    assert.equal("username" in smtpRelay.payload, false);
    assert.equal("password" in smtpRelay.payload, false);
    assert.equal("subject" in smtpRelay.payload, false);
  }

  const smtpAuthed = buildAlertChannelPayload("smtp", {
    ...EMPTY_SMTP_CHANNEL_FORM,
    host: "mail.example.com",
    port: "465",
    implicitTls: true,
    username: "alert-bot",
    password: "example-smtp-password",
    from: "alerts@example.com",
    to: "ops@example.com",
    subject: "[Synapse]",
    timeoutMs: "4000",
  });
  assert.equal(smtpAuthed.ok, true);
  if (smtpAuthed.ok) {
    assert.equal(smtpAuthed.payload.username, "alert-bot");
    assert.equal(smtpAuthed.payload.password, "example-smtp-password");
    assert.equal(smtpAuthed.payload.subject, "[Synapse]");
    assert.equal(smtpAuthed.payload.implicit_tls, true);
  }
});

test("badge, translation key, matcher formatting, and open-incident counting cover all Alerts contract variants", () => {
  assert.equal(badgeClassForAlertSeverity("critical"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForAlertSeverity("warning"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForAlertSeverity("info"), "syn-badge");
  assert.equal(badgeClassForAlertSeverity("other"), "syn-badge");

  assert.equal(badgeClassForBriefingSeverity("ok"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForBriefingSeverity("warning"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForBriefingSeverity("critical"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForBriefingSeverity("other"), "syn-badge");

  assert.equal(badgeClassForIncidentState("open"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForIncidentState("acknowledged"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForIncidentState("resolved"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForIncidentState("other"), "syn-badge");

  assert.equal(badgeClassForDeliveryStatus("delivered"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForDeliveryStatus("queued"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForDeliveryStatus("failed"), "syn-badge syn-badge-err");
  assert.equal(badgeClassForDeliveryStatus("other"), "syn-badge");

  assert.equal(badgeClassForChannelConfigured(true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForChannelConfigured(false), "syn-badge");

  assert.equal(alertSeverityKey("critical"), "alerts.severity_critical");
  assert.equal(alertSeverityKey("warning"), "alerts.severity_warning");
  assert.equal(alertSeverityKey("info"), "alerts.severity_info");
  assert.equal(alertSeverityKey("ok"), "alerts.briefing_severity_ok");
  assert.equal(alertSeverityKey("unknown"), "alerts.severity_info");

  assert.equal(alertIncidentStateKey("open"), "alerts.state_open");
  assert.equal(alertIncidentStateKey("acknowledged"), "alerts.state_acknowledged");
  assert.equal(alertIncidentStateKey("resolved"), "alerts.state_resolved");
  assert.equal(alertIncidentStateKey("unknown"), "alerts.state_open");

  assert.equal(alertDeliveryStatusKey("delivered"), "alerts.delivery_delivered");
  assert.equal(alertDeliveryStatusKey("queued"), "alerts.delivery_queued");
  assert.equal(alertDeliveryStatusKey("failed"), "alerts.delivery_failed");
  assert.equal(alertDeliveryStatusKey("unknown"), "alerts.delivery_failed");

  assert.equal(alertChannelLabelKey("ntfy"), "alerts.channel_ntfy");
  assert.equal(alertChannelLabelKey("webhook"), "alerts.channel_webhook");
  assert.equal(alertChannelLabelKey("smtp"), "alerts.channel_smtp");

  assert.equal(alertDeliveryErrorKey(""), null);
  assert.equal(alertDeliveryErrorKey(undefined), null);
  assert.equal(alertDeliveryErrorKey("invalid_target"), "alerts.derr_invalid_target");
  assert.equal(alertDeliveryErrorKey("blocked_address"), "alerts.derr_blocked_address");
  assert.equal(alertDeliveryErrorKey("timeout"), "alerts.derr_timeout");
  assert.equal(alertDeliveryErrorKey("dns"), "alerts.derr_dns");
  assert.equal(alertDeliveryErrorKey("tls"), "alerts.derr_tls");
  assert.equal(alertDeliveryErrorKey("http_error"), "alerts.derr_http_error");
  assert.equal(alertDeliveryErrorKey("smtp_error"), "alerts.derr_smtp_error");
  assert.equal(alertDeliveryErrorKey("not_configured"), "alerts.derr_not_configured");
  assert.equal(alertDeliveryErrorKey("module_unavailable"), "alerts.derr_module_unavailable");
  assert.equal(alertDeliveryErrorKey("secret_error"), "alerts.derr_secret_error");
  assert.equal(alertDeliveryErrorKey("unexpected"), "alerts.derr_other");

  assert.equal(
    formatSilenceMatcher({
      rule_id: "r1",
      event_type: "health.check.down",
      entity_id: "e1",
      monitor_id: "m1",
      node_id: "n1",
      severity: "critical",
      tags: ["prod", "edge"],
    }),
    "rule=r1 · event=health.check.down · entity=e1 · monitor=m1 · node=n1 · severity=critical · tags=prod,edge"
  );
  assert.equal(formatSilenceMatcher({}), "—");

  const baseInc = {
    dedup_key: "r1:health.check.down:m1",
    rule_id: "r1",
    event_type: "health.check.down",
    entity_id: "m1",
    step: 0,
    summary: "Down",
    opened_at: "2026-12-17T10:00:00Z",
    updated_at: "2026-12-17T10:00:00Z",
  };
  assert.equal(
    countOpenAlertIncidents([
      { ...baseInc, id: 1, severity: "critical", state: "open" },
      { ...baseInc, id: 2, severity: "warning", state: "acknowledged" },
      { ...baseInc, id: 3, severity: "info", state: "resolved" },
    ]),
    1
  );
});
