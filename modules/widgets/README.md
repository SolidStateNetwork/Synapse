# Module: `widgets`

- **Status:** `IMPLEMENTED (P3a, shadow mode)` — opt-in via `synapse --modules echo,widgets,status` ([`ADR-026`](../../docs/adr/ADR-026-p3a-widgets-status-shadow-modules.md))
- **Phase:** `P3` (Permanent launchpad & status board for external class `(b)` and `(c)` tools, [`ADR-012`](../../docs/adr/ADR-012-widgets-module-for-external-tools.md))
- **Replaces:** None directly (`D5`); links retained external services (e.g., Grafana, Vaultwarden, NetBird, Proxmox, Traefik, AdGuard Home, ERP, IT-Tools).

## Purpose & Configuration Contract

Configurable external tool tiles, manageable via the embedded UI or an atomic JSON import (`POST /api/v2/widgets/import`, at most `200` tiles, no server file paths):
- `id`, `title`, `url` (target link), `icon` (name only, no image URLs), `category`, `sort_order`
- `open_mode`: `"new_tab"` *(default)* | `"same_tab"`
- `auth_hint`: `"none"` | `"vpn"` | `"sso"` | `"login"` *(informational badge only)*
- `status_check`: `none` | `http` | `api` *(URL, expected status `100`–`599`, timeout `1000`–`10000 ms`, interval `15`–`3600 s`)*
- `roles`: RBAC roles permitted to view the tile (empty = `admin` and `operator`)

## What Runs Where (`P3a`)

| Layer | Responsibility |
| :--- | :--- |
| **Core** (`internal/widgetsvc`, `internal/store`, `/api/v2/widgets*`) | Validation, CRUD, role filter, `widgets_items` + `widgets_ping_cache` persistence, scheduler (`5 s` tick, due tiles batched `<= 50`), coalesced manual refresh (`5 s`), audit (`widgets.created`/`updated`/`deleted`/`imported`), and outbox events |
| **Module** (`synapse module widgets`) | Stateless probe engine: `GET /manifest` (`rights: []`), `GET /healthz`, `POST /v1/probe` (always `200`, one result per target) |

The Core calls `/v1/probe` through `Supervisor.CallJSONWithTimeout` (budget = largest timeout + `2 s`). If the module is not running or its breaker is open, the cache is left untouched and tiles read as `unknown` with the note `module_unavailable`; `POST /api/v2/widgets/refresh` answers `503`.

## Hard Security & Isolation Rules

1. **Server-Side Ping Only:** Probes run in the module with strict timeouts (max `8` in parallel); an unreachable target marks only its own tile `offline`.
2. **SSRF Guard:** `http`/`https` only, no userinfo, no environment proxies, no redirects, strict TLS, and a dial-time IP check blocking unspecified, multicast, and link-local ranges (incl. cloud metadata). Loopback and private ranges stay allowed for internal tools.
3. **No Leaks:** Results carry only `state`, `http_status`, `latency_ms`, `checked_at`, and a fixed `error_class` (`dns`, `connect`, `timeout`, `tls`, `status_mismatch`, `blocked`, `invalid`, `other`), never raw errors, URLs, hosts, or IPs.
4. **Zero Credentials & No Iframes:** No fields for passwords, tokens, or cookies (unknown JSON fields are rejected); tiles are links only.
5. **AI Read-Only:** The future `ai` assistant may inspect widget metadata/status but never create, edit, or delete widgets.

## Contract, Data & Events

- **Contract:** [`module.v1`](../../docs/contracts/module.v1.md); imports only the stdlib and `internal/modulecontract` (`N4`).
- **Tables (Core):** `widgets_items`, `widgets_ping_cache` (migration `0004`).
- **Events (Core):** `widgets.target.offline` (any state -> `offline`) and `widgets.target.online` (`offline` -> `online`); payload `{id, title, category, previous, state, checked_at}` without URLs.
- **Non-Goals:** No credential proxying, no SSO identity provider, no iframe embedding.
