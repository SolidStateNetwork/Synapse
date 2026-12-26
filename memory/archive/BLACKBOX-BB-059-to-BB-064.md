# Blackbox Archive: BB-059 to BB-064

Rotated verbatim from `memory/BLACKBOX.md` during P8 Slice 2b (`BB-125`) delivery to stay within the `650`-line cap.

### [BB-064] 2026-12-16 10:50 (CET) – [ARCH-LEXICON / CI / v2.5.1] Harden Multi-Device Portability, Compact Dual-Schema Hooks, Clean-Room Hygiene & On-Demand Skill Routing
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `SECURITY` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Eliminate workstation-coupled personal vault lookups in `playbooks/scripts/init-repo.py`, harden lifecycle hooks across Cloud VMs, Linux containers, Termux, and desktop workstations under a `< 4 KB` budget and dual JSON schemas, document Cloud VM toolchains, and route UI/frontend/Playwright skills strictly on demand.
- **Completed Steps:** Removed personal email/cloud-drive/recovery-vault lookups from `playbooks/scripts/init-repo.py` in favor of `gh auth status` and 5-profile runtime detection (`ci`, `termux`, `cloud-vm`, `container`, `workstation`) with workstation-mutation refusal; extended `FORBIDDEN_PATTERNS`, `REQUIRED_FILES`, and `< 300`-line Python checks in `playbooks/scripts/verify-lexicon-completeness.py`; added `.agents/scripts/run-lexicon-hook.sh`, updated `.agents/hooks.json`, refactored `.agents/scripts/session-start-lexicon.py` (`< 4 KB`, environment guidance, dual `hookSpecificOutput`/`injectSteps` schema) and `.agents/scripts/stop-verify-git.py` (dual `systemMessage`/`decision` schema), and added `.agents/scripts/test_hooks.py` wired into `.github/workflows/ci.yml`; added `.editorconfig`, `.agents/environment.json`, and Environment C in `docs/ENVIRONMENTS.md`; tightened on-demand skill routing in `.agents/rules/*` + `governance-details.md` (`AGENTS.md` `46 <= 70` lines); and rotated `BB-010` unchanged to `memory/archive/BLACKBOX-BB-010.md`.
- **Verification:** `verify-lexicon-completeness.py` (`167` mandatory artifacts, `0` leaks), `render-agent-files.py --check` (`4/4` up to date), `verify-skills-lock.py` (`36` pinned skills), `unittest discover -s .agents/scripts -p 'test_*.py' -v` (`15/15` passed with POSIX `sh`, `< 3 KB` SessionStart payload), `bash -n`/`sh -n` on `.agents/scripts/run-lexicon-hook.sh` and `.githooks/pre-commit`, and `apps/core-web` `npm test` (`97/97` incl. `10/10` README/SVG checks) passed; local `shellcheck` binary absent on Windows and enforced in Linux CI (`ci.yml`).

### [BB-063] 2026-12-16 09:50 (CET) – [SYNAPSE-CORE-P2C / UI / v2.5.1] Fix Project-ID Mid-Word Wrap in Embedded UI Inline Rename
- **Actor:** Antigravity (Gemini)
- **Type:** `UI` | `TEST`
- **Affected Modules:** `SYNAPSE-CORE-P2C` | `ARCH-LEXICON`
- **Goal / Context:** Eliminate mid-word wrapping of project ID slugs (`"observability"`) in the `projects-rename` desktop table when another row opens inline rename `<input>` controls, and prevent compact `390` px line breaks inside the `projects.create_subtitle` slug pattern token.
- **Completed Steps:** Added `.syn-project-id` (`word-break: normal; overflow-wrap: break-word` declared after `.syn-ref` to prevent `min-content` collapse while preserving block-level wrapping) and compact `.syn-table-input` sizing in `ui/src/styles.css`; applied `.syn-project-id`, `.syn-table-input` (`size={12}` / `size={20}`), and `<span className="syn-nowrap">` wrapping of `([a-z0-9][a-z0-9-]{2,63}).` in `ui/src/components/ProjectsAndTokensViews.tsx`; added a focused regression test in `ui/src/__tests__/layout.test.ts`; rebuilt `internal/ui/static/`; and rotated `BB-009` unchanged to `memory/archive/BLACKBOX-BB-009.md`.
- **Verification:** `cd ui && npm ci && npm run typecheck && npm test && npm run build` passed (`96/96` combined tests; `41/41` UI-only tests at `99.40%` instrumented line coverage; `0` `internal/ui/static` drift), `go test -cover ./internal/ui` passed (`95.0%` coverage; local `-race` skipped on Windows without `gcc`, authoritative in Linux CI), `GOOS=linux go vet` across all 4 modules and 4-platform `CGO_ENABLED=0 go build ./cmd/synapse` passed, `node scripts/ui-check/run.mjs` passed **`136/136 clean, 0 failing, 0 warnings`** (`0` `axe` violations, `0` overflow findings, `test-results/ui-check/20261216T084509Z/summary.md`) with before/after `projects-rename` screenshots visually verified at `1440` and `390` px (`de`/`en`), and governance/clean-room gates passed.

### [BB-062] 2026-12-15 14:40 (CET) – [CORE-WEB / v2.5.1] Compact Dashboard Layout
- **Actor:** Synapse
- **Type:** `UI` | `TEST`
- **Affected Modules:** `CORE-WEB`
- **Goal / Context:** Restore usable dashboard width at 390 px without changing desktop defaults or security behavior.
- **Completed Steps:** Collapse navigation and close Copilot at compact breakpoints, overlay expanded side panels, constrain flex widths, wrap header and canvas controls, and remove sidebar layout animation. Add stable width/toolbar/interaction regression assertions and axe scans at both widths. Complete five missing dictionary phrases blocking English product captures; regenerate documented screenshots. Rotate BB-008 unchanged.
- **Verification:** Build, lint, types, 97/97 unit tests and 6/6 E2E passed. Axe has no baseline regression: mobile three contrast nodes, desktop 13 existing nodes. German smoke and English product screenshots at 390/1440 px directly inspected; rail, header and toolbar reachable. High-severity audit gate passed with one moderate Next.js advisory group; no dependency changes. Final E2E repeated after dictionary/format changes: 6/6 passed. Go test/vet passed in four modules; local race coverage blocked by disabled cgo. Focused format and governance gates passed. CI pending; no merge claimed. P3b Health tab and remaining scope stay open.

### [BB-061] 2026-12-15 10:50 (CET) – [UI / v2.5.1] Accessible Health Uptime Preview
- **Actor:** Synapse
- **Type:** `UI`
- **Affected Modules:** Embedded Go Core UI, status snapshot preview, browser registry
- **Goal / Context:** Expose the existing 30-day health uptime without inventing observations or changing shadow-mode authority.
- **Completed Steps:** Optional snapshot types, localized UTC helpers, symbol-coded bars, native keyboard-accessible daily details and explicitly synthetic mixed-state browser fixture. No dependencies or backend changes.
- **Verification:** UI 95/95, typecheck/build passed; UI-only instrumented lines 99.40%, uptime helper 100% (not component coverage). Full browser matrix 134/136 clean, two existing project warnings, zero failures/axe/overflow; four representative status desktop/mobile images visually reviewed without clipping. Four-module Go test/vet and Core-Web lint/types/tests passed. Local race gate blocked by disabled cgo; CI remains authoritative. README assets unaffected: this embedded preview is not a screenshot-covered Core-Web view. Health tab and P3b remain open.


### [BB-060] 2026-12-14 23:00 (UTC) – [ARCH-LEXICON / v2.5.1] Scoped Governance Inventory and Honest Evidence
- **Actor:** Engineering agent
- **Type:** `ARCHITECTURE` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Apply approved governance maintenance without changing merge policy, protected ADRs, runtime code, dependencies or historical entries.
- **Completed Steps:** Added canonical scoped read-first manifest and deterministic ADR/skill inventory with lock/folder/category/index drift checks and unit/integration tests, reached through the existing renderer check without workflow edits. Confirmed 28 third-party plus 8 local skills correctly total 36. Replaced stale ADR ceilings with decisions-index references; made README assets/live metadata checks impact-based and separated screenshots, automated axe and actual visual inspection with explicit skipped-step/follow-up evidence.
- **Verification:** After merging current main: eight inventory tests, renderer, skills-lock, lexicon, four-module Go tests/vet, core-web typecheck and 97 tests passed; lint retained seven baseline warnings. Embedded browser regression: 126/128 clean, zero failures and two existing text warnings (`test-results/ui-check/20261215T083157Z/summary.md`); no new visual inspection claim. Local race coverage could not execute because cgo is disabled; CI remains authoritative. Protected paths and runtime implementation were not edited by this conflict resolution. PR Final E2E repeated after dictionary/format changes: 6/6 passed. Go test/vet passed in four modules; local race coverage blocked by disabled cgo. Focused format and governance gates passed. CI pending; no merge claimed.

### [BB-059] 2026-12-14 21:55 (UTC) – [ARCH-LEXICON / v2.5.1] Slice2 UTC Uptime Backend
- **Actor:** Engineering agent
- **Type:** `FEATURE` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Split Slice2 into bounded backend and UI parts; this part does not deliver the Health tab or bars.
- **Completed Steps:** Added sample-weighted 30-day UTC buckets (today plus 29 days), nullable no-data ratios and future-sample exclusion. Core forwards uptime only for health sources. Status renderer validates consecutive dates and finite ratios, allowlists uptime fields and includes them in deterministic hashes. No dependencies, migrations or protected-path changes.
- **Verification:** Focused race coverage store 91.0%, statussvc 96.2%, status 97.7%. Full coverage script ran all 33 first-party packages at >=90% and failed only for the authorized excluded third-party flatted (0%); no script change. Four-module vet, changed-file gofmt and diff check passed. Core-web typecheck and 97/97 tests, README 10/10, diagram check 10/10, repo settings 25/25 passed. Browser regression 126/128 clean, 2 existing warnings, 0 failures (`test-results/ui-check/20261214T215055Z/summary.md`); no visual inspection claim. CI/merge pending.
- **Remaining:** Health UI, accessible uptime bars, localization and expanded browser fixtures/registry; Slice2 and P3b remain open.
