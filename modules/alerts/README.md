# Module: `alerts`

- **Status:** `IMPLEMENTED (P4 Slice 1a stateless engine + Slice 1b Core 0007 persistence & internal/alertsvc + Slice 1c opt-in CLI/supervisor & /api/v2/alerts/* API + Slice 1d bilingual embedded Alerts UI; Replacement Gate open)`
- **Phase:** `P4` (Read-only `/api/v2/alerts` in `P3c`/Stage 2; stateless `modules/alerts` engine + `notify` consolidation in `P4 Slice 1a` per [`ADR-028`](../../docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md); Core `0007` persistence & `internal/alertsvc` in `P4 Slice 1b`; opt-in `synapse module alerts` CLI/supervisor/outbox wiring & authenticated `/api/v2/alerts/*` management API in `P4 Slice 1c`; bilingual embedded **Alerts** UI tab & `180/180` `scripts/ui-check/` matrix in `P4 Slice 1d`; `logs` and `P4` Replacement Gate follow)
- **Replaces / Integrates:** Class `(a)` — replaces legacy alert and morning-briefing scripts (after the `P4` Replacement Gate) and embeds a Go standard-library `net/smtp` client; Class `(b)` — dispatches mobile push via external `ntfy` and optional host mail relay ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)). Permanently absorbs [`notify`](../notify/README.md) (`ADR-028`).

## Purpose

Stateless [`module.v1`](../../docs/contracts/module.v1.md) evaluation, morning-briefing formatting, and outbound notification dispatch engine (`rights: []`, imports restricted to Go stdlib, `internal/modulecontract`, and `internal/probeguard`). Evaluates alert rules, deduplication keys, escalation chains, UTC quiet hours (with overnight wrap and severity bypass), and active silences; renders clean-room morning briefings (`SHA-256` `content_hash`, zero raw URLs, IPs, or secrets); and dispatches SSRF-guarded `ntfy`, `HMAC-SHA256` signed webhooks, and TLS 1.2+ CRLF-guarded SMTP notifications using per-call credentials supplied by Core without persisting or echoing secrets.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) (`ModuleName = "alerts"`, `ModuleVersion = "0.1.0"`, `rights: []`, `X-Synapse-Module-Token`, `1 MiB` request body limit, `DisallowUnknownFields`):

- `GET /healthz` and `GET /manifest` (verified over `0600` Unix domain sockets and `127.0.0.1` loopback HTTP).
- `POST /v1/evaluate` — Deterministic rule, quiet-hours, silence, escalation, and `<rule_id>:<event_type>:<entity_id>` deduplication evaluation.
- `POST /v1/briefing` — Clean-room plain-text + structured morning briefing formatter (`subject`, `text_body`, `severity`, `content_hash`).
- `POST /v1/deliver` — Outbound `ntfy`, `HMAC-SHA256` signed `webhook`, and `net/smtp` (`MinVersion: tls.VersionTLS12`, `STARTTLS` or implicit TLS) dispatcher returning sanitized `error_class` enums.

## Data, Events, Authenticated Core API & Embedded UI (`P4 Slice 1b–1d`, `ADR-028`)

- **Core Tables (`Slice 1b` migration `0007_p4_alerts.sql`):** `alert_rules` (`200`-rule cap), `alert_silences` (`100`-active-silence cap), `alert_incidents` (partial unique active `dedup_key` index), `alert_deliveries` (secret-free status/code/`error_class` rows; channel credentials encrypted via Vault scope `"alerts"`, purpose `"module:alerts:channels"`), `alert_briefings`.
- **Outbox Events & Opt-In Supervision (`Slice 1b–1c` `internal/alertsvc` + `cmd/synapse`):** Opt-in via `--modules ...,alerts` (`SYNAPSE_ENABLED_MODULES`; default `--modules` stays `echo`), dispatching `synapse module alerts` (`AllowedRights: []`) and registering durable outbox consumer `"module:alerts"` (`ConsumeEnvelope`). Consumes `health.check.down`, `health.check.recovered`, `health.cert.expiring`, `health.node.anomaly`, `backup.run.failed`, `security.intrusion.detected`, `panic.lockdown.triggered` (ignoring self-emitted `alerts.*` topics); emits `alerts.incident.opened`, `alerts.incident.resolved`, `alerts.notification.queued` via transactional `Store.CommitAlertTransition` + `Outbox.PublishTx` (`alerts:<dedup_key>:<action>:<unix_ts>`).
- **Core HTTP Routes (`Slice 1c` `internal/api/handlers_alerts_{manage,channels}.go`):** Preserves `P3c` read-only `GET /api/v2/alerts` (`405` on `POST /api/v2/alerts`) unchanged and exposes authenticated `"mode": "shadow"` subroutes under `/api/v2/alerts/*` (`rules`, `rules/<id>`, `silences`, `silences/<id>`, secret-free `channels` & `channels/<ntfy|webhook|smtp>`, `incidents`, `incidents/<id>/ack`, `deliveries`, and `briefings`; SQLite reads/CRUD work offline with `module_available: false` while `POST /api/v2/alerts/briefings` fails closed with `503` when `alerts` is disabled).
- **Embedded Bilingual UI (`Slice 1d` `ui/src/components/{AlertsViews,AlertsForms}.tsx`):** Shadow-mode `Alerts` tab (`de`/`en`, informal `"du"`) exposing incidents (with `Acknowledge` for `admin` & `operator`), rules, silences, write-only channel status cards, delivery outcomes, and clean-room morning briefings, plus `admin`-only rule/silence CRUD, write-only `ntfy`/`webhook`/`smtp` Vault secret forms, `ConfirmModal` delete gating, and `Generate Briefing`.

## Non-Goals

- Does not access SQLite or Vault directly (`N4`, `ADR-026`–`ADR-028`), and does not run an inbound mail server or custom mobile push broker (`ntfy` and host `Postfix` stay external).
