## 2. Code, Modularization & Coverage Quality Gates

- **File Size Limits:** Every Go file (`*.go`) must remain **`< 500` lines**; every TypeScript/React file (`*.ts`, `*.tsx`) must remain **`< 600` lines**; repository Python helper scripts (`*.py`) must remain **`< 300` lines**; documentation files should stay **`< 400` lines**.
- **Strict Typing:** **`0` `any` types** in TypeScript (`npx tsc --noEmit` must pass with `0` errors).
- **Test Coverage & Supply-Chain Gates:**
  - **Go:** At least **`90.0%` statement coverage** in every Go package with `-race` enabled (`go test -race -cover`, enforced by `bash playbooks/scripts/verify-go-coverage.sh`).
  - **TypeScript:** At least **`90.0%` line coverage** (`npm test -- --experimental-test-coverage`) and **`npm audit --audit-level=high`** exiting with `0`.
  - **Shell Scripts:** All scripts in `scripts/*.sh` and `scripts/dev/*.sh` must pass `bash -n`, `sh -n` (POSIX scripts), and `shellcheck -S warning`.
  - **Browser E2E & Accessibility (`docs/ENVIRONMENTS.md`):** Follow [`docs/ENVIRONMENTS.md`](./docs/ENVIRONMENTS.md) for Playwright + WCAG 2.1 AA `axe` execution (never install Playwright/Chromium directly in Termux; use `~/bin/synapse-browser` -> `proot-distro` Ubuntu on Termux, or direct `playwright test` on desktop/CI).
- **Responsive UI Discipline:** Use generic viewport breakpoints only; never hardcode device or brand names in UI rules or code.
- **Product Data vs. Developer Governance:** Files in `cartridges/*.md` are runtime product data loaded by the Synapse AI Orchestrator (`SYNAPSE_CARTRIDGES_DIR`), **not** developer rules. Developer governance lives exclusively in `.agents/rules/`.
