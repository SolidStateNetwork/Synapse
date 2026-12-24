---
name: synapse-orchestrator
description: Coordinates multi-slice Synapse roadmap execution using a 3-tier Coordinator, Slice Manager, and Sub-Worker hierarchy with strict single-writer git discipline, quota-conscious context isolation, Goldfish audits, and hard owner STOP gates. Load on demand for multi-slice roadmap waves, /goal runs, or subagent delegation.
---

# Synapse Orchestrator — 3-Tier Multi-Slice Roadmap Execution

Coordinates multi-slice Synapse roadmap waves through strict role separation, single-writer git discipline, quota-conscious verification, zero-context Goldfish audits, and hard owner STOP gates.

## 1. Rule Precedence & Clean-Room Boundary

1. **Precedence:** `AGENTS.md` and `.agents/rules/*.md` always override this skill. Rules apply identically to every model; model choice never relaxes a rule.
2. **Language Split:**
   - Chat replies and mandatory final reports (`test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md`, per `docs/REPORT_TEMPLATE.md` and `AGENTS.md` "Final report (mandatory)"; also copy to `~/reports/` on Termux and print the saved path) are written in **German**.
   - All repository files, code, comments, docs, commits, PR bodies, and scratch audit files (`test-results/goldfish/`) are written in **100% clean-room English** (except i18n dictionaries / end-user UI copy per `synapse-text`; use `"the project owner"`, repo-relative paths only, UTF-8, LF `\n`).
3. **Zero Leaks & Isolation:**
   - Never include `/home/<user>/` paths, real IPs, internal domains, tokens, sibling-repo names, or personal names.
   - Never touch `../` sibling directories. Prefer the harness `Cwd` parameter when available; keep all commands strictly inside the repo root (never `cd ../` or outside `CWD`).

## 2. 3-Tier Role Hierarchy (`Workspace: "inherit"`)

- **Preflight Gate (Subagent Support):** If a fresh read-only subagent tool is unavailable, halt `spec-audit` / `goldfish-auditor` immediately (never simulate in parent context per `synapse-goldfish`). If nested Tier-2→Tier-3 spawning is unsupported, the Coordinator dispatches Tier-3 sub-workers sequentially.
- **Tier 1 — Executive Roadmap Coordinator (Root Session / Elephant):**
  - Owns the ordered roadmap queue (`docs/ROADMAP.md`) and enforces all hard owner STOP gates.
  - Dispatches **one** `slice-manager` wave at a time after confirming `0` open PRs and clean `main`.
  - Inspects UI screenshots directly when applicable and maintains saved German reports while keeping root context lean (`<= 2 KB` handoff packet per slice).
- **Tier 2 — `slice-manager` (`enable_write_tools: true`, `enable_subagent_tools: true`):**
  - Pre-branch STOP checklist: verify empty `git status --short`, `0` open PRs (`gh pr list`), `.git/info/exclude` scratch entries, `core.hooksPath .githooks`, and `gh auth status` scope `workflow` before editing `.github/workflows/*`. Skip unprompted remote `main` rebases outside `workstation`.
  - Owns **one** roadmap slice, **one** `<type>/<slug>` branch from up-to-date `main`, and **one** PR through green post-merge `main` CI. Stop on hook failure or red/conflicted PR CI; never merge directly to `main`, never pass `--no-verify`, never force-push, and stop immediately if post-merge `main` CI turns red.
  - Triggers `blackbox-entry` (`memory/PROJECT_STATE.md`, `memory/MILESTONES.md` when applicable, `memory/BLACKBOX.md`), updates `CHANGELOG.md` (`[Unreleased]`), `docs/DECISIONS.md` (new ADRs), and `playbooks/scripts/verify-lexicon-completeness.py` (when adding/removing required artifacts), evaluates `synapse-readme`, triggers `systematic-debugging` on failures and `verification-before-completion` before shipping, runs gates sequentially, and returns the compact handoff packet (`<= 2 KB`).
- **Tier 3 — Specialized Sub-Workers (`enable_subagent_tools: false`):**
  - `read-only-scout` (`enable_write_tools: false`): Parallelizable read-only contract, schema-version, and line-budget scout (`Model: "inherit"` by default; harness-dependent lighter tiers such as `"flash"` allowed **only** when explicitly authorized by the user in the active session, still bound identically by `AGENTS.md`).
  - `goldfish-auditor` (`research` or `enable_write_tools: false`, `Model: "inherit"`): Runs zero-context `synapse-goldfish` (`spec-audit` for new ADRs, `TASK.md`, or cutover plans; read-only `drift-report` after coding — requires explicit user approval before modifying files) and `differential-review` near security/taboo boundaries. The parent saves returned English findings under gitignored `test-results/goldfish/`.
  - `tdd-slice-worker` (`enable_write_tools: true`, `Model: "inherit"`): Executes scoped TDD (`RED -> GREEN -> REFACTOR`) implementation and targeted local tests inside the repo root without mutating git history.

## 3. Concurrency, Quota & Budget Discipline ("Parallel Read, Sequential Write")

1. **Single Writer:** Multiple `read-only-scout` or `goldfish-auditor` subagents may run in parallel. Never run two write-enabled subagents concurrently; `slice-manager` must not edit files or run mutating `git` commands while `tdd-slice-worker` is in flight.
2. **Targeted Local Go Verification + CI Full Sweep:**
   - Run `go test -race -cover` (`>= 90.0%`) locally on modified and directly dependent Go packages (typically `< 2 min` per targeted slice). On Termux (`android/arm64`), run `go test -cover` without `-race` and report `"übersprungen (Termux: -race auf android/arm64 nicht unterstützt)"` (`docs/ENVIRONMENTS.md`).
   - Run `gofmt -l` on touched Go files (`<= 485` lines target, `< 500` cap), `go vet ./...` across the 4 Go modules (`.`, `proto`, `apps/core-gateway`, `agents/axon`), and 4-platform `CGO_ENABLED=0 go build ./cmd/synapse`.
   - Remove any stray untracked `go.work.sum` and avoid root `go list ./...` while `apps/core-web/node_modules` contains third-party Go test fixtures (e.g., `flatted/golang/pkg/flatted/flatted.go`). Verify the full `playbooks/scripts/verify-go-coverage.sh` `-race` sweep in PR and `main` GitHub Actions CI.
3. **Applicable Repository Gates (Sequential):**
   - Run `verify-lexicon-completeness.py` (`< 300` lines; pack new `REQUIRED_FILES` entries horizontally onto existing category lines), `governance-inventory.py --check`, `render-agent-files.py --check`, `verify-skills-lock.py`, `python3 -m unittest discover -s .agents/scripts -p 'test_*.py' -v`, and CI Zero-Secret grep.
   - When touching respective paths, also run `apps/core-web` gates (`npx tsc --noEmit`, `npm test`, `npm run lint`, `npm run format:check`, `npm audit --audit-level=high`, `npm run build`), `shellcheck -S warning` + `bash -n`/`sh -n`, and `synapse-readme` evaluation (`npm run repo:check` only on metadata changes or explicit request).
4. **Blackbox Cap & Archive Rotation (`blackbox-entry`):**
   - Check `wc -l memory/BLACKBOX.md` before prepending `[BB-XXX]` (`<= 650` lines). When exceeded, rotate the oldest entry or contiguous block verbatim to `memory/archive/BLACKBOX-BB-0NN.md` or `BLACKBOX-BB-<oldest>-to-BB-<newest>.md`, append to `memory/archive/README.md`, and update the archive notice at the top of `memory/BLACKBOX.md`.
5. **Embedded UI Slices (`ui/`):**
   - Rebuild with `cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static` (co-commit `internal/ui/static/`; post-build drift check must show `0` diff).
   - Register changed views in `scripts/ui-check/views.mjs`, run `node scripts/ui-check/run.mjs` sequentially (`--warn-only` is not a passing gate), and include `summary.md`. Never install Playwright in Termux (use `~/bin/synapse-browser`); use `SYNAPSE_CHROMIUM_NO_SANDBOX=1` on Cloud VM/containers when required (`docs/ENVIRONMENTS.md`).
   - Record screenshot capture, WCAG 2.1 AA `axe` checks, and visual PNG inspection (`1440` px and `390` px) as three separate results; if image capability or environment is unavailable, mark that step `übersprungen (<Umgebung>: <Grund>)`.
6. **Interim Reports:** Save an interim German report (`test-results/reports/`, marked `unvollständig`) after each merged slice in a multi-slice wave or when approaching a quota/time ceiling (`AGENTS.md` "Final report (mandatory)").

## 4. Hard Owner STOP Gates (Never Cross Autonomously)

Halt immediately, save an interim German report, and wait for explicit approval from the project owner before crossing any boundary below:

1. **Unresolved `[OPEN]` Design Choices (`docs/OPEN-QUESTIONS.md`):** New ADRs or slices depending on `E4`, `E7`, `E9`, `E12`, `E16`, or the remaining `[OPEN]` `P3`–`P7` scope of `E19` (Stage 1 resolved via `ADR-022`–`ADR-024`).
2. **Protected Taboo Paths (`.agents/rules/reference/governance-details.md` §3):**
   - Source paths (require explicit owner task order **and** `differential-review`): exact §3 globs covering Vault, Auth/Middleware (incl. `internalToken.ts`, `instrumentation.ts`), PKI/Hub/Enrollment/Installer (incl. `internal_auth*.go`, `agents/axon/{cmd/axon,internal/tunnel}/**`), Audit, `.github/workflows/release.yml`, `playbooks/scripts/verify-oci-attestations.py`, `LICENSE` copies, and `docs/adr/ADR-020`–`ADR-023`.
   - Unconditional prohibitions: never edit third-party skills in place; never load/install `antislop-ui`, `polish`, `oil-ui`, or `anti-ui-slop`; never modify GitHub repository settings taboos (Branch Protection, Rulesets, visibility, Actions secrets/variables/workflow permissions, collaborators/teams, webhooks, deploy keys, GitHub Pages); run `npm run repo:apply` only on `main`.
3. **Operational Cutover & Release Keys:** `14`-day / `30`-day `Replacement Gates` (`docs/ROADMAP.md` §4), `P3b` live fleet `axon` v3 canary rollout, `P3b Slice 4b` offline `minisign` release-key activation (also triggers §4.2 taboo review), `Stage 6` retirement of `apps/core-web` and `.mjs` MCP shims, and `P9` primary cockpit decommissioning after 30-day standby.
4. **Red Post-Merge `main` CI:** Run `gh run view <id> --log-failed` immediately and report the exact failure; zero blind reruns.

## 5. Compact Slice Handoff Packet (`<= 2 KB`)

Upon completing a slice, `slice-manager` returns **only** this bounded summary (keep raw logs in `test-results/` or PR URLs):

```markdown
- **Slice & Branch:** `<slice-id>` on `<type>/<slug>` (from `main` `<base-sha>`)
- **PR & Merge SHA:** `PR #<num>` -> `<merge-sha>` (branch deleted)
- **PR & main CI Runs:** PR run `<id>` (`pass`); `main` run `<id>` (`pass` | `FAIL -> stopped`)
- **Blackbox & Archive Rotation:** `[BB-XXX]` (`memory/BLACKBOX.md` `<N>/650`; rotated: `<none | BB-0NN | BB-0XX-to-BB-0YY>`)
- **Gates & Coverage:** `<targeted -race % or übersprungen, vet/build, lexicon/lock/render/unit/zero-secret/TS/shellcheck>`
- **UI Verification:** screenshots: `<path | n/a | übersprungen>`; axe/ui-check: `<summary.md | n/a | übersprungen>`; visual inspection: `<1440/390 result | n/a | übersprungen>`
- **Goldfish/Security Outcome:** `<spec-audit / drift-report / differential-review findings + artifact paths or n/a>`
- **Clean Tree Check:** `git status --short` (`clean`), untracked `go.work.sum` (`absent`)
```

## Status

Active repository-local skill (`ARCH-LEXICON`).
