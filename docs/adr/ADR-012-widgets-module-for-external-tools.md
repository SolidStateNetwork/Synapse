# ADR-012: Dedicated `widgets` Module for External Tool Links and Health Tiles (`D5`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D5`, `E6`

## Context

Even under "build over buy" (`Z0`), several class `(b)` and `(c)` systems remain permanently outside Synapse (for example reverse proxies, password managers, hypervisors, mesh VPN consoles, custom Grafana dashboards, and ERP applications). Operators still need a single cockpit entry point showing live reachability and auth context for those tools without leaking credentials or embedding cross-origin frames.

## Decision

Introduce a permanent `widgets` module (`module.v1`) managing configurable external tool tiles (`id`, `title`, `url`, `icon`, `category`, `sort_order`, `open_mode`, `auth_hint`, `status_check`, `roles`) persisted in the `Store` and importable via UI or file. Health checks execute strictly server-side with timeouts and caching; widgets never store credentials, tokens, or cookies, never embed external tools via `<iframe>`, and are read-only to the AI assistant.

## Consequences

- Gives operators one unified launchpad and live status board for all retained `(b)`/`(c)` infrastructure tools from `P3` onward.
- Prevents credential leakage, clickjacking/CSP conflicts from iframes, and cascading failures (an unreachable target marks only its own tile `"offline"`).

## Alternatives Considered

- **Embed external web UIs inside `<iframe>` tabs:** Rejected due to `X-Frame-Options`/CSP breakage and session/security risks.
- **Store third-party login credentials inside widgets for auto-login:** Rejected; authentication always stays in the target tool or SSO/VPN layer.
