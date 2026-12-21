# Blackbox Archive: `BB-033`

Rotated unchanged from [`../BLACKBOX.md`](../BLACKBOX.md) during the `P7 Slice 1a` `ADR-034` and stateless `module.v1` gated Docker Compose stacks engine delivery (`feat/p7-stacks-module-engine`).

### [BB-033] 2026-12-10 22:40 (CET) – [CORE-WEB / ARCH-LEXICON / v2.5.1] Governance G1 Step 4: Architecture Ratchet Test Suite & `--syn-*` Theme Tokens (`src/ui/theme.css`)
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `UI` | `TEST`
- **Affected Modules:** `CORE-WEB` | `ARCH-LEXICON`
- **Goal / Context:** Freeze today's `apps/core-web` UI and code-hygiene baselines into an automated ratchet test suite (`tests/architecture.test.ts` + `tests/architecture-baseline.json`) wired into `npm test` so hex color literals, `window.confirm` calls, file line counts, navigation/tab complexity budgets, and legacy UI imports can only decrease.
- **Completed Steps:**
  1. Created `apps/core-web/src/ui/theme.css` declaring the current Synapse color system as `--syn-*` CSS custom properties (`29` tokens) without modifying existing views.
  2. Added `apps/core-web/tests/architecture-baseline.json` and `apps/core-web/tests/architecture.test.ts` (wired into `apps/core-web/package.json` `"test"`), enforcing 5 ratchets with explicit `(file, old, new)` error reporting: per-file hex colors (`45` total across `8` legacy files; allowed unconditionally only in `src/ui/theme.css`), `window.confirm` / `confirm(` calls (`0` total), `< 600` lines per `.ts`/`.tsx` file, UI budgets (`9` main navigation items, `8` max tabs per view), and `src/ui` primitive imports for newly added UI components.
  3. Registered the 3 new artifacts in `playbooks/scripts/verify-lexicon-completeness.py` and updated `CHANGELOG.md` (`[Unreleased]`) and `memory/PROJECT_STATE.md`.
- **Verification:** Verified red (`EXIT 1` with `old=6, new=7`) on deliberate hex color injection in `src/app/globals.css` and green (`EXIT 0`, `5/5` ratchet tests) after restore; Prettier check passed on all newly added files; `npm run lint` (`EXIT 0`, `0` errors); `npx tsc --noEmit` (`0` errors); `npm test` (`80/80` passed under glibc); `UI-Drift-Check` (`EXIT 0`); `verify-lexicon-completeness.py` (`90` artifacts, `0` leaks); `render-agent-files.py --check` (`EXIT 0`); `verify-skills-lock.py` (`21/21` skills).
