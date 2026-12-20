# Blackbox Archive: `BB-031`

Rotated unchanged from [`../BLACKBOX.md`](../BLACKBOX.md) during the `P11` additive headless BFF and hypervisor workloads roadmap integration (`docs/p11-workloads-roadmap`).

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
