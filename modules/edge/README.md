# Module: `edge`

- **Status:** `IMPLEMENTED (P7 Slice 3a–3d, opt-in; stateless engine, Core 0015_p7_edge.sql, internal/edgesvc, CLI/supervisor, EdgeApplier, /api/v2/edge/* shadow API & bilingual embedded Edge UI)`
- **Phase:** `P7` (followed by Replacement Gate for legacy certificate monitoring)
- **ADR:** [`ADR-036`](../../docs/adr/ADR-036-p7-edge-control-adapters-and-certificate-monitor.md)
- **Replaces / Integrates:** Class `(c)` control/visibility adapters for `Traefik`, `NetBird`, `AdGuard Home`, and external DNS provider APIs (`[DO NOT BUILD]` engines) + Class `(a)` shadow sub-item for the legacy certificate-renewal monitor ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Provides the stateless, shell-free, fail-isolated `module.v1` edge control planning, SSRF-guarded Class `(c)` adapter status inspection, and TLS certificate expiry evaluation engine (`package edge`, `rights: []`, Go standard library + `internal/modulecontract` + `internal/probeguard` only, `0` `os/exec`, `0` SQLite/Vault access).

## Contract & Endpoints (`Slice 3a`)

Implements [`module.v1`](../../docs/contracts/module.v1.md) with `Cache-Control: no-store` on every response, constant-time `X-Synapse-Module-Token` verification (`SYNAPSE_MODULE_TOKEN` env var; `--token` fallback only when env is empty for local/test runs), strict `DisallowUnknownFields()` + trailing-token JSON decoding (`413` over `1 MiB`), JSON `{"ok":false,"error":"..."}` error envelopes (`404` on unknown routes incl. `/v1/events`), and `0600` Unix domain socket (`--listen-unix` / `--socket`) or loopback-only TCP (`--listen-tcp` / `--listen`) transport:

- `GET /healthz` and `GET /manifest` (`rights: []`, `ui_entries: [{"id":"edge","title":"Edge & DNS","route":"/modules/edge"}]`; `title` is fallback metadata localized by `id` in `Slice 3d`)
- `POST /v1/plan-route` — HTTP `200` (`valid`, non-nil `violations`) validating reverse-proxy route upserts/deletes (RFC FQDN, safe `path_prefix` rejecting `%2e`/`%2f`/`%5c`, protected ports `22`/`51820`/`8443` on `upsert`; `delete` allows `upstream_port: 0`, protected ports, and `tls_mode: ""` while requiring `domain` and `upstream_service`), setting `requires_checkpoint: true`, assigning `TIER_3_SUPERVISED` / `TIER_2_WORKSPACE_JAIL`, and hashing the canonical plan envelope only when valid.
- `POST /v1/plan-dns` — HTTP `200` (`valid`, non-nil `violations`) validating DNS record upserts/deletes (`A`/`AAAA`/`CNAME`/`TXT`, strict zone scoping, apex `@` CNAME prohibition, no wildcards, delimiter-anchored secret-free `TXT`, no `proxied` on `TXT`, `same_record_noop`; `delete` relaxes `value`/`ttl_seconds`/`proxied` for remediation), never echoing `value`, `normalized_record`, or `previous_record` when `!valid`, setting `requires_checkpoint: true`, assigning autonomy tier, and hashing the canonical plan envelope only when valid.
- `POST /v1/adapter-status` — read-only `GET` status inspector (`traefik` `/api/overview`, `netbird` `/api/peers`, `adguard` `/control/status`, `dns_api` `/v1/zones`) guarded by `internal/probeguard` plus empty query/fragment/base-path checks (`Proxy: nil`, TLS `1.2+`, `DisableKeepAlives: true`, `dialer.Timeout = timeout`, `3xx` -> `"redirect_blocked"`, credentials rejected over non-loopback `http://` including dial-time loopback verification for `"localhost"`, `<= 1 MiB` cap, `[]byte` `defer clear` credentials, fixed `error_class`, zero secret/URL/IP/peer-key/raw-body echo).
- `POST /v1/evaluate-certificates` — evaluates `0..500` certificates (`> 500` -> `400`) against required `now_utc` (echoed normalized RFC3339 UTC), `warn_days` (`0 -> 30`, `1..365`), and `critical_days` (`0 -> 7`, `1..warn_days`), accepting optional `monitor_id` (`internal/healthsvc.CertificatePayload`), using exact `notAfter.Sub(now)` thresholds and `math.Floor` `days_left`, clearing invalid `not_after`, and returning non-nil `results` and summary counts.

## Core Integration, CLI/API & Planned UI (`Slice 3b–3d`)

- **Tables (`Slice 3b`, delivered, `0015_p7_edge.sql`):** Secret-free `edge_adapter_targets`, `edge_routes`, `edge_dns_records`, `edge_certificates` via taboo-safe `internal/edgesvc` (public Vault APIs with `scope = "edge"`, `purpose = "module:edge:adapters"`, `N4` production imports strictly stdlib + `internal/{audit,events,modulecontract,probeguard,store}`, and symlink-jailed read-only legacy `Domains.json` import).
- **Events (`Slice 3b–3c`, delivered):** Core `internal/edgesvc` registers the opt-in in-process `"module:edge"` outbox consumer for `health.cert.expiring` (`internal/healthsvc`) (keeping `modules/edge` `rights: []` with no `POST /v1/events`) and emits `edge.route.updated`, `edge.dns.changed`, `edge.cert.renewed` transactionally via `Outbox.PublishTx`.
- **CLI/API (`Slice 3c`, delivered, opt-in):** `--modules ...,edge` registers `synapse module edge` (`default --modules` stays `echo`), closed-by-default `EdgeApplier` (`cmd/synapse/edge_runtime.go`, zero `os/exec`; opt-in loopback-only `SYNAPSE_EDGE_FAKE_RUNTIME_URL`, symlink-jailed `0700`/`0600` `SYNAPSE_EDGE_LOCAL_MANIFEST_DIR`, `SYNAPSE_EDGE_ALLOW_LOOPBACK_HTTP=1` for loopback HTTP adapter probing), and authenticated `"mode": "shadow"` `/api/v2/edge` + `/api/v2/edge/*` endpoints (`status`, `adapters` with atomic `PATCH` & `probe`, `routes` rejecting `node_id` change on applied rows, `dns`, `certificates` reserving `:id = "evaluate"` + `renew`, `import-legacy` omitting `source_file`).
- **UI (`Slice 3d`, delivered):** Bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`, `155` keys / `1664` total) embedded Edge shadow tab (`ui/src/{edgeApi,edgeHelpers,shadowSnapshot,App}.ts*`, `ui/src/i18n/edge{En,De}.ts`, `ui/src/components/Edge{Views,Forms,ActionsForms}.tsx` -> `internal/ui/static/`), `292/292` `scripts/ui-check/` matrix (`10/10` role checks `ok`), reusing the shared `503` `"pre-flight checkpoint unavailable"` localization string (`stacks.err_checkpoint_unavailable`).

## Verification

- `go test -race -cover ./modules/edge ./internal/probeguard ./internal/modulecontract` (`>= 92%` coverage on `modules/edge`, `modulecontract.RunTestSuite` over Unix socket & loopback TCP).
- `gofmt -l modules/edge` (empty), every `modules/edge/*.go` `<= 450` lines, and 4-module `go vet`.

## Non-Goals

- Never re-implements a reverse-proxy data plane, VPN tunnel engine, DNS resolver, or ACME CA client (`N1`, `ADR-017`, `ADR-018`, `ADR-024`; standalone Core HTTPS/ACME stays in `internal/frontdoor`).
