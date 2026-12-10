# Target Rebuild Architecture

> **Status:** Accepted architecture baseline (`2026-12-10`, Phase `P0`).  
> **Current Runtime Note:** The running `v2.5.0` codebase is documented in [`../architecture/`](../architecture/). This document specifies the target single-binary architecture implemented across `P1`–`P10`.

## 1. Single Static Binary & Embedded Frontend (`Z8`, `D3`, `D7`, `D8`)

- **Artifact:** One signed, statically linked Go binary (`CGO_ENABLED=0`, `linux/amd64` and `linux/arm64`) bundling the Core, built-in modules, pure-Go SQLite, in-process event bus, job queue, HTTPS/ACME server, mTLS hub for `axon`, HTTP MCP server, AI provider layer, and static web UI via Go standard library `embed` (`go:embed`).
- **Zero Target-Host Runtimes:** Node.js is used only at build time in CI; target hosts need only Linux, the binary, and a writable data directory (`systemd` recommended, not mandatory).

## 2. Module Isolation & `module.v1` Contract (`Z3`, `N4`)

- **Process Boundary:** In standalone mode, the Core supervisor launches each enabled module as a child process of the same binary (for example `synapse module health`) with its own `/healthz` and version. In container deployments, modules may run as separate containers from the same binary.
- **Contract (`module.v1`):** Specified in [`contracts/module.v1.md`](./contracts/module.v1.md). Each module exposes a manifest (`name`, `version`, `contract_version`, required `rights`, `ui_entries`), speaks `HTTP+JSON` over a local Unix domain socket or `127.0.0.1`, and consumes/emits domain events through the Core bus.
- **Fault Containment:** Core invokes modules strictly through a client enforcing timeouts and a circuit breaker. An unresponsive module degrades only its dashboard card (`"degraded"`) without crashing the Core. Modules can be toggled via per-module feature flags, share zero cross-module Go imports (common types live in a small internal SDK package), and follow `N` / `N-1` contract compatibility.
- **Planned Modules (15 Directories under [`../modules/`](../modules/README.md)):**
  `core`, `health`, `panic`, `backup`, `security`, `edge`, `deploy`, `stacks`, `logs`, `alerts`, `notify` *(merged into `alerts` in plan v0.4; separate directory stub kept until P4 decision `[OPEN]`)*, `status`, `archive`, `ai`, `widgets`.

## 3. Persistence, Event Outbox, and Job Queue (`D4`, `ADR-020`)

- **SQLite Default, PostgreSQL Optional:** Embedded SQLite via pure-Go `modernc.org/sqlite` (`BSD-3-Clause`, `CGO_ENABLED=0`) is the default store (`internal/store`, delivered in `P2a` per [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md)). PostgreSQL is an optional add-on for active/passive HA or high-node-count fleets (`P2b`/`P8`). Both implement the same Go `Store` boundary.
  - *SQLite Concurrency Design (verified in `P2a`):* Dedicated write pool fixed to size `1` plus a separate reader pool (`MaxOpenConns(4)`), `WAL` mode, `busy_timeout(5000)`, `foreign_keys(ON)`, and `synchronous(NORMAL)` configured via `_pragma` DSN parameters, `PRAGMA quick_check(1)` startup check, and raw `sql.Conn.Raw` handles never shared across goroutines.
- **Migrations (`ADR-020`):** Embedded numbered forward-only SQL files (`internal/store/migrations/*.sql`) recorded in `schema_migrations(version, name, checksum, applied_at)` inside atomic transactions; checksum drift or newer database versions fail closed on startup.
- **Vault & Hash-Chained Audit (`P2a`, `ADR-022`):** `internal/vault` encrypts secrets with `AES-256-GCM` using domain-separated `HKDF-SHA256` subkeys per purpose (`project-secrets`, `auth-totp`, `auth-csrf`, `auth-recovery`) and supports strictly read-only import of `v2.5.1` `Secrets.enc` + `.synapse-master.key` files. `internal/audit` maintains an append-only `SHA-256` hash-chained `audit_logs` table in SQLite with full-chain tamper/deletion verification (`Verify`).
- **Event Bus + Durable Outbox:** An in-process Go event bus paired with an `events` outbox table (`id`, `topic`, `payload`, `created_at`, per-consumer processed offset) guarantees at-least-once delivery across SQLite and PostgreSQL. Sub-process modules replay from their last acknowledged `id` after restarts. SQLite consumers poll on a short interval (~1 s `[Estimate]`); PostgreSQL mode uses `LISTEN/NOTIFY` strictly as a wake-up accelerator carrying only the event `id`.
- **Background Jobs:** Built-in `jobs` table (status, schedule, retries, atomic claim via `UPDATE ... RETURNING` on SQLite `[UNVERIFIED: test exact SQLite version/syntax]` and `FOR UPDATE SKIP LOCKED` on PostgreSQL; `riverqueue/river` `MPL-2.0` intentionally avoided as a mandatory dependency).
- **Node Transport & State Migration:** Remote `axon` nodes keep communicating over the existing outbound mTLS 1.3 + Yamux tunnel (`proto/tunnel.proto`); NATS JetStream remains an optional future add-on. Current file-backed state (`State.json`, `Secrets.enc`, `Checkpoints.json`, `Audit.jsonl`) migrates into the `Store` while secrets stay `AES-256-GCM` encrypted. Upgrading a standalone instance to HA uses `synapse db migrate-to-postgres`.

## 4. AI Provider Layer & Embedded Chat (`Z6`, `D2`, `N6`)

- **Thin Go Provider Layer:** Replaces Python-based `LiteLLM` in the base binary (which would violate `Z8`). Supports chat/streaming, tool calls, cancellation, retries, fallback chains, per-instance/module rate limits and budgets, token/cost accounting tables, Vault key resolution, output secret scrubbing, and audit logging.
- **Built-In Adapters:**
  1. *OpenAI-compatible HTTP client:* Covers OpenAI, Gemini's OpenAI-compatible endpoint (`.../v1beta/openai/`), local Ollama (`http://localhost:11434/v1/`), and xAI (`[UNVERIFIED]`: live xAI docs endpoint not fetched during planning).
  2. *Native Anthropic Messages:* Preserves `anthropic-version` and ephemeral prompt-caching headers already proven in `apps/core-web/src/lib/orchestrator/llmProviders.ts`.
  3. *Optional native Gemini adapter.* Official Go SDKs (`openai/openai-go`, `anthropics/anthropic-sdk-go`, `googleapis/go-genai`, all `Apache-2.0`) are pulled in only if their value outweighs dependency weight.
- **Optional External AI Gateways:** `LiteLLM` (`MIT` + enterprise portions) or `Bifrost` (`github.com/maximhq/bifrost`, `Apache-2.0`) can be attached externally via `base_url`. Embedding `Bifrost` directly is deferred because `bifrost/core` requires `go 1.27.4` (`[OPEN E14]`), its HTTP gateway pulls in `cgo` (`mattn/go-sqlite3`), and its OSS/Enterprise code boundary is `[UNVERIFIED]`.
- **Embedded Chat & MCP:** The `ai` module serves the chat UI inside the embedded SPA. Reused UI building blocks may come only from `MIT` or `Apache-2.0` projects (`assistant-ui`, `LibreChat`, `vercel/chatbot`, recorded in `THIRD_PARTY_NOTICES`) — zero code from Open WebUI (`N6`). All 42 MCP tools move progressively to Go inside `ai`, invoking sibling modules through their APIs, defaulting to read-only, and preserving the 3 autonomy tiers, pre-flight checkpoints, prompt-injection filtering, and hash-chained audit logs.

## 5. Widgets Module (`D5`)

- **Configuration Contract:** Stored in the database (editable via UI or declarative import) with fields `id`, `title`, `url`, `icon`, `category`, `sort_order`, `open_mode` (`"new_tab"` default | `"same_tab"`), `auth_hint` (`"none"` | `"vpn"` | `"sso"` | `"login"`), `status_check` (`none` | `http` with URL, expected status, timeout, interval | `api` public health endpoint), and `roles`.
- **Security & Isolation Rules:** Server-side health pings run with strict timeouts and caching (an unreachable target marks only that tile `"offline"`). Widgets never store passwords, tokens, or cookies, never render external tools in `<iframe>` elements, and expose read-only visibility to the AI chat.

## 6. Distribution, TLS, Updates, and Multi-Instance Model (`D1`, `D10`)

- **Installation & Updates (`ADR-021`):** HTTPS download with `minisign` (`Ed25519`, `ISC`) detached signature verification ([`ADR-021`](./adr/ADR-021-release-binary-signing-with-minisign.md), pipeline & verifier rollout scheduled for `P3`), `.deb`/`.rpm` packages via `nfpm` (`MIT`), `.tar.gz` archives (GoReleaser `MIT`, `[UNVERIFIED]` detailed fit), and `synapse install` (creates system user, directories, `systemd` unit, random `0600` master key on first boot, and a one-time initial admin token). `synapse update` performs signed A/B-slot updates (`stable`/`beta`/`canary`) with post-start self-test and automatic rollback. An optional non-root `FROM scratch` OCI image wraps the same binary. Remote `axon` installation moves exclusively to HTTPS + one-time token + signature/checksum verification.
- **Built-In HTTPS/ACME (`D10`):** Core can terminate HTTPS directly using `golang.org/x/crypto/acme/autocert` (`BSD-3-Clause`) or an internal CA for standalone customer hosts, while running behind an existing reverse proxy in the project owner's fleet.
- **Redundancy (`D3`):** Standalone resilience relies on process supervision, circuit breakers, and scheduled online SQLite backups (`[UNVERIFIED]`: exact online backup API/command) into existing offsite/PBS workflows. Optional HA pairs an active and passive Core across two hosts backed by replicated PostgreSQL (`[OPEN E4]`), while `axon` buffers telemetry locally and `panic` retains a local no-core break-glass command.

## 7. Frontend & Backend Migration (`D8`, `D9`)

- **Current Frontend State:** `apps/core-web` is a Next.js 15 (`^15.5.28`) application built with `output: "standalone"`. Its main view (`apps/core-web/src/app/page.tsx`) is already a client component (`"use client"`), while 15 server route handlers reside under `apps/core-web/src/app/api`: `alerts`, `auth`, `backups`, `blueprints`, `checkpoints`, `debug`, `firewall`, `mcp`, `metrics`, `orchestrator`, `playbooks` (`webhook`), `projects`, `service-ops`, `system-update`, and `tokens`.
- **Why Backend Ports to Go:** Next.js static export (`output: "export"`) does not support request-dependent route handlers, server rewrites, or custom HTTP headers. Security headers move into the Go HTTP server, and a `P2` spike (`[OPEN E2]`) selects between Next.js static export and a Vite + React SPA build for `go:embed`.
- **Strangler Pattern (`D9`):** The Go Core serves the embedded UI first and ports `/api/*` routes in six stages ([`ROADMAP.md`](./ROADMAP.md)). Unported `/api/*` paths proxy to the legacy Next.js server running as an optional transitional add-on (`legacy`). Both layers share a single source of truth through the Go Core `Store` (`[UNVERIFIED]`: whether legacy TS JSON helpers require a thin bridge API rather than file access) until all 15 routes and the MCP server run natively in Go and the transitional server is retired.

## 8. Rule Cartridges Are Product Data

Files in [`../cartridges/`](../cartridges/) (`*.md`) are **runtime product data**, not developer or repository governance rules:

- They are loaded dynamically by the Synapse AI Orchestrator at runtime via `apps/core-web/src/lib/cartridges.ts` (`SYNAPSE_CARTRIDGES_DIR`), copied into container images in `apps/core-web/Dockerfile` and `containers/core/Dockerfile`, and exercised by `synapse.test.ts`, `core-deep.test.ts`, and `llm-and-ota.test.ts`.
- Repository engineering rules for coding agents live exclusively in [`.agents/rules/`](../.agents/rules/) (and render into `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`).
- These two domains must never be merged or confused; `cartridges/` remains untouched by repository governance changes.
