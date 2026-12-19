# Module: `backup`

- **Status:** `IMPLEMENTED (P6 Slice 1a stateless engine; Core SQLite 0010, internal/backupsvc, opt-in CLI/supervisor, /api/v2/backups/* & embedded UI in subsequent P6 slices)`
- **Phase:** `P6` (`ADR-031`, TS-to-Go Stage 5, followed by the Replacement Gate for legacy backup scripts)
- **Replaces / Integrates:** Class `(a)` orchestration replacing legacy PBS-verify, backup-drill, offsite-backup, and restore scripts; Class `(c)` read-only adapter to Proxmox Backup Server (`PBS`), which stays permanently (`[DO NOT BUILD]`, [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Provides the stateless `module.v1` engine (`ModuleName = "backup"`, `ModuleVersion = "0.1.0"`, `rights: []`) for:

- Deterministic backup schedule, restore-drill, and retention pruning evaluation (`POST /v1/schedule-due`).
- Read-only PBS snapshot and verification-task status inspection (`POST /v1/pbs-status`) guarded by `internal/probeguard` (no redirects, TLS 1.2+, timeout clamped `1000–30000 ms`, response cap `<= 2 MiB`, fixed `error_class` enums, zero token/URL/IP/raw body echoes).
- Deterministic `tar.gz` packaging and `AES-256-GCM` sealing (`POST /v1/archive-seal`) with CSPRNG 12-byte nonces, bound AAD (`synapse-backup-v1|<policy_id>|<run_id>|<created_at>`), and SHA-256 ciphertext digests without echoing keys or plaintext.
- Bounded in-memory restore-drill integrity verification (`POST /v1/archive-verify`) with constant-time ciphertext SHA-256 checks before decryption, `<= 16 MiB` decompression/tar-bomb limits, unsafe path/header rejection, required-entry checks, and 16-byte SQLite header verification on `.db`/`.sqlite`/`.sqlite3` entries.

## Contract & Isolation

Implements [`module.v1`](../../docs/contracts/module.v1.md) with `GET /healthz`, `GET /manifest`, `X-Synapse-Module-Token` verification, `DisallowUnknownFields`, `1 MiB` body cap on `/v1/schedule-due` & `/v1/pbs-status`, and `8 MiB` body cap on `/v1/archive-seal` & `/v1/archive-verify`. Imports strictly Go standard library packages, `internal/modulecontract`, and `internal/probeguard` (zero cross-module Go imports, zero direct SQLite or Vault access, zero external Go dependencies).

## Planned Core Data & Events (`Slice 1b`+)

- **Tables (migration `0010`):** `backup_policies`, `backup_runs`, `backup_verify_results`, `backup_restore_drills`.
- **Events:** `backup.run.succeeded`, `backup.run.failed`, `backup.verify.failed`, `backup.drill.completed`.

## Non-Goals

- Never builds a custom deduplicating block/chunk backup storage engine (`N1`, `ADR-018`); PBS remains permanently as the storage backend for VM/container backups.
- Default `cmd/synapse --modules` remains `echo` until explicit `Slice 1b`/`1c` opt-in wiring; no legacy script or endpoint is retired before the `P6` Replacement Gate.
