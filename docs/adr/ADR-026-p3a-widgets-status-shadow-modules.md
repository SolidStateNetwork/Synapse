# ADR-026: P3a `widgets` and `status` as Read-Only Shadow Modules with Core-Mediated Persistence

- **Status:** Accepted
- **Date:** 2026-12-13
- **Deciders:** the project owner
- **Plan Reference:** `D5`, `ADR-011`, `ADR-012`, `ADR-013`, `docs/contracts/module.v1.md`

## Context

`P3` starts the first productive `module.v1` modules. `module.v1` reserves `store:namespace:<module>` as a right, but no Store broker for module processes exists, and `N4` forbids modules from importing `internal/store` or `internal/vault`. The status page must stay strictly sanitized, Uptime Kuma, Beszel, and the legacy public-status exporter must keep running until a Replacement Gate passes, and `health` (the planned event source for `status`) is not built yet.

## Decision

1. **Core-mediated persistence:** Schema (`0004_p3a_widgets_status.sql`) and data access stay in the Core (`internal/store`, `internal/widgetsvc`, `internal/statussvc`). `modules/widgets` and `modules/status` are stateless engines without DB, Vault, or imports beyond the stdlib and `internal/modulecontract`. Table names from the module READMEs are kept.
2. **Opt-in shadow mode:** Both modules are registered and started only via `--modules echo,widgets,status`; the default stays `echo`. Every `/api/v2/status/*` response carries `"mode":"shadow"`. No unauthenticated or public endpoint is added; `GET /api/v2/status/pages/{slug}/snapshot` is an authenticated preview of the sanitized public view.
3. **Least privilege:** `widgets` declares no rights and gets no Vault subkey (credentials are never stored). `status` declares only `events:consume`; no `nodes:read`.
4. **SSRF policy for probes:** Only `http`/`https`, no userinfo, no proxies, no redirects, strict TLS verification, a dial-time `Control` hook re-checking the resolved IP (DNS rebinding), and blocked unspecified, multicast, and link-local ranges (incl. cloud metadata and IPv4-mapped forms). Loopback and private ranges stay allowed because the targets are internal tools. Results expose only a fixed `error_class` enum.
5. **Long probes:** `Supervisor.CallJSONWithTimeout` overrides the per-call timeout (context and `http.Client`) with unchanged breaker semantics; the `2 s` default for `/healthz` and events is untouched.
6. **Provisional `health` contract:** `health.check.down` / `health.check.recovered` use the provisional payload `{"component_id":"<status component id>"}` until `P3b` aligns it with the real `health` schema.

## Consequences

- Modules stay crash-isolated and replaceable while the Core owns migrations, audit, and outbox events (`widgets.target.offline|online`, `status.snapshot.published`).
- Uptime history bars are not part of `P3a` (follow-up with `health` in `P3b`); no legacy tool is replaced or switched off here.
- **Open:** no TLS "insecure skip verify" switch exists; self-signed internal targets report `tls` until a reviewed option is decided.

## Alternatives Considered

- **Build a Store broker for modules now:** Rejected as scope creep for `P3a`; revisit when a module needs private state.
- **Allow modules to open SQLite directly:** Rejected; violates `N4` and the single-writer model of `ADR-020`.
- **Publish a public status route immediately:** Rejected until the Replacement Gate (14-day parallel run, alert drill, rollback plan, owner sign-off).
