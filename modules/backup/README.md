# Module: `backup`

- **Status:** `IMPLEMENTED (P6 Slice 1a stateless engine + Slice 1b Core SQLite 0010 & internal/backupsvc + Slice 1c opt-in CLI/supervisor & /api/v2/backups/* shadow API + Slice 1d bilingual embedded Backups shadow tab)`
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

## Core Data, Service, Opt-In CLI, Shadow API & Embedded UI (`Slice 1b`–`1d`)

- **Tables (`internal/store/migrations/0010_p6_backup.sql`, `LatestSchemaVersion = 10`):** secret-free `backup_policies` (atomic `100`-policy cap), `backup_runs`, `backup_verify_results`, and `backup_restore_drills`.
- **Core Service (`internal/backupsvc`, 44th first-party Go package):** fail-isolated `Z5` checks before Vault/snapshot I/O, Vault-encrypted `https://`-by-default PBS credentials (`scope = "backup"`, `purpose = "module:backup:pbs"`, loopback-only HTTP opt-in via `SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP=1` for `127.0.0.1`, `::1`, or `localhost`), per-policy `HKDF-SHA256` 32-byte archive keys (`defer clear(rawKey)`), online `VACUUM INTO` SQLite snapshots (`<= 5 MiB` raw input), symlink-jailed secret-scrubbed lexicon export, atomic `0600` `.synbak` envelopes inside `0700` `<DataDir>/backups/<policy_id>/`, retention pruning (`WHERE pruned_at = ''`), and hash-chained audit logging.
- **Opt-In CLI & Shadow HTTP API (`Slice 1c`):** `synapse module backup` subcommand, opt-in supervisor registration (`--modules ...,backup`, `AllowedRights: nil`; default `--modules` stays `echo`), and authenticated `"mode": "shadow"` `/api/v2/backups/*` endpoints (`status`, `policies`, `policies/<id>`, `policies/<id>/{run,verify-pbs}`, `runs`, `runs/<id>`, `runs/<id>/drill`, `verify-results`, `drills`, `evaluate-due`; `operator` read-only on `GET`, `admin` + CSRF on mutations, `503` on actions when disabled).
- **Embedded Bilingual Shadow UI (`Slice 1d`):** `ui/src/{backupsApi,backupsHelpers}.ts`, `ui/src/i18n/backups{De,En}.ts`, and `ui/src/components/{BackupsViews,BackupsForms}.tsx` (rebuilt into `internal/ui/static/`, `operator` read-only, `admin` CRUD/triggers with write-only PBS Vault preservation, verified by the `228/228` `scripts/ui-check/` Playwright + WCAG 2.1 AA `axe` matrix with a loopback fake PBS server).
- **Events:** `backup.run.succeeded`, `backup.run.failed`, `backup.verify.failed`, `backup.drill.completed`.

## Non-Goals

- Never builds a custom deduplicating block/chunk backup storage engine (`N1`, `ADR-018`); PBS remains permanently as the storage backend for VM/container backups.
- Default `cmd/synapse --modules` remains `echo`; no legacy script or endpoint is retired before the `P6` Replacement Gate.
