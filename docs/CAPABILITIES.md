# Synapse Capabilities and Security Model

Back to [README](../README.md) · Documentation index: [docs/README.md](./README.md)

This document describes the active capabilities verified in Synapse `v2.5.1` alongside the `P0` through `P8` Go Core and opt-in shadow capabilities across `63` Go packages (`cmd/synapse`, including `synapse install`, `synapse verify`, `synapse update`, `synapse gate`, `synapse usage export`, standalone `synapse panic`, and `axon update`) and all `14` implemented `module.v1` modules. It also covers the role model, node autonomy tiers, and `module.v1` child-process isolation.

## Core Capabilities Verified in `v2.5.1`

### Outbound mTLS 1.3 Node Mesh (`apps/core-gateway`, `agents/axon`)

Managed Linux hosts do not open inbound administrative ports. Each host runs the static `axon` Go binary (`linux/amd64` or `linux/arm64`), which dials outbound to `core-gateway` on `:8443/tcp` over mTLS 1.3 (`X25519` and `ECDSA P-256`) multiplexed with `yamux`.

- Enrollment uses single-use, TTL-bound CSR join tokens on `:8081` (`POST /api/v1/bootstrap/csr`) without transmitting private keys over the network. CSR validation runs before token consumption, and explicit `req.Tier` mismatches fail closed with HTTP `403 Forbidden` (`ErrTierMismatch`) without burning the token.
- On tunnel connect (`connectAndServeTarget`), nodes within `30` days of certificate expiry request renewal over `StreamTypeCertRenew`, writing renewed `node.crt` and `node.key` files with mode `0600` after verifying public-key match.
- Removing a node atomically persists its certificate serial to `CRL.json` (`0600`, `Sync`, `Close`, and `os.Rename`, refusing symlinks) and evicts active `yamux` sessions immediately.
- Nodes report host telemetry plus lightweight `procfs` and socket anomaly alerts, and execute persistent or auto-reaped ephemeral PTY sessions.

### Control Center WebUI (`apps/core-web`, `:3000`)

The Next.js 15 Control Center provides a dark-theme operator interface (`de` and `en`) protected by default-on session authentication.

- First start writes a single-use `0600` `.synapse-setup.token` to `SYNAPSE_DATA_DIR` and logs it to the server console for initial administrator setup.
- Sessions distinguish `admin` accounts (configuration, tokens, and mutating operations) from read-only `operator` accounts (`GET` and `HEAD` only).
- Built-in views include the topology canvas, a same-origin PTY terminal (`/api/pty/stream`), and the mTLS reverse-proxy Service Workbench (`/api/preview/*` without public node ports).
- Operational tools cover GitOps Compose deployment, syntax-checked Python live-code reload, SQLite table inspection, and host or container updates (`/api/system-update`).

### 42-Tool AI Orchestrator and MCP Server (`/api/mcp`, `packages/mcp-server`)

The internal Copilot and external Model Context Protocol clients share the same 42-tool inventory and 6 Brain Vault lexicon resources (`Architecture.md`, `Memory.md`, `Milestones.md`, `AGENTS.md`, `State.json`, `Audit.jsonl`).

- The Copilot includes five structured inspection routines (`CheckSystem`, `CheckOpsec`, `CheckUpdates`, `DeepForensics`, `SkillSearch`) and an approval-gated execution loop.
- External MCP clients connect over Streamable HTTP JSON-RPC 2.0 (`POST /api/mcp`) or Stdio (`apps/core-web/mcp-stdio.mjs` and `packages/mcp-server`).
- Access uses `SHA-256`-hashed `syn_mcp_...` API keys with `read`, `execute`, and `admin` scopes, per-key rate limits, and optional `HMAC-SHA256` request signing (`300 s` replay window).

### Resilience, Brain Vault, and Audit (`apps/core-web/src/lib/`, `internal/`)

- Mutating operations create automatic Pre-Flight Checkpoints (`chk-...`) before changing files, stacks, firewall rules, or binaries.
- A health watchdog tracks service recovery latency (MTTR) and supports controlled fault drills.
- Project secrets in `Secrets.enc` use `PBKDF2-SHA256` and `AES-256-GCM` backed by a generated `0600` `.synapse-master.key`, with output redaction and encrypted backup export.
- Seven runtime Rule Cartridges (`cartridges/*.md`) provide selectable infrastructure policies for the Orchestrator.
- Every project keeps a `SHA-256` hash-chained `Audit.jsonl` log from `GENESIS`, paired in Go Core with the SQLite hash-chained audit table (`internal/audit`).

## Security and Isolation Model

Security rules execute deterministically in Go and TypeScript code paths rather than relying on prompt instructions.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./readme/diagrams/security-dark.svg" />
  <img src="./readme/diagrams/security-light.svg" alt="Authenticated sessions pass role checks, autonomy tiers, and isolated module processes" />
</picture>

### Authentication, Sessions, and Front-Door Bridge

- Next.js middleware (`src/middleware.ts`) requires a valid `12 h` `HttpOnly; SameSite=Strict` session cookie verified in constant time, or scoped MCP credentials on `/api/mcp`.
- Diagnostic `/api/debug` and `/api/v2/debug` routes require both an `admin` session and `SYNAPSE_DEBUG=1` (`404` otherwise, with `R19` host-path redaction on Go Core); metrics endpoints return `404` unless `SYNAPSE_METRICS_TOKEN` is set.
- Go Core (`cmd/synapse`, [ADR-022](./adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md), [ADR-023](./adr/ADR-023-embedded-ui-stack-vite-react-spa.md)) enforces `Argon2id` password hashing, `__Host-synapse_session` cookies, Vault-HMAC `X-CSRF-Token` checks, and zero-inline Content-Security-Policy headers.
- Administrators can enable Vault-encrypted RFC 6238 TOTP with 8 single-use recovery codes alongside built-in login rate limiting.
- In opt-in Stage 1 Front-Door mode ([ADR-024](./adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md)), `cmd/synapse --legacy-web-url` validates browser sessions on Go Core. It then forwards short-lived (`±60 s`) `HKDF-SHA256` and `HMAC-SHA256` signed `X-Synapse-FD-*` headers to `apps/core-web` (`SYNAPSE_FRONT_DOOR=1`).
- In opt-in embedded gateway mode ([ADR-042](./adr/ADR-042-opt-in-embedded-mtls-gateway-listeners-in-single-binary-core.md)), `cmd/synapse --embed-gateway` (`SYNAPSE_EMBED_GATEWAY=1`, default `false`) embeds the `R15`-split enrollment HTTP mux (no `/install.sh` synthesis; pre-body per-IP sliding-window rate limit and concurrency cap on `POST /api/v1/bootstrap/csr`), loopback-only `SYNAPSE_INTERNAL_TOKEN`-authenticated control HTTP mux (`CRL.json` revocation/eviction, redacted join-token listing), and mTLS 1.3 + Yamux tunnel listener in-process via `internal/gatewayembed` without changing default Stage 1 behavior. Internal control HTTP transports set `Proxy: nil`, and public enrollment forwarding strips sensitive caller headers.

### Node Autonomy Tiers (`ADR-002`)

Every enrolled `axon` node runs under one of three deterministic enforcement tiers:

1. `TIER_3_SUPERVISED`: Read-only inspection runs immediately; every mutating file, PTY, service, or firewall operation pauses until an administrator approves it in the UI.
2. `TIER_2_WORKSPACE_JAIL` (Default): Recursive symlink resolution (`filepath.EvalSymlinks` plus `os.Lstat` and `os.Readlink` checks) confines filesystem writes to `/opt/axon/workspaces/<project_id>/`.
3. `TIER_1_UNLEASHED`: Full host administration stays subject to the Self-Lockout Guardrail (`agents/axon/internal/guard`). It blocks commands that stop `axon` or `sshd`, drop loopback, sever the Core tunnel, or violate an optional `AllowedCommands` list.

### Supervised `module.v1` Child-Process Isolation (`internal/modules`)

Go Core supervises `14` implemented `module.v1` modules ([module.v1 contract](./contracts/module.v1.md): `modules/echo` enabled by default, plus opt-in shadow modules `widgets`, `status`, `health`, `alerts`, `logs`, `ai`, `backup`, `panic`, `stacks`, `deploy`, `edge`, `security`, and `archive`; `modules/workloads` is planned post-`P10` per [workloads.p11.md](./contracts/workloads.p11.md)) as separate OS child processes:

- Communication runs over `0600` local Unix domain sockets, with a `127.0.0.1` loopback HTTP fallback when socket paths exceed OS length limits.
- Child environments scrub master, internal, and join tokens and inject a fresh 256-bit `SYNAPSE_MODULE_TOKEN` per spawn.
- The supervisor verifies `/manifest` (`N` and `N-1` major contract check plus allowlisted capability rights) and polls `/healthz`.
- Modules that hold `vault:subkey:<module>` receive only a domain-separated `HKDF-SHA256` subkey and never access the root Vault key or sibling secrets.
- Calls use per-request timeouts, a per-module circuit breaker, bounded exponential-backoff restarts, crash quarantine, and hash-chained SQLite audit records.

For vulnerability reporting guidelines, see [SECURITY.md](../SECURITY.md).
