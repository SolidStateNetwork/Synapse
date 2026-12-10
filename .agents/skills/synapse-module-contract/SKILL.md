---
name: synapse-module-contract
description: Design, scaffold, or modify a Synapse module under the module.v1 contract. Trigger whenever adding a new module under modules/, implementing the P2 module supervisor, or porting functionality into an isolated Synapse module.
---

# Synapse Module Contract (`module.v1`)

## When to use

Activate this skill whenever creating, reviewing, or updating a Synapse rebuild module (`modules/<name>/`), its `module.v1` endpoints, its `Store` tables or outbox events, or its Core supervisor integration.

## Inputs

- Target module name and directory stub in [`modules/<name>/README.md`](../../../modules/README.md).
- Draft contract specification in [`docs/contracts/module.v1.md`](../../../docs/contracts/module.v1.md) and architecture baseline in [`docs/ARCHITECTURE.md`](../../../docs/ARCHITECTURE.md).
- Tool classification in [`docs/TOOL-REPLACEMENT.md`](../../../docs/TOOL-REPLACEMENT.md) and phase target in [`docs/ROADMAP.md`](../../../docs/ROADMAP.md).

## Steps

1. **Check ADR Prerequisite:** If the module introduces a new class `(a)` built-in replacement not yet covered by `ADR-007`–`ADR-018`, draft an ADR in `docs/adr/` and index it in `docs/DECISIONS.md` first (`ADR-013`).
2. **Enforce Process & Import Isolation:** Package the module so Core supervises it as a child process of the single `synapse` binary (`synapse module <name>`) or optional container (`N4`: no Go `plugin` package, zero cross-module Go imports; shared types only in the contract SDK `TODO(P2)`).
3. **Expose Mandatory `module.v1` Endpoints:** Implement `GET /healthz` (status, `name`, `version`, `contract_version`), `GET /manifest` (`name`, `version`, `contract_version`, `rights`, `ui_entries`), and `/v1/...` JSON routes over a local Unix domain socket or `127.0.0.1` (`TODO(P2)`: final JSON envelope schema).
4. **Wire Store, Outbox & Compatibility:** Access persistence strictly via the `Store` interface (SQLite + PostgreSQL dual-tested migrations, `tenant_id` column), consume/emit events via the durable `events` outbox cursor, and maintain `N` / `N-1` contract compatibility.
5. **Apply Core Resilience & Security:** Call the module from Core only with per-request timeouts, a circuit breaker (degrade UI card on failure, never crash Core), feature flags, autonomy-tier checks, Pre-Flight Checkpoints, and secret scrubbing.

## Guardrails

- Keep every Go file `< 500` lines with `>= 90.0%` statement coverage (`go test -race -cover`).
- Never introduce mandatory external runtime dependencies that break the `< 5 min` single-binary base install (`Z8`, `N7`).
- Never commit real fleet hostnames, IPs, internal domains, or secrets.

## Verification

- `bash playbooks/scripts/verify-go-coverage.sh` (once Go packages exist in `P2`+).
- Contract health/manifest/circuit-breaker fault-injection tests (`TODO(P2)`).
- `python playbooks/scripts/verify-lexicon-completeness.py`.

## Status

Skeleton ready for `P0`; wire-schema and SDK specifics marked `TODO(P2)` until `P2` single-binary supervisor implementation.
