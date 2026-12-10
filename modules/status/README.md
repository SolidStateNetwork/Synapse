# Module: `status`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P3` (Read-only shadow mode, followed by Replacement Gate)
- **Replaces:** Class `(a)` — legacy public-status exporter ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Generates and serves sanitized public and operator-facing service status summaries, component uptime bars, and incident notices derived from `health` monitors without exposing internal hostnames, private IPs, or cockpit credentials.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `status_pages`, `status_components`, `status_public_incidents`.
- **Events:** Consumes `health.check.down`, `health.check.recovered`; emits `status.snapshot.published`.

## Non-Goals

- Never exposes raw `axon` host telemetry, internal network topology, or authenticated cockpit APIs on public status endpoints.
