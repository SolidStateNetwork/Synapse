# ADR-024: Strangler Stage 1 Front-Door Proxy, Signed Session Bridge, and Built-In TLS/ACME

- **Status:** Accepted
- **Date:** 2026-12-11
- **Deciders:** the project owner
- **Plan Reference:** `D9`, `D10`, `E19`, `R14`, `ADR-010`, `ADR-016`, `ADR-017`, `ADR-022`

## Context

In `P2a`/`P2b`, `cmd/synapse` ran in parallel on `127.0.0.1:8090` while `apps/core-web` (`:3000`) and `apps/core-gateway` (`:8081` enrollment, `127.0.0.1:8082` control) terminated their own HTTP and session state. Strangler Stage 1 (`P2c`) places `cmd/synapse` in front of optional `core-web` and `core-gateway` `:8081` without breaking standalone single-binary mode (`ADR-010`) or modifying gateway code.

## Decision

1. **Routing Table (`internal/frontdoor`):** Without `--legacy-web-url`, `cmd/synapse` behaves identically to `P2b` (embedded SPA at `/`, `/healthz`, `/api/v2/*`). When `--legacy-web-url` is configured:
   - `/healthz` and `/api/v2/*` → handled directly by Go Core (strict Go CSP).
   - `/core/` (with `/core` redirecting to `/core/`) → embedded Go SPA (`ui/`, `http.StripPrefix`).
   - `/api/auth` → answered by Go Core (`GET` emits `core-web`-compatible `enabled`, `setup_required`, `authenticated`, `role`, `has_admin_password`, `has_totp_pin`, `csrf_token`; `POST` returns `409 Conflict` pointing to `/core/`).
   - `/` (unauthenticated `GET`/`HEAD` with `Accept: text/html`) → `302` redirect to `/core/`; authenticated `/` and `/_next/*` + other pages → proxied to Next.js without Go's `default-src 'none'` CSP.
   - `/api/health` → proxied publicly to Next.js; `/api/v1/bootstrap/csr`, `/install.sh`, and `/dl/*` (exact single-segment allowlist) → proxied unauthenticated to `core-gateway` (`--gateway-enroll-url`, `:8081`) after stripping sensitive caller headers (`Authorization`, `Proxy-Authorization`, `Cookie`, `X-CSRF-Token`, `X-Synapse-Internal-Token`, `X-Synapse-Metrics-Token`, `X-Synapse-FD-*`, `X-Synapse-Module-Token`).
   - All other `/api/*` → Go validates `__Host-synapse_session` (`401` JSON on failure) plus `Origin` and `X-CSRF-Token` on mutating methods (`403` JSON), strips client `X-Synapse-FD-*` headers and `__Host-synapse_session`, and forwards to Next.js (`WebSocket`/Upgrade preserved). Default Front-Door and internal control HTTP transports set `Proxy: nil` (ignoring `HTTP_PROXY`).
2. **Signed Front-Door Session Headers:** Go signs `User|Role|Ts|Method|Path` via `HMAC-SHA256` under a 32-byte `HKDF-SHA256` subkey (`salt="synapse-frontdoor-hkdf-v1"`, `info="synapse-frontdoor-hmac-sha256"`) derived read-only from `<data-dir>/.synapse-internal.token` (`0600`; missing file fails startup when upstream is set), emitting `X-Synapse-FD-{User,Role,Ts,Sig}` (`±60 s` window). Next.js `src/middleware.ts` checks this signature in constant time only when `SYNAPSE_FRONT_DOOR=1` (default off).
3. **TLS/ACME & Non-Loopback Guard (`R14`):** Support `--tls-mode off|file|acme` (`TLS >= 1.2`, strict timeouts, HSTS on TLS, `X-Content-Type-Options: nosniff`, stripped `Server` header). `file` reloads cert/key on `SIGHUP`; `acme` uses `golang.org/x/crypto/acme` directly (same pinned `x/crypto` module without `autocert`'s unpinned `golang.org/x/net/idna` dependency, keeping `go.mod`/`go.sum` byte-unchanged) with mandatory `--acme-domain` whitelist, `0700` `<data-dir>/acme` cache, `tls-alpn-01`, and optional `--acme-http-addr` for HTTP-01. Non-loopback `--listen` with `--tls-mode off` refuses startup unless `--insecure-http` is explicitly set.
4. **Shared `SYNAPSE_DATA_DIR` Collision Rules:** `.synapse-internal.token` and `.synapse-master.key` (`0600`) are read-only shared secrets (`internal/frontdoor` never rewrites or chmods them). Go `synapse.db` owns users/sessions, retiring `.synapse-auth.json` when `SYNAPSE_FRONT_DOOR=1`; start `core-web` before `cmd/synapse` (or omit stale `.synapse-auth.json`) so Next's boot hook does not unlink Go's pending `.synapse-setup.token`.
5. **Upstream Outage Behavior:** Unreachable Next.js or Gateway returns `502` JSON (or minimal HTML with `/core/` link for browser navigation) without panicking while Go routes (`/healthz`, `/core/`, `/api/v2/*`, `/api/auth`) stay available.
6. **Stage 1 Project Registry Ownership & Join-Token Delegation (`ADR-016`):** SQLite `projects` (`0003_p2c_projects.sql`) is the single source of truth for `/api/v2/projects` (`id`, `name`, `description`, `source` `native|legacy`), seeded once idempotently and read-only on startup from `<data-dir>/projects/*/State.json`. Multi-action `/api/projects` remains on Next.js during Stage 1, and native `/api/v2/projects` rows intentionally never write `State.json` (no bidirectional Split-Brain). `POST /api/v2/tokens` delegates to `core-gateway` (`127.0.0.1:8082` `/api/v1/tokens`) with read-only `.synapse-internal.token` (`Proxy: nil`, redirects disabled, `"off"`/`"none"` explicitly disabling delegation), returning `502` on gateway failure with zero fallback tokens and never logging or auditing plaintext tokens.

## Consequences

- Operators complete Argon2id/TOTP setup and sign-in once at `/core/` and open `/` without a second login while Next.js remains unchanged when `SYNAPSE_FRONT_DOOR` is unset.
- Legacy Next.js handlers that re-read `.synapse-auth.json` directly outside `middleware.ts` (`/api/debug`, `/api/pty/stream`, `/api/preview/*`, session-mode `/api/mcp`) port in `P3`–`P7` rather than refactoring taboo `lib/auth.ts`.

## Alternatives Considered

- **Forward raw `__Host-synapse_session` cookies and query SQLite from Node.js:** Rejected to avoid coupling Node.js to Go session internals or adding native SQLite bindings in `core-web`.
- **Terminate ACME via an external mandatory proxy (`Caddy`/`Nginx`):** Rejected because standalone hosts require zero extra packages (`Z8`, `ADR-014`).
