# Synapse Rebuild Documentation Index

> **Status:** Active documentation index (`P0`–`P2c`, updated `2026-12-11`).
> Active production runtime: `v2.5.1` alongside the Strangler Stage 1 Go Core (`cmd/synapse`).

## How to Read This

1. Start with [`VISION.md`](./VISION.md) for the current baseline, goals (`Z0`–`Z8`), and explicit non-goals (`N1`–`N7`).
2. Read [`ARCHITECTURE.md`](./ARCHITECTURE.md) and [`contracts/module.v1.md`](./contracts/module.v1.md) for the target single-binary design, module isolation, storage (`SQLite` default, `Postgres` optional), AI provider layer, and stepwise TypeScript-to-Go migration.
3. Check [`ROADMAP.md`](./ROADMAP.md) and [`../modules/README.md`](../modules/README.md) for the phased delivery order (`P0`–`P10`), replacement gates, and planned module boundaries.
4. Review [`DECISIONS.md`](./DECISIONS.md) (`ADR-007`–`ADR-025`) and [`OPEN-QUESTIONS.md`](./OPEN-QUESTIONS.md) (`E4`–`E19`) before proposing structural or dependency changes.
5. Note the split between `architecture/` and `docs/`: [`../architecture/00-product-vision.md`](../architecture/00-product-vision.md)–`04` document the running `v2.5.1` runtime. [`CAPABILITIES.md`](./CAPABILITIES.md), [`INSTALL.md`](./INSTALL.md), and [`DEVELOPMENT.md`](./DEVELOPMENT.md) cover runtime and contributor guides, while the remaining `docs/` pages specify the single-binary rebuild track.

## Source & Clean-Room Note

The original German planning draft (`v0.5`, `2026-12-10`) contains private fleet hostnames, internal network topology, and legacy script filenames. To comply with the public clean-room policy, that raw draft stays in an unversioned local folder (`.local-planning/`, excluded from Git) and is never committed. All documents under `docs/` and `modules/` are the sanitized English engineering specifications derived from it.

## Document Map

| Document                                             | Scope                                                                                                                                                          | Plan Reference             |
| :--------------------------------------------------- | :------------------------------------------------------------------------------------------------------------------------------------------------------------- | :------------------------- |
| [`CAPABILITIES.md`](./CAPABILITIES.md)               | Active `v2.5.1` mesh, WebUI, 42-tool MCP, Vault/Audit, RBAC, autonomy tiers, and `module.v1` isolation                                                         | `README.md` Reference      |
| [`INSTALL.md`](./INSTALL.md)                         | Docker Compose deployment, HTTPS `axon` enrollment, local lab, `cmd/synapse` flags, `.deb`/`.rpm`, and `synapse install`                                       | `README.md` Reference      |
| [`DEVELOPMENT.md`](./DEVELOPMENT.md)                 | Repository directory layout, sequential local verification gates, CI jobs, and owner-tagged release workflow                                                   | `README.md` Reference      |
| [`VISION.md`](./VISION.md)                           | Starting point, guiding principle, goals `Z0`–`Z8`, non-goals `N1`–`N7`                                                                                        | Sections 1, 2, 3           |
| [`ARCHITECTURE.md`](./ARCHITECTURE.md)               | Single-binary core, `module.v1`, `SQLite`/`Postgres` store, outbox bus, AI provider layer, `widgets`, installer, TS-to-Go migration, cartridge separation      | Sections 4.1–4.7, 5        |
| [`ROADMAP.md`](./ROADMAP.md)                         | Phases `P0`–`P10` (`P1a`–`P2c` completed), 6-stage TS-to-Go port, replacement gate, untouched systems                                                          | Section 6                  |
| [`DECISIONS.md`](./DECISIONS.md)                     | Index of `ADR-001`–`ADR-006` (in `memory/BLACKBOX.md`) and `ADR-007`–`ADR-025` (in `docs/adr/`)                                                                | Section 8                  |
| [`adr/`](./adr/)                                     | Individual Architecture Decision Records (`ADR-007` through `ADR-025`)                                                                                         | Section 8                  |
| [`OPEN-QUESTIONS.md`](./OPEN-QUESTIONS.md)           | Open engineering/product decisions (`E4`, `E7`, `E9`, `E12`, `E16`, `E19`) and resolved items (`E1`–`E3`, `E5`, `E6`, `E8`, `E10`, `E14`, `E15`, `E17`, `E18`) | Section 9                  |
| [`TOOL-REPLACEMENT.md`](./TOOL-REPLACEMENT.md)       | Classification `(a)` replace, `(b)` adapter/keep, `(c)` `[DO NOT BUILD]` across all legacy and third-party tools                                               | Section 4.8                |
| [`DEPENDENCIES.md`](./DEPENDENCIES.md)               | Current `v2.5.0` toolchain matrix + planned built-in, optional, external, and build-time dependencies                                                          | Section 4.9                |
| [`RISKS.md`](./RISKS.md)                             | Risk register `R1`–`R25` and concrete technical/operational mitigations                                                                                        | Section 7                  |
| [`REPORT_TEMPLATE.md`](./REPORT_TEMPLATE.md)         | Mandatory German final report specification (long & short forms, `test-results/reports/` persistence)                                                          | Governance `G1`            |
| [`ENVIRONMENTS.md`](./ENVIRONMENTS.md)               | Termux + `proot-distro` Ubuntu (`synapse-browser`) and Windows/Desktop Playwright E2E setups & limits                                                          | Governance `G1`            |
| [`contracts/module.v1.md`](./contracts/module.v1.md) | Contract specification for supervised sub-process/container modules (`IMPLEMENTED in P2b`)                                                                     | Section 4.2                |
| [`readme/`](./readme/)                               | Deterministic `--syn-*` `social-preview.svg` (`build-svgs.mjs`) and dark-theme product screenshots (`readme/shots/*.png` via `capture-screenshots.mjs`)        | Governance `G2` / `BB-045` |
