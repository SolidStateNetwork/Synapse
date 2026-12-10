---
name: blackbox-entry
description: Record a new [BB-XXX] engineering entry in memory/BLACKBOX.md and rotate old entries when approaching the 650-line limit. Trigger on every pull request that modifies architecture, features, governance, security, or roadmap state.
---

# Blackbox Engineering Log & Rotation Procedure

## When to use

Activate this skill in every pull request that introduces or modifies architecture documents, ADRs, governance rules, features, security controls, CI gates, or releases so [`memory/BLACKBOX.md`](../../../memory/BLACKBOX.md) stays complete and within its line cap.

## Inputs

- [`memory/BLACKBOX.md`](../../../memory/BLACKBOX.md) (current log, template, and `ADR-001`–`ADR-006` table).
- [`memory/PROJECT_STATE.md`](../../../memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`](../../../memory/MILESTONES.md).
- [`docs/DECISIONS.md`](../../../docs/DECISIONS.md) (if the PR also adds a new `docs/adr/ADR-0NN-*.md` file).
- Actual exit codes and metrics from the local verification gates run on the branch.

## Steps

1. **Determine the Next Sequential Identifier (`[BB-XXX]`):**
   - Scan `memory/BLACKBOX.md` (and `memory/archive/` if entries were rotated) for the highest existing `### [BB-NNN]` heading.
   - Set the new identifier to `highest + 1`, zero-padded to at least three digits (e.g., `BB-021` → `BB-022`).
2. **Draft the Entry in Clean-Room English Using the Exact Template:**
   - Place the new entry **at the very top** of `## 📜 Chronological Engineering Log (Newest First)` — immediately above the previous latest `[BB-XXX]` entry.
   - `"Append-only"` means existing historical entries are **never** edited or rewritten in place; ordering is strictly **newest first (top)** because `.agents/scripts/session-start-lexicon.py` reads the top of `memory/BLACKBOX.md`.
   - Follow this structure verbatim:
     ```markdown
     ### [BB-XXX] YYYY-MM-DD HH:MM (CET) – [MODULE / VERSION] Concise Change Summary
     - **Actor:** <AI Model / Agent / Role>
     - **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `TEST` | `RELEASE`
     - **Affected Modules:** `ARCH-LEXICON` | `CORE-GATEWAY` | `AXON-AGENT` | `AI-ORCHESTRATOR` | `MCP-SERVER` | `BRAIN-VAULT` | `CORE-WEB` | `CONTAINER-LAB`
     - **Goal / Context:** Concise explanation of why this change set was introduced.
     - **Completed Steps:** Numbered or concise list of files, docs, rules, Go packages, or TypeScript modules created or updated (include `ADR-0NN` references if applicable).
     - **Verification:** Real commands and outcomes (e.g., `verify-lexicon-completeness.py`, `render-agent-files.py --check`, `verify-skills-lock.py`, Go coverage, TS tests).
     ```
3. **Update Companion Memory Files in the Same PR:**
   - Update [`memory/PROJECT_STATE.md`](../../../memory/PROJECT_STATE.md) if subsystem paths, governance workflows, or rebuild status changed.
   - Check off (`[x]`) completed milestones in [`memory/MILESTONES.md`](../../../memory/MILESTONES.md) without altering verified historical test counts unless tests actually changed.
4. **Enforce the 650-Line Cap & Archive Rotation:**
   - Count total lines in `memory/BLACKBOX.md` after inserting the new entry.
   - If total lines remain **`<= 650`**, no rotation is needed.
   - If total lines exceed **`650`**:
     1. Cut the oldest contiguous block of `### [BB-...]` log entries from the bottom of `memory/BLACKBOX.md` until the file is comfortably below `650` lines (e.g., ~`400`–`500` lines).
     2. **Never** remove the file header, the `## 📝 Template for New Blackbox Entries` section, or the `## 🏛️ Architecture Decision Records (ADRs)` table from `memory/BLACKBOX.md`.
     3. Write the moved entries (preserving newest-first order) to `memory/archive/BLACKBOX-BB-<oldest>-to-BB-<newest_moved>.md` with UTF-8 and LF (`\n`) line endings.
     4. Update the archive notice at the top of `memory/BLACKBOX.md` and `memory/archive/README.md` to reference the new archive file.

## Guardrails

- 100% English text; zero secrets, zero real server IPs or subnets, zero internal domains/hostnames, zero local `/home/<user>/` paths, and zero personal names (write `"the project owner"`).
- Never claim a verification gate passed unless you actually executed it (if Go is absent locally, state explicitly that Go coverage is verified in CI).
- Always write files with UTF-8 encoding and LF (`\n`) line endings.

## Verification

- Run `python playbooks/scripts/verify-lexicon-completeness.py` (verifies `memory/BLACKBOX.md` exists, stays `<= 650` lines, and contains zero clean-room leaks).
- Confirm `git diff memory/BLACKBOX.md` shows only additions at the top of the log (plus intentional archive rotation if `> 650` lines).

## Status

Complete and active (`P0`).
