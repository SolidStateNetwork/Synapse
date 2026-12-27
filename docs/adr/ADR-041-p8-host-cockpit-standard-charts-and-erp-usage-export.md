# ADR-041: P8 Host Cockpit, Standard SVG Metric Charts, Optional `LiteLLM`/`Bifrost` Verifier, and `N2` ERP Usage Export (`internal/cockpitsvc`)

- **Status:** Accepted (Slice 3a–3d)
- **Date:** 2026-12-27
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `Z4`, `Z5`, `Z6`, `Z8`, `D1`, `N2`, `N4`, `N7`, `R21`, `ADR-002`, `ADR-004`, `ADR-008`, `ADR-013`, `ADR-018`, `ADR-020`, `ADR-027`, `ADR-030`, `ADR-033`, `ADR-039`, `ADR-040`, `docs/TOOL-REPLACEMENT.md`, `docs/ROADMAP.md`

## Context

Phase `P8` delivers four remaining non-HA capabilities without expanding `modules/workloads` (reserved strictly for `P11` / `ADR-033`) or adding external runtime dependencies (`Z8`, `N7`):
1. `Linux Cockpit` Class `(a)` declarative host service control and OS package upgrade planning (excluding interactive PTY/web-shell execution; `ADR-041` does not retire `TOOL-REPLACEMENT.md`'s interactive PTY requirement or auto-pass its Replacement Gate).
2. `Grafana` Class `(b)` fixed standard metric charts over existing SQLite telemetry tables while leaving ad-hoc dashboards in external Grafana.
3. Optional external `LiteLLM`/`Bifrost` AI gateway read-only health verification (`Z4`, `Z6`, `N7`).
4. `P10`/`N2` deterministic, clean-room tenant usage export (`JSON`/`CSV`, `SHA-256` `content_hash`) for the project owner's external ERP (`ADR-008`, `N2`).

## Decision

Deliver Wave 2D (`P8 Slice 3a–3d`) as a pure-Go Core package `internal/cockpitsvc` (**62nd** first-party Go package) with **`0` `os/exec`**, **`0` `modules/*` imports**, **`0` new `modules/*` directories**, **`0` `go.mod`/`go.sum` changes**, and **`0` diff** across all §3 taboo paths, `cmd/synapse/modules_wiring.go`, `internal/mcp/server.go`, `apps/core-web/**`, `.mjs` shims, `agents/axon/**`, `ui/src/styles.css`, `ui/package*.json`, and `ui/src/__tests__/{i18n,layout}.test.ts`. Default `--modules` remains `echo`.

### 1. Slice 3a — Stateless Evaluators (`internal/cockpitsvc`, stdlib + `internal/probeguard` only)

- **Standard Time-Series Chart Builder (`charts.go`, `Grafana` Class `(b)` boundary):**
  - 6 fixed metrics: `cpu_percent` (`[0,100]`, `%`, avg), `mem_percent` (`[0,100]`, `%`, avg; sourced from `health_host_metrics.ram_percent`), `disk_percent` (`[0,100]`, `%`, avg), `containers_healthy_ratio` (`[0,1]`, `ratio`, avg; omits samples where `containers_total <= 0`, clamps `containers_healthy <= containers_total`), `probe_latency_ms` (`>= 0`, `ms`, avg), and `ai_cost_usd` (`>= 0`, `usd`, summed per bucket via integer micro-USD accumulation).
  - 5 fixed UTC windows aligned to bucket boundaries ending at `floor(now, step) + step` (`[end-window, end)`, including the active UTC bucket): `1h` (`12×5m`), `6h` (`24×15m`), `24h` (`24×1h`), `7d` (`28×6h`), `30d` (`30×24h`).
  - Returns deterministic `ChartSeries` with UTC RFC3339 `bucket_start`/`bucket_end`, nullable `value` (`*float64` when `sample_count == 0`, average for rate/latency metrics and sum for `ai_cost_usd`), `sample_count`, and summary `min`/`max`/`avg`/`latest`/`sum` (dropping non-finite or negative values). Zero ad-hoc SQL or custom query DSL.
- **Declarative Host Service & Upgrade Planner (`planner.go`, `Linux Cockpit` Class `(a)` boundary):**
  - Zero web-shell, zero arbitrary command fields, zero `os/exec`. Closed service action enum: `reload` | `restart`.
  - Validates node IDs/project IDs (`^[a-z0-9][a-z0-9._-]{0,63}$`, no `..`) and `.service` unit names (`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,127}\.service$`, no whitespace/controls/`..`/slashes/leading `-`). Protected units may be registered with server-computed `life_support = 1` for visibility; mutating actions always re-evaluate the deny-list from canonical `unit_name` (never trusting stored flags).
  - **Deterministic `ADR-002` Life-Support Anti-Lockout Floor (`ErrAntiLockout` -> HTTP `422`, non-bypassable even with `approval_id`):** lowercases and strips optional trailing `.service`, blocking `reload`/`restart` on `ssh`, `sshd`, `ssh@*`, `sshd@*`, `openssh*`, `dropbear`, `axon`, `axon*`, `synapse`, `synapse*`, `wg-quick@*`, `proxmox-backup-proxy`, and `proxmox-backup*`.
  - **Autonomy & Checkpoint Policy (`ADR-002`, `ADR-004`):** `reload` requires `TIER_2_WORKSPACE_JAIL` and `RequiresCheckpoint: true` (`RequiresApproval: false`). `restart` and all package upgrades (`mode` in `{security_only, full_minor}`, `reboot_policy` in `{never, maintenance_window}`, optional unique package allowlist `<= 64` matching `^[a-z0-9][a-z0-9.+_-]{0,63}$`) mandate `TIER_3_SUPERVISED`, `RequiresApproval: true`, and `RequiresCheckpoint: true`, computing canonical lowercase 64-hex `SHA-256` `plan_sha256`.
- **Optional `LiteLLM`/`Bifrost` Read-Only Gateway Verifier (`gateway_verifier.go`, `Z4`/`Z6`/`N7`):**
  - Supports `kind` in `{litellm, bifrost}` (`openai_compat` read-only `GET <base_url>/health` and `GET <base_url>/v1/models`).
  - Runs `probeguard.ValidateTargetURL` and rejects fragments, userinfo, zoned IPv6 (`%`), literal `Is4In6()`, and trailing-dot `localhost.`. HTTPS (`TLS 1.2+`, `Proxy: nil`, `DisableKeepAlives: true`, redirects -> `redirect_blocked`, `<= 1 MiB` body cap, `1000..15000 ms` timeout clamp) is default.
  - Plain `http://` requires `AllowLoopbackHTTP: true` and strict loopback host `127.0.0.1`, `::1`, or case-insensitive `localhost` (intentionally rejecting `127.0.0.2` like `internal/coreupdate`). DNS lookup results unmap 16-byte v4-in-v6 slices before `IsLoopback()` and reject any non-loopback address, pinned at dial time via `net.Dialer.Control`. HTTPS `localhost` also requires all resolved addresses to be loopback.
  - Optional Bearer API key is accepted as `[]byte` (`defer clear`), never echoed/logged/persisted. Response exposes only `ok`, `reachable`, `health_status`, `models_status`, `latency_ms`, `model_count`, up to `16` deduplicated & sorted `model_ids` (`^[A-Za-z0-9._:/-]{1,96}$`, stripped of control/secret patterns), and fixed `error_class` enum (`""`, `invalid_request`, `invalid_target`, `blocked_address`, `redirect_blocked`, `auth_error`, `rate_limited`, `timeout`, `tls_error`, `upstream_error`, `bad_response`, `response_too_large`). Zero URL/IP/body/key echoes.
- **Deterministic `N2` Tenant Usage Exporter (`usage_export.go`, `ADR-008`, `N2`):**
  - Schema `synapse.erp-usage-export.v1` over half-open UTC RFC3339/RFC3339Nano window `[period_start, period_end)` (`period_start < period_end`, span `<= 366 * 24h`).
  - Finite non-negative `float64` USD inputs bounded strictly to `<= 9e12` before `int64(math.Round(v * 1e6))` micro-USD conversion; overflow checks on both `total_cost_micro_usd` and `total_ai_units` (`SUM(total_tokens)`). All rows are grouped lexicographically by `(scope, provider_id, provider_kind, model)`, tracking `error_rows` (`error_class != ""`) separately; formatted with `%d.%06d`.
  - Fail-closed clean-room validation (`ErrCleanRoomViolation`) rejects controls, URLs, IPv4/IPv6 literals, local paths, PEM markers, and secret patterns across tenant/scope/provider/model/display labels.
  - Exact CSV column order (`LF` `\n` line endings, RFC 4180 quoting, `'` prefix before values whose original or left-trimmed text starts with `=`, `+`, `-`, `@`, `\t`, `\r`, or `\n`): `tenant_id,period_start,period_end,scope,provider_id,provider_kind,model,request_count,error_rows,total_ai_units,estimated_cost_micro_usd,estimated_cost_usd`. `content_hash` is the lowercase 64-hex `SHA-256` of the exact rendered `JSON` or `CSV` bytes.

### 2. Slice 3b — SQLite `0020_p8_cockpit_usage.sql` & Full Core Service (`LatestSchemaVersion = 20`)

- **Tables (zero column names matching `secret`, `token`, `password`, `key`, `url`, `ip`, `command`, `shell`, `skip_`, `pipeline_`, `script_`, `tip_`; update `store_test.go`, `widgets_status_test.go`, `archive_constraints_test.go`, `coreupdate_gates_constraints_test.go`):**
  - `cockpit_service_units(id, project_id, node_id, unit_name, display_name, autonomy_tier, life_support, last_action, last_status, last_checkpoint_id, last_plan_sha256, updated_at)` — cap `200`, `UNIQUE(node_id, unit_name)`, `last_action IN ('','reload','restart')`, `last_status IN ('registered','reloaded','restarted','failed','blocked')`, `life_support IN (0,1)`, 64-hex-or-empty `last_plan_sha256`.
  - `cockpit_upgrade_plans(id, project_id, node_id, mode, reboot_policy, packages_json, package_count, autonomy_tier, plan_sha256, approval_id, checkpoint_id, status, actor, created_at, applied_at)` — FIFO cap `200`, `mode IN ('security_only','full_minor')`, `reboot_policy IN ('never','maintenance_window')`, `json_valid(packages_json) AND json_type(packages_json)='array' AND length(CAST(packages_json AS BLOB)) BETWEEN 2 AND 8192`, `status IN ('planned','applied','failed')`, 64-hex `plan_sha256`.
  - `cockpit_gateway_checks(id, gateway_id, gateway_kind, display_name, reachable, health_status, models_status, latency_ms, model_count, error_class, checked_at)` — FIFO cap `200`, `gateway_kind IN ('litellm','bifrost')`, `reachable IN (0,1)`, `health_status BETWEEN 0 AND 599`, `models_status BETWEEN 0 AND 599`, `latency_ms >= 0`, `model_count >= 0`, `error_class` CHECK enum matching §1.
  - `erp_usage_exports(id, tenant_id, period_start, period_end, format, total_ai_units, total_cost_micro_usd, host_metric_samples, probe_samples, archive_rollups, row_count, content_hash, actor, created_at)` — FIFO cap `200`, `format IN ('json','csv')`, non-negative integers, 64-hex `content_hash`.
- **Vault Gateway Registry (`scope = "cockpit"`, `purpose = "core:cockpit:gateways"`, key `"gw:" + id`, max `50`):** Stores JSON `{id, kind, display_name, base_url, api_key, allow_loopback_http, enabled, updated_at}` encrypted in Vault (`defer clear` on buffers, `ErrCleanRoomViolation` on `display_name`, blank-preserving `PATCH`, zero URL/key echo in API views).
- **Per-Table `tenant_id` Scoping:** `archive_rollups` filters `tenant_id = ?`; `health_probe_samples` joins `health_monitors` on `monitor_id` with `health_monitors.tenant_id = ?`; per `ADR-008` single-tenant instances, `ai_provider_usage` and `health_host_metrics` aggregate all instance rows inside `[period_start, period_end)` (timestamps normalized to UTC RFC3339 before comparison).
- **Core Service (`internal/cockpitsvc`, strict `N4` imports: stdlib + `internal/{audit,events,probeguard,store}`):** `ApprovalVerifier` binds `(project_id, action: "cockpit.service.restart"|"cockpit.upgrade.apply", target_id: unit_id|plan_id, plan_sha256, approval_id)`. Mandatory `CheckpointCoordinator` (`ADR-004`), closed-by-default `CockpitApplier`, transactional DB + `Outbox.PublishTx`, and `audit_logs`.

### 3. Slice 3c — Closed-by-Default Runtime, `synapse usage export` CLI & `/api/v2` HTTP API

- **`cmd/synapse/cockpit_runtime.go` (`0` `os/exec`, `0` diff in `cmd/synapse/modules_wiring.go`):** Dedicated `cockpitCheckpointCoordinator` recording actor `"cockpitsvc"`. `SYNAPSE_COCKPIT_FAKE_RUNTIME_URL` (loopback-pinned, `5s` timeout, redirects blocked, `1 MiB` cap, fail-closed startup error without fallback) serves `/services/apply`, `/upgrades/apply`, and `/approval/verify` (`{"approved": true}`). `SYNAPSE_COCKPIT_LOCAL_MANIFEST_DIR` (`"1"` -> `<DataDir>/cockpit-manifests` or non-symlink abs path) uses `os.OpenRoot` `0700`/`0600` atomic writes (`Approvals: nil` closed by default). Startup conflict error if both env vars are set. `SYNAPSE_COCKPIT_ALLOW_LOOPBACK_HTTP=1` opts in to loopback `LiteLLM`/`Bifrost` probes.
- **CLI `synapse usage export` (`cmd/synapse/usage_cmd.go`):** `--data-dir`, `--tenant-id`, `--from`/`--period-start`, `--to`/`--period-end`, `--format json|csv`, `--json`, `--persist`; zero CLI secret flags (`R21`), deterministic stdout.
- **HTTP Routes (direct `Cache-Control: no-store` without `"mode":"shadow"` wrapping, `hasMCPOrBearerAuthHeader` `401`, `422` never `401`, disabled-gateway probes return `ErrGatewayDisabled` -> `422`, nil cockpit service returns `503` on all routes, `1 MiB` `413` on all JSON POST/PATCH routes incl. `/probe`, `DisallowUnknownFields` `400`, `30s+5s` deadlines, `limit` outside `1..200` -> `400`, `DELETE`/re-apply on `applied` upgrade plan -> `409`, `POST /gateways/{id}/probe` returns `200` with `ok:false`/`error_class` on upstream errors, read-only `GET /usage-export/download` with slug-sanitized CRLF-free `Content-Disposition`, `GET /gateways` returns `200` with `gateways: []` when Vault is unavailable):**

| Route | Methods | Role | Status Codes |
| :--- | :--- | :--- | :--- |
| `/api/v2/cockpit`, `/api/v2/cockpit/status` | `GET` | `operator`/`admin` | `200`, `401`, `405`, `500`, `503` |
| `/api/v2/cockpit/charts?metric=&window=&node_id=[&tenant_id=]` | `GET` | `operator`/`admin` | `200`, `400`, `401`, `405`, `500`, `503` |
| `/api/v2/cockpit/services` (`?project_id=&node_id=&limit=`) | `GET` / `POST` | `operator`/`admin` / `admin`+CSRF | `200`/`201`, `400`, `401`, `403`, `405`, `409`, `413`, `422`, `500`, `503` |
| `/api/v2/cockpit/services/{id}` | `DELETE` | `admin`+CSRF | `200`, `400`, `401`, `403`, `404`, `405`, `500`, `503` |
| `/api/v2/cockpit/services/{id}/action` | `POST` | `admin`+CSRF | `200`, `400`, `401`, `403`, `404`, `405`, `409`, `413`, `422`, `500`, `502`, `503` |
| `/api/v2/cockpit/upgrades` (`?project_id=&limit=`) | `GET` / `POST` | `operator`/`admin` / `admin`+CSRF | `200`/`201`, `400`, `401`, `403`, `405`, `409`, `413`, `422`, `500`, `503` |
| `/api/v2/cockpit/upgrades/{id}` | `DELETE` | `admin`+CSRF | `200`, `400`, `401`, `403`, `404`, `405`, `409`, `500`, `503` |
| `/api/v2/cockpit/upgrades/{id}/apply` | `POST` | `admin`+CSRF | `200`, `400`, `401`, `403`, `404`, `405`, `409`, `413`, `422`, `500`, `502`, `503` |
| `/api/v2/cockpit/gateways` (`?gateway_id=&check_limit=&limit=`) | `GET` / `POST` | `operator`/`admin` / `admin`+CSRF | `200`/`201`, `400`, `401`, `403`, `405`, `409`, `413`, `422`, `500`, `503` |
| `/api/v2/cockpit/gateways/{id}` | `PATCH` / `DELETE` | `admin`+CSRF | `200`, `400`, `401`, `403`, `404`, `405`, `413`, `422`, `500`, `503` |
| `/api/v2/cockpit/gateways/{id}/probe` | `POST` | `admin`+CSRF | `200`, `400`, `401`, `403`, `404`, `405`, `413`, `422`, `500`, `503` |
| `/api/v2/usage-export` (`?tenant_id=&limit=1..200`) | `GET` / `POST` | `operator`/`admin` / `admin`+CSRF | `200`/`201`, `400`, `401`, `403`, `405`, `413`, `422`, `500`, `503` |
| `/api/v2/usage-export/download?format=json\|csv&period_start=&period_end=[&tenant_id=]` | `GET` | `operator`/`admin` | `200` (raw attachment, `nosniff`, `no-store`, `X-Synapse-Content-SHA256`), `400`, `401`, `405`, `422`, `500`, `503` |

### 4. Slice 3d — Bilingual Embedded `Cockpit` Tab (`TabID = "cockpit"`)

- Pure React 19 + existing CSS custom properties (`0` diff on `ui/src/styles.css`, `ui/package*.json`, `ui/src/__tests__/{i18n,layout}.test.ts`), informal German `"du"` (`0` formal `"Sie"`), accessible pure SVG charts (`<svg role="img" aria-labelledby="...">` + `<title>`/`<desc>`) + `.syn-table.syn-table-stack` summaries, write-only `LiteLLM`/`Bifrost` form (`type="password"` URL & API key cleared on submit), `admin`-only per-gateway Enable/Disable toggle (`PATCH /api/v2/cockpit/gateways/{id}` sending `{ "enabled": boolean }` only while preserving write-only Vault credentials, with loading guard, inline error alert, and accessible `aria-label` matching the visible label text per WCAG 2.1 SC 2.5.3), ARIA `TIER_3` approval dialog (`#cockpit-confirm-approval-id`, Tab/Shift+Tab focus trap, focus restoration, Escape-dismissible, zero 64-hex digest echo) for service restarts & upgrade applies plus secret-free `ConfirmModal` for deletions, dual-role `N2` usage export (`JSON`/`CSV`), `runtimeErrors.ts` extraction, `ui/src/__tests__/cockpitHelpers.test.ts` (imported via `viewHelpers.test.ts`), deterministic `internal/ui/static/` rebuild, and `scripts/ui-check/` expansion (`views.test.mjs`: `372`, `README.md`) to **`372/372 clean`** (`15/15` role checks `ok`, `cockpit`, `cockpit-edit`, `cockpit-confirm`).

## Verification

- `Slice 3a`: Goldfish Mode 1 `spec-audit` pre-code; `-race -cover >= 90%` on `internal/cockpitsvc` (charts, anti-lockout deny-list incl. `sshd@`, gateway SSRF/redirect/loopback DNS/4-in-6, micro-USD overflow, CSV formula neutralization, clean-room) and `internal/gatecheck` (PR cleanup `Track8CleanRoomNote`); 4-module `go vet`, 4-platform `CGO_ENABLED=0` build, lexicon/inventory/render/skills/unittest, `apps/core-web` `npm test`, zero-secret & taboo checks.
- `Slice 3b`: `0020` forbidden-column/CHECK/FIFO/v19->v20 upgrade & checksum tamper tests; `internal/store` & `internal/cockpitsvc >= 90%` `-race`.
- `Slice 3c`: `cockpit_runtime.go` env-conflict/symlink/`{"approved":true}`/redirect tests, `Content-Disposition` CRLF, `hasMCPOrBearerAuthHeader` `401`, `422` never `401`, `30s+5s` deadlines, `cockpit_smoke_test.go` (`CGO_ENABLED=0` binary + CLI/HTTP `content_hash` parity + `--verify-audit` + leak scan).
- `Slice 3d`: `cockpitHelpers.test.ts`, `ui/` double deterministic build + drift check, `scripts/ui-check/` `372/372`, and `>= 8` visually inspected `1440`/`390` PNG screenshots.

## Consequences

- Operators gain declarative host service/upgrade planning, 6 fixed standard metric charts, optional `LiteLLM`/`Bifrost` verification, and deterministic `N2` ERP usage exports with zero `os/exec` surface, zero web-shell risk, and zero impact on `modules/workloads` (`P11`).

## Alternatives Considered

- **Adding `modules/workloads` in P8:** Rejected (strictly reserved for `P11` / `ADR-033`).
- **Allowing arbitrary `systemctl` / shell commands via WebUI:** Rejected (`ADR-002` & Class `(a)` declarative boundary).
- **Embedding Grafana or `LiteLLM`/`Bifrost` directly:** Rejected (`Z4`, `Z8`, `N7`, `docs/TOOL-REPLACEMENT.md`).
- **HTTP `401` on anti-lockout or gateway auth failures:** Rejected (collides with Core session auth).
