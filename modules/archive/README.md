# Module: `archive`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P8`+ (Low-risk retention & compliance reporting)
- **Replaces:** Class `(a)` — legacy long-term telemetry and compliance-report scripts running in a dedicated archive container ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Compacts, retains, verifies, and exports long-term operational telemetry rollups, signed audit-chain snapshots (`AuditSnapshot.json`), and periodic compliance reports per `tenant_id`.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `archive_rollups`, `archive_compliance_reports`, `archive_signed_digests`.
- **Events:** Consumes `core.audit.appended`, `backup.drill.completed`, `panic.drill.completed`; emits `archive.report.generated`.

## Non-Goals

- Does not replace `PBS` backup storage (`ADR-018`) or `Loki` high-volume raw log indexing (`(b)`).
