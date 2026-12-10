# ADR-020: Pure-Go SQLite Driver (`modernc.org/sqlite`) and Forward-Only Schema Migrations

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D4`, `E2` *(store/migration baseline; static SPA export spike remains tracked in `OPEN-QUESTIONS.md`)*, `R11`, `Z8`

## Context

The single-binary Go Core (`cmd/synapse`, `ADR-011`) requires an embedded relational datastore for users, sessions, nodes, settings, vault ciphertexts, and the hash-chained audit log that compiles cleanly with `CGO_ENABLED=0` across `linux/amd64`, `linux/arm64`, `darwin/amd64`, and `darwin/arm64`. Previously (`ARCHITECTURE.md` Section 3), the exact `_pragma` DSN configuration and built-in migration runner semantics were marked `[UNVERIFIED]` ahead of `P2a`.

## Decision

1. **Pure-Go SQLite Driver:** Use `modernc.org/sqlite` (`BSD-3-Clause`, `database/sql` driver `"sqlite"`) with `CGO_ENABLED=0`.
2. **Pool & Pragma Discipline (`R11`):** Open file-backed SQLite databases at `<SYNAPSE_DATA_DIR>/synapse.db` (`0600`) using two `*sql.DB` handles — a dedicated single-connection writer pool (`MaxOpenConns(1)`) to eliminate writer lock contention and a bounded concurrent reader pool (`MaxOpenConns(4)`). Enforce `journal_mode=WAL`, `busy_timeout=5000`, `foreign_keys=ON`, and `synchronous=NORMAL` via `_pragma` DSN parameters and verify `PRAGMA quick_check(1)` on startup.
3. **Versioned Forward-Only Migrations:** Embed numbered SQL files (`internal/store/migrations/*.sql`) via `go:embed` and execute them strictly in ascending version order through a compact built-in Go runner (`Z0`). Record applied versions in `schema_migrations(version, name, checksum, applied_at)` inside an immediate transaction (`BEGIN IMMEDIATE`). Never execute automatic `DOWN` migrations: checksum drift on an applied version or a database version newer than the binary fails closed on startup; rollbacks rely on pre-upgrade SQLite backups.

## Consequences

- Preserves zero-dependency static cross-compilation (`CGO_ENABLED=0`) across all four target platforms (`Z8`).
- Prevents split-brain schema drift and destructive `DOWN` migration bugs via checksum-verified forward-only transactions.
- Requires disciplined single-writer routing in `internal/store` (`R11`) and leaves the optional PostgreSQL HA implementation for `P2b`/`P8`.

## Alternatives Considered

- **`github.com/mattn/go-sqlite3` (`MIT`):** Rejected because it requires `cgo` and a C cross-compiler toolchain, violating `CGO_ENABLED=0` portability.
- **`github.com/ncruces/go-sqlite3` (`MIT`, Wasm runtime):** Viable pure-Go option, but introduces an embedded WebAssembly interpreter layer with higher runtime indirection than transpiled Go (`modernc.org/sqlite`).
- **Bidirectional `UP`/`DOWN` migration frameworks (`golang-migrate`, `goose` CLI):** Rejected for the base binary (`Z0`) because automated `DOWN` scripts risk irreversible production data loss compared to restoring a verified pre-upgrade snapshot.
