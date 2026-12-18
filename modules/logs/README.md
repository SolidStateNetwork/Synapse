# Module: `logs`

- **Status:** `IMPLEMENTED (P4 Slice 2a stateless read-only engine; Core 0008 persistence, internal/logsvc, /api/v2/logs/* API, CLI opt-in & bilingual embedded UI follow in Slice 2b/2c; Replacement Gate open)`
- **Phase:** `P4` (`Slice 2a` stateless `modules/logs` engine per [`ADR-029`](../../docs/adr/ADR-029-p4-readonly-logs-module-and-secret-scrubbing.md); Core `0008` persistence, `internal/logsvc`, `/api/v2/logs/*`, and `synapse module logs` CLI opt-in in `Slice 2b`; bilingual embedded Logs UI in `Slice 2c`; followed by Replacement Gate for Dozzle)
- **Replaces / Integrates:** Class `(a)` — replaces Dozzle for live log inspection (after the `P4` Replacement Gate); Class `(b)` — `Loki + Promtail` remains for high-volume long-term full-text log retention (small-scale SQLite FTS `[UNVERIFIED]`, re-evaluated after `P5`; [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Stateless, strictly read-only [`module.v1`](../../docs/contracts/module.v1.md) live log query, two-layer secret-scrubbing, and deterministic error-burst evaluation engine (`rights: []`, imports restricted strictly to the Go standard library and `internal/modulecontract`). Queries `journald` units, Docker containers, and symlink-jailed workspace log files via injectable `LogSource` adapters without invoking a shell (`sh -c`), applies two-layer Vault + pattern secret scrubbing and terminal ANSI/control stripping before returning entries or burst samples, and enforces strict line (`<= 500`) and byte (`<= 512 KiB`) bounds.

## Contract (`P4 Slice 2a`, `ADR-029`)

Implements [`module.v1`](../../docs/contracts/module.v1.md) (`ModuleName = "logs"`, `ModuleVersion = "0.1.0"`, `rights: []`, `X-Synapse-Module-Token`, `1 MiB` request body limit, `DisallowUnknownFields`):

- `GET /healthz` and `GET /manifest` (verified over `0600` Unix domain sockets and `127.0.0.1` loopback HTTP).
- `POST /v1/query` — Validates `source` (`journald` | `docker` | `workspace`) and strict target allowlists, enforces `1 <= limit <= 500` (default `100`) and `<= 512 KiB` response caps (`truncated: true`), filters by `since`/`until`, `level` (`info`|`warn`|`error`), and post-scrub `contains` with opaque cursor pagination (`next_cursor`), scrubs every message via `ScrubLine`, and maps source failures to fixed `error_class` enums without echoing secrets or OS internals.
- `POST /v1/detect-burst` — Scrubs input entries first, counts `error` (and normalized `fatal`/`critical`) entries within `[now - window_seconds, now]`, and emits a scrubbed `logs.error_burst.detected` payload (`sample_message <= 240` chars, deterministic `idempotency_key`) when `error_count >= threshold`.

## Data & Core Integration (`P4 Slice 2b/2c`, Planned)

- **Core Tables (`Slice 2b` migration `0008`):** `log_saved_queries`, `log_stream_bookmarks` (live log lines query directly rather than bloating Core SQLite; Core injects per-call Vault secret values into `redact_secrets`).
- **Events (`Slice 2b`):** Core publishes `logs.error_burst.detected` to the durable outbox for `alerts` and `ai` triage.

## Non-Goals

- Does not access SQLite or Vault directly (`N4`, `ADR-026`–`ADR-029`), does not build a distributed petabyte-scale log indexing engine in `P4`, and never mutates local or remote log files.
