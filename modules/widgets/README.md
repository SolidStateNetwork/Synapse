# Module: `widgets`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P3` (Permanent launchpad & status board for external class `(b)` and `(c)` tools, [`ADR-012`](../../docs/adr/ADR-012-widgets-module-for-external-tools.md))
- **Replaces:** None directly (`D5`); links retained external services (e.g., Grafana, Vaultwarden, NetBird, Proxmox, Traefik, AdGuard Home, ERP, IT-Tools).

## Purpose & Configuration Contract (`module.v1`)

Persists configurable external tool tiles in the `Store` (manageable via UI or declarative file import) with fields:
- `id`, `title`, `url` (target link), `icon`, `category`, `sort_order`
- `open_mode`: `"new_tab"` *(default)* | `"same_tab"`
- `auth_hint`: `"none"` | `"vpn"` | `"sso"` | `"login"` *(informational badge only)*
- `status_check`: `none` | `http` *(URL, expected status, timeout, interval)* | `api` *(public health endpoint)*
- `roles`: RBAC roles permitted to view the tile

**Hard Security & Isolation Rules:**
1. **Server-Side Ping Only:** `widgets` probes targets server-side with strict timeouts and caches results; an unreachable target marks only that single tile `"offline"` while the module stays healthy.
2. **Zero Credentials:** Never stores passwords, bearer tokens, or session cookies; login always occurs in the target system.
3. **No Iframes:** External tools are strictly linked, never embedded in `<iframe>` elements.
4. **AI Read-Only:** The `ai` assistant may inspect widget metadata/status but never create, edit, or delete widgets.

## Contract, Data & Non-Goals

- **Contract:** [`module.v1`](../../docs/contracts/module.v1.md) (`/healthz`, `/manifest`, version).
- **Tables / Events:** `widgets_items`, `widgets_ping_cache`; emits `widgets.target.offline`, `widgets.target.online`.
- **Non-Goals:** No credential proxying, no SSO identity provider, and no iframe embedding.
