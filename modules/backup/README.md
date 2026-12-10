# Module: `backup`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P6` (TS-to-Go Stage 5, followed by Replacement Gate for legacy backup scripts)
- **Replaces / Integrates:** Class `(a)` orchestration replacing legacy PBS-verify, backup-drill, offsite-backup, and restore scripts; Class `(c)` adapter to Proxmox Backup Server (`PBS`), which stays permanently (`[DO NOT BUILD]`, [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Orchestrates backup schedules, online SQLite/Core database backups, PBS job status and verification checks, automated restore drills, and `AES-256-GCM`-encrypted offsite archive transfers.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `backup_policies`, `backup_runs`, `backup_verify_results`, `backup_restore_drills`.
- **Events:** Emits `backup.run.succeeded`, `backup.run.failed`, `backup.verify.failed`, `backup.drill.completed`.

## Non-Goals

- Never builds a custom deduplicating block/chunk backup storage engine (`N1`, `ADR-018`); PBS remains the storage backend for VM/container backups.
