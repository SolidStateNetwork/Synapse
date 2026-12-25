# Synapse Detailed Agent Governance Reference

> Companion reference to [`AGENTS.md`](../../../AGENTS.md) and `.agents/rules/*.md`. Repository rules unconditionally override conflicting instructions in any local or third-party skill.

## 1. Mandatory Pre-Change Reading List

Follow the scoped [canonical read-first inventory](./inventory.md), maintained in `.agents/governance.json`. Read recent log entries and task-relevant sections rather than preloading history. Running-runtime architecture and Go Core/rebuild sources are separate scopes.

## 2. Quality, Modularization, Browser & Drift Gates (Sequential Execution)

Never run heavy test or build suites in parallel. Execute gates sequentially:

1. **File & Type Ceilings:** Go `*.go` `< 500` lines; TypeScript/React `*.ts`/`*.tsx` `< 600` lines (`internal/ui/static/` excluded); Python helper scripts `*.py` `< 300` lines; documentation `< 400` lines; `AGENTS.md` `<= 70` lines; `0` `any` types (`npx tsc --noEmit`).
2. **Format & Linter:** `gofmt -l` empty on touched/allowed Go files, `cd apps/core-web && npm run format:check` on touched/formatted files, `go vet ./...` across all 4 Go workspace modules, `cd apps/core-web && npm run lint` (`next/core-web-vitals`, `--max-warnings 7` ratcheted in `eslint-baseline.json`), and `shellcheck -S warning .agents/scripts/run-lexicon-hook.sh .githooks/pre-commit scripts/*.sh scripts/dev/*.sh scripts/packaging/*.sh packaging/scripts/*.sh` + `bash -n` / `sh -n`.
3. **Lexicon, Clean-Room & Locks:**
   - `python3 playbooks/scripts/verify-lexicon-completeness.py` (use `python` on Windows when `python3` is unavailable)
   - CI Zero-Secret grep (no PEM private keys, API tokens, real IPs/subnets, internal domains/hostnames, `/home/<user>/` paths, sibling repo names, personal email addresses, cloud-drive sync paths, private vault paths, or personal names — refer only to `"the project owner"`)
   - `python3 .agents/scripts/render-agent-files.py --check`
   - `python3 .agents/scripts/verify-skills-lock.py`
   - `python3 -m unittest discover -s .agents/scripts -p 'test_*.py' -v`
4. **Unit, Architecture Ratchet & Go Coverage:**
   - `cd apps/core-web && npm test` (`>= 90%` line coverage; includes `tests/architecture.test.ts` + `tests/confirm-dialog.test.ts`; run inside `proot-distro` Ubuntu on Termux when Bionic `regcomp()` rejects `\b` in `git grep -iE`) and `npm audit --audit-level=high` (`EXIT 0`).
   - `bash playbooks/scripts/verify-go-coverage.sh` (`>= 90.0%` statement coverage per Go package with `-race` in CI; on Termux `android/arm64` run `go test -cover` without `-race` and mark `-race` `"übersprungen (Termux: -race auf android/arm64 nicht unterstützt)"` in the report).
5. **Builds & `UI-Drift-Check`:**
   - `cd apps/core-web && npm run build` and `CGO_ENABLED=0 go build ./cmd/synapse` for `linux/{amd64,arm64}` and `darwin/{amd64,arm64}`.
   - `cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static` (rebuild `ui/` and co-commit `internal/ui/static/` after every `ui/` edit).
6. **Playwright E2E, WCAG 2.1 AA `axe` & Dual-Environment Rule ([`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md)):**
   - **Termux / Android (`arm64`):** Never install Playwright browsers in Termux (`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1`). Run `cd apps/core-web && npm run e2e:smoke` and `npm run e2e`, which delegate via `~/bin/synapse-browser` (`scripts/dev/synapse-browser.sh`) to `proot-distro` Ubuntu (`/root/synapse-browser`, syncing exact `HEAD` commit SHA and `.git/synapse-core-web-lock.sha256`). Never touch sibling browser sandboxes in Ubuntu.
   - **Desktop (Windows / Linux / macOS), Cloud VM & CI:** Run `npm run e2e:smoke`, `npm run e2e`, and `node scripts/ui-check/run.mjs` directly via Playwright/Chromium (`SYNAPSE_CHROMIUM_NO_SANDBOX=1` when required by unprivileged Cloud VM/container sandboxes).
7. **Product Data vs. Developer Governance:** `cartridges/*.md` are runtime product data loaded by the Synapse AI Orchestrator (`SYNAPSE_CARTRIDGES_DIR`), **not** developer rules. Developer governance lives exclusively in `.agents/rules/`.

## 3. Protected Security, Crypto & Release Taboo Boundaries

Do **not** modify, refactor, or reformat without an explicit task order and `differential-review` audit:

- Vault & secret encryption: `internal/vault/**`, `apps/core-web/src/lib/vault.ts`, `apps/core-web/src/lib/vault/**`
- Auth, sessions, CSRF, TOTP & middleware: `internal/auth/**`, `apps/core-web/src/lib/{auth,internalToken}.ts`, `apps/core-web/src/{middleware,instrumentation}.ts`, `apps/core-web/src/app/api/auth/**`
- mTLS 1.3 PKI, CRL, Yamux tunnel & node enrollment: `internal/gateway/{pki,hub}/**`, `apps/core-web/src/lib/enrollmentCommands.ts`, `apps/core-web/src/app/api/tokens/**`, `apps/core-gateway/{enrollment_mux,install_script*,installer_and_tunnel,internal_auth*}.go`, `agents/axon/{cmd/axon,internal/tunnel}/**`, `scripts/install-axon.sh`
- Hash-chained audit log: `internal/audit/**`
- Release pipeline, attestations, licenses & ADRs: `.github/workflows/release.yml` (distinct from `.github/release.yml` release-notes label categories), `playbooks/scripts/verify-oci-attestations.py`, all `LICENSE` copies, GitHub Branch Protection on `main`, and `docs/adr/ADR-020`–`ADR-023`.
- GitHub repository settings taboos (never modify via `gh`, API, or UI): Branch Protection & Rulesets, repository visibility (`public`/`private`), Actions secrets & variables, Actions workflow permissions, collaborators/teams, webhooks, deploy keys, and GitHub Pages. Managed metadata in `.github/repo-settings.json` is checked locally via `cd apps/core-web && npm run repo:check` and applied only on `main` via `npm run repo:apply`.

## 4. Git, Single-PR & CI Workflow Discipline

- **One Branch, One PR at a Time:** Check `gh pr list` (`0` open PRs before starting). Branch `<type>/<slug>` from up-to-date `main`. Never commit, push, or merge locally into `main`; never use `--no-verify` or force-push `main`.
- **Local Scratch Exclusion:** Add `TASK.md`, `task.md`, `pr-body*.md`, `commit-msg*.txt`, `release-notes*.md`, and `*.local.sh` to `.git/info/exclude`; never commit them or `test-results/`.
- **Workflow Token Scope Check:** Before editing `.github/workflows/*.yml`, verify `gh auth status` includes scope `workflow`; otherwise stop and instruct the user to run `gh auth refresh -h github.com -s workflow`.
- **Merge & `main` Verification:** Merge via `gh pr merge <num> --merge --delete-branch` **only** after all required CI checks pass. Immediately watch the triggered `main` CI run to completion; if `main` turns red, report `gh run view <id> --log-failed` without blind reruns.

## 5. Architecture Compliance (`v2.5.1` & Single-Binary Rebuild)

- **Active `v2.5.1` Runtime (`architecture/00`–`04`):** Core ("The Brain") & Muscle ("The Hands") separation over outbound ECDSA P-256 mTLS 1.3 + Yamux, 3 Autonomy Tiers (`TIER_1`–`TIER_3`) + Self-Lockout Guard, 42-tool parity across WebUI/Orchestrator/`/api/mcp`, `AES-256-GCM` `Secrets.enc`, `SHA-256` `Audit.jsonl`, and Pre-Flight Checkpoints (`chk-...`).
- **Rebuild Track (`docs/` & `modules/`):** Conform to [`docs/VISION.md`](../../../docs/VISION.md), [`docs/ARCHITECTURE.md`](../../../docs/ARCHITECTURE.md), [`docs/ROADMAP.md`](../../../docs/ROADMAP.md), [`docs/DECISIONS.md`](../../../docs/DECISIONS.md) (canonical ADR inventory), and [`docs/contracts/module.v1.md`](../../../docs/contracts/module.v1.md) (process isolation, `/manifest`, `/healthz`, `N`/`N-1`, timeouts + circuit breaker, zero cross-module Go imports; ADR required in `docs/adr/` before replacing any built-in tool per `ADR-013`).

## 6. Agent Skills Policy, Overrides & Load Matrix

- **Immutable Pinning & Precedence:** All `.agents/skills/*` directories are SHA-256-pinned in [`skills-lock.json`](../../../skills-lock.json) (`verify-skills-lock.py`, [`THIRD_PARTY_NOTICES.md`](../../skills/THIRD_PARTY_NOTICES.md)). Precedence order: `AGENTS.md` / `.agents/rules/` > `synapse-readme` > `copywriting`, `humanizer`, `pretty-mermaid` (and any prose/diagram helpers such as `doc-coauthoring`, `hand-drawn-diagrams`). Never edit third-party skills in place (`golang-security` and `docker-build-strategies` remain intentionally excluded because unmodified upstream examples trip secret/clean-room scanners; `doc-coauthoring` is excluded for lacking an explicit upstream per-skill or root license; `hand-drawn-diagrams` is excluded as a catalogue stub requiring unpinned external bundle installation).
- **Mandatory Skill Overrides:**
  1. _Git workflow:_ Ignore any skill suggestion (e.g., `finishing-a-development-branch`) to merge locally or push to `main`.
  2. _Zero unapproved tool/package installs:_ Never execute skill-suggested `go install ...@latest`, `go get ...`, `npx --yes ...`, `npm install`, or package installs (`gotests`, `govulncheck`, `gosec`, `goleak`, `golangci-lint`, `gofumpt`, `goimports`, `revive`, `benchstat`, `testify`, `clockwork`, `@axe-core/cli`, `pa11y`, `lighthouse`, `@resvg/resvg-js`, `mermaid-cli`, `puppeteer`, or in-repo `beautiful-mermaid`); for `pretty-mermaid`, never run its `scripts/*.mjs` or `npm install` — its sole approved owner exception is `cd apps/core-web && npm run readme:diagrams` (`scripts/readme/render-diagrams.mjs`, copying the pinned skill lockfile to an OS scratch directory outside the repo, running `npm ci --ignore-scripts --omit=optional`, importing `beautiful-mermaid@1.1.3` only, using zero `npx` or `@latest` and zero network access beyond the npm registry during that local render run, and never running in CI).
  3. _Prose & diagram skill boundary:_ Load `copywriting`, `humanizer`, and `pretty-mermaid` on demand exclusively for `README.md` and prose/Mermaid diagrams in `docs/`; never apply them to `AGENTS.md`, `.agents/rules/`, ADRs, `BLACKBOX.md`, `CHANGELOG.md`, code, comments, commit messages, or reports, and never alter facts, numbers, versions, commands, identifiers, paths, forbidden-phrase lists, or warnings.
  4. _WCAG 2.1 AA baseline:_ Synapse enforces **WCAG 2.1 AA** (`axe-a11y.spec.ts`); WCAG 2.2 items in `accessibility-engineering` are non-blocking guidance only.
  5. _`webapp-testing` environment:_ Never run local Playwright directly in Termux; route through `~/bin/synapse-browser` on Termux and direct Playwright on Desktop, Cloud VM, and CI ([`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md)).
- **Scoped Workflow & Verification Skills (On Trigger Only):** Load `blackbox-entry` when writing back `memory/` and `[BB-XXX]` entries, `systematic-debugging` when diagnosing bugs, test failures, or unexpected behavior, and `verification-before-completion` before claiming completion, committing, or opening/merging a PR.
- **On-Demand UI, Frontend & Browser Routing (UI Tasks Only):** Load `synapse-ui`, `synapse-text`, `web-design-guidelines`, `composition-patterns`, `react-best-practices`, `webapp-testing`, and `accessibility-engineering` (`axe` findings) **exclusively** when touching UI, frontend, copy, or browser verification (`apps/core-web`, `ui/`, `scripts/ui-check/`). Never preload UI/browser skills on pure Go, CLI, CI, or documentation tasks.
- **On-Demand Backend, Security, Docs & Release Routing:** `golang-testing`, `golang-concurrency`, `golang-code-style` (Go changes); `differential-review` (PRs near Auth/Vault/PKI/Audit or taboo boundaries); `github-actions-hardening` (`.github/workflows/*`); `docker-compose-patterns` (containers/Compose); `copywriting`, `humanizer`, and `pretty-mermaid` (`README.md` & `docs/` product prose/Mermaid only); plus `synapse-goldfish` (zero-context fresh-subagent spec/ADR/`TASK.md` audits and CLI-free `docs/`/`ADR-*` drift reports under gitignored `test-results/goldfish/`, German chat summaries, zero external format CLIs), `synapse-module-contract`, `synapse-orchestrator` (3-tier Coordinator/Slice-Manager/Sub-Worker roadmap execution, single-writer discipline, quota-conscious targeted local `-race` + CI full `-race`, hard owner STOP gates), `synapse-readme` (README, docs, releases, `.github/repo-settings.json`), `synapse-release` (note `.github/release.yml` release-notes label categories), `axon-safe-update`, `panic-runbook`, `gh-cli`, `semgrep`, `codeql`, `sarif-parsing`, `supply-chain-risk-auditor`, `property-based-testing`, `mcp-builder`, `writing-plans`, `test-driven-development`, `requesting-code-review`, `finishing-a-development-branch`, `skill-creator`.
- **Never Load or Install:** `antislop-ui`, `polish`, `oil-ui`, `anti-ui-slop`.
