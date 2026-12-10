# Module: `notify`

- **Status:** `PLANNED, no code in this directory` — **may be merged into `alerts` (decision in `P4`, `[OPEN]`)**
- **Phase:** `P4` (`[OPEN]`: plan `v0.4` folded outbound delivery channels into `alerts`; this directory stub is preserved until the `P4` boundary review)
- **Replaces / Integrates:** Class `(a)` built-in Go standard-library SMTP client + webhook sender; Class `(b)` adapter to `ntfy` push relay and optional host mail relay ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Encapsulates outbound notification transport adapters (built-in SMTP client, `ntfy` HTTP push, signed webhooks) with delivery retries and rate limits if kept separate from `alerts`, or serves as an internal package inside `alerts` if merged in `P4`.

## Contract

If retained as a standalone process, implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `notify_channels`, `notify_deliveries` (owned by `alerts` if merged).
- **Events:** Consumes `alerts.notification.queued`; emits `notify.delivery.sent`, `notify.delivery.failed`.

## Non-Goals

- Does not build a full inbound/outbound MTA mail server or a custom mobile push-notification relay (`ntfy` remains external).
