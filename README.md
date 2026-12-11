# Synapse

Self-hosted Linux infrastructure control plane with outbound mTLS 1.3 node agents, a 42-tool Model Context Protocol server, and a supervised Go core.

[![CI](https://github.com/SolidStateNetwork/Synapse/actions/workflows/ci.yml/badge.svg)](https://github.com/SolidStateNetwork/Synapse/actions/workflows/ci.yml)
[![Release](https://github.com/SolidStateNetwork/Synapse/actions/workflows/release.yml/badge.svg)](https://github.com/SolidStateNetwork/Synapse/actions/workflows/release.yml)

## Product Preview

The Control Center uses a dark theme interface in German and English. It combines the topology canvas, host management, project files, and an approval-gated Copilot drawer.

<picture>
  <source media="(max-width: 640px)" srcset="./docs/readme/shots/dashboard-390-dark.png" />
  <img src="./docs/readme/shots/dashboard-1440-dark.png" alt="Synapse Control Center dashboard in dark theme showing the topology canvas, sidebar navigation, and Copilot drawer" width="100%" />
</picture>

## What Synapse Does

- Separates central orchestration from host execution so managed Linux servers need zero inbound administrative ports.
- Connects static `axon` node agents outbound over mutually authenticated TLS 1.3 multiplexed with `yamux`.
- Shares the same 42 infrastructure tools between the built-in Copilot and external MCP clients over `/api/mcp` or Stdio.
- Protects the WebUI on port 3000 by default with `admin` and read-only `operator` roles.
- Runs a static Go Core (`cmd/synapse`) with pure-Go SQLite WAL storage and isolated `module.v1` child processes.

Full capability and security details live in [Capabilities and Security](./docs/CAPABILITIES.md).

## How It Fits Together

```mermaid
flowchart LR
  accTitle: Synapse Architecture Overview
  accDescr: Operators use the Control Center and Go Core while Linux node agents dial outbound to the Core Gateway
  Op["Operator Browser"] -->|HTTPS| Web["Control Center"]
  Op -.->|Loopback| Core["Go Core"]
  Web -->|Internal API| Gw["Core Gateway"]
  Core -->|Internal API| Gw
  Web -->|Project State| Store["SQLite and Vault"]
  Core -->|WAL Queries| Store
  Agent["Linux Node Agent"] -->|Outbound mTLS| Gw
```

Operators reach the Control Center (`:3000`) through an HTTPS reverse proxy. The Core Gateway (`apps/core-gateway`) serves public CSR enrollment on port 8081 and mTLS 1.3 node tunnels on port 8443. Internal control calls bind to `127.0.0.1:8082` and require `.synapse-internal.token`. Go Core listens on `127.0.0.1:8090` by default and can optionally front the web and gateway services with built-in TLS or ACME.

## Quick Start

Download `deploy-core.sh` and `SHA256SUMS.txt` from the latest v2.5.1 GitHub Release, verify the checksum, and start the control plane:

```bash
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/deploy-core.sh
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/SHA256SUMS.txt
sha256sum --ignore-missing -c SHA256SUMS.txt
bash deploy-core.sh
```

Read the one-time setup token from `docker logs synapse-core-web` and finish setup at `https://<YOUR_CORE_DOMAIN>` (or port 3000 over SSH). Generate a single-use join token and enroll a Linux host without exposing the token in the process list:

```bash
read -r -s -p "Join token: " SYNAPSE_JOIN_TOKEN; echo
curl -fsSL https://<YOUR_CORE_DOMAIN>/install.sh -o install-axon.sh
sudo SYNAPSE_JOIN_TOKEN="$SYNAPSE_JOIN_TOKEN" sh install-axon.sh --core https://<YOUR_CORE_DOMAIN> --tier TIER_2_WORKSPACE_JAIL
unset SYNAPSE_JOIN_TOKEN
```

See the [Installation Guide](./docs/INSTALL.md) for the local two-container lab, building `cmd/synapse`, source-built Linux packages, and `synapse install`.

## Status and Roadmap

Active release `2.5.1` (`v2.5.1`) stays synchronized across all Go binaries, web packages, and the standalone MCP package. The Docker Compose stack remains the default production runtime during Strangler Stage 1. Completed slices `P2a` through `P2c` deliver the Go Core SQLite store (100,240 concurrent WAL writes with zero busy errors) and child-process supervision. They also add the bilingual embedded UI, opt-in Front-Door proxying, and source-built `.deb` and `.rpm` packages verified in Fresh-VM CI. Phases `P3` through `P7` port the remaining modules and transitional Next.js routes stepwise (see [Roadmap](./docs/ROADMAP.md)).

```mermaid
flowchart LR
  accTitle: Synapse Strangler Migration Progress
  accDescr: Slices P2a through P2c are complete and phases P3 through P7 are planned on the roadmap
  P2a["P2a Core Store"] -->|Done| P2b["P2b Module Supervisor"]
  P2b -->|Done| P2c["P2c Front Door"]
  P2c -.->|Next| P34["P3 P4 Observability"]
  P34 -.->|Planned| P56["P5 P6 AI Backup"]
  P56 -.->|Planned| P7["P7 Retire Legacy Web"]
```

## Security at a Glance

- Default-on authentication uses a single-use `0600` setup token and separates `admin` users from read-only operators.
- Enrolled nodes enforce deterministic autonomy tiers (`TIER_1` through `TIER_3`) and a code-level Self-Lockout Guardrail.
- Go Core isolates `module.v1` child processes over local Unix sockets with scrubbed secrets and `HKDF-SHA256` Vault subkeys.
- Project mutations create Pre-Flight Checkpoints (`chk-...`) and append tamper-evident `SHA-256` hash-chained audit records.
- Managed Linux hosts open zero inbound administrative ports because every tunnel dials outbound from `axon`.

See [Capabilities and Security](./docs/CAPABILITIES.md) for architectural details and [Security Policy](./SECURITY.md) for vulnerability reporting.

## Development and CI

Work lands one branch and one pull request at a time against `main` using a merge commit. Pull requests must pass two required workflows: `ci.yml` (at least 90.0% Go coverage across 26 packages) and `release.yml` dry-run attestation checks. The follow-up E2E, Fresh-VM, and R11-Load jobs must also turn green before merging. Only the project owner creates `vX.Y.Z` release tags.

```mermaid
flowchart LR
  accTitle: Synapse CI and Release Workflow
  accDescr: Pull requests pass required verification checks before merge commits and owner release tags trigger attested builds
  PR["Branch Pull Request"] -->|Run Gates| Checks["Two Required Checks"]
  Checks -->|Green CI| Merge["Main Merge Commit"]
  Merge -.->|Manual Tag| Tag["Owner Release Tag"]
  Tag -.->|Publish| Rel["Attested Release Build"]
```

Quality gate commands and the directory map live in [Development Guide](./docs/DEVELOPMENT.md); Desktop and Termux browser setups live in [Environments](./docs/ENVIRONMENTS.md).

## Documentation

- Guides: [Documentation Index](./docs/README.md) · [Capabilities and Security](./docs/CAPABILITIES.md) · [Installation Guide](./docs/INSTALL.md) · [Development Guide](./docs/DEVELOPMENT.md)
- Rebuild specs: [Target Architecture](./docs/ARCHITECTURE.md) · [Roadmap](./docs/ROADMAP.md) · [Decisions Index](./docs/DECISIONS.md) (ADR-007 to ADR-025 in [ADR Directory](./docs/adr/)) · [Module Contract](./docs/contracts/module.v1.md)
- Security and operations: [Security Policy](./SECURITY.md) · [Environments](./docs/ENVIRONMENTS.md) · [Report Template](./docs/REPORT_TEMPLATE.md)
- Runtime specs and memory: [Runtime Architecture](./architecture/) · [Project State](./memory/PROJECT_STATE.md) · [Milestones](./memory/MILESTONES.md) · [Blackbox Log](./memory/BLACKBOX.md)
- Governance and policies: [Agent Manual](./AGENTS.md) · [Contributing](./CONTRIBUTING.md) · [Privacy Policy](./PRIVACY.md) · [Changelog](./CHANGELOG.md)

## License

Copyright (c) 2026 SolidStateNetwork. Released under the [Synapse Source-Available Non-Commercial License](./LICENSE). See [`LICENSE`](./LICENSE) for full terms and conditions.
