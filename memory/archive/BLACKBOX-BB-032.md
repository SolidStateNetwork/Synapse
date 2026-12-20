# Blackbox Archive: `BB-032`

Rotated unchanged from [`../BLACKBOX.md`](../BLACKBOX.md) during the `P6 Slice 2c` opt-in `panic` module, no-core break-glass CLI, `/api/v2/panic/*` shadow API, and live fallback drill delivery (`feat/p6-panic-cli-api-and-nocore-drill`).

### [BB-032] 2026-12-10 22:25 (CET) – [CORE-WEB / SYNAPSE-CORE-P2B / ARCH-LEXICON / v2.5.1] Governance G1 Step 2: ESLint (`next/core-web-vitals`), Prettier Config & Embedded UI-Drift CI Gate
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `TEST`
- **Affected Modules:** `CORE-WEB` | `SYNAPSE-CORE-P2B` | `ARCH-LEXICON`
- **Goal / Context:** Wire deterministic linting (`eslint` + `eslint-config-next`), Prettier configuration (`.prettierrc`, `.prettierignore` protecting taboo security paths, `ui/`, and `internal/ui/static/`), and the `P2b` embedded `UI-Drift-Check` into the existing `.github/workflows/ci.yml` verification job without altering required status-check names.
- **Completed Steps:**
  1. Installed `eslint@^9.39.5`, `eslint-config-next@15.5.28`, and `prettier@^3.10.2` in `apps/core-web` `devDependencies` (`npm audit --audit-level=high` `EXIT 0`).
  2. Created `apps/core-web/eslint.config.mjs` (`next/core-web-vitals`, ignoring `ui/`, `internal/ui/static/`, and protected taboo paths), froze the `7` pre-existing warnings (`0` errors) in `apps/core-web/eslint-baseline.json` via `"lint": "eslint --max-warnings 7 ."`, added `.prettierrc` + `.prettierignore` + `"format:check"`, and registered the 4 config artifacts in `playbooks/scripts/verify-lexicon-completeness.py`.
  3. Added `Verify Embedded UI Static Assets Match Source (UI-Drift-Check)` (`cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static`) and `Run Core-Web ESLint` to the existing `verify` job in `.github/workflows/ci.yml` (deferring blocking repo-wide `format:check` / `gofmt -l` CI enforcement because 16 dense `.ts`/`.tsx` files exceed the `< 600`-line limit under Prettier without module splitting).
  4. Updated `CHANGELOG.md` (`[Unreleased]`) and `memory/PROJECT_STATE.md`.
- **Verification:** `UI-Drift-Check` verified red (`EXIT 1`) on deliberate `internal/ui/static/assets/style.css` staging tamper and green (`EXIT 0`) after restore; `npm run lint` (`EXIT 0`, `0` errors, `7/7` baseline warnings); `verify-lexicon-completeness.py` (`87` artifacts, `0` leaks); `render-agent-files.py --check` (`EXIT 0`); `verify-skills-lock.py` (`21/21` skills); `go vet ./...` (`EXIT 0`); `npx tsc --noEmit` (`0` errors); `npm test` (`75/75` passed under glibc); `npm run build` (`EXIT 0`); 4-platform `CGO_ENABLED=0` `cmd/synapse` builds (`EXIT 0`).
