# Module: `notify` (Consolidated into `modules/alerts`)

- **Status:** `CONSOLIDATED INTO modules/alerts (ADR-028), archival stub only — no separate code or process`
- **Phase:** `P4` (Boundary resolved via [`ADR-028`](../../docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md): outbound delivery channels live permanently inside [`modules/alerts`](../alerts/README.md))
- **Replaces / Integrates:** Class `(a)` built-in Go standard-library `net/smtp` client + `HMAC-SHA256` signed webhook sender and Class `(b)` `ntfy` push adapter implemented directly in [`modules/alerts`](../alerts/README.md) ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Consolidation Decision (`ADR-028`)

Per [`ADR-028`](../../docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md), `notify` merges permanently into `modules/alerts`:

- Outbound transport dispatch (`POST /v1/deliver` for `ntfy`, `webhook`, and `smtp`) runs inside `modules/alerts`, avoiding a second child process, socket, circuit breaker, and Core outbox hop on critical/panic alerts while keeping network transport crash-isolated from Go Core.
- Delivery history belongs to Core's `alert_deliveries` table (`P4 Slice 1b`); no separate `notify_channels` or `notify_deliveries` tables or `synapse module notify` process will be created.
- This directory stub is retained solely to preserve stable historical documentation links from `P0`–`P3`.

## Non-Goals

- Does not build a full inbound/outbound MTA mail server or a custom mobile push-notification relay (`ntfy` and host `Postfix` remain external).
