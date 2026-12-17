### [BB-017] 2026-11-03 10:00 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.0] Single-Repository Clean-Up, De-Coupling, Structural Consolidation & 100% English Standardization
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `SECURITY` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`, `CORE-WEB`, `AI-ORCHESTRATOR`, `RULE-CARTRIDGES`
- **Goal / Context:** Enforce strict single-repository isolation (`CWD` only, zero cross-repo references), remove decoupled bridge/template/duplicate governance clutter, and standardize 100% of repository documentation, architecture specs, memory files, playbooks, and governance scripts in English.
- **Completed Steps:**
  1. Removed decoupled bridge, design, template, secondary locale README, and duplicate IDE rule files.
  2. Translated `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `memory/PROJECT_STATE.md`, `memory/MILESTONES.md`, `memory/BLACKBOX.md`, `architecture/00`–`04`, `playbooks/01`–`02`, and `.agents/scripts/*.py` into 100% idiomatic English and added explicit **Strict Single-Repository Boundary** and **100% English Repository Standard** rules.
  3. Removed external sibling repository references from `README.md`, `BrainVaultAndWorkspaceViews.tsx`, `promptBuilder.ts`, `cartridges/solidstate-public-cleanroom.md`, `cartridges/solidstate-private-infra.md`, and `api-routes.test.ts`.
  4. Updated `playbooks/scripts/verify-lexicon-completeness.py` to verify the streamlined required file set and fail if deleted cross-repo bloat files or forbidden references reappear.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` (`EXIT 0`), `npx tsc --noEmit` (`0` errors), `58/58` TypeScript unit tests passing, `11/11 >= 90.0%` Go statement coverage, and green GitHub Actions CI.
