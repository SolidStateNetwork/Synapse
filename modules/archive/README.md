# Module: `archive`

- **Status:** `SHADOW / UI (P8 Slice 1a–1d: stateless engine, Core 0018 persistence & internal/archivesvc, opt-in CLI/supervisor & /api/v2/archive* shadow API, and bilingual embedded Archive UI with 340/340 scripts/ui-check/ matrix implemented)`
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

- **Tables (`0018_p8_archive.sql`):** `archive_policies`, `archive_rollups`, `archive_compliance_reports`, `archive_signed_digests` (`ON DELETE CASCADE` on nullable `policy_id`, `5` indexes; managed by Core, never accessed directly by `modules/archive`).
- **Events:** Core `internal/archivesvc` consumes `backup.drill.completed` and `panic.drill.completed` (generating idempotent compliance reports without untrusted Vault reads), acknowledges `core.audit.appended` as a deliberate no-op (prevents recursive report storms), ignores `archive.*` loops, and emits `archive.report.generated`.

## Non-Goals

- Does not replace `PBS` backup storage (`ADR-018`, `ADR-031`, `N1`) or `Loki` high-volume raw log indexing (`ADR-029`).
- Holds no SQLite handle, Vault master key, or event-bus subscription (`rights: []`).
