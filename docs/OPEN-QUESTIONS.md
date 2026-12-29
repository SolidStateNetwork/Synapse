# Open Questions (`[OPEN]`)

> **Status:** Active decision backlog as of `2026-12-29` (Plan Section 9; updated through Wave 3K / `[BB-145]`).
> Questions marked `[OPEN]` require explicit validation or sign-off by the project owner before their target phase completes.

## 1. Active Open Questions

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

### `E16` — Replacement Gate Durations (`[OPEN]`)

- **Context:** The Replacement Gate ([`ROADMAP.md`](./ROADMAP.md)) estimates at least 14 days of parallel shadow operation followed by 30 days of keeping the retired service stopped-but-ready with a snapshot.
- **Options:** Confirm `14` days parallel + `30` days warm standby as standard defaults, and define a longer mandatory parallel window for security-critical `panic` (`P6`).
- **Recommendation (from plan):** Use `14d` / `30d` as baseline estimate, extending the parallel window for `panic`.
- **Target Phase:** `P3` (before first tool retirement; `panic` duration before `P6`)
- **Status:** `[OPEN]`

### `E19` — Authentication Model for the Gateway Control API and the Core-Web API (`[STAGES 1–6 PORTED IN GO CORE · TRANSITIONAL NEXT.JS RETIREMENT OPEN]`)

- **Context:** The `P1b` `insecure-defaults` security review (`R15`, `R16`, `R17`, `R19`, `R24`) identified unauthenticated `core-gateway` control/RPC routes on `:8081`, default-disabled `core-web` authentication without central `/api/*` middleware, unauthenticated `POST /api/auth` (`configure`), and the `body.internal_ui_test` bypass in `POST /api/mcp`.
- **`P1c` (`v2.5.1`) Runtime Hardening (Implemented):**
  1. **Split Enrollment vs. Authenticated Control Plane (`core-gateway`):** Public `:8081` (`SYNAPSE_ENROLL_HTTP_ADDR`) serves exclusively node-enrollment routes (`/healthz`, `/install.sh`, `/dl/*`, `/api/v1/bootstrap/csr`, plus token-gated `/metrics`; all other paths `404`), while all Control/RPC & `/preview/*` routes bind to `127.0.0.1:8082` (`SYNAPSE_GATEWAY_HTTP_ADDR`, or an `internal: true` Docker network) and require `SYNAPSE_INTERNAL_TOKEN` (`0600` `.synapse-internal.token`, constant-time SHA-256 comparison), with wildcard CORS removed.
  2. **Default-On WebUI Auth & First-Start Setup Token (`core-web`):** Authentication is enabled by default (`enabled: true`) with a one-time `0600` `.synapse-setup.token` file, `12 h` `HttpOnly; SameSite=Strict` sessions, admin-only `configure`, central Next.js `src/middleware.ts` across `/api/*`, and closed debug/metrics defaults.
- **`P2a` Go Core Auth Decision & Implementation ([`ADR-022`](./adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md)):**
  - `cmd/synapse` (`internal/auth`, `internal/vault`, `internal/audit`, `internal/api`) implements the final Go authentication schema: `Argon2id` (`m=65536`, `t=3`, `p=4`), one-time `0600` `.synapse-setup.token` bootstrap (`403` on replay), `12 h` `__Host-synapse_session` cookies (`HttpOnly`, `Secure`, `SameSite=Lax`, `SHA-256` hashed in SQLite), Vault-HMAC `X-CSRF-Token` enforcement, Vault-encrypted RFC 6238 TOTP + 8 single-use recovery codes, sliding-window login rate limiting, and `admin`/`operator` RBAC (`/api/v2/auth/*`, `/api/v2/audit`, `/api/v2/nodes`).
- **`P2c` Strangler Stage 1 Front-Door Switch-Over ([`ADR-024`](./adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md)):**
  - When `--legacy-web-url` on `cmd/synapse` and `SYNAPSE_FRONT_DOOR=1` on `apps/core-web` are enabled, Go Core fronts Next.js, validates `__Host-synapse_session` + `X-CSRF-Token`/same-origin headers, answers `/api/auth` directly for Next.js `AuthGate` compatibility (`302 / -> /core/` when unauthenticated), strips inbound `X-Synapse-FD-*` headers and session cookies, and signs `X-Synapse-FD-{User,Role,Ts,Sig}` (`HMAC-SHA256`, `±60 s` window, key derived via `HKDF-SHA256` from read-only `.synapse-internal.token`) verified by `apps/core-web/src/middleware.ts`.
- **In-Process Embedded Gateway Listeners ([`ADR-042`](./adr/ADR-042-opt-in-embedded-mtls-gateway-listeners-in-single-binary-core.md), Wave 3D):** Opt-in `cmd/synapse --embed-gateway` (`SYNAPSE_EMBED_GATEWAY=1`, default `false`) embeds the strict `R15`-split enrollment HTTP mux, loopback-only control HTTP mux, and mTLS 1.3 + Yamux tunnel listener in-process via `internal/gatewayembed` (**63rd** Go package) while keeping Stage 1 external `core-gateway` mode unchanged by default.
- **Go Core `preview` & `pty/stream` Parity (`Wave 3K`, `[BB-145]`):** Added authenticated `/api/v1/pty/stream` (`GET` SSE + `POST` input) on `internal/gatewayembed` (`control_mux.go`, `pty_stream.go`) and cookie-authenticated `/api/v2/preview/*` (XSS sandbox CSP, header stripping, traversal guards, sanitized `502`/`503`) and `/api/v2/pty/stream` (SSE + secret-free `pty.stream.input` audit) proxies on Go Core (`internal/api/handlers_gateway_streams.go`, wired in `cmd/synapse/main.go`).
- **Remaining Scope (`[OPEN]` — Legacy Retirement & Replacement Gate):** All `6/6` route handlers in `apps/core-web/src/app/api/` directly importing `@/lib/auth` (`auth` -> `/api/v2/auth/*`, `debug` -> `/api/v2/debug`, `metrics` -> `/api/v2/metrics`, `playbooks/webhook` -> HMAC `POST /api/v2/playbooks/webhook` + Stage 6 routes in `P7c` / [`ADR-038`](./adr/ADR-038-p7c-stage6-blueprints-playbooks-update-and-mcp-bridge.md), `preview/[...path]` -> `/api/v2/preview/*`, and `pty/stream` -> `/api/v2/pty/stream`) plus transitive `src/lib/auth.ts` consumers `app/api/mcp` (`POST /api/v2/mcp` + `synapse mcp stdio`) and `app/api/orchestrator` (`/api/v2/ai/*`) now have Go Core `/api/v2/*` counterparts. Retiring transitional `apps/core-web`, `src/lib/auth.ts`, and the duplicated `.mjs` MCP shims still awaits remaining unretired legacy routes, parallel shadow Replacement Gate proof (`E16`), and explicit project owner approval.
- **Target Phase:** `P3`–`P7` _(Stages 1–6 Go Core ports, opt-in embedded gateway `ADR-042`, and `6/6` direct `auth.ts` route counterparts delivered through Wave 3K `[BB-145]`; legacy retirement remains open)_
- **Status:** `[6/6 DIRECT AUTH.TS ROUTES PORTED -> ADR-022, ADR-023, ADR-024, ADR-030, ADR-038, ADR-042 · RETIREMENT OPEN]`

_(Note: The planned `notify` directory stub is permanently consolidated into `modules/alerts` per [`ADR-028`](./adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md); see [`../modules/notify/README.md`](../modules/notify/README.md).)_

## 2. Resolved Questions

- **`E1`** (confirm SQLite default + embedded frontend) — resolved → [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md), [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md)
- **`E2`** (embedded UI frontend stack: Vite + React 19 SPA via Go `embed.FS` with strict zero-inline CSP) — resolved → [`ADR-023`](./adr/ADR-023-embedded-ui-stack-vite-react-spa.md) (SQLite/migration baseline in [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md))
- **`E3`** (backend migration strategy TS → Go) — resolved → [`ADR-016`](./adr/ADR-016-stepwise-ts-to-go-migration-with-transitional-server.md)
- **`E5`** (whether to embed frontend; split into `D8` + spike `E2`) — resolved → [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md), [`ADR-023`](./adr/ADR-023-embedded-ui-stack-vite-react-spa.md)
- **`E6`** (external tool tiles) — resolved → [`ADR-012`](./adr/ADR-012-widgets-module-for-external-tools.md), [`ADR-013`](./adr/ADR-013-build-over-buy-principle.md)
- **`E8`** (SQLite vs. PostgreSQL in customer deployments) — resolved → [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md), [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md)
- **`E10`** (Dockge / Dozzle replacement) — resolved → [`TOOL-REPLACEMENT.md`](./TOOL-REPLACEMENT.md) (class `(a)`, replaced after Replacement Gate in `P4` / `P7`)
- **`E12`** (embedded chat UI component base) — resolved in `P5 Slice 3` (`[BB-086]`) → [`ADR-009`](./adr/ADR-009-built-in-chat-and-permissive-ui-sources.md), [`ADR-030`](./adr/ADR-030-p5-go-ai-provider-module-and-fail-isolated-execution.md): implemented as a 100% first-party React 19 + `--syn-*` embedded chat UI (`ui/src/components/AIChatSection.tsx`) with zero Open WebUI code (`N6`) and zero new third-party dependencies.
- **`E14`** (Go toolchain unification version) — resolved → [`ADR-019`](./adr/ADR-019-unify-go-toolchain-on-current-stable.md)
- **`E15`** (confirm class `(c)` boundaries) — resolved → [`ADR-018`](./adr/ADR-018-do-not-build-security-and-storage-cores.md)
- **`E17`** (release binary signing tool: `minisign` `Ed25519`, rollout in `P3`) — resolved → [`ADR-021`](./adr/ADR-021-release-binary-signing-with-minisign.md)
- **`E18`** (built-in HTTPS/ACME vs. reverse proxy) — resolved → [`ADR-017`](./adr/ADR-017-built-in-https-acme-with-optional-reverse-proxy.md)
