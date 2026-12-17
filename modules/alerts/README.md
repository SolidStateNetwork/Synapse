# Module: `alerts`

- **Status:** `IMPLEMENTED (P4 Slice 1a stateless engine + Slice 1b Core 0007 persistence & internal/alertsvc; CLI opt-in & mutating API follow in Slice 1c)`
- **Phase:** `P4` (Read-only `/api/v2/alerts` in `P3c`/Stage 2; stateless `modules/alerts` engine + `notify` consolidation in `P4 Slice 1a` per [`ADR-028`](../../docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md); Core `0007` persistence & `internal/alertsvc` in `P4 Slice 1b`; CLI/supervisor opt-in, mutating `/api/v2/alerts/*` API & Replacement Gate in `P4 Slice 1c`/Stage 3)
- **Replaces / Integrates:** Class `(a)` — replaces legacy alert and morning-briefing scripts (after the `P4` Replacement Gate) and embeds a Go standard-library `net/smtp` client; Class `(b)` — dispatches mobile push via external `ntfy` and optional host mail relay ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)). Permanently absorbs [`notify`](../notify/README.md) (`ADR-028`).

## Purpose

Stateless [`module.v1`](../../docs/contracts/module.v1.md) evaluation, morning-briefing formatting, and outbound notification dispatch engine (`rights: []`, imports restricted to Go stdlib, `internal/modulecontract`, and `internal/probeguard`). Evaluates alert rules, deduplication keys, escalation chains, UTC quiet hours (with overnight wrap and severity bypass), and active silences; renders clean-room morning briefings (`SHA-256` `content_hash`, zero raw URLs, IPs, or secrets); and dispatches SSRF-guarded `ntfy`, `HMAC-SHA256` signed webhooks, and TLS 1.2+ CRLF-guarded SMTP notifications using per-call credentials supplied by Core without persisting or echoing secrets.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) (`ModuleName = "alerts"`, `ModuleVersion = "0.1.0"`, `rights: []`, `X-Synapse-Module-Token`, `1 MiB` request body limit, `DisallowUnknownFields`):

- `GET /healthz` and `GET /manifest` (verified over `0600` Unix domain sockets and `127.0.0.1` loopback HTTP).
- `POST /v1/evaluate` — Deterministic rule, quiet-hours, silence, escalation, and `<rule_id>:<event_type>:<entity_id>` deduplication evaluation.
- `POST /v1/briefing` — Clean-room plain-text + structured morning briefing formatter (`subject`, `text_body`, `severity`, `content_hash`).
- `POST /v1/deliver` — Outbound `ntfy`, `HMAC-SHA256` signed `webhook`, and `net/smtp` (`MinVersion: tls.VersionTLS12`, `STARTTLS` or implicit TLS) dispatcher returning sanitized `error_class` enums.

## Data / Events (Core-Owned in `P4 Slice 1b`, `ADR-028`)

- **Core Tables (`Slice 1b` migration `0007_p4_alerts.sql`):** `alert_rules` (`200`-rule cap), `alert_silences` (`100`-active-silence cap), `alert_incidents` (partial unique active `dedup_key` index), `alert_deliveries` (secret-free status/code/`error_class` rows; channel credentials encrypted via Vault scope `"alerts"`, purpose `"module:alerts:channels"`), `alert_briefings`.
- **Outbox Events (`Slice 1b` `internal/alertsvc`):** Consumes `health.check.down`, `health.check.recovered`, `health.cert.expiring`, `health.node.anomaly`, `backup.run.failed`, `security.intrusion.detected`, `panic.lockdown.triggered`; emits `alerts.incident.opened`, `alerts.incident.resolved`, `alerts.notification.queued` via transactional `Store.CommitAlertTransition` + `Outbox.PublishTx` (`alerts:<dedup_key>:<action>:<unix_ts>`).

## Non-Goals

- Does not access SQLite or Vault directly (`N4`, `ADR-026`–`ADR-028`), and does not run an inbound mail server or custom mobile push broker (`ntfy` and host `Postfix` stay external).
