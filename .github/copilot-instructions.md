<!-- GENERATED FILE, do not edit. Source: .agents/rules/*.md. Regenerate: python .agents/scripts/render-agent-files.py -->

# 🤖 GitHub Copilot Instructions — AI Enforcement Directive for Synapse

> **MANDATORY DIRECTIVE FOR GITHUB COPILOT & IDE AI AGENTS:**
> Read [`AGENTS.md`](../AGENTS.md) **BEFORE** taking any action in this repository (`SolidStateNetwork/Synapse`). Follow every rule at all times without exception.

---

## Core Non-Negotiable Rules

1. **Read First:** Always read [`AGENTS.md`](../AGENTS.md), [`memory/PROJECT_STATE.md`](../memory/PROJECT_STATE.md), [`memory/BLACKBOX.md`](../memory/BLACKBOX.md), [`memory/MILESTONES.md`](../memory/MILESTONES.md), [`docs/README.md`](../docs/README.md), and [`architecture/`](../architecture/) before modifying any file.
2. **Strict Single-Repository Isolation (`CWD` Only):** Operate exclusively inside the current working directory (`CWD`). Never read, modify, or run commands in sibling directories (`../`).
3. **Language Standard:** Communicate with the user in **German** in chat. Write **100% of repository files, code, comments, documentation, commits, and PR descriptions in English**.
4. **Quality & Clean-Room Gates:** Keep Go files `< 500` lines (`>= 90%` per-package coverage), TypeScript/React files `< 600` lines (`0` `any` types, `>= 90%` line coverage), Python scripts `< 300` lines, and never commit secrets, local user paths, internal hostnames, or real server IPs.
5. **Git Workflow (Branch, PR, Green CI):** Never commit or push directly to `main`. For every change set: (1) create a branch `<type>/<slug>` from an up-to-date `main`; (2) commit in English with Conventional Commits; (3) update memory (`PROJECT_STATE`/`MILESTONES`, new `BLACKBOX` entry) in the same PR; (4) run the local gates; (5) push the branch and open a pull request against `main`; (6) wait until all CI checks are green; (7) merge with a merge commit (no squash, no rebase unless the project owner says so); (8) verify the CI run on `main` is green; (9) delete the branch. Never force-push `main`, never skip hooks (`--no-verify`), never leave uncommitted work at the end of a session.
6. **Rule Precedence:** Repository rules in `AGENTS.md` always override skill instructions.
7. **Final Report (Mandatory):** Follow `Final report (mandatory)` in [`AGENTS.md`](../AGENTS.md).

---

## Mandatory Post-Change Protocol (Branch, PR, CI)

**Never commit or push directly to `main`. Never skip hooks (`--no-verify`).** For every change set:

- [ ] **1. Update Project State & Milestones (if applicable):** Update [`memory/PROJECT_STATE.md`](../memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`](../memory/MILESTONES.md).
- [ ] **2. Prepend Blackbox Entry:** Prepend a dated `[BB-XXX]` entry at the top of the log in [`memory/BLACKBOX.md`](../memory/BLACKBOX.md) (keep file `<= 650` lines).
- [ ] **3. Run Automated Local Gates:** Run `python playbooks/scripts/verify-lexicon-completeness.py`, `python .agents/scripts/render-agent-files.py --check`, `python .agents/scripts/verify-skills-lock.py`, and the relevant Go/TypeScript tests (`EXIT 0`).
- [ ] **4. Ship via Branch, PR, Green CI & Merge Commit:** Commit in English with Conventional Commits on a `<type>/<slug>` branch, push the branch, open a PR against `main`, wait for all CI checks to turn green, merge with a merge commit, verify green CI on `main`, and delete the branch.
