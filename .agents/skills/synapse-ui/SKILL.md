---
name: synapse-ui
description: Enforce Synapse UI design tokens (--syn-*), src/ui primitives (Button, ConfirmDialog), non-increasing architecture and WCAG 2.1 AA axe baselines, 390/1440 px before/after screenshot verification, dual-environment Playwright execution, and embedded ui/ -> internal/ui/static rebuild discipline. Load by default on all UI and repo tasks.
---

# Synapse UI System, Quality Ratchets & Visual Verification

## When to use

Load by default across repository sessions and apply strictly whenever creating, modifying, reviewing, or testing any UI file in `apps/core-web/` (Next.js 15 Control Center) or `ui/` (`P2b` Go-Core embedded Vite + React 19 SPA).

## 1. Design Tokens (`--syn-*`) & Zero New Raw Hex Literals

- **Single Source of Color Tokens:** [`apps/core-web/src/ui/theme.css`](../../../apps/core-web/src/ui/theme.css) defines the `29` semantic `--syn-*` CSS custom properties (`--syn-bg-*`, `--syn-surface-*`, `--syn-border-*`, `--syn-text-*`, `--syn-accent-*`, `--syn-status-*`, `--syn-focus-ring`, `--syn-overlay-backdrop`) and base `.syn-btn*` / `.syn-dialog*` classes.
- **No Raw Hex Literals Outside `theme.css`:** Hex colors (`#rgb`, `#rrggbb`, `#rrggbbaa`) are permitted **only** in `apps/core-web/src/ui/theme.css`. Existing legacy counts (`45` hex occurrences across `8` files) are frozen in [`apps/core-web/tests/architecture-baseline.json`](../../../apps/core-web/tests/architecture-baseline.json) and enforced by [`apps/core-web/tests/architecture.test.ts`](../../../apps/core-web/tests/architecture.test.ts) — numbers may only decrease, never increase, and new files must have `0` raw hex colors.

## 2. Central UI Kit (`apps/core-web/src/ui/`) & `ConfirmDialog`

- **Import Boundary for New Components:** Every newly added UI component file under `apps/core-web/src/components/` (`*.tsx`) must import shared primitives from `@/ui` (`apps/core-web/src/ui/index.ts`), not from legacy `SynapseDesignSystem` (legacy `49` component files are frozen in `architecture-baseline.json`).
- **Available Primitives in `src/ui/`:**
  - `Button` (`src/ui/Button.tsx`): React 19 typed button (`variant`: `primary` | `secondary` | `danger` | `ghost`; `size`: `sm` | `md` | `lg`; native `ref` prop without `forwardRef`; visible `:focus-visible` ring).
  - `ConfirmDialog` (`src/ui/ConfirmDialog.tsx`) + `focusTrap` (`src/ui/focusTrap.ts`): Accessible modal dialog (`role="dialog"`, `aria-modal="true"`, `aria-labelledby`, `aria-describedby`, `Escape` dismissal, `Tab`/`Shift+Tab` focus trap, and focus restoration to the opener).
- **Zero `window.confirm`:** Browser `window.confirm(...)` / `confirm(...)` calls are strictly prohibited (`0` baseline enforced by `tests/architecture.test.ts`). Always use `ConfirmDialog` for destructive or high-impact confirmations.

## 3. UI Complexity, File-Size & Accessibility Ratchets

- **File Size Ceilings:** Every `.ts` / `.tsx` file in `apps/core-web/src/` and `ui/src/` must remain **`< 600` lines** (`maxLinesTs: 599`); `0` `any` types (`npx tsc --noEmit` must exit `0`).
- **Navigation & Tab Complexity Budgets (`architecture-baseline.json`):**
  - Primary navigation items (`VIEW_SHORTCUTS` in `ControlCenterChrome.tsx`): **`<= 9`**.
  - Maximum tabs per view (`SettingsView`: `8`, `PeersView`: `4`, `BrainVaultView`: `4`): **`<= 8`**.
- **WCAG 2.1 AA `axe` Baseline (`tests/e2e/axe-a11y.spec.ts`):**
  - **WCAG 2.1 AA** (`wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`) is mandatory for Synapse (`WCAG 2.2` criteria in `accessibility-engineering` are advisory only).
  - Current frozen violation-node ceiling in [`apps/core-web/tests/e2e/axe-baseline.json`](../../../apps/core-web/tests/e2e/axe-baseline.json): `login` = `1` (`color-contrast: 1`), `dashboard` = `14` (`button-name: 1`, `color-contrast: 12`, `select-name: 1`), **`15` nodes total**. Counts per rule and view may only decrease.
- **Responsive Viewport Discipline:** Use generic viewport breakpoints only; never hardcode device or brand names in code, CSS, tests, or rules.

## 4. Playwright Environments, Screenshots (`390` / `1440` px) & Before/After Rule

- **Dual Execution Environments ([`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md)):**
  - **Termux / Android (`arm64`):** **Never** install Playwright browsers in Termux (`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1`). Always run `cd apps/core-web && npm run e2e:smoke` or `npm run e2e`, which automatically delegates to `~/bin/synapse-browser` (template: [`scripts/dev/synapse-browser.sh`](../../../scripts/dev/synapse-browser.sh)) inside `proot-distro` Ubuntu (`/root/synapse-browser`, syncing the exact Termux `HEAD` commit SHA and checking the `.git/synapse-core-web-lock.sha256` stamp).
  - **Desktop (Windows / Linux / macOS) & GitHub Actions CI:** `npm run e2e:smoke` and `npm run e2e` invoke `npx playwright test` directly.
- **Embedded Go-Core UI (`ui/`) Standard Check:** Verify `ui/` changes with the committed [`scripts/ui-check/run.mjs`](../../../scripts/ui-check/run.mjs) (`node scripts/ui-check/run.mjs` or `cd ui && npm run ui:check`) instead of scratch scripts: it builds and seeds a temporary `synapse`, visits every view registered in `scripts/ui-check/views.mjs` at `1440`/`390` px in `de`/`en` as admin and operator, runs WCAG 2.1 AA `axe`, overflow, text-clipping and console checks, and writes `result.json`, `summary.md` and screenshots under `test-results/ui-check/` (exit `0` clean, `1` findings, `2` setup error). Register new tabs, dialogs, or forms in `views.mjs` (`views.test.mjs` fails for unregistered `TabID`s); `apps/core-web` stays on `npm run e2e` / `e2e:smoke`. Details and the Termux flow: [`scripts/ui-check/README.md`](../../../scripts/ui-check/README.md).
- **Screenshot Rules:**
  - Capture screenshots at **`390x844`** (compact mobile) and **`1440x900`** (desktop) exclusively under `test-results/shots/` (gitignored; copied to `~/synapse-shots/` on Termux). Never commit screenshot PNGs to Git.
  - **Before/After Comparison Rule:** For every UI modification, inspect before and after screenshots at `390` px and `1440` px. Whenever layout, clipping, alignment, contrast, or state rendering diverges unintentionally, **fix the application code** and re-run verification — never paper over a visual regression by overwriting expectations, weakening assertions, or cropping screenshots.
- **E2E Authoring Rules:** Web-first assertions (`expect(locator).toBeVisible()`, etc.), zero `waitForTimeout` fixed sleeps, frozen UI clock where timestamps render, unique per-run `SYNAPSE_DATA_DIR`, and deterministic teardown cleanup of created users, tokens, and nodes.

## 5. Embedded Go-Core UI (`ui/` -> `internal/ui/static/`) Sync Rule

- `ui/` is the Vite + React 19 + TypeScript source for the `P2b` Go-Core embedded cockpit (`ADR-023`), compiled into `internal/ui/static/` and embedded via Go `embed.FS` under a strict zero-inline CSP (`script-src 'self'; style-src 'self'`).
- **Mandatory Rebuild & Co-Commit:** After **every** change in `ui/`, run:
  ```bash
  cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static
  ```
  and commit the regenerated `internal/ui/static/` assets in the **same commit and pull request**. CI enforces this via the `UI-Drift-Check` step in `.github/workflows/ci.yml`.
