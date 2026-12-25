import test from "node:test";
import assert from "node:assert/strict";
import { ApiV2Error } from "../api.ts";
import { de } from "../i18n/de.ts";
import { en } from "../i18n/en.ts";
import {
  CORE_WEB_LOCALE_STORAGE_KEY,
  DEFAULT_LOCALE,
  UI_LANG_STORAGE_KEY,
  extractPlaceholders,
  formatDateTime,
  formatNumber,
  localizeApiError,
  readStoredLocale,
  translate,
  writeStoredLocale,
} from "../i18n/runtime.ts";

class MemoryStorage {
  private readonly data = new Map<string, string>();

  getItem(key: string): string | null {
    return this.data.get(key) ?? null;
  }

  setItem(key: string, value: string): void {
    this.data.set(key, value);
  }
}

test("(a) de and en catalogs have identical key sets and matching {placeholder} tokens", () => {
  const enKeys = Object.keys(en).sort();
  const deKeys = Object.keys(de).sort();
  assert.ok(enKeys.length >= 45, `expected comprehensive UI catalog, found ${enKeys.length} keys`);
  assert.deepEqual(deKeys, enKeys, "de and en key sets must match 1:1");

  for (const key of enKeys) {
    const k = key as keyof typeof en;
    const enPlaceholders = extractPlaceholders(en[k]);
    const dePlaceholders = extractPlaceholders(de[k]);
    assert.deepEqual(
      dePlaceholders,
      enPlaceholders,
      `placeholder mismatch for key '${key}': de=${JSON.stringify(dePlaceholders)} vs en=${JSON.stringify(enPlaceholders)}`
    );
  }
});

test("(b) de catalog uses informal 'du/dein' and contains zero formal 'Sie/Ihr/Ihnen' salutations", () => {
  const formalSalutationRe = /\b(?:Sie|Ihr|Ihre|Ihrem|Ihren|Ihrer|Ihres|Ihnen)\b/;
  let informalHits = 0;

  for (const [key, value] of Object.entries(de)) {
    assert.equal(
      formalSalutationRe.test(value),
      false,
      `formal German salutation prohibited in de['${key}']: "${value}"`
    );
    if (/\b(?:du|dein|deine|deinem|deinen|deiner|deines|dich|dir)\b/i.test(value)) {
      informalHits++;
    }
  }
  assert.ok(informalHits >= 4, "expected informal 'du/dein/dich' forms across German catalog");
});

test("(c) neither en nor de contains empty or whitespace-only values", () => {
  for (const [key, value] of Object.entries(en)) {
    assert.ok(value.trim().length > 0, `en['${key}'] must not be empty`);
  }
  for (const [key, value] of Object.entries(de)) {
    assert.ok(value.trim().length > 0, `de['${key}'] must not be empty`);
  }
});

test("(d) translate substitutes {name} parameters and visibly falls back to the key when unknown", () => {
  assert.equal(
    translate("de", "modules.registered_count", { count: "3" }),
    "3 registriert"
  );
  assert.equal(
    translate("en", "modules.registered_count", { count: 3 }),
    "3 registered"
  );
  const unknownKey = "nonexistent.catalog.key";
  assert.equal(translate("de", unknownKey), unknownKey);
  assert.equal(translate("en", unknownKey), unknownKey);
});

test("(e) readStoredLocale and writeStoredLocale persist to synapse_ui_lang with default 'de'", () => {
  const storage = new MemoryStorage();
  assert.equal(DEFAULT_LOCALE, "de");
  assert.equal(UI_LANG_STORAGE_KEY, "synapse_ui_lang");
  assert.equal(readStoredLocale(storage), "de");

  writeStoredLocale(storage, "en");
  assert.equal(storage.getItem(UI_LANG_STORAGE_KEY), "en");
  assert.equal(storage.getItem(CORE_WEB_LOCALE_STORAGE_KEY), "en");
  assert.equal(readStoredLocale(storage), "en");

  // Invalid stored value falls back safely to default "de".
  storage.setItem(UI_LANG_STORAGE_KEY, "fr");
  storage.setItem(CORE_WEB_LOCALE_STORAGE_KEY, "fr");
  assert.equal(readStoredLocale(storage), "de");

  // Missing storage (SSR / pre-mount) returns default "de" without throwing.
  assert.equal(readStoredLocale(null), "de");
});

test("localizeApiError maps 401, 403, 429, and network failures to catalog copy while keeping other /api/v2 errors intact", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  assert.equal(
    localizeApiError(new ApiV2Error("authentication required", { status: 401 }), tDe),
    de["error.http_401"]
  );
  assert.equal(
    localizeApiError(new ApiV2Error("insufficient role permissions", { status: 403 }), tEn),
    en["error.http_403"]
  );
  assert.equal(
    localizeApiError(new ApiV2Error("too many failed login attempts", { status: 429 }), tDe),
    de["error.http_429"]
  );
  assert.equal(
    localizeApiError(
      new ApiV2Error("Failed to fetch", { status: 0, isNetworkError: true }),
      tDe
    ),
    de["error.network"]
  );

  // Domain/validation server messages (e.g. 400, 404, 409, 502) stay untouched in English.
  assert.equal(
    localizeApiError(
      new ApiV2Error("auth: username must match [a-zA-Z0-9._-]{3,64}", {
        status: 400,
        serverError: "auth: username must match [a-zA-Z0-9._-]{3,64}",
      }),
      tDe
    ),
    "auth: username must match [a-zA-Z0-9._-]{3,64}"
  );
});

test("formatNumber and formatDateTime format values with Intl using the active locale", () => {
  const numDe = formatNumber(12345, "de");
  const numEn = formatNumber(12345, "en");
  assert.ok(numDe.includes("12") && numDe.includes("345"));
  assert.ok(numEn.includes("12,345"));
  assert.notEqual(numDe, numEn);

  const iso = "2026-12-11T08:30:00Z";
  const dateDe = formatDateTime(iso, "de");
  const dateEn = formatDateTime(iso, "en");
  assert.ok(dateDe.length > 0 && dateEn.length > 0);
  assert.notEqual(dateDe, dateEn);
  assert.equal(formatDateTime("not-a-valid-date", "de"), "not-a-valid-date");
});

test("P3a widgets/status catalog: shadow-mode copy, module-not-running localization, and full state coverage", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const state of ["unknown", "online", "offline", "degraded"]) {
    assert.ok(`widgets.state_${state}` in en, `missing widgets.state_${state}`);
  }
  for (const state of ["operational", "degraded", "partial_outage", "major_outage", "maintenance", "unknown"]) {
    assert.ok(`status.state_${state}` in en, `missing status.state_${state}`);
  }
  assert.match(en["status.shadow_banner"], /not authoritative/);
  assert.match(de["status.shadow_banner"], /nicht autoritativ/);
  assert.match(de["status.shadow_banner"], /Uptime Kuma/);

  const moduleDown = new ApiV2Error("widgets module not running", {
    status: 503,
    serverError: "widgets module not running",
  });
  assert.equal(localizeApiError(moduleDown, tDe), de["error.module_not_running"]);
  assert.equal(localizeApiError(moduleDown, tEn), en["error.module_not_running"]);

  // Other 503 messages (e.g. unconfigured services) stay untouched.
  assert.equal(
    localizeApiError(
      new ApiV2Error("status service is not configured", {
        status: 503,
        serverError: "status service is not configured",
      }),
      tDe
    ),
    "status service is not configured"
  );
  assert.equal(translate("de", "widgets.latency", { ms: 12 }), "Latenz: 12 ms");
});

test("P3b health catalog: shadow-mode copy, probe states, error classes, and 503 module-unavailable localization", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  assert.ok("tabs.health" in en && "tabs.health" in de);
  for (const state of ["up", "down", "degraded", "unknown"]) {
    assert.ok(`health.state_${state}` in en, `missing health.state_${state}`);
  }
  for (const kind of ["http", "tcp", "tls"]) {
    assert.ok(`health.kind_${kind}` in en, `missing health.kind_${kind}`);
  }
  for (const cls of ["dns", "connect", "timeout", "tls", "status_mismatch", "blocked", "invalid", "other"]) {
    assert.ok(`health.err_${cls}` in en, `missing health.err_${cls}`);
  }
  assert.match(en["health.shadow_banner"], /Uptime Kuma/);
  assert.match(en["health.shadow_banner"], /Beszel/);
  assert.match(de["health.shadow_banner"], /Uptime Kuma/);
  assert.match(de["health.shadow_banner"], /Beszel/);

  const healthDown = new ApiV2Error("health module unavailable", {
    status: 503,
    serverError: "health module unavailable",
  });
  assert.equal(localizeApiError(healthDown, tDe), de["error.module_not_running"]);
  assert.equal(localizeApiError(healthDown, tEn), en["error.module_not_running"]);
});

test("P3b Slice 3b host telemetry catalog: bilingual health.hosts_* keys and placeholder interpolation", () => {
  const requiredKeys = [
    "health.hosts_title",
    "health.hosts_subtitle",
    "health.hosts_count_badge",
    "health.hosts_region_label",
    "health.hosts_loading",
    "health.hosts_error",
    "health.hosts_empty",
    "health.hosts_col_node",
    "health.hosts_col_status",
    "health.hosts_col_cpu",
    "health.hosts_col_ram",
    "health.hosts_col_disk",
    "health.hosts_col_services",
    "health.hosts_col_containers",
    "health.hosts_col_arch",
    "health.hosts_col_snapshot",
    "health.hosts_col_actions",
    "health.hosts_status_online",
    "health.hosts_status_offline",
    "health.hosts_action_history",
    "health.hosts_history_title",
    "health.hosts_history_subtitle",
    "health.hosts_history_region_label",
    "health.hosts_history_close",
    "health.hosts_history_loading",
    "health.hosts_history_empty",
    "health.hosts_history_error",
  ];
  for (const key of requiredKeys) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  assert.match(en["health.hosts_empty"], /core-gateway/);
  assert.match(de["health.hosts_empty"], /core-gateway/);
  assert.equal(
    translate("en", "health.hosts_history_title", { node: "edge-node-01" }),
    "Host Metrics History — edge-node-01"
  );
  assert.equal(
    translate("de", "health.hosts_history_title", { node: "edge-node-01" }),
    "Metrik-Verlauf — edge-node-01"
  );
});

test("P4 Slice 1d alerts catalog: bilingual alerts.* keys, shadow copy, and 503 alerts-module-unavailable localization", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const key of [
    "tabs.alerts",
    "alerts.title",
    "alerts.shadow_banner",
    "alerts.module_unavailable",
    "alerts.operator_hint",
    "alerts.incidents_title",
    "alerts.rules_title",
    "alerts.silences_title",
    "alerts.channels_title",
    "alerts.deliveries_title",
    "alerts.briefings_title",
    "alerts.action_ack",
    "alerts.generate_briefing",
    "alerts.rule_form_create_title",
    "alerts.rule_form_edit_title",
    "alerts.silence_form_title",
    "alerts.channel_form_title",
  ]) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  assert.match(en["alerts.shadow_banner"], /ntfy/);
  assert.match(en["alerts.shadow_banner"], /Postfix/);
  assert.match(de["alerts.shadow_banner"], /ntfy/);
  assert.match(de["alerts.shadow_banner"], /Postfix/);

  const alertsDown = new ApiV2Error("alerts module unavailable", {
    status: 503,
    serverError: "alerts module unavailable",
  });
  assert.equal(localizeApiError(alertsDown, tDe), de["error.module_not_running"]);
  assert.equal(localizeApiError(alertsDown, tEn), en["error.module_not_running"]);
});

test("P4 Slice 2c logs catalog: bilingual logs.* keys, shadow Dozzle/Loki copy, and 503 logs-module-unavailable localization", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const key of [
    "tabs.logs",
    "logs.title",
    "logs.shadow_banner",
    "logs.module_unavailable",
    "logs.operator_hint",
    "logs.explorer_title",
    "logs.burst_title",
    "logs.queries_title",
    "logs.bookmarks_title",
    "logs.query_submit",
    "logs.query_load_more",
    "logs.burst_submit",
    "logs.action_load_query",
    "logs.action_jump_bookmark",
    "logs.action_bookmark_ts",
    "logs.query_form_create_title",
    "logs.query_form_edit_title",
    "logs.bookmark_form_title",
  ]) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  assert.equal(en["tabs.logs"], "Logs");
  assert.equal(de["tabs.logs"], "Logs");
  assert.match(en["logs.shadow_banner"], /Dozzle/);
  assert.match(en["logs.shadow_banner"], /Loki/);
  assert.match(de["logs.shadow_banner"], /Dozzle/);
  assert.match(de["logs.shadow_banner"], /Loki/);

  const logsDown = new ApiV2Error("logs module unavailable", {
    status: 503,
    serverError: "logs module unavailable",
  });
  assert.equal(localizeApiError(logsDown, tDe), de["error.module_not_running"]);
  assert.equal(localizeApiError(logsDown, tEn), en["error.module_not_running"]);
});

test("P5 Slice 3 AI catalog: bilingual ai.* keys, shadow copy, and 503/429 localization", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const key of [
    "tabs.ai",
    "ai.title",
    "ai.shadow_banner",
    "ai.module_unavailable",
    "ai.operator_hint",
    "ai.chat_title",
    "ai.providers_title",
    "ai.budgets_title",
    "ai.usage_title",
    "ai.mcp_title",
    "ai.err_budget_exceeded",
    "ai.err_rate_limited",
  ]) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  assert.match(en["ai.shadow_banner"], /shadow/i);
  assert.match(de["ai.shadow_banner"], /Shadow/i);
  assert.match(en["ai.shadow_banner"], /\/api\/orchestrator/);
  assert.match(de["ai.shadow_banner"], /\/api\/orchestrator/);

  const aiDown = new ApiV2Error("ai module unavailable", {
    status: 503,
    serverError: "ai module unavailable",
  });
  assert.equal(localizeApiError(aiDown, tDe), de["error.module_not_running"]);
  assert.equal(localizeApiError(aiDown, tEn), en["error.module_not_running"]);

  const budgetHit = new ApiV2Error("ai daily budget exceeded", {
    status: 429,
    serverError: "ai daily budget exceeded",
  });
  assert.equal(localizeApiError(budgetHit, tDe), de["ai.err_budget_exceeded"]);
  assert.equal(localizeApiError(budgetHit, tEn), en["ai.err_budget_exceeded"]);

  const rateHit = new ApiV2Error("ai rate limit exceeded", {
    status: 429,
    serverError: "ai rate limit exceeded",
  });
  assert.equal(localizeApiError(rateHit, tDe), de["ai.err_rate_limited"]);
  assert.equal(localizeApiError(rateHit, tEn), en["ai.err_rate_limited"]);
});

test("P6 Slice 1d Backups catalog: bilingual backups.* keys, ADR-018/PBS shadow copy, and 503/413 localization", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const key of [
    "tabs.backups",
    "backups.title",
    "backups.shadow_banner",
    "backups.module_unavailable",
    "backups.operator_hint",
    "backups.policies_title",
    "backups.runs_title",
    "backups.pbs_title",
    "backups.drills_title",
    "backups.err_archive_too_large",
  ]) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  assert.match(en["backups.shadow_banner"], /ADR-018/);
  assert.match(de["backups.shadow_banner"], /ADR-018/);
  assert.match(en["backups.shadow_banner"], /Proxmox Backup Server/);
  assert.match(de["backups.shadow_banner"], /Proxmox Backup Server/);

  const backupDown = new ApiV2Error("backup module unavailable", {
    status: 503,
    serverError: "backup module unavailable",
  });
  assert.equal(localizeApiError(backupDown, tDe), de["error.module_not_running"]);
  assert.equal(localizeApiError(backupDown, tEn), en["error.module_not_running"]);

  const tooLarge = new ApiV2Error("backup archive exceeds size limit", {
    status: 413,
    serverError: "backup archive exceeds size limit",
  });
  assert.equal(localizeApiError(tooLarge, tDe), de["backups.err_archive_too_large"]);
  assert.equal(localizeApiError(tooLarge, tEn), en["backups.err_archive_too_large"]);
});

test("P6 Slice 2d Panic catalog: bilingual panic.* keys, shadow copy, and exact error localization (422 never 401)", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const key of [
    "tabs.panic",
    "panic.title",
    "panic.shadow_banner",
    "panic.module_unavailable",
    "panic.operator_hint",
    "panic.states_title",
    "panic.actions_title",
    "panic.drills_title",
    "panic.verifications_title",
    "panic.confirm_transition_title",
    "panic.confirm_transition_body",
  ]) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  for (const token of [/ADR-018/, /ADR-032/, /R3/, /R4/, /synapse panic/]) {
    assert.match(en["panic.shadow_banner"], token);
    assert.match(de["panic.shadow_banner"], token);
  }
  // Confirm modal body must never interpolate TOTP code.
  assert.equal(extractPlaceholders(en["panic.confirm_transition_body"]).includes("code"), false);

  const cases: Array<[number, string, keyof typeof en]> = [
    [422, "invalid break-glass TOTP code", "panic.err_totp_invalid_code"],
    [409, "replayed break-glass TOTP code", "panic.err_totp_replayed"],
    [409, "break-glass TOTP not configured", "panic.err_totp_not_configured"],
    [409, "pending break-glass TOTP enrollment not found", "panic.err_totp_pending_not_found"],
    [429, "break-glass TOTP rate limit exceeded", "panic.err_totp_rate_limited"],
    [413, "break-glass bundle exceeds size limit", "panic.err_bundle_too_large"],
    [400, "protected break-glass port cannot be shielded", "panic.err_protected_port"],
    [400, "break-glass TOTP code required", "panic.err_totp_required"],
    [503, "panic module unavailable", "error.module_not_running"],
  ];
  for (const [status, serverError, expectedKey] of cases) {
    const err = new ApiV2Error(serverError, { status, serverError });
    assert.equal(localizeApiError(err, tDe), de[expectedKey], `de ${status} ${serverError}`);
    assert.equal(localizeApiError(err, tEn), en[expectedKey], `en ${status} ${serverError}`);
    if (status === 422) {
      assert.notEqual(localizeApiError(err, tEn), en["error.http_401"]);
      assert.notEqual(localizeApiError(err, tDe), de["error.http_401"]);
    }
  }
});

test("P7 Slice 1d Stacks catalog: bilingual stacks.* keys, shadow copy, and exact error localization (422 never 401)", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);

  for (const key of [
    "tabs.stacks",
    "stacks.title",
    "stacks.shadow_banner",
    "stacks.module_unavailable",
    "stacks.docker_unavailable",
    "stacks.operator_hint",
    "stacks.defs_title",
    "stacks.revs_title",
    "stacks.deps_title",
    "stacks.confirm_remove_body",
    "stacks.confirm_delete_body",
  ]) {
    assert.ok(key in en, `missing en['${key}']`);
    assert.ok(key in de, `missing de['${key}']`);
  }
  for (const token of [/ADR-010/, /ADR-018/, /ADR-034/, /Dockge/, /P7/]) {
    assert.match(en["stacks.shadow_banner"], token);
    assert.match(de["stacks.shadow_banner"], token);
  }
  assert.equal(extractPlaceholders(en["stacks.confirm_remove_body"]).includes("token"), false);
  assert.equal(extractPlaceholders(en["stacks.confirm_remove_body"]).includes("secret"), false);

  const cases: Array<[number, string, keyof typeof en]> = [
    [409, "approval required for TIER_3_SUPERVISED stack operation", "stacks.err_approval_required"],
    [409, "stack resource conflict", "stacks.err_conflict"],
    [409, "stack resource limit reached", "stacks.err_capacity"],
    [422, "compose specification validation failed", "stacks.err_validation_failed"],
    [422, "missing required stack environment variable", "stacks.err_missing_env_var"],
    [503, "stacks module unavailable", "error.module_not_running"],
    [503, "docker engine unavailable", "stacks.err_docker_unavailable"],
    [503, "pre-flight checkpoint unavailable", "stacks.err_checkpoint_unavailable"],
    [503, "stack secret store unavailable", "stacks.err_secret_store_unavailable"],
    [502, "stack runtime operation failed", "stacks.err_runtime_failed"],
  ];
  for (const [status, serverError, expectedKey] of cases) {
    const err = new ApiV2Error(serverError, { status, serverError });
    assert.equal(localizeApiError(err, tDe), de[expectedKey], `de ${status} ${serverError}`);
    assert.equal(localizeApiError(err, tEn), en[expectedKey], `en ${status} ${serverError}`);
    if (status === 422) {
      assert.notEqual(localizeApiError(err, tEn), en["error.http_401"]);
      assert.notEqual(localizeApiError(err, tDe), de["error.http_401"]);
    }
  }
});

test("P7 Slice 2d Deploy catalog: bilingual keys, shadow copy, no modal secret leak, and error map", () => {
  const tDe = (k: string, p?: Record<string, string | number>) => translate("de", k, p);
  const tEn = (k: string, p?: Record<string, string | number>) => translate("en", k, p);
  for (const key of ["tabs.deploy", "deploy.title", "deploy.shadow_banner", "deploy.module_unavailable", "deploy.targets_unavailable", "deploy.operator_hint", "deploy.pipelines_title", "deploy.releases_title", "deploy.canary_title", "deploy.rollbacks_title", "deploy.confirm_rollback_body", "deploy.confirm_delete_body"]) {
    assert.ok(key in en && key in de, `missing deploy key ${key}`);
  }
  for (const token of [/ADR-013/, /ADR-018/, /ADR-035/, /P7/, /\[REDACTED_SECRET\]/]) {
    assert.match(en["deploy.shadow_banner"], token);
    assert.match(de["deploy.shadow_banner"], token);
  }
  for (const ph of extractPlaceholders(en["deploy.confirm_rollback_body"])) {
    assert.ok(!/approval|secret|token|key/i.test(ph), `forbidden modal placeholder: ${ph}`);
  }
  const cases: Array<[number, string, keyof typeof en]> = [
    [400, "invalid deploy request input", "deploy.err_invalid_input"],
    [404, "deploy resource not found", "deploy.err_not_found"],
    [409, "approval required for TIER_3_SUPERVISED deploy operation", "deploy.err_approval_required"],
    [409, "deploy resource conflict", "deploy.err_conflict"],
    [409, "deploy resource limit reached", "deploy.err_capacity"],
    [409, "no rollback baseline available", "deploy.err_no_rollback_baseline"],
    [422, "deploy rollout validation failed", "deploy.err_validation_failed"],
    [422, "invalid topology bundle signature", "deploy.err_topology_signature_invalid"],
    [503, "deploy module unavailable", "error.module_not_running"],
    [503, "deploy target nodes unavailable", "deploy.err_targets_unavailable"],
    [503, "deploy signing key unavailable", "deploy.err_signing_key_unavailable"],
    [502, "deploy target rollback failed", "deploy.err_rollback_failed"],
    [502, "deploy target operation failed", "deploy.err_target_failed"],
  ];
  for (const [status, serverError, expectedKey] of cases) {
    const err = new ApiV2Error(serverError, { status, serverError });
    assert.equal(localizeApiError(err, tDe), de[expectedKey]);
    assert.equal(localizeApiError(err, tEn), en[expectedKey]);
    if (status === 422) {
      assert.notEqual(localizeApiError(err, tEn), en["error.http_401"]);
      assert.notEqual(localizeApiError(err, tDe), de["error.http_401"]);
    }
  }
});
