# Module: `logs`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P4` (followed by Replacement Gate for Dozzle)
- **Replaces / Integrates:** Class `(a)` — replaces Dozzle for live log streaming; Class `(b)` — `Loki + Promtail` remains for high-volume long-term full-text log retention (small-scale SQLite FTS `[UNVERIFIED]`, re-evaluated after `P5`; [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Streams and filters live `systemd`/`journald`, Docker container, and workspace service logs in read-only mode over the `axon` mTLS tunnel or local host sockets, scrubbing known Vault secrets before display or AI triage.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `log_saved_queries`, `log_stream_bookmarks` (live log lines stream directly rather than bloating the transactional DB).
- **Events:** Emits `logs.error_burst.detected` (optional trigger for `alerts` / `ai` triage).

## Non-Goals

- Does not build a distributed petabyte-scale log indexing engine in `P4` and never mutates remote log files.
