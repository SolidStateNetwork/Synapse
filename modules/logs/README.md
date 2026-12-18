# Module: `logs`

- **Status:** `IMPLEMENTED (P4 Slice 2a–2c engine, Core 0008 persistence, internal/logsvc, opt-in CLI/supervisor, /api/v2/logs/* shadow API & bilingual embedded UI; Replacement Gate open)`
- **Phase:** `P4` (`Slice 2a` stateless `modules/logs` engine, `Slice 2b` Core `0008` persistence, `internal/logsvc`, `synapse module logs` opt-in CLI/supervisor, and `/api/v2/logs/*` shadow API, and `Slice 2c` bilingual embedded Logs UI tab + `scripts/ui-check/` Playwright/WCAG 2.1 AA `axe` coverage per [`ADR-029`](../../docs/adr/ADR-029-p4-readonly-logs-module-and-secret-scrubbing.md); followed by Replacement Gate for Dozzle)
- **Replaces / Integrates:** Class `(a)` — replaces Dozzle for live log inspection (after the `P4` Replacement Gate); Class `(b)` — `Loki + Promtail` remains for high-volume long-term full-text log retention (small-scale SQLite FTS `[UNVERIFIED]`, re-evaluated after `P5`; [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Stateless, strictly read-only [`module.v1`](../../docs/contracts/module.v1.md) live log query, two-layer secret-scrubbing, and deterministic error-burst evaluation engine (`rights: []`, imports restricted strictly to the Go standard library and `internal/modulecontract`). Queries `journald` units, Docker containers, and symlink-jailed workspace log files via injectable `LogSource` adapters without invoking a shell (`sh -c`), applies two-layer Vault + pattern secret scrubbing and terminal ANSI/control stripping before returning entries or burst samples, and enforces strict line (`<= 500`) and byte (`<= 512 KiB`) bounds.

## Contract (`P4 Slice 2a`, `ADR-029`)

Implements [`module.v1`](../../docs/contracts/module.v1.md) (`ModuleName = "logs"`, `ModuleVersion = "0.1.0"`, `rights: []`, `X-Synapse-Module-Token`, `1 MiB` request body limit, `DisallowUnknownFields`):

- `GET /healthz` and `GET /manifest` (verified over `0600` Unix domain sockets and `127.0.0.1` loopback HTTP).
- `POST /v1/query` — Validates `source` (`journald` | `docker` | `workspace`) and strict target allowlists, enforces `1 <= limit <= 500` (default `100`) and `<= 512 KiB` response caps (`truncated: true`), filters by `since`/`until`, `level` (`info`|`warn`|`error`), and post-scrub `contains` with opaque cursor pagination (`next_cursor`), scrubs every message via `ScrubLine`, and maps source failures to fixed `error_class` enums without echoing secrets or OS internals.
- `POST /v1/detect-burst` — Scrubs input entries first, counts `error` (and normalized `fatal`/`critical`) entries within `[now - window_seconds, now]`, and emits a scrubbed `logs.error_burst.detected` payload (`sample_message <= 240` chars, deterministic `idempotency_key`) when `error_count >= threshold`.

## Data, Core & Embedded UI Integration (`P4 Slice 2b–2c`, Delivered)

- **Core Tables (`Slice 2b` migration `0008_p4_logs.sql`, `internal/store/logs_meta.go`):** `log_saved_queries` (`200`-query cap) and `log_stream_bookmarks` (`200`-bookmark cap), storing zero raw log lines, cursors, or secrets.
- **Core Service & Opt-In Supervision (`internal/logsvc`, `cmd/synapse`):** `synapse module logs` CLI subcommand and opt-in `--modules ...,logs` supervision (default `--modules` stays `echo`, provisioning `<dataDir>/workspaces` mode `0700` unless `SYNAPSE_LOGS_WORKSPACE_ROOT` is set). `internal/logsvc` resolves `"project-secrets"` from Vault read-only per call (`len >= 6`, fail-closed `ErrSecretsUnavailable` on decrypt errors) without caching or echoing secrets, and publishes `logs.error_burst.detected` to `events.Outbox` for automatic `alerts` rule evaluation.
- **Shadow HTTP API (`internal/api/handlers_logs.go`):** Authenticated `"mode": "shadow"` `/api/v2/logs/{queries,queries/<id>,bookmarks,bookmarks/<id>,query,detect-burst}` enforcing session + RBAC + CSRF, rejecting external `redact_secrets` fields, and returning `503` on live queries/bursts when `logs` is disabled while keeping SQLite metadata readable (`200`).
- **Bilingual Embedded UI (`Slice 2c`, `ui/src/{logsApi,logsHelpers}.ts`, `ui/src/i18n/logs{De,En}.ts`, `ui/src/components/{LogsViews,LogsForms}.tsx` -> `internal/ui/static/`):** Shadow-mode **Logs** tab (`de`/`en`, informal `"du"`) providing the live read-only Log Explorer (post-scrub filtering, cursor pagination, `[REDACTED_SECRET]` display, `503` offline notice) and Error Burst Check for `admin` and `operator`, plus `admin`-only saved-query and stream-bookmark CRUD (`ConfirmModal` deletes, reduced-motion edit focus return, and one-click bookmark timestamp prefill), verified across `1440`/`390` px, `de`/`en`, and `admin`/`operator` in `scripts/ui-check/`.

## Non-Goals

- Does not access SQLite or Vault directly (`N4`, `ADR-026`–`ADR-029`), does not build a distributed petabyte-scale log indexing engine in `P4`, and never mutates local or remote log files.
