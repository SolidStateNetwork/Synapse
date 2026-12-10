# Module Contract Specification — `module.v1`

> **Status:** `DRAFT, not implemented` (`P0` documentation placeholder — no `.proto` or `.go` code in this slice; implementation scheduled for `P2`).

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
| `rights` | `string[]` | Declared capability scopes requested from Core (`[OPEN]`: exact capability taxonomy finalized in `P2`). |
| `ui_entries` | `object[]` | Navigation metadata, status card descriptors, and route prefixes surfaced in the embedded SPA (`[OPEN]`: exact JSON fields finalized in `P2`). |

## 4. Transport & Mandatory HTTP Endpoints

- **Transport:** `HTTP/1.1` + `JSON` bound exclusively to a local Unix domain socket (default in standalone mode) or `127.0.0.1` loopback port (in container mode). External clients never talk directly to module sockets; all external HTTP and MCP calls traverse Core authentication, RBAC, and audit middleware.
- **Endpoints:**
  - `GET /healthz` — Fast liveness/readiness check returning module status (`ok` / `degraded`), `name`, `version`, and `contract_version`.
  - `GET /manifest` — Returns the static `module.v1` manifest above.
  - `/v1/...` — Module-specific JSON API endpoints invoked by the Core client (and by `ai` MCP tools via Core routing). `[OPEN]`: exact envelope and error-code schema finalized in `P2`.

## 5. Event Delivery & Durable Outbox (`ADR-011`)

- Modules publish and consume domain events through the Core event bus backed by the `events` outbox table (`id`, `topic`, `payload`, `created_at`, and per-consumer acknowledged cursor).
- Core pushes or streams new events over the module's local connection; after any module restart, the module resumes reading from its last acknowledged event `id` so zero events are lost (`R8`).
- `[OPEN]`: Exact JSON payload envelope, idempotency-key header, and dead-letter retry threshold finalized in `P2`.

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
- Mutating operations triggered on behalf of users or AI tools remain subject to Synapse's 3 autonomy tiers, Pre-Flight Checkpoints, secret scrubbing, and SHA-256 hash-chained audit trail. `[OPEN]`: Exact capability token or socket-peer auth handshake finalized in `P2`.
