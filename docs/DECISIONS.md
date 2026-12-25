# Architecture Decisions Index

> **Status:** Active decision log as of `2026-12-10` (`P0`).

## 1. Foundational `v1.0`–`v2.5` ADRs (`ADR-001`–`ADR-006`)

`ADR-001` through `ADR-006` remain documented in the ADR table of [`../memory/BLACKBOX.md`](../memory/BLACKBOX.md) (not duplicated here) and continue to apply unless explicitly refined below:

- **`ADR-001`–`ADR-006`:** See [`../memory/BLACKBOX.md`](../memory/BLACKBOX.md) (Core/Muscle outbound mTLS 1.3 + Yamux separation, deterministic Self-Lockout Guard & 3 autonomy tiers, 100% WebUI/AI/MCP parity, automatic Pre-Flight Checkpoints, `< 500` Go / `< 600` TS / `>= 90%` Go coverage gates, and Public Clean-Room single-repo isolation).

## 2. Rebuild ADRs

| ADR | Plan ID | Title | Status | Date |
| :--- | :--- | :--- | :--- | :--- |
| [`ADR-007`](./adr/ADR-007-re-establish-synapse-as-main-cockpit.md) | — | Re-Establish Synapse as the Main Operations Cockpit | Accepted | 2026-12-10 |
| [`ADR-008`](./adr/ADR-008-single-tenant-per-customer-instance.md) | `D1` | Single-Tenant Instance per Customer (`tenant_id` retained) | Accepted | 2026-12-10 |
| [`ADR-009`](./adr/ADR-009-built-in-chat-and-permissive-ui-sources.md) | `D2` | Built-In Embedded Chat UI and Thin Go AI Provider Layer (`MIT`/`Apache-2.0` UI only) | Accepted | 2026-12-10 |
| [`ADR-010`](./adr/ADR-010-standalone-single-binary-by-default.md) | `D3` | Standalone All-in-One Binary by Default; Nodes and HA Optional | Accepted | 2026-12-10 |
| [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md) | `D4` | Embedded SQLite Default, Optional PostgreSQL, and Outbox Event Bus *(revised for `Z8`)* | Accepted | 2026-12-10 |
| [`ADR-012`](./adr/ADR-012-widgets-module-for-external-tools.md) | `D5` | Dedicated `widgets` Module for External Tool Links and Health Tiles | Accepted | 2026-12-10 |
| [`ADR-013`](./adr/ADR-013-build-over-buy-principle.md) | `D6` | "Build Over Buy" Guiding Principle with Explicit Security Exceptions | Accepted | 2026-12-10 |
| [`ADR-014`](./adr/ADR-014-five-minute-zero-dependency-base-install.md) | `D7` | Base Installation in Under 5 Minutes, One File, Zero Extra Dependencies | Accepted | 2026-12-10 |
| [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md) | `D8` | Static Frontend Build Embedded via `go:embed` | Accepted | 2026-12-10 |
| [`ADR-016`](./adr/ADR-016-stepwise-ts-to-go-migration-with-transitional-server.md) | `D9` | Stepwise TypeScript-to-Go Backend Migration with Transitional Server | Accepted | 2026-12-10 |
| [`ADR-017`](./adr/ADR-017-built-in-https-acme-with-optional-reverse-proxy.md) | `D10` | Built-In HTTPS/ACME Allowed; Reverse Proxy Retained in Fleet | Accepted | 2026-12-10 |
| [`ADR-018`](./adr/ADR-018-do-not-build-security-and-storage-cores.md) | `D11` | Confirm Class `(c)` `[DO NOT BUILD]` Infrastructure & Security Cores | Accepted | 2026-12-10 |
| [`ADR-019`](./adr/ADR-019-unify-go-toolchain-on-current-stable.md) | `E14` | Unify Go Toolchain on Current Stable Release (`1.27.5`) | Accepted | 2026-12-10 |
| [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md) | `D4` | Pure-Go SQLite Driver (`modernc.org/sqlite`) and Forward-Only Schema Migrations | Accepted | 2026-12-10 |
| [`ADR-021`](./adr/ADR-021-release-binary-signing-with-minisign.md) | `E17` | Cryptographic Signing of Release Binaries with `minisign` (`Ed25519`) *(scheduled for `P3`)* | Accepted | 2026-12-10 |
| [`ADR-022`](./adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md) | `E19` | Go Core Authentication Schema — Argon2id, `__Host-` Sessions, CSRF, Vault TOTP & RBAC | Accepted | 2026-12-10 |
| [`ADR-023`](./adr/ADR-023-embedded-ui-stack-vite-react-spa.md) | `E2` / `D8` | Embedded UI Frontend Stack — Vite + React 19 SPA Delivered via Go `embed.FS` | Accepted | 2026-12-10 |
| [`ADR-024`](./adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md) | `D9` / `D10` / `E19` | Strangler Stage 1 Front-Door Proxy, Signed Session Bridge, and Built-In TLS/ACME | Accepted | 2026-12-11 |
| [`ADR-025`](./adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md) | `Z8` / `D1` / `D7` | Zero-Dependency `.deb`/`.rpm` Packaging (`nfpm`), `synapse install`, and `< 5 min` Fresh-VM Gate | Accepted | 2026-12-11 |
| [`ADR-026`](./adr/ADR-026-p3a-widgets-status-shadow-modules.md) | `D5` / `ADR-011` / `ADR-012` | `P3a` `widgets` and `status` as Read-Only Shadow Modules with Core-Mediated Persistence | Accepted | 2026-12-13 |
| [`ADR-027`](./adr/ADR-027-p3b-health-shadow-probes-and-shared-network-policy.md) | `N4` / `ADR-026` | P3b Health Shadow Probes and Shared Network Policy (Slice1 integration complete; P3b remains open) | Accepted (Slice1) | 2026-12-14 |
| [`ADR-028`](./adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md) | `Z0` / `N4` / `ADR-026` / `ADR-027` | P4 Stateless Alerts Engine and Permanent Notify Consolidation (`Slice 1a` foundation; Core persistence & API in `Slice 1b`) | Accepted (Slice 1a) | 2026-12-17 |
| [`ADR-029`](./adr/ADR-029-p4-readonly-logs-module-and-secret-scrubbing.md) | `Z0` / `N4` / `ADR-026`–`ADR-028` | P4 Stateless Read-Only Logs Engine and Two-Layer Secret Scrubbing (`Slice 2a`–`2c` shadow stack complete; `P4` Replacement Gate remains open) | Accepted (Slice 2a–2c) | 2026-12-18 |
| [`ADR-030`](./adr/ADR-030-p5-go-ai-provider-module-and-fail-isolated-execution.md) | `Z5` / `Z6` / `N2` / `N4` / `N6` / `R3` / `D5` | P5 Stateless Go AI Provider Module and Fail-Isolated Execution (`Slice 1a`–`1c` engine, Core `0009`, `internal/aisvc`, opt-in CLI/supervisor & `/api/v2/ai/*`; `Slice 2a`–`2b` 42-tool Go MCP; `Slice 3` bilingual embedded AI tab) | Accepted (Slice 1a–3) | 2026-12-18 |
| [`ADR-031`](./adr/ADR-031-p6-backup-orchestration-module-and-pbs-adapter-boundary.md) | `D11` / `N1` / `N4` / `ADR-018` / `ADR-026`–`ADR-030` | P6 Stateless Backup Orchestration Module and PBS Class `(c)` Adapter Boundary (`Slice 1a`–`1d` engine, Core `0010`, `internal/backupsvc`, opt-in CLI/supervisor, `/api/v2/backups/*` shadow API & bilingual embedded Backups shadow tab) | Accepted (Slice 1a–1d) | 2026-12-19 |
| [`ADR-032`](./adr/ADR-032-p6-break-glass-panic-module-and-no-core-fallback.md) | `Z5` / `R3` / `R4` / `E16` / `N4` / `ADR-002` / `ADR-018` / `ADR-026`–`ADR-031` | P6 Stateless Break-Glass Panic Module and No-Core Fallback Boundary (`Slice 2a–2d` engine, Core `0012`, `internal/panicsvc`, opt-in `synapse module panic`, standalone no-core `synapse panic` CLI, `/api/v2/panic/*` shadow API, live fallback drill & bilingual embedded Panic shadow tab) | Accepted (Slice 2a–2d) | 2026-12-20 |
| [`ADR-033`](./adr/ADR-033-p11-additive-headless-bff-and-workloads-module.md) | `Z0` / `Z3` / `Z5` / `N4` / `ADR-002` / `ADR-007` / `ADR-015` / `ADR-018` / `ADR-023` / `ADR-032` | P11 Additive Headless BFF Mode (`--headless`), Immutable Local Axon Capability Gates (`pty_enabled`/`rpc_fs_enabled: false`), Dual-Mode Step-Up Auth, Zero-Magic-VMID `role: pbs` Anti-Lockout, Direct `/sbin/zfs` Pre-Snapshots & Stateless `modules/workloads` | Accepted (Scheduled for P11) | 2026-12-20 |
| [`ADR-034`](./adr/ADR-034-p7-gated-compose-stacks-module-and-docker-boundary.md) | `Z0` / `Z3` / `Z5` / `Z8` / `N4` / `N7` / `ADR-002` / `ADR-004` / `ADR-010` / `ADR-013` / `ADR-018` / `ADR-026`–`ADR-033` | P7 Gated Docker Compose Stacks Module (`modules/stacks`, stateless `module.v1`, stdlib + `internal/modulecontract` only) and Optional Class `(c)` Docker Engine Boundary (`Slice 1a–1d`: engine, Core `0013`, `internal/stackssvc`, opt-in CLI/supervisor, closed-by-default runtime, `/api/v2/stacks/*` shadow API + webhook & bilingual embedded Stacks shadow tab) | Accepted (Slice 1a–1d) | 2026-12-21 |
| [`ADR-035`](./adr/ADR-035-p7-canary-application-deploy-module-and-rollback-contract.md) | `Z0` / `Z3` / `Z5` / `Z8` / `N4` / `N7` / `ADR-002` / `ADR-004` / `ADR-013` / `ADR-018` / `ADR-027` / `ADR-033` / `ADR-034` | P7 Stateless Canary Application Deploy Module (`modules/deploy`, stateless `module.v1`, stdlib + `internal/modulecontract` + `internal/probeguard` only) and Automatic Rollback Contract (`Slice 2a–2d`: engine, Core `0014_p7_deploy.sql`, taboo-safe `internal/deploysvc`, opt-in CLI/supervisor, closed-by-default `TargetApplier`, `/api/v2/deploy/*` shadow API & bilingual embedded Deploy shadow tab) | Accepted (Slice 2a–2d) | 2026-12-22 |
| [`ADR-036`](./adr/ADR-036-p7-edge-control-adapters-and-certificate-monitor.md) | `Z0` / `Z3` / `Z5` / `Z8` / `N1` / `N4` / `N7` / `ADR-002` / `ADR-004` / `ADR-013` / `ADR-017` / `ADR-018` / `ADR-024` / `ADR-027` / `ADR-034` / `ADR-035` | P7 Edge Control Adapters and Certificate Monitor (`modules/edge`, stateless `module.v1`, stdlib + `internal/modulecontract` + `internal/probeguard` only, `Slice 3a`; Core `0015_p7_edge.sql` & taboo-safe `internal/edgesvc`, `Slice 3b`; opt-in CLI/supervisor, closed-by-default `EdgeApplier` & `/api/v2/edge/*` shadow API, `Slice 3c`; bilingual embedded UI & `292/292` `ui-check` matrix, `Slice 3d`) | Accepted (Slice 3a–3d) | 2026-12-25 |
| [`ADR-037`](./adr/ADR-037-p7-security-posture-fim-and-crowdsec-lapi-boundary.md) | `Z0` / `Z3` / `Z5` / `Z8` / `N1` / `N4` / `N7` / `ADR-002` / `ADR-004` / `ADR-013` / `ADR-018` / `ADR-027` / `ADR-034`–`ADR-036` | P7 Host Security Posture, FIM, Threat Blocklist, and `CrowdSec` LAPI Adapter Boundary (`modules/security`, stateless `module.v1`, stdlib + `internal/modulecontract` + `internal/probeguard` only, `Slice 4a`; Core `0016_p7_security.sql` & taboo-safe `internal/securitysvc`, `Slice 4b`; opt-in CLI/supervisor, closed-by-default `SecurityApplier` & `/api/v2/security/*` shadow API, `Slice 4c`; bilingual `SecOps` UI in `Slice 4d`) | Accepted (Slice 4a–4c) | 2026-12-25 |

## 3. How New ADRs Are Created

1. Pick the next sequential number after the highest identifier in this index and `docs/adr/`.
2. Create `docs/adr/ADR-0NN-kebab-title.md` (20–50 lines: Title, Status, Date, Deciders, Context, Decision, Consequences, Alternatives Considered) — mandatory for every new built-in tool replacement (`R12`).
3. Append a row to the table in `docs/DECISIONS.md`.
4. Record a short reference in the corresponding `[BB-XXX]` entry in [`../memory/BLACKBOX.md`](../memory/BLACKBOX.md).
