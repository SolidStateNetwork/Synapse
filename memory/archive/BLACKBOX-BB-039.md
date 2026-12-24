# Blackbox Archive: `BB-039`

Rotated unchanged from [`../BLACKBOX.md`](../BLACKBOX.md) during the first-party multi-slice roadmap orchestration skill (`synapse-orchestrator`) delivery (`feat/governance-synapse-orchestrator-skill`).

### [BB-039] 2026-12-11 09:05 (CET) – [SYNAPSE-CORE-P2B / ARCH-LEXICON / v2.5.1] P2c Slice 1: Bilingual Embedded Go-Core UI (`de`/`en` Typed Catalogs, `LanguageSwitcher`, Relative Vite Base & `synapse-text` Alignment)
- **Actor:** Antigravity (Gemini)
- **Type:** `FEATURE` | `UI` | `TEST`
- **Affected Modules:** `SYNAPSE-CORE-P2B` | `ARCH-LEXICON`
- **Goal / Context:** Make the embedded Go-Core Vite + React 19 SPA (`ui/`) bilingual (`de`/`en`, default `"de"`, informal `"du"`/`"dein"` matching `apps/core-web`) using compile-time-typed translation catalogs without DOM walkers, switch Vite asset resolution to relative `./` paths ahead of `P2c` `/core/` prefix mounting, and align `.agents/skills/synapse-text/SKILL.md`.
- **Completed Steps:**
  1. Added `ui/src/i18n/{en.ts,de.ts,runtime.ts,index.tsx,LanguageSwitcher.tsx}` (`100` keys in `en` `as const` and `100` keys in `de` typed as `TranslationCatalog`, `I18nProvider` + `useI18n()` hook persisting `localStorage["synapse_ui_lang"]` mirrored to `synapse_ui_locale` and updating `document.documentElement.lang` on mount, `Intl` number/date formatting, keyboard-accessible `<button>` group `LanguageSwitcher` with `aria-pressed`, and localized `401`/`403`/`429`/network error messages via `ApiV2Error` in `ui/src/api.ts`).
  2. Migrated all static copy across `ui/src/App.tsx`, `ui/src/components/AuthViews.tsx`, and `ui/src/components/DashboardViews.tsx` to catalog keys, set `base: "./"` in `ui/vite.config.ts`, rebuilt deterministic `internal/ui/static/` assets (`./assets/app.js`, `./assets/style.css`) under strict zero-inline CSP, and updated `internal/ui/ui_test.go` to reject root-absolute `/assets/` paths.
  3. Added `ui/src/__tests__/i18n.test.ts` (`11/11` `ui` tests passing, `98.6%` line coverage) enforcing 1:1 `de`/`en` key and `{placeholder}` parity, prohibiting formal `"Sie"`/`"Ihr"`/`"Ihnen"` salutations, checking non-empty values, key fallback, storage persistence, `Intl` formatting, and HTTP error localization; updated `.agents/skills/synapse-text/SKILL.md` + `skills-lock.json`, `playbooks/scripts/verify-lexicon-completeness.py`, `CHANGELOG.md`, and `memory/PROJECT_STATE.md`.
- **Verification:** `ui` `npm test` (`11/11`), `tsc --noEmit` (`0` errors), `UI-Drift-Check` (`0` diff), `internal/ui` Go tests (`95.0%` coverage), `verify-skills-lock.py` (`33/33`), `verify-lexicon-completeness.py` (`132` artifacts, `0` leaks), `render-agent-files.py --check`, `apps/core-web` tests/lint/build, and `390`/`1440` px DE/EN Playwright + WCAG 2.1 AA `axe` check (`0` violations) green.
