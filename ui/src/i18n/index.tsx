import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import type { TranslationKey } from "./en";
import {
  DEFAULT_LOCALE,
  type SupportedLocale,
  type TranslationParams,
  formatDateTime as formatDateTimeForLocale,
  formatNumber as formatNumberForLocale,
  isSupportedLocale,
  localizeApiError,
  readStoredLocale,
  translate,
  writeStoredLocale,
} from "./runtime";

export interface I18nContextValue {
  locale: SupportedLocale;
  setLocale: (next: SupportedLocale) => void;
  t: (key: TranslationKey, params?: TranslationParams) => string;
  formatNumber: (value: number) => string;
  formatDateTime: (isoInput: string) => string;
  localizeError: (err: unknown) => string;
}

const I18nContext = createContext<I18nContextValue>({
  locale: DEFAULT_LOCALE,
  setLocale: () => {},
  t: (key, params) => translate(DEFAULT_LOCALE, key, params),
  formatNumber: (value) => formatNumberForLocale(value, DEFAULT_LOCALE),
  formatDateTime: (isoInput) => formatDateTimeForLocale(isoInput, DEFAULT_LOCALE),
  localizeError: (err) =>
    localizeApiError(err, (key, params) => translate(DEFAULT_LOCALE, key, params)),
});

export function I18nProvider({ children }: { children: React.ReactNode }): React.ReactElement {
  const [locale, setLocaleState] = useState<SupportedLocale>(DEFAULT_LOCALE);

  useEffect(() => {
    const initial = readStoredLocale(window.localStorage);
    setLocaleState(initial);
    document.documentElement.lang = initial;
  }, []);

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  const setLocale = useCallback((next: SupportedLocale) => {
    if (!isSupportedLocale(next)) {
      return;
    }
    setLocaleState(next);
    if (typeof window !== "undefined") {
      writeStoredLocale(window.localStorage, next);
    }
    if (typeof document !== "undefined") {
      document.documentElement.lang = next;
    }
  }, []);

  const t = useCallback(
    (key: TranslationKey, params?: TranslationParams) => translate(locale, key, params),
    [locale]
  );

  const formatNumber = useCallback(
    (value: number) => formatNumberForLocale(value, locale),
    [locale]
  );

  const formatDateTime = useCallback(
    (isoInput: string) => formatDateTimeForLocale(isoInput, locale),
    [locale]
  );

  const localizeError = useCallback((err: unknown) => localizeApiError(err, t), [t]);

  const value = useMemo<I18nContextValue>(
    () => ({
      locale,
      setLocale,
      t,
      formatNumber,
      formatDateTime,
      localizeError,
    }),
    [locale, setLocale, t, formatNumber, formatDateTime, localizeError]
  );

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n(): I18nContextValue {
  return useContext(I18nContext);
}

export type { SupportedLocale, TranslationKey, TranslationParams };
