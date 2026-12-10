# Open Questions (`[OPEN]`)

> **Status:** Active decision backlog as of `2026-12-10` (Plan Section 9).  
> Questions marked `[OPEN]` require explicit validation or sign-off by the project owner before their target phase completes.

## 1. Active Open Questions

### `E2` — Static Frontend Build Path: Next.js Static Export vs. Vite + React SPA (`[OPEN FOR P2b · SQLITE/MIGRATION BASELINE IN ADR-020]`)
- **Context:** `ADR-015` (`D8`) embeds the frontend as static files via `go:embed`. Today `apps/core-web/src/app/page.tsx` is a client component (`"use client"`), while `/api/*` routes move to Go. *(Note: the pure-Go SQLite driver `modernc.org/sqlite`, WAL pool pragmas, and forward-only schema migration runner for `cmd/synapse` are decided and implemented in [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md) as part of `P2a`.)*
- **Options:** (1) Next.js `output: "export"` with client-only components (lowest churn on existing components); (2) Vite + React SPA build (used by comparable embedded Go UIs such as `Bifrost`).
- **Recommendation (from plan):** Run a short time-boxed spike in `P2b`; prefer Option 1 if Next.js static export builds cleanly without server features, otherwise switch to Option 2.
- **Target Phase:** `P2b`
- **Status:** `[OPEN]` *(Go Core SQLite & forward-only migrations resolved in [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md); static SPA export spike scheduled for `P2b`)*

### `E4` — Optional HA Failover Mode and Edge Single Point of Failure (`[OPEN]`)
- **Context:** Optional active/passive HA (`P8`) runs a passive Synapse Core on a second fleet host with a PostgreSQL replica, while reverse proxy, DNS filter, mesh VPN, and quorum services currently sit on a single edge host (`R4`).
- **Options:** (1) Manual operator-triggered failover vs. automatic healthcheck-driven failover; (2) single edge host vs. adding a second redundant edge node.
- **Recommendation (from plan):** None stated; decide based on operational complexity vs. downtime tolerance.
- **Target Phase:** `P8`
- **Status:** `[OPEN]`

### `E7` — Customer License / Hosted Instance EULA (`[OPEN]`)
- **Context:** Each customer gets a dedicated hosted single-tenant server and Synapse instance (`ADR-008`); the repository currently carries the `Synapse Source-Available Non-Commercial License`. The project owner is the copyright holder and can license customer instances freely.
- **Options:** Draft a concise commercial customer EULA / hosted-instance license agreement defining permitted use, support boundaries, and update channels.
- **Recommendation (from plan):** Define lightweight customer EULA before onboarding commercial pilot customers.
- **Target Phase:** `P10`
- **Status:** `[OPEN]`

### `E9` — Optional Cross-Customer Read-Only Status Panel (`[OPEN]`)
- **Context:** Customer instances are strictly isolated (`ADR-008`), each carrying its own `tenant_id`. The project owner may want a central health overview across all managed customer instances (status/version heartbeats only, zero customer secrets or payload data).
- **Options:** (1) Build a minimal read-only central status panel; (2) omit and monitor instances individually or via existing alerting.
- **Recommendation (from plan):** Optional enhancement; defer until customer rollout.
- **Target Phase:** `P10`
- **Status:** `[OPEN]`

### `E12` — Embedded Chat UI Component Base (`[OPEN]`)
- **Context:** `ADR-009` (`D2`, `N6`) prohibits copying Open WebUI code and requires building the embedded `ai` chat UI strictly from own code or permissive `MIT` / `Apache-2.0` components recorded in `THIRD_PARTY_NOTICES`.
- **Options:** (1) Adopt `assistant-ui` (`MIT`) or `LibreChat`/`vercel/chatbot` (`MIT`/`Apache-2.0`) primitives after license verification; (2) build lightweight custom React chat components directly on existing Synapse UI primitives.
- **Recommendation (from plan):** Perform explicit license check before reusing any third-party file and record notices in `THIRD_PARTY_NOTICES`.
- **Target Phase:** `P5`
- **Status:** `[OPEN]`

### `E16` — Replacement Gate Durations (`[OPEN]`)
- **Context:** The Replacement Gate ([`ROADMAP.md`](./ROADMAP.md)) estimates at least 14 days of parallel shadow operation followed by 30 days of keeping the retired service stopped-but-ready with a snapshot.
- **Options:** Confirm `14` days parallel + `30` days warm standby as standard defaults, and define a longer mandatory parallel window for security-critical `panic` (`P6`).
- **Recommendation (from plan):** Use `14d` / `30d` as baseline estimate, extending the parallel window for `panic`.
- **Target Phase:** `P3` (before first tool retirement; `panic` duration before `P6`)
- **Status:** `[OPEN]`

### `E19` — Authentication Model for the Gateway Control API and the Core-Web API (`[GO CORE DECIDED & IMPLEMENTED IN P2a (ADR-022) — P2b STRANGLER SWITCH-OVER OPEN]`)
- **Context:** The `P1b` `insecure-defaults` security review (`R15`, `R16`, `R17`, `R19`, `R24`) identified unauthenticated `core-gateway` control/RPC routes on `:8081`, default-disabled `core-web` authentication without central `/api/*` middleware, unauthenticated `POST /api/auth` (`configure`), and the `body.internal_ui_test` bypass in `POST /api/mcp`.
- **`P1c` (`v2.5.1`) Runtime Hardening (Implemented):**
  1. **Split Enrollment vs. Authenticated Control Plane (`core-gateway`):** Public `:8081` (`SYNAPSE_ENROLL_HTTP_ADDR`) serves exclusively node-enrollment routes (`/healthz`, `/install.sh`, `/dl/*`, `/api/v1/bootstrap/csr`, plus token-gated `/metrics`; all other paths `404`), while all Control/RPC & `/preview/*` routes bind to `127.0.0.1:8082` (`SYNAPSE_GATEWAY_HTTP_ADDR`, or an `internal: true` Docker network) and require `SYNAPSE_INTERNAL_TOKEN` (`0600` `.synapse-internal.token`, constant-time SHA-256 comparison), with wildcard CORS removed.
  2. **Default-On WebUI Auth & First-Start Setup Token (`core-web`):** Authentication is enabled by default (`enabled: true`) with a one-time `0600` `.synapse-setup.token` file, `12 h` `HttpOnly; SameSite=Strict` sessions, admin-only `configure`, central Next.js `src/middleware.ts` across `/api/*`, and closed debug/metrics defaults.
- **`P2a` Go Core Auth Decision & Implementation ([`ADR-022`](./adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md)):**
  - `cmd/synapse` (`internal/auth`, `internal/vault`, `internal/audit`, `internal/api`) implements the final Go authentication schema: `Argon2id` (`m=65536`, `t=3`, `p=4`), one-time `0600` `.synapse-setup.token` bootstrap (`403` on replay), `12 h` `__Host-synapse_session` cookies (`HttpOnly`, `Secure`, `SameSite=Lax`, `SHA-256` hashed in SQLite), Vault-HMAC `X-CSRF-Token` enforcement, Vault-encrypted RFC 6238 TOTP + 8 single-use recovery codes, sliding-window login rate limiting, and `admin`/`operator` RBAC (`/api/v2/auth/*`, `/api/v2/audit`, `/api/v2/nodes`).
- **Remaining Scope for `P2b` (`[OPEN]`):** Wire the Go-to-Next.js Strangler Stage 1 reverse proxy (`ADR-016`) so `cmd/synapse` fronts `core-web`, retiring transitional `.synapse-auth.json` password/session handling on the TypeScript side.
- **Target Phase:** `P2b`
- **Status:** `[PARTIALLY RESOLVED -> ADR-022]` *(Go Core side complete in `P2a`; Strangler Stage 1 proxy switch-over scheduled for `P2b`)*

*(Note: Whether the planned `notify` directory stub is permanently folded into `alerts` is also tracked as `[OPEN]` for `P4`; see [`../modules/notify/README.md`](../modules/notify/README.md).)*

## 2. Resolved Questions

- **`E1`** (confirm SQLite default + embedded frontend) — resolved → [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md), [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md)
- **`E3`** (backend migration strategy TS → Go) — resolved → [`ADR-016`](./adr/ADR-016-stepwise-ts-to-go-migration-with-transitional-server.md)
- **`E5`** (whether to embed frontend; split into `D8` + spike `E2`) — resolved → [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md) (build-tool spike tracked in `E2`; SQLite/migration baseline in [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md))
- **`E6`** (external tool tiles) — resolved → [`ADR-012`](./adr/ADR-012-widgets-module-for-external-tools.md), [`ADR-013`](./adr/ADR-013-build-over-buy-principle.md)
- **`E8`** (SQLite vs. PostgreSQL in customer deployments) — resolved → [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md), [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md)
- **`E10`** (Dockge / Dozzle replacement) — resolved → [`TOOL-REPLACEMENT.md`](./TOOL-REPLACEMENT.md) (class `(a)`, replaced after Replacement Gate in `P4` / `P7`)
- **`E14`** (Go toolchain unification version) — resolved → [`ADR-019`](./adr/ADR-019-unify-go-toolchain-on-current-stable.md)
- **`E15`** (confirm class `(c)` boundaries) — resolved → [`ADR-018`](./adr/ADR-018-do-not-build-security-and-storage-cores.md)
- **`E17`** (release binary signing tool: `minisign` `Ed25519`, rollout in `P3`) — resolved → [`ADR-021`](./adr/ADR-021-release-binary-signing-with-minisign.md)
- **`E18`** (built-in HTTPS/ACME vs. reverse proxy) — resolved → [`ADR-017`](./adr/ADR-017-built-in-https-acme-with-optional-reverse-proxy.md)
