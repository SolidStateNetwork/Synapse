# Module: `alerts`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P4` (Read-only endpoints in `P3`/Stage 2; full rules + delivery + Replacement Gate in `P4`/Stage 3)
- **Replaces / Integrates:** Class `(a)` — replaces legacy alert and morning-briefing scripts and embeds a Go standard-library SMTP client; Class `(b)` — dispatches mobile push via external `ntfy` ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Evaluates alert rules, deduplication, escalation chains, quiet hours, and scheduled daily morning briefings across events from `health`, `logs`, `backup`, `security`, and `panic`, delivering notifications via `ntfy`, built-in SMTP, and signed webhooks (potentially absorbing `notify` permanently in `P4`, `[OPEN]`).

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `alert_rules`, `alert_silences`, `alert_incidents`, `alert_deliveries`, `alert_briefings`.
- **Events:** Consumes `health.check.down`, `health.node.anomaly`, `backup.run.failed`, `security.intrusion.detected`, `panic.lockdown.triggered`; emits `alerts.incident.opened`, `alerts.incident.resolved`, `alerts.notification.queued`.

## Non-Goals

- Does not run a full inbound mail server or custom mobile push broker (`ntfy` and host `Postfix` stay external).
