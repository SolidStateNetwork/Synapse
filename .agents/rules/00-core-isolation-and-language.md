## 1. Strict Single-Repository Isolation & Language Standard

1. **Strict Single-Repository Isolation (Operate Strictly in `CWD`):**
   - Always operate **100% inside the current working directory (`CWD`)** of this repository (`SolidStateNetwork/Synapse`).
   - **Never** read, modify, run git/build commands, or execute scripts in sibling directories (`../`) or on external servers unless explicitly instructed by the user.
   - Keep this repository 100% self-contained with zero references to external sibling projects.
2. **Language Standard (Chat: German · Repository: 100% English):**
   - Communicate with the user in the chat in **German**.
   - Write **100% of repository files** (`README.md`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `.github/copilot-instructions.md`, `docs/*`, `modules/*`, `memory/*`, `architecture/*`, `playbooks/*`, `.agents/*`, code, comments, tests, commit messages, and pull request descriptions) in **clean, idiomatic English** (only explicit i18n locale dictionaries or bilingual end-user UI copy may contain non-English strings).
3. **Step 1 — Read First Before Modifying Any File:**
   - [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md) — Active subsystems, ports, security tiers, rebuild track status, and version (`v2.5.1`).
   - [`memory/BLACKBOX.md`](./memory/BLACKBOX.md) — Chronological engineering log (`[BB-XXX]`, newest first) and foundational ADRs (`ADR-001`–`ADR-006`).
   - [`memory/MILESTONES.md`](./memory/MILESTONES.md) — Completed `v2.5.1` phases and planned rebuild phases (`P0`–`P10`).
   - [`docs/README.md`](./docs/README.md) & [`architecture/`](./architecture/) — Target rebuild documentation (`ADR-007`–`ADR-019`) and running `v2.5.1` specifications (`00`–`04`).
