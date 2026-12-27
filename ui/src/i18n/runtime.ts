import { ApiV2Error, isAIBudgetExceededError, isAIRateLimitError } from "../api.ts";
import { ReadinessApiError } from "../readinessApi.ts";
import { readinessErrorKeyForReasonClass } from "../readinessHelpers.ts";
import { de } from "./de.ts";
import { en, type TranslationCatalog, type TranslationKey } from "./en.ts";
import { localizeDomainApiError } from "./runtimeErrors.ts";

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
    const mapped = localizeDomainApiError(err, tFn);
    if (mapped !== null) {
      return mapped;
    }
    return err.serverError || err.message;
  }
  return err instanceof Error ? err.message : String(err);
}
