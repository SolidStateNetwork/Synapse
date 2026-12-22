# Module: `deploy`

- **Status:** `IMPLEMENTED (P7 Slice 2a, stateless engine only — Core DB/API/CLI/UI follow in Slice 2b–2d)`
- **Phase:** `P7` (followed by Replacement Gate for legacy deploy CLIs)
- **ADR:** [`ADR-035`](../../docs/adr/ADR-035-p7-canary-application-deploy-module-and-rollback-contract.md)
- **Replaces:** Class `(a)` — legacy application deploy CLIs for customer web applications, web frontends, and ERP rollouts ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Provides the stateless, shell-free, fail-isolated `module.v1` canary rollout planning, SSRF-guarded canary probing, signed topology bundle drift verification, and deterministic rollback evaluation engine (`package deploy`, `rights: []`, Go standard library + `internal/modulecontract` + `internal/probeguard` only, `0` `os/exec`, `0` SQLite/Vault access, `0` Docker socket access).

## Contract & Endpoints

Implements [`module.v1`](../../docs/contracts/module.v1.md) with `Cache-Control: no-store` on every response, constant-time `X-Synapse-Module-Token` verification, strict `DisallowUnknownFields()` decoding (`413` over `1 MiB`), and `0600` Unix domain socket (`--listen-unix` / `--socket`) or loopback-only TCP (`--listen-tcp` / `--listen`) transport:

- `GET /healthz` and `GET /manifest` (`rights: []`, `ui_entries: [{"id":"deploy","title":"Deploy","route":"/modules/deploy","category":"operations"}]`)
- `POST /v1/plan-rollout` — validates `pipeline_id`, `release_id`, `environment` (`dev` | `staging` | `prod`), `strategy` (`canary` | `rolling` | `all_at_once`), pinned non-`:latest` `artifact_ref` + lowercase 64-hex `artifact_sha256`, unique `target_nodes` (`1..32`), strict-subset `canary_nodes` / `canary_count`, `probeguard`-validated `canary_probe`, optional `previous_release` (`same_digest_noop` error unless `allow_same_digest == true`; `no_rollback_baseline` warning when omitted), and secret-free `metadata`/`labels`. Always sets `requires_checkpoint: true` (`ADR-004`), assigns `TIER_3_SUPERVISED` for `prod`, multi-node (`> 1`), or `all_at_once` plans (`TIER_2_WORKSPACE_JAIL` strictly for single-node `dev`/`staging` `canary`/`rolling` per `ADR-002`), and returns ordered `stages` (`preflight_checkpoint`, `canary_deploy`, `canary_probe`, `fleet_promote`) plus deterministic `plan_sha256`.
- `POST /v1/probe-canary` — executes SSRF-guarded HTTP(S) canary probes using `internal/probeguard` (`DisableKeepAlives: true` to defeat DNS rebinding across samples, `Proxy: nil`, TLS `1.2+` with `InsecureSkipVerify: false`, redirects disabled via `http.ErrUseLastResponse` mapped to `"redirect_blocked"`, `GET`/`HEAD` only, `timeout_ms` clamped `500..15000`, `sample_count` clamped `1..5`, `<= 64 KiB` body cap), returning fixed `error_class` enums and `recommend_rollback: !passed` without echoing bodies, URLs, or IPs.
- `POST /v1/verify-topology-drift` — verifies `HMAC-SHA256` `bundle_signature` over canonical JSON (`schema_version`, `project_id`, sorted `services`, `active_cartridges`, and `routes`) using `>= 32`-byte Base64 signing keys (`defer clear(key)`) and `subtle.ConstantTimeCompare`. Fails closed with `signature_valid: false`, `drift_detected: false`, and empty diff lists on invalid signatures without leaking desired drift or key fingerprints.
- `POST /v1/evaluate-rollback` — deterministically maps `canary_passed`, `stage_error_class`, `auto_rollback` (default `true`), and `previous_release` to `promote` (`deploy.canary.passed`), `rollback` (`deploy.rolled_back`), or `fail_no_rollback` (`deploy.failed`).

## Planned Core Integration (`Slice 2b`–`2d`)

- **Tables (`Slice 2b`, `0014_p7_deploy.sql`):** `deploy_pipelines`, `deploy_releases`, `deploy_canary_checks`, `deploy_rollbacks`.
- **Events (`Slice 2b`):** `deploy.started`, `deploy.canary.passed`, `deploy.failed`, `deploy.rolled_back`.
- **CLI/API (`Slice 2c`):** opt-in `synapse module deploy` CLI/supervisor, authenticated `"mode": "shadow"` `/api/v2/deploy/*` shadow API, and compiled-binary canary-pass + auto-rollback smoke test.
- **Embedded UI (`Slice 2d`):** bilingual (`de`/`en`, informal `"du"`) embedded Deploy shadow tab (`ui/` -> `internal/ui/static/`).

## Non-Goals

- Does not alter or absorb the deployed customer web applications or ERP systems themselves, never executes shell commands or Docker socket mutations, and never triggers production rollouts without configured autonomy-tier approval and checkpoints.
