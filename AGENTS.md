<!-- GENERATED FILE, do not edit. Source: .agents/rules/*.md. Regenerate: python .agents/scripts/render-agent-files.py -->

# AGENTS.md — AI Engineering Manual & Governance for Synapse

> **MANDATORY DIRECTIVE FOR ALL AI AGENTS:** Read and obey every rule below before any action (`0` exceptions; `.agents/rules/*.md` overrides all skills; never commit/push directly to `main`; full details: [`.agents/rules/reference/governance-details.md`](./.agents/rules/reference/governance-details.md)).

## 1. Strict Single-Repository Isolation, Language & Read-First
- **Strict Single-Repository Isolation:** Operate 100% inside `CWD` (`SolidStateNetwork/Synapse`); never read, modify, or run commands in `../` sibling directories or external hosts unless explicitly instructed.
- **Language Standard:** Chat and final reports to the user in **German**; write 100% of repo files, code, comments, docs, commits, and PR bodies in **English** (except i18n dictionaries / end-user UI copy per `synapse-text`).
- **Read First:** [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md), [`memory/BLACKBOX.md`](./memory/BLACKBOX.md), [`memory/MILESTONES.md`](./memory/MILESTONES.md), [`docs/README.md`](./docs/README.md), [`architecture/`](./architecture/), and [`.agents/rules/reference/governance-details.md`](./.agents/rules/reference/governance-details.md).

## 2. Quality, UI, Environment & Coverage Gates
- **Limits & Typing:** Go `< 500` lines (`>= 90%` coverage/pkg, `-race` in CI via `verify-go-coverage.sh`); TS/TSX `< 600` lines (`0` `any`, `npx tsc --noEmit`, `>= 90%` line coverage, `npm run lint`, `npm audit --audit-level=high`); Python `< 300` lines; docs `< 400` lines; `AGENTS.md` `<= 70` lines; `scripts/{,dev/}*.sh` pass `shellcheck -S warning` + `bash -n`/`sh -n`.
- **UI & Drift (`synapse-ui`):** Only `--syn-*` tokens in `apps/core-web/src/ui/theme.css` (ratchets in `tests/architecture.test.ts`, `ConfirmDialog` over `window.confirm`). After every `ui/` edit, run `cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static` and co-commit `internal/ui/static/`.
- **Environments ([`docs/ENVIRONMENTS.md`](./docs/ENVIRONMENTS.md)):** Never install Playwright in Termux; run E2E/WCAG 2.1 AA `axe` via `~/bin/synapse-browser` (`proot-distro` Ubuntu) on Termux or directly on PC/CI, sequentially (never parallel). `cartridges/*.md` is runtime product data, not governance.

## 3. Public Clean-Room & Protected Taboo Boundaries
- **Clean-Room:** Never commit secrets, `*.key`, `Secrets.enc`, `.env`, real IPs/subnets, internal domains/hostnames, `/home/<user>/` paths, sibling-repo names, or personal names (write `"the project owner"`). Enforced by `verify-lexicon-completeness.py`, `.githooks/pre-commit` (`core.hooksPath .githooks`), `synapse.test.ts`, and `ci.yml`.
- **Taboo Paths:** Never touch Vault, Auth/Middleware, PKI/Hub/Enrollment/Installer, Audit, `release.yml`, `verify-oci-attestations.py`, `LICENSE` copies, Branch Protection, `ADR-020`–`ADR-023`, or third-party skill files without explicit order (see [`governance-details.md`](./.agents/rules/reference/governance-details.md)).

## 4. Git, Single-PR & CI Discipline
Never commit, push, or merge locally to `main`, and never pass `--no-verify` or force-push. Work **one `<type>/<slug>` branch and one PR at a time** from up-to-date `main`; list `TASK.md`, `task.md`, `pr-body*.md`, `commit-msg*.txt`, `release-notes*.md`, and `*.local.sh` in `.git/info/exclude` (never commit them); verify `gh auth status` has scope `workflow` before editing `.github/workflows/*`; run local gates sequentially; open PR, wait for green required checks, merge via `gh pr merge --merge --delete-branch`, and verify the `main` CI run turns green (if `main` fails, report `gh run view <id> --log-failed` immediately without blind reruns).

## 5. Project Memory & Blackbox Convention (`blackbox-entry`)
- Update [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md), [`memory/MILESTONES.md`](./memory/MILESTONES.md) (when applicable), and `CHANGELOG.md` (`[Unreleased]`) in the same PR, and prepend the next sequential `[BB-XXX]` (`highest + 1`, newest first, append-only) at the top of [`memory/BLACKBOX.md`](./memory/BLACKBOX.md) (`<= 650` lines; rotate oldest entries to `memory/archive/` when exceeded).

## 6. Architecture Compliance (`v2.5.1` & Rebuild)
- **Active `v2.5.1` (`architecture/00`–`04`):** Core/Muscle separation over outbound ECDSA P-256 mTLS 1.3 + Yamux, `TIER_1`–`TIER_3` + Self-Lockout Guard, 42-tool WebUI/Orchestrator/`/api/mcp` parity, `AES-256-GCM` Vault, `SHA-256` `Audit.jsonl`, and Pre-Flight Checkpoints (`chk-...`).
- **Rebuild (`docs/` & `modules/`):** Align with `docs/{VISION,ARCHITECTURE,ROADMAP,DECISIONS}.md` (`ADR-007`–`ADR-023`) and [`docs/contracts/module.v1.md`](./docs/contracts/module.v1.md) (isolated processes, `/manifest`, `/healthz`, `N`/`N-1`, timeouts/circuit breaker, zero cross-module Go imports; ADR required before built-in tool replacement).

## 7. Agent Skills, Overrides & Load Policy
- **Lock & Precedence:** Skills in [`.agents/skills/`](./.agents/skills/) are pinned in [`skills-lock.json`](./skills-lock.json) (`verify-skills-lock.py`). Precedence: `AGENTS.md` / `.agents/rules/` > `synapse-readme` > `copywriting`, `humanizer`, `pretty-mermaid` (and any prose/diagram helpers such as `doc-coauthoring`, `hand-drawn-diagrams`); never edit third-party skills in place. Never run skill-suggested `go install ...@latest` / `npm install` / unapproved tool installs (for `pretty-mermaid`, never run its `scripts/*.mjs` or `npm install`; the only allowed use is `npm run readme:diagrams` (`npm ci --ignore-scripts` from the pinned skill lockfile into an OS temp dir outside the repo)); prose skills (`copywriting`, `humanizer`) apply only to `README.md` and `docs/` prose (never `AGENTS.md`, rules, ADRs, `BLACKBOX`, `CHANGELOG`, code, comments, commits, or reports, and never alter facts, numbers, versions, commands, identifiers, paths, or warnings). WCAG 2.1 AA is mandatory (`2.2` advisory); `webapp-testing` uses `~/bin/synapse-browser` on Termux and direct Playwright on PC.
- **Load by Default:** `synapse-ui`, `synapse-text`, `web-design-guidelines`, `composition-patterns`, `react-best-practices`, `webapp-testing`, `blackbox-entry`, `systematic-debugging`, `verification-before-completion`.
- **Load on Demand:** `golang-{testing,concurrency,code-style}` (Go), `differential-review` (Auth/Vault/PKI/Audit/taboo proximity), `github-actions-hardening` (workflows), `docker-compose-patterns` (containers/Compose), `accessibility-engineering` (`axe` findings), `copywriting`, `humanizer` & `pretty-mermaid` (`README.md` & `docs/` product prose/Mermaid only), plus `synapse-{module-contract,readme,release}` (note `.github/release.yml` label categories for release notes vs. taboo `.github/workflows/release.yml`), `axon-safe-update`, `panic-runbook`, `gh-cli`, `semgrep`, `codeql`, `sarif-parsing`, `supply-chain-risk-auditor`, `property-based-testing`, `mcp-builder`, `writing-plans`, `test-driven-development`, `requesting-code-review`, `finishing-a-development-branch`, `skill-creator`.
- **Never Load or Install:** `antislop-ui`, `polish`, `oil-ui`, `anti-ui-slop`.

## Final report (mandatory)

- On every run, check `README.md` against the `synapse-readme` skill — covering prose, Light/Dark diagram SVGs (`npm run readme:diagrams`), hero-banner and social-preview SVGs (`npm run readme:svgs`), and docs product screenshots (`npm run readme:shots`) — and run `cd apps/core-web && npm run repo:check` locally, recording both results in the final report.
- Emit a complete German final report as the last chat output on every task — **always, even on STOP or failure** — following [`docs/REPORT_TEMPLATE.md`](./docs/REPORT_TEMPLATE.md) (zero placeholders or invented values; mark unknowns `"unbekannt"`).
- Save every report to `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` (gitignored, never committed; on Termux also copy to `~/reports/`) and print the saved path at the end.
