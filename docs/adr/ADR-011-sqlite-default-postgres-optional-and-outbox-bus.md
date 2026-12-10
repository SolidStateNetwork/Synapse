# ADR-011: Embedded SQLite Default, Optional PostgreSQL, and Outbox Event Bus (`D4`)

- **Status:** Accepted (revised after review: earlier recommendation 'Postgres only + LISTEN/NOTIFY' was replaced by SQLite default because of Z8)
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D4`, `Z8`, `E1`, `E8`

## Context

Synapse `v2.5.0` persists state across local JSON/JSONL files (`State.json`, `Secrets.enc`, `Checkpoints.json`, `Audit.jsonl`). An initial draft proposed requiring PostgreSQL with `LISTEN/NOTIFY` for storage and events, but requiring an external database server breaks the `< 5 min` single-file zero-dependency requirement (`Z8`) and `CGO_ENABLED=0` portability if C bindings are used.

## Decision

Embedded SQLite via the pure-Go driver `modernc.org/sqlite` (`BSD-3-Clause`, `CGO_ENABLED=0`, `WAL` mode, write pool size `1` + reader pool + batched writes) is the default datastore. PostgreSQL is an optional add-on for active/passive HA or larger node fleets, accessed behind the identical Go `Store` interface with embedded SQL migrations tested against both engines in CI and a `synapse db migrate-to-postgres` migration command. Cross-module events use an in-process Go event bus backed by a durable `events` outbox table (short-interval polling on SQLite; PostgreSQL `LISTEN/NOTIFY` used solely as an optional wake-up accelerator). Background jobs use a built-in `jobs` table (`NATS JetStream` optional later).

## Consequences

- Zero external database or broker dependencies for standalone and customer installs (`Z8`).
- Eliminates event loss across sub-process restarts (`R8`) because modules replay from their last acknowledged outbox ID.
- Requires disciplined single-writer batching, `WAL` integrity checks, and a multi-node SQLite write load test in `P2` (`R11`).

## Alternatives Considered

- **PostgreSQL only + `LISTEN/NOTIFY`:** Replaced during review because an external DBMS violates `Z8`.
- **`mattn/go-sqlite3` (`cgo`):** Rejected because `CGO_ENABLED=0` static cross-compilation is mandatory.
- **Mandatory `riverqueue/river` (`MPL-2.0`) or `NATS`:** Rejected for the base binary under `Z0` (build over buy) and to avoid copyleft/broker overhead.
