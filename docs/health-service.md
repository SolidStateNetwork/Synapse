# Health Core Service Integration

The `internal/healthsvc` service is usable independently of the embedded UI and AI.
It is not yet activated by `cmd/synapse`; authenticated API/export, supervisor wiring
and status consumer compatibility belong to the next integration part. Full Slice1
and P3b remain open. Default modules remain `echo`; no monitoring tool is retired.

## Dependencies and public API

`New(Config) (*Service, error)` requires `Store *store.Store`, `Audit Audit` and
`Outbox Outbox`. `ModuleCaller ModuleCaller` may be nil for offline reads;
`Clock Clock` defaults to `time.Now`. Dependency implementations must support
concurrent reads/calls. The service serializes CRUD and probe runs internally.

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
`Incidents(ctx)`, `RunDue(ctx)`, `Refresh(ctx)`, `Start(ctx)` and `Stop()`.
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
`consecutive_failures`, `error_class`. This service omits `component_ref`; next-step
status integration resolves monitor IDs to components. Idempotency keys are
`health:<monitor_id>:<down|recovered>:<unix transition seconds>`.

`health.cert.expiring` payload: `monitor_id`, `name`, `days_left`, `threshold`,
`not_after`. Exact verified leaf expiry determines threshold crossing, not rounded
`days_left`. Keys include monitor, threshold and exact expiry. Renewal creates a new
dedup identity. HTTP/TCP and failed TLS probes cannot generate certificate warnings.
Events contain no target URL, host, IP or raw network error. Existing provisional
status consumers are not changed in this part.

## Next integration acceptance

Add authenticated `/api/v2/health` CRUD/samples/incidents/refresh and sanitized
JSON/CSV export, role/CSRF/module-off tests, CLI module dispatch, opt-in supervisor
registration and service lifecycle. Update status to resolve `monitor_id`, retaining
legacy `component_id` compatibility. Then run the actual binary up/down/outbox smoke
with `--modules echo,widgets,status,health`; the current real-engine service test is
not a substitute for that still-pending end-to-end wiring acceptance.
