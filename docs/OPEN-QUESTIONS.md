# Open Questions (`[OPEN]`)

> **Status:** Active decision backlog as of `2026-12-10` (Plan Section 9).  
> Questions marked `[OPEN]` require explicit validation or sign-off by the project owner before their target phase completes.

## 1. Active Open Questions

### `E2` — Static Frontend Build Path: Next.js Static Export vs. Vite + React SPA (`[OPEN]`)
- **Context:** `ADR-015` (`D8`) embeds the frontend as static files via `go:embed`. Today `apps/core-web/src/app/page.tsx` is a client component (`"use client"`), while `/api/*` routes move to Go.
- **Options:** (1) Next.js `output: "export"` with client-only components (lowest churn on existing components); (2) Vite + React SPA build (used by comparable embedded Go UIs such as `Bifrost`).
- **Recommendation (from plan):** Run a short time-boxed spike; prefer Option 1 if Next.js static export builds cleanly without server features, otherwise switch to Option 2.
- **Target Phase:** `P2`
- **Status:** `[OPEN]`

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

### `E14` — Go Toolchain Unification Version (`[OPEN]`)
- **Context:** Today `go.work`, `go.mod`, and Dockerfiles specify Go `1.23.0` (`golang:1.23-alpine`), while GitHub Actions (`ci.yml`, `release.yml`) run Go `1.24`. Meanwhile, an evaluated optional library (`github.com/maximhq/bifrost/core`) declares `go 1.27.4` (`R13`).
- **Options:** (1) Unify modules, Dockerfiles, and CI on Go `1.24` (or current stable Go toolchain) and keep `Bifrost` strictly as an external out-of-process add-on; (2) jump to a much newer Go toolchain (`>= 1.27.4`) only if embedding `bifrost/core` is ever required.
- **Recommendation (from plan):** Unify the repo's Go version in `P1b` and raise further only on proven need (`R13`).
- **Target Phase:** `P1b`
- **Status:** `[OPEN]`

### `E16` — Replacement Gate Durations (`[OPEN]`)
- **Context:** The Replacement Gate ([`ROADMAP.md`](./ROADMAP.md)) estimates at least 14 days of parallel shadow operation followed by 30 days of keeping the retired service stopped-but-ready with a snapshot.
- **Options:** Confirm `14` days parallel + `30` days warm standby as standard defaults, and define a longer mandatory parallel window for security-critical `panic` (`P6`).
- **Recommendation (from plan):** Use `14d` / `30d` as baseline estimate, extending the parallel window for `panic`.
- **Target Phase:** `P3` (before first tool retirement; `panic` duration before `P6`)
- **Status:** `[OPEN]`

### `E17` — Release Binary Signing Tool (`[OPEN]`)
- **Context:** `synapse install` and `synapse update` verify cryptographic signatures on downloaded release binaries (`Z8`).
- **Options:** (1) `cosign` (`Apache-2.0`, Sigstore ecosystem); (2) `minisign` (`ISC`, minimal static public-key verification, trivial to verify in pure Go).
- **Recommendation (from plan):** Both exist and are permissively licensed; pick one before `P2` release pipeline work.
- **Target Phase:** `P2`
- **Status:** `[OPEN]`

*(Note: Whether the planned `notify` directory stub is permanently folded into `alerts` is also tracked as `[OPEN]` for `P4`; see [`../modules/notify/README.md`](../modules/notify/README.md).)*

## 2. Resolved Questions

- **`E1`** (confirm SQLite default + embedded frontend) — resolved → [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md), [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md)
- **`E3`** (backend migration strategy TS → Go) — resolved → [`ADR-016`](./adr/ADR-016-stepwise-ts-to-go-migration-with-transitional-server.md)
- **`E5`** (whether to embed frontend; split into `D8` + spike `E2`) — resolved → [`ADR-015`](./adr/ADR-015-static-embedded-frontend.md) (build-tool spike tracked in `E2`)
- **`E6`** (external tool tiles) — resolved → [`ADR-012`](./adr/ADR-012-widgets-module-for-external-tools.md), [`ADR-013`](./adr/ADR-013-build-over-buy-principle.md)
- **`E8`** (SQLite vs. PostgreSQL in customer deployments) — resolved → [`ADR-011`](./adr/ADR-011-sqlite-default-postgres-optional-and-outbox-bus.md)
- **`E10`** (Dockge / Dozzle replacement) — resolved → [`TOOL-REPLACEMENT.md`](./TOOL-REPLACEMENT.md) (class `(a)`, replaced after Replacement Gate in `P4` / `P7`)
- **`E15`** (confirm class `(c)` boundaries) — resolved → [`ADR-018`](./adr/ADR-018-do-not-build-security-and-storage-cores.md)
- **`E18`** (built-in HTTPS/ACME vs. reverse proxy) — resolved → [`ADR-017`](./adr/ADR-017-built-in-https-acme-with-optional-reverse-proxy.md)
