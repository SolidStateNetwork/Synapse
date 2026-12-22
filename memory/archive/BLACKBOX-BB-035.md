# Blackbox Archive: `BB-035`

Rotated unchanged from [`../BLACKBOX.md`](../BLACKBOX.md) during the `P7 Slice 1c` opt-in `synapse module stacks` CLI/supervisor wiring, closed-by-default runtime adapter, authenticated `/api/v2/stacks/*` shadow API, header-only `syn_whk_` webhook redeploy, and compiled-binary smoke test delivery (`feat/p7-stacks-api-and-cli-wiring`).

### [BB-035] 2026-12-10 23:15 (CET) – [CORE-WEB / ARCH-LEXICON / v2.5.1] Governance G1 Step 6 (incl. 0b): Playwright E2E, WCAG 2.1 AA `axe` Ratchet, Dual-Environment Runner & CI `E2E` Job
- **Actor:** Antigravity (Gemini)
- **Type:** `TEST` | `UI` | `ARCHITECTURE`
- **Affected Modules:** `CORE-WEB` | `ARCH-LEXICON`
- **Goal / Context:** Add end-to-end browser and WCAG 2.1 AA accessibility verification for `apps/core-web` covering both Termux (`~/bin/synapse-browser` -> `proot-distro` Ubuntu `/root/synapse-browser` with ARM64 Chromium, zero Playwright browser installation in Termux) and Windows/Desktop/CI direct execution, plus a post-unit-test `E2E` job in `.github/workflows/ci.yml`.
- **Completed Steps:**
  1. Installed `@playwright/test@1.66.0` and `@axe-core/playwright` in `apps/core-web` `devDependencies` (`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1`, `npm audit --audit-level=high` `EXIT 0`).
  2. Added `scripts/dev/synapse-browser.sh` (exact Termux `HEAD` commit sync + SHA-256 `package-lock.json` stamp + `390`/`1440` px screenshot sync to `~/synapse-shots`), `apps/core-web/tests/e2e/run-e2e.mjs` (`e2e` and `e2e:smoke` npm scripts), and [`docs/ENVIRONMENTS.md`](../docs/ENVIRONMENTS.md) (referenced from `AGENTS.md` via `.agents/rules/10-quality-gates.md`).
  3. Added `apps/core-web/playwright.config.ts` and `tests/e2e/{test-env.ts,global-teardown.ts,start-server.mjs,smoke.spec.ts,auth-and-rbac.spec.ts,axe-a11y.spec.ts,axe-baseline.json}` with web-first assertions, frozen clock, isolated per-run `SYNAPSE_DATA_DIR` + teardown cleanup, `390x844` & `1440x900` screenshots in `test-results/shots/`, `operator` RBAC negative assertions, and WCAG 2.1 AA `axe` baseline ratcheting.
  4. Added the non-required `E2E` job (`needs: [verify]`) to `.github/workflows/ci.yml`, extended ShellCheck to `scripts/dev/*.sh`, registered the 8 new artifacts in `playbooks/scripts/verify-lexicon-completeness.py`, and updated `CHANGELOG.md` and `memory/PROJECT_STATE.md`.
- **Verification:** `npm run e2e:smoke` headless green on Termux via `~/bin/synapse-browser` (`390` & `1440` px screenshots generated; second consecutive run verified skipping `npm ci` via SHA-256 lockfile stamp); `npm run e2e` green + `20/20` flake-free repetitions green; `npm run lint` (`EXIT 0`); `npx tsc --noEmit` (`0` errors); `verify-lexicon-completeness.py` (`103` artifacts, `0` leaks); `render-agent-files.py --check` (`EXIT 0`); `verify-skills-lock.py` (`21/21` skills).
