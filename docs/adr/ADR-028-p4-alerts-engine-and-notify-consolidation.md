# ADR-028: P4 Stateless Alerts Engine and Permanent Notify Consolidation

- **Status:** Accepted (`Slice 1a` stateless engine; Core persistence, outbox & API follow in `Slice 1b`)
- **Date:** 2026-12-17
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `N4`, `ADR-011`, `ADR-013`, `ADR-026`, `ADR-027`, `docs/contracts/module.v1.md`, `docs/TOOL-REPLACEMENT.md`

## Context

Phase `P4` delivers built-in alerting, escalation, quiet hours, scheduled morning briefings, and outbound notification dispatch (`ntfy`, signed webhooks, and a Go standard-library SMTP client) to replace the legacy alert and morning-briefing scripts (`Class (a)` in `docs/TOOL-REPLACEMENT.md`). Planning left one boundary decision open across `docs/ROADMAP.md`, `modules/alerts/README.md`, and `modules/notify/README.md`: whether `notify` should run as a separate `module.v1` process or merge permanently into `alerts`. In addition, `N4`, `ADR-026`, and `ADR-027` forbid cross-module Go imports and direct SQLite or Vault access from `module.v1` processes, requiring clean separation between stateless evaluation/delivery logic and Core-owned persistence and secret resolution.

## Decision

1. **Permanent consolidation of `notify` into `modules/alerts`:** `notify` merges permanently into `modules/alerts`. No separate `modules/notify` binary entrypoint, Unix socket, supervisor slot, or `notify_*` table namespace will be built; `modules/notify/README.md` remains solely as an archival pointer documenting this consolidation. Keeping rule evaluation, morning-briefing formatting, and outbound channel adapters in one isolated `module.v1` child process avoids extra IPC/outbox hops (`alerts -> Core -> notify`) while preserving process-level crash and timeout containment around outbound HTTP and SMTP calls.
2. **Stateless `module.v1` engine (`P4 Slice 1a`):** `modules/alerts` (`ModuleName = "alerts"`, `ModuleVersion = "0.1.0"`, `rights: []`) is a pure stateless `module.v1` engine whose imports are restricted strictly to the Go standard library, `internal/modulecontract`, and `internal/probeguard` (`0` cross-module imports, `0` SQLite imports, `0` Vault imports, `0` new external Go dependencies). All endpoints enforce `X-Synapse-Module-Token`, `1 MiB` request body caps, and strict JSON decoding (`DisallowUnknownFields`):
   - `GET /healthz` and `GET /manifest` (`module.v1` compliance over `0600` Unix domain sockets and `127.0.0.1` loopback HTTP).
   - `POST /v1/evaluate`: deterministically evaluates incoming domain events against ordered rules, UTC quiet-hours windows (including overnight wrap such as `22:00`–`07:00` and severity bypasses such as `["critical"]`), active silence windows (`starts_at <= now < ends_at` + matcher), unacknowledged escalation steps (`escalate_after_s`), and deterministic deduplication keys (`<rule_id>:<event_type>:<entity_id>`).
   - `POST /v1/briefing`: deterministically formats a clean-room plain-text and structured morning briefing (`subject`, `text_body`, `severity` in `ok|warning|critical`, and `SHA-256` `content_hash`) rejecting and omitting raw target URLs, IP literals, and secrets.
   - `POST /v1/deliver`: dispatches outbound notifications over `ntfy`, `webhook`, or `smtp` using per-call credentials supplied by Core without storing, logging, or echoing them.
3. **Core-mediated persistence, outbox & Vault ownership (`P4 Slice 1b`):** Go Core (`internal/alertsvc` plus forward-only SQLite migration `0007` creating `alert_rules`, `alert_silences`, `alert_incidents`, `alert_deliveries`, and `alert_briefings`) owns all SQLite state, durable outbox consumption (`health.check.down`, `health.check.recovered`, `health.cert.expiring`, `health.node.anomaly`, `backup.run.failed`, `security.intrusion.detected`, `panic.lockdown.triggered`), deduplication/acknowledgement tracking, Vault secret lookup for channel credentials, and `SHA-256` hash-chained audit records.
4. **Outbound SSRF, TLS, signing & CRLF guardrails:** `ntfy` and `webhook` deliveries validate target URLs and resolved IPs through `internal/probeguard` (including dial-time `ControlCheck` against DNS rebinding), disable HTTP redirects, and clamp per-call timeouts to `1000–10000 ms`. Webhook deliveries emit `X-Synapse-Signature-256: sha256=<hex>` (`HMAC-SHA256` over the JSON payload) when `signing_secret` is supplied. Built-in `net/smtp` dispatch enforces `crypto/tls` (`MinVersion: tls.VersionTLS12`) with strict server hostname verification (`STARTTLS` or implicit TLS) and rejects `\r`, `\n`, or ASCII control characters in `from`, `to`, and `subject`. Delivery responses return only a fixed `error_class` enum (`""`, `"invalid_target"`, `"blocked_address"`, `"timeout"`, `"dns"`, `"tls"`, `"http_error"`, `"smtp_error"`) — never raw errors, secrets, or response bodies.
5. **External relays & Replacement Gate:** External `ntfy` push relays and host `Postfix` mail relays remain external (`Class (b)`). Default `--modules` stays `echo` in `Slice 1a`; `apps/core-web` `/api/alerts`, read-only `GET /api/v2/alerts` (`P3c`), and the legacy alert and morning-briefing scripts continue running unchanged until `Slice 1b`/Stage 3 and the 6-step `P4` Replacement Gate complete.

## Consequences

- `Slice 1a` lands an offline-testable, SSRF- and injection-hardened `modules/alerts` engine (`36` first-party Go packages total) without touching Core persistence, CLI defaults, or taboo paths.
- `Slice 1b` wires SQLite migration `0007`, `internal/alertsvc`, opt-in CLI/supervisor registration, and mutating `/api/v2/alerts*` routes onto this engine contract.
- Eliminating a separate `modules/notify` process saves one child process, socket, circuit breaker, and event-outbox hop per alert without coupling transport failures into Core's address space.

## Alternatives Considered

- **Separate `modules/notify` `module.v1` process:** Rejected; adds a second supervised subprocess, extra outbox latency on critical/panic alerts, and duplicate channel tables without adding security isolation beyond `modules/alerts`.
- **Direct Vault or SQLite access inside `modules/alerts`:** Rejected; violates `N4`, `ADR-020` single-writer SQLite ownership, and `ADR-026`/`ADR-027` stateless module isolation.
- **Third-party Go mail or webhook libraries:** Rejected; Go's standard library (`net/http`, `net/smtp`, `crypto/tls`, `crypto/hmac`) covers all required protocols with zero supply-chain expansion.
