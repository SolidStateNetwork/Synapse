# Health Core Service Integration

The `internal/healthsvc` service is activated by `cmd/synapse` when `health` is enabled. Authenticated API/export, supervisor wiring, status monitor resolution and full binary smoke are integrated in P3b shadow mode. Default modules remain `echo`; no monitoring tool is retired.

## Dependencies and public API

`New(Config) (*Service, error)` requires `Store *store.Store`, `Audit Audit` and
`Outbox Outbox`. `ModuleCaller ModuleCaller` and `HostSource HostSnapshotSource`
may be nil for offline reads; `Clock Clock` defaults to `time.Now`. Dependency
implementations must support concurrent reads/calls. The service serializes
monitor CRUD/probe runs and host snapshot polls internally.

- `ModuleCaller` matches supervisor `GetModule(context.Context, string)` and
  `CallJSONWithTimeout(context.Context, string, string, string, any, any, time.Duration)`.
- `Outbox.PublishTx(context.Context, *sql.Tx, events.PublishInput)` matches
  `events.Outbox.PublishTx`. Both dependencies must use the same Store. The caller
  owns commit/rollback; implementations must not independently commit the transaction.
- `Audit.Append(context.Context, audit.EntryInput)` matches the existing logger.
  CRUD records safe monitor IDs only. As with existing Core CRUD services, an audit
  failure is returned after the configuration write; configuration/audit are not one
  transaction. Retry/read-back is required after such an error.
- `Clock` is `func() time.Time`; tests inject deterministic UTC time.

Methods: `Create(ctx, actor, MonitorInput)`, `Update(ctx, actor, id, MonitorInput)`,
`Delete(ctx, actor, id)`, `Get(ctx, id)`, `List(ctx)`, `Samples(ctx, id, limit)`,
`Incidents(ctx)`, `RunDue(ctx)`, `Refresh(ctx)`, `RunHostPoll(ctx)`,
`LatestHosts(ctx)`, `HostMetrics(ctx, nodeID, limit)`, `Start(ctx)` and `Stop()`.
`Update` replaces configuration, with explicit `Enabled`; API PATCH adapters must
merge omitted fields with the current configuration first. `DecodeInput` rejects
unknown fields, null, trailing JSON and bodies above 1 MiB. No HTTP authorization
is implemented here; adapters must enforce roles and CSRF.

`Monitor` embeds `store.HealthMonitorRecord` and includes persisted `Observation`,
effective `State`, optional `LastSample`, and nullable `Availability24H`.
`Sample` aliases `store.HealthSample`: `ID int64`, `MonitorID string`, `TS string`,
`State string`, `LatencyMS int64`, `HTTPStatus int`, `ErrorClass string`,
`CertDaysLeft *int`, `NotAfter *string`. `Incident` aliases `store.HealthIncident`.
No samples means null availability. Availability is the fraction of non-down probe
samples in the preceding 24 hours, not an interpolated wall-clock SLA.

## Validation and scheduling

IDs use `^[a-z0-9][a-z0-9-]{1,47}$`; names have 1–80 Unicode characters without
controls. Targets use the real shared `probeguard` URL/literal policy. HTTP query
strings and fragments are rejected to avoid credential-bearing token/cookie
parameters; userinfo is prohibited. Runtime DNS/dial checks stay in the engine.
Defaults: timeout 3000 ms, interval 60 s, failure threshold 3, recovery threshold 1,
certificate days `[14,7,3,1]`. Bounds: 1000–10000 ms, 15–3600 s, failures 1–10,
recoveries 1–5; certificate thresholds are unique positive days, at most 32 entries
and 3650 days each. Store insertion atomically caps monitors at 200.

`Start` owns a 5-second ticker; `Stop` cancels and joins it. `RunDue` works directly
without the ticker. Batches contain at most 50 targets with a context deadline and
supervisor budget of largest timeout plus 2 seconds. Refresh coalesces for 5 seconds.
Disabled monitors are not probed. Missing/inactive modules or open breakers expose
`unknown` while preserving observations, counters and samples; transport failure is
not a synthetic down result. Retention deletes samples older than 30 days once per
UTC day; the exact cutoff is retained. Restart may safely repeat maintenance.

## State, incidents and transactional events

Consecutive down probes reach `down` only at the configured failure threshold.
Consecutive non-down probes recover at the recovery threshold; degraded is a
successful but impaired probe. Interrupted streaks reset the opposing counter.
An incident opens on entering down and closes on recovery. Samples capture raw
probe state even before threshold transition. Duplicate/stale check timestamps and
configuration revisions are fenced before commit; configuration CRUD never writes
scheduler-owned observation columns.

`Store.CommitHealthResult` performs observation CAS, sample insertion, incident
changes, certificate dedup insertion and `Outbox.PublishTx` in one writer transaction.
Any event-publication failure rolls everything back; the transition is retryable.
Outbox polling discovers committed rows, registered consumers receive delivery rows,
and later consumers use the existing durable backfill mechanism. There is no
post-commit publish gap or separate pending-event table/migration.

`health.check.down` / `health.check.recovered` payload:
`monitor_id`, `name`, optional `component_ref`, `state`, `previous`, `checked_at`,
`consecutive_failures`, `error_class`. Status resolves `monitor_id` to health components and accepts deprecated `component_id` payloads. This service omits `component_ref` unless a future component mapping supplies it. Idempotency keys are
`health:<monitor_id>:<down|recovered>:<unix transition seconds>`.

`health.cert.expiring` payload: `monitor_id`, `name`, `days_left`, `threshold`,
`not_after`. Exact verified leaf expiry determines threshold crossing, not rounded
`days_left`. Keys include monitor, threshold and exact expiry. Renewal creates a new
dedup identity. HTTP/TCP and failed TLS probes cannot generate certificate warnings.
Events contain no target URL, host, IP or raw network error. Status maps `down` to `major_outage`, `degraded` to `degraded`, and `up`/`recovered` to `operational`.

## Host and container telemetry (`P3b` Slice 3a)

Forward-only migration `0006_p3b_host_metrics.sql` adds `health_host_metrics` in
Core SQLite (`UNIQUE(node_id, ts)` plus `idx_health_host_metrics_node_ts` and
`idx_health_host_metrics_ts`). Each row stores sanitized node and container
counters (`node_id`, UTC RFC3339 `ts`, `online`, `cpu_percent`, `ram_percent`,
`ram_used_bytes`, `ram_total_bytes`, `disk_percent`, `disk_used_bytes`,
`disk_total_bytes`, `services_total`, `services_healthy`, `containers_total`,
`containers_healthy`, `os_arch`, `hostname`) and never persists `remote_addr`,
secrets, or container environment/command details.

- `HostSnapshotSource` (`FetchHostSnapshots(ctx) ([]HostSnapshot, error)`)
  decouples `internal/healthsvc` unit tests from live network calls.
- `GatewayHostSource` polls `GET <baseURL>/api/v1/nodes` authenticated with
  `X-Synapse-Internal-Token` (`3 s` timeout, redirects disabled, `2 MiB` body
  cap), skips nodes with empty/invalid `node_id` or `last_heartbeat == nil`
  (never fabricating zeroed telemetry), counts services and non-empty
  `container_name` containers, clamps finite percentages to `[0, 100]` and
  non-negative byte counters, and converts `timestamp_unix > 0` to UTC RFC3339
  (falling back to the injected clock only when `timestamp_unix <= 0`).
- `RunHostPoll(ctx)` persists snapshots idempotently via `Store.InsertHostMetric`
  and runs daily 30-day UTC retention (`PruneHostMetricsBefore`, strictly
  `< cutoff`, retaining the exact cutoff row). Upstream gateway errors return
  cleanly without writing synthetic rows. When `HostSource != nil`, `Start(ctx)`
  runs an initial poll inside its owned goroutine and repeats every `30 s`
  (`HostPollInterval`), joining cleanly in `Stop()`.
- `cmd/synapse` attaches `GatewayHostSource` only when `health` is enabled and
  both `--gateway-control-url` (`CORE_GATEWAY_URL`) and an internal token
  (`SYNAPSE_INTERNAL_TOKEN` or `0600` `.synapse-internal.token`) are available.
  Empty or unreachable gateway URLs never block Core startup, and default
  `--modules echo` remains unchanged.

## HTTP API and export

All routes require an authenticated admin/operator session; configuration writes require admin and all non-GET methods enforce existing CSRF checks. JSON responses include `ok` and `mode: shadow`; CSV rows include a `mode` column. Monitors never expose targets, including to admins. PATCH merges prior configuration before strict validation, and IDs cannot change.

- `GET/POST /api/v2/health/monitors`; `GET/PATCH/DELETE /monitors/{id}`.
- `GET /monitors/{id}/samples?limit=1..500`; `GET /incidents` (all open plus last 50 resolved).
- `GET /hosts` (admin/operator; `405` on non-GET): latest persisted `HostMetric` per `node_id` ordered by `node_id ASC` (`"hosts": []` when empty, plus `module_available`).
- `GET /hosts/{node_id}/metrics?limit=1..500` (admin/operator; default `limit=100`; `405` on non-GET; `400` on invalid `node_id` or out-of-range `limit`): newest-first persisted `HostMetric` rows for `node_id`, readable from SQLite even when `HostSource == nil` or `health` is disabled.
- `POST /refresh` (admin/operator, coalesced 5 seconds); disabled module gives `503`, while reads remain `200` from SQLite.
- `GET /export?from=<RFC3339>&to=<RFC3339>&format=json|csv` requires `from < to`, uses UTC `[from,to)`, sample-weighted availability and raw probe state changes. The preceding sample determines whether the first in-window sample is a change. Exports cap at 200 monitors and 10,000 transitions; excess returns `413`, never silent truncation. Narrow the range to retry. Targets and raw errors are omitted.

## Integration acceptance

Authenticated `/api/v2/health` CRUD/samples/incidents/refresh, sanitized JSON/CSV export, role/CSRF/module-off tests, CLI dispatch, opt-in supervisor registration, service lifecycle and monitor-based status compatibility are implemented. The binary smoke uses `--modules echo,widgets,status,health` and proves up/down/outbox delivery; default startup remains echo-only.
