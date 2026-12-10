# Module Contract Specification — `module.v1`

> **Status:** `IMPLEMENTED (P2b)` — Enforced by `internal/modules` (Supervisor), `internal/modulecontract` (wire SDK & reusable contract test suite), and `modules/echo` (reference contract module).

## 1. Purpose

`module.v1` defines the process, transport, health, event, and permission boundary between the **Synapse Core supervisor** and every functional module (`health`, `panic`, `backup`, `security`, `edge`, `deploy`, `stacks`, `logs`, `alerts`, `notify`, `status`, `archive`, `ai`, `widgets`). Its primary goal is **fault containment** (`Z3`): a module crash, hang, or version mismatch must never crash the Core or unaffected modules.

## 2. Execution & Packaging Model

- **Single Binary, Separate Process:** In default standalone deployments (`ADR-010`), the Core supervisor spawns each enabled module as an isolated child process of the same static `synapse` binary (for example `synapse module health`), or connects to an equivalent isolated container in Compose deployments.
- **No In-Process Plugins (`N4`):** Go `plugin` (`.so`) loading and cross-module Go package imports are prohibited. Shared wire types live exclusively in a small internal contract SDK package.
- **Feature Flags:** Each module can be enabled, disabled, or restarted independently via per-module feature flags without restarting the Core.

## 3. Module Manifest (`/manifest`)

Every `module.v1` process exposes a declarative manifest containing:

| Field | Type | Description |
| :--- | :--- | :--- |
| `name` | `string` | Canonical module identifier (e.g. `"health"`, `"widgets"`, `"panic"`). |
| `version` | `string` | Semantic version of the module build (e.g. `"3.0.0"`). |
| `contract_version` | `string` | Contract identifier (`"module.v1"`). |
| `rights` | `string[]` | Declared capability scopes requested from Core (`"events:consume"`, `"nodes:read"`, `"vault:subkey:<module>"`, `"store:namespace:<module>"`). |
| `ui_entries` | `object[]` | Navigation metadata surfaced in the embedded SPA (`{ "id": string, "title": string, "route": "/...", "category"?: string }`). |

## 4. Transport & Mandatory HTTP Endpoints

- **Transport:** `HTTP/1.1` + `JSON` bound exclusively to a local Unix domain socket (default in standalone mode) or `127.0.0.1` loopback port (in container mode). External clients never talk directly to module sockets; all external HTTP and MCP calls traverse Core authentication, RBAC, and audit middleware.
- **Endpoints:**
  - `GET /healthz` — Fast liveness/readiness check returning module status (`ok` / `degraded`), `name`, `version`, and `contract_version`.
  - `GET /manifest` — Returns the static `module.v1` manifest above.
  - `/v1/...` — Module-specific JSON API endpoints invoked by the Core client (and by `ai` MCP tools via Core routing), returning standard JSON envelopes (`{"ok": true, ...}` on success and `{"ok": false, "error": "<message>"}` on error).

## 5. Event Delivery & Durable Outbox (`ADR-011`)

- Modules publish and consume domain events through the Core event bus backed by the `events` outbox table (`id`, `topic`, `payload`, `created_at`, and per-consumer acknowledged cursor).
- Core pushes new events via `POST /v1/events` over the module's local connection carrying header `X-Synapse-Idempotency-Key` and JSON envelope `{ "event_id": int64, "tenant_id": string, "topic": string, "idempotency_key": string, "payload": object, "created_at": string }`; modules deduplicate by `idempotency_key` and return `{ "ok": true, "acked": true, "deduplicated": bool, "event_id": int64, "idempotency_key": string, "total_unique": int64 }`. Unacknowledged deliveries retry with bounded exponential backoff and move to `dead_letter` after `max_attempts` (default `5`) so zero events are lost across restarts (`R8`).

## 6. Version Compatibility (`N` / `N-1`)

- Core accepts modules speaking contract version `N` and `N-1`, allowing individual module updates and staged rollbacks without simultaneous lockstep upgrades across optional container modules.

## 7. Failure Handling, Timeouts & Circuit Breaker

- Core calls every module strictly through a resilient HTTP client enforcing per-request timeouts and a circuit breaker.
- If `/healthz` fails, requests time out, or the child process exits unexpectedly:
  1. Core opens the circuit breaker for that module and renders its UI tile/section as `"degraded"` instead of returning `500` across the dashboard.
  2. The supervisor applies bounded exponential-backoff restarts and records a structured event in the audit/health log.
- **Break-Glass Exception (`Z5`):** `panic` and `health` retain direct operational paths that remain usable even if the embedded web UI or `ai` module is unavailable, plus a local CLI path on managed nodes when Core is unreachable.

## 8. Rights & Security Guardrails

- Modules receive least-privilege access scoped to their declared `rights` (`tenant_id`-aware `Store` namespace, explicitly permitted secret keys from Vault, and audited `axon` RPC calls).
- Mutating operations triggered on behalf of users or AI tools remain subject to Synapse's 3 autonomy tiers, Pre-Flight Checkpoints, secret scrubbing, and SHA-256 hash-chained audit trail. On child spawn, the Core supervisor scrubs parent master/internal secrets from the environment, injects a per-process 256-bit `SYNAPSE_MODULE_TOKEN` verified in constant time on every request via `X-Synapse-Module-Token`, rejects any unapproved or cross-module right (`vault:subkey:<other>`), and injects exclusively the module's own `HKDF-SHA256` Vault subkey (`module:<name>:<slot>`) when `vault:subkey:<name>` is granted.
