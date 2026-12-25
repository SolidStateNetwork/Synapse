# ADR-035: P7 Stateless Canary Application Deploy Module and Automatic Rollback Contract

- **Status:** Accepted (`Slice 2a–2d`: stateless `modules/deploy`, Core `0014_p7_deploy.sql` + `internal/deploysvc`, opt-in `synapse module deploy`, closed-by-default `TargetApplier`, authenticated `"mode": "shadow"` `/api/v2/deploy/*` API, compiled-binary smoke test & bilingual embedded Deploy shadow tab)
- **Date:** 2026-12-22
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `Z5`, `Z8`, `N4`, `N7`, `ADR-002`, `ADR-004`, `ADR-013`, `ADR-018`, `ADR-027`, `ADR-033`, `ADR-034`, `docs/contracts/module.v1.md`

## Context

Phase `P7` replaces legacy application deploy CLIs for customer web applications, web frontends, and ERP rollouts (Class `(a)` in [`TOOL-REPLACEMENT.md`](../TOOL-REPLACEMENT.md)). In the legacy `v2.5.1` runtime, multi-node canary execution (`apps/core-web/src/lib/orchestrator/topologyAndCanaryTools.ts`) ran ad-hoc shell commands over PTY sessions (`core_cluster_canary_exec`), and signed topology bundle drift checks (`apps/core-web/src/lib/vault/v250Enterprise.ts`) coupled cryptographic signing, state mutation, and drift planning inside the Core Web process. Without a dedicated, stateless `module.v1` boundary, rollout planning, outbound canary health probing, signature verification, and rollback decisions lack fault isolation (`Z3`, `Z5`), pinned `SHA-256` artifact verification, SSRF/DNS-rebinding protection (`ADR-027`), and deterministic autonomy-tier escalation (`ADR-002`, `ADR-004`).

## Decision

1. **Class `(a)` replacement boundary (`ADR-013`, `ADR-018`, [`modules/deploy/README.md`](../../modules/deploy/README.md)):** `modules/deploy` replaces legacy application deploy CLIs for customer web applications, web frontends, and ERP rollouts without absorbing, modifying, or embedding the target applications or ERP systems themselves.
2. **Stateless `module.v1` isolation (`N4`, `Z3`, `Z5`, `ADR-002`, `ADR-004`, `ADR-027`):** Rollout planning (`POST /v1/plan-rollout`), SSRF-guarded HTTP(S) canary probing (`POST /v1/probe-canary`), constant-time `HMAC-SHA256` signed topology bundle drift verification (`POST /v1/verify-topology-drift`), and deterministic promotion/rollback evaluation (`POST /v1/evaluate-rollback`) run inside a stateless `module.v1` engine (`modules/deploy`, `package deploy`, `rights: []`, `Cache-Control: no-store`, constant-time `X-Synapse-Module-Token`, strict `DisallowUnknownFields()` decoding).
   - Production code imports **only** Go standard library packages, `internal/modulecontract`, and `internal/probeguard` (`0` `go.mod`/`go.sum` edits, `0` cross-module `modules/*` imports, `0` `os/exec`, `0` SQLite/Vault access, `0` Docker socket access).
   - Canary probes enforce `probeguard.ValidateTargetURL`, `probeguard.NewDialer()`, and `probeguard.DialContext` with `DisableKeepAlives: true` (blocking DNS rebinding across multi-sample probes), `Proxy: nil`, TLS `1.2+` (`InsecureSkipVerify: false`), disabled redirects (`http.ErrUseLastResponse` and any `3xx` status mapped to `"redirect_blocked"`), `<= 64 KiB` body caps, and fixed `error_class` enums without echoing raw bodies, URLs, or IPs.
   - Topology bundle drift verification requires `>= 32`-byte Base64 signing keys (`defer clear(key)`), verifies `HMAC-SHA256` over canonical JSON (`schema_version`, `project_id`, sorted `services`, `active_cartridges`, and `routes`, omitting `bundle_signature` and `signer_fingerprint`) via `subtle.ConstantTimeCompare`, and fails closed with `signature_valid: false`, `drift_detected: false`, and empty diff lists on invalid signatures.
   - Every rollout plan sets `requires_checkpoint: true` (`ADR-004`), pins non-`:latest` artifacts with lowercase 64-hex `artifact_sha256`, rejects inline secrets without echoing values, and assigns `TIER_3_SUPERVISED` for `prod`, multi-node (`> 1`), or `all_at_once` plans (`TIER_2_WORKSPACE_JAIL` strictly for single-node `dev`/`staging` `canary`/`rolling` rollouts per `ADR-002`).
3. **4-slice `P7` delivery plan & coexistence with `ADR-034` (`stacks`) and `ADR-033` (`P11` `workloads`):**
   - **`Slice 2a`:** `ADR-035` and stateless `modules/deploy` (`50`th first-party Go package; default `--modules` stays `echo`).
   - **`Slice 2b`:** Forward-only SQLite migration `0014_p7_deploy.sql` (`deploy_pipelines`, `deploy_releases`, `deploy_canary_checks`, `deploy_rollbacks`) and taboo-safe `internal/deploysvc` emitting `deploy.{started,canary.passed,failed,rolled_back}`.
   - **`Slice 2c`:** Opt-in `synapse module deploy` CLI/supervisor wiring, authenticated `"mode": "shadow"` `/api/v2/deploy/*` shadow API, and compiled-binary canary-pass + auto-rollback smoke test.
   - **`Slice 2d`:** Bilingual (`de`/`en`, informal `"du"`, `165` new keys / `1509` total) embedded Deploy shadow tab (`ui/` -> `internal/ui/static/`, `276/276 clean` `scripts/ui-check/` Playwright + WCAG 2.1 AA `axe` checks).
   - **Coexistence:** `ADR-034` (`modules/stacks`) governs single-host/node declarative Compose stack definitions, `ADR-035` (`modules/deploy`) orchestrates staged multi-node application release rollouts, canary health checks, signed topology drift verification, and automatic/1-click rollbacks, and post-`P10` `ADR-033` (`P11` `modules/workloads`) adds top-down DMZ hypervisor/LXC/ZFS orchestration without conflict.

## Consequences

- `Slice 2a` delivers the offline-testable `50`th first-party Go package (`modules/deploy`) with zero `go.mod`/`go.sum`, `cmd/synapse`, `internal/api`, `internal/store`, `internal/probeguard`, UI, or taboo-path changes; default `--modules` stays `echo`.
- Legacy deploy CLIs and `v2.5.1` PTY canary workflows stay operational until `P7` passes the mandatory Replacement Gate (parallel shadow run, fault drill, rollback plan, explicit sign-off by the project owner, warm standby, and `[BB-XXX]` record).

## Alternatives Considered

- **Executing deploy commands or SSH/PTY rollouts directly inside `modules/deploy`:** Rejected (`ADR-002`, `N4`, `Z5`); keeping `modules/deploy` pure and stateless isolates parsing, SSRF probing, signature verification, and rollback logic from privileged Core execution and Vault keys.
- **Allowing floating `:latest` tags or unverified topology drift diffs on signature failure:** Rejected because unpinned images prevent deterministic rollbacks and returning diffs on failed signatures leaks desired topology state to unauthenticated or tampered bundles.
- **Folding application canary rollouts into `modules/stacks` (`ADR-034`):** Rejected to preserve single-responsibility module boundaries between Compose stack validation/rendering and multi-node release rollout/canary/rollback pipelines.
