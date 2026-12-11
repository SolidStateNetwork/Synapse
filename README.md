# Synapse

Self-hosted Linux infrastructure control plane with outbound mTLS 1.3 node agents, a 42-tool Model Context Protocol server, and a supervised Go core.

[![CI](https://github.com/SolidStateNetwork/Synapse/actions/workflows/ci.yml/badge.svg)](https://github.com/SolidStateNetwork/Synapse/actions/workflows/ci.yml)
[![Release](https://github.com/SolidStateNetwork/Synapse/actions/workflows/release.yml/badge.svg)](https://github.com/SolidStateNetwork/Synapse/actions/workflows/release.yml)

---

## Architecture

Synapse separates control-plane orchestration (**Core**) from workload execution on managed Linux hosts (**Muscle**). Managed hosts do not expose inbound administrative ports; the static `axon` binary dials outbound to the Core Gateway over mutually authenticated TLS 1.3 (`X25519` / `ECDSA P-256`) multiplexed with `yamux`.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/architecture-dark.svg" />
  <img src="./docs/readme/architecture-light.svg" alt="Synapse system architecture showing apps/core-web on port 3000, cmd/synapse Go Core on 127.0.0.1:8090, apps/core-gateway enrollment on port 8081 and internal control on 127.0.0.1:8082, SQLite WAL and AES-256-GCM persistence, and outbound mTLS 1.3 axon node agents on port 8443" width="100%" />
</picture>

### Core Capabilities Verified in `v2.5.1`

- **Outbound mTLS 1.3 Node Mesh (`apps/core-gateway`, `agents/axon`):** Single-use TTL-bound CSR join tokens, automatic X.509 certificate renewal (`StreamTypeCertRenew`), real-time `CRL.json` serial revocation with active session eviction, procfs/socket anomaly telemetry, and persistent plus auto-reaped ephemeral PTY sessions.
- **Control Center WebUI (`apps/core-web`, `:3000`):** Default-on WebUI authentication (first-start `0600` `.synapse-setup.token`, `admin` and read-only `operator` RBAC), bilingual interface (`de` / `en`), interactive topology canvas, mTLS reverse-proxy Service Workbench (`GET`/`POST`/`PUT`/`DELETE`/`SQL` without public node ports), GitOps Compose stack deployer, Python syntax-checked live-code reload, SQLite table inspector, and bare-metal/container update orchestration (`/api/system-update`).
- **42-Tool AI Orchestrator & MCP Server (`/api/mcp`, `packages/mcp-server`):** Identical 42-tool inventory across the internal Copilot (including 5 structured inspection skills — `CheckSystem`, `CheckOpsec`, `CheckUpdates`, `DeepForensics`, `SkillSearch` — and step-by-step approval interview mode) and external Model Context Protocol clients over Streamable HTTP JSON-RPC 2.0 or Stdio, protected by `SHA-256` hashed `syn_mcp_...` keys (`read` / `execute` / `admin` scopes, per-key rate limits, and optional `HMAC-SHA256` request signing).
- **Resilience, Vault & Audit (`apps/core-web/src/lib/`):** Automatic Pre-Flight Checkpoints (`chk-...`) prior to mutating operations, reactive service health watchdog with Mean Time To Recovery (MTTR) tracking and controlled crash simulation, `PBKDF2-SHA256` + `AES-256-GCM` encrypted project secrets (`Secrets.enc`) with output redaction, encrypted offsite backups, a 4-document project lexicon (`Architecture.md`, `Memory.md`, `Milestones.md`, `AGENTS.md`), 7 policy Rule Cartridges (`cartridges/*.md`), and a `SHA-256` hash-chained `Audit.jsonl`.

---

## Security and Role Model

Security enforcement operates deterministically in Go and TypeScript code paths rather than relying on language-model prompts.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/security-model-dark.svg" />
  <img src="./docs/readme/security-model-light.svg" alt="Synapse security and role model covering Argon2id and TOTP RBAC sessions for admin and operator roles, TIER_1 through TIER_3 node autonomy guardrails, and isolated module.v1 child-process supervision" width="100%" />
</picture>

- **Authentication & RBAC:** WebUI and API routes require authenticated sessions (`admin` for configuration and mutations; `operator` restricted to `GET`/`HEAD`). The parallel Go Core (`cmd/synapse`, `ADR-022`) enforces `Argon2id` password hashing, `__Host-synapse_session` cookies, Vault-HMAC `X-CSRF-Token` verification, Vault-encrypted RFC 6238 TOTP with 8 single-use recovery codes, and strict zero-inline Content-Security-Policy (`ADR-023`).
- **Node Autonomy Tiers (`ADR-002`):** Every enrolled `axon` node enforces one of three tiers: `TIER_3_SUPERVISED` (all mutations pause for explicit operator approval), `TIER_2_WORKSPACE_JAIL` (default; recursive symlink resolution confines filesystem operations to `/opt/axon/workspaces/<project_id>`), or `TIER_1_UNLEASHED` (host administration guarded by the deterministic Self-Lockout Guardrail protecting `axon`, `sshd`, loopback, and the Core tunnel).
- **Supervised `module.v1` Isolation (`internal/modules`):** Modules run as separate OS child processes over `0600` local Unix sockets with scrubbed parent secrets, per-spawn `SYNAPSE_MODULE_TOKEN` authentication, allowlisted `/manifest` rights, domain-separated `HKDF-SHA256` Vault subkeys (`vault:subkey:<module>`), per-request timeouts, circuit breaking, and bounded backoff restarts.

---

## Status and Version

- **Active Release Version:** `2.5.1` (`v2.5.1`), synchronized across [`apps/core-web/package.json`](./apps/core-web/package.json), [`ui/package.json`](./ui/package.json), [`packages/mcp-server/package.json`](./packages/mcp-server/package.json), [`apps/core-web/src/lib/version.ts`](./apps/core-web/src/lib/version.ts), `apps/core-gateway`, `agents/axon`, and `cmd/synapse`.
- **Architecture Transition (`Strangler Stage 1`):** The `v2.5.1` Docker Compose stack (`apps/core-web` + `apps/core-gateway` + `agents/axon`) remains the default production runtime. Completed slices `P2a`–`P2c` (`ADR-020`–`ADR-025`) deliver the Go Core binary (`cmd/synapse`, default loopback `127.0.0.1:8090`) with pure-Go SQLite WAL storage (verified under `R11` 50-node + 4-subprocess mixed load), `module.v1` supervision (`modules/echo`), durable SQLite event outbox and leased jobs, a bilingual (`de` / `en`) embedded Vite + React 19 SPA (`ui/` -> `internal/ui/static/`), `/api/v2/projects` and `POST /api/v2/tokens`, opt-in Front-Door reverse proxying (`--legacy-web-url` + `SYNAPSE_FRONT_DOOR=1`, `--tls-mode off|file|acme`), and `synapse install` plus source-built zero-dependency `.deb`/`.rpm` packages verified in `< 300 s` `Fresh-VM` CI. Phases `P3`–`P7` port the remaining modules and transitional Next.js routes stepwise.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/strangler-migration-dark.svg" />
  <img src="./docs/readme/strangler-migration-light.svg" alt="Synapse Strangler migration roadmap across completed Go Core foundation P2a, operable supervisor P2b, and Stage 1 front-door cut-over P2c, followed by upcoming module phases P3 through P7" width="100%" />
</picture>

---

## Quick Start

### 1. Deploy the Control Plane (`Core`) with Docker Compose

Download `deploy-core.sh` and `SHA256SUMS.txt` from the latest GitHub Release (`v2.5.1`), verify the SHA-256 digest fail-closed, and start the stack:

```bash
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/deploy-core.sh
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/SHA256SUMS.txt
sha256sum --ignore-missing -c SHA256SUMS.txt
bash deploy-core.sh
```

Read the single-use first-start setup token from `docker compose logs core-web` (or `/var/lib/synapse/.synapse-setup.token`), then open the Control Center behind your TLS reverse proxy at `https://<YOUR_CORE_DOMAIN>` (or locally via SSH port forwarding at `http://127.0.0.1:3000`) to set the initial administrator password.

### 2. Enroll a Linux Host (`Muscle`) over HTTPS

Place a TLS-terminating reverse proxy in front of Core Web (`:3000`) and Core Gateway (`:8081`) while keeping `:8443/tcp` reachable for outbound `axon` mTLS 1.3 tunnels. Generate a single-use join token in the WebUI and run on the target Linux host:

```bash
read -r -s -p "Join token: " SYNAPSE_JOIN_TOKEN; echo
curl -fsSL https://<YOUR_CORE_DOMAIN>/install.sh -o install-axon.sh
sudo SYNAPSE_JOIN_TOKEN="$SYNAPSE_JOIN_TOKEN" sh install-axon.sh --core https://<YOUR_CORE_DOMAIN> --tier TIER_2_WORKSPACE_JAIL
unset SYNAPSE_JOIN_TOKEN
```

The installer requires `https://` (plain `http://` is restricted to `127.0.0.1`/`localhost` or explicit `SYNAPSE_ALLOW_INSECURE_HTTP=1` on isolated lab networks), verifies the `axon` binary SHA-256 digest before execution, exchanges a locally generated ECDSA P-256 CSR using the one-time token, and configures the background `axon` service.

### 3. Local 2-Container Lab & Parallel Go Core

```bash
# Start the local 2-container lab (synapse-core + synapse-muscle)
bash containers/manage.sh restart
bash containers/manage.sh status

# Build and run the parallel Go Core on loopback (127.0.0.1:8090)
CGO_ENABLED=0 go build -o bin/synapse ./cmd/synapse
./bin/synapse --listen 127.0.0.1:8090
```

### 4. Build Zero-Dependency `.deb` / `.rpm` Packages & Run `synapse install`

Packages (`linux/amd64` and `linux/arm64`, zero runtime `Depends`) are currently produced from source via `scripts/packaging/build-packages.sh` (using pinned `nfpm`, see [`docs/DEPENDENCIES.md`](./docs/DEPENDENCIES.md)) and verified on every pull request in the `Fresh-VM` CI job; publishing `.deb`/`.rpm` assets to GitHub Releases is scheduled separately:

```bash
# Build static .deb and .rpm packages into dist/packages/
bash scripts/packaging/build-packages.sh

# Preview or install and start the hardened systemd service on a disposable Debian/Ubuntu VM
./bin/synapse install --dry-run
sudo dpkg -i dist/packages/synapse_*_amd64.deb
sudo synapse install
```

`synapse install` creates the unprivileged `synapse` system user, `/var/lib/synapse` (`0700`), `/etc/synapse/synapse.env` (`0600`, non-secret configuration), and the hardened `synapse.service` unit, waits for `/healthz` readiness, and prints the file path `/var/lib/synapse/.synapse-setup.token` without exposing the token value.

---

## Project Structure

- `apps/` — Production `v2.5.1` services: `apps/core-web` (Next.js 15 Control Center, Orchestrator, `/api/mcp`) and `apps/core-gateway` (mTLS 1.3 hub, PKI, enrollment `:8081`, internal control `127.0.0.1:8082`).
- `cmd/` — Single-binary Go Core entrypoint (`cmd/synapse`, loopback `127.0.0.1:8090`, `synapse install`, and `synapse module <name>` subcommands).
- `internal/` — Go Core packages (`store`, `vault`, `audit`, `auth`, `api`, `frontdoor`, `projects`, `install`, `modulecontract`, `modules`, `events`, `jobs`, `ui`, and shared `gateway/{hub,pki,proxy}`).
- `packaging/` — Zero-dependency `.deb`/`.rpm` `nfpm` manifest (`nfpm.yaml`), hardened `synapse.service` unit, and package lifecycle hooks (`ADR-025`).
- `modules/` — Isolated `module.v1` modules (`modules/echo` reference implementation plus planned `P3`–`P7` module stubs).
- `ui/` — Vite 6 + React 19 + TypeScript minimal SPA compiled deterministically into `internal/ui/static/` for Go `embed.FS` (`ADR-023`).
- `agents/` — Static Linux node agent (`agents/axon`) with outbound mTLS 1.3 + Yamux client, PTY runner, symlink workspace jail, and Self-Lockout Guard.
- `packages/` — Dependency-free standalone Node.js Stdio/HTTP MCP server package (`packages/mcp-server`).
- `proto/` — Shared Go wire-framing package (`tunnelv1`, 32 MB max frame) for `core-gateway` and `axon`.
- `containers/` — Local 2-container lab (`synapse-core` and `synapse-muscle`) managed via `containers/manage.sh`.
- `cartridges/` — Runtime AI policy Rule Cartridges (`cartridges/*.md`) loaded by the Synapse Orchestrator.
- `scripts/` — Hardened deployment/enrollment scripts (`deploy-core.sh`, `install-axon.sh`), `.deb`/`.rpm` builder (`scripts/packaging/`), browser runner (`scripts/dev/`), SVG generator (`scripts/readme/`), and repo metadata sync (`scripts/repo/`).
- `playbooks/` — Engineering Standard Operating Procedures and verification scripts (`verify-lexicon-completeness.py`, `verify-go-coverage.sh`, `verify-oci-attestations.py`).
- `architecture/` — Active `v2.5.1` runtime architecture specifications (`00` through `04`).
- `memory/` — Subsystem inventory (`PROJECT_STATE.md`), milestone tracker (`MILESTONES.md`), and chronological engineering log (`BLACKBOX.md`).
- `docs/` — Target single-binary rebuild specifications, ADRs (`docs/adr/`), `module.v1` contract, developer environments, report template, and generated `docs/readme/` diagrams.
- `.agents/` — Single-source governance rules (`.agents/rules/`), generator/lock scripts (`.agents/scripts/`), and SHA-256-pinned agent skills (`.agents/skills/`).
- `.github/` — GitHub Actions CI/release workflows, repository metadata source (`repo-settings.json`), release-note categories (`release.yml`), `CODEOWNERS`, and issue/PR templates.

---

## Tests and Quality Gates

Run verification gates sequentially (never in parallel). Workstation and mobile container setups for Playwright are documented in [`docs/ENVIRONMENTS.md`](./docs/ENVIRONMENTS.md).

```bash
# 1. Formatting, linting & shell hygiene
gofmt -l cmd internal modules proto apps/core-gateway agents/axon
go vet ./... && go vet -C proto ./... && go vet -C apps/core-gateway ./... && go vet -C agents/axon ./...
cd apps/core-web && npm run format:check && npm run lint && cd ../..
shellcheck -S warning scripts/*.sh scripts/dev/*.sh scripts/packaging/*.sh packaging/scripts/*.sh

# 2. Clean-room, generated agent files & pinned skills lock
python3 playbooks/scripts/verify-lexicon-completeness.py
python3 .agents/scripts/render-agent-files.py --check
python3 .agents/scripts/verify-skills-lock.py

# 3. Go coverage (>= 90.0% per package across 26 packages, with -race on Linux/CI)
bash playbooks/scripts/verify-go-coverage.sh

# 4. Embedded UI drift check, TypeScript typecheck, unit/ratchet/README tests & production build
cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static && cd ..
cd apps/core-web && npm audit --audit-level=high && npx tsc --noEmit && npm test && npm run build && cd ../..

# 5. Playwright E2E & WCAG 2.1 AA axe suite + local GitHub repository metadata check
cd apps/core-web && npm run e2e:smoke && npm run e2e && npm run repo:check
```

---

## CI and Release Process

All changes flow through a single `<type>/<slug>` branch and pull request against `main`, gated by two required GitHub Actions workflows before merging with a merge commit (`--merge --delete-branch`):

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/readme/ci-release-flow-dark.svg" />
  <img src="./docs/readme/ci-release-flow-light.svg" alt="Synapse CI and release pipeline from feature branch and pull request through two required checks, merge commit, main verification, project-owner release tag, and attested multi-arch binary and GHCR publishing" width="100%" />
</picture>

1. **Pull Request Verification (`ci.yml` & `release.yml`):** `ci.yml` enforces clean-room hygiene, file-size ceilings (`< 500` lines Go, `< 600` lines TS/TSX), `>= 90.0%` Go statement coverage across 26 packages, `UI-Drift-Check`, ESLint, `tsc --noEmit`, unit/architecture/README tests, production builds, a follow-up Playwright + WCAG 2.1 AA `axe` `E2E` job, a `Fresh-VM` job verifying `< 300 s` `.deb` + `systemd` bootstrap and Fedora container `.rpm` installation, and an `R11-Load` job stressing multi-node and multi-process SQLite WAL contention. In parallel, `release.yml` runs in dry-run mode (`PUBLISH=false`), cross-compiling release binaries and verifying Docker Buildx OCI provenance and SBOM attestations via `playbooks/scripts/verify-oci-attestations.py`.
2. **Tagged Releases (`vX.Y.Z`, Project Owner Only):** After version parity is verified across all manifests (see [`.agents/skills/synapse-release/SKILL.md`](./.agents/skills/synapse-release/SKILL.md) and [`playbooks/02-container-lab-and-release-sop.md`](./playbooks/02-container-lab-and-release-sop.md)), pushing a `vX.Y.Z` tag triggers `release.yml` (`PUBLISH=true`) to publish multi-architecture `axon` and `core-gateway` binaries, installer scripts, `SHA256SUMS.txt`, attested GHCR container images, and categorized release notes ([`.github/release.yml`](./.github/release.yml)).

---

## Documentation

- **Documentation Index:** [`docs/README.md`](./docs/README.md)
- **Target Single-Binary Architecture:** [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md)
- **Phased Rebuild Roadmap (`P0`–`P10`):** [`docs/ROADMAP.md`](./docs/ROADMAP.md)
- **Architecture Decision Records (`ADR-007`–`ADR-025`):** [`docs/DECISIONS.md`](./docs/DECISIONS.md) and [`docs/adr/`](./docs/adr/)
- **Supervised Module Contract (`module.v1`):** [`docs/contracts/module.v1.md`](./docs/contracts/module.v1.md)
- **Security Policy & Vulnerability Reporting:** [`SECURITY.md`](./SECURITY.md)
- **Developer & Playwright Verification Environments:** [`docs/ENVIRONMENTS.md`](./docs/ENVIRONMENTS.md)
- **Mandatory Agent Final Report Specification:** [`docs/REPORT_TEMPLATE.md`](./docs/REPORT_TEMPLATE.md)
- **Active `v2.5.1` Runtime Specifications & Project Memory:** [`architecture/`](./architecture/) · [`memory/PROJECT_STATE.md`](./memory/PROJECT_STATE.md) · [`memory/MILESTONES.md`](./memory/MILESTONES.md) · [`memory/BLACKBOX.md`](./memory/BLACKBOX.md)
- **Governance, Contribution, Privacy & Changelog:** [`AGENTS.md`](./AGENTS.md) · [`CONTRIBUTING.md`](./CONTRIBUTING.md) · [`PRIVACY.md`](./PRIVACY.md) · [`CHANGELOG.md`](./CHANGELOG.md)

---

## License

Copyright (c) 2026 SolidStateNetwork. Released under the [Synapse Source-Available Non-Commercial License](./LICENSE). See [`LICENSE`](./LICENSE) for full terms and conditions.
