# ADR-031: P6 Stateless Backup Orchestration Module and PBS Class (c) Adapter Boundary

- **Status:** Accepted (`Slice 1a`–`1d`: stateless engine, Core SQLite `0010`, `internal/backupsvc`, opt-in CLI/supervisor, `/api/v2/backups/*` shadow API & bilingual embedded Backups shadow tab)
- **Date:** 2026-12-19
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `Z8`, `D4`, `D11`, `N1`, `N4`, `R12`, `ADR-011`, `ADR-013`, `ADR-018`, `ADR-026`–`ADR-030`, `docs/contracts/module.v1.md`, `docs/TOOL-REPLACEMENT.md`

## Context

Phase `P6` ports backup schedule evaluation, read-only Proxmox Backup Server (`PBS`) datastore and verification status inspection, encrypted Core state archive packaging, and automated restore-drill integrity verification into an isolated `module.v1` engine. Under `ADR-018` and `N1`, custom deduplicating block/chunk backup storage engines and custom cryptography are permanently prohibited (`[DO NOT BUILD]`). Under `ADR-026`–`ADR-030`, every `module.v1` engine runs as a stateless, least-privilege process without direct SQLite or Vault access so faults or untrusted upstream responses never compromise Core.

## Decision

1. **Stateless `module.v1` engine (`P6 Slice 1a`):** `modules/backup` (`ModuleName = "backup"`, `ModuleVersion = "0.1.0"`, `rights: []`) imports exclusively Go standard library packages, `internal/modulecontract`, and `internal/probeguard` (`0` cross-module Go imports, `0` direct SQLite access, `0` direct Vault access, `0` new external Go dependencies). All endpoints (`GET /healthz`, `GET /manifest`, `POST /v1/schedule-due`, `POST /v1/pbs-status`, `POST /v1/archive-seal`, `POST /v1/archive-verify`) enforce `X-Synapse-Module-Token`, `DisallowUnknownFields` strict JSON decoding, a `1 MiB` request body ceiling on `/v1/schedule-due` and `/v1/pbs-status`, and an `8 MiB` request body ceiling on `/v1/archive-seal` and `/v1/archive-verify`.
2. **Core-mediated persistence, Vault key derivation, outbox & audit (`Slice 1b`+):** Core (`internal/backupsvc`) owns SQLite migration `0010` (`backup_policies`, `backup_runs`, `backup_verify_results`, `backup_restore_drills`), durable outbox events (`backup.run.succeeded`, `backup.run.failed`, `backup.verify.failed`, `backup.drill.completed`), Vault storage of PBS API tokens and per-policy `HKDF-SHA256`-derived 32-byte archive keys injected per call (never persisted, logged, or echoed by `modules/backup`), and hash-chained audit logging.
3. **Read-only PBS Class `(c)` adapter (`POST /v1/pbs-status`):** Validates `base_url` through `internal/probeguard` (HTTP redirects disabled, dial-time SSRF `ControlCheck`, TLS 1.2+ strict verification, timeout clamped to `1000–30000 ms`, response body capped at `<= 2 MiB`), validates `datastore` and `node` (default `"localhost"`) against strict allowlists, queries `GET /api2/json/admin/datastore/<datastore>/snapshots` and `GET /api2/json/nodes/<node>/tasks?typefilter=verify` using `Authorization: PBSAPIToken=<auth_id>:<auth_secret>`, and returns sanitized health counts plus fixed `error_class` enums (`invalid_target`, `blocked_address`, `auth_error`, `timeout`, `dns`, `tls`, `upstream_error`, `bad_response`) with zero token, URL, IP, or raw response body echoes.
4. **Deterministic `tar.gz` + `AES-256-GCM` archive sealing & bounded in-memory restore drills:**
   - `POST /v1/archive-seal` packages clean relative POSIX entries into deterministic `tar.gz` (sorted names, zeroed uid/gid/uname/gname, mode `0600`, `modTime` from `created_at`) and encrypts with Go stdlib `AES-256-GCM` (12-byte `crypto/rand` nonce, bound AAD `synapse-backup-v1|<policy_id>|<run_id>|<created_at>`) returning `ciphertext_sha256` without echoing keys or plaintext.
   - `POST /v1/archive-verify` verifies `expected_ciphertext_sha256` via `subtle.ConstantTimeCompare` prior to decryption, decrypts with the exact recomputed AAD, streams `gzip` + `tar` strictly in memory bounded to `<= 16 MiB` uncompressed against decompression and tar bombs, rejects unsafe entry paths and non-regular tar headers (symlinks, hardlinks, devices), verifies `required_entries`, and checks the 16-byte SQLite header `"SQLite format 3\x00"` on `.db`/`.sqlite`/`.sqlite3` entries with zero key or plaintext echoes.
5. **`ADR-018` / `N1` & Replacement Gate:** PBS stays permanently as the Class `(c)` deduplicating storage engine for VM/container backups. Default `--modules` remains `echo`. No legacy PBS-verify, backup-drill, offsite-backup, or restore script/endpoint is retired before passing the 14-day `P6` Replacement Gate.

## Consequences

- `Slice 1a` delivers an offline-testable `43`rd first-party Go package (`modules/backup`) with zero `go.mod`/`go.sum`, taboo-path, or default-runtime changes.
- Subsequent `P6` slices wire SQLite migration `0010`, `internal/backupsvc`, Vault key derivation, `/api/v2/backups/*`, CLI opt-in, embedded UI, Stage 5 `checkpoints`/`firewall`, and `modules/panic` onto this stateless contract without exposing PBS credentials or archive keys outside Core memory.

## Alternatives Considered

- **Custom Go deduplicating block/chunk backup storage engine:** Rejected permanently (`ADR-018`, `N1`); disproportionate data-loss risk and maintenance burden compared to PBS.
- **Shelling out to external backup/restore CLIs from `modules/backup`:** Rejected (`Z8`); violates single-binary zero-extra-dependency packaging and widens command-injection surface.
- **Direct SQLite or Vault access inside `modules/backup`:** Rejected; violates `N4`, `ADR-020`, and `ADR-026`–`ADR-030`.
