# ⬛ GLOBAL MEMORY BLACKBOX — Chronological Engineering Log & ADRs

> **PURPOSE & ORDERING CONVENTION:**  
> `BLACKBOX.md` is the central, append-only long-term engineering log and Architecture Decision Record of **Synapse (`SolidStateNetwork/Synapse`)**.  
> - **Append-Only, Newest First (Top):** Historical entries are never rewritten in place; every new `[BB-XXX]` entry (`highest existing ID + 1`) is prepended at the **top** of the Chronological Engineering Log so `.agents/scripts/session-start-lexicon.py` surfaces the top context accurately.  
> - **650-Line Cap & Archive Rotation:** Keep `memory/BLACKBOX.md` at or below **`650` lines**; when exceeded, move the oldest log entries (never the header, template, or ADR table) to [`memory/archive/BLACKBOX-BB-001-to-BB-0NN.md`](./archive/README.md) and link the archive file here (currently: none rotated).

---

## 📝 Template for New Blackbox Entries

```markdown
### [BB-XXX] YYYY-MM-DD HH:MM (TZ) – [MODULE / VERSION] Concise Change Summary
- **Actor:** <AI Model / Agent / Developer>
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `TEST` | `RELEASE`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-GATEWAY` | `AXON-AGENT` | `AI-ORCHESTRATOR` | `MCP-SERVER` | `BRAIN-VAULT` | `CORE-WEB` | `CONTAINER-LAB`
- **Goal / Context:** Why was this change introduced?
- **Completed Steps:** Which files, Go packages, or TypeScript modules were created or updated?
- **Verification:** Test results, coverage metrics (`>= 90%` Go / `58/58` TS), line-count audit (`< 500` Go / `< 600` TS) & CI status.
```

---

## 🏛️ Architecture Decision Records (ADRs)

| ADR ID | Decision | Rationale |
| :--- | :--- | :--- |
| **ADR-001** | **Strict Core ("The Brain") & Muscle ("The Hands") Separation Over Outbound mTLS 1.3 + Yamux** | Eliminates the need for inbound firewall ports on managed Linux nodes and completely isolates the AI control plane (including `Secrets.enc`) from code execution on managed hosts. |
| **ADR-002** | **Deterministic Self-Lockout Guard & 3 Autonomy Tiers (`TIER_1`–`TIER_3`) in the Agent** | Security must never rely solely on LLM system prompts. `axon` deterministically blocks commands targeting its own PID/firewall (`ERR_SELF_PROTECTION_VIOLATION`) and enforces canonical workspace jails (`TIER_2`) or human approval (`TIER_3`) in code. |
| **ADR-003** | **100% Full-Stack AI & Model Context Protocol (`MCP`) Tool Parity** | Every feature in the web cockpit is simultaneously available as a typed tool in the internal AI Orchestrator and over `/api/mcp` (`JSON-RPC 2.0`) for external AI clients (Claude, Cursor, Windsurf). |
| **ADR-004** | **Automatic Pre-Flight Time-Machine Checkpoints (`chk-...`) Before Every Mutation** | Before every blueprint deploy, GitOps rollout/teardown, custom service deploy, live-code hot-reload, firewall update, and OTA system update, a restorable snapshot is automatically created to guarantee 1-click rollbacks. |
| **ADR-005** | **Strict Modularization & Coverage Gates (`< 500` Lines Go, `< 600` Lines TS/TSX, `>= 90%` Go Coverage, `0` `any` Types)** | Prevents monolithic files, keeps context windows focused for AI agents, and enforces durable code quality through automated CI and pre-commit checks. |
| **ADR-006** | **Public Clean-Room Policy, Strict Single-Repo Scope & Local 2-Container Lab (`containers/`)** | As a standalone public repository, Synapse contains zero real server IPs, zero local user paths (`/home/<user>`), zero secrets, and zero cross-repo coupling. End-to-end development and verification run inside two isolated local containers (`synapse-core` + `synapse-muscle`). |
| **ADR-007 to ADR-026** | **Synapse Single-Binary Rebuild Decisions (`D1`–`D11`, `E2`, `E14`, `E17`, `E19`, `R14`, `Z8`)** | ADR-007 to ADR-026: see [`docs/adr/`](../docs/adr/) and [`docs/DECISIONS.md`](../docs/DECISIONS.md). |

---

## 📜 Chronological Engineering Log (Newest First)

#### [BB-054] Engine continuation — 2026-12-14 (UTC)
- **Completed:** Stateless `modules/health` HTTP/TCP/TLS engine, rights `[]`, token-guarded endpoints and Unix/loopback process contract tests. Shared guard, strict TLS with injectable clock/private roots, HEAD/GET fallback with 4 KiB bound, no proxies/redirects, 50-target/1 MiB limits, ordered output, global eight-probe slots and largest-timeout-plus-two-second batch deadline.
- **Verification:** Focused engine `go test -race -coverprofile=test-results/health-coverage.out ./modules/health` passed (`98.1%`); synthetic-clock tests verify worker joining, cancellation and concurrent-batch limits. `npm run repo:check`: 25/25 match. Inventory enumerated across four modules: 32 packages. No browser rerun or full-slice gate claim in this part.
- **Remaining:** CLI dispatch, supervisor registration, migration/persistence/scheduler/API/events/status integration and smoke acceptance. Draft #31 remains open; no merge and no completed Slice1/P3b claim.

### [BB-054] 2026-12-14 18:00 (UTC) – [ARCH-LEXICON / v2.5.1] P3b Slice1 Shared Probe-Guard Foundation
- **Actor:** Engineering agent
- **Type:** `ARCHITECTURE` | `SECURITY` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Split Slice1 into independently reviewable parts rather than exceed the file budget; this part does not deliver health.
- **Completed Steps:** Extracted widgets URL/IP/DNS/dial policy to stdlib-only `internal/probeguard` with compatibility wrappers and unchanged existing widgets tests. ADR-027 explains why shared non-wire utilities do not violate the contract's cross-module-import prohibition; no module imports another. Updated package inventory to 31.
- **Verification:** Focused `go test -race -cover ./internal/probeguard ./modules/widgets` passed: `98.5%` and `97.0%`. Full first-party race/coverage passed (`31/31 >=90%`); the unchanged unfiltered script reports only excluded third-party flatted (`0%`). Four-module vet, changed-Go gofmt, governance/lock/lexicon, core-web TypeScript and `97/97` tests, repo `25/25`, lint (7 baseline warnings), high-level audit (1 moderate finding) and diagram check passed. Browser `126/128` clean, 2 existing text warnings, 0 failures/axe/overflow/console findings; visual inspection unavailable. CI pending. WIP budget handoff: health engine, migration `0005`, persistence/API/events and smoke acceptance remain open; no merge claimed.

#### [BB-053] Completion follow-up — 2026-12-14 (UTC)
- **Context:** Supersedes the WIP/STOP status below without rewriting the historical handoff. PR #30 contains Slice0 only. The project owner accepted the 15 unchanged formatting findings on main `d16c8b9` as baseline; only touched/new Go files require gofmt (none in this PR). No baseline or protected files were changed.
- **Verification re-executed:** Embedded UI `npm ci`, `npm test` (`93/93`), `npm run typecheck`, build and static-asset drift passed. UI-only Node tests with `--test-coverage-lines=90`: `38/38`, `99.59%` aggregate lines; `viewHelpers.ts` `100%`. Mixed Node coverage remains `89.59%`: browser callbacks execute outside Node instrumentation, and orchestration paths also remain untested; this is not claimed as full UI-component coverage. No test command or threshold was weakened.
- **Browser:** `node scripts/ui-check/run.mjs`: `128` rows, `126` clean, `2` existing desktop project-ID wrapping warnings, `0` failures, axe violations, overflow or console/request errors (`test-results/ui-check/20261214T171828Z/summary.md`). Visual inspection unavailable; automated checks do not substitute for a visual review.
- **Other gates:** Core-web TypeScript, `97/97` tests, lint (`7` baseline warnings), high-severity audit (`1` moderate advisory), build, smoke `1/1`, E2E `6/6`, README suite `10/10`, diagram check `10/10`, repo settings `25/25`, governance/lock/lexicon, four-platform Go builds and four-module vet passed. Coverage script detects dependency `node_modules/flatted` at `0%`; explicit first-party race/coverage runs passed for all `30` packages (`>=90%`), retaining the previously authorized dependency exclusion. No claim that the unfiltered script passed.

### [BB-053] 2026-12-14 17:41 (CET) – [CORE-WEB / v2.5.1] Slice0 Widget-Edit Focus and Named Status Forms (WIP; STOP)
- **Actor:** Documentation agent (main-agent handoff)
- **Type:** `UI` | `TEST`
- **Affected Modules:** `CORE-WEB`
- **Goal / Context:** Record Slice0 work in progress on `fix/ui-edit-form-focus`; no PR or merge yet, and no completed delivery claimed.
- **Completed Steps:** Recorded the handed-off widget-edit focus/scroll handling, reduced-motion support, Escape cancellation and focus return. Status forms only receive accessible names and remain permanently visible; no status-form toggle workflow is claimed.
- **Verification:** Results supplied by the main-agent handoff, not re-executed in this documentation-only run: `ui` `npm ci`, `npm test` (`93/93`) and build successful; `viewHelpers` `100%` line coverage, aggregate Node coverage including scripts `89.59%` (below `90%`). Browser matrix: `128` combinations, `126` pass, `2` warnings (`projects-rename`, `observability`, desktop), `0` failures, `0` axe violations; summary: `test-results/ui-check/20261214T163741Z/summary.md`. Core-web TypeScript check and `97/97` tests passed; `repo:check` `25/25`; governance gates green. Go race/coverage: all `30` first-party packages `>= 90%`; `flatted` excluded by explicit project-owner order; `go vet` passed across all `4` modules.
- **STOP / Remaining:** `gofmt -l` lists `15` unchanged pre-existing files, including taboo paths; the main agent reports the exact list. No reformatting or taboo-path changes here. No gates, builds, browser checks or Git operations were performed in this documentation-only run; Slice0 remains WIP.

### [BB-052] 2026-12-14 08:30 (CET) – [CORE-WEB / v2.5.1] Committed Embedded-UI Browser Check `scripts/ui-check/` & Table/Focus Fixes at 390 px
- **Actor:** OpenCode + Claude Sonnet 5.5 (continuation of an interrupted Antigravity run; its uncommitted work was kept and finished)
- **Type:** `TEST` | `UI` | `ARCHITECTURE`
- **Affected Modules:** `CORE-WEB` | `ARCH-LEXICON`
- **Goal / Context:** Every run that changes the embedded UI (`ui/` → `internal/ui/static`) must end with Playwright screenshots of every changed view at `1440`/`390` px, a visual inspection, and a WCAG 2.1 AA `axe` run. Until now each run wrote its own throwaway script, so coverage differed per run (first P3a pass: 8 views, missed 390 px table defects; follow-up: 48 views). This change commits one reusable check and fixes the defects it found.
- **Completed Steps:**
  1. `scripts/ui-check/` (ESM, Node ≥ 20, no new dependencies; Playwright and `@axe-core/playwright` resolved from `apps/core-web` via `createRequire`): `run.mjs` CLI/orchestration, `args.mjs` flag parsing, `server.mjs` temp build/start of `synapse` (`CGO_ENABLED=0 go build ./cmd/synapse`, `--listen 127.0.0.1:0 --data-dir <tmp> --modules echo,widgets,status`), `bootstrap.mjs` first-start setup + REST seed over `/api/v2` (projects, 6 widgets incl. an admin-only tile, populated + empty status page with open/resolved incidents; random per-run passwords, fixtures only `192.0.2.x`/`example.com`/`*.invalid`/`127.0.0.1`), `catalog.mjs` translation-catalog reader for `de`/`en` selectors, `views.mjs` declarative registry of 20 views, `checks.mjs` axe/overflow/text-clipping/console checks, `matrix.mjs` group runner, `report.mjs` `result.json`/`summary.md`/`latest.{json,md}`, `browser.mjs` context factory, plus `*.test.mjs` unit, `TabID`-registry drift and real-browser self-tests (fixture page with deliberate `color-contrast` + overflow proves detection, exit `1`; clean fixture passes).
  2. Flags: `--url` (existing instance), `--binary`, `--no-build`, `--build-ui`, `--modules`, `--widths`, `--langs`, `--roles`, `--views`, `--out`, `--warn-only`, `--keep-server`; exit codes `0`/`1`/`2`.
  3. `ui/package.json`: `"ui:check": "node ../scripts/ui-check/run.mjs"`; `npm test` now also runs `node --experimental-strip-types --test --experimental-test-coverage "../scripts/ui-check/*.test.mjs"`.
  4. `ui/src/components/DashboardViews.tsx` + `ProjectsAndTokensViews.tsx`: every data table got `syn-table-stack` (stacked labelled rows below `640 px`), `scope="col"` headers, `data-label` on every `<td>`, `role="region" tabIndex={0} aria-labelledby` on `.syn-table-wrap` scroll regions, `syn-mono syn-ref`/`syn-nowrap` for IDs/timestamps so monospace cells never break mid-word; the audit table moved from a shared `syn-grid` row to a full-width `syn-stack` card. Ratchets added in `ui/src/__tests__/layout.test.ts`.
  5. Governance: `.agents/rules/70-final-report.md` (rendered into `AGENTS.md`) names `node scripts/ui-check/run.mjs` as the mandatory check for embedded-UI changes and its `summary.md` as report input; `.agents/skills/synapse-ui/SKILL.md` section 4 documents the standard path (core-web keeps `npm run e2e`/`e2e:smoke`); `docs/DEVELOPMENT.md` gate list and `docs/ENVIRONMENTS.md` platform matrix (Linux executed, Termux via `~/bin/synapse-browser` node mode documented only, Windows paths noted) updated; `skills-lock.json` re-hashed.
- **Verification:** `node --test "scripts/ui-check/*.test.mjs"` → `51/51` pass (incl. real-browser fixture self-test); `cd ui && npm test` → `79/79` pass; `cd ui && npm run build && git diff --exit-code internal/ui/static` → clean after committing rebuilt `app.js`; `python3 .agents/scripts/render-agent-files.py --check` OK; `python3 .agents/scripts/verify-skills-lock.py` OK; `python3 playbooks/scripts/verify-lexicon-completeness.py` OK; `cd apps/core-web && npm test` → `97/97` pass; `npm run repo:check` → all 25 settings match; `go build ./... && go vet ./...` clean.
- **Browser check result (this run):** `node scripts/ui-check/run.mjs` on `feat/embedded-ui-browser-check` → `112` view rows (20 views × 1440/390 px × de/en × admin/operator/anonymous as applicable), `106` clean, `0` failing, `6` warnings (all `warn` text heuristics: one `mid-word` on `p.syn-subtitle` in `projects`/`projects-rename` at `390` px — the long German/English ID-format hint wraps — and one `mid-word` on a `td.syn-mono.syn-ref` project ID `observability` at `1440` px), `0` axe violations (WCAG `wcag2a`,`wcag2aa`,`wcag21a`,`wcag21aa`), `0` overflow findings, `0` console/request errors, runtime `65 s`. Before the `ui/` fixes the same matrix on `e98d931` showed `16` failing rows, `8` axe violations, `16` overflow findings (`test-results/ui-check/20261214T051056Z/`); after the fixes `20261214T071408Z/` is clean apart from the 6 warnings. Screenshots: `test-results/ui-check/20261214T071408Z/shots/` (`112` PNGs). Negativtest (`--url` on a fixture page with deliberate `color-contrast` + wide table): exit `1`, `1` axe violation + `510 px` document overflow + `5` off-viewport elements + `1` scrolling container reported (`/tmp/uic-neg/`). `--url` mode on a spawned instance: `16` rows, `15` pass/`1` warn, seeded/mutating/setup views correctly skipped (`/tmp/uic-url/`). Filtered run `--views widgets,status --widths 390 --langs de` → `4/4` clean (`20261214T071732Z/`).
- **Screenshot inspection caveat:** this continuation ran with OpenCode + Claude Sonnet 5.5, whose model has no image input, so the `112` PNGs could not be visually inspected by the agent; correctness relies on the automated checks (axe, overflow, console) plus the committed `checks.browser.test.mjs` fixture self-test. Termux and Windows flows are documented in `scripts/ui-check/README.md` / `docs/ENVIRONMENTS.md` but were not executed here.
- **Known warnings kept (not fixed):** the `projects.subtitle` mid-word wrap at `390` px is a long explanatory sentence, not a defect; the `observability` project-ID wrap at `1440` px inside `syn-ref` (`overflow-wrap:anywhere`) is intentional for long IDs.

### [BB-051] 2026-12-13 23:41 (CET) – [ARCH-LEXICON / v2.5.1] Saved Final Report Mandatory for Every Run, Quota-Aware Early Report, Stop-Hook Report Reminder
- **Actor:** Grok Bot (Synapse executor)
- **Type:** `ARCHITECTURE` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** A tiny headless Antigravity run ("Antworte nur mit OK") after `BB-050` wrote a chat-only summary but saved no report file under `test-results/reports/`, and the first P3a run ended without a report when it hit the `5`-hour usage limit.
- **Completed Steps:**
  1. Tightened `.agents/rules/70-final-report.md` (rendered into `AGENTS.md`, `46` lines `<= 70`): the German final report in chat and the saved file `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` are mandatory for every run regardless of size, including read-only, analysis, question-only, and tiny tasks; the short form of `docs/REPORT_TEMPLATE.md` is allowed for small tasks, and a chat-only summary does not count.
  2. Added quota/time-limit guidance: when a run is about to hit a usage quota, rate limit, or time limit, it writes and saves the report early (a partial report marked `unvollständig` is acceptable) and updates it before finishing.
  3. `.agents/scripts/session-start-lexicon.py` now writes a gitignored session marker `test-results/.synapse-session-start`; `.agents/scripts/stop-verify-git.py` reminds the agent once (decision `continue`, only on the first stop attempt) when no `.md` report newer than the marker exists. Without a marker the check is skipped, and any error fails open, so legitimate runs are not blocked repeatedly.
- **Verification:** Hook scripts exercised locally (missing report -> reminder; saved report -> stop; `executionNum` `2` -> stop); headless `agy` run; `render-agent-files.py --check`, `verify-skills-lock.py`, `verify-lexicon-completeness.py`, and PR CI.

### [BB-050] 2026-12-13 23:32 (CET) – [ARCH-LEXICON / v2.5.1] Portable Antigravity Hook Commands & Correction of the `[BB-048]` Browser-Verification Record
- **Actor:** Grok Bot (Synapse executor)
- **Type:** `ARCHITECTURE` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** The Antigravity lifecycle hooks in `.agents/hooks.json` never ran on Linux machines that provide only `python3`: both commands invoked bare `python` and referenced `./.agents/scripts/...`, while hook commands run with the directory containing `hooks.json` (`.agents/`) as working directory. Separately, the `[BB-048]` verification text was rewritten by the follow-up browser-verification run in a way that suggests the first P3a run performed no `axe` check.
- **Completed Steps:**
  1. Changed both hook commands to `python3 ./scripts/<hook>.py || python ./scripts/<hook>.py`: `python3` first (Linux, Termux), falling back to `python` where only `python` exists (typical Windows installs). `||` works in `sh -c` (Unix) and `cmd /c` (Windows), the two shells Antigravity uses for hooks.
  2. Correction to `[BB-048]` (recorded here because the log is append-only and historical entries are not rewritten): the first P3a Antigravity run (Claude) did execute a Playwright/Chromium + WCAG 2.1 AA `axe` check of the embedded Widgets and Status tabs at about `22:42` (CET) on `2026-12-13` (`8` views: admin/operator, `1440`/`390` px, dark scheme, `de`). The first pass found `1` violation (scrollable status table region not keyboard-focusable at `390` px), which was fixed by making the `.syn-table-wrap` containers focusable labelled regions; the re-run reported `8/8` views clean. The original `[BB-048]` line "manual WCAG 2.1 AA axe on both tabs (`8/8` views, `0` violations at `1440`/`390` px)" was therefore accurate for that run.
  3. The later follow-up verification extended the check to `48` views (adding edit form and delete dialogs, emulated light scheme, and `en`) and found compact-viewport layout defects at `390` px that the `8`-view check had not caught; these were fixed in `0feab55`. The first run saved no final report under `test-results/reports/` because it was aborted by the account's `5`-hour usage limit while waiting for PR CI; the report was written by the follow-up run.
- **Verification:** Hook commands executed locally with `sh -c` from `.agents/` using only `python3` and using only `python` (valid JSON output, exit `0`); headless `agy` run in the repository checked for hook errors in the CLI log; `render-agent-files.py --check`, `verify-skills-lock.py`, `verify-lexicon-completeness.py`, and PR CI.

### [BB-049] 2026-12-13 23:25 (CET) – [ARCH-LEXICON / v2.5.1] Model-Independent Mandatory Browser Verification & Final Report Rule
- **Actor:** Grok Bot (Synapse executor)
- **Type:** `ARCHITECTURE` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Make the end-of-run browser verification (Playwright screenshots at desktop and mobile widths plus WCAG 2.1 AA `axe`) and the saved German final report mandatory for every model. The always-loaded `AGENTS.md` required the final report but named no mandatory browser verification; that expectation lived only in the `synapse-ui` skill and in task files, where it could be phrased as conditional ("if the environment allows").
- **Completed Steps:**
  1. Extended `.agents/rules/70-final-report.md` (rendered into `AGENTS.md`): rules apply identically to every model (Gemini, Claude, GPT, others); every run that changes UI must itself finish with Playwright/Chromium screenshots of every changed view at `1440` px and `390` px, a visual inspection with fixes, and a WCAG 2.1 AA `axe` run; the check is mandatory and task files cannot weaken it.
  2. Documented where to run it: Playwright directly on a Linux box, desktop PC, or CI; on Termux only via `~/bin/synapse-browser` in `proot-distro` Ubuntu; sequential execution; impossible checks reported as `übersprungen (<Umgebung>: <Grund>)`.
  3. Added an explicit ban on claiming browser checks, `axe` runs, tests, or gates in Blackbox entries, PRs, commits, memory files, or reports unless they were actually executed in the run.
  4. Added a `Browser-Verifikation` row to section 6 of `docs/REPORT_TEMPLATE.md`; regenerated `AGENTS.md` (`45` lines `<= 70`).
- **Verification:** `render-agent-files.py --check`, `verify-skills-lock.py`, `verify-lexicon-completeness.py`, and the PR CI checks (results recorded in the PR).

### [BB-048] 2026-12-13 22:46 (CET) – [SYNAPSE-CORE-P3A / v2.5.1] `widgets` & `status` Read-Only `module.v1` Shadow Modules with Core-Mediated Persistence (`ADR-026`)
- **Actor:** Antigravity (Claude)
- **Type:** `FEATURE` | `ARCHITECTURE` | `UI` | `TEST`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Deliver the first productive `module.v1` modules of `P3` as opt-in shadow modules next to the unchanged stack (Uptime Kuma, Beszel, and the legacy public-status exporter stay active), without a Store broker for modules (`N4`) and without any public endpoint.
- **Completed Steps:**
  1. Recorded `ADR-026` (Core-mediated persistence, opt-in shadow mode, `widgets` `rights: []`, `status` `events:consume`, SSRF probe policy, `CallJSONWithTimeout`, provisional `health.check.*` payload, open TLS-insecure question) and indexed it in `docs/DECISIONS.md`.
  2. Added stateless modules `modules/widgets` (`POST /v1/probe`, always `200`, `<= 50` targets, `<= 8` parallel, dial-time IP guard, no proxies/redirects, fixed `error_class`) and `modules/status` (idempotent `POST /v1/events`, `POST /v1/snapshot` with state ranking, sorting, sanitizer, deterministic SHA-256 `content_hash`), both passing `modulecontract.RunTestSuite` over Unix socket and loopback HTTP.
  3. Added forward-only migration `0004_p3a_widgets_status.sql`, `internal/store/{widgets_items,status_data}.go`, `internal/widgetsvc` (validation, role filter, `5 s` scheduler, coalesced refresh, `widgets.target.offline`/`online` events, audit), `internal/statussvc` (pages/components/incidents, state resolution, `health.check.*` consumer, `status.snapshot.published`), and `Supervisor.CallJSONWithTimeout` in `internal/modules`.
  4. Added `/api/v2/widgets*` and `/api/v2/status/pages/*` handlers (session auth, CSRF on mutations, admin-only writes, `"mode":"shadow"`, `503` without module) with only new route cases and `Dependencies` fields in `internal/api/server.go`, plus `cmd/synapse/modules_wiring.go` (subcommands `widgets`/`status`, registration only when enabled, default stays `echo`).
  5. Extended the embedded UI with bilingual `Widgets` and `Status` tabs (`277` keys, informal `du`, `ConfirmModal`, no iframes, `0` new hex literals), `DELETE` in `requestApiV2`, `viewHelpers.ts`, a compact-viewport layout for the status tables found by the browser verification (stacked labelled rows below `640 px` instead of hidden columns behind horizontal scroll, non-wrapping badges and timestamps, no mid-word breaks in internal references, empty-state text instead of an empty snapshot list, guarded by `layout.test.ts`), and rebuilt `internal/ui/static/`; updated module READMEs, `docs/{ROADMAP,ARCHITECTURE,DEVELOPMENT}.md`, `README.md`, `CHANGELOG.md`, `memory/{PROJECT_STATE,MILESTONES}.md`.
- **Verification:** `verify-go-coverage.sh` with `-race` (`30/30 >= 90.0%`; new: `modules/widgets` `97.7%`, `modules/status` `97.5%`, `internal/widgetsvc` `97.6%`, `internal/statussvc` `96.8%`, `internal/store` `91.6%`, `internal/modules` `91.2%`, `internal/api` `92.8%`, `cmd/synapse` `90.8%`), `go vet` across 4 modules, 4-platform `CGO_ENABLED=0` builds, `ui` `npm test` (`24/24`) + `tsc --noEmit` + drift-free build, `core-web` `npm test` (`97/97`), `tsc`, `lint` (`0` errors, `7` baseline warnings), `npm audit --audit-level=high`, `build`, `e2e:smoke` (`1/1`), `e2e` (`6/6`), binary smoke test (`17/17`: probes online/offline, `widgets.target.offline` outbox event, leak-free snapshot, default start `503`), Playwright/Chromium browser verification of both tabs against a seeded local binary (`48` views: widgets list/edit form/delete dialog and status empty page/populated page/delete dialog at `1440`/`390` px, dark and emulated light color scheme, `en`/`de`; WCAG 2.1 AA axe `wcag2a`/`wcag2aa`/`wcag21a`/`wcag21aa` `0` violations before and after the layout fix; `0` document-level horizontal overflow at `390` px after the fix), `verify-lexicon-completeness.py`, `render-agent-files.py --check`, `verify-skills-lock.py`, `readme:diagrams:check`, and `repo:check` green.
### [BB-047] 2026-12-11 23:40 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.1] Product-Showcase README, `--syn-*` Hero-Banner & Operator-Workflow Light/Dark SVGs & Pinned `copywriting` Skill
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `UI` | `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** Transform `README.md` into a benefit-first product showcase for first-time visitors (`0` raster images, expandable `<details>` technical depth, and exclusively `--syn-*` Light/Dark SVGs `<= 900 px`), vendor and lock the MIT-licensed `copywriting` skill, and synchronize governance rules, docs, and offline tests.
- **Completed Steps:**
  1. Audited and vendored `coreyhaines31/marketingskills@64d38bd2457a813a7c8db1f2f7d0a0cd87bdecb1` (`skills/copywriting` + `LICENSE`, `MIT`, `0` runtime dependencies or clean-room leaks) into `.agents/skills/copywriting/`, pinned it in `skills-lock.json` (`36` locked skills) and `.agents/skills/{THIRD_PARTY_NOTICES,README}.md`, updated `.agents/rules/{60,70}*.md` and `.agents/rules/reference/governance-details.md` (`AGENTS.md` regenerated at `41` lines `<= 70`), and upgraded `.agents/skills/synapse-readme/SKILL.md` to the zero-raster Product-Showcase Standard (`copywriting` -> `humanizer` -> `pretty-mermaid` / `readme:svgs`).
  2. Extended `scripts/readme/{build-svgs,svg-diagrams,svg-primitives}.mjs` (`0` hex literals) to generate `docs/readme/hero-banner-{light,dark}.svg` (`viewBox="0 0 900 220"`, `rx="8"`, WCAG 2.1 AA `>= 6.18:1`–`19.19:1` contrast, `<title>`/`<desc>`, SHA-256 stamp) alongside `social-preview.svg` (`1280x640`), added `scripts/readme/diagrams/operator-workflow.mmd` (`flowchart LR`, `6` nodes, `2`–`3` words/node) rendered via `npm run readme:diagrams` (`beautiful-mermaid@1.1.3` -> `viewBox="0 0 830.2 182.5"` `<= 900`), added `readme:diagrams:check`, and visually verified all 6 Light/Dark PNG previews in Chromium.
  3. Rewrote `README.md` (`149` lines `<= 220`, `0` raster images, `0` raw Mermaid fences, `0` em-dashes/emojis/prose exclamation marks, `<= 30`-word sentences, `6` `<details>` blocks, and 3 `<picture>` SVG pairs: `hero-banner`, `operator-workflow`, `architecture`), moved the `docs/readme/shots/dashboard-{1440,390}-dark.png` UI reference `<picture>` to `docs/DEVELOPMENT.md`, and updated `apps/core-web/tests/{readme.test.ts,readme-visuals.helpers.ts}` (`593` and `558` lines `< 600`) and `playbooks/scripts/verify-lexicon-completeness.py` (`290` lines `< 300`).
- **Verification:** `readme.test.ts` (`10/10` + `3/3` Red/Green counter-proofs), `architecture.test.ts` (`5/5`), `core-web` `npm test` (`97/97`), `npx tsc --noEmit`, `npm run lint`, `npm run format:check`, `readme:svgs`, `readme:diagrams` & `readme:diagrams:check` (`10` SVGs verified), `verify-lexicon-completeness.py` (`162` artifacts), `render-agent-files.py --check` (`AGENTS.md` `41` lines), `verify-skills-lock.py` (`36` skills), and `repo:check` green.

### [BB-046] 2026-12-11 16:05 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.1] README Visuals Polish: English Dark-Theme Screenshots & `pretty-mermaid` `--syn-*` Light/Dark Diagram SVGs
- **Actor:** Antigravity (Gemini)
- **Type:** `UI` | `ARCHITECTURE` | `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** Switch `README.md` product preview screenshots from default German to verified English (`localStorage["synapse_ui_locale"] = "en"`) and replace GitHub's unstyled built-in Mermaid box rendering across `README.md` and `docs/` with rounded, `--syn-*`-themed Light/Dark SVG diagrams rendered deterministically via `beautiful-mermaid@1.1.3` in an OS scratch directory without touching application code or repository dependencies.
- **Completed Steps:**
  1. Updated `scripts/readme/capture-screenshots.mjs` (`450` lines `< 600`) to pre-seed `localStorage["synapse_ui_locale"] = "en"` (`locale: "en-US"`, `Accept-Language: "en-US,en;q=0.9"`), use English first-start and dashboard selectors, and run fail-fast `assertEnglishUi` DOM verification before capturing `docs/readme/shots/dashboard-1440-dark.png` (`102,897` bytes) and `dashboard-390-dark.png` (`49,720` bytes).
  2. Added `scripts/readme/diagrams/{architecture,security,ci-release,strangler-roadmap}.mmd` and `scripts/readme/render-diagrams.mjs` (`209` lines `< 250`, `npm run readme:diagrams`, zero hex literals, running `npm ci --ignore-scripts --omit=optional` from `.agents/skills/pretty-mermaid/package-lock.json` in an OS temp directory outside the repo) generating 8 Light/Dark SVGs (`6,517`–`8,163` bytes `<= 30 KB`, `viewBox` widths `220.4`–`769.8` `<= 900`, `rx="8"`, `<title>`/`<desc>`, SHA-256 `.mmd` stamps); kept `architecture` in `README.md` (`88` lines `<= 140`) and placed `security`, `ci-release`, and `strangler-roadmap` in `docs/{CAPABILITIES,DEVELOPMENT,ROADMAP}.md`.
  3. Recorded the narrow owner exception in `.agents/rules/60-skills-and-rule-precedence.md` (regenerating `AGENTS.md` at `41` lines `<= 70`), `.agents/rules/reference/governance-details.md`, `.agents/skills/synapse-readme/SKILL.md` (updating its local `computedHash` in `skills-lock.json` while keeping all 27 third-party skill pins untouched), `docs/DEPENDENCIES.md`, `.gitattributes` (`*.svg`/`*.mmd` LF), and `verify-lexicon-completeness.py` (`285` lines `< 300`), and extended `apps/core-web/tests/{readme.test.ts,readme-visuals.helpers.ts}` (`576` lines `<= 590` and `531` lines `< 600`) with offline `.mmd`, SVG hygiene, SHA-256 freshness, and WCAG 2.1 AA contrast (`>= 4.5:1`) assertions.
- **Verification:** `readme.test.ts` (`10/10` + `5/5` Red/Green counter-proofs), `core-web` `npm test` (`97/97`), `npx tsc --noEmit` (`0` errors), `npm run lint` (`0` errors), `npm run format:check`, `npm audit --audit-level=high`, `readme:svgs` (`0` diff on `social-preview.svg`), `readme:diagrams` (2 consecutive runs `0` diff + `--check` exit `0`), `readme:shots` (both PNGs visually verified 100% English + 8/8 Light/Dark SVGs visually verified in Chromium), `verify-lexicon-completeness.py` (`157` artifacts), `render-agent-files.py --check` (`AGENTS.md` `41` lines), `verify-skills-lock.py` (`35` skills), and `repo:check` green.

### [BB-045] 2026-12-11 14:55 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.1] README Checkup: Human-Readable 11-Section Layout, Mermaid Diet, Product Screenshots & Audited Skills
- **Actor:** Antigravity
- **Type:** `ARCHITECTURE` | `UI` | `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** Rewrite `README.md` into a calm, code-verified `<= 150`-line overview for first-time readers using real dark-theme product screenshots and slim GitHub-native Mermaid flowcharts instead of dense generated/hand-authored SVGs, extract deep reference docs into `docs/`, and audit/pin requested prose and diagram skills.
- **Completed Steps:**
  1. Ignored root `/task.md` and `/TASK.md` in `.gitignore` and `.prettierignore`; audited four requested third-party skills in an isolated scratch clone (`humanizer` and `pretty-mermaid` accepted and SHA-256-pinned in `skills-lock.json` [`35` skills] and `THIRD_PARTY_NOTICES.md` under text-only/no-install precedence rules; `doc-coauthoring` rejected for lacking an unambiguous upstream license; `hand-drawn-diagrams` rejected as an unpinned external-bundle catalogue stub).
  2. Removed the 8 `docs/readme/*-{light,dark}.svg` diagram files and `docs/assets/*.svg`, slimmed `scripts/readme/{build-svgs,svg-diagrams,svg-primitives}.mjs` to `social-preview.svg`, and added `scripts/readme/capture-screenshots.mjs` (`npm run readme:shots` with Termux global `flock` + isolated `/root/synapse-readme-shots` Ubuntu delegation) generating `docs/readme/shots/dashboard-{1440,390}-dark.png`.
  3. Rewrote `README.md` (`117` lines, 3 Mermaid diagrams, `<= 30`-word sentences), extracted `docs/{CAPABILITIES,INSTALL,DEVELOPMENT}.md`, updated `docs/{README,ENVIRONMENTS,REPORT_TEMPLATE}.md`, `.github/pull_request_template.md`, `.agents/skills/synapse-readme/SKILL.md`, `.agents/rules/{60,70}*.md`, and `verify-lexicon-completeness.py` (`283` lines `< 300`), and expanded `apps/core-web/tests/readme.test.ts` + `readme-visuals.helpers.ts` (`10/10` tests).
- **Verification:** `readme.test.ts` (`10/10` + 6/6 red/green counter-proofs), `core-web` `npm test` (`97/97`), `ui` `npm test` (`11/11`) & `UI-Drift-Check` (`0` diff), `npx tsc --noEmit`, `npm run lint`, `npm audit --audit-level=high`, `npm run build`, `readme:svgs` (`0` diff), `readme:shots` (2-run check, `<= 450 KB`), `verify-lexicon-completeness.py` (`155` artifacts), `render-agent-files.py --check` (`AGENTS.md` `41` lines), `verify-skills-lock.py` (`35` skills), and `repo:check` green (Go gates verified in Linux CI).

### [BB-044] 2026-12-11 13:45 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.1] Termux/`proot` Global `flock` Browser Serialization & Slim Chromium Subprocess Profile
- **Actor:** Antigravity (Gemini)
- **Type:** `TEST` | `ARCHITECTURE`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** Prevent Android `PhantomProcessKiller` (`32`-child-process cap) crashes and `127.0.0.1` loopback port collisions when multiple AI agents run headless Chromium inside `proot-distro` concurrently across repositories on the same Termux workstation.
- **Completed Steps:**
  1. Updated [`scripts/dev/synapse-browser.sh`](../scripts/dev/synapse-browser.sh) (and synced `~/bin/synapse-browser` with mode `0700`) to acquire the shared global workstation lock `${TERMUX_BROWSER_LOCK:-$HOME/.cache/termux-proot-browser.lock}` via `exec flock -w 900 -E 75 -o "$LOCK_FILE"` before launching `proot-distro login ubuntu --bind "$HOME:/termux-home"`, export `PROOT_BROWSER=1` (with `unset CI`), sync `/root/synapse-browser` via `git checkout -f -B "$branch" FETCH_HEAD`, and pass direct commands (`node`, `bash`, `sh`, `--`) cleanly through the locked workspace.
  2. Updated [`apps/core-web/playwright.config.ts`](../apps/core-web/playwright.config.ts) to detect `isProotBrowser` (`!process.env.CI && (process.env.PROOT_BROWSER === "1" || existsSync("/termux-home"))`), append the 6 slim Chromium flags (`--disable-gpu`, `--no-zygote`, `--renderer-process-limit=1`, `--disable-extensions`, `--disable-background-networking`, `--mute-audio`; zero `--single-process`), set `reuseExistingServer: !process.env.CI && !isProotBrowser`, and accept `SYNAPSE_E2E_PORT` or `E2E_PORT`.
  3. Documented the `~/.cache/termux-proot-browser.lock` contract and slim `proot` profile in [`docs/ENVIRONMENTS.md`](../docs/ENVIRONMENTS.md), `memory/PROJECT_STATE.md`, and `CHANGELOG.md`.
- **Verification:** `bash -n` & `shellcheck -S warning` (`0` warnings), overlapping live verification (`~/bin/synapse-browser smoke` concurrent with a 2s-delayed `~/bin/synapse-browser node -e 'console.log("QUEUED_SECOND_AGENT_OK")'` both exiting `0` after lock wait notice), `npx tsc --noEmit`, `npm run lint`, `npm test` (`94/94`), `verify-lexicon-completeness.py` (`156` artifacts), and `repo:check` green.

### [BB-043] 2026-12-11 11:55 (CET) – [SYNAPSE-CORE-P2C / ARCH-LEXICON / v2.5.1] P2c Slice 5: `R11` Multi-Node & Multi-Process SQLite WAL Contention Load Test (`100,240` Writes), `R11-Load` CI Job & `P2c` Close-Out
- **Actor:** Antigravity (Gemini)
- **Type:** `TEST` | `ARCHITECTURE` | `SECURITY`
- **Affected Modules:** `SYNAPSE-CORE-P2C` | `ARCH-LEXICON`
- **Goal / Context:** Close `R11` (`docs/RISKS.md`) by proving `0` `SQLITE_BUSY` errors, `0` lost writes, intact SHA-256 audit chains, and `PRAGMA quick_check = ok` under concurrent 50-node + 4-subprocess mixed SQLite WAL load (`<= 60 s`), wire the heavy load test into CI (`R11-Load`), and finalize all `P2c` roadmap, open-question (`E19`), risk (`R9`/`R11`/`R14`/`R17`), milestone, and `README.md`/SVG documentation (`next slice: P3`).
- **Completed Steps:**
  1. Hardened `internal/store/store.go` (`_txlock=immediate` on writer DSN, `_busy_timeout=15000`, `cache_size(-32000)`, `temp_store(MEMORY)`, `wal_autocheckpoint(4000)`), pre-compiled `Store.UpsertNode` (`internal/store/nodes_settings_vault.go`), and streamlined idempotency inserts in `internal/events/outbox.go` and `internal/jobs/queue.go` via `ON CONFLICT DO NOTHING`.
  2. Added `internal/store/load_r11_test.go` (`438` lines `< 500`, light `8x200` default + heavy `SYNAPSE_R11_LOAD=1` `50x2000` + `4` OS subprocesses = `100,240` mixed writes + concurrent readers) and the `R11-Load` job (`needs: [verify]`, `timeout-minutes: 5`, `permissions: contents: read`) in `.github/workflows/ci.yml`.
  3. Closed out `P2c` in `docs/{ROADMAP,OPEN-QUESTIONS,RISKS}.md`, `memory/{PROJECT_STATE,MILESTONES}.md`, `CHANGELOG.md`, `playbooks/scripts/verify-lexicon-completeness.py`, `scripts/readme/svg-diagrams.mjs`, regenerated `docs/readme/*.svg` via `npm run readme:svgs`, and updated `README.md`.
- **Verification:** `SYNAPSE_R11_LOAD=1` (`100,240` writes in `9.151 s` @ `10,954.5 writes/s`, `p50=0.462 ms / p95=17.261 ms / p99=121.463 ms` in `ubuntu-latest` CI `R11-Load`; `35.838 s` @ `2,797.0 writes/s` on `android/arm64`; `0` `SQLITE_BUSY`, `0` lost writes, `Audit.Verify valid=true`, `PRAGMA quick_check = ok`), `26/26` Go packages `>= 90.0%` coverage (`internal/store` `90.7%`, `internal/events` `91.2%`, `internal/jobs` `93.6%`), `94/94` `core-web` tests (incl. `readme.test.ts`), `11/11` `ui` tests, `verify-lexicon-completeness.py` (`156` artifacts), and `repo:check` green.

### [BB-042] 2026-12-11 11:10 (CET) – [SYNAPSE-CORE-P2C / ARCH-LEXICON / v2.5.1] P2c Slice 4: Zero-Dependency `.deb`/`.rpm` Packaging (`nfpm@v2.49.1`), `synapse install`, `< 5 min` `Fresh-VM` CI Gate & `ADR-025`
- **Actor:** Antigravity (Gemini)
- **Type:** `FEATURE` | `ARCHITECTURE` | `SECURITY` | `TEST`
- **Affected Modules:** `SYNAPSE-CORE-P2C` | `ARCH-LEXICON`
- **Goal / Context:** Deliver standalone Linux packaging (`.deb` and `.rpm` with zero runtime dependencies per `Z8` / `ADR-014`), an idempotent `synapse install` host bootstrapper, and an automated `< 300 s` `Fresh-VM` CI verification job while leaving `go.mod`/`go.sum` and `.github/workflows/release.yml` completely untouched.
- **Completed Steps:**
  1. Authored [`docs/adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md`](../docs/adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md) (`40` lines) and updated `docs/DECISIONS.md`, `docs/DEPENDENCIES.md` (pinning `github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.1`, `MIT`, build-time only), `docs/ENVIRONMENTS.md` (Section 3 Termux/PC/CI Fresh-VM matrix), and `README.md` (`Quick Start` Section 4 + `Project Structure`).
  2. Implemented `internal/install` (`installer.go`, `runner.go`, `91.4%` coverage) and `cmd/synapse/install_cmd.go` (`91.7%` coverage) supporting `--dry-run`, `--root <prefix>`, `--no-start`, and `--uninstall` (`--purge`), creating the `synapse` system user (`useradd`/`adduser`), `/var/lib/synapse` (`0700`), `/etc/synapse/synapse.env` (`0600`), and hardened `synapse.service` (`NoNewPrivileges=yes`, `ProtectSystem=strict`, `PrivateTmp=yes`, `ReadWritePaths=/var/lib/synapse`), polling `/healthz`, and printing only the `.synapse-setup.token` path.
  3. Added `packaging/{nfpm.yaml,synapse.service,scripts/postinstall.sh,scripts/preremove.sh}` and `scripts/packaging/build-packages.sh` (`shellcheck -S warning` clean), extended `verify` ShellCheck coverage and added the `Fresh-VM` job (`needs: [verify]`, `permissions: contents: read`, `< 300 s` `.deb` + `systemd` + `/api/v2` setup + `ldd` + Fedora container `.rpm` check) in `.github/workflows/ci.yml`.
- **Verification:** `internal/install` (`91.4%`) & `cmd/synapse` (`91.7%`) Go tests, `shellcheck -S warning` & `bash -n`/`sh -n` (`0` warnings), local `build-packages.sh` (`amd64` + `arm64` `.deb` & `.rpm` generated via `nfpm@v2.49.1`), `tests/readme.test.ts` (`7/7`), `verify-lexicon-completeness.py` (`155` artifacts), `repo:check`, and CI `Fresh-VM` `< 300 s` gate green.

### [BB-041] 2026-12-11 10:40 (CET) – [SYNAPSE-CORE-P2C / ARCH-LEXICON / v2.5.1] P2c Slice 3: `/api/v2/projects` Registry, `POST /api/v2/tokens` Gateway Delegation & Bilingual Projects/Enrollment UI
- **Actor:** Antigravity (Gemini)
- **Type:** `FEATURE` | `SECURITY` | `UI` | `TEST`
- **Affected Modules:** `SYNAPSE-CORE-P2C` | `ARCH-LEXICON`
- **Goal / Context:** Port the Stage 1 project registry (`/api/v2/projects`) and one-time node enrollment token issuance (`/api/v2/tokens`) to Go Core (`cmd/synapse`) without Split-Brain writes (`ADR-016`, `ADR-024`) or fallback preview tokens, and expose both workflows in the embedded bilingual `ui/`.
- **Completed Steps:**
  1. Extended [`docs/adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md`](../docs/adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md) (`35` lines) documenting Stage 1 SQLite `projects` data ownership vs. legacy Next.js `/api/projects`, added forward-only migration `internal/store/migrations/0003_p2c_projects.sql` (`v3`), and implemented `internal/projects` (`service.go`, `tokens.go`, `90.3%` coverage) with one-time idempotent read-only startup import of `<data-dir>/projects/*/State.json`.
  2. Wired `GET/POST /api/v2/projects`, `GET/PATCH /api/v2/projects/{id}` (`DELETE` `405`), and `POST /api/v2/tokens` (`--gateway-control-url` / `CORE_GATEWAY_URL` -> `127.0.0.1:8082` `/api/v1/tokens` via read-only `.synapse-internal.token`, `502` on upstream failure with zero fallback tokens, zero plaintext token logging/auditing) in `internal/api` (`92.4%` coverage) and `cmd/synapse` (`91.0%` coverage).
  3. Added bilingual `de`/`en` (`156` keys) `ProjectsPanel`, `ConnectServerPanel`, and accessible `ConfirmModal` (`role="dialog"`, `aria-modal="true"`, `Escape` & focus trap, `0` `window.confirm`) in `ui/`, rebuilt `internal/ui/static/` (`UI-Drift-Check` `0` diff), and updated `memory/PROJECT_STATE.md`, `CHANGELOG.md`, `README.md`, and `verify-lexicon-completeness.py`.
- **Verification:** Go tests across all packages `>= 90.0%` (`internal/projects` `90.3%`, `internal/api` `92.4%`, `internal/store` `91.1%`, `cmd/synapse` `91.0%`), `ui` `npm test` (`11/11`, `98.89%`), `UI-Drift-Check` (`0` diff), `390`/`1440` DE/EN Playwright + WCAG 2.1 AA `axe` (`0` violations), `apps/core-web` tests/E2E, and lexicon/README/repo checks green.

### [BB-040] 2026-12-11 10:15 (CET) – [SYNAPSE-CORE-P2C / CORE-WEB / ARCH-LEXICON / v2.5.1] P2c Slice 2: Strangler Stage 1 Front-Door Reverse Proxy, Signed Session Bridge, Built-In TLS/ACME & `ADR-024`
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `TEST`
- **Affected Modules:** `SYNAPSE-CORE-P2C` | `CORE-WEB` | `ARCH-LEXICON`
- **Goal / Context:** Deliver Strangler Stage 1 (`ADR-016`, `ADR-024`) so `cmd/synapse` can optionally sit in front of `apps/core-web` (`:3000`) and `apps/core-gateway` (`:8081`) with single-login Go session validation, cryptographically signed `X-Synapse-FD-*` upstream headers, and built-in `file`/`acme` TLS termination without altering standalone single-binary (`ADR-010`) or default `v2.5.1` behavior.
- **Completed Steps:**
  1. Authored [`docs/adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md`](../docs/adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md) (`34` lines) and updated `docs/DECISIONS.md` and `docs/ARCHITECTURE.md` covering the Stage 1 routing table, `HKDF-SHA256` + `HMAC-SHA256` session bridge, `golang.org/x/crypto/acme` certificate management (`0` `go.mod`/`go.sum` changes), shared `SYNAPSE_DATA_DIR` token rules, and `502` upstream-outage isolation.
  2. Implemented `internal/frontdoor` (`proxy.go`, `signature.go`, `tls.go`, `acme.go`, `91.1%` coverage) and wired flags/env vars in `cmd/synapse/{main,frontdoor_flags}.go` (`92.3%` coverage): `--legacy-web-url`, `--gateway-enroll-url`, `--tls-mode off|file|acme`, `--tls-cert`, `--tls-key` (`SIGHUP` hot reload), `--acme-domain` (mandatory FQDN whitelist), `--acme-email`, `--acme-cache-dir` (`0700`), `--acme-http-addr`, and `--insecure-http` non-loopback startup refusal.
  3. Added opt-in `SYNAPSE_FRONT_DOOR=1` trust verification in `apps/core-web/src/middleware.ts` + `src/lib/frontDoorTrust.ts` (constant-time `±60 s` signature check, read-only `.synapse-internal.token` HKDF derivation, `admin`/`operator` RBAC preservation, byte-identical legacy path when unset), CSRF token forwarding in `src/lib/safeFetch.ts`, and `src/__tests__/front-door-trust.test.ts` (`94/94` `core-web` tests passing).
- **Verification:** `internal/frontdoor` (`91.1%`) & `cmd/synapse` (`92.3%`) Go tests, `apps/core-web` `npm test` (`94/94` incl. `p1c-auth-hardening` & `front-door-trust`), live Front-Door + `core-web` + `core-gateway` single-sign-on counter-check (`/core/` setup -> `/` Control Center without second login, unauthenticated `/api/projects` -> `401`), `e2e:smoke`, `e2e`, and all clean-room/README/lexicon gates green.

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

### [BB-038] 2026-12-11 06:55 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.1] Governance G2: Enterprise README, Deterministic `--syn-*` SVGs, `synapse-readme` Skill, `readme.test.ts` & GitHub Repository Metadata
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `UI` | `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** Replace the legacy marketing `README.md` with a code-verified enterprise README backed by deterministic `--syn-*` theme-token SVG diagrams (`light`/`dark` + `1280x640` social preview), codify README and GitHub metadata rules in `.agents/skills/synapse-readme/SKILL.md`, enforce offline invariants in `apps/core-web/tests/readme.test.ts`, and manage GitHub repository settings declaratively from `.github/repo-settings.json`.
- **Completed Steps:**
  1. Created `.agents/skills/synapse-readme/SKILL.md` (structure/tone, single-source forbidden buzzword list, `--syn-*` SVG rules, mandatory README update triggers, and `.github/repo-settings.json` metadata workflow + GitHub taboo list), pinned it in `skills-lock.json` (`33` locked skills), added `README-Check` and `GitHub-Settings-Check` (`npm run repo:check`) to `docs/REPORT_TEMPLATE.md` (long & short forms) and `.agents/rules/70-final-report.md`, and regenerated `AGENTS.md` (`41` lines `<= 70`), `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`.
  2. Implemented `scripts/readme/{build-svgs,svg-primitives,svg-diagrams}.mjs` (`npm run readme:svgs`, Node built-ins only, `0` hardcoded hex literals, reading `--syn-*` tokens from `apps/core-web/src/ui/theme.css`), generating `docs/readme/{architecture,security-model,ci-release-flow,strangler-migration}-{light,dark}.svg` and `docs/readme/social-preview.svg` (`1280x640`, rendered via Ubuntu Playwright Chromium to gitignored `test-results/social-preview.png`).
  3. Rewrote `README.md` in calm enterprise prose (2 GitHub workflow badges, `<picture>` light/dark diagrams, verified `v2.5.1` & `P2b` Strangler status, Quick Start, 1-line Project Structure, Tests & Gates, CI/Release Flow, `docs/` links, and `LICENSE` reference) while preserving legacy `docs/assets/*.svg` untouched on disk.
  4. Added `apps/core-web/tests/readme.test.ts` (wired into `npm test`, verified Red-Green on buzzword injection and manual SVG tampering), `.github/repo-settings.json` + `scripts/repo/github-settings.mjs` (`repo:check` / `repo:apply`), `.github/pull_request_template.md`, `.github/ISSUE_TEMPLATE/{bug.yml,task.yml,config.yml}` (removing stale `v0.7.0` `bug_report.md` and `feature_request.md`), `.github/release.yml`, `.github/CODEOWNERS`, aligned `SECURITY.md` Private Vulnerability Reporting guidance, registered all 22 new artifacts in `playbooks/scripts/verify-lexicon-completeness.py`, and updated `CHANGELOG.md` and `memory/PROJECT_STATE.md`.
- **Verification:** `tests/readme.test.ts` (`7/7` pass + Red-Green verified); `AGENTS.md` = `41` lines (`<= 70`); `render-agent-files.py --check` (`EXIT 0`); `verify-skills-lock.py` (`33/33` skills verified); `verify-lexicon-completeness.py` (`128` artifacts, `0` leaks); `npm run lint`, `npm run format:check`, `npx tsc --noEmit`, `npm test` (`91/91` under glibc), `npm run build`, `UI-Drift-Check`, and Go coverage gates green.

### [BB-037] 2026-12-11 00:40 (CET) – [ARCH-LEXICON / v2.5.1] Governance G1 Step 8: Local `synapse-ui` & `synapse-text` Skills, Skill Load Policy & Compact `<= 70`-Line `AGENTS.md`
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `UI`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** Codify Synapse's UI design-token, ratchet, screenshot, and embedded-UI sync rules (`synapse-ui`), document the empirical `IST` UI language/addressing baseline across `apps/core-web` and `ui/` (`synapse-text`), establish default/on-demand/prohibited skill loading and single-PR CI workflow rules in `.agents/rules/`, and compact generated `AGENTS.md` to `<= 70` lines without losing governance detail.
- **Completed Steps:**
  1. Created `.agents/skills/synapse-ui/SKILL.md` (`--syn-*` tokens in `src/ui/theme.css`, `src/ui` `Button`/`ConfirmDialog`, `tests/architecture.test.ts` & WCAG 2.1 AA `axe` ratchets, `390`/`1440` px before/after screenshot rule fixing code rather than screenshots, `docs/ENVIRONMENTS.md` dual browser workflow, and mandatory `ui/` -> `internal/ui/static/` rebuild + co-commit rule) and `.agents/skills/synapse-text/SKILL.md` (empirical `IST` state of `apps/core-web` bilingual `de`/`en` informal `"du"` vs. `ui/` English-only SPA, requiring `STOPP-Tabelle` reporting of inconsistencies instead of autonomous unification).
  2. Anchored the `webapp-testing` Termux (`~/bin/synapse-browser`) vs. Desktop rule (leaving `.agents/skills/webapp-testing/` untouched), the Default / On-Demand / Prohibited (`antislop-ui`, `polish`, `oil-ui`, `anti-ui-slop`) skill load lists, and G1 single-PR/CI merge discipline in `.agents/rules/*` + `.agents/rules/reference/governance-details.md`.
  3. Updated `.agents/scripts/render-agent-files.py` (`MAX_AGENTS_MD_LINES = 70`) and regenerated `AGENTS.md` (`40` lines `<= 70`), `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`; pinned `synapse-ui` and `synapse-text` in `skills-lock.json` (`32` total locked skills); registered the 3 new governance/skill files in `playbooks/scripts/verify-lexicon-completeness.py`; and updated `CHANGELOG.md` and `memory/PROJECT_STATE.md`.
- **Verification:** `AGENTS.md` line count = `40` (`<= 70`); `render-agent-files.py --check` (`EXIT 0`); `verify-skills-lock.py` (`32/32` skills verified); `verify-lexicon-completeness.py` (`106` artifacts, `0` leaks); unit, typecheck, build, UI-drift, and E2E gates green.

### [BB-036] 2026-12-11 00:25 (CET) – [ARCH-LEXICON / v2.5.1] Governance G1 Step 7: Pinned Third-Party Agent Skills Import & Rule Precedence Overrides
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `SECURITY`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Expand `.agents/skills/` with audited, immutable commit-pinned third-party skills for systematic debugging, verification discipline, differential security review, Go testing/concurrency/style, GitHub Actions hardening, Docker Compose patterns, and accessibility engineering without installing unapproved tools or weakening clean-room guardrails.
- **Completed Steps:**
  1. Audited 11 candidate upstream skills across 6 pinned commits (`obra/superpowers@22f0b463e7a5e579904dd6211a520321035526f7`, `trailofbits/skills@c8b882174a4a67ef0ff56ea9eb1f02fd62e764e5`, `samber/cc-skills-golang@545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf`, `github/awesome-copilot@fd7ed59cc7f06e827716d93460fd830fab64a4ac`, `docker/skills@26e3d50ae89aa12111519455a5e01de4481fa5ab`, `addyosmani/agent-skills@57d90c8b288b6d87787e6451f24af6e095ef4488`): copied 9 clean-room-compliant skills verbatim (`systematic-debugging`, `verification-before-completion`, `differential-review`, `golang-testing`, `golang-concurrency`, `golang-code-style`, `github-actions-hardening`, `docker-compose-patterns`, `accessibility-engineering`) and omitted 2 skills that trigger repository security/clean-room guardrails unmodified (`golang-security` due to a sample PEM private-key header marker in `references/secrets.md:189`; `docker-build-strategies` due to a hardcoded `/home/<user>/` path in `references/layer-caching.md:84` and `git config --global` in `references/multi-stage-builds.md:65`).
  2. Bumped the 6 existing `trailofbits/skills` pins in `skills-lock.json` and `.agents/skills/THIRD_PARTY_NOTICES.md` from `149d7b21f406` to `c8b882174a4a67ef0ff56ea9eb1f02fd62e764e5` (verified zero file/hash changes), added SHA-256 tree digests for the 9 new skills (`30` total locked skills), and documented full copyright and license notices (`MIT`, `CC-BY-SA-4.0`, `Apache-2.0`) in `.agents/skills/THIRD_PARTY_NOTICES.md` and `.agents/skills/README.md`.
  3. Added rule overrides in `.agents/rules/60-skills-and-rule-precedence.md` (forbidding installation of skill-suggested CLI tools/packages and confirming WCAG 2.1 AA as Synapse's mandatory standard with WCAG 2.2 informational only), regenerated `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`, and updated `CHANGELOG.md` and `memory/PROJECT_STATE.md`.
- **Verification:** `verify-skills-lock.py` (`30/30` skills verified); `verify-lexicon-completeness.py` (`103` mandatory artifacts, `0` leaks); CI Zero-Secret grep (`0` hits); `render-agent-files.py --check` (`EXIT 0`).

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

### [BB-034] 2026-12-10 22:55 (CET) – [CORE-WEB / ARCH-LEXICON / v2.5.1] Governance G1 Step 5: Accessible Base UI Kit (`src/ui`: `theme.css`, `Button`, `ConfirmDialog`, `index.ts`) & Unit Tests
- **Actor:** Antigravity (Gemini)
- **Type:** `FEATURE` | `UI` | `TEST`
- **Affected Modules:** `CORE-WEB` | `ARCH-LEXICON`
- **Goal / Context:** Introduce the `apps/core-web/src/ui` primitive kit (`theme.css`, `Button`, accessible `ConfirmDialog` replacing native `window.confirm` for future features, and `index.ts`) using TDD without migrating existing views.
- **Completed Steps:**
  1. Extended `apps/core-web/src/__tests__/register-hooks.mjs` with TypeScript `.tsx` transpilation and `.css` module stubbing so `node:test` suites can import and render React 19 `.tsx` components directly without adding unapproved test dependencies.
  2. Followed Red-Green TDD: wrote `apps/core-web/tests/confirm-dialog.test.ts` first (verified failing), then implemented `src/ui/theme.css` (`--syn-*` button/dialog rules), `src/ui/focusTrap.ts` (`Escape` and `Tab`/`Shift+Tab` focus-trap controller), `src/ui/Button.tsx`, `src/ui/ConfirmDialog.tsx` (`role="dialog"`, `aria-modal="true"`, `aria-labelledby`/`aria-describedby`, focus restoration), and `src/ui/index.ts`.
  3. Wired `tests/confirm-dialog.test.ts` into `apps/core-web/package.json` `"test"`, registered the 5 new artifacts in `playbooks/scripts/verify-lexicon-completeness.py`, and updated `CHANGELOG.md` (`[Unreleased]`) and `memory/PROJECT_STATE.md`.
- **Verification:** Prettier check passed on all new/modified files; `tests/confirm-dialog.test.ts` + `tests/architecture.test.ts` (`9/9` passed, `0` hex leaks); `npm run lint` (`EXIT 0`, `0` errors); `npx tsc --noEmit` (`0` errors); `npm test` (`84/84` passed under glibc); `npm run build` (`EXIT 0`); `UI-Drift-Check` (`EXIT 0`); `verify-lexicon-completeness.py` (`95` artifacts, `0` leaks); `render-agent-files.py --check` (`EXIT 0`); `verify-skills-lock.py` (`21/21` skills).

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

### [BB-031] 2026-12-10 22:05 (CET) – [ARCH-LEXICON / v2.5.1] Governance G1 Step 1: Mandatory Final Report Template (`docs/REPORT_TEMPLATE.md`) & Universal Agent Reporting Rule
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Ensure every AI coding agent (Antigravity, Claude Code, Cursor, Codex, Gemini, Windsurf, GitHub Copilot) delivers a complete, factual German final report at the end of every task — including on `STOP`, error, or abort — and persists it outside Git tracking.
- **Completed Steps:**
  1. Audited all repository AI entrypoints (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md` — all generated from `.agents/rules/*.md` via `.agents/scripts/render-agent-files.py`) and added `test-results/` to `.gitignore`.
  2. Created [`docs/REPORT_TEMPLATE.md`](../docs/REPORT_TEMPLATE.md) specifying the 9-section long-form and 4-section short-form German report formats, `"unbekannt"` / `"übersprungen (<Umgebung>: <Grund>)"` rules, and local persistence under `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` (plus `~/reports/` on Termux), indexed in `docs/README.md`.
  3. Added `.agents/rules/70-final-report.md` (`Final report (mandatory)`, 4 lines) and a 1-line `AGENTS.md` pointer in `render_short_file` (`.agents/scripts/render-agent-files.py`), regenerated all 4 agent entrypoints, and added both new governance artifacts to `playbooks/scripts/verify-lexicon-completeness.py`.
  4. Updated `CHANGELOG.md` (`[Unreleased]`) and `memory/PROJECT_STATE.md`.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` (`83` mandatory artifacts, `BLACKBOX.md` `<= 650` lines, `0` leaks), Zero-Secret-Guard (`0` matches), `python3 .agents/scripts/render-agent-files.py --check` (`EXIT 0`), `python3 .agents/scripts/verify-skills-lock.py` (`21/21` skills), `go vet ./...` across all 4 workspace modules (`EXIT 0`), `apps/core-web` `npx tsc --noEmit` (`0` errors) & `npm test` (`75/75` passed under glibc; `74/75` on Termux Bionic due to GNU `\b` in `git grep -iE` in `synapse.test.ts`).

### [BB-030] 2026-12-10 19:35 (CET) – [SYNAPSE-CORE-P2B / BRAIN-VAULT / ARCH-LEXICON / v2.5.1] P2b Operable Go Core (Strangler Stage 1, Part 2): ADR-023 Vite+React Embedded UI, module.v1 Supervisor, modules/echo & SQLite Outbox/Jobs
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `BRAIN-VAULT` | `SYNAPSE-CORE-P2B`
- **Goal / Context:** Deliver rebuild slice `P2b` (Strangler Stage 1, Part 2) turning `cmd/synapse` from an API foundation into an operable loopback Core (`127.0.0.1:8090`) that supervises `module.v1` child processes, runs a durable SQLite event outbox and leased job queue, and serves an embedded minimal UI — strictly in parallel without modifying `v2.5.1` `core-web`, `core-gateway`, Compose, or installers.
- **Completed Steps:**
  1. **Package 0 (`ADR-023` / `E2` Embedded UI Spike & Decision):** Benchmarked Next.js 15 `output: "export"`, Vite 6 + React 19 SPA, and server-side Go `html/template`; recorded [`ADR-023`](../docs/adr/ADR-023-embedded-ui-stack-vite-react-spa.md) selecting **Vite + React 19 + TypeScript (`ui/`)** compiled into deterministic `internal/ui/static/` assets (`~205 kB` raw / `~63 kB` gzipped, `1.66 s` warm build, `46/47` `core-web` TSX component compatibility, and strict zero-inline `script-src 'self'; style-src 'self'` CSP).
  2. **Packages 1 & 2 (`internal/modulecontract`, `internal/modules`, `modules/echo`, `internal/store/migrations/0002_*`):** Added reusable `module.v1` contract SDK + `RunTestSuite` verifier, reference child-process module `modules/echo` (`synapse module echo`), and `internal/modules` supervisor (`0600` Unix sockets + `127.0.0.1` loopback HTTP fallback, `/manifest` + `/healthz` checks, `N`/`N-1` version validation, per-request timeouts, circuit breaker, bounded exponential-backoff restarts with crash quarantine, graceful `SIGTERM` shutdown, SQLite `module_states` + audit chain, scrubbed child env, and Section 8 `HKDF-SHA256` Vault subkey isolation `vault:subkey:<module>`).
  3. **Package 3 (`internal/events`, `internal/jobs`):** Implemented durable SQLite at-least-once outbox (`events`, `event_deliveries`, `event_cursors`, fixed-width UTC nanosecond timestamps, `X-Synapse-Idempotency-Key` deduplication, lease-timeout crash recovery, exponential backoff, dead-lettering) and leased SQLite job queue (`jobs`, stale-worker fencing, crash recovery, parallel single-writer verification).
  4. **Packages 4, 5 & 6 (`ui/`, `internal/ui`, `internal/api`, `cmd/synapse`, Guardrails & Docs):** Built embedded minimal UI (`ui/` -> `internal/ui/static/` via `embed.FS`: first-start setup wizard, login + TOTP/recovery codes, read-only nodes, module controls, admin audit & jobs) exclusively consuming `/api/v2/*` with `__Host-` session + `X-CSRF-Token` under strict CSP; added `/api/v2/modules`, `/api/v2/jobs`, and `/api/v2/auth/status` with full positive/negative auth/RBAC/CSRF tests; updated `docs/{DECISIONS,OPEN-QUESTIONS,RISKS,ARCHITECTURE,ROADMAP,DEPENDENCIES,README}.md`, `docs/contracts/module.v1.md`, `modules/README.md`, `SECURITY.md`, `CHANGELOG.md` (`[Unreleased]`), `.agents/rules/`, `.githooks/pre-commit`, `playbooks/scripts/verify-lexicon-completeness.py`, and `memory/{PROJECT_STATE,MILESTONES,BLACKBOX}.md`.
- **Verification:** Local gates green: `verify-lexicon-completeness.py` (`81` mandatory artifacts, `BLACKBOX.md` `<= 650` lines, `0` leaks), `render-agent-files.py --check`, `verify-skills-lock.py`, `cmp` on MCP & `LICENSE` copies, file-size/LF/no-BOM checks (`< 500` Go / `< 600` TS), `shellcheck -S warning scripts/*.sh`, `CGO_ENABLED=0` 4-platform `cmd/synapse` builds, `22/22` local Go packages `>= 90.0%` coverage (without `-race` on `android/arm64`; `-race` + all `23/23` packages verified on Linux CI), `ui/` (`npm audit --audit-level=high` `0` vulns, `tsc --noEmit` `0` errors, `4/4` tests `100%` line cov, `vite build` EXIT 0), `apps/core-web` (`npm audit --audit-level=high` EXIT 0, `tsc --noEmit` `0` errors, `75/75` tests, `npm run build` EXIT 0), `G17` contract + broken/hanging fault-injection test, `G18` `SIGKILL` outbox crash test, and `G19` live `127.0.0.1:8090` `curl` smoke test; Compose gates `G13`/`G16` skipped locally on Termux (no Docker) and covered by CI.

### [BB-029] 2026-12-10 17:10 (CET) – [SYNAPSE-CORE-P2A / CORE-GATEWAY / BRAIN-VAULT / ARCH-LEXICON / v2.5.1] P2a Go Core Foundation (Strangler Stage 1): ADRs 020–022, SQLite Store, HKDF Vault, Hash-Chained Audit & Argon2id Auth
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-GATEWAY` | `BRAIN-VAULT` | `SYNAPSE-CORE-P2A`
- **Goal / Context:** Deliver rebuild slice `P2a` (Strangler Stage 1 foundation) as a standalone Go binary `cmd/synapse` running strictly in parallel (`127.0.0.1:8090` default loopback) to the existing `v2.5.1` `core-web`/`core-gateway` stack without altering `v2.5.1` Compose, installer, or UI behavior.
- **Completed Steps:**
  1. **Package 0 (`ADR-020`–`ADR-022` & `docs/DECISIONS.md`):** Recorded [`ADR-020`](../docs/adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md) (`modernc.org/sqlite` `CGO_ENABLED=0`, single-writer WAL pool + concurrent reader pool, forward-only checksum-verified SQL migrations), [`ADR-021`](../docs/adr/ADR-021-release-binary-signing-with-minisign.md) (`E17`: `minisign` `Ed25519` release binary signing decision + `P3` rollout plan), and [`ADR-022`](../docs/adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md) (`E19`, `R9`, `R17`: `Argon2id` `m=65536,t=3,p=4`, `__Host-synapse_session` cookies, Vault-HMAC CSRF, Vault-encrypted RFC 6238 TOTP + 8 single-use recovery codes, and `admin`/`operator` RBAC).
  2. **Shared Gateway Extraction (`internal/gateway/{hub,pki,proxy}`):** Extracted `apps/core-gateway/internal/{hub,pki,proxy}` into the new root module (`go.mod`, `go.work`) via `git mv` with zero duplicated code and added read-only `SnapshotNodes()` merging live mTLS sessions with project vault node state, while keeping `apps/core-gateway` (`v2.5.1`) identical.
  3. **Packages 1–5 (`internal/store`, `internal/vault`, `internal/audit`, `internal/auth`, `internal/api`, `cmd/synapse`):** Implemented SQLite state persistence (`users`, `sessions`, `nodes`, `settings`, `vault_entries`, `audit_logs`) honoring `SYNAPSE_DATA_DIR`, `AES-256-GCM` encryption with per-purpose `HKDF-SHA256` subkeys + strictly read-only import of real `v2.5.1` `Secrets.enc` + `.synapse-master.key` files (verified byte-unchanged via Node.js crypto fixtures), `SHA-256` hash-chained append-only SQLite audit log + tamper/gap `Verify`, `Argon2id` auth + one-time `0600` `.synapse-setup.token` (`403` on replay) + sliding-window login rate limiter + TOTP/recovery codes, and loopback HTTP server (`/healthz`, `/api/v2/auth/*`, `/api/v2/audit`, `/api/v2/nodes`, zero wildcard CORS).
  4. **Package 6 (Tests, CI & Documentation):** Added full positive/negative endpoint tests across every route, extended `.github/workflows/ci.yml` and `playbooks/scripts/verify-go-coverage.sh` (without altering workflow/job check names) plus Go builder Dockerfiles, and updated `docs/{RISKS,OPEN-QUESTIONS,ARCHITECTURE,ROADMAP,DEPENDENCIES,README}.md`, `SECURITY.md`, `CHANGELOG.md` (`[Unreleased]`, no version bump), `.agents/rules/`, `playbooks/scripts/verify-lexicon-completeness.py`, and `memory/{PROJECT_STATE,MILESTONES,BLACKBOX}.md`.
- **Verification:** Gates `G1`–`G16` green: `verify-lexicon-completeness.py` (71 artifacts, `BLACKBOX.md` `<= 650` lines, 0 leaks), `render-agent-files.py --check`, `verify-skills-lock.py`, `cmp` on MCP entrypoints & `LICENSE` copies, file-size/LF/no-BOM checks (`< 500` Go / `< 600` TS), `shellcheck -S warning scripts/*.sh`, `17/17` Go `1.27.5` packages `>= 90.0%` `-race -cover`, `apps/core-web` (`npm audit --audit-level=high` EXIT 0, `npx tsc --noEmit` 0 errors, `npm test` `75/75` passed, `npm run build` EXIT 0), `G14` `CGO_ENABLED=0` `cmd/synapse` builds across `linux`/`darwin` `amd64`/`arm64`, `G15` live `curl` smoke test (setup, replay `403`, login, `__Host-` cookie, CSRF logout, `--verify-audit`), and `G16` unchanged `v2.5.1` Docker Compose + `P1c` `G13` smoke test.

### [BB-028] 2026-12-10 15:25 (CET) – [CORE-GATEWAY / CORE-WEB / AXON-AGENT / MCP-SERVER / CONTAINER-LAB / ARCH-LEXICON / v2.5.1] P1c Close Unauthenticated Access, Split Enrollment vs. Control Plane & HTTPS Env-Token Enrollment
- **Actor:** Antigravity (Gemini)
- **Type:** `SECURITY` | `RELEASE`
- **Affected Modules:** `CORE-GATEWAY` | `CORE-WEB` | `AXON-AGENT` | `MCP-SERVER` | `CONTAINER-LAB` | `ARCH-LEXICON`
- **Goal / Context:** Deliver rebuild slice `P1c` (`v2.5.1`) before `P2` so no Synapse instance with default settings allows shell, file, join-token, or node access without authentication — using targeted, dependency-neutral hardening (`R15`, `R16`, `R19`, `R21`, `R24`, `E19` partial decision) without starting the `P2` Go rewrite.
- **Completed Steps:**
  1. **Package 1 (`R15` + `R24` in `apps/core-gateway` & Compose):** Added `apps/core-gateway/internal_auth.go` (`SYNAPSE_INTERNAL_TOKEN` `>= 32` chars or exclusive `0600` `.synapse-internal.token`, constant-time SHA-256 comparison, `requireInternalAuth`) and `enrollment_mux.go` isolating public `:8081` (`SYNAPSE_ENROLL_HTTP_ADDR`) strictly to `/healthz`, `/install.sh`, `/dl/axon-linux-{amd64,arm64}`, `/api/v1/bootstrap/csr`, and token-gated `/metrics` (`404` when `SYNAPSE_METRICS_TOKEN` unset); moved Control/RPC & `/preview/*` default bind to `127.0.0.1:8082` (`SYNAPSE_GATEWAY_HTTP_ADDR`, or `internal: true` `synapse_internal` Docker network in `docker-compose.yml`), removed `Access-Control-Allow-Origin: *` in `installer_and_tunnel.go` and `internal/proxy/proxy.go`, and added `internal_auth_test.go`.
  2. **Package 2 (`R16` in `apps/core-web`):** Added `src/lib/internalToken.ts` and wired `gatewayFetchJson` across all server modules and API routes (splitting `coreGitOpsAndTelemetryTools.ts` from `coreTools.ts` and `mcpAuthAndExecution.ts` from `api/mcp/route.ts` to keep every TS file `< 600` lines); rewrote `src/lib/auth.ts` + `/api/auth/route.ts` + `src/instrumentation.ts` + `AuthGateOverlay.tsx` + `WebUiRbacAuthCard.tsx` so authentication is permanently enabled (`enabled: true`) with a one-time `0600` `.synapse-setup.token` console bootstrap, `12 h` `HttpOnly; SameSite=Strict` sessions verified via `crypto.timingSafeEqual`, and admin-only `configure`; added central `src/middleware.ts` across `/api/*` plus `/api/health`, `/api/pty/stream`, and `/api/preview/[...path]`, and removed `body.internal_ui_test` in `/api/mcp` and untrusted `body.webhook_secret` in `/api/playbooks/webhook`.
  3. **Package 3 & 4 (`R19`, `R24`, `R21` & `v2.5.1` Sync):** Gated `/api/debug` behind Admin session **and** `SYNAPSE_DEBUG=1` (else `404`) and `/api/metrics` behind `SYNAPSE_METRICS_TOKEN` (`404` when unset); added `src/lib/enrollmentCommands.ts` (`https://`-only + silent `read -r -s` `SYNAPSE_JOIN_TOKEN` snippets), updated `agents/axon/cmd/axon` (`join`, `switch`, `add-core`, `run`) and `scripts/install-axon.sh` / `install_script.go` to pass and consume `SYNAPSE_JOIN_TOKEN` via environment variable instead of CLI args, and bumped version parity everywhere to `v2.5.1`.
  4. **Package 5 & 6 (Tests, Documentation & Governance):** Added `src/__tests__/p1c-auth-hardening.test.ts` (7 suites covering positive and negative auth paths across every hardened boundary), updated existing Go and TS test suites, and updated `docs/{RISKS,OPEN-QUESTIONS,ROADMAP}.md`, `SECURITY.md`, `CHANGELOG.md`, `README.md`, `.agents/rules/`, `memory/{PROJECT_STATE,MILESTONES,BLACKBOX}.md`, and `playbooks/scripts/verify-lexicon-completeness.py`.
- **Verification:** Gates `G1`–`G13` green: `verify-lexicon-completeness.py` (58 mandatory artifacts, `BLACKBOX.md` `<= 650` lines, 0 leaks), `render-agent-files.py --check`, `verify-skills-lock.py`, `cmp` on MCP entrypoints & `LICENSE` copies, file-size guard (`< 500` Go / `< 600` TS), `shellcheck -S warning scripts/*.sh`, `11/11` Go `1.27.5` packages `>= 90.0%` `-race -cover`, `apps/core-web` (`npm audit --audit-level=high` EXIT 0, `npx tsc --noEmit` 0 errors, `npm test` `75/75` passed across 9 suites, `npm run build` EXIT 0), and `G13` live Docker Compose `curl` smoke test confirming unauthenticated rejection across all Control/RPC and `/api/*` endpoints.

### [BB-027] 2026-12-10 14:10 (CET) – [ARCH-LEXICON / v2.5.0] Read nested OCI indexes for image attestations
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Run `48551830106` built both images with the `docker-container` builder, provenance, and SBOM, then failed the OCI check. Buildx stores the attestation manifest inside a nested image index; `index.json` itself only points at that index.
- **Completed Steps:**
  1. `playbooks/scripts/verify-oci-attestations.py` now follows nested OCI indexes and reads in-toto layers from attestation manifests.
- **Verification:** Local fixtures cover a flat attestation index, a nested index, a missing SBOM, and a missing attestation. The pull-request `release.yml` run on this commit is the image-level check.

### [BB-026] 2026-12-10 14:05 (CET) – [ARCH-LEXICON / v2.5.0] Drop the separate Buildx driver check
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Run `48551157622` still failed in `Require the docker-container builder` (exit 255) after `[BB-025]`. `docker buildx inspect` printed `Driver: docker-container` during builder boot, then the follow-up pipeline exited with no stdout. `awk` exits at the first `Driver:` line, `docker` receives SIGPIPE, and `pipefail` fails the step. The check never reached the image build.
- **Completed Steps:**
  1. Removed the separate driver-check step from `.github/workflows/release.yml`. `docker/setup-buildx-action@v4` already creates and bootstraps the `docker-container` builder `synapse-release`, and `playbooks/scripts/verify-oci-attestations.py` still requires provenance and an SBOM in the pull-request OCI exports.
- **Verification:** The removed step is what failed run `48551157622`. Attestation output is checked by the pull-request OCI verifier in `release.yml` on this commit.

### [BB-025] 2026-12-10 14:00 (CET) – [ARCH-LEXICON / v2.5.0] Read the Buildx driver without `inspect --format`
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Pull request CI for `[BB-024]` created the `docker-container` builder, then failed in the following step because hosted-runner Buildx `v0.39.1` rejects `docker buildx inspect --format` (exit 125). The image build never started.
- **Completed Steps:**
  1. The driver check in `.github/workflows/release.yml` now parses the plain `Driver:` line from `docker buildx inspect synapse-release`.
- **Verification:** The previous run already printed `Driver: docker-container` from `inspect --bootstrap`. The corrected check is exercised by the pull-request run of `release.yml`.

### [BB-024] 2026-12-10 14:10 (CET) – [ARCH-LEXICON / v2.5.0] Release images use a Buildx driver that can store attestations
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** The first `v2.5.0` publish (`release.yml` on tag `v2.5.0`) failed in `Build & Push synapse-core-gateway Docker Image` because provenance and SBOM were requested from the default `docker` driver, which cannot store attestations. Pull requests had set `provenance` and `sbom` to false, so that path never ran. Login to GHCR succeeded and no image or GitHub Release was published.
- **Completed Steps:**
  1. Added `docker/setup-buildx-action@v4` with an explicit `docker-container` builder (`synapse-release`) and a step that fails unless `docker buildx inspect` reports that driver.
  2. Built both images on every run with `provenance: true`, `sbom: true`, and `load: false`. Pull requests export `type=oci` archives, and `playbooks/scripts/verify-oci-attestations.py` requires an attestation manifest plus SLSA provenance and an SBOM. A publish sets `push: true` and leaves `outputs` empty so Buildx uses the registry exporter with those same attestations.
  3. Checked `SHA256SUMS.txt` with `sha256sum -c` during the binary step. `gh release create` now passes `--verify-tag` and `--target` so a missing tag aborts instead of creating a tag on the default branch.
- **Verification:** Fixture OCI archives for the attestation checker (pass and fail). Lexicon verifier, agent-file render check, and skills lock. Image builds run in pull-request CI because this environment has no Docker daemon.

### [BB-023] 2026-12-10 13:18 (CET) – [BRAIN-VAULT / CORE-GATEWAY / CONTAINER-LAB / ARCH-LEXICON / v2.5.0] P1b Runtime Pre-Hardening, Unified Go 1.27.5 Toolchain (ADR-019) & npm License Alignment
- **Actor:** Antigravity (Gemini)
- **Type:** `SECURITY`
- **Affected Modules:** `BRAIN-VAULT` | `CORE-GATEWAY` | `CONTAINER-LAB` | `ARCH-LEXICON`
- **Goal / Context:** Deliver rebuild slice `P1b`: eliminate hardcoded vault master-key fallbacks with lossless re-key migration, harden node/core installers (`HTTPS` + fail-closed `SHA-256` verification), unify the Go toolchain across workspace modules, Dockerfiles, and GitHub Actions (`E14`, `ADR-019`), align npm package license metadata with the root license, fix agent hook script paths, and complete a full `insecure-defaults` security audit ahead of `P2`.
- **Completed Steps:**
  1. **Package 1 (Unified Go `1.27.5` Toolchain & `ADR-019`):** Pinned Go `1.27.5` across `go.work`, `proto/go.mod`, `apps/core-gateway/go.mod`, `agents/axon/go.mod`, `apps/core-gateway/Dockerfile`, `containers/core/Dockerfile`, `containers/muscle/Dockerfile`, `.github/workflows/ci.yml`, and `.github/workflows/release.yml` (plus `net.JoinHostPort` in `agents/axon/internal/tunnel/identity.go` for Go `1.27` `go vet`); recorded [`docs/adr/ADR-019-unify-go-toolchain-on-current-stable.md`](../docs/adr/ADR-019-unify-go-toolchain-on-current-stable.md), indexed it in `docs/DECISIONS.md`, resolved `E14` in `docs/OPEN-QUESTIONS.md` and `R13` in `docs/RISKS.md`, and updated `docs/DEPENDENCIES.md`, `README.md`, `CONTRIBUTING.md`, and `architecture/01-tech-stack-and-monorepo.md`.
  2. **Package 2 (Master-Key Removal, Random `0600` Key File & Lossless Auto-Migration):** Added `apps/core-web/src/lib/vault/masterKey.ts`, `secretsCrypto.ts`, and `secretsMigration.ts`, wired into `vault.ts` and guarded by JSON error handling in API routes (`projects`, `debug`, `mcp`, `orchestrator`); removed all four default/placeholder master keys from `vault.ts`, `docker-compose.yml`, `containers/docker-compose.yml`, and `.env.example` (ignored `.synapse-master.key` in `.gitignore`); added 9 unit tests in `src/__tests__/p1b-hardening.test.ts` and documented key management in `SECURITY.md` and `CHANGELOG.md`.
  3. **Package 3 (Installer & Bootstrap Hardening):** Hardened `scripts/install-axon.sh` and extracted `/install.sh` into `apps/core-gateway/install_script.go` (`strings.Replace` on `@@CORE_URL@@` + `install_script_test.go`) enforcing `https://` (`SYNAPSE_ALLOW_INSECURE_HTTP=1` LAN/lab override), fail-closed 64-hex `SHA-256` verification (`?sha256=1` or GitHub Release `SHA256SUMS.txt`), explicit unsupported-arch failure, and a `TODO(P2)` `verify_signature()` hook (`E17`); dropped third-party Docker `curl | sh` and date-based key generation from `scripts/deploy-core.sh` (`umask 077` / `0600` `.env`, `SYNAPSE_DEBUG=0`); updated `README.md`, `.github/workflows/release.yml`, and `api-routes.test.ts` (Test 23).
  4. **Package 4 & 5 (Agent Hook Paths & npm License Metadata):** Updated `.agents/hooks.json` to `./.agents/scripts/...` and widened `.agents/scripts/session-start-lexicon.py` excerpts from `35` to `55` lines; set `"license": "SEE LICENSE IN LICENSE"` in `apps/core-web/package.json` (`package-lock.json` root entry) and `packages/mcp-server/package.json` with byte-identical `LICENSE` copies guarded by `cmp` in `.github/workflows/ci.yml`.
  5. **Package 6, 7 & 8 (`insecure-defaults` Security Review, Branch-Protection Audit & Memory):** Removed the constant `"synapse-mcp-hmac"` fallback in `verifyMcpRequestSignature` (`auditChatAndMcp.ts`) and replaced `Math.random()` with `crypto.randomBytes(16)` for blueprint secrets (`blueprints/route.ts`, `blueprintDomainAndOtaTools.ts`); documented findings `R15`–`R25` in `docs/RISKS.md` and auth-model question `E19` in `docs/OPEN-QUESTIONS.md`; audited `main` branch protection and merge settings read-only via `gh api`; and updated `memory/{PROJECT_STATE,MILESTONES,BLACKBOX}.md`, `docs/ROADMAP.md`, and `playbooks/scripts/verify-lexicon-completeness.py`.
- **Verification:** `python playbooks/scripts/verify-lexicon-completeness.py` (PASSED, 53 mandatory artifacts, `BLACKBOX.md` `<= 650` lines, 0 leaks), `python .agents/scripts/render-agent-files.py --check` (EXIT 0), `python .agents/scripts/verify-skills-lock.py` (EXIT 0, 21/21 skills), `cmp` on MCP entry files & `LICENSE` copies (EXIT 0), `bash -n scripts/*.sh` & `sh -n scripts/install-axon.sh` (EXIT 0), Go/TS file-size audit (`< 500` Go / `< 600` TS, 0 oversized), `node --check packages/mcp-server/index.mjs` (EXIT 0), `apps/core-web` suite (`npm ci`, `npm audit --audit-level=high` EXIT 0, `npx tsc --noEmit` 0 errors, `npm test` `68/68` passed across 8 suites, `npm run build` EXIT 0), and GitHub Actions CI + Release workflows green under Go `1.27.5` (`go vet`, `11/11` Go packages `>= 90.0%` `-race -cover`, ShellCheck, and Docker image builds).

### [BB-022] 2026-12-10 10:25 (CET) – [ARCH-LEXICON / v2.5.0] P0 Foundation for the Synapse Rebuild (Plan Docs, Single-Source Agent Rules & Skills, Module Skeleton)
- **Actor:** Antigravity (Gemini)
- **Type:** `ARCHITECTURE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Establish the documentation, ADR, governance, skill-pinning, and module-skeleton foundation (`P0` + `P1a`) to rebuild Synapse into a single-binary primary operations cockpit (`Z0` build over buy, `Z8` `< 5 min` single-file zero-dependency install) without modifying any `v2.5.0` runtime code or dependencies.
- **Completed Steps:**
  1. **Package A (`docs/`):** Added sanitized English rebuild specs (`docs/README.md`, `VISION.md`, `ARCHITECTURE.md`, `ROADMAP.md`, `DECISIONS.md`, `OPEN-QUESTIONS.md`, `TOOL-REPLACEMENT.md`, `DEPENDENCIES.md`, `RISKS.md`, `contracts/module.v1.md`) and `docs/adr/ADR-007` through `ADR-018` (`D1`–`D11`).
  2. **Package B (`modules/`):** Added pure-documentation directory stubs (`README.md`) for all 15 planned `module.v1` modules (`core`, `health`, `panic`, `backup`, `security`, `edge`, `deploy`, `logs`, `notify`, `status`, `archive`, `ai`, `widgets`, `stacks`, `alerts`) plus `modules/README.md`.
  3. **Package C (`.agents/`, CI & Governance):** Created single-source rules in `.agents/rules/00`–`60` and deterministic generator `.agents/scripts/render-agent-files.py` rendering `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`; replaced the legacy direct-to-`main` push rule across agent docs, hooks, `CONTRIBUTING.md`, and `.github/pull_request_template.md` with branch + PR + green CI + merge commit; pinned 16 audited third-party skills and 5 local Synapse skills in `.agents/skills/` + `skills-lock.json` verified by `.agents/scripts/verify-skills-lock.py` (omitting `executing-plans` due to missing external `../subagent-driven-development/` dependency); added `.gitattributes` and CI drift guards (`render-agent-files.py --check`, `verify-skills-lock.py`, and `cmp` on duplicated MCP entry files) in `.github/workflows/ci.yml`.
  4. **Package D (`memory/` & Verifier):** Documented the newest-first `<= 650`-line Blackbox rotation convention (`memory/archive/README.md`), updated `memory/PROJECT_STATE.md` (`ARCH-LEXICON`, `RULE-CARTRIDGES`, Section `5. Rebuild Track`) and `memory/MILESTONES.md` (`Phase 9`), and extended `playbooks/scripts/verify-lexicon-completeness.py` with the new mandatory artifacts and `650`-line `BLACKBOX.md` cap.
  5. **Package E (`README.md` & `CONTRIBUTING.md`):** Aligned documented Go statement coverage thresholds from `>= 85%` to the enforced `>= 90%` gate.
- **Verification:** `python playbooks/scripts/verify-lexicon-completeness.py` (PASSED, 46 mandatory artifacts, `BLACKBOX.md` `<= 650` lines, 0 leaks), `python .agents/scripts/render-agent-files.py --check` (EXIT 0), `python .agents/scripts/verify-skills-lock.py` (EXIT 0, 21/21 skills), `cmp apps/core-web/mcp-stdio.mjs packages/mcp-server/index.mjs` (EXIT 0), `node --check packages/mcp-server/index.mjs` (EXIT 0), Go/TS file-size checks (0 oversized), and `apps/core-web` suite (`npm ci`, `npm audit --audit-level=high` EXIT 0, `npx tsc --noEmit` 0 errors, `npm test` `59/59` passed, `npm run build` EXIT 0). Go isn't installed locally on this Windows workstation; Go `>= 90%` race/coverage verification runs in GitHub Actions CI.

### [BB-021] 2026-12-08 20:15 (UTC) – [ARCH-LEXICON / v2.5.0] Repair GitHub Actions CI and Release Workflows
- **Actor:** Cursor Grok 4.7
- **Type:** `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** The latest `ci.yml` run on `main` failed because the v2.5.0 governance rename in `AGENTS.md` (`Strict Single-Repository Isolation`) no longer matched the stale assertion `Strict Single-Repository Scope`. Both workflows also drifted from the current toolchain and from the 90% Go coverage gate.
- **Completed Steps:**
  1. Updated the version-parity assertion in `apps/core-web/src/__tests__/api-routes.test.ts` to require `Strict Single-Repository Isolation` and the sibling-directory rule. Replaced `t.Context()` in `agents/axon/internal/tunnel/identity_test.go` with `context.Background()` so the Go 1.23 module still compiles (`testing.T.Context` exists only in Go 1.24).
  2. Moved the Go race and `>= 90%` per-package gate into `playbooks/scripts/verify-go-coverage.sh`, and made a non-zero `go test` status fail the gate even when a coverage percentage is still printed.
  3. Updated `.github/workflows/ci.yml` to Node 24 actions (`actions/checkout@v7`, `actions/setup-go@v7`, `actions/setup-node@v7`), Go 1.24 module caching, ShellCheck on `scripts/`, and read-only `contents` permission. Removed the tag-only `release-binaries` job so it no longer races with `.github/workflows/release.yml` on the same GitHub Release.
  4. Updated `.github/workflows/release.yml` to the same Go 1.24 / 90% gate, rejected non-semver publish tags, and added a pull-request path that builds binaries and both Docker images with `push: false`. Publishing still uses `secrets.GITHUB_TOKEN` only, and only for `v*.*.*` tags or `workflow_dispatch`.
  5. Removed deprecated `devIndicators.appIsrStatus` and `devIndicators.buildActivity` from `apps/core-web/next.config.ts`. Next.js 15.5 ignores both keys and warned on every production build.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` (PASSED), `shellcheck -S warning` (0 warnings), `bash playbooks/scripts/verify-go-coverage.sh` (11/11 packages `>= 90.0%`, tunnel `90.2%`), `npm test` (`59/59`), `npx tsc --noEmit` (0 errors), `npm audit --audit-level=high` (exit 0), and `npm run build` (exit 0). Docker image publish is not run locally; pull requests build both images with `push: false`.

### [BB-020] 2026-11-03 22:38 (CET) – [ARCH-LEXICON / v2.5.0] AI Enforcement Directives (`AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `.github/copilot-instructions.md`) & Mandatory Same-Turn Post-Change Protocol
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `SECURITY` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Standardize and harden the 4 AI enforcement files (`AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `.github/copilot-instructions.md`) with strict Single-Repository Isolation (`CWD` only), Language Standard (Chat: German, Repository: 100% English), and the Mandatory Post-Change Protocol ("No batching. No postponing. No skipping steps." — same-turn commit & push after every change).
- **Completed Steps:**
  1. Updated `AGENTS.md` with the explicit Mandatory Post-Change Protocol and same-turn commit/push checklist.
  2. Updated `GEMINI.md` and `CLAUDE.md`, and created `.github/copilot-instructions.md` with direct references to `AGENTS.md` and the explicit 4-step Post-Change Checklist.
  3. Updated `playbooks/scripts/verify-lexicon-completeness.py` to require `.github/copilot-instructions.md` alongside `AGENTS.md`, `GEMINI.md`, and `CLAUDE.md`.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` (`PASSED`).

### [BB-019] 2026-11-03 16:55 (CET) – [MCP-SERVER / CORE-WEB / v2.5.0] Public npm Registry Publication of `@solidstatenetwork/synapse@2.5.0` & `@solidstatenetwork/synapse-mcp-server@2.5.0`
- **Actor:** Antigravity AI & Project Lead
- **Type:** `RELEASE` | `MCP-SERVER` | `ARCH-LEXICON`
- **Affected Modules:** `MCP-SERVER`, `CORE-WEB`, `ARCH-LEXICON`
- **Goal / Context:** Publish `@solidstatenetwork/synapse@2.5.0` (`apps/core-web`) and `@solidstatenetwork/synapse-mcp-server@2.5.0` (`packages/mcp-server`) to the official npm registry (`https://www.npmjs.com/package/@solidstatenetwork/synapse`) to enable `npx @solidstatenetwork/synapse` installation and M8ven npm adoption/publisher cross-verification.
- **Completed Steps:**
  1. Normalized `bin`, `files`, and `repository` fields in `apps/core-web/package.json` and `packages/mcp-server/package.json`.
  2. Published `@solidstatenetwork/synapse@2.5.0` and `@solidstatenetwork/synapse-mcp-server@2.5.0` to `https://registry.npmjs.org/` with public access.
  3. Added the official npm version badge to `README.md` and recorded `[BB-019]` in `memory/BLACKBOX.md`.
- **Verification:** `npm view "@solidstatenetwork/synapse" version` -> `2.5.0`, `python playbooks/scripts/verify-lexicon-completeness.py` (`PASSED`).

### [BB-018] 2026-11-03 12:18 (CET) – [MCP-SERVER / CORE-WEB / v2.5.0] M8ven MCP Trust Index Verification Upgrade: 42-Tool Isolated `server.registerTool` Handlers & Sandbox Stdio Entrypoint
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `TEST`
- **Affected Modules:** `MCP-SERVER`, `CORE-WEB`, `ARCH-LEXICON`
- **Goal / Context:** Maximize M8ven MCP Trust Index verification for subpath `apps/core-web` (`repo:solidstatenetwork/synapse#apps/core-web`) by exposing a runnable zero-dependency Stdio MCP binary (`mcp-stdio.mjs`), `@solidstatenetwork/synapse` package identity, and isolated `server.registerTool(...)` handlers for all 42 tools.
- **Completed Steps:**
  1. Updated `apps/core-web/package.json` with `"name": "@solidstatenetwork/synapse"`, removed `"private": true`, and added `"main": "./mcp-stdio.mjs"` plus `"bin"` entrypoints (`synapse`, `synapse-mcp`, `synapse-mcp-server`).
  2. Created `apps/core-web/mcp-stdio.mjs` (and synchronized `packages/mcp-server/index.mjs`) as a self-contained zero-dependency Stdio/HTTP MCP server exposing all 42 annotated tools, 6 Lexicon resources, and stack prompts.
  3. Created `apps/core-web/src/lib/mcp/registeredTools.ts` (`438` lines) and `apps/core-web/src/lib/mcp/registeredExtendedTools.ts` (`472` lines) registering all 42 Synapse MCP tools via `server.registerTool(...)` with inline JSON schemas, all 4 boolean safety annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`), and isolated `try/catch` handlers, wired into `apps/core-web/src/app/api/mcp/route.ts`.
  4. Added unit test `59. M8.7` in `apps/core-web/src/__tests__/v250-enterprise.test.ts` referencing and verifying all 42 registered MCP tools and `mcp-stdio.mjs`.
- **Verification:** `node --check apps/core-web/mcp-stdio.mjs` (`EXIT 0`), `npx tsc --noEmit` (`0` errors), `59/59` TypeScript unit tests passing, and `python playbooks/scripts/verify-lexicon-completeness.py` (`PASSED`).

### [BB-017] 2026-11-03 10:00 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.0] Single-Repository Clean-Up, De-Coupling, Structural Consolidation & 100% English Standardization
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `SECURITY` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`, `CORE-WEB`, `AI-ORCHESTRATOR`, `RULE-CARTRIDGES`
- **Goal / Context:** Enforce strict single-repository isolation (`CWD` only, zero cross-repo references), remove decoupled bridge/template/duplicate governance clutter, and standardize 100% of repository documentation, architecture specs, memory files, playbooks, and governance scripts in English.
- **Completed Steps:**
  1. Removed decoupled bridge, design, template, secondary locale README, and duplicate IDE rule files.
  2. Translated `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `memory/PROJECT_STATE.md`, `memory/MILESTONES.md`, `memory/BLACKBOX.md`, `architecture/00`–`04`, `playbooks/01`–`02`, and `.agents/scripts/*.py` into 100% idiomatic English and added explicit **Strict Single-Repository Boundary** and **100% English Repository Standard** rules.
  3. Removed external sibling repository references from `README.md`, `BrainVaultAndWorkspaceViews.tsx`, `promptBuilder.ts`, `cartridges/solidstate-public-cleanroom.md`, `cartridges/solidstate-private-infra.md`, and `api-routes.test.ts`.
  4. Updated `playbooks/scripts/verify-lexicon-completeness.py` to verify the streamlined required file set and fail if deleted cross-repo bloat files or forbidden references reappear.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` (`EXIT 0`), `npx tsc --noEmit` (`0` errors), `58/58` TypeScript unit tests passing, `11/11 >= 90.0%` Go statement coverage, and green GitHub Actions CI.

### [BB-016] 2026-11-02 23:35 (CET) – [ARCH-LEXICON / v2.5.0] Addition of Automated Lexicon & Clean-Room Verifier (`playbooks/scripts/verify-lexicon-completeness.py`)
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `SECURITY` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Provide an automated verification script `playbooks/scripts/verify-lexicon-completeness.py` to enforce mandatory governance/memory files and Clean-Room guardrails.
- **Completed Steps:**
  1. Created `playbooks/scripts/verify-lexicon-completeness.py` validating all mandatory governance, architecture, and memory files as well as Clean-Room IP/path/secret guardrails.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` passed with `EXIT 0`.

### [BB-015] 2026-11-02 22:55 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.0] UI/UX Design Token Audit for the Synapse Canvas Layout
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `UI` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`, `CORE-WEB`
- **Goal / Context:** Document the dark control-plane canvas tokens (`#14161a` `.nb-canvas-grid`, `228px`/`68px` collapsible sidebar, and `380px` inspector drawer) used by the Synapse WebUI.
- **Completed Steps:**
  1. Verified dark-mode color hierarchy and layout geometry across `apps/core-web/src/app/globals.css` and `tailwind.config.ts`.
- **Verification:** Pre-commit guardrail and TypeScript build passed with `EXIT 0`.

### [BB-014] 2026-11-02 20:20 (CET) – [CORE-GATEWAY / AXON-AGENT / AI-ORCHESTRATOR / BRAIN-VAULT / MCP-SERVER / v2.5.0] Full Implementation & Verification of Phase 8 (`v2.5.0`, `M8.1`–`M8.6`): Real-Time X.509 CRL Revocation, Signed Topology Bundles & Drift Simulator, Multi-Stage DAG Playbooks, Procfs Anomaly Detector & OpenMetrics Exporter
- **Actor:** Antigravity AI & Project Lead
- **Type:** `RELEASE` | `SECURITY` | `FEATURE` | `TEST` | `ARCH-LEXICON`
- **Affected Modules:** `CORE-GATEWAY`, `AXON-AGENT`, `AI-ORCHESTRATOR`, `BRAIN-VAULT`, `MCP-SERVER`, `PROTO-WIRE`, `ARCH-LEXICON`
- **Goal / Context:** Complete end-to-end implementation and verification of all 6 milestones of Phase 8 (`v2.5.0`, `M8.1`–`M8.6`) per [`memory/MILESTONES.md`](./MILESTONES.md).
- **Completed Steps:**
  1. **`M8.1` – Real-Time X.509 Certificate Revocation List (`CRL.json`) & Instant Session Eviction (`apps/core-gateway/internal/pki/crl.go`, `internal/hub/eviction.go`, `apps/core-gateway/main.go`):**
     - Implemented persistent X.509 serial-number revocation list (`CRL.json` with atomic `.bak` self-healing) in `pki.Authority` (`RevokeCertSerial`, `IsCertRevoked`, `ListRevokedCerts`) wired directly into `ServerTLSConfig().VerifyPeerCertificate` and `RenewClientCert`.
     - Added `EvictNode(nodeID, reason)` and `GetNodeCertSerial(nodeID)` in the Yamux hub along with `POST /api/v1/nodes/revoke` and `GET /api/v1/pki/crl` in `core-gateway`, linked to `core_manage_node_enrollment` (`remove_node`).
  2. **`M8.2` – Cryptographically Signed Topology Bundles (`HMAC-SHA256`) & Dry-Run Drift Simulator (`apps/core-web/src/lib/vault/v250Enterprise.ts`, `topologyAndCanaryTools.ts`):**
     - Implemented `signTopologyBundle`, `verifyTopologyBundleSignature`, and `simulateTopologyBundleDrift` (`simulate_apply`); export automatically signs canonical topology payloads, import verifies the signature prior to any mutation, and `simulate_apply` deterministically computes services, ports, cartridges, and stacks to add or update without side effects.
  3. **`M8.3` – Multi-Stage DAG Playbooks & Event-Driven Webhook Triggers (`v250Enterprise.ts`, `playbookAndApprovalTools.ts`, `/api/playbooks/webhook/route.ts`):**
     - Implemented multi-stage DAG playbooks (`steps` with `on_success` / `on_failure` branching, Pre-Flight Time-Machine Checkpoint `chk-...`, and automatic rollback on step failure) plus `POST /api/playbooks/webhook` (`X-Synapse-Webhook-Token` / `HMAC-SHA256` signature verification).
  4. **`M8.4` – Lightweight Procfs/Socket Anomaly Detector & PTY Resource Quota Guard (`agents/axon/internal/health/anomaly.go`, `internal/pty/pty_discovery.go`, `pty.go`):**
     - Added `CollectProcfsAndAnomalyTelemetry` (`open_fds`, `outbound_conns`, `AnomalyAlerts`: `ANOMALY_CPU_SPIKE`, `ANOMALY_FD_EXHAUSTION`, `ANOMALY_OUTBOUND_BURST`) in the `axon` health collector and `BuildQuotaWrappedCommand` (`ulimit -v` / `ulimit -t`) in the PTY executor.
  5. **`M8.5` & `M8.6` – OpenMetrics Exporter (`/api/metrics` & `:8081/metrics`), Policy-as-Code Gate (`orchestrator.ts` & `v250Enterprise.ts`) & Full-Stack Test Matrix (`58/58` TS Tests & `11/11 >= 90.0%` Go Coverage):**
     - Implemented Prometheus/OpenMetrics endpoints in `apps/core-gateway/metrics.go` (`:8081/metrics`) and `apps/core-web/src/app/api/metrics/route.ts` (`/api/metrics`) with optional Bearer token protection (`SYNAPSE_METRICS_TOKEN`), signed audit snapshots (`createSignedAuditSnapshot` / `AuditSnapshot.json`), declarative Policy-as-Code evaluation (`evaluatePolicyAsCode` with `path_prefixes`, `deny` > `require_approval` > `allow` precedence in `interceptAndExecuteTool`), and `src/__tests__/v250-enterprise.test.ts` (Tests `48`–`58`).
- **Verification:** `58/58` TypeScript tests passing (`0` errors), `npx tsc --noEmit` (`0` errors), `npm audit --audit-level=high` (`0` vulnerabilities), all `.go` files `< 500` lines and all `.ts`/`.tsx` files `< 600` lines, all 11 Go packages `>= 90.0%` statement coverage.

### [BB-013] 2026-11-02 15:40 (CET) – [MCP-SERVER / BRAIN-VAULT / CORE-GATEWAY / AXON-AGENT / v2.4.0] Full Implementation & Verification of Phase 7 (`v2.4.0`, `M7.1`–`M7.6`) & Specification of Phase 8 (`v2.5.0`, `M8.1`–`M8.6`)
- **Actor:** Antigravity AI & Project Lead
- **Type:** `RELEASE` | `SECURITY` | `FEATURE` | `TEST` | `ARCH-LEXICON`
- **Affected Modules:** `MCP-SERVER`, `BRAIN-VAULT`, `CORE-GATEWAY`, `AXON-AGENT`, `PROTO-WIRE`, `ARCH-LEXICON`
- **Goal / Context:** Complete implementation and end-to-end verification of all milestones in Phase 7 (`v2.4.0`, `M7.1`–`M7.6`) and specification of Phase 8 (`v2.5.0`, `M8.1`–`M8.6`).
- **Completed Steps:**
  1. **`M7.1` – 3-Tier MCP Scopes, Per-Key Rate Limits, HMAC-SHA256 Signing & `Audit.jsonl` Hash Chain (`auditChatAndMcp.ts`, `/api/mcp/route.ts`):**
     - Implemented `isAdminOnlyMcpToolCall` wired into `executeMcpTool`, configurable sliding-window rate limits (`rate_limit_per_min` per API key), optional `HMAC-SHA256` request signature verification (`verifyMcpRequestSignature` with 300s replay window), and cryptographic `SHA-256` hash chaining (`prev_hash` + `entry_hash` from `GENESIS`) in `appendAuditLog` and `verifyAuditChain(projectId)`.
  2. **`M7.2` – Go `core-gateway` & `axon` mTLS 1.3 Auto-Rotation, Curve Pinning, Deep Ancestor Symlink Jail & `AllowedCommands` (`proto/tunnel.pb.go`, `pki.go`, `hub.go`, `diagnostics.go`, `tunnel.go`, `fs.go`, `diff.go`, `guard.go`):**
     - Added `StreamTypeCertRenew = 5`, `RenewClientCert`, `NeedsCertRotation`, and `RotateTargetCertificate`; pinned TLS 1.3 ECDHE curves (`X25519`, `CurveP256`); hardened `ResolvePath` in `fs.go` against broken/ancestor symlinks; and added `ValidateCommandWithAllowlist` in `guard.go`.
  3. **`M7.3` – Standalone MCP Server (`packages/mcp-server/package.json` & `index.mjs`):**
     - Created dependency-free Node.js Stdio/HTTP MCP server (`@solidstatenetwork/synapse-mcp-server`) exposing all 42 annotated tools, 6 lexicon resources, `signMcpPayload`, and offline fallback.
  4. **`M7.4` – `PBKDF2-SHA256` Secret KDF & 100% Atomic Persistence (`vault.ts`, `lexiconGovernance.ts`, `cartridges.ts`, `disasterRecoveryTools.ts`):**
     - Upgraded `encryptSecretsMap` / `decryptSecretsMap` to `PBKDF2-SHA256` (`100,000` iterations + 16-byte salt) with legacy SHA-256 fallback and replaced remaining `fs.writeFileSync` calls with `atomicWriteTextSync`.
  5. **`M7.5` & `M7.6` – CI Supply-Chain Gates & Test Suite Expansion (`47/47` TS Tests & `11/11 >= 88%` Go Coverage):**
     - Extended `.github/workflows/ci.yml` with `npm audit --audit-level=high`, `node --check packages/mcp-server/index.mjs`, CycloneDX SBOM generation, and `src/__tests__/v240-security.test.ts`.
- **Verification:** `47/47` TypeScript tests passing, `npx tsc --noEmit` (`0` errors), `npm audit --audit-level=high` (`0` vulnerabilities), all 11 Go packages `>= 88.0%` coverage.

### [BB-012] 2026-11-02 14:00 (CET) – [ARCH-LEXICON / MCP-SERVER / BRAIN-VAULT / CORE-GATEWAY / AXON-AGENT / v2.4.0 Roadmap] Forensic Codebase Audit & Design of the Phase 7 (`v2.4.0`, `M7.1`–`M7.6`) Enterprise Security Roadmap
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `SECURITY` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`, `MCP-SERVER`, `BRAIN-VAULT`, `CORE-GATEWAY`, `AXON-AGENT`
- **Goal / Context:** Systematic audit of `apps/core-web`, `apps/core-gateway`, `agents/axon`, and `.github/workflows/ci.yml` to specify the `v2.4.0` (Phase 7: `M7.1`–`M7.6`) security hardening roadmap and harmonize tool counts (`42 Tools total: 38 Core/Node Tools + 4 MCP Meta-Tools`).
- **Completed Steps:**
  1. Audited `/api/mcp/route.ts`, `vault.ts`, `pki.go`, and `tunnel.go` and specified milestones `M7.1` through `M7.6` in `memory/MILESTONES.md` and `memory/PROJECT_STATE.md`.
  2. Synchronized `architecture/00-product-vision.md` and `architecture/03-ai-orchestrator-and-mcp-server.md` to document all 42 tools (`38` Core/Node tools + `4` MCP meta-tools).
- **Verification:** Clean-Room Guard (`0` private IPs/domains/secrets), `npx tsc --noEmit` (`0` errors), `npm test` (`33/33` passed).

### [BB-011] 2026-11-02 13:45 (CET) – [MCP-SERVER / ARCH-LEXICON / v2.3.0] M8ven Verified Badge Claim (`solidstatenetwork-synapse-rv3on4`), Hardened MCP Sliding-Window Rate Limiting, Centralized `process.env` Resolution & `PRIVACY.md` Directory Compliance
- **Actor:** Antigravity AI & Project Lead
- **Type:** `SECURITY` | `FEATURE` | `TEST` | `ARCH-LEXICON`
- **Affected Modules:** `MCP-SERVER`, `ARCH-LEXICON`, `CORE-WEB`, `BRAIN-VAULT`
- **Goal / Context:** Embed the official M8ven Verified Badge in `README.md`, add hardened sliding-window rate limiting (`checkMcpRateLimit`, `429 Too Many Requests`, `Retry-After`, `X-RateLimit-Limit`), centralize `getCoreGatewayUrl()` and `resolveVaultBaseDir()`, and provide `PRIVACY.md` for MCP directory compliance.
- **Completed Steps:**
  1. Added M8ven Verified Badge to `README.md` and created `PRIVACY.md` (root & `apps/core-web/PRIVACY.md`).
  2. Added sliding-window rate limiting (`120 req/min` per `clientId`, `MCP_RATE_LIMIT_MAX_BUCKETS = 512`) in `apps/core-web/src/app/api/mcp/route.ts` and extracted `isReadOnlyMcpToolCall` to `src/lib/vault/auditChatAndMcp.ts`.
  3. Centralized `getCoreGatewayUrl()` in `src/lib/gatewayClient.ts` and `resolveVaultBaseDir()` in `src/lib/vault.ts`.
- **Verification:** M8ven Score = `89/100` (`Grade B`, `sub_scores.code: 100/100`), `npm audit` = `0 vulnerabilities`, `npx tsc --noEmit` = `0 errors`, `npm test` = `33/33 passed`.

### [BB-010] 2026-11-02 12:35 (CET) – [MCP-SERVER / AI-ORCHESTRATOR / CORE-WEB / v2.3.0] M8ven Security Audit Remediation, 42-Tool MCP Safety Annotations & Cross-Platform Test Hardening
- **Actor:** Antigravity AI & Project Lead
- **Type:** `SECURITY` | `FEATURE` | `TEST` | `ARCH-LEXICON`
- **Affected Modules:** `MCP-SERVER`, `AI-ORCHESTRATOR`, `CORE-WEB`, `ARCH-LEXICON`
- **Goal / Context:** Remediate all findings reported in the M8ven Security Audit: upgrade pinned `Next.js` and `PostCSS` dependencies, add explicit MCP Safety Annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) for all 42 integrated MCP tools, and harden `llm-and-ota.test.ts` for cross-platform execution on Linux and Windows.
- **Completed Steps:**
  1. Upgraded `next` and `eslint-config-next` to `^15.5.28` and `postcss` to `^8.5.23` in `apps/core-web/package.json` (`npm audit`: `0 vulnerabilities`).
  2. Added `getMcpToolSafetyAnnotations(toolName)` and explicit `annotations` literals across `toolSchemas.ts`, `extendedToolSchemas.ts`, and `/api/mcp/route.ts` for all 42 tools.
  3. Added cross-platform `go.cmd`/`systemctl.cmd` shims and `path.delimiter` support in `apps/core-web/src/__tests__/llm-and-ota.test.ts`.
- **Verification:** `npm audit` = `0 vulnerabilities`, `npx tsc --noEmit` = `0 errors`, `npm test` = `33/33 passed`.

### [BB-009] 2026-11-01 03:09 (CET) – [BRAIN-VAULT / AI-ORCHESTRATOR / MCP-SERVER / CORE-WEB / v2.3.0] Lexicon-Everywhere: 4-Doc Topology Bundles, Vault Search, MCP Resources, Remote Muscle Workspace Sync & Remote FS Clean-Room Guard
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `RELEASE`
- **Affected Modules:** `BRAIN-VAULT`, `AI-ORCHESTRATOR`, `MCP-SERVER`, `CORE-WEB`, `CONTAINER-LAB`
- **Goal / Context:** Integrate the 4-Document Brain Vault (`Architecture.md`, `Memory.md [BB-XXX]`, `Milestones.md`, `AGENTS.md`) and `public`/`private` Clean-Room governance across Topology Bundles, Vault Search, `@` context mentions, MCP resources, 1-click Muscle workspace synchronization (`sync_lexicon_to_node`), and remote filesystem writes (`node_fs_operation`).
- **Completed Steps:**
  1. Extended `SynapseTopologyBundle` in `topologyAndCanaryTools.ts` with `visibility` and `lexicon_docs`.
  2. Extended `executeCoreVaultSearch`, `expandContextMentions`, and `/api/mcp/route.ts` with `Milestones.md` and `AGENTS.md`.
  3. Implemented `syncLexiconDocsToMuscleNode` in `lexiconGovernance.ts` with Pre-Flight Checkpoint support and wired `sanitizeBrainContentForVisibility` into `node_fs_operation`.
- **Verification:** Go coverage `88.0%`, TS line coverage `>= 91%`, max Go `499` lines, max TS `< 600` lines, `0` `any` types.

### [BB-008] 2026-11-01 02:45 (CET) – [BRAIN-VAULT / AI-ORCHESTRATOR / MCP-SERVER / AXON-AGENT / v2.2.0] 4-Doc AI Lexicon, Public/Private Clean-Room Governance, Scoped MCP Key Tool & 100% Ephemeral PTY GC
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `RELEASE`
- **Affected Modules:** `BRAIN-VAULT`, `AI-ORCHESTRATOR`, `MCP-SERVER`, `AXON-AGENT`, `CORE-WEB`, `CONTAINER-LAB`
- **Goal / Context:** Embed the 5-step engineering protocol directly into the internal Synapse AI with `PUBLIC (Clean-Room)` vs. `PRIVATE (Infrastructure)` project governance, programmatic MCP key management (`core_manage_mcp_keys`), and 100% Ephemeral PTY Garbage Collection in the Axon agent.
- **Completed Steps:**
  1. Created `apps/core-web/src/lib/vault/lexiconGovernance.ts` for the 4-Document Brain Vault and `sanitizeBrainContentForVisibility`.
  2. Added `cartridges/solidstate-public-cleanroom.md` and `cartridges/solidstate-private-infra.md`.
  3. Implemented `core_manage_mcp_keys` (`list`, `create`, `revoke`) and added `deep-search-`, `self-heal-`, and `link-probe-` to `IsEphemeralSessionID` in `pty_discovery.go`.
- **Verification:** Go coverage `88.0%`, TS line coverage `>= 91%`, max Go `499` lines, max TS `< 600` lines, `0` `any` types.

### [BB-007] 2026-11-01 02:06 (CET) – [CORE-WEB / AI-ORCHESTRATOR / v2.1.0] 1-Click Topology Bundle UI, Multi-Node Canary UI & Pre-Flight Cron/Playbook Checkpoints
- **Actor:** Antigravity AI & Project Lead
- **Type:** `FEATURE` | `UI` | `RELEASE`
- **Affected Modules:** `CORE-WEB`, `AI-ORCHESTRATOR`, `CONTAINER-LAB`
- **Goal / Context:** Expose Topology Bundle (`synapse-stack/v2.0`) and Multi-Node Canary tools directly in the WebUI (`BrainVaultView` & `PeersView`) and add automatic Pre-Flight Time-Machine Checkpoints (`checkpoint_id`) for all cron runbook and playbook mutations.
- **Completed Steps:**
  1. Extended `POST /api/projects`, `BrainVaultAndWorkspaceViews.tsx`, and `PeersView.tsx` with topology bundle export/import and canary rollout controls.
  2. Added automatic Pre-Flight Checkpoints (`checkpoint_id`) to `core_manage_cron_jobs` and `core_manage_playbooks`.
- **Verification:** Go coverage `88.0%`, TS line coverage `>= 94%`, max Go `499` lines, max TS `596` lines.

### [BB-006] 2026-11-01 01:40 (CET) – [AI-ORCHESTRATOR / MCP-SERVER / v2.0.0] Declarative Topology Bundles, Multi-Node Canary Rollouts, Lexicon Self-Test & Domain-TLS Checkpoints
- **Actor:** Antigravity AI & Project Lead
- **Type:** `FEATURE` | `ARCHITECTURE` | `RELEASE`
- **Affected Modules:** `AI-ORCHESTRATOR`, `MCP-SERVER`, `CORE-WEB`, `ARCH-LEXICON`, `CONTAINER-LAB`
- **Goal / Context:** Complete major release `v2.0.0` with portable declarative project topology bundles (`synapse-stack/v2.0`), staged multi-node canary rollouts, live architecture lexicon self-test in `/api/debug`, and Pre-Flight Checkpoints for domain/TLS updates.
- **Completed Steps:**
  1. Created `topologyAndCanaryTools.ts` (`core_manage_topology_bundle` and `core_cluster_canary_exec`).
  2. Extended `/api/debug/route.ts` (`self_test`) with the `lexicon_and_governance` verification stage and added Pre-Flight Checkpoints to `core_manage_domain_tls`.
- **Verification:** Go coverage `88.0%`, TS line coverage `94.34%`, max Go `499` lines, max TS `596` lines.

### [BB-005] 2026-11-01 01:16 (CET) – [ARCH-LEXICON / v1.9.0] Introduction of the Architecture Lexicon, AI Governance & Public Pre-Commit Guardrails
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `SECURITY`
- **Affected Modules:** `ARCH-LEXICON` (`architecture/00`–`04`, `memory/*`, `playbooks/01`–`02`, `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.agents/hooks.json`, `.githooks/pre-commit`, `README.md`)
- **Goal / Context:** Establish the modular architecture specifications (`architecture/00`–`04`), persistent project memory (`memory/`), Standard Operating Procedures (`playbooks/`), session-start context injection, and `.githooks/pre-commit` blocker.
- **Completed Steps:**
  1. Created `architecture/00-product-vision.md` through `04-resilience-security-and-ota.md`, `memory/PROJECT_STATE.md`, `memory/MILESTONES.md`, `memory/BLACKBOX.md`, `playbooks/01`–`02`, `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, and `.githooks/pre-commit`.
- **Verification:** Zero-Private-Data scan (`0` hits), pre-commit hook active, all Go and TypeScript tests 100% green.

### [BB-004] 2026-11-01 00:55 (CET) – [AI-ORCHESTRATOR / MCP-SERVER / v1.9.0] Service Workbench, RBAC & AI-Endpoint Tools, Pre-Flight Custom-Service Checkpoints & Studio Badges
- **Actor:** Antigravity AI & Project Lead
- **Type:** `FEATURE` | `RELEASE`
- **Affected Modules:** `AI-ORCHESTRATOR`, `MCP-SERVER`, `CORE-WEB`, `CONTAINER-LAB`
- **Goal / Context:** Complete 100% AI/MCP parity for the interactive Service Workbench (`GET`/`POST`/`PUT`/`DELETE`/`SQL`), RBAC/2FA status, and AI endpoint configuration, plus automatic Pre-Flight Checkpoints during custom service deployment.
- **Completed Steps:**
  1. Created `workbenchAndAuthTools.ts` (`core_invoke_service_action`, `core_manage_auth_and_ai`) and added Pre-Flight Checkpoints (`checkpoint_id`) to `deployCustomServiceOnMuscle` and `triggerGitOpsWebhookRedeploy`.
- **Verification:** Go coverage `88.0%`, TS line coverage `94.31%`, CI green.

### [BB-003] 2026-11-01 00:36 (CET) – [AI-ORCHESTRATOR / AXON-AGENT / v1.8.0] Playbooks & Approvals AI/MCP Tools, Complete Ephemeral PTY GC & Blueprint/OTA Badges
- **Actor:** Antigravity AI & Project Lead
- **Type:** `FEATURE` | `RELEASE`
- **Affected Modules:** `AI-ORCHESTRATOR`, `AXON-AGENT`, `CORE-WEB`
- **Goal / Context:** Expose `core_manage_playbooks` and `core_manage_approvals` to AI/MCP, reap all remaining one-shot PTY sessions in `axon`, and display `checkpoint_id` badges in Blueprints & System Update UI.
- **Completed Steps:**
  1. Implemented `playbookAndApprovalTools.ts` and added `svc-cleanup-`, `sys-update-`, `mesh-`, and `custom-svc-` prefixes to `IsEphemeralSessionID` (`pty_discovery.go`).
- **Verification:** Go coverage `88.0%`, TS coverage `94.30%`, CI green.

### [BB-002] 2026-11-01 00:15 (CET) – [AI-ORCHESTRATOR / CONTAINER-LAB / v1.6.0 & v1.7.0] Firewall/Cartridges/Cluster/Projects/Diagnostics Tools, Container-Native OTA & 2-Container Lab
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `FEATURE` | `RELEASE`
- **Affected Modules:** `CONTAINER-LAB`, `AI-ORCHESTRATOR`, `CORE-WEB`
- **Goal / Context:** Transition local development to two isolated containers (`containers/manage.sh`: `synapse-core` + `synapse-muscle`), modularize tool schemas (`extendedToolSchemas.ts`), and implement container-native OTA rollouts.
- **Completed Steps:**
  1. Built `containers/` setup (`core/Dockerfile`, `muscle/Dockerfile`, `docker-compose.yml`, `manage.sh`) and implemented `firewallCartridgeAndClusterTools.ts` and `projectAndDiagnosticTools.ts`.
- **Verification:** Local containers healthy on `:3000`/`:8081`/`:8443`, all CI & release pipelines green.

### [BB-001] 2026-10-31 22:30 (CET) – [GLOBAL / v1.0.0 – v1.5.0] Production Milestone v1.0.0 & Expansion of the DevOps, Resilience & Blueprint Suites
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `RELEASE`
- **Affected Modules:** All Modules (`PROTO-WIRE` through `CORE-WEB`)
- **Goal / Context:** Complete the `v1.0.0` public Clean-Room architecture (`< 500` Go / `< 600` TS lines, `>= 85%` Go / `>= 90%` TS coverage) and expand through `v1.5.0` (GitOps, Live Logs, Disaster Recovery, SecOps, Hot-Reload, SQLite Studio, Self-Healing, Service Mesh, Blueprints, Domain/TLS & 6-stage Self-Test).
- **Verification:** 100% green GitHub Actions CI and multi-arch release pipelines (`v1.0.0` through `v1.5.0`).
