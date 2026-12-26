# Module: `archive`

- **Status:** `IN PROGRESS (P8 Slice 1a: stateless engine implemented; opt-in CLI/Core/UI in Slices 1b–1d)`
- **Phase:** `P8` (Long-term telemetry retention, signed audit snapshots & compliance reporting)
- **Replaces:** Class `(a)` — legacy long-term telemetry and compliance-report scripts running in a dedicated archive container ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Stateless `module.v1` engine (`package archive`, `ModuleVersion = "0.1.0"`, `rights: []`, stdlib + `internal/modulecontract` only, zero `os/exec`, zero network I/O) providing:

- `POST /v1/compact-rollup`: deterministic hourly/daily/monthly telemetry compaction (`cpu_pct`, `ram_pct`, `disk_pct`, `availability_pct`, `latency_ms`) with exact integer nearest-rank `p95` and canonical `rollup_sha256`.
- `POST /v1/seal-audit-snapshot`: canonical `HMAC-SHA256` sealing of contiguous, secret-free, clean-room hash-chained audit entries (`details_json` wire parity with `internal/audit.ComputeEntryHash`).
- `POST /v1/verify-audit-snapshot`: constant-time fail-closed verification returning HTTP `200` with explicit `valid`/`signature_valid`/`chain_valid` flags.
- `POST /v1/render-compliance-report`: two-layer secret- and clean-room-scrubbed JSON + escaped Markdown (`<= 64 KiB`) compliance reports with deterministic `content_sha256` and `overall_status` precedence.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) and [`ADR-039`](../../docs/adr/ADR-039-p8-long-term-telemetry-archive-and-compliance-module.md) with `GET /healthz`, `GET /manifest` (`ui_entries` ID `"archive"`), `Cache-Control: no-store`, and constant-time `X-Synapse-Module-Token`. Returns `404` on `/v1/events`.

## Data / Events (Core `internal/archivesvc`, Slice 1b)

- **Tables (Slice 1b, `0018_p8_archive.sql`):** `archive_rollups`, `archive_compliance_reports`, `archive_signed_digests` (managed by Core, never accessed directly by `modules/archive`).
- **Events (Slice 1b):** Core `internal/archivesvc` consumes `core.audit.appended`, `backup.drill.completed`, `panic.drill.completed` and emits `archive.report.generated`.

## Non-Goals

- Does not replace `PBS` backup storage (`ADR-018`, `ADR-031`, `N1`) or `Loki` high-volume raw log indexing (`ADR-029`).
- Holds no SQLite handle, Vault master key, or event-bus subscription (`rights: []`).
