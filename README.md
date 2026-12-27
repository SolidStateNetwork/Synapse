<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/hero-banner-dark.svg" />
  <img src="./docs/readme/hero-banner-light.svg" alt="Synapse v2.5.1 self-hosted Linux infrastructure control plane hero banner" width="100%" />
</picture>

# Synapse

Self-hosted Linux infrastructure control plane with outbound mTLS 1.3 node agents, a 42-tool Model Context Protocol server, and a supervised Go core.

[![CI](https://github.com/SolidStateNetwork/Synapse/actions/workflows/ci.yml/badge.svg)](https://github.com/SolidStateNetwork/Synapse/actions/workflows/ci.yml)
[![Release](https://github.com/SolidStateNetwork/Synapse/actions/workflows/release.yml/badge.svg)](https://github.com/SolidStateNetwork/Synapse/actions/workflows/release.yml)

## Why Synapse

Managing a Linux fleet usually forces you to expose SSH or agent ports across public networks and maintain firewall allowlists by hand. Synapse reverses the connection direction: each host runs a static `axon` binary that dials outbound over mutually authenticated TLS 1.3, so target servers keep zero inbound administrative ports open.

Infrastructure teams often split daily work across browser dashboards, ad-hoc shell scripts, and disconnected AI clients. Synapse shares the exact same 42 infrastructure tools and 6 project resources across its web Copilot, Streamable HTTP (`/api/mcp`), and Stdio (`packages/mcp-server`) for clients such as Claude, Cursor, and Windsurf.

Granting an AI assistant raw root access risks firewall lockouts, untracked configuration drift, or leaked credentials. Synapse runs every action through code-level autonomy tiers, a deterministic Self-Lockout Guardrail, automatic Pre-Flight Checkpoints (`chk-...`), and a tamper-evident `SHA-256` hash-chained audit trail.

## From Core Deployment to Managed Fleet

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/diagrams/operator-workflow-dark.svg" />
  <img src="./docs/readme/diagrams/operator-workflow-light.svg" alt="Deploy the Core and enroll Linux nodes into an outbound mTLS mesh controlled by Web Copilot and 42 MCP tools with checkpointed audits" width="100%" />
</picture>

### Zero-Port Outbound Node Agents (`axon`)

Each managed Linux server runs a static Go binary (`linux/amd64` or `linux/arm64`) that dials outbound to the Core Gateway and keeps a multiplexed tunnel alive without inbound firewall rules.

<details>
<summary>mTLS 1.3 PKI, enrollment, and tunnel mechanics</summary>

- Enrolls over HTTPS on port `8081` using a short-lived, single-use CSR join token so node private keys stay on the host.
- Multiplexes telemetry, persistent or auto-reaped ephemeral PTYs, atomic file operations, and service previews over port `8443` (`ECDSA P-256`, `X25519`, `yamux`).
- Rotates X.509 client certificates automatically over the active tunnel (`StreamTypeCertRenew`) and evicts revoked serials in real time via `CRL.json`.

</details>

### Control Center and 42-Tool MCP Server

Operators manage topology, host terminals, project files, and an approval-gated Copilot in one dark-theme web interface available in English and German, backed by full MCP tool parity.

<details>
<summary>WebUI surfaces, MCP transport modes, and key scopes</summary>

- Combines the React-Flow topology canvas, same-origin PTY streaming (`/api/pty/stream`), mTLS service preview proxying (`/api/preview/*`), GitOps Compose deployment, and SQLite inspection.
- Serves all 42 annotated tools and 6 Brain Vault resources (`Architecture.md`, `Memory.md`, `Milestones.md`, `AGENTS.md`, `State.json`, `Audit.jsonl`) over `/api/mcp` and standalone Stdio.
- Authenticates external MCP clients with `SHA-256`-hashed `syn_mcp_...` keys supporting `read`, `execute`, and `admin` scopes, per-key rate limits, and optional `HMAC-SHA256` request signing.

</details>

### Deterministic Guardrails, Checkpoints, and Audit

Policy checks execute in Go and TypeScript code before any command touches a host, pairing role-based access with restorable snapshots and encrypted secret handling.

<details>
<summary>Autonomy tiers, Vault encryption, and rollback guarantees</summary>

- Enforces `TIER_3_SUPERVISED` (explicit UI approval per mutation), `TIER_2_WORKSPACE_JAIL` (default symlink-resolved confinement to `/opt/axon/workspaces/<project_id>/`), and `TIER_1_UNLEASHED`.
- Blocks commands targeting `axon`, `sshd`, loopback, or the Core tunnel via the Self-Lockout Guardrail, and separates `admin` accounts from read-only `operator` sessions.
- Encrypts `Secrets.enc` with `PBKDF2-SHA256` and `AES-256-GCM` (scrubbing secret values from terminal and audit output), records Pre-Flight Checkpoints (`chk-...`) before mutations, and chains `Audit.jsonl` with `SHA-256`.

</details>

### Supervised Go Core and Isolated Modules (`v2.5.1`)

Alongside the `v2.5.1` Compose runtime, the static Go Core binary (`cmd/synapse`) provides single-writer SQLite WAL storage, isolated child-process supervision, and optional Front-Door TLS proxying.

<details>
<summary>SQLite WAL load results, module.v1 isolation, and Linux packages</summary>

- Sustains `100,240` concurrent mixed SQLite WAL writes across `50` simulated nodes and `4` OS subprocesses in CI (`R11-Load`) with zero `SQLITE_BUSY` errors and intact audit chains.
- Supervises 14 `module.v1` processes (`echo` default, plus opt-in `widgets`, `status`, `health`, `alerts`, `logs`, `ai`, `backup`, `panic`, `stacks`, `deploy`, `edge`, `security`, `archive`).
- Isolates each module over `0600` local Unix sockets with scrubbed environments, domain-separated `HKDF-SHA256` Vault subkeys, timeouts, and circuit breakers.
- Ships an embedded bilingual React 19 UI under a zero-inline CSP, opt-in Front-Door TLS or ACME termination (`--tls-mode off|file|acme`), opt-in embedded mTLS 1.3 gateway listeners (`--embed-gateway`), and zero-dependency `.deb` and `.rpm` packages (`synapse install`).

</details>

## Under the Hood

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/diagrams/architecture-dark.svg" />
  <img src="./docs/readme/diagrams/architecture-light.svg" alt="Operators use the Control Center and Go Core while Linux node agents dial outbound to the Core Gateway" width="100%" />
</picture>

| Area                      | Verified `v2.5.1` State                                                                                                                                                                                     |
| :------------------------ | :---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Active Release**        | `2.5.1` (`v2.5.1`) synchronized across Go binaries, `apps/core-web`, `ui`, and `packages/mcp-server`                                                                                                        |
| **Core and Agent Stack**  | Static Go (`CGO_ENABLED=0`), pure-Go SQLite WAL, Next.js 15 / React 19 / TypeScript 5.7, Vite 6 embedded SPA                                                                                                |
| **Runtime and Packaging** | Default Docker Compose stack (`:3000`, `:8081`, `:8443`, `127.0.0.1:8082`) plus `cmd/synapse` (`127.0.0.1:8090`, source-built `.deb` and `.rpm`)                                                            |
| **Roadmap Status**        | `P0`–`P2c` complete and `P3`–`P8` module/`Slice 1–3` code delivered (`14` modules via `--modules echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks,deploy,edge,security,archive`, opt-in `--embed-gateway`, `synapse update`, `synapse gate`, `axon update`); optional `P8` HA/NATS and Wave 3B gates precede `P9`–`P11` in [`docs/ROADMAP.md`](./docs/ROADMAP.md) |

## Quick Start

Download `deploy-core.sh` and `SHA256SUMS.txt` from the latest `v2.5.1` GitHub Release, verify the checksum, and start the control plane:

```bash
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/deploy-core.sh
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/SHA256SUMS.txt
sha256sum --ignore-missing -c SHA256SUMS.txt
bash deploy-core.sh
```

Read the one-time setup token from `docker logs synapse-core-web` and complete setup at `https://<YOUR_CORE_DOMAIN>` (or port `3000` over SSH). Create a single-use join token and enroll a Linux host without exposing the token in the process list:

```bash
read -r -s -p "Join token: " SYNAPSE_JOIN_TOKEN; echo
curl -fsSL https://<YOUR_CORE_DOMAIN>/install.sh -o install-axon.sh
sudo SYNAPSE_JOIN_TOKEN="$SYNAPSE_JOIN_TOKEN" sh install-axon.sh --core https://<YOUR_CORE_DOMAIN> --tier TIER_2_WORKSPACE_JAIL
unset SYNAPSE_JOIN_TOKEN
```

See the [Installation Guide](./docs/INSTALL.md) for the two-container lab, `cmd/synapse` flags, `.deb` and `.rpm` packages, `synapse install`, `synapse verify`, `synapse update`, `synapse gate`, and standalone `synapse panic`.

## For Developers

<details>
<summary>Security at a Glance</summary>

- Default-on WebUI authentication bootstraps from a single-use `0600` `.synapse-setup.token` and separates `admin` users from read-only `operator` accounts (`Argon2id`, `__Host-` sessions, CSRF, and optional Vault TOTP on Go Core).
- Diagnostic `/api/debug` and `/api/v2/debug` endpoints plus metrics routes stay closed (`404`) by default unless enabled with administrator credentials or `SYNAPSE_METRICS_TOKEN`.
- Managed Linux nodes open zero inbound administrative ports, enforce `TIER_1` through `TIER_3` plus the Self-Lockout Guardrail, and isolate `module.v1` processes over `0600` Unix sockets.
- Every project mutation records a Pre-Flight Checkpoint (`chk-...`) and appends a `SHA-256` hash-chained audit entry.
- Architectural security details live in [Capabilities and Security](./docs/CAPABILITIES.md); vulnerability reporting lives in [Security Policy](./SECURITY.md).

</details>

<details>
<summary>Development, Coverage, and CI Workflow</summary>

- Changes land one branch and one pull request at a time against `main` using a merge commit (`gh pr merge --merge --delete-branch`).
- Pull requests must pass two required workflows: `ci.yml` (`>= 90.0%` Go coverage across 63 packages, TypeScript gates, `UI-Drift-Check`, clean-room and skills-lock checks) and `release.yml` dry-run OCI attestations.
- Follow-up `ci.yml` jobs (`E2E` Playwright + WCAG 2.1 AA `axe`, `< 300 s` `Fresh-VM` `.deb`/`.rpm` install, and `R11-Load` SQLite WAL contention) must also pass before merging; only the project owner pushes `vX.Y.Z` release tags.
- Local gate commands, directory layout, and UI baseline captures live in [Development Guide](./docs/DEVELOPMENT.md); Desktop, Cloud VM, and Termux setups live in [Environments](./docs/ENVIRONMENTS.md).

</details>

## Documentation

- Guides: [Documentation Index](./docs/README.md) · [Capabilities and Security](./docs/CAPABILITIES.md) · [Installation Guide](./docs/INSTALL.md) · [Development Guide](./docs/DEVELOPMENT.md)
- Rebuild specs: [Target Architecture](./docs/ARCHITECTURE.md) · [Roadmap](./docs/ROADMAP.md) · [Replacement Gates](./docs/REPLACEMENT_GATES.md) · [Decisions Index](./docs/DECISIONS.md) (canonical records in [ADR Directory](./docs/adr/)) · [Module Contract](./docs/contracts/module.v1.md)
- Security and operations: [Security Policy](./SECURITY.md) · [Minisign Verification](./docs/MINISIGN.md) · [Environments](./docs/ENVIRONMENTS.md) · [Report Template](./docs/REPORT_TEMPLATE.md)
- Runtime specs and memory: [Runtime Architecture](./architecture/) · [Project State](./memory/PROJECT_STATE.md) · [Milestones](./memory/MILESTONES.md) · [Blackbox Log](./memory/BLACKBOX.md)
- Governance and policies: [Agent Manual](./AGENTS.md) · [Contributing](./CONTRIBUTING.md) · [Privacy Policy](./PRIVACY.md) · [Changelog](./CHANGELOG.md)

## License

Copyright (c) 2026 SolidStateNetwork. Released under the [Synapse Source-Available Non-Commercial License](./LICENSE). See [`LICENSE`](./LICENSE) for full terms and conditions.
