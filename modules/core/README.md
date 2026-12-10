# Module: `core`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P2` (Foundation & TS-to-Go Stage 1; today split across `apps/core-gateway` and `apps/core-web`)
- **Replaces / Consolidates:** Absorbs the current `apps/core-gateway` mTLS hub/PKI and the core platform layers of `apps/core-web` into the single `synapse` Go binary (`Z8`, `ADR-010`, `ADR-014`).

## Purpose

Acts as the single-binary host runtime: manages the `Store` interface (pure-Go SQLite default, PostgreSQL optional), SQL migrations, in-process event bus + `events` outbox, `jobs` table, `module.v1` child-process supervisor (with timeouts, circuit breakers, and feature flags), login/RBAC/sessions, `tenant_id`, SHA-256 hash-chained audit trail, `AES-256-GCM` Vault, embedded static SPA (`go:embed`), built-in HTTPS/ACME (`ADR-017`), outbound-only `axon` mTLS 1.3 + Yamux hub, and transitional `/api/*` proxy during `P2`–`P7`.

## Contract

Hosts and enforces [`module.v1`](../../docs/contracts/module.v1.md) (`N` and `N-1`), exposing its own `/healthz` and version while supervising all sibling modules over local sockets/loopback.

## Data / Events

- **Tables:** `tenants`, `users`, `sessions`, `projects`, `secrets_vault`, `audit_chain`, `nodes_pki`, `crl`, `events` (outbox + consumer offsets), `jobs`, `module_flags`.
- **Events:** `core.node.connected`, `core.node.evicted`, `core.module.degraded`, `core.audit.appended`, `core.checkpoint.created`.

## Non-Goals

- Never loads Go `plugin` `.so` libraries in-process (`N4`), never depends on Docker/Postgres/NATS/Python/Node to boot (`N7`), and never acts as a general reverse proxy for external apps (`ADR-017`).
