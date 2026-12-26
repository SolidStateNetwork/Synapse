import { ApiV2Error, isAIBudgetExceededError, isAIRateLimitError } from "../api.ts";
import { ReadinessApiError } from "../readinessApi.ts";
import { readinessErrorKeyForReasonClass } from "../readinessHelpers.ts";
import { de } from "./de.ts";
import { en, type TranslationCatalog, type TranslationKey } from "./en.ts";

export type SupportedLocale = "de" | "en";
export type TranslationParams = Record<string, string | number>;

export const DEFAULT_LOCALE: SupportedLocale = "de";
export const UI_LANG_STORAGE_KEY = "synapse_ui_lang";
export const CORE_WEB_LOCALE_STORAGE_KEY = "synapse_ui_locale";

export interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

const CATALOGS: Record<SupportedLocale, TranslationCatalog> = {
  de,
  en,
};

const PLACEHOLDER_RE = /\{([a-zA-Z0-9_]+)\}/g;

export function isSupportedLocale(raw: unknown): raw is SupportedLocale {
  return raw === "de" || raw === "en";
}

export function readStoredLocale(storage: StorageLike | null | undefined): SupportedLocale {
  if (!storage) {
    return DEFAULT_LOCALE;
  }
  try {
    const primary = storage.getItem(UI_LANG_STORAGE_KEY);
    if (isSupportedLocale(primary)) {
      return primary;
    }
    const fallback = storage.getItem(CORE_WEB_LOCALE_STORAGE_KEY);
    if (isSupportedLocale(fallback)) {
      return fallback;
    }
  } catch {
    // Ignore storage access errors (private browsing / sandboxed frames).
  }
  return DEFAULT_LOCALE;
}

export function writeStoredLocale(
  storage: StorageLike | null | undefined,
  locale: SupportedLocale
): void {
  if (!storage || !isSupportedLocale(locale)) {
    return;
  }
  try {
    storage.setItem(UI_LANG_STORAGE_KEY, locale);
    storage.setItem(CORE_WEB_LOCALE_STORAGE_KEY, locale);
  } catch {
    // Ignore quota or security errors.
  }
}

export function extractPlaceholders(template: string): string[] {
  const names = new Set<string>();
  for (const match of template.matchAll(PLACEHOLDER_RE)) {
    names.add(match[1]);
  }
  return [...names].sort();
}

export function translate(
  locale: SupportedLocale,
  key: TranslationKey | (string & {}),
  params?: TranslationParams
): string {
  const catalog = CATALOGS[locale] ?? CATALOGS[DEFAULT_LOCALE];
  const record = catalog as Record<string, string | undefined>;
  const template = record[key];
  if (typeof template !== "string") {
    return String(key);
  }
  if (!params) {
    return template;
  }
  return template.replace(PLACEHOLDER_RE, (full, token: string) => {
    const replacement = params[token];
    return replacement !== undefined ? String(replacement) : full;
  });
}

function intlLocaleTag(locale: SupportedLocale): string {
  return locale === "de" ? "de-DE" : "en-US";
}

export function formatNumber(value: number, locale: SupportedLocale): string {
  return new Intl.NumberFormat(intlLocaleTag(locale)).format(value);
}

export function formatDateTime(isoInput: string, locale: SupportedLocale): string {
  const parsed = new Date(isoInput);
  if (Number.isNaN(parsed.getTime())) {
    return isoInput;
  }
  return new Intl.DateTimeFormat(intlLocaleTag(locale), {
    dateStyle: "medium",
    timeStyle: "medium",
  }).format(parsed);
}

export function localizeApiError(
  err: unknown,
  tFn: (key: TranslationKey, params?: TranslationParams) => string
): string {
  if (err instanceof ApiV2Error) {
    if (err.isNetworkError) {
      return tFn("error.network");
    }
    if (err.status === 401) {
      return tFn("error.http_401");
    }
    if (err.status === 403) {
      return tFn("error.http_403");
    }
    if (err instanceof ReadinessApiError && err.reasonClass) {
      const readinessKey = readinessErrorKeyForReasonClass(err.reasonClass);
      if (readinessKey) {
        return tFn(readinessKey);
      }
    }
    if (isAIBudgetExceededError(err)) {
      return tFn("ai.err_budget_exceeded");
    }
    if (isAIRateLimitError(err)) {
      return tFn("ai.err_rate_limited");
    }
    const serverMsg = err.serverError || "";
    if (err.status === 429 && serverMsg.includes("break-glass TOTP rate limit exceeded")) {
      return tFn("panic.err_totp_rate_limited");
    }
    if (err.status === 429) {
      return tFn("error.http_429");
    }
    if (err.status === 422 && serverMsg.includes("invalid break-glass TOTP code")) {
      return tFn("panic.err_totp_invalid_code");
    }
    if (err.status === 422) {
      if (serverMsg.includes("compose specification validation failed")) {
        return tFn("stacks.err_validation_failed");
      }
      if (serverMsg.includes("missing required stack environment variable")) {
        return tFn("stacks.err_missing_env_var");
      }
      if (serverMsg.includes("deploy rollout validation failed")) {
        return tFn("deploy.err_validation_failed");
      }
      if (serverMsg.includes("invalid topology bundle signature")) {
        return tFn("deploy.err_topology_signature_invalid");
      }
      if (serverMsg.includes("edge validation failed")) {
        return tFn("edge.err_validation_failed");
      }
      if (serverMsg.includes("security anti-lockout guard blocked target")) {
        return tFn("secops.err_anti_lockout");
      }
      if (serverMsg.includes("security validation failed")) {
        return tFn("secops.err_validation_failed");
      }
      if (serverMsg.includes("public clean-room policy violation")) {
        return tFn("stage6.err_clean_room");
      }
      if (serverMsg.includes("archive audit snapshot signature verification failed")) {
        return tFn("archive.err_signature_invalid");
      }
      if (serverMsg.includes("archive audit snapshot chain integrity failed")) {
        return tFn("archive.err_chain_broken");
      }
      if (serverMsg.includes("archive clean-room policy violation")) {
        return tFn("archive.err_clean_room");
      }
      if (serverMsg.includes("archive path policy violation")) {
        return tFn("archive.err_path_violation");
      }
      if (serverMsg.includes("archive validation failed")) {
        return tFn("archive.err_validation_failed");
      }
      if (serverMsg.includes("core update signature verification failed")) {
        return tFn("readiness.err_signature_invalid");
      }
      if (serverMsg.includes("signature verification failed")) {
        return tFn("stage6.err_signature_invalid");
      }
      if (serverMsg.includes("cycle detected in playbook DAG")) {
        return tFn("stage6.err_cycle_detected");
      }
      if (serverMsg.includes("invalid system update input")) {
        return tFn("stage6.err_update_invalid_input");
      }
      if (serverMsg.includes("invalid system update plan")) {
        return tFn("stage6.err_update_invalid_plan");
      }
      if (serverMsg.includes("invalid gate evaluation configuration")) {
        return tFn("readiness.err_gates_invalid_config");
      }
      if (serverMsg.includes("core update signing keys are not configured")) {
        return tFn("readiness.err_keys_not_configured");
      }
      if (serverMsg.includes("core update checksum verification failed")) {
        return tFn("readiness.err_checksum_mismatch");
      }
      if (serverMsg.includes("core update transport URL is not permitted")) {
        return tFn("readiness.err_insecure_transport");
      }
      if (serverMsg.includes("core update HTTP redirect was blocked")) {
        return tFn("readiness.err_redirect_blocked");
      }
      if (serverMsg.includes("core update payload exceeds size limit")) {
        return tFn("readiness.err_download_too_large");
      }
      if (serverMsg.includes("candidate core binary self-test failed")) {
        return tFn("readiness.err_candidate_validation_failed");
      }
      if (serverMsg.includes("health check failed; automatic rollback failed")) {
        return tFn("readiness.err_rollback_failed");
      }
      if (serverMsg.includes("health check failed")) {
        return tFn("readiness.err_health_check_failed");
      }
      if (serverMsg.includes("upstream release server returned an error")) {
        return tFn("readiness.err_upstream_http_error");
      }
      if (serverMsg.includes("core update path policy violation")) {
        return tFn("readiness.err_path_violation");
      }
      if (serverMsg.includes("core update state is corrupt")) {
        return tFn("readiness.err_corrupt_state");
      }
      if (serverMsg.includes("rollback reason is invalid")) {
        return tFn("readiness.err_invalid_reason");
      }
      if (serverMsg.includes("core update configuration is invalid")) {
        return tFn("readiness.err_invalid_config");
      }
      if (serverMsg.includes("core update channel manifest is invalid")) {
        return tFn("readiness.err_invalid_manifest");
      }
      if (serverMsg.includes("no eligible core release matches this platform")) {
        return tFn("readiness.err_no_eligible_release");
      }
      if (serverMsg.includes("active version does not meet minimum upgrade requirement")) {
        return tFn("readiness.err_min_version_not_met");
      }
      if (serverMsg.includes("core update downgrade is blocked")) {
        return tFn("readiness.err_downgrade_blocked");
      }
    }
    if (err.status === 409) {
      if (serverMsg.includes("replayed break-glass TOTP code")) {
        return tFn("panic.err_totp_replayed");
      }
      if (serverMsg.includes("pending break-glass TOTP enrollment not found")) {
        return tFn("panic.err_totp_pending_not_found");
      }
      if (serverMsg.includes("break-glass TOTP not configured")) {
        return tFn("panic.err_totp_not_configured");
      }
      if (serverMsg.includes("approval required for TIER_3_SUPERVISED stack operation")) {
        return tFn("stacks.err_approval_required");
      }
      if (serverMsg.includes("stack resource conflict")) {
        return tFn("stacks.err_conflict");
      }
      if (serverMsg.includes("stack resource limit reached")) {
        return tFn("stacks.err_capacity");
      }
      if (serverMsg.includes("approval required for TIER_3_SUPERVISED deploy operation")) {
        return tFn("deploy.err_approval_required");
      }
      if (serverMsg.includes("deploy resource conflict")) {
        return tFn("deploy.err_conflict");
      }
      if (serverMsg.includes("deploy resource limit reached")) {
        return tFn("deploy.err_capacity");
      }
      if (serverMsg.includes("no rollback baseline available")) {
        return tFn("deploy.err_no_rollback_baseline");
      }
      if (serverMsg.includes("approval required for TIER_3_SUPERVISED edge operation")) {
        return tFn("edge.err_approval_required");
      }
      if (serverMsg.includes("edge resource conflict")) {
        return tFn("edge.err_conflict");
      }
      if (serverMsg.includes("edge resource limit reached")) {
        return tFn("edge.err_capacity");
      }
      if (serverMsg.includes("approval required for TIER_3_SUPERVISED security operation")) {
        return tFn("secops.err_approval_required");
      }
      if (serverMsg.includes("security resource conflict")) {
        return tFn("secops.err_conflict");
      }
      if (serverMsg.includes("security resource limit reached")) {
        return tFn("secops.err_capacity");
      }
      if (serverMsg.includes("approval required for TIER_3_SUPERVISED operation")) {
        return tFn("stage6.err_approval_required");
      }
      if (serverMsg.includes("stage6 resource conflict")) {
        return tFn("stage6.err_conflict");
      }
      if (serverMsg.includes("stage6 resource limit reached")) {
        return tFn("stage6.err_capacity");
      }
      if (serverMsg.includes("built-in cartridge is read-only")) {
        return tFn("stage6.err_protected_cartridge");
      }
      if (serverMsg.includes("canary verification required before fleet apply")) {
        return tFn("stage6.err_canary_required");
      }
      if (serverMsg.includes("archive resource conflict")) {
        return tFn("archive.err_conflict");
      }
      if (serverMsg.includes("archive resource limit reached")) {
        return tFn("archive.err_capacity");
      }
      if (serverMsg.includes("core update is awaiting confirmation or rollback")) {
        return tFn("readiness.err_pending_confirmation");
      }
      if (serverMsg.includes("no previous core slot is available for rollback")) {
        return tFn("readiness.err_no_rollback_slot");
      }
      if (serverMsg.includes("no staged core update is available to apply")) {
        return tFn("readiness.err_no_staged_update");
      }
      if (serverMsg.includes("core update lock is currently held by another operation")) {
        return tFn("readiness.err_lock_busy");
      }
      if (serverMsg.includes("core update state is not initialized")) {
        return tFn("readiness.err_state_missing");
      }
    }
    if (err.status === 400) {
      if (serverMsg.includes("protected break-glass port cannot be shielded")) {
        return tFn("panic.err_protected_port");
      }
      if (serverMsg.includes("break-glass TOTP code required")) {
        return tFn("panic.err_totp_required");
      }
      if (serverMsg.includes("invalid deploy request input")) {
        return tFn("deploy.err_invalid_input");
      }
      if (serverMsg.includes("invalid edge request input")) {
        return tFn("edge.err_invalid_input");
      }
      if (serverMsg.includes("invalid security request input")) {
        return tFn("secops.err_invalid_input");
      }
      if (serverMsg.includes("invalid stage6 request input")) {
        return tFn("stage6.err_invalid_input");
      }
      if (serverMsg.includes("reserved playbook id")) {
        return tFn("stage6.err_reserved_playbook_id");
      }
      if (serverMsg.includes("conflicting id and plan_id")) {
        return tFn("stage6.err_conflicting_plan_id");
      }
      if (serverMsg.includes("invalid archive request input")) {
        return tFn("archive.err_invalid_input");
      }
    }
    if (err.status === 404 && serverMsg.includes("deploy resource not found")) {
      return tFn("deploy.err_not_found");
    }
    if (err.status === 404 && serverMsg.includes("edge resource not found")) {
      return tFn("edge.err_not_found");
    }
    if (err.status === 404 && serverMsg.includes("security resource not found")) {
      return tFn("secops.err_not_found");
    }
    if (err.status === 404 && serverMsg.includes("stage6 resource not found")) {
      return tFn("stage6.err_not_found");
    }
    if (err.status === 404 && serverMsg.includes("archive resource not found")) {
      return tFn("archive.err_not_found");
    }
    if (err.status === 404 && serverMsg.includes("replacement gate evaluation not found")) {
      return tFn("readiness.err_gates_not_found");
    }
    if (err.status === 413 && serverMsg.includes("backup archive exceeds size limit")) {
      return tFn("backups.err_archive_too_large");
    }
    if (err.status === 413 && serverMsg.includes("break-glass bundle exceeds size limit")) {
      return tFn("panic.err_bundle_too_large");
    }
    if (err.status === 413 && serverMsg.includes("request body too large")) {
      return tFn("secops.err_body_too_large");
    }
    if (err.status === 503) {
      if (serverMsg.includes("archive module unavailable")) {
        return tFn("archive.err_module_unavailable");
      }
      if (serverMsg.includes("core update manager unavailable")) {
        return tFn("readiness.err_manager_unavailable");
      }
      if (serverMsg.includes("module not running") || serverMsg.includes("module unavailable")) {
        return tFn("error.module_not_running");
      }
      if (serverMsg.includes("docker engine unavailable")) {
        return tFn("stacks.err_docker_unavailable");
      }
      if (serverMsg.includes("pre-flight checkpoint unavailable")) {
        return tFn("stacks.err_checkpoint_unavailable");
      }
      if (serverMsg.includes("stack secret store unavailable")) {
        return tFn("stacks.err_secret_store_unavailable");
      }
      if (serverMsg.includes("deploy target nodes unavailable")) {
        return tFn("deploy.err_targets_unavailable");
      }
      if (serverMsg.includes("deploy signing key unavailable")) {
        return tFn("deploy.err_signing_key_unavailable");
      }
      if (serverMsg.includes("edge applier unavailable")) {
        return tFn("edge.err_applier_unavailable");
      }
      if (serverMsg.includes("edge vault credentials unavailable")) {
        return tFn("edge.err_vault_unavailable");
      }
      if (serverMsg.includes("security applier unavailable")) {
        return tFn("secops.err_applier_unavailable");
      }
      if (serverMsg.includes("security vault credentials unavailable")) {
        return tFn("secops.err_vault_unavailable");
      }
      if (serverMsg.includes("stage6 applier unavailable")) {
        return tFn("stage6.err_applier_unavailable");
      }
      if (serverMsg.includes("stage6 vault unavailable")) {
        return tFn("stage6.err_vault_unavailable");
      }
      if (serverMsg.includes("archive vault unavailable")) {
        return tFn("archive.err_vault_unavailable");
      }
    }
    if (err.status === 502) {
      if (serverMsg.includes("stack runtime operation failed")) {
        return tFn("stacks.err_runtime_failed");
      }
      if (serverMsg.includes("deploy target rollback failed")) {
        return tFn("deploy.err_rollback_failed");
      }
      if (serverMsg.includes("deploy target operation failed")) {
        return tFn("deploy.err_target_failed");
      }
      if (serverMsg.includes("edge applier operation failed")) {
        return tFn("edge.err_applier_failed");
      }
      if (serverMsg.includes("security applier operation failed")) {
        return tFn("secops.err_applier_failed");
      }
    }
    if (err.status === 500 && serverMsg.includes("internal server error")) {
      return tFn("secops.err_internal");
    }
    if (err.status === 500 && serverMsg.includes("core update operation failed")) {
      return tFn("readiness.err_internal_error");
    }
    return err.serverError || err.message;
  }
  return err instanceof Error ? err.message : String(err);
}
