<!-- GENERATED FILE, do not edit. Source: .agents/rules/*.md. Regenerate: python .agents/scripts/render-agent-files.py -->

# 🤖 AGENTS.md — AI Engineering Manual & Governance for Synapse

> **MANDATORY DIRECTIVE FOR ALL AI AGENTS (Antigravity, Claude Code, Gemini, Cursor, Windsurf, GitHub Copilot, Codex):**
> - **Read these rules BEFORE doing anything.**
> - **Follow them at all times — zero exceptions.**
> - **Never commit or push directly to `main` — ship every change via branch, pull request, green CI, and merge commit.**
> - **Repository rules in `.agents/rules/*.md` always override conflicting instructions in skills.**

---

## 1. Strict Single-Repository Isolation & Language Standard

1. **Strict Single-Repository Isolation (Operate Strictly in `CWD`):**
   - Always operate **100% inside the current working directory (`CWD`)** of this repository (`SolidStateNetwork/Synapse`).
   - **Never** read, modify, run git/build commands, or execute scripts in sibling directories (`../`) or on external servers unless explicitly instructed by the user.
   - Keep this repository 100% self-contained with zero references to external sibling projects.
2. **Language Standard (Chat: German · Repository: 100% English):**
   - Communicate with the user in the chat in **German**.
   - Write **100% of repository files** (`README.md`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `.github/copilot-instructions.md`, `docs/*`, `modules/*`, `memory/*`, `architecture/*`, `playbooks/*`, `.agents/*`, code, comments, tests, commit messages, and pull request descriptions) in **clean, idiomatic English** (only explicit i18n locale dictionaries or bilingual end-user UI copy may contain non-English strings).
3. **Step 1 — Read First Before Modifying Any File:**
   - [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md) — Active subsystems, ports, security tiers, rebuild track status, and version (`v2.5.1`).
   - [`memory/BLACKBOX.md`](./memory/BLACKBOX.md) — Chronological engineering log (`[BB-XXX]`, newest first) and foundational ADRs (`ADR-001`–`ADR-006`).
   - [`memory/MILESTONES.md`](./memory/MILESTONES.md) — Completed `v2.5.1` phases and planned rebuild phases (`P0`–`P10`).
   - [`docs/README.md`](./docs/README.md) & [`architecture/`](./architecture/) — Target rebuild documentation (`ADR-007`–`ADR-023`) and running `v2.5.1` specifications (`00`–`04`).

---

## 2. Code, Modularization & Coverage Quality Gates

- **File Size Limits:** Every Go file (`*.go`) must remain **`< 500` lines**; every TypeScript/React file (`*.ts`, `*.tsx`) must remain **`< 600` lines**; repository Python helper scripts (`*.py`) must remain **`< 300` lines**; documentation files should stay **`< 400` lines**.
- **Strict Typing:** **`0` `any` types** in TypeScript (`npx tsc --noEmit` must pass with `0` errors).
- **Test Coverage & Supply-Chain Gates:**
  - **Go:** At least **`90.0%` statement coverage** in every Go package with `-race` enabled (`go test -race -cover`, enforced by `bash playbooks/scripts/verify-go-coverage.sh`).
  - **TypeScript:** At least **`90.0%` line coverage** (`npm test -- --experimental-test-coverage`) and **`npm audit --audit-level=high`** exiting with `0`.
  - **Shell Scripts:** All scripts in `scripts/*.sh` and `scripts/dev/*.sh` must pass `bash -n`, `sh -n` (POSIX scripts), and `shellcheck -S warning`.
  - **Browser E2E & Accessibility (`docs/ENVIRONMENTS.md`):** Follow [`docs/ENVIRONMENTS.md`](./docs/ENVIRONMENTS.md) for Playwright + WCAG 2.1 AA `axe` execution (never install Playwright/Chromium directly in Termux; use `~/bin/synapse-browser` -> `proot-distro` Ubuntu on Termux, or direct `playwright test` on desktop/CI).
- **Responsive UI Discipline:** Use generic viewport breakpoints only; never hardcode device or brand names in UI rules or code.
- **Product Data vs. Developer Governance:** Files in `cartridges/*.md` are runtime product data loaded by the Synapse AI Orchestrator (`SYNAPSE_CARTRIDGES_DIR`), **not** developer rules. Developer governance lives exclusively in `.agents/rules/`.

---

## 3. Public Clean-Room Policy

- **Zero Private Infrastructure or Secrets:** Never commit API tokens, private keys (`*.key`), `Secrets.enc`, `ca.key`, `.env` files, local workstation user paths (`/home/<username>/...`), real server IP addresses or private subnets, internal fleet hostnames or domains, legacy private script filenames, or personal names and email addresses (refer only to `"the project owner"`).
- **Multi-Layer Enforcement:** Every change must pass all clean-room checks before push:
  1. `python playbooks/scripts/verify-lexicon-completeness.py` (scans all tracked text files, including `.agents/skills/**`, for forbidden patterns and bloat paths).
  2. `.githooks/pre-commit` (blocks staged keys, bearer tokens, `/home/$USER`, internal IPs/domains/hostnames, and oversized `.go`/`.ts`/`.tsx` files; enable locally via `git config core.hooksPath .githooks`).
  3. The repository `git grep` clean-room test in `apps/core-web/src/__tests__/synapse.test.ts` and the CI secret/leak scan in `.github/workflows/ci.yml`.

---

## 4. Git, Branch, Pull Request & CI Workflow

Never commit or push directly to `main`. For every change set: (1) create a branch `<type>/<slug>` from an up-to-date `main`; (2) commit in English with Conventional Commits; (3) update memory (`PROJECT_STATE`/`MILESTONES`, new `BLACKBOX` entry) in the same PR; (4) run the local gates; (5) push the branch and open a pull request against `main`; (6) wait until all CI checks are green; (7) merge with a merge commit (no squash, no rebase unless the project owner says so); (8) verify the CI run on `main` is green; (9) delete the branch. Never force-push `main`, never skip hooks (`--no-verify`), never leave uncommitted work at the end of a session.

---

## 5. Project Memory, Handover & Blackbox Convention

- **Same-PR Memory Maintenance:** Every pull request that modifies architecture, features, governance, or roadmap status must update [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`](./memory/MILESTONES.md) (when applicable) and record a new `[BB-XXX]` entry in [`memory/BLACKBOX.md`](./memory/BLACKBOX.md).
- **Blackbox Ordering ("Append-Only, Newest First"):**
  - `memory/BLACKBOX.md` is **append-only** in the sense that historical entries are never rewritten or deleted in place.
  - Entries are ordered **newest first (prepended at the top of the Chronological Engineering Log)** so `.agents/scripts/session-start-lexicon.py` continues to surface the top of the file accurately.
  - Next identifier = highest existing `[BB-XXX]` number `+ 1`.
- **650-Line Cap & Archive Rotation:** `memory/BLACKBOX.md` must stay at or below **`650` lines** (enforced by `playbooks/scripts/verify-lexicon-completeness.py`). Whenever a new entry would push the file past `650` lines, move the oldest log entries — never the file header, entry template, or ADR table — into `memory/archive/BLACKBOX-BB-001-to-BB-0NN.md` and update the archive reference at the top of `memory/BLACKBOX.md`.

---

## 6. Architecture Compliance (`v2.5.1` Runtime & Planned Rebuild)

- **Running `v2.5.1` System (`architecture/`):** Modifications to active `apps/`, `agents/`, or `proto/` code must adhere to:
  - [`architecture/00-product-vision.md`](./architecture/00-product-vision.md) — Core ("The Brain") & Muscle ("The Hands") separation and the 3 Autonomy Tiers (`TIER_1`–`TIER_3`).
  - [`architecture/01-tech-stack-and-monorepo.md`](./architecture/01-tech-stack-and-monorepo.md) — Go workspace, Next.js 15 / React 19 / TypeScript stack, and modularization/coverage gates.
  - [`architecture/02-mtls-tunnel-and-axon-agent.md`](./architecture/02-mtls-tunnel-and-axon-agent.md) — ECDSA P-256 mTLS 1.3 PKI, CRL revocation, Yamux multiplexing, Ephemeral PTY GC, and Self-Lockout Guard.
  - [`architecture/03-ai-orchestrator-and-mcp-server.md`](./architecture/03-ai-orchestrator-and-mcp-server.md) — 42-tool parity across WebUI, AI Orchestrator, and `/api/mcp` (`JSON-RPC 2.0`).
  - [`architecture/04-resilience-security-and-ota.md`](./architecture/04-resilience-security-and-ota.md) — `AES-256-GCM` `Secrets.enc`, `SHA-256` hash-chained `Audit.jsonl`, Pre-Flight Checkpoints (`chk-...`), Self-Healing, and OTA updates.
- **Rebuild Track (`docs/` & `modules/`):** All work toward the single-binary rebuild (`P1`–`P10`) must align with [`docs/VISION.md`](./docs/VISION.md), [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md), [`docs/ROADMAP.md`](./docs/ROADMAP.md), [`docs/DECISIONS.md`](./docs/DECISIONS.md) (`ADR-007`–`ADR-023`), and [`modules/README.md`](./modules/README.md).
  - Every new rebuild module must conform to [`docs/contracts/module.v1.md`](./docs/contracts/module.v1.md) (process isolation, `/healthz`, `/manifest`, `N`/`N-1` compatibility, timeouts + circuit breaker, zero cross-module Go imports).
  - Every newly proposed built-in tool replacement requires an ADR in `docs/adr/` before implementation (`ADR-013`).

---

## 7. Agent Skills & Strict Rule Precedence

- **Single Skill Directory & Lock Verification:** Repository skills live under [`.agents/skills/`](./.agents/skills/) (each folder containing a `SKILL.md` with `name` and `description` frontmatter) and are cryptographically pinned in [`skills-lock.json`](./skills-lock.json), verified in CI via `python .agents/scripts/verify-skills-lock.py`. Third-party skill files must never be edited in place; all Synapse overrides live here in `.agents/rules/`.
- **When to Activate Skills:**
  - *Synapse-specific workflows:* `blackbox-entry` (recording/rotating `[BB-XXX]` logs), `synapse-module-contract` (designing or implementing `module.v1` modules), `synapse-release` (verifying `vX.Y.Z` version parity and release gates), `axon-safe-update` (safe node-agent update and rollback flows), `panic-runbook` (`P6` break-glass design and drills).
  - *General engineering, Go, CI, containers, UI & security:* Pinned skills for planning, test-driven development, systematic debugging, verification before completion, property-based testing, Go (`golang-testing`, `golang-concurrency`, `golang-code-style`), React/UI composition & WCAG (`web-design-guidelines`, `composition-patterns`, `react-best-practices`, `accessibility-engineering`, `webapp-testing`), MCP building, CI/container patterns (`github-actions-hardening`, `docker-compose-patterns`), security/diff review (`differential-review`, `semgrep`, `codeql`, `sarif-parsing`, `supply-chain-risk-auditor`), and GitHub CLI PR checks (`gh-cli`).
- **Rule Precedence & Synapse Skill Overrides (Repository Rules Always Win):**
  - Rules in `.agents/rules/*.md` (and the generated `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md`) **unconditionally override** any conflicting instruction inside a local or third-party skill.
  - **Git Workflow Override:** Third-party workflow skills (for example `finishing-a-development-branch`) may suggest local branch merges or direct pushes; in this repository, agents must **never** merge locally into `main`, **never** push directly to `main`, and **never** bypass hooks (`--no-verify`). Always follow `.agents/rules/30-git-workflow.md` (branch + PR + green CI + merge commit).
  - **Zero Unapproved Tool/Package Installation Override:** Whenever any skill suggests running `go install ...@latest`, `go get ...`, `npx --yes ...`, or installing new CLI tools or dependencies (for example `gotests`, `govulncheck`, `gosec`, `goleak`, `golangci-lint`, `gofumpt`, `goimports`, `revive`, `benchstat`, `testify`, `clockwork`, `@axe-core/cli`, `pa11y`, or `lighthouse`), **do not install anything** — instead list suggested tools solely as recommendations in the final report.
  - **WCAG 2.1 AA Accessibility Baseline Override:** For Synapse, **WCAG 2.1 AA** (enforced via `@axe-core/playwright` in `apps/core-web/tests/e2e/axe-a11y.spec.ts`) is the mandatory accessibility standard, even where `accessibility-engineering` cites WCAG 2.2 (`WCAG 2.2` criteria serve as non-blocking guidance only).

---

## Final report (mandatory)

- Emit a complete German final report as the last chat output on every task — **always, even on STOP or failure** — following [`docs/REPORT_TEMPLATE.md`](./docs/REPORT_TEMPLATE.md) (zero placeholders or invented values; mark unknowns `"unbekannt"`).
- Save every report to `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` (gitignored, never committed; on Termux also copy to `~/reports/`) and print the saved path at the end.

---

## Mandatory Post-Change Protocol (Branch, PR, CI)

**Never commit or push directly to `main`. Never skip hooks (`--no-verify`).** For every change set:

- [ ] **1. Update Project State & Milestones (if applicable):** Update [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`](./memory/MILESTONES.md).
- [ ] **2. Prepend Blackbox Entry:** Prepend a dated `[BB-XXX]` entry at the top of the log in [`memory/BLACKBOX.md`](./memory/BLACKBOX.md) (keep file `<= 650` lines).
- [ ] **3. Run Automated Local Gates:** Run `python playbooks/scripts/verify-lexicon-completeness.py`, `python .agents/scripts/render-agent-files.py --check`, `python .agents/scripts/verify-skills-lock.py`, and the relevant Go/TypeScript tests (`EXIT 0`).
- [ ] **4. Ship via Branch, PR, Green CI & Merge Commit:** Commit in English with Conventional Commits on a `<type>/<slug>` branch, push the branch, open a PR against `main`, wait for all CI checks to turn green, merge with a merge commit, verify green CI on `main`, and delete the branch.
