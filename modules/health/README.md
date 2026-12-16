# Module: `health`

- **Status:** `IMPLEMENTED (P3b, shadow mode)`
- **Phase:** `P3` (Read-only shadow mode first, then Replacement Gate; TS-to-Go Stage 2)
- **Replaces:** Class `(a)` — Uptime Kuma, Beszel + Agent, and legacy fleet/telemetry scripts ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

The stateless engine executes HTTP, TCP-connect and strictly verified TLS-certificate expiry probes. Core provides independently usable scheduling, persistence and events through `internal/healthsvc`; see [Core service integration](../../docs/health-service.md). Authenticated CRUD/samples/incidents/refresh, target-free JSON/CSV export, read-only host/container telemetry persistence and `/api/v2/health/hosts*` shadow endpoints (Slice 3a), embedded UI host & container telemetry display with per-node metrics history (`ui/src/components/HealthHostsSection.tsx`, Slice 3b), CLI dispatch, opt-in supervisor activation and monitor-based status compatibility are integrated. ICMP/ping is excluded from P3b because raw sockets require elevated capabilities; TCP-connect is the unprivileged alternative.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) through `New(Config)`, `DefaultRights`, `Manifest`, `Handler` and `RunProcess`, with Unix-socket and loopback-HTTP contract tests. Rights are always `[]`; imports are limited to stdlib, `internal/modulecontract` and `internal/probeguard` (ADR-027). CLI dispatch is `synapse module health`; opt in with `--modules echo,widgets,status,health`. Default modules remain `echo`.

`POST /v1/probe` accepts `{ "targets": [...] }`, at most 50 entries and 1 MiB. Each target has `id`, `kind` (`http|tcp|tls`), `target` (HTTP(S) URL or `host:port`), `expected_status` (default 200), `timeout_ms` (default 3000, clamped to 1000–10000), and `cert_warn_days`. A valid batch returns HTTP 200 with `{ "ok": true, "results": [...] }`, preserving input order. Malformed batches return 400; all endpoints enforce the configured module token.

Results contain `id`, `state` (`up|down|degraded`), `latency_ms`, `http_status`, fixed `error_class`, nullable `cert_days_left`, optional `not_after` and UTC `checked_at`. `not_after` is the actual verified TLS leaf certificate's `NotAfter` in UTC RFC3339, present only after a successful `tls` handshake (including degraded results). HTTP/TCP and failed TLS probes omit it; it is never reconstructed from rounded days or the check time. Future Core certificate-event deduplication must use this real expiry. No raw network errors, bodies or targets are returned. Eight probes maximum run across concurrent batches; each batch has the largest target timeout plus two seconds and joins workers before returning.

HTTP uses HEAD, falling back to GET on 405/501 and discarding at most 4 KiB. Redirects and environment proxies are disabled. All protocols use DNS and dial-time address guards; TLS verifies chain, hostname and validity, with optional private trust roots and an injectable clock. Remaining days are whole 24-hour periods; TLS is degraded at or below the smallest supplied warning threshold (default list `[14,7,3,1]`, hence 1). No insecure TLS option exists.

## Data / Events

- **Core tables:** Migration `0005` provides `health_monitors`, `health_probe_samples`, `health_incidents` and exact certificate notification keys; migration `0006` provides `health_host_metrics` (Slice 3a sanitized host and container snapshots polled read-only from `core-gateway` `/api/v1/nodes` with 30-day UTC retention).
- **Core service events:** `health.check.down`, `health.check.recovered`, `health.cert.expiring`, atomically persisted with observations. Status resolves `monitor_id` references and accepts deprecated `component_id` payloads. The engine itself does not publish events.

## Non-Goals

- Does not dispatch external notifications directly (handled by `alerts` via the outbox bus) and does not replace ad-hoc custom Grafana dashboards (`(b)`).
