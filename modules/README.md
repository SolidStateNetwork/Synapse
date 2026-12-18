# Planned Modules Index (`modules/`)

> **Note:** Functional modules (`P3`–`P8`) remain documentation stubs until their target phases; `P2b` delivers the reference contract verification module [`echo`](./echo/README.md) (`synapse module echo`) supervised by `internal/modules`, and `P3a` delivers the opt-in shadow modules [`widgets`](./widgets/README.md) and [`status`](./status/README.md) (`--modules echo,widgets,status`, [`ADR-026`](../docs/adr/ADR-026-p3a-widgets-status-shadow-modules.md)). Today's running `v2.5.1` stack continues operating unchanged in `apps/core-gateway`, `apps/core-web`, `agents/axon`, and `proto`.

Every functional module below follows the [`module.v1`](../docs/contracts/module.v1.md) contract (isolated child process or container, dedicated `/healthz` and `/manifest`, timeouts + circuit breaker in `core`, Section 8 Vault subkey isolation, zero cross-module Go imports).

| Module | Class | Phase | Status | Summary |
| :--- | :---: | :---: | :--- | :--- |
| [`echo`](./echo/README.md) | Reference (`module.v1`) | `P2b` | `IMPLEMENTED` | Minimal `module.v1` contract probe (`/manifest`, `/healthz`, idempotent `/v1/events`, `/v1/echo`) |
| [`core`](./core/README.md) | Core host | `P2` | `PLANNED, no code in this directory` | `Store` (SQLite/Postgres), bus + outbox, jobs, `module.v1` supervisor, auth/RBAC, `tenant_id`, audit chain, Vault, embedded UI, HTTPS/ACME, `axon` mTLS hub |
| [`widgets`](./widgets/README.md) | Permanent (`D5`) | `P3` | `IMPLEMENTED (P3a, shadow mode)` | Configurable external tool link tiles + server-side reachability pings (no credentials, no iframes); opt-in via `--modules` |
| [`status`](./status/README.md) | `(a)` | `P3` | `IMPLEMENTED (P3a, shadow mode)` | Sanitized status pages preview (authenticated, `"mode":"shadow"`); legacy public-status exporter stays until the Replacement Gate; opt-in via `--modules` |
| [`health`](./health/README.md) | `(a)` | `P3` | `IMPLEMENTED (P3b, shadow mode)` | Stateless HTTP/TCP/TLS probes with Core persistence, authenticated shadow API/export, CLI dispatch and opt-in supervisor lifecycle; ICMP excluded |
| [`logs`](./logs/README.md) | `(a)` / `(b)` | `P4` | `IMPLEMENTED (P4 Slice 2a–2c, opt-in)` | Stateless read-only `journald`, Docker & symlink-jailed workspace log query, two-layer secret-scrubbing & `logs.error_burst.detected` engine with Core `0008` persistence, `internal/logsvc`, opt-in CLI/supervisor, `/api/v2/logs/*` shadow API & bilingual embedded UI (`ADR-029`) |
| [`alerts`](./alerts/README.md) | `(a)` | `P4` | `IMPLEMENTED (P4 Slice 1a–1d, opt-in)` | Stateless rule/quiet-hours/silence/escalation evaluator, clean-room morning briefing formatter & `ntfy`/signed-webhook/SMTP dispatcher with Core `0007` persistence, opt-in CLI/supervisor, `/api/v2/alerts/*` shadow API & bilingual embedded UI (`ADR-028`) |
| [`notify`](./notify/README.md) | `(a)` / `(b)` | `P4` | `MERGED INTO alerts (ADR-028)` | Archival directory stub; outbound delivery channels merged permanently into [`alerts`](./alerts/README.md) per [`ADR-028`](../docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md) |
| [`ai`](./ai/README.md) | `(a)` | `P5` | `IMPLEMENTED (P5 Slice 1a, stateless engine)` | Stateless `module.v1` Go AI provider layer (`openai_compat` + `anthropic`), fallback chains, two-way secret scrubbing & read-only `/v1/triage` sentinel (`ADR-030`); `0009` persistence, `internal/aisvc`, 42-tool Go MCP & embedded SPA chat follow in `Slice 1b`–`3` |
| [`backup`](./backup/README.md) | `(a)` + `(c)` adapter | `P6` | `PLANNED, no code in this directory` | Backup schedules, PBS verification, restore drills, and encrypted offsite sync (PBS engine stays) |
| [`panic`](./panic/README.md) | `(a)` | `P6` | `PLANNED, no code in this directory` | TOTP-protected DEFCON/lockdown operating without core UI or AI + local no-core break-glass path |
| [`stacks`](./stacks/README.md) | `(a)` | `P7` | `PLANNED, no code in this directory` | High-privilege Docker Compose management when Docker is installed (replaces Dockge) |
| [`deploy`](./deploy/README.md) | `(a)` | `P7` | `PLANNED, no code in this directory` | Canary & rollback application deployment workflows replacing legacy deploy CLIs |
| [`edge`](./edge/README.md) | `(c)` adapter + `(a)` | `P7` | `PLANNED, no code in this directory` | Control/visibility adapters for reverse-proxy routes, mesh VPN, DNS filter, DNS API, and certificate expiry |
| [`security`](./security/README.md) | `(c)` adapter + `(a)` | `P7` | `PLANNED, no code in this directory` | IPS (`CrowdSec`) LAPI adapter, file-integrity & SSH observer, security audit score, threat blocklists |
| [`archive`](./archive/README.md) | `(a)` | `P8`+ | `PLANNED, no code in this directory` | Long-term telemetry retention and compliance reporting |
