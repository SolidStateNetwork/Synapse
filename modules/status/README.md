# Module: `status`

- **Status:** `IMPLEMENTED (P3a, shadow mode)` — opt-in via `synapse --modules echo,widgets,status` ([`ADR-026`](../../docs/adr/ADR-026-p3a-widgets-status-shadow-modules.md))
- **Phase:** `P3` (Read-only shadow mode, followed by Replacement Gate)
- **Replaces (after the Replacement Gate only):** Class `(a)` — legacy public-status exporter ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)). Uptime Kuma, Beszel, and the legacy exporter stay active in `P3a`.

## Purpose

Generates sanitized status summaries and incident notices for an operator preview without exposing internal hostnames, private IPs, or cockpit credentials. Every `/api/v2/status/*` response carries `"mode":"shadow"`; there is no public or unauthenticated route in `P3a`.

## What Runs Where (`P3a`)

| Layer | Responsibility |
| :--- | :--- |
| **Core** (`internal/statussvc`, `internal/store`, `/api/v2/status/*`) | Pages, components, and incidents CRUD (admin), state resolution per component (`manual` -> `manual_state`, `widget` -> `widgets_ping_cache`, `health` -> `observed_state`), outbox consumer for `health.check.*`, audit, and `status.snapshot.published` on a changed `content_hash` |
| **Module** (`synapse module status`) | Stateless engine: `GET /manifest` (`rights: ["events:consume"]`), `GET /healthz`, idempotent `POST /v1/events`, and `POST /v1/snapshot` (sanitize, sort, overall state, deterministic `content_hash`) |

Without a running module, page data stays readable and editable, while `GET /api/v2/status/pages/{slug}/snapshot` answers `503`.

## Snapshot Rules

- States: `operational`, `degraded`, `partial_outage`, `major_outage`, `maintenance`, `unknown`; `overall` is the highest-ranked state (`unknown` when there are no components or all are `unknown`).
- Snapshots contain only page slug/title, component id/name/state, optional UTC uptime buckets and nullable `uptime_30d`, and incident fields. `source_ref`, monitor IDs, URLs, hostnames, IPs, tile IDs, and node data never appear; titles, names, and bodies containing `://` or IP literals are rejected (`400`).
- The Core computes 30 consecutive UTC calendar buckets (today plus 29 preceding days) only for health-sourced components. Ratios are sample-weighted, with degraded probes available and down probes unavailable; missing observations are `null`, never zero. Future samples are excluded. The module validates dates, consecutive windows and finite ratios in `[0,1]` before hashing.
- `content_hash` is SHA-256 over the canonical snapshot without `generated_at`.

## Contract, Data & Events

- **Contract:** [`module.v1`](../../docs/contracts/module.v1.md); imports only the stdlib and `internal/modulecontract` (`N4`).
- **Tables (Core):** `status_pages`, `status_components`, `status_public_incidents` (migration `0004`).
- **Events:** Consumes `health.check.down` / `health.check.recovered` with the provisional payload `{"component_id": "<status component id>"}` (aligned with the real `health` schema in `P3b`); emits `status.snapshot.published` (`{page_id, slug, overall, content_hash}`).
- **Slice2 backend:** Uptime history is included in snapshots; accessible UI bars remain pending in the next UI part.

## Non-Goals

- Never exposes raw `axon` host telemetry, internal network topology, or authenticated cockpit APIs on public status endpoints.
