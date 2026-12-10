## 7. Agent Skills & Strict Rule Precedence

- **Single Skill Directory & Lock Verification:** Repository skills live under [`.agents/skills/`](./.agents/skills/) (each folder containing a `SKILL.md` with `name` and `description` frontmatter) and are cryptographically pinned in [`skills-lock.json`](./skills-lock.json), verified in CI via `python .agents/scripts/verify-skills-lock.py`.
- **When to Activate Skills:**
  - *Synapse-specific workflows:* `blackbox-entry` (recording/rotating `[BB-XXX]` logs), `synapse-module-contract` (designing or implementing `module.v1` modules), `synapse-release` (verifying `vX.Y.Z` version parity and release gates), `axon-safe-update` (safe node-agent update and rollback flows), `panic-runbook` (`P6` break-glass design and drills).
  - *General engineering & security:* Pinned skills for planning, test-driven development, property-based testing, React/UI composition, MCP building, static analysis (`semgrep`, `codeql`, `sarif-parsing`), supply-chain auditing, and GitHub CLI PR checks.
- **Rule Precedence (Repository Rules Always Win):**
  - Rules in `.agents/rules/*.md` (and the generated `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md`) **unconditionally override** any conflicting instruction inside a local or third-party skill.
  - Third-party workflow skills (for example `finishing-a-development-branch`) may suggest local branch merges or direct pushes; in this repository, agents must **never** merge locally into `main`, **never** push directly to `main`, and **never** bypass hooks (`--no-verify`). Always follow `.agents/rules/30-git-workflow.md` (branch + PR + green CI + merge commit).
