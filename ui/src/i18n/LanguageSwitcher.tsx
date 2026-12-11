import React from "react";
import { useI18n } from "./index";

export function LanguageSwitcher(): React.ReactElement {
  const { locale, setLocale, t } = useI18n();

  return (
    <div className="syn-lang-group" role="group" aria-label={t("lang.group_label")}>
      <button
        type="button"
        className={
          locale === "de"
            ? "syn-btn syn-btn-sm syn-lang-btn syn-btn-active"
            : "syn-btn syn-btn-sm syn-lang-btn"
        }
        aria-pressed={locale === "de"}
        aria-label={t("lang.switch_de")}
        onClick={() => setLocale("de")}
      >
        DE
      </button>
      <button
        type="button"
        className={
          locale === "en"
            ? "syn-btn syn-btn-sm syn-lang-btn syn-btn-active"
            : "syn-btn syn-btn-sm syn-lang-btn"
        }
        aria-pressed={locale === "en"}
        aria-label={t("lang.switch_en")}
        onClick={() => setLocale("en")}
      >
        EN
      </button>
    </div>
  );
}
