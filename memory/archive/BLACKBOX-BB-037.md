# Blackbox Archive: `BB-037`

Rotated unchanged from [`../BLACKBOX.md`](../BLACKBOX.md) during the `P7 Slice 2b` forward-only SQLite migration `0014_p7_deploy.sql` and taboo-safe `internal/deploysvc` Core service delivery (`feat/p7-deploy-core-persistence-and-service`).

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
