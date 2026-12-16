<!-- GENERATED FILE, do not edit. Source: .agents/rules/*.md. Regenerate: python3 .agents/scripts/render-agent-files.py -->

# 🤖 GitHub Copilot Instructions — AI Enforcement Directive for Synapse

> **MANDATORY DIRECTIVE FOR GITHUB COPILOT & IDE AI AGENTS:**
> Read [`AGENTS.md`](../AGENTS.md) **BEFORE** taking any action in this repository (`SolidStateNetwork/Synapse`). Follow every rule at all times without exception.

---

## Core Non-Negotiable Rules

1. **Read First:** Follow the scoped [canonical read-first inventory](../.agents/rules/reference/inventory.md) before modifying any file; read task-relevant sections for the running runtime or rebuild track.
2. **Strict Single-Repository Isolation (`CWD` Only):** Operate exclusively inside the current working directory (`CWD`). Never read, modify, or run commands in sibling directories (`../`).
3. **Language Standard:** Communicate with the user in **German** in chat. Write **100% of repository files, code, comments, documentation, commits, and PR descriptions in English**.
4. **Quality & Clean-Room Gates:** Keep Go files `< 500` lines (`>= 90%` per-package coverage), TypeScript/React files `< 600` lines (`0` `any` types, `>= 90%` line coverage), Python scripts `< 300` lines, and never commit secrets, local user paths, internal hostnames, or real server IPs.
5. **Git Workflow (Branch, PR, Green CI):** Never commit, push, or merge locally to `main`, and never pass `--no-verify` or force-push. Work **one `<type>/<slug>` branch and one PR at a time** from up-to-date `main`; list `TASK.md`, `task.md`, `pr-body*.md`, `commit-msg*.txt`, `release-notes*.md`, and `*.local.sh` in `.git/info/exclude` (never commit them); verify `gh auth status` has scope `workflow` before editing `.github/workflows/*`; run local gates sequentially; open PR, wait for green required checks, merge via `gh pr merge --merge --delete-branch`, and verify the `main` CI run turns green (if `main` fails, report `gh run view <id> --log-failed` immediately without blind reruns).
6. **Rule Precedence:** Repository rules in `AGENTS.md` always override skill instructions.
7. **Final Report (Mandatory):** Follow `Final report (mandatory)` in [`AGENTS.md`](../AGENTS.md).

---

## Mandatory Post-Change Protocol (Branch, PR, CI)

**Never commit or push directly to `main`. Never skip hooks (`--no-verify`).** For every change set:

- [ ] **1. Update Project State & Milestones (if applicable):** Update [`memory/PROJECT_STATE.md`](../memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`](../memory/MILESTONES.md).
- [ ] **2. Prepend Blackbox Entry:** Prepend a dated `[BB-XXX]` entry at the top of the log in [`memory/BLACKBOX.md`](../memory/BLACKBOX.md) (keep file `<= 650` lines).
- [ ] **3. Run Automated Local Gates:** Run `python3 playbooks/scripts/verify-lexicon-completeness.py`, `python3 .agents/scripts/render-agent-files.py --check`, `python3 .agents/scripts/verify-skills-lock.py`, `python3 -m unittest discover -s .agents/scripts -p 'test_*.py' -v` (or `python` on Windows when `python3` is absent), and the relevant Go/TypeScript tests (`EXIT 0`).
- [ ] **4. Ship via Branch, PR, Green CI & Merge Commit:** Commit in English with Conventional Commits on a `<type>/<slug>` branch, push the branch, open a PR against `main`, wait for all CI checks to turn green, merge with a merge commit, verify green CI on `main`, and delete the branch.
