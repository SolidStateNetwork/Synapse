# Module: `deploy`

- **Status:** `IMPLEMENTED (P7 Slice 2a–2c, opt-in shadow mode — embedded UI follows in Slice 2d)`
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

## Core Integration (`Slice 2b`–`2c`) & Planned UI (`Slice 2d`)

- **Tables (`Slice 2b`, `0014_p7_deploy.sql`):** `deploy_pipelines`, `deploy_releases` (preserving both `active_release_id` and `last_known_good_release_id`), `deploy_canary_checks`, `deploy_rollbacks`.
- **Core Service (`Slice 2b`–`2c`, `internal/deploysvc`):** fail-isolated, taboo-safe service (stdlib + `internal/{audit,events,probeguard,store}` only per `N4`), per-project `HKDF-SHA256` topology signing/verification (`defer clear`), pre-subkey `TIER_3_SUPERVISED` gate, `ADR-004` Pre-Flight Checkpoints (`opsguard.KindManual`, zero `rollback_cmd`), `TargetsAvailable` defensive slug validation, `INFO-03` optional `current_services`/`current_cartridges`/`current_routes` forwarding into `VerifyTopologyDrift`, two-layer secret scrubbing, and durable outbox events (`deploy.started`, `deploy.canary.passed`, `deploy.failed`, `deploy.rolled_back`).
- **Opt-In CLI/Supervisor & TargetApplier (`Slice 2c`, `cmd/synapse`):** `synapse module deploy` dispatch and opt-in supervisor registration (`--modules ...,deploy`; default `--modules` stays `echo`). `cmd/synapse/deploy_runtime.go` stays **closed by default** (`closedDeployApplier{}` returning `503` / `ErrTargetsUnavailable`, zero `os/exec`), supporting strict loopback-only `SYNAPSE_DEPLOY_FAKE_RUNTIME_URL` or symlink-jailed atomic `0600` local release-pointer manifests via `SYNAPSE_DEPLOY_LOCAL_MANIFEST_DIR` (`"1"` -> `<DataDir>/deploy-targets`, or explicit absolute path outside system directories).
- **Shadow HTTP API (`Slice 2c`, `internal/api/handlers_deploy{,_actions}.go`):** authenticated `"mode": "shadow"` `/api/v2/deploy/*` endpoints (`Cache-Control: no-store`, non-nil `[]` arrays, `operator` read-only on `GET`, `admin` + CSRF/Same-Origin on mutations, `DisallowUnknownFields()` rejecting spoofed `actor`/`pipeline_id`/`signing_key_b64` with `400`, `INFO-02` bounded `60s` per-request timeout on `rollout`/`rollback`/`topology/sign`/`topology/verify-drift`, `422` for validation and invalid topology signatures instead of `401`, static zero-leak error messages), verified by a compiled standalone `synapse` binary subprocess canary-pass + auto-rollback + `alerts` incident + manual rollback + `--verify-audit` smoke test.
- **Planned Embedded UI (`Slice 2d`):** bilingual (`de`/`en`, informal `"du"`) embedded Deploy shadow tab (`ui/` -> `internal/ui/static/`).

## Non-Goals

- Does not alter or absorb the deployed customer web applications or ERP systems themselves, never executes shell commands or Docker socket mutations, and never triggers production rollouts without configured autonomy-tier approval and checkpoints.
