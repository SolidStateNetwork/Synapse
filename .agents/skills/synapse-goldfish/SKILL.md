---
name: synapse-goldfish
description: Runs zero-context Goldfish pre-flight audits on new ADRs, cross-cutting TASK.md specifications, and cutover plans, plus CLI-free spec-to-code drift reports across docs/, docs/adr/, and modules/*/README.md using a fresh read-only subagent. Load on demand for architecture reviews, new ADRs, P7c/P8-P11 cutover planning, or drift audits.
---

# Synapse Goldfish — Zero-Context Specification Audit & Drift Detection

Self-contained repository-local skill adapting the Elephant/Goldfish separation model from `google/elephant-goldfish-model` (`Apache-2.0`) to Synapse governance. It requires zero external plugin-root `../../resources/` directories and zero third-party format CLIs (`@fission-ai/openspec` is prohibited under `AGENTS.md` §7).

- **Elephant (parent session):** Holds conversation context, drafts ADRs, `TASK.md` specifications, and cutover plans.
- **Goldfish (fresh read-only subagent):** Reads only the target specification and referenced source files with zero prior chat history, exposing unstated assumptions, missing guardrails, and spec-to-code drift.

## Rule Precedence & Hard Isolation Preflight

1. **Precedence:** `AGENTS.md` and `.agents/rules/*.md` always override this skill.
2. **Language & Clean-Room Boundary:** Deliver chat replies and mandatory final reports (`test-results/reports/*.md`) to the user in **German**. Write all scratch audit artifacts under gitignored `test-results/goldfish/` in **100% clean-room English** (`"the project owner"`, zero personal names, zero real server IPs, internal domains, tokens, or local user paths). Never write scratch files into the repository root (`CWD`) or `docs/`.
3. **Mandatory Fresh-Context Gate (`spec-audit`):** Before starting `spec-audit`, verify that the active harness exposes a fresh-context read-only subagent tool (`invoke_subagent` with `TypeName: "research"` and `Workspace: "inherit"` in Antigravity, `Agent` in Claude Code, or native subagent spawn in Codex).
   - If unavailable (for example, standalone IDE mode without subagent delegation), **halt `spec-audit` immediately** and report that an isolated Goldfish review cannot run in the parent conversation context.
   - Never simulate an independent review in the Elephant's own context or label same-context critique as a Goldfish audit.

## Mode 1: Zero-Context Specification Audit (`spec-audit`)

Use on demand for new ADRs (`docs/adr/ADR-0NN-*.md`), cross-cutting `TASK.md` specifications, and cutover plans (`P7c`, `P8`–`P11`).

1. **Input Preflight:** Confirm every target specification file and referenced repository source file exists and is readable. Halt immediately if any declared input is missing or unreadable.
2. **Zero-Context Subagent Dispatch:** Spawn one fresh read-only subagent passing **only**:
   - The target specification path(s)
   - The referenced source file path(s)
   - The adversarial checklist below
   Omit prior conversation rationalizations, design debates, and preferred conclusions.
3. **Adversarial Synapse Checklist (No Sycophancy):**
   Instruct the subagent to lead with flaws, gaps, and risks before any merits, avoid flattering adjectives, and back every finding with exact `path:line` evidence:
   - **Ambiguity & Edge Cases:** Unstated assumptions, ambiguous HTTP status/DTO/flag contracts, missing failure paths, or missing rollback/recovery semantics.
   - **`module.v1` & Strangler Invariants (`ADR-002`, `ADR-004`, `ADR-013`, `N4`):** Cross-module Go imports (`internal/*svc` must never import `modules/*`), unnecessary `os/exec` calls where declarative Go stdlib applies, runtime adapters not closed by default, missing `TIER_3_SUPERVISED` approval gates, or missing Pre-Flight Checkpoints.
   - **Taboo-Path & Clean-Room Safety:** Unintended modifications touching Vault, Auth/Middleware, PKI/Hub/Enrollment/Installer, Audit, `.github/workflows/release.yml`, `playbooks/scripts/verify-oci-attestations.py`, `LICENSE`, `docs/adr/ADR-020`–`ADR-023`, or third-party skill directories; synthetic test literals that could trigger `.githooks/pre-commit` or the CI Zero-Secret grep.
   - **File, Schema & UI Budgets:** Go `<= 485` lines (`wc -l`, `< 500` `.split('\n').length`, `>= 90.0%` `-race` coverage per package), TS/TSX `< 600` lines (`0` `any`, `0` `window.confirm`, `0` raw hex colors, `ui/src/App.tsx` retaining literal `type TabID` for `scripts/ui-check/views.test.mjs`), Python `< 300` lines (`playbooks/scripts/verify-lexicon-completeness.py`), `docs/*.md` `< 400` lines, `README.md` `<= 220` lines, `AGENTS.md` `<= 70` lines, `memory/BLACKBOX.md` `<= 650` lines, and `LatestSchemaVersion` assertions across `internal/store/*_test.go`.
   - **Verification Completeness:** Confirm every claimed behavior maps to an executable local test, build, or CI gate command (no unverified claims).
4. **Artifact & User Delivery:**
   - Write the raw English findings to gitignored `test-results/goldfish/YYYY-MM-DD-spec-audit-<slug>.md` using:
     ```markdown
     - **[High|Medium|Low] <Category>:** <concise flaw description>
       - Spec: `<path:line>` — <requirement or gap>
       - Code: `<path:line or search>` — <live evidence>
       - Recommendation: <concrete edit before execution>
     ```
   - Summarize actionable decisions for the user in **German** without copying the raw report blindly.

## Mode 2: CLI-Free Spec-to-Code Drift Report (`drift-report`)

Use on demand to compare checked-in documentation (`docs/{ARCHITECTURE,CAPABILITIES,DECISIONS,ROADMAP}.md`, `docs/adr/ADR-*.md`, or `modules/*/README.md`) against the live Go and TypeScript codebase.

1. **Sequential Scope Inspection:** Process the selected documents sequentially against current source files using host file/search tools or a fresh read-only `research` subagent. Never invoke external format CLIs.
2. **Evidence-Only Filtering:** Report **only** verified discrepancies (never summarize matching sections). If no mismatch exists for a file, emit `"No drift detected."`. Never report a finding without both `Design: <doc:line>` and `Code: <file:line or search>`.
3. **Classification, Priority & Proposed Action:**
   - **Classification:** `Missing implementation` | `Intentional deviation` (must include `Record:` citing the commit, ADR, or code comment) | `Unexplained deviation`
   - **Priority:** `High` | `Medium` | `Low` (include a one-sentence reason focused on reader/implementation risk)
   - **Proposed action:** `Code change` | `Design correction` | `Accept deviation` (never propose `Code change` for an `Intentional deviation`)
4. **Strict Report Format (`test-results/goldfish/YYYY-MM-DD-drift-report.md`):**
   ```markdown
   ## <repo-relative-spec-path>

   - **[High|Medium|Low] <Classification>:** <divergence>
     - Design: `<doc:line>` — <requirement>
     - Code: `<file:line or search>` — <live evidence>
     - Record: <commit/ADR/comment; include only for Intentional deviation>
     - Priority: <one-sentence impact reason>
     - Proposed action: `<Code change | Design correction | Accept deviation>`
   ```
5. **Read-Only Guarantee:** Never edit source code or documentation during a drift audit. Write the English report to gitignored `test-results/goldfish/YYYY-MM-DD-drift-report.md`, present the summary in **German**, and wait for explicit user approval before making changes.

## Status

Active repository-local skill (`ARCH-LEXICON`).
