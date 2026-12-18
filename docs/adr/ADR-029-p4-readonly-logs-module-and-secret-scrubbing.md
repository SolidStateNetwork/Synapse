# ADR-029: P4 Stateless Read-Only Logs Engine and Two-Layer Secret Scrubbing

- **Status:** Accepted (`Slice 2a`–`2c` shadow stack delivered: stateless `modules/logs` engine, Core `0008` persistence, `internal/logsvc`, opt-in CLI/supervisor, `/api/v2/logs/*` & bilingual embedded Logs UI; `P4` Replacement Gate remains open)
- **Date:** 2026-12-18
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `N4`, `ADR-011`, `ADR-013`, `ADR-026`, `ADR-027`, `ADR-028`, `docs/contracts/module.v1.md`, `docs/TOOL-REPLACEMENT.md`

## Context

Phase `P4` adds live read-only `journald`, Docker container, and workspace log inspection plus `logs.error_burst.detected` event generation to replace Dozzle (`Class (a)` in `docs/TOOL-REPLACEMENT.md`) while retaining `Loki + Promtail` (`Class (b)`) for long-term high-volume log retention. Raw runtime logs routinely contain application secrets, bearer tokens, private keys, or terminal escape sequences, and storing live log streams in Core SQLite would bloat the single-writer transactional database (`ADR-020`). Furthermore, `N4` and `ADR-026`–`ADR-028` forbid cross-module Go imports and direct SQLite or Vault access inside `module.v1` processes, while delegating log reads to a shell (`sh -c`) would expose command and flag injection vectors.

## Decision

1. **Stateless, strictly read-only `module.v1` engine (`P4 Slice 2a`):** `modules/logs` (`ModuleName = "logs"`, `ModuleVersion = "0.1.0"`, `rights: []`) is a pure stateless `module.v1` engine importing only the Go standard library and `internal/modulecontract` (`0` cross-module imports, `0` SQLite access, `0` Vault access, `0` log-file mutation, `0` new external Go dependencies). All endpoints (`GET /healthz`, `GET /manifest`, `POST /v1/query`, `POST /v1/detect-burst`) enforce `X-Synapse-Module-Token`, `1 MiB` request body caps, and strict JSON decoding (`DisallowUnknownFields`).
2. **Direct bounded querying without transactional DB bloat (`P4 Slice 2a` vs. `2b`):** Live log lines are queried on demand with hard per-response caps (`1 <= limit <= 500`, default `100`, and `<= 512 KiB` response payload budget setting `truncated: true` when reached) and opaque cursor pagination. Core (`Slice 2b`, migration `0008` + `internal/logsvc` + `/api/v2/logs/*`) persists exclusively `log_saved_queries` and `log_stream_bookmarks` and supplies decrypted Vault secret values per call via `redact_secrets` without persisting raw log lines or echoing secrets.
3. **Zero shell execution & strict source allowlists:** `modules/logs` never invokes `sh -c` or shell interpolation. Every target is validated before reaching an injectable `LogSource`:
   - `journald` unit names must match `^[a-zA-Z0-9@_.:-]{1,128}$` with leading `-` rejected (preventing option injection) and execute via direct `exec.CommandContext` argv (`journalctl --no-pager -o short-iso ...`).
   - `docker` container identifiers must match `^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$` and execute via direct `exec.CommandContext` argv (`docker logs --timestamps --tail ...`).
   - `workspace` log files are strictly jailed under a configured read-only `WorkspaceRoot` via `os.Lstat` and `filepath.EvalSymlinks` containment checks (regular files only, rejecting `..` traversal and symlink escapes outside `WorkspaceRoot` with `ErrInvalidTarget`, opened read-only via `os.Open` with bounded tail reading on Linux and Windows).
   - Source failures return fixed `error_class` enums (`"invalid_source"`, `"invalid_target"`, `"not_found"`, `"unavailable"`, `"timeout"`, `"read_error"`) without leaking OS internals or secrets.
4. **Two-layer secret & ANSI control scrubbing (`ScrubLine`):** Every returned log message and burst sample passes through `ScrubLine` before serialization:
   - *Layer 1 (Known Vault Secrets):* Longest-first replacement of non-empty per-call `redact_secrets` values (`len >= 6` after trim) with `[REDACTED_SECRET]`; `redact_secrets` is never logged, stored, or returned.
   - *Layer 2 (Deterministic Pattern & Terminal Scrubbing):* Stdlib pattern redaction of PEM private key blocks/headers, `Bearer <token>`, `syn_setup_*`, `syn_join_*`, `syn_sess_*`, `ghp_*`/`github_pat_*`, `sk-*`, and `password=`/`secret=`/`token=`/`api_key=` assignments to `[REDACTED_SECRET]`, plus stripping ANSI escape and ASCII control characters (preserving `\t`) for safe WebUI display and AI triage.
5. **Deterministic burst evaluation & Replacement Gate:** `POST /v1/detect-burst` scrubs supplied entries first, counts `error` (including normalized `fatal`/`critical`) entries inside `[now - window_seconds, now]`, and emits a scrubbed `logs.error_burst.detected` payload (`sample_message <= 240` chars, deterministic `idempotency_key`). Default `--modules` stays `echo` in `Slice 2a`; Dozzle (`Class (a)`) remains active until `Slice 2b`/`2c` and the 6-step `P4` Replacement Gate complete, and `Loki + Promtail` (`Class (b)`) remains unchanged.

## Consequences

- `Slice 2a` delivers an offline-testable, injection- and secret-hardened `modules/logs` package without modifying `go.mod`/`go.sum`, Core persistence, CLI defaults, or taboo paths.
- `Slice 2b` and `2c` layer SQLite migration `0008` (`log_saved_queries`, `log_stream_bookmarks`), `internal/logsvc` (Vault secret injection + outbox `logs.error_burst.detected` publishing), `/api/v2/logs/*`, `synapse module logs`, and the bilingual (`de`/`en`) embedded Logs UI tab + `scripts/ui-check/` Playwright/WCAG 2.1 AA `axe` matrix (`39` first-party Go packages total) cleanly onto this contract while Dozzle and `Loki + Promtail` remain active until the `P4` Replacement Gate.

## Alternatives Considered

- **Persisting live log streams in Core SQLite:** Rejected; high-rate log ingestion would contend with single-writer WAL transactions (`ADR-020`) and risk storing unredacted operational output at rest.
- **Shell pipelines (`sh -c "journalctl ... | grep ..."`) for filtering:** Rejected; creates command/argument injection risks and non-portable behavior compared to direct argv execution and in-process Go filtering.
- **Direct Vault access inside `modules/logs`:** Rejected; violates `N4` and `ADR-026`–`ADR-028` (`rights: []` keeps Vault decryption strictly inside Core).
