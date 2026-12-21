# Changelog

All notable changes to **Synapse** are documented in this file.

## [Unreleased]

### Added (P7 Slice 1a `ADR-034` & Stateless `module.v1` Gated Docker Compose Stacks Engine `modules/stacks`, `BB-097`)

- Record [`ADR-034`](docs/adr/ADR-034-p7-gated-compose-stacks-module-and-docker-boundary.md) (`28` rebuild ADRs in `.agents/rules/reference/inventory.md`) defining `modules/stacks` as a stateless, shell-free, fail-isolated `module.v1` engine replacing Dockge and legacy `gitopsDeployer.ts` (Class `(a)`) while keeping Docker Engine strictly as an optional external Class `(c)` runtime (`ADR-010`, `ADR-013`, `ADR-018`, `N7`, `Z8`, clean compatibility with post-`P10` `ADR-033` `P11`).
- Add `modules/stacks/` (`package stacks`, `ModuleName = "stacks"`, `ModuleVersion = "0.1.0"`, `rights: []`, **48th** first-party Go package, **`96.1%`** `-race` statement coverage, every `.go` file `< 500` lines, stdlib + `internal/modulecontract` only, `0` `go.mod`/`go.sum`, `cmd/synapse`, `internal/api`, `internal/store`, UI, or taboo-path edits, default `--modules` stays `echo`): `stacks.go`, `process.go`, `compose_parse.go`, `compose_ast.go`, `validate.go`, `validate_net_deps.go`, `env_plan.go`, and `status.go` with matching TDD suites (`stacks_test.go`, `process_test.go`, `compose_parse_test.go`, `validate_test.go`, `env_plan_test.go`, `status_test.go`).
  - `GET /healthz`, `GET /manifest`, `Cache-Control: no-store` on every response, constant-time `X-Synapse-Module-Token`, strict `DisallowUnknownFields()` (`413` over `1 MiB`, `400` malformed/unknown/trailing, `405` wrong method), verified via `modulecontract.RunTestSuite` over `0600` Unix sockets (`--listen-unix` / `--socket`) and `127.0.0.1:0` loopback TCP (`--listen-tcp` / `--listen`).
  - `POST /v1/validate-compose`: pure-Go canonical JSON + strict indentation-based YAML subset parser (rejecting tabs, anchors, aliases, merge keys, custom tags, multi-doc markers, duplicate sibling keys, and unknown keys with line-numbered issues), deterministic root-equivalence guardrails (`privileged`, host namespaces, forbidden sockets/system/ancestor bind mounts, `cap_add`/`devices`/`unconfined`, unpinned images, inline secrets with zero value echoes including omitted `spec` on invalid results, port conflicts, dependency cycles while permitting validated `network_mode: "service:<peer>"` sidecars), non-blocking advisories, topological `startup_order`, `referenced_vars`, and canonical `normalized_sha256`.
  - `POST /v1/render-env` (`0600`-ready double-quoted escaped `.env`, loader/shell key & NUL/CR/LF injection rejection, `[REDACTED_SECRET]` preview), `POST /v1/plan-revision` (checkpoint & `TIER_2_WORKSPACE_JAIL` / `TIER_3_SUPERVISED` diff plan), and `POST /v1/evaluate-status` (`status: "disabled"`, `reason: "docker_engine_unavailable"`, `degraded: false` when Docker is absent; otherwise `deployed` | `starting` | `stopped` | `degraded` with `emit_event: "stacks.degraded"`).

### Added (P6 Slice 2d Bilingual Embedded Panic / Break-Glass Shadow Tab & `244/244` Zero-Sleep TOTP `ui-check` Matrix, `BB-096`)

- Add the 100% first-party React 19 + `--syn-*` bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`, `156` new keys / `1175` total UI keys, `0` new npm dependencies, `ui/src/styles.css` untouched at `583` lines, `0` Go backend or taboo-path edits) embedded **Panic** shadow tab (`ui/src/panicApi.ts` `201` lines, `ui/src/panicHelpers.ts` `347` lines, `ui/src/i18n/panic{De,En}.ts` `188`/`186` lines, `ui/src/components/{PanicViews,PanicForms}.tsx` `510`/`400` lines, wired into `ui/src/App.tsx` `558` lines and `ui/src/i18n/{de,en,runtime}.ts`, deterministically rebuilt into `internal/ui/static/`): `ADR-018`/`ADR-032`/`R3`/`R4` shadow banner with standalone `synapse panic` CLI reminder, `Z5` module-offline banner, node filter, hash-chain integrity badge, 4 responsive `.syn-table.syn-table-stack` tables (DEFCON posture, hash-chained action ledger, break-glass drills, secret-free TOTP verification audit), `admin`-only two-step TOTP enroll/rotate/activate (one-time seed held strictly in memory and cleared on activate/dismiss/node-switch/unmount), `ConfirmModal`-gated DEFCON transition (never sending `actor`/`source`, clearing TOTP codes on submit/close/unmount), sealed no-core bundle export summary (`key_id`/`expires_at`/truncated `ciphertext_sha256`), drill runner, and `operator` read-only view (`0` mutating buttons/forms). Localize exact `/api/v2/panic/*` error strings in `runtime.ts` (`422` invalid TOTP never treated as `401`). Fix `user:operator` mid-word wrap on `audit` (`1440 en`) by adding `syn-project-id` to `audit.col_actor` in `ui/src/components/DashboardViews.tsx` (`322` lines).
- Add `ui/src/__tests__/panicHelpers.test.ts` (`326` lines, imported via `viewHelpers.test.ts`, leaving `ui/package.json` untouched) and extend `ui/src/__tests__/{i18n,layout}.test.ts` (`177/177` tests passed, `0` vulns, `91.27%` combined line / `93.08%` branch / `86.71%` funcs; `panicApi.ts` `100.00%`, `panicHelpers.ts` `100.00%` line / `98.79%` branch / `100.00%` funcs, `panic{De,En}.ts` `100.00%`). Extend `scripts/ui-check/` (`catalog.mjs`, `args.mjs`, `bootstrap.mjs`, `views.mjs`, `matrix.mjs`, `run.mjs`, tests `73/73`, `README.md`) with `"panic"` default module, pure `node:crypto` zero-sleep RFC 6238 seeding (`step - 1` activate -> `step` drill/transition across `"global"` `DEFCON_5` and `"edge-node-01"` `DEFCON_2` lockdown), `panic`/`panic-totp-enroll`/`panic-confirm` views, `panic-role-rbac`, and DOM seed-leak verification; verified at **`244/244 clean`** (`0` failing, `0` warnings, `0` WCAG 2.1 AA `axe` violations, `0` overflow, `0` text warnings, `7/7` role checks ok; `test-results/ui-check/20261221T063130Z/summary.md`). All `P6` code slices (`1a–1d`, `P6c`, `2a–2d`) are now delivered; only the extended operational `P6` Replacement Gate (`E16`) remains.

### Added (P6 Slice 2c Opt-In `synapse module panic`, Local No-Core `synapse panic` Break-Glass CLI, `/api/v2/panic/*` Shadow HTTP API & Live No-Core Fallback Drill, `BB-095`)

- Wire `modules/panic` (`package panicmod`) and `internal/panicsvc` into `cmd/synapse/{main,modules_wiring}.go` strictly opt-in (`--modules ...,panic`; default `--modules` stays `echo`), dispatching `synapse module panic` and `synapse panic {status,lockdown,release,drill}`, adding typed-nil-safe `panicCaller`, and implementing `opsguardFirewallCoordinator` over `internal/opsguard` (`ApplyLockdown` preserving `ssh_port` and returning the pre-lockdown `checkpoint_id` without clobbering default profiles when ports are already shielded; `ReleaseLockdown` rolling back `checkpoint_id` or restoring `web_standard`).
- Add standalone offline no-core break-glass CLI (`cmd/synapse/panic_cmd.go` `429` lines `< 450`, `cmd/synapse/panic_cmd_state.go` `217` lines; `mode: "no-core-local"`, zero running Core server, zero web UI, zero `ai` module, zero `synapse.db`, zero network access): supports both isolated remote-node mode (`--bundle` + `0600` `--key-file` or `SYNAPSE_PANIC_BREAKGLASS_KEY_B64` + `--state-file`) and local `--data-dir` mode (deriving `module:panic:breakglass:<node>` from an existing local Vault master key without auto-creating `.synapse-master.key`), zero secrets in CLI flags (`R21`: TOTP via `SYNAPSE_PANIC_TOTP_CODE` or `--totp-stdin`), `os.Lstat` + `f.Stat()` regular-file/no-symlink checks, atomic `0600` temp-file+rename writes, `defer clear` on key/code buffers, monotonic replay guard `max(bundle.LastAcceptedStep, state.LastAcceptedStep)`, and fail-closed `SHA-256` offline action-chain + state-digest tamper checks.
- Expose 9 authenticated `"mode": "shadow"` `/api/v2/panic/*` HTTP endpoints (`internal/api/server.go` `438` lines, `internal/api/handlers_panic.go` `319` lines, `internal/api/handlers_panic_actions.go` `155` lines; `Cache-Control: no-store`, `operator` read-only on `GET`, `admin` + CSRF/Same-Origin on `POST`, `503` when `s.deps.Panic == nil` or module offline for mutations while `GET` status/ledgers remain `200`, strict `DisallowUnknownFields` rejecting external `actor`/`source` with `400`, explicit `hasMCPOrBearerAuthHeader` `401` rejection without cookie fallback per `R3`, `409` replay/unconfigured/pending, `413` bundle size, **`422`** `ErrTOTPInvalidCode` never `401`, `429` rate limit).
- Verify via `internal/api/handlers_panic_test.go` (incl. `503` Offline-UI fault-injection proving enrollment, activation, `DEFCON_1` lockdown, and `DEFCON_5` release succeed with UI down), `cmd/synapse/panic_cmd_test.go`, and `cmd/synapse/panic_wiring_test.go` (compiled standalone `synapse` binary live drill with `--modules echo,alerts,panic` and `ai` disabled: `DEFCON_1` -> `synapse_stealth` with `ssh_port` `22` preserved + `alerts` incident opened -> `409` replay rejected -> `DEFCON_5` rollback -> `SIGINT` shutdown with TCP port closed -> isolated no-core temp directory with zero `synapse.db`/`.synapse-master.key`: `status` -> `lockdown DEFCON_1` preserving `22`/`51820` -> replay rejected -> `release DEFCON_5` -> `drill verified:true` -> 1-byte tamper fail-closed -> `--verify-audit` `"valid":true` -> `0` plaintext TOTP seeds, derived keys, or 6-digit codes across SQLite, `.breakglass.json`, `offline-state.json`, and audit output). All **`47/47`** first-party Go packages passed `verify-go-coverage.sh` under `-race` at `>= 90.1%` (`cmd/synapse` **`90.1%`**, `internal/api` **`90.8%`**, `internal/panicsvc` **`91.1%`**, `internal/opsguard` **`92.5%`**, `internal/store` **`90.2%`**, `modules/panic` **`94.8%`**, `proto` **`100.0%`**; zero `go.mod`/`go.sum`, `internal/mcp`, `ui/**`, or taboo-path changes). Embedded bilingual Panic UI (`Slice 2d`) and the extended `P6` Replacement Gate (`E16`) remain open.

### Added (P11 Additive Headless BFF & Hypervisor Workloads Roadmap Integration, `BB-094`)

- Record [`ADR-033`](docs/adr/ADR-033-p11-additive-headless-bff-and-workloads-module.md) (`27` rebuild ADRs in `.agents/rules/reference/inventory.md`) and [`docs/contracts/workloads.p11.md`](docs/contracts/workloads.p11.md) plus planned stub [`modules/workloads/README.md`](modules/workloads/README.md), and append Phase `P11` (`M1`–`M6`) strictly after `P10` in [`docs/ROADMAP.md`](docs/ROADMAP.md) (`docs/DECISIONS.md`, `docs/README.md`, `docs/ARCHITECTURE.md`, `modules/README.md`, `playbooks/scripts/verify-lexicon-completeness.py`, `memory/{MILESTONES,PROJECT_STATE,BLACKBOX}.md`).
- Docs-only change (`0` Go, TypeScript, UI, Protobuf, manifest, or `README.md` edits): preserves `ADR-007`/`ADR-015`/`ADR-020`–`ADR-032`, `cmd/synapse` + embedded `ui/`, `apps/core-web`, and `proto/tunnel.proto` (`0..5`) untouched while specifying additive `--headless` (`ui.enabled: false`), immutable local `agents/axon` capability gates (`pty_enabled`/`rpc_fs_enabled`/`port_forward_enabled: false` defaults), dual-mode `180 s` step-up grants (Vault RFC 6238 TOTP + `Ed25519` BFF assertions), zero-magic-VMID `role: pbs` Anti-Lockout, per-stack `image_tag_env` `ghcr.io` pulls with `--pull never` digest rollback, direct `/sbin/zfs snapshot` (`max 5` / `72h` TTL), and stateless `module.v1` `modules/workloads`.

### Added (P6 Slice 2b Core SQLite Migration `0012` & `internal/panicsvc` Break-Glass Service, `BB-093`)

- Add forward-only Core SQLite migration `internal/store/migrations/0012_p6_panic.sql` (`LatestSchemaVersion = 12` in `internal/store/migrations.go`) plus `internal/store/panic_state.go` and `internal/store/panic_ledger.go` (`internal/store` **`90.2%`** `-race` statement coverage, every `.go` file `< 500` lines): create secret-free, code-free `panic_states` (atomic `MaxPanicStates = 200` cap, zero TOTP seed/key/6-digit code columns), `panic_totp_verifications` (`CHECK` enums), `panic_drills`, and `panic_action_log` (lowercase 64-hex `entry_hash` CHECK, `GENESIS` linkage, `sqlite_sequence` high-water gap detection), with `3` indexes, atomic `CommitPanicTransitionTx` monotonic `last_accepted_step` replay guard, `RecordPanicTOTPRotationVerificationTx`, anti-DoS `CountFailedPanicTOTPSince` (`julianday`, excluding non-secret rejections), and `VerifyPanicActionChain`.
- Add fail-isolated Core orchestration package `internal/panicsvc/` (`wire.go`, `service.go`, `totp.go`, `transition.go`, `jail.go`, `breakglass.go`; inventory now **`47` first-party Go packages**, **`91.1%`** `-race` statement coverage, zero `modules/*`, `internal/vault`, or `internal/auth` production imports per `N4`, zero `go.mod`/`go.sum`, `cmd/synapse`, `internal/api`, UI, or taboo-path edits): 1:1 mirrored `modules/panic` wire DTOs, Vault break-glass TOTP enroll/rotate/activate (`currentCode` required for rotation, `defer clear`), deterministic `R3` AI/MCP rejection before Vault/module calls, `Z5` fail-isolation checks (offline reads still succeed), `5/300s` sliding-window brute-force cap, optional nil-safe `FirewallCoordinator` (preserving original `pre_lockdown_checkpoint_id` across escalations and rolling back on release to `DEFCON_5`), `os.Lstat` symlink-jailed `0700`/`0600` `.breakglass.json` export & drill orchestration, durable outbox events (`panic.level.changed`, `panic.lockdown.triggered`, `panic.drill.completed`), and real-engine `modules/panic` + `store` + `vault` + `opsguard` + `events` + `audit` integration tests confirming **`0`** plaintext TOTP seeds, derived break-glass keys, or 6-digit codes across SQLite tables and `.breakglass.json`. All **`47/47`** first-party Go packages passed `verify-go-coverage.sh` under `-race` at `>= 90.2%`. Default `--modules` remains `echo`; CLI/no-core fallback, `/api/v2/panic/*` (`Slice 2c`), embedded UI (`Slice 2d`), and the extended `P6` Replacement Gate (`E16`) remain open.

### Added (P6 Slice 2a `ADR-032` & Stateless `module.v1` Break-Glass Panic Engine `modules/panic`, `BB-092`)

- Record [`ADR-032`](docs/adr/ADR-032-p6-break-glass-panic-module-and-no-core-fallback.md) (`26` rebuild ADRs in `.agents/rules/reference/inventory.md`) defining `modules/panic` (`package panicmod`, `ModuleName = "panic"`, `ModuleVersion = "0.1.0"`, `rights: []`, stdlib + `internal/modulecontract` only, `0` cross-module Go imports, `0` DB/Vault/network/`os/exec` dependencies, `Z5` independence from web UI and `ai` module).
- Add stateless `module.v1` break-glass engine `modules/panic/` (`panic.go` `238`, `process.go` `77`, `totp.go` `235`, `transition.go` `361`, `breakglass.go` `487` with matching TDD suites; inventory now **`46` first-party Go packages**, **`94.8%`** `-race` statement coverage, every `.go` file `< 500` lines, zero `go.mod`/`go.sum`, `cmd/synapse`, `internal/api`, `internal/store`, UI, or taboo-path edits):
  - `GET /healthz`, `GET /manifest`, `X-Synapse-Module-Token`, `Cache-Control: no-store` on every response, strict `DisallowUnknownFields` + trailing-token rejection (`1 MiB` cap), verified via `modulecontract.RunTestSuite` over `0600` Unix domain socket and `127.0.0.1:0` loopback HTTP.
  - `POST /v1/verify-totp`: pure stdlib RFC 6238 `HMAC-SHA1` TOTP verifier (Base32 `NoPadding` normalization, `30 s` step, `6` digits, `[-1, 0, +1]` skew window, `subtle.ConstantTimeCompare`, strict `matched_step > last_accepted_step` replay guard, `defer clear(secretBytes)`), deterministic `R3` AI/MCP rejection (`ai_actor_forbidden`), and zero secret/code echoes.
  - `POST /v1/evaluate-transition`: `DEFCON_5`–`DEFCON_1` state machine requiring valid human TOTP verification on every transition (including release back to `DEFCON_5`), preserving loopback (`ADR-002`), `ssh_port` (default `22`), kernel `WireGuard` `wireguard_port` (default `51820`, `ADR-018`), and outbound mTLS `core_tunnel_port` (default `8443`), stripping protected ports from candidate/default lists, and failing closed (`protected_port_violation`) when any protected port appears in `extra_shield_ports`.
  - `POST /v1/seal-breakglass-bundle` and `POST /v1/verify-breakglass-drill` (plus exported pure-Go `SealBreakGlassBundle`, `OpenBreakGlassBundle`, `VerifyBreakGlassDrill`, `AppendOfflineAction`, and `VerifyOfflineActionChain` for `Slice 2c`'s local no-core CLI): `AES-256-GCM` `synapse-panic-breakglass-v1` offline bundle with metadata-bound AAD, constant-time `expected_ciphertext_sha256` verification before decryption, expiry guard, in-memory drill (AI block, escalation, protected ports, replay block, release to `DEFCON_5`), and `SHA-256`-chained offline action log with zero secret/key/code echoes. All **`46/46`** first-party Go packages passed `verify-go-coverage.sh` under `-race` at `>= 90.1%` (`modules/panic` `94.8%`, `cmd/synapse` `90.6%`, `internal/api` `91.5%`, `internal/opsguard` `92.5%`, `internal/store` `90.1%`, `proto` `100.0%`).

### Added (P6c TS-to-Go Stage 5 Completion: Go Core `/api/v2/checkpoints` & `/api/v2/firewall`, SQLite Migration `0011` & `internal/opsguard`, `BB-091`)

- Add forward-only Core SQLite migration `internal/store/migrations/0011_p6c_checkpoints_firewall.sql` (`LatestSchemaVersion = 11` in `internal/store/migrations.go`) plus `internal/store/checkpoints_firewall.go` (`internal/store` **`90.1%`** `-race` statement coverage): create secret-free, `rollback_cmd`-free `checkpoints` (atomic FIFO retention `MaxCheckpointsPerProject = 200`), `firewall_policies`, and `firewall_ip_rules` (`MaxFirewallIPRulesPerNode = 200`, `ON DELETE CASCADE`) with 3 indexes, atomic `ReplaceFirewallPolicyAndRulesTx`, and atomic `RollbackCheckpointTx`.
- Add declarative, shell-free Core package `internal/opsguard/` (`service.go`, `checkpoints.go`, `firewall.go`, `firewall_guard.go`, `legacy_import.go`; inventory now **`45` first-party Go packages**, **`92.5%`** `-race` statement coverage, zero `modules/*`, `internal/vault`, or `os/exec` imports in production files): enforce the deterministic `ADR-002` Anti-Lockout Guard (`net/netip` validation & `.Masked()` canonicalization rejecting `ssh_port` shielding/blocking, wildcard/unspecified/loopback/supernet/IPv4-mapped loopback blocks, `anti_lockout_active=false`, and switching `ssh_port` onto a blocked port), capture automatic `firewall_preflight` checkpoints before every mutating firewall action, execute deterministic declarative SQLite policy rollbacks (re-validating Anti-Lockout invariants), scrub Vault `project-secrets` + common token/PEM/URL-credential patterns, emit secret-free outbox events (`checkpoint.created`, `checkpoint.rolled_back`, `firewall.policy.updated`), and perform one-time read-only `os.Lstat` symlink-jailed `<= 2 MiB` legacy `Checkpoints.json`/`State.json` import (with `.bak` fallback, stripping legacy `rollback_cmd`).
- Extract shared HTTP helpers (`isMutatingMethod`, `sameOriginOrAbsent`, `clientIPFromRequest`, `decodeJSONBody`, `writeJSON`, `writeError`) into `internal/api/http_helpers.go`, shrinking `internal/api/server.go` from `479` to **`432`** lines; add authenticated `/api/v2/checkpoints`, `/api/v2/checkpoints/<id>`, `/api/v2/checkpoints/<id>/rollback`, and `/api/v2/firewall` (`internal/api/handlers_{checkpoints,firewall}.go`, `Cache-Control: no-store`, `operator` read-only on `GET`, `admin` + CSRF + Same-Origin on `POST`, rejecting `rollback_cmd` with `400` via `DisallowUnknownFields`, `503` when `OpsGuard == nil`), update `serviceOpsMutationDeferNote` in `internal/api/handlers_service_ops.go`, and wire `opsguard.Service` unconditionally in `cmd/synapse/{main,modules_wiring}.go` (incl. end-to-end smoke test `cmd/synapse/opsguard_wiring_test.go` with `--verify-audit` `"valid":true`). All **`45/45`** first-party Go packages passed `verify-go-coverage.sh` under `-race` at `>= 90.1%` (`cmd/synapse` `90.6%`, `internal/api` `91.5%`, `internal/opsguard` `92.5%`, `internal/store` `90.1%`, `proto` `100.0%`).

### Added (P6 Slice 1d Bilingual Embedded Backups Shadow Tab & `228/228` Fake-PBS Browser/Axe Matrix, `BB-090`)

- Add the 100% first-party React 19 + `--syn-*` bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`, `137` new keys / `1019` total UI keys, `0` new npm dependencies, `ui/src/styles.css` untouched at `583` lines) embedded **Backups** shadow tab (`ui/src/backupsApi.ts`, `ui/src/backupsHelpers.ts`, `ui/src/i18n/backups{De,En}.ts`, `ui/src/components/{BackupsViews,BackupsForms}.tsx`, wired into `ui/src/App.tsx` and `ui/src/i18n/{de,en,runtime}.ts`, deterministically rebuilt into `internal/ui/static/`): `ADR-018`/`N1` Class `(c)` shadow-mode banner, `Z5` module-offline banner, policy filter, 4 responsive `.syn-table.syn-table-stack` tables (policies, sealed `.synbak` runs, PBS verification results, restore drills), `admin`-only CRUD/run/verify/drill/evaluate-due controls with write-only PBS Vault preservation (`clear_pbs_credentials` opt-in, blank edits omit credentials, `id`/`kind` immutable on `PATCH`), `ConfirmModal` delete gating, reduced-motion edit focus return, and `operator` read-only view (`0` mutating buttons/forms).
- Add `ui/src/__tests__/backupsHelpers.test.ts` (imported via `ui/src/__tests__/viewHelpers.test.ts`, leaving `ui/package.json` untouched) and extend `ui/src/__tests__/{i18n,layout}.test.ts` (`167/167` tests passed, `91.14%` combined line / `92.48%` branch coverage; `backupsApi.ts` `100.00%`, `backupsHelpers.ts` `100.00%` line / `98.48%` branch / `100.00%` funcs; `backups{De,En}.ts` `100.00%`). Extend `scripts/ui-check/` with `"backup"` default module, loopback-only fake PBS server (`SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP=1`, per-run random `PBSAPIToken`), `core-daily-state` + `pbs-fleet-verify` fixtures, `backups`/`backups-edit`/`backups-confirm` views, `backups-role-rbac`, DOM secret-leak check, and deterministic `1800s` `logs` burst-window check so slow runs never age out seeded `ERROR` fixtures; fix stretched `PBS configured` badge in `BackupsViews.tsx` after visual screenshot inspection; verified at **`228/228 clean`** (`0` failing, `0` warnings, `0` WCAG 2.1 AA `axe` violations).

### Added (P6 Slice 1c Opt-In `synapse module backup` CLI/Supervisor Wiring, `/api/v2/backups/*` Shadow HTTP API & Built-Binary Smoke Test, `BB-089`)

- Add loopback-only PBS HTTP opt-in (`AllowLoopbackPBSHTTP` in `internal/backupsvc/{service,policies,pbs_and_drill}.go`, wired to `SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP=1` in `cmd/synapse/modules_wiring.go`): permits `http://` strictly for `127.0.0.1`, `::1`, and case-insensitive `localhost` while continuing to enforce `https://` for all hosts by default and rejecting non-loopback `http://` hosts (such as `http://10.0.0.5:8007` or `http://pbs.example.invalid`) even when enabled.
- Wire `synapse module backup` subcommand dispatch (`cmd/synapse/main.go`), opt-in supervisor registration (`AllowedRights: nil`, default `--modules` stays `echo`), typed-nil-safe `backupsvc.ModuleCaller`, and scheduler `Start`/`Stop` lifecycle cleanup across all downstream consumer-registration failure paths (`cmd/synapse/modules_wiring.go`).
- Add 14 authenticated `"mode": "shadow"` `/api/v2/backups/*` HTTP endpoints (`internal/api/server.go` `478 < 485` lines, `internal/api/handlers_backups.go`, `internal/api/handlers_backups_actions.go`): `status`, `policies` (`GET`/`POST`), `policies/<id>` (`GET`/`PATCH` pointer-field partial merge preserving booleans and write-only Vault PBS credentials while rejecting `id`/`kind` changes/`DELETE`), `runs` (`GET`), `runs/<id>` (`GET`), `verify-results` (`GET`), `drills` (`GET`), `policies/<id>/run` (`POST`), `policies/<id>/verify-pbs` (`POST`), `runs/<id>/drill` (`POST`), and `evaluate-due` (`POST`) with `Cache-Control: no-store`, RBAC (`operator` read-only on `GET`, `admin` + CSRF/Same-Origin on mutations), strict `DisallowUnknownFields` JSON decoding, `1..500` limit validation (default `50`), empty `[]` arrays, `Z5` `503` offline action handling, static zero-leak error mapping (`400`/`404`/`409`/`413`/`503`/`502`), full handler matrix tests (`internal/api/handlers_backups{,_actions}_test.go`), and a compiled standalone `synapse` binary OS subprocess smoke test (`cmd/synapse/backup_wiring_test.go`, `--modules echo,alerts,backup`, `0600` `.synbak` zero-leak check, restore drill, fake PBS verify -> `alerts` `backup.verify.failed` incident opening, `SIGINT` shutdown `< 5s`, and `--verify-audit`). All `44` first-party Go packages passed `-race` at `>= 90.2%` (`cmd/synapse` `90.7%`, `internal/api` `91.3%`, `internal/backupsvc` `90.5%`, `modules/backup` `94.5%`, `proto` `100.0%`).

### Added (P6 Slice 1b Core SQLite Migration `0010` & `internal/backupsvc` Core Backup Service, `BB-088`)

- Add forward-only Core SQLite migration `internal/store/migrations/0010_p6_backup.sql` (`LatestSchemaVersion = 10` in `internal/store/migrations.go`) plus `internal/store/backup_policies.go` and `internal/store/backup_runs_drills.go` (`90.2%` `-race` `internal/store` statement coverage, every `.go` file `< 500` lines): create secret-free `backup_policies` (atomic `100`-policy cap, zero URL/`auth_id`/`auth_secret` columns), `backup_runs` (lowercase 64-hex `ciphertext_sha256` CHECK, `ListActiveBackupRunsForSchedule` filtering `WHERE pruned_at = ''`), `backup_verify_results`, `backup_restore_drills`, 5 indexes, atomic `UpdateBackupDrillTimestamp`, cascade deletes, and online consistent `VACUUM INTO` `SnapshotSQLiteBytes` (`0700` temp dir, `maxBytes` cap, 16-byte SQLite magic header check).
- Add Core orchestration package `internal/backupsvc/` (`wire.go`, `service.go`, `policies.go`, `archive_run.go`, `jail.go`, `pbs_and_drill.go`; inventory now **`44` first-party Go packages**, **`90.4%`** `-race` statement coverage, zero `go.mod`/`go.sum`, `cmd/synapse`, `internal/api`, taboo-path, or cross-module production import changes): typed-nil-safe `Z5` fail-isolation checks before Vault/snapshot/RPC I/O, Vault-encrypted `https://`-by-default PBS credentials (`scope = "backup"`, `purpose = "module:backup:pbs"`, `AllowInsecurePBSHTTP` loopback override for tests, write-only secret preservation, secret-free `PolicyView` exposing only `{pbs_configured, pbs_host}`), per-policy `HKDF-SHA256` 32-byte archive keys (`defer clear(rawKey)`), `<= 5 MiB` raw archive cap with symlink-jailed secret-scrubbed lexicon export, atomic `0600` `.synbak` envelopes inside `0700` `<DataDir>/backups/<policy_id>/`, retention pruning, durable outbox events (`backup.run.{succeeded,failed}`, `backup.verify.failed`, `backup.drill.completed`), hash-chained audit entries, deterministic `Start`/`Stop` scheduler loop, and real-engine `modules/backup` integration tests (`backup_test.go`, `service_policies_test.go`, `archive_pbs_drill_test.go`, `edge_cases_test.go`, `integration_test.go`). Default `--modules` stays `echo`; CLI/supervisor opt-in and `/api/v2/backups/*` follow in `P6 Slice 1c`.

### Added (P6 Slice 1a `ADR-031` & Stateless `module.v1` Backup Orchestration, PBS Status/Verify, `AES-256-GCM` Archive Sealing & Restore-Drill Engine `modules/backup`, `BB-087`)

- Record [`ADR-031`](docs/adr/ADR-031-p6-backup-orchestration-module-and-pbs-adapter-boundary.md) defining `modules/backup` as a stateless `module.v1` orchestration engine (`rights: []`, imports strictly Go stdlib, `internal/modulecontract`, and `internal/probeguard`, zero direct SQLite/Vault access, zero external Go dependencies) while preserving Proxmox Backup Server (`PBS`) permanently as the Class `(c)` deduplicating storage engine (`ADR-018`, `N1`). Core SQLite migration `0010`, `internal/backupsvc`, opt-in CLI/supervisor wiring, `/api/v2/backups/*`, embedded Backup UI, Stage 5 `checkpoints`/`firewall`, and `modules/panic` follow in subsequent `P6` slices; default `--modules` stays `echo`.
- Add `modules/backup/` (`backup.go`, `process.go`, `schedule.go`, `pbs.go`, `archive.go`, `drill.go` with matching TDD tests; inventory now **`43` first-party Go packages**, **`94.5%`** `-race` statement coverage, every `.go` file `< 500` lines, zero `go.mod`/`go.sum` or taboo-path edits): token-guarded `GET /healthz` and `GET /manifest` verified over `0600` Unix sockets and `127.0.0.1:0` loopback HTTP (`1 MiB` control / `8 MiB` archive request body caps, `DisallowUnknownFields`), deterministic `POST /v1/schedule-due` schedule/drill/retention evaluator, read-only `probeguard`-guarded `POST /v1/pbs-status` PBS snapshot and verify-task adapter (no redirects, TLS 1.2+, clamped `1000–30000 ms` timeout, `<= 2 MiB` body cap, fixed `error_class` enums, zero token/URL/IP/raw body echoes), deterministic `tar.gz` + `AES-256-GCM` `POST /v1/archive-seal` (12-byte CSPRNG nonce, bound AAD `synapse-backup-v1|<policy_id>|<run_id>|<created_at>`, `clear(key)`, zero key/plaintext echoes), and bounded in-memory `POST /v1/archive-verify` (constant-time `subtle.ConstantTimeCompare` ciphertext SHA-256 verification before decryption, `<= 16 MiB` decompression/tar-bomb cap, unsafe path/symlink/duplicate rejection, `required_entries` check, and 16-byte SQLite header check).

### Added (P5 Slice 3 Bilingual Embedded AI Chat, Providers, Budgets & MCP Keys Tab & `212/212` Browser/Axe Matrix, `BB-086`)

- Add the 100% first-party React 19 + `--syn-*` bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`, `188` new keys / `882` keys total, `0` Open WebUI code `N6`, `0` new npm dependencies in `ui/package.json`) embedded **AI** shadow tab (`ui/src/aiApi.ts`, `ui/src/aiHelpers.ts`, `ui/src/i18n/ai{De,En}.ts`, `ui/src/components/{AIChatSection,AIViews,AIForms}.tsx`, wired in `ui/src/{App.tsx,api.ts,i18n/runtime.ts,styles.css}`, deterministically rebuilt into `internal/ui/static/`): plain-text scrubbed chat with redacted-count badges and mobile-wrapped `.syn-chat-chip` tool-call chips, `Z5` fail-isolation offline/no-provider notices, Vault-encrypted write-only provider CRUD (omitting blank `api_key` on edit, explicit `clear_api_key`), daily UTC budget/rate-limit CRUD, read-only usage/cost log, `admin`-only MCP API keys (never fetched or rendered for `operator` so zero `403` responses occur, one-time `plaintext_key` banner cleared on dismiss/unmount), and `ConfirmModal` delete/revoke gating.
- Add `ui/src/__tests__/aiHelpers.test.ts` and extend `api.test.ts`, `i18n.test.ts`, and `layout.test.ts` (`154/154` combined tests passed, `0` skipped, `99.13%` UI-only / `91.05%` combined line coverage, every `ui/src/` file `< 600` lines, `0` `any`, `0` `window.confirm`, `0` new hex literals), apply minimal mid-word wrap fixes (`syn-project-id` on `audit.col_action` in `DashboardViews.tsx` and `flex-wrap: wrap` on `.syn-widget-head` in `styles.css`), extend `scripts/ui-check/` with `"ai"` default module, dual-mode loopback fake OpenAI-compatible server (chat + sentinel triage), `ai`/`ai-provider-edit`/`ai-confirm`, hex-scoped MCP key leak check, and `ai-role-rbac`, and verify the full Playwright + WCAG 2.1 AA `axe` matrix at **`212/212 clean`** (`0` failing, `0` warnings; `16` AI screenshots plus `alerts`/`audit` wrap fixes visually verified).

### Added (P5 Slice 2b Full 42-Tool Go MCP Parity, Autonomy Interceptor, Tier-3 Approvals, Pre-Flight Checkpoints & Optional HMAC Replay Protection, `BB-085`)

- Add Synapse 3-tier Autonomy Interceptor (`TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL` default path-escape rejection, `TIER_3_SUPERVISED` non-bypassable `apr-...` approval queue bound to `(tool, args_hash)` with single-use consumption and `core_manage_approvals`) and automatic Pre-Flight Time-Machine Checkpoints (`chk-...` + `core_manage_checkpoint`) in `internal/mcp/{autonomy,checkpoints}.go` with zero plaintext secrets stored or echoed.
- Register all **34 remaining mutating tools** (`internal/mcp/{tools_mutating_core,tools_mutating_vault,tools_mutating_ops}.go`) so Go Core MCP exposes **all `42` tools** with automated 100% set-equality parity against `apps/core-web/src/lib/mcp/registered{,Extended}Tools.ts` (`tools_parity_test.go`), strict `read`/`execute`/`admin` scope enforcement, zero `widgets` mutation (`D5`), native Go Core execution for `alerts`, `mcp_keys`, `projects`, `brain_doc`, `cartridges`, and `secrets` (zero plaintext leaks), and an injectable fail-closed `MutationBridge` (`bridge_unavailable`) for deferred `P6`/`P7` domains.
- Add optional HMAC-SHA256 request signing with `±60 s` timestamp skew, `subtle.ConstantTimeCompare`, and a bounded single-use nonce replay cache (`internal/mcp/hmac.go`) wired into `POST /api/v2/mcp` (`internal/api/{server,handlers_mcp}.go`, `cmd/synapse/main.go`, `SYNAPSE_MCP_HMAC_SECRET`, `X-Synapse-MCP-{Timestamp,Nonce,Signature}`, HTTP `401` + `Cache-Control: no-store` on missing/expired/replayed/tampered signatures). `apps/core-web/mcp-stdio.mjs` and `packages/mcp-server/index.mjs` remain intact and identical until `P7` cut-over.

### Added (P5 Slice 2a Go MCP Server Foundation `internal/mcp`, `/api/v2/mcp`, `synapse mcp stdio`, 6 Lexicon Resources & 8 Read-Only Tools, `BB-084`)

- Add pure-Go MCP JSON-RPC 2.0 protocol engine `internal/mcp/` (`protocol.go`, `ratelimit_scrub.go`, `server.go`, `resources.go`, `tools_readonly.go`, `tools_diagnostics.go`, `tools_search.go`, `stdio.go`; first-party Go inventory now **`42` packages**, zero `go.mod`/`go.sum` or taboo-path edits): implement `initialize`, `notifications/initialized`, `ping`, `tools/list` (deterministic alphabetical order with explicit 4-bool `annotations`), `tools/call` (strict `read`/`execute`/`admin` scope enforcement, two-layer Vault+pattern secret scrubbing, bounded `<= 256 KiB` text output, fail-closed hash-chained audit logging), `resources/list`, and `resources/read`, plus a thread-safe per-key sliding-window rate limiter (`60 req/min` default, `512`-bucket cap, `-32002` / HTTP `429`).
- Expose all **6 allowlisted lexicon resources** (`synapse://<project_id>/{Architecture,Memory,Milestones,AGENTS}.md`, `State.json`, `Audit.jsonl`) with strict slug/allowlist checks, symlink-jailed `os.Lstat` regular-file reads (`<= 2 MiB`), `Secrets.enc`/`.synapse-master.key` rejection, secret scrubbing, and Go Core fallbacks, and register the **8 read-only tools** (`readOnlyHint: true`: `node_deep_search`, `core_vault_search`, `core_tail_service_logs`, `core_get_node_telemetry_history`, `core_system_ota_status`, `core_run_platform_self_test` rejecting `toggle_debug` with `-32001`, `synapse_list_peers`, `synapse_get_project_state`).
- Wire Streamable HTTP `POST /api/v2/mcp` (`internal/api/handlers_mcp.go` + `internal/api/server.go`: fail-closed `Authorization: Bearer syn_mcp_...` / `X-Synapse-MCP-Key` without session fallback or cookie session + CSRF/same-origin, `401`/`403`/`405`/`429`, `Cache-Control: no-store`) and air-gapped `synapse mcp stdio` (`cmd/synapse/mcp_cmd.go` + `cmd/synapse/main.go`, `1 MiB` line cap, stderr-only diagnostics). `apps/core-web/mcp-stdio.mjs` and `packages/mcp-server/index.mjs` stay identical and intact until `Slice 2b`.

### Added (P5 Slice 1c `synapse module ai` Opt-In CLI/Supervisor Wiring, Outbox Sentinel Consumer, Authenticated `/api/v2/ai/*` API & Built-Binary Smoke, `BB-083`)

- Wire `synapse module ai` CLI subcommand dispatch (`cmd/synapse/main.go`), opt-in `module.v1` supervisor registration (`AllowedRights: []`, keeping default `--modules` strictly `"echo"`), typed-nil-safe `aisvc.ModuleCaller`, and durable `"module:ai"` outbox consumer (`cmd/synapse/modules_wiring.go`) invoking `aisvc.Service.ConsumeEnvelope` for read-only sentinel triage (`alerts.incident.opened` / `logs.error_burst.detected` -> `ai.triage.completed`, `ai.*` self-events skipped in O(1)).
- Move `if !s.ModuleAvailable(ctx)` ahead of budget and provider checks in `internal/aisvc/complete.go` and `internal/aisvc/triage.go` so disabled or circuit-open `ai` modules fail closed with `ErrModuleUnavailable` (`503`, `Z5`) even when zero providers are configured.
- Add authenticated `"mode": "shadow"` `/api/v2/ai/*` HTTP routes (`internal/api/handlers_ai.go`, `internal/api/handlers_ai_admin.go`, wired in `internal/api/server.go` with `Cache-Control: no-store`, session/RBAC/CSRF parity, `DisallowUnknownFields` rejecting external `redact_secrets`, raw control-char validation on `project_id`, empty `[]` JSON arrays, and fixed static error mapping `400`/`404`/`409`/`429`/`503`): `GET`/`PUT`/`DELETE /api/v2/ai/providers` (write-only `api_key`, secret-free `ProviderStatus`), `GET`/`PUT`/`DELETE /api/v2/ai/budgets`, `GET /api/v2/ai/usage` (`1..500`), `GET`/`POST /api/v2/ai/conversations`, `GET /api/v2/ai/conversations/<id>/messages`, `DELETE /api/v2/ai/conversations/<id>` (`admin`), `POST /api/v2/ai/chat`, and `admin`-only `GET`/`POST`/`DELETE /api/v2/ai/mcp-keys` (`plaintext_key` shown once on `201`, zero plaintext keys or SHA-256 hashes on `GET` or audit). Verified end-to-end via RBAC/CSRF/zero-secret-leak handler tests and a compiled-binary OS subprocess smoke test (`--modules echo,ai` + `--verify-audit`; `cmd/synapse` `92.5%`, `internal/aisvc` `93.4%`, `internal/api` `91.3%` `-race` coverage, `41` first-party Go packages `>= 90.2%`, zero `go.mod`/`go.sum` or taboo-path edits). `Slice 2` (42-tool Go MCP server), `Slice 3` (embedded SPA chat `ADR-009`, zero Open WebUI code `N6`), and the sentinel Replacement Gate remain open.

### Added (P5 Slice 1b Core SQLite Migration `0009` & `internal/aisvc` Core AI Service, `BB-082`)

- Add forward-only Core SQLite migration `internal/store/migrations/0009_p5_ai.sql` (`LatestSchemaVersion = 9` in `internal/store/migrations.go`) plus `internal/store/ai_conversations.go` and `internal/store/ai_usage_budgets.go` (`91.5%` `-race` `internal/store` statement coverage): create `ai_conversations` (atomic `500`-row cap), `ai_messages` (`ON DELETE CASCADE`, bounded `1..500` chronological reads), secret-free `ai_provider_usage` (tokens, USD cost estimate, fixed `error_class` enum, rolling-window `SumAIUsageSince`), `ai_budgets` (`0` = unlimited dimension, non-negative constraints), and `ai_mcp_keys` (64-char lowercase `SHA-256` hex check constraint, `json:"-"` on `KeyHashSHA256`).
- Add Core orchestration package `internal/aisvc/` (`wire.go`, `service.go`, `providers.go`, `budgets.go`, `complete.go`, `triage.go`, `mcp_keys.go`; first-party Go inventory now **`41` packages**, `93.4%` `-race` statement coverage, every `.go` file `< 500` lines, zero `go.mod`/`go.sum`, taboo-path, or cross-module production import changes): Vault-encrypted provider registry (`scope = "ai"`, `purpose = "module:ai:providers"`, max `5` enabled providers, secret-free `ProviderStatus`, write-only `api_key` preservation/clearing), `"global"` + scoped daily UTC token/cost budget and per-minute rate-limit guards, scrubbed conversation/message persistence with `ai.tool.invoked` outbox events (tool names/counts only), read-only sentinel outbox triage (`alerts.incident.opened` / `logs.error_burst.detected` -> `ai.triage.completed` with O(1) `ai.*` loop guard and deterministic `ai:triage:<event_id>` idempotency key), and constant-time hashed `syn_mcp_<hex>` API key lifecycle, verified against a real `modules/ai` `Engine`, `vault.Vault`, `store.Store`, `events.Outbox`, and `audit.Logger` (zero plaintext secrets across Core SQLite tables, audit, and `ai.*` outbox rows). Default `--modules` stays `echo` and `apps/core-web` `/api/orchestrator` & `/api/mcp` remain unchanged; `/api/v2/ai/*` and CLI opt-in follow in `P5 Slice 1c`.

### Added (P5 Slice 1a `ADR-030` & Stateless `module.v1` Go AI Provider & Sentinel Triage Engine `modules/ai`, `BB-081`)

- Record [`ADR-030`](docs/adr/ADR-030-p5-go-ai-provider-module-and-fail-isolated-execution.md) defining `modules/ai` as a stateless, fail-isolated `module.v1` Go AI provider and read-only sentinel triage engine (`rights: []`, imports strictly Go stdlib, `internal/modulecontract`, and `internal/probeguard`, zero direct SQLite/Vault access, zero external Go SDKs, enforcing `Z5`, `N2`, `N6`, `R3`, and `D5`; Core SQLite migration `0009`, `internal/aisvc`, CLI opt-in, 42-tool Go MCP server, and embedded SPA chat follow in `Slice 1b`–`3`, keeping default `--modules echo` and `apps/core-web` `/api/orchestrator` & `/api/mcp` unchanged).
- Add stateless `module.v1` package `modules/ai` (`ai.go`, `process.go`, `scrub.go`, `providers.go`, `anthropic.go`, `complete.go`, `triage.go`; first-party Go inventory now **`40` packages**, **`96.1%`** `-race` statement coverage, every `.go` file `< 500` lines, zero `go.mod`/`go.sum` or taboo-path changes): verify `GET /healthz` and `GET /manifest` (`rights: []`) over `0600` Unix sockets and `127.0.0.1` loopback HTTP; implement `"openai_compat"` (`<base_url>/chat/completions`) and native `"anthropic"` Messages (`<base_url>/v1/messages`, `x-api-key`, `anthropic-version: 2023-06-01`, top-level `system` separation, `tool_use`/`tool_result` mapping, prompt-cache token counts) adapters SSRF-guarded through `internal/probeguard` (no HTTP redirects, TLS 1.2+, clamped `1000–60000 ms` timeouts, `<= 2 MiB` response body cap, fixed `error_class` enum with zero API-key or raw error-body echoes); implement `POST /v1/complete` (ordered `<= 5`-provider fallback chain, `<= 100` messages, bounded retry on transient `429`/`5xx`/timeouts, immediate `401`/`403` failover, two-way secret scrubbing via `ScrubText` & `ScrubJSONArguments`, deterministic USD cost estimation); and implement read-only `POST /v1/triage` (`alerts.incident.opened` / `logs.error_burst.detected`, `<untrusted_telemetry_data>` raw + JSON-escaped delimiter escaping, destructive-command filtering).

### Added (P4c TS-to-Go Stage 3 Closeout: Go Core `/api/v2/debug` Diagnostics & Secret-Scrubbed Read-Only `/api/v2/service-ops`, `BB-080`)

- Add closed-by-default Go Core `/api/v2/debug` (`internal/api/handlers_debug.go`, `internal/api/handlers_debug_prober.go`, wired via `api.DebugEnvVar = "SYNAPSE_DEBUG"` and `ServerConfig.DebugEnabled`/`GatewayDebug` in `internal/api/server.go` and `cmd/synapse/main.go`, resolving `R19` host-path redaction on Go Core while keeping transitional `apps/core-web` `/api/debug` unchanged until `P7`): enforce fail-closed `404 Not Found` (`Cache-Control: no-store`) unless **both** `SYNAPSE_DEBUG=1` **and** an authenticated `admin` Go-Core session are present (returning `404`, never `401`/`403`/`405`, to unauthenticated and `operator` callers), `405` (`Allow: GET, POST`) on other methods, and `sameOriginOrAbsent` + `VerifyCSRF` (`403`) + `DisallowUnknownFields()` (`400`) on `POST`; serve `GET /api/v2/debug` (`mode: "stage3"`, runtime/store/module/job/outbox/audit counters, `HTTPGatewayDebugProber` `2.5 s` / `256 KiB` redirect-disabled `GET <GatewayControlURL>/api/v1/nodes` node count + sanitized `error_class`, and up to `15` sanitized `recent_audit` records) and `POST /api/v2/debug` (`self_test` / `run_self_test` across `sqlite_store`, `audit_chain`, `module_supervisor`, `outbox_and_jobs`, and `gateway_control`, appending hash-chained `debug.self_test`) with **zero** host filesystem paths, URLs, IPv4/IPv6 literals, or secrets.
- Add strictly read-only, secret-scrubbed `GET /api/v2/service-ops` (`internal/api/handlers_service_ops.go`, `internal/api/handlers_service_ops_views.go`, wired in `internal/api/server.go`, closing out **TS-to-Go Stage 3** per `ADR-016`): authenticate `admin` and `operator` Go-Core sessions (`401` unauthenticated; `405` `Allow: GET` on `POST`/`PUT`/`PATCH`/`DELETE` deferring mutating stack/deploy/domain/firewall operations to `P6`/`P7` and pointing live log/telemetry callers to `/api/v2/logs/*` and `/api/v2/health/hosts*`), validate `^[a-z0-9][a-z0-9-]{1,63}$` `project_id` (`400` on invalid/traversal slugs), and inspect symlink-jailed (`filepath.Rel` + `os.Lstat` regular-file checks), `2 MiB`-bounded `<dataDir>/projects/<project_id>/{Domains,SelfHealing,ServiceLinks,CronJobs,GitStacks}.json` (`.bak` -> `"default"` fallback, zero disk writes), scrubbing `SelfHealing.json` (`50`-event cap) and `CronJobs.json` (`100`-job cap, `<= 240`-char `last_output`, raw `command` hidden behind `command_configured: bool`) of `Bearer`/`syn_*`/`ghp_*`/`github_pat_*`/`sk-*`/`password=`/`secret=`/`token=`/`api_key=`/PEM markers and stripping `GitStacks.json` (`100`-stack cap) URL userinfo while omitting `webhook_token_sha256`, `webhook_token_preview`, `start_command`, and `last_output` (`39` first-party Go packages unchanged, `internal/api` `91.8%`, `cmd/synapse` `91.6%` statement coverage, zero `go.mod`/`go.sum` or taboo-path edits).

### Added (P4 Slice 2c Bilingual Embedded Logs Shadow Tab & `196/196` Browser/Axe Matrix, `BB-079`)

- Add the bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`, `694` keys total) **Logs** shadow-mode tab in the embedded Go-Core SPA (`ui/src/logsApi.ts`, `ui/src/logsHelpers.ts`, `ui/src/i18n/logs{De,En}.ts`, `ui/src/components/{LogsViews,LogsForms}.tsx`, `ui/src/App.tsx`, `ui/src/styles.css`; every file in `ui/src/` strictly `< 600` lines, `0` `any`, `0` `window.confirm`, `0` new hex literals, zero Go backend or taboo-path edits) wired to `/api/v2/logs/*` (`ADR-029`): non-blocking `Promise.allSettled` startup loading, shadow and module-unavailable notices (keeping SQLite saved queries and stream bookmarks readable while disabling live `Run Query` and `Evaluate Burst` when `module_available === false`), responsive `.syn-table-stack` Live Log Explorer (never transmitting `redact_secrets` over HTTP, rendering scrubbed `[REDACTED_SECRET]` output as plain text, cursor pagination, and sanitized `error_class` notices) and Error Burst Check (`POST /api/v2/logs/detect-burst`) for both `admin` and `operator`, plus `admin`-only saved-query and stream-bookmark CRUD (rejecting secret markers in `contains` and `note`, ID-omitted `PATCH` payloads, reduced-motion `focusFormOnOpen` + `cancelFormOnEscape` + `restoreFormFocus`, `ConfirmModal` delete gating, and one-click `Bookmark Timestamp` prefill); rebuild `internal/ui/static/`.
- Add `ui/src/__tests__/logsHelpers.test.ts` (`100.00%` line/branch/function coverage on `logsHelpers.ts`) and extend `api.test.ts`, `i18n.test.ts`, and `layout.test.ts` (including `< 600`-line, zero-hex, and `HTMLFormElement` DOM-clobbering regression guards; `76/76` UI-only tests at `99.81%` instrumented line coverage), extend `scripts/ui-check/` (`default --modules echo,widgets,status,health,alerts,logs`, deterministic clean-room `<dataDir>/workspaces/demo/app.log` seeding + SQLite saved-query/bookmark fixtures, `logs`/`logs-edit`/`logs-confirm`, and `logs-role-rbac` in `matrix.mjs` + `matrix.test.mjs`), and verify the full Playwright + WCAG 2.1 AA `axe` matrix at **`196/196` clean** (`0` failing, `0` warnings; Dozzle and `Loki + Promtail` remain active until the `P4` Replacement Gate).

### Added (P4 Slice 2b Core SQLite Migration `0008`, `internal/logsvc`, Opt-In `synapse module logs` CLI/Supervisor Wiring & Authenticated `/api/v2/logs/*` Shadow API, `BB-078`)

- Add forward-only Core SQLite migration `0008_p4_logs.sql` (`LatestSchemaVersion = 8` in `internal/store/migrations.go`) and `internal/store/logs_meta.go` (`91.5%` `internal/store` statement coverage): create `log_saved_queries` (`200`-query transactional cap, `source IN ('journald','docker','workspace')`, `level IN ('','info','warn','error')`, `limit_lines BETWEEN 1 AND 500`) and `log_stream_bookmarks` (`200`-bookmark transactional cap, UTC RFC3339 `anchor_ts`) with zero raw-log, cursor, or Vault-secret persistence, plus read-only `ListVaultScopesByPurpose` (`SELECT DISTINCT scope FROM vault_entries WHERE purpose = ? ORDER BY scope ASC`) without modifying `internal/vault/**`.
- Add Core orchestration package `internal/logsvc` (`wire.go`, `validate.go`, `service.go`; first-party Go inventory now **`39` packages**, `97.8%` statement coverage, zero `go.mod`/`go.sum` or taboo-path changes, zero cross-module Go imports in production code): validate `^[a-z0-9][a-z0-9-]{1,47}$` slug IDs, names (`1..128` chars), secret-free notes (`<= 280` chars), per-source target allowlists (`ADR-029`), cursors, and UTC RFC3339 timestamps; record hash-chained `audit_logs` actions (`logs.query.saved`, `logs.query.updated`, `logs.query.deleted`, `logs.bookmark.created`, `logs.bookmark.deleted`, `logs.burst.detected`); resolve active `"project-secrets"` read-only per call (`len >= 6` after trim, fail-closed `ErrSecretsUnavailable` on Vault decrypt errors, empty Vaults handled cleanly, zero caching or echoing); guard against Go typed-nil `ModuleCaller` interfaces; and publish scrubbed `logs.error_burst.detected` events to `events.Outbox` using `event.IdempotencyKey` for automatic `"module:alerts"` incident evaluation.
- Wire `synapse module logs` CLI subcommand dispatch (`cmd/synapse/main.go`), opt-in `module.v1` supervisor registration (`AllowedRights: []`, `<dataDir>/workspaces` `0700` read-only workspace jail root unless `SYNAPSE_LOGS_WORKSPACE_ROOT` is set, keeping default `--modules` strictly `"echo"`), and authenticated `"mode": "shadow"` endpoints under `/api/v2/logs/*` (`internal/api/handlers_logs.go` + `internal/api/server.go`: `queries`, `queries/<id>` with ID-immutable `PATCH` merge, `bookmarks`, `bookmarks/<id>`, `query`, and `detect-burst` rejecting external `redact_secrets` fields and returning `503` when `logs` is disabled while keeping SQLite metadata readable), verified by RBAC/CSRF/secret-redaction handler tests and a built-binary OS subprocess smoke test (`--modules echo,logs,alerts` + `--verify-audit`; `internal/api` `92.0%`, `cmd/synapse` `91.8%` coverage; Dozzle and `Loki + Promtail` remain active; bilingual embedded Logs UI follows in `P4 Slice 2c`).

### Added (P4 Slice 2a `ADR-029` & Stateless Read-Only `module.v1` Logs Engine `modules/logs`, `BB-077`)

- Record [`ADR-029`](docs/adr/ADR-029-p4-readonly-logs-module-and-secret-scrubbing.md) defining `modules/logs` as a stateless, strictly read-only `module.v1` engine (`rights: []`, imports restricted to Go stdlib and `internal/modulecontract`, zero shell execution, `<= 500`-line / `<= 512 KiB` bounded responses, two-layer Vault + pattern secret scrubbing, and Dozzle `Class (a)` / `Loki + Promtail` `Class (b)` boundaries; Core SQLite migration `0008`, `internal/logsvc`, `/api/v2/logs/*`, `synapse module logs` CLI opt-in, and bilingual embedded UI follow in `P4 Slice 2b`/`2c`, keeping default `--modules echo` unchanged).
- Add stateless `module.v1` package `modules/logs` (`logs.go`, `process.go`, `scrub.go`, `sources.go`, `query.go`, `burst.go`; first-party Go inventory now **`38` packages**, `95.6%` statement coverage, zero `go.mod`/`go.sum` or taboo-path changes): verify `GET /healthz` and `GET /manifest` (`rights: []`) over `0600` Unix sockets and `127.0.0.1` loopback HTTP; implement `ScrubLine` (Layer 1 longest-first known Vault secrets `len >= 6`, Layer 2 PEM private key blocks/headers, `Bearer`, `syn_setup_*`/`syn_join_*`/`syn_sess_*`, `ghp_*`/`github_pat_*`, `sk-*`, and `password`/`secret`/`token`/`api_key` key-value pairs, plus ANSI/control character stripping preserving `\t`); add strict allowlist validation and read-only `LogSource` adapters (`WorkspaceFileSource` jailed via `os.Lstat` + `filepath.EvalSymlinks`, argv-only `ExecJournaldSource`, and argv-only `ExecDockerSource`); implement bounded `POST /v1/query` (`1 <= limit <= 500`, `<= 512 KiB`, post-scrub substring filtering, cursor pagination, sanitized `error_class` mapping); and implement deterministic `POST /v1/detect-burst` emitting scrubbed `logs.error_burst.detected` events (`sample_message <= 240` chars, deterministic `idempotency_key`).

### Added (P4 Slice 1d Bilingual Embedded Alerts Tab & `180/180` Browser/Axe Matrix, `BB-076`)

- Add the bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`, `560` keys total) **Alerts** shadow-mode tab in the embedded Go-Core SPA (`ui/src/alertsApi.ts`, `ui/src/alertsHelpers.ts`, `ui/src/i18n/alerts{De,En}.ts`, `ui/src/components/{AlertsViews,AlertsForms}.tsx`, `ui/src/api.ts`, `ui/src/App.tsx`, `ui/src/styles.css`; every file in `ui/src/` strictly `< 600` lines, `0` `any`, `0` `window.confirm`, `0` new hex literals, zero Go backend edits) wired to `/api/v2/alerts/*`: non-blocking `Promise.allSettled` startup loading, shadow and module-unavailable notices (keeping SQLite rules, silences, channel statuses, incidents, deliveries, and briefings readable while disabling `Generate Briefing` when `module_available === false`), responsive `.syn-table-stack` tables with `Acknowledge` (`POST /api/v2/alerts/incidents/<id>/ack`) for both `admin` and `operator`, and `admin`-only rule/silence CRUD (rejecting self-emitted `alerts.*` event types client-side, ID-omitted `PATCH` rule merge with `quiet_hours: null` clearing, reduced-motion `focusFormOnOpen` + `cancelFormOnEscape`), write-only `ntfy`/`webhook`/`smtp` Vault channel forms (clearing secret inputs after save and never pre-filling or echoing credentials), `ConfirmModal` delete gating, and clean-room morning-briefing generation; rebuild `internal/ui/static/`.
- Add `ui/src/__tests__/alertsHelpers.test.ts` (`100.00%` line/branch/function coverage on `alertsHelpers.ts`) and extend `api.test.ts`, `i18n.test.ts`, and `layout.test.ts` (`125/125` combined tests; `65/65` UI-only tests at `99.72%` instrumented line coverage), extend `scripts/ui-check/` (`default --modules echo,widgets,status,health,alerts`, clean-room loopback HMAC webhook + real outbox `health.check.down` incident/delivery + morning briefing fixtures with redacted secrets, `alerts`/`alerts-edit`/`alerts-confirm`/`alerts-role-rbac`, and deterministic `status-uptime-fixture` DOM wait), and verify the full Playwright + WCAG 2.1 AA `axe` matrix at **`180/180` clean** (`0` failing, `0` warnings).

### Added (P4 Slice 1c `synapse module alerts` Opt-In CLI/Supervisor Wiring, Authenticated `/api/v2/alerts/*` API & Built-Binary Smoke, `BB-075`)

- Wire `synapse module alerts` CLI subcommand dispatch (`cmd/synapse/main.go`), opt-in `module.v1` supervisor registration (`AllowedRights: []`), Vault-backed `alertsvc.Service` construction, and durable `"module:alerts"` outbox consumer registration (`cmd/synapse/modules_wiring.go`) strictly when `alerts` is enabled in `--modules` / `SYNAPSE_ENABLED_MODULES` (keeping default `--modules` strictly `"echo"`, guarding against Go typed-nil `ModuleCaller` interfaces, and rejecting/ignoring self-emitted `alerts.*` outbox topics in `internal/alertsvc` to prevent recursive feedback loops).
- Add authenticated `"mode": "shadow"` management endpoints under `/api/v2/alerts/*` (`internal/api/handlers_alerts_manage.go`, `internal/api/handlers_alerts_channels.go`, wired in `internal/api/server.go` while keeping `P3c` read-only `GET /api/v2/alerts` and `405` `POST /api/v2/alerts` 100% unchanged): `GET`/`POST /api/v2/alerts/rules`, `GET`/`PATCH`/`DELETE /api/v2/alerts/rules/<id>` (merging onto prior config while rejecting ID mutations), `GET`/`POST /api/v2/alerts/silences` (`?active=true`), `DELETE /api/v2/alerts/silences/<id>`, secret-free `GET /api/v2/alerts/channels` and `PUT`/`DELETE /api/v2/alerts/channels/<ntfy|webhook|smtp>` (returning exclusively `{ channel, configured, updated_at }` with zero plaintext token/URL/password leaks in HTTP responses or `audit_logs`), `GET /api/v2/alerts/incidents` (`?state=open|acknowledged|resolved&limit=1..500`), `POST /api/v2/alerts/incidents/<id>/ack` (`admin` + `operator` + CSRF), `GET /api/v2/alerts/deliveries` (`?limit=1..500`), and `GET`/`POST /api/v2/alerts/briefings` (`?limit=1..100`, `201` on `POST` or `503` when `alerts` is disabled), verified by exhaustive RBAC/CSRF/secret-redaction unit tests and a live + compiled-binary OS subprocess smoke test (`--modules echo,health,alerts` with `HMAC-SHA256` webhook delivery; `internal/alertsvc` `95.6%`, `internal/api` `92.5%`, `cmd/synapse` `91.9%` coverage, `37` Go packages, zero `go.mod`/`go.sum` or taboo-path changes).

### Added (P4 Slice 1b Core SQLite Migration `0007` & `internal/alertsvc` Core Service, `BB-074`)

- Add forward-only Core SQLite migration `0007_p4_alerts.sql` (`LatestSchemaVersion = 7` in `internal/store/migrations.go`) and focused persistence files `internal/store/alerts_rules.go` + `internal/store/alerts_incidents.go` (`91.2%` `internal/store` statement coverage): create `alert_rules` (atomic `200`-rule transaction ceiling), `alert_silences` (atomic `100` active-silence transaction ceiling + expired pruning), `alert_incidents` (partial unique active `dedup_key` index `WHERE state IN ('open','acknowledged')`), secret-free `alert_deliveries` (check-constrained sanitized `error_class` enum and zero URL/token/password columns), and `alert_briefings`, plus transactional `CommitAlertTransition` staging incident state transitions, queued delivery rows, and `Outbox.PublishTx` in a single writer transaction with full rollback on publish error.
- Add Core package `internal/alertsvc` (`wire.go`, `service.go`, `validate.go`, `channels.go`, `engine.go`, `briefing.go`; inventory now **`37` first-party Go packages**, `95.6%` statement coverage, zero `go.mod`/`go.sum` or taboo-path changes, zero cross-module Go imports in production code): enforce `^[a-z0-9][a-z0-9-]{1,47}$` rule/silence IDs, `1 MiB` strict JSON decoding, Vault-encrypted write-only channel configurations (`SetChannelConfig` / `GetChannelStatus` / `ListChannelStatuses` / `DeleteChannelConfig` under dedicated scope `"alerts"` and HKDF purpose `"module:alerts:channels"` returning only `{ channel, configured, updated_at }`), `HandleEvent` / `ConsumeEnvelope` evaluation over `modules/alerts` `POST /v1/evaluate` emitting `alerts.incident.opened`, `alerts.incident.resolved`, and `alerts.notification.queued` (`alerts:<dedup_key>:<action>:<unix_ts>`) and dispatching configured channels via `POST /v1/deliver`, `AcknowledgeIncident`, and `GenerateBriefing` (`POST /v1/briefing`), verified end-to-end against a real `modules/alerts` `Engine`, SQLite `Store`, `vault.Vault`, `events.Outbox`, `audit.Logger`, and loopback `ntfy`/HMAC-webhook receivers (deferring CLI/supervisor opt-in and mutating `/api/v2/alerts/*` HTTP routes to `P4 Slice 1c`).

### Added (P4 Slice 1a `ADR-028` & Stateless `module.v1` Alerts Engine `modules/alerts`, `BB-073`)

- Record [`ADR-028`](docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md) permanently consolidating `notify` into `modules/alerts` (`modules/notify/README.md` retained as an archival stub; external `ntfy` and host `Postfix` stay Class `(b)` external relays; Core SQLite migration `0007`, `internal/alertsvc`, CLI registration, and mutating `/api/v2/alerts` follow in `P4 Slice 1b`, keeping `--modules echo` as default and legacy scripts untouched until the `P4` Replacement Gate).
- Add stateless `module.v1` package `modules/alerts` (`alerts.go`, `process.go`, `evaluate.go`, `evaluate_validate.go`, `briefing.go`, `deliver.go`, `smtp.go`; `36` first-party Go packages total, `95.8%` statement coverage, zero `go.mod`/`go.sum` changes, imports restricted to Go stdlib, `internal/modulecontract`, and `internal/probeguard`): verify `GET /healthz` and `GET /manifest` (`rights: []`) over `0600` Unix sockets and `127.0.0.1` loopback HTTP, evaluate ordered rules, UTC quiet hours (overnight wrap + severity bypass), active silences (`starts_at <= now < ends_at`), escalation steps (`escalate_after_s`), and `<rule_id>:<event_type>:<entity_id>` dedup keys via `POST /v1/evaluate`, render clean-room morning briefings (`SHA-256` `content_hash`, rejecting raw URLs, IP literals, and secrets) via `POST /v1/briefing`, and dispatch SSRF-guarded `ntfy`, `HMAC-SHA256` signed webhooks (`X-Synapse-Signature-256`), and TLS 1.2+ CRLF-guarded `net/smtp` (`STARTTLS` or implicit TLS) via `POST /v1/deliver` with sanitized `error_class` responses and zero credential leakage.

### Added (P3c TS-to-Go Stage 2 Go Core `/api/v2/metrics` & Read-Only `/api/v2/alerts`, `BB-072`)

- Add `GET /api/v2/metrics` (`internal/api/handlers_metrics.go` wired via `api.ServerConfig.MetricsToken` from `SYNAPSE_METRICS_TOKEN` in `cmd/synapse/main.go`): enforce closed-by-default `404` when `SYNAPSE_METRICS_TOKEN` is unset (even for authenticated `admin` sessions), `405` on non-`GET`, constant-time `SHA-256`/`subtle.ConstantTimeCompare` scrape-token authentication (`Authorization: Bearer` ignoring `syn_sess_` session prefixes, `X-Synapse-Metrics-Token`, or `?token=`) or authenticated `admin` Go-Core session (`operator` sessions without scrape token rejected with `401`), and dual OpenMetrics/Prometheus (`text/plain; version=0.0.4; charset=utf-8`) + JSON (`?format=json` or `Accept: application/json`) output across 17 live nil-safe Go Core counters with `Cache-Control: no-store` and zero secret, monitor-target, or host-IP leakage.
- Add read-only `GET /api/v2/alerts` (`internal/api/handlers_alerts.go` wired via `api.ServerConfig.DataDir` for `admin` and `operator` sessions, returning `405` on `POST`/`PUT`/`PATCH`/`DELETE` noting mutating alert endpoints stay deferred to `P4` Stage 3): enforce strict `^[a-z0-9][a-z0-9-]{1,63}$` `project_id` validation + `os.Lstat` regular-file containment, read `<DataDir>/projects/<project_id>/Alerts.json` with read-only `.bak` fallback (`2 MiB` cap, zero disk writes, clean defaults when absent), redact `telegram_bot_token`, `telegram_chat_id`, `discord_webhook_url`, and `webhook_url` strictly to `*_configured` booleans (plus historical event substring scrubbing and `100`-event cap), and include unified `health_incidents` from `healthsvc` (`internal/api` `92.7%`, `cmd/synapse` `91.9%` coverage, zero `go.mod`/`go.sum` or `v2.5.1` `apps/core-web` changes).

### Added (P3b Slice 5a `axon` v3 Safe A/B Binary Slot Staging, Pre-Flight Checkpoint & Watchdog Auto-Rollback Engine, `BB-071`)

- Add stdlib-only `agents/axon/internal/updater` (`slots.go`, `state.go`, `fetch.go`, `manager.go`, `rollback.go`, `watchdog.go`, `canary.go`, `35` first-party Go packages total, `95.2%` statement coverage, zero `go.mod`/`go.sum` or taboo-path changes) implementing `R7` and `axon-safe-update`: configurable `RootDir` A/B slot layout (`slots/slot-{a,b}/axon` + portable atomic `current` symlink/pointer-file swap and strict `0600` `update-state.json`), Pre-Flight Checkpoints (`checkpoints/chk-axon-<UTC>-<rand>.json`, mode `0600`), and HTTPS-only `64 MiB`-bounded candidate streaming rejecting plain HTTP, userinfo, and cross-scheme redirects (`ErrInsecureTransport`).
- Enforce fail-closed candidate promotion via constant-time `SHA-256` verification (`ErrChecksumMismatch`), optional `SignatureVerifier` (`ErrSignatureInvalid`), and injectable `BinaryValidator` self-test (`NewExecBinaryValidator` `<staged> version`, `ErrCandidateValidation`), serialized `StageAndSwitch` (idempotent `NoOp` digest check, `ErrPendingConfirmation` rollback-slot protection, immediate revert on synchronous `RestartTrigger` failure), post-restart `ConfirmOrRollback` tunnel watchdog automatically reverting to `PreviousSlot` on timeout or `ErrProbeFatal` while preserving `0600` mTLS identity files (`ca.crt`, `client.crt`, `client.key`), and `SelectCanaryBatch`/`CanProceedFleetRollout` single-canary-first rollout gates.

### Added (P3b Slice 4a Pure-Go `minisign` Verifier Foundation & `synapse verify` CLI, `BB-070`)

- Add pure-Go, zero-network `internal/minisign` (`publickey.go`, `verify.go`, `checksums.go`, `34` first-party Go packages total, zero `go.mod`/`go.sum` changes) implementing `ADR-021`: 42-byte `Ed25519` public key parsing (`RW...` and 2-line `.pub`) + `KeyRing` (`current` + `next` rotation overlap), 4-line `.minisig` verification (`64 KiB` cap, LF/CRLF, streaming prehashed `"ED"` `BLAKE2b-512` in O(1) memory and `64 MiB`-bounded legacy `"Ed"`, mandatory primary + trusted-comment global `Ed25519` signature check under the same key ID), and signed `SHA256SUMS.txt` verification (`VerifyChecksumManifest` / `VerifyArtifactWithSums`, verifying manifest signature before parsing or reading artifacts, GNU/BSD line support, duplicate/conflict and path-traversal rejection, and `subtle.ConstantTimeCompare` `SHA-256` checking).
- Add air-gapped `synapse verify` CLI subcommand (`cmd/synapse/verify_cmd.go` wired in `cmd/synapse/main.go`) supporting Mode 1 direct file verification (`--file`, `--sig`) and Mode 2 signed `SHA256SUMS.txt` verification (`--sums`, `--sums-sig`, `--artifact`, `--artifact-name`) with repeatable `--pubkey` / `--pubkey-file` key rings and deterministic human-readable or `--json` output, backed by operational guide `docs/MINISIGN.md` (`< 150` lines), cross-implementation RFC 8032 / OpenSSL 3 wire vectors, and property-based bit-flip soundness tests (`internal/minisign` `98.0%`, `cmd/synapse` `91.9%` coverage).

### Added (P3b Slice 3b Host & Container Telemetry UI in Embedded Health Tab, `BB-069`)

- Add typed `HealthHostMetric`, `HealthHostsResponse`, and `HealthHostMetricsResponse` contracts plus `badgeClassForHostOnline` in `ui/src/api.ts`, pure locale-aware formatters (`formatBytes`, `formatPercent`, `formatHealthyRatio`, `hostMetricsPath`) in `ui/src/healthHelpers.ts` (`100.00%` line/branch/function coverage), `27` matching `de`/`en` `health.hosts_*` keys (`401` keys total, informal `"du"`), and dedicated `ui/src/components/HealthHostsSection.tsx` mounted in `HealthViews.tsx` (`< 600` lines per file, `styles.css` unchanged, `0` raw hex literals, `0` `window.confirm`) rendering read-only host & container snapshots and a per-node `limit=25` **Host Metrics History** sub-card with `Escape`/Close opener focus return for both `admin` and `operator`; rebuild `internal/ui/static/`.
- Extend `scripts/ui-check/` (`server.mjs`, `bootstrap.mjs`, `matrix.mjs`, `views.mjs`, `run.mjs`, `README.md`) with a loopback-only fake `core-gateway` (`127.0.0.1:0`, per-run random `>= 32`-char `SYNAPSE_INTERNAL_TOKEN`, answering exclusively `GET /api/v1/nodes` with two clean-room `*.example.invalid` nodes while keeping `/api/v1/tokens` `404`) and a dedicated `health-host-history` browser view across `admin` and `operator`, `1440` and `390` px, and `de` and `en` (`115/115` combined UI tests, `57/57` UI-only tests at `99.59%` instrumented line coverage, and **`164/164` clean** Playwright + WCAG 2.1 AA `axe` captures with `0` warnings).

### Added (P3b Slice 3a Host & Container Telemetry Core Persistence, Gateway Ingestion & Shadow API, `BB-068`)

- Add forward-only SQLite migration `0006_p3b_host_metrics.sql` (`LatestSchemaVersion = 6`) and `internal/store/health_host_metrics.go` (`InsertHostMetric`, `ListLatestHostMetrics`, `ListHostMetrics`, `PruneHostMetricsBefore`) persisting sanitized node and container snapshots (`UNIQUE(node_id, ts)`, newest-first history bounded to `1..500`, daily 30-day UTC retention retaining the exact cutoff row, and zero `remote_addr`, secret, or container environment/command columns).
- Add injectable `HostSnapshotSource` (`internal/healthsvc/hosts.go`) and `GatewayHostSource` (`internal/healthsvc/gateway_source.go`) polling `GET <baseURL>/api/v1/nodes` with `X-Synapse-Internal-Token` (`3 s` timeout, redirects disabled, `2 MiB` body cap, skipping empty/invalid `node_id` or `nil` `last_heartbeat`, counting services and non-empty `container_name` containers, clamping finite percentages to `[0, 100]` and non-negative byte counters, and 30-second periodic polling cleanly joined in `Start`/`Stop`).
- Expose read-only shadow endpoints `GET /api/v2/health/hosts` and `GET /api/v2/health/hosts/<node_id>/metrics?limit=N` (`internal/api/handlers_health_hosts.go`, `admin` + `operator`, `"mode": "shadow"`, default `limit=100`, readable from SQLite even when `HostSource == nil` or `health` is disabled) and wire `GatewayHostSource` in `cmd/synapse/modules_wiring.go` strictly when `health` is enabled and `--gateway-control-url` + internal token env/file are available (keeping `--modules echo` as default; embedded UI host display follows in Slice 3b).

### Added (P3b Slice 2 Embedded Health Tab & Browser Check Matrix, `BB-067`)

- Add the bilingual (`de`/`en`, informal `"du"`, `374` keys) **Health** shadow-mode tab in the embedded Go-Core SPA (`ui/src/components/{HealthViews,HealthForms}.tsx`, `ui/src/healthHelpers.ts`, `ui/src/api.ts`, `ui/src/App.tsx`) wired to `/api/v2/health/*`: non-blocking `Promise.allSettled` loading, shadow/module-unavailable notices, responsive `.syn-table-stack` monitors, recent probe samples, and incidents views, coalesced manual refresh, target-free `24h`/`7d`/`30d` JSON/CSV comparison export, admin CRUD omitting blank `target` on `PATCH` to preserve stored write-only targets, `ConfirmModal` delete gating (`0` `window.confirm`), and read-only operator view; rebuild `internal/ui/static/`.
- Add `ui/src/__tests__/healthHelpers.test.ts` and extend `api.test.ts`, `i18n.test.ts`, and `layout.test.ts` (`106/106` combined tests; `50/50` UI-only tests at `99.55%` instrumented line coverage, `healthHelpers.ts` `100.00%`), register `health`, `health-edit`, `health-edit-save`, `health-confirm`, `health-role-readonly`, and clean-room `127.0.0.1`/`192.0.2.10`/`*.invalid` health fixtures in `scripts/ui-check/` (default `--modules echo,widgets,status,health`), and verify the full Playwright + WCAG 2.1 AA `axe` matrix at **`156/156` clean** (`0` failing, `0` warnings).

### Fixed (Deterministic Gateway Hub Teardown & Go Coverage Line Parser, `BB-066`)

- Track background goroutines (`ServeMTLS`, `handleConnection`, `handleNodeInitiatedStream`, `syncHealthTargetsFromVaultsToNode`), active listeners, and active connections/streams in `internal/gateway/hub/lifecycle.go` (`Close() error`, `Wait()`) and replace fixed `time.Sleep` teardown guesses in `internal/gateway/hub/hub_test.go` + `lifecycle_test.go` so `t.TempDir()` cleanup never races trailing `State.json` writes (`92.5%` statement coverage, all `.go` files `< 500` lines, zero mTLS/PKI/CRL/wire-framing changes).
- Narrow `playbooks/scripts/verify-go-coverage.sh` to parse Go's `coverage: NN.N% of statements` report token rather than arbitrary percentage tokens in test logs (such as `Heartbeat CPU=22.0%`), backed by `.agents/scripts/test_verify_go_coverage.py`.

### Fixed (Windows Antigravity 2.0 Profile & `python3` Stub Hook Guardrails, `BB-065`)

- Extract single-source host OS and runtime profile classification into `.agents/scripts/runtime_env.py` (used by `playbooks/scripts/init-repo.py` and `.agents/scripts/session-start-lexicon.py`), classifying `ANTIGRAVITY_APP_DATA_DIR` as `cloud-vm` strictly on Linux/POSIX hosts without Windows drive, UNC, backslash, or drive-mount prefixes (`C:/...`, `C:\...`, `/c/...`, `/mnt/c/...`, `/cygdrive/c/...`) or Windows/MSYS2/WSL markers so a local Windows workstation running Antigravity 2.0 always stays `workstation` (`windows`).
- Update `.githooks/pre-commit` and `.agents/scripts/run-lexicon-hook.sh` to probe `python3 -B -c "import sys" >/dev/null 2>&1` before choosing `python3`, falling back cleanly to `python -B` when Windows' inactive `WindowsApps\python3.exe` Microsoft Store stub is on `PATH` and running `playbooks/scripts/verify-lexicon-completeness.py` plus `< 300`-line Python ceilings in `.githooks/pre-commit`, backed by `.agents/scripts/test_windows_guardrails.py`.

### Changed (Portable Lifecycle Hooks, Cloud VM Profile, Clean-Room Hygiene & On-Demand Skill Routing, `BB-064`)

- Replace workstation-specific vault/drive lookups in `playbooks/scripts/init-repo.py` with portable `gh auth status` verification, 5-profile runtime detection (`ci`, `termux`, `cloud-vm`, `container`, `workstation`), and clean refusal of workstation-only mutations outside `workstation` unless `--allow-workstation-mutations` is passed; extend `playbooks/scripts/verify-lexicon-completeness.py` `FORBIDDEN_PATTERNS`, `REQUIRED_FILES`, and `< 300`-line Python script checks.
- Add `.agents/scripts/run-lexicon-hook.sh` and update `.agents/hooks.json`, `.agents/scripts/session-start-lexicon.py`, and `.agents/scripts/stop-verify-git.py` for CWD-independent invocation, `< 4 KB` summarized context payloads, environment-specific guidance, and dual-schema output (`hook_event_name` + legacy `injectSteps`/`terminationReason`), backed by `.agents/scripts/test_hooks.py` and wired into `.github/workflows/ci.yml` (unit tests + ShellCheck).
- Document Cloud VM and Linux container execution profiles in `docs/ENVIRONMENTS.md`, add `.editorconfig` and non-destructive `.agents/environment.json` (`git config core.hooksPath .githooks`), and tighten `.agents/rules/*` + `governance-details.md` so UI/frontend/browser skills load strictly on UI/frontend/browser tasks (`AGENTS.md` `46 <= 70` lines).

### Fixed (Embedded UI Projects Inline Rename Table Wrap, `BB-063`)

- Prevent desktop mid-word wrapping of project ID slugs (`"observability"`) in `projects-rename` when another row enters inline-edit mode by adding `.syn-project-id` (`overflow-wrap: break-word` overriding `.syn-ref` `min-content` collapse) and compact `.syn-table-input` sizing, and keep the `projects.create_subtitle` slug regex pattern unbroken at `390` px.
- Add a focused CSS/JSX layout regression test in `ui/src/__tests__/layout.test.ts`, rebuild `internal/ui/static/` with zero drift, and verify the full embedded browser matrix at `136/136` clean (`0` failing, `0` warnings, `0` WCAG 2.1 AA `axe` or overflow findings).

### Fixed (Compact Core-Web Dashboard, `BB-062`)

- Preserve dashboard width on narrow screens with collapsed navigation, overlay side panels, a wrapping header and fully reachable canvas controls. Keep desktop sidebar and Copilot defaults.
- Assert stable 390 px layout and panel/navigation interactions before screenshots; run dashboard axe checks at 390 and 1440 px without increasing baselines.
- Complete missing English dashboard phrases and regenerate the documented dark-theme product captures.

### Added (Accessible Status Uptime, `BB-061`)

- Render health snapshot availability as 30 UTC-day bars with symbols, explicit no-data states, localized sample-weighted totals and keyboard-accessible daily details. Manual/widget components remain without fabricated uptime.
- Cover real no-data API snapshots and explicitly synthetic mixed-state responses in the bilingual desktop/mobile browser matrix.

### Changed (Governance Inventory and Evidence, `BB-060`)

- Centralize scoped read-first sources in `.agents/governance.json` and generate the ADR/skill inventory with dependency-free drift and category checks through the existing agent-renderer CI entrypoint.
- Replace stale highest-ADR references with the canonical decisions index; keep protected ADR files and all merge-policy wording unchanged.
- Make README asset regeneration and live metadata checks impact-based. Separate screenshot capture, automated axe checks and visual inspection, with explicit skipped-step evidence and outstanding review requirements.
- Keep historical Blackbox entries intact; current summaries point to dated evidence instead of repeating stale test totals.

### Added (P3b Slice2 Uptime Backend, `BB-059`)

- Compute 30 consecutive UTC calendar buckets and nullable sample-weighted availability from health samples, excluding future measurements and preserving no-data days.
- Forward uptime only for health-sourced status components; validate and include allowlisted date/ratio data in deterministic snapshot hashes without source references, monitor IDs or hosts. Health UI and accessible bars remain pending.

### Added (P3b Health Integration, `BB-058`)

- Add authenticated `/api/v2/health` monitor CRUD, samples, incidents, coalesced refresh and target-free JSON/CSV export with existing session, role and CSRF semantics. Reads remain available from SQLite when the module is disabled; probe/refresh operations return `503`.
- Register `health` as an opt-in `module.v1` process with scheduler lifecycle and final monitor-based status event handling, while retaining deprecated `component_id` event compatibility and the `echo`-only default.
- Complete the built-binary local-port smoke for `up`, thresholded `down`, outbox delivery, status resolution and clean shutdown. Health UI, uptime history, host telemetry, Axon A/B and minisign remain future P3b slices.

### Added (P3b Health Core Service, `BB-057`)

- Add independently usable `internal/healthsvc` with validated CRUD, injected supervisor/clock/audit/transactional outbox, bounded due scheduling, refresh coalescing, failure/recovery thresholds and persisted incidents/samples/24-hour sample availability.
- Atomically commit observations, incidents, exact certificate notification keys and final health events using `events.Outbox.PublishTx`; publication failure rolls back the entire result. Add daily 30-day retention and stale-result/configuration fencing.
- Keep API/export, CLI/supervisor wiring, status compatibility and full binary smoke for the next integration part. Slice1 and P3b remain open; defaults, dependencies and version are unchanged.

### Added (P3b Slice1b Persistence Part, `BB-056`)

- Add forward-only migration `0005` for monitor configuration/state, samples, incidents and exact certificate-expiry notification keys, with indexes, constraints and cascading deletion.
- Add Core store monitor CRUD with an atomic 200-monitor ceiling; configuration updates preserve observed state/counters. Test fresh and v4 database upgrades, checksum enforcement, concurrent capacity, constraints and cascades.
- This is the persistence part only: healthsvc validation/scheduler/thresholds/retention/audit/events, API/export, wiring and status compatibility remain pending. No complete Slice1b, Slice1 or P3b delivery is claimed.

### Added (P3b Slice1a Probe Foundation, `BB-054`)

- Add stateless `modules/health` with token-guarded manifests and HTTP/TCP/TLS probes, strict TLS, shared SSRF guard, bounded bodies/concurrency/deadlines, injectable clock, and Unix/HTTP process contract tests.
- Return optional UTC RFC3339 `not_after` only from the verified TLS leaf certificate after a successful TLS probe; never infer expiry from rounded days.
- Slice1b store/service and Slice1c API/CLI/supervisor wiring, events/status integration and full up/down/outbox smoke acceptance remain pending. This delivers Probe Foundation, not complete Health Core; Slice1 and P3b remain open.

### Changed (P3b Slice1 Probe-Guard Foundation, `BB-054`)

- Extract widgets URL validation and SSRF-protected dialing into stdlib-only `internal/probeguard`, preserving the existing widgets tests and transport policy.
- Record ADR-027's narrow shared-utility interpretation of N4, accepted for Probe Foundation. Core persistence, API and event delivery remain pending; default modules and version remain unchanged.

### Fixed (Slice0 Edit-Form Accessibility, `BB-053`)

- Widget editors scroll into view and focus the title once per edit target, respect reduced motion, and return focus to the opener after cancel, save, or Escape. Existing status forms remain permanently visible and now have accessible names.
- Regression coverage includes focus retention during field edits, Unicode-set icon validation, and browser assertions at 1440/390 px in German and English. The embedded assets are rebuilt; no backend, dependencies, or version changes.

### Added & Fixed (Embedded-UI Browser Check `scripts/ui-check/` & 390 px Table Fixes, `BB-052`)

- **Committed browser check for the embedded UI** (`scripts/ui-check/`, `ui/package.json` `ui:check`): `node scripts/ui-check/run.mjs` builds a temporary `synapse`, completes first-start setup with random per-run passwords, seeds fixtures over `/api/v2`, and checks every view registered in `scripts/ui-check/views.mjs` (20 views) at `1440`/`390` px in `de`/`en` as admin, operator, and anonymous. Each row captures a full-page screenshot, runs `axe-core` with WCAG 2.1 AA tags, measures horizontal overflow, text clipping and mid-word breaks, and records console errors and failed requests; `result.json`, `summary.md`, `latest.{json,md}` land in gitignored `test-results/ui-check/`. Flags cover `--url`, `--binary`, `--no-build`, `--build-ui`, `--modules`, `--widths`, `--langs`, `--roles`, `--views`, `--out`, `--warn-only`, `--keep-server`; exit codes `0`/`1`/`2`. Unit, `TabID`-drift and real-browser self-tests run via `node --test "scripts/ui-check/*.test.mjs"` (also part of `cd ui && npm test`).
- **Governance**: `.agents/rules/70-final-report.md` (rendered `AGENTS.md`) and `.agents/skills/synapse-ui/SKILL.md` now name this script as the mandatory embedded-UI check; `docs/DEVELOPMENT.md` and `docs/ENVIRONMENTS.md` document the commands and platform status (Linux executed; Termux and Windows documented only).
- **390 px table fixes** (`ui/src/components/DashboardViews.tsx`, `ProjectsAndTokensViews.tsx`, `ui/src/__tests__/layout.test.ts`): data tables stack into labelled rows below `640 px` (`syn-table-stack`, `data-label` cells, `scope="col"` headers), scrollable `.syn-table-wrap` regions are keyboard-focusable named regions, monospace ID/timestamp cells use `syn-ref`/`syn-nowrap` so they never break mid-word, and the audit table spans the full card width. A full matrix run (`112` view rows) reports `0` axe violations and `0` overflow findings after the fix.

### Changed (Agent Governance: Saved Final Report for Every Run, `BB-051`)

- **Report file mandatory for every run** (`.agents/rules/70-final-report.md`, `AGENTS.md`): every run, including read-only, analysis, question-only, and tiny tasks, must save its German final report to `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md`; a chat-only summary does not count. Runs approaching a quota or time limit save the report early (partial reports marked `unvollständig`).
- **Stop-hook report reminder** (`.agents/scripts/session-start-lexicon.py`, `.agents/scripts/stop-verify-git.py`): the Stop hook reminds the agent once when no report file was saved during the session.

### Fixed (Antigravity Hooks, `BB-050`)

- **Portable hook commands** (`.agents/hooks.json`): the `SessionStart` and `Stop` hooks now call `python3 ./scripts/...` with a fallback to `python`, and resolve the scripts relative to `.agents/`, so they run on Linux hosts without `python`, on Termux, and on Windows.

### Changed (Agent Governance: Mandatory Browser Verification & Final Report, `BB-049`)

- **Model-independent end-of-run rules** (`.agents/rules/70-final-report.md`, `AGENTS.md`, `docs/REPORT_TEMPLATE.md`): every run that changes UI must finish with Playwright screenshots of the changed views at `1440` px and `390` px, a visual inspection, and a WCAG 2.1 AA `axe` run, plus the saved German final report under `test-results/reports/`, identically for every model; claims about checks that were not executed are forbidden.

### Added (P3a: `widgets` & `status` Read-Only Shadow Modules, `ADR-026`)

- **`module.v1` modules `modules/widgets` & `modules/status`** (`synapse module widgets|status`): stateless engines importing only the stdlib and `internal/modulecontract`; `widgets` declares `rights: []` and probes `http`/`api` targets with an SSRF guard (no proxies, no redirects, strict TLS, dial-time IP check blocking unspecified/multicast/link-local incl. cloud metadata, fixed `error_class` enum); `status` declares only `events:consume` and builds sanitized snapshots (state ranking, sorted output, deterministic SHA-256 `content_hash`, rejection of `://` and IP literals).
- **Core-mediated persistence & services**: forward-only migration `0004_p3a_widgets_status.sql`, `internal/store` methods, `internal/widgetsvc` (validation, role filter, `5 s` scheduler, coalesced refresh, `widgets.target.offline|online` events, audit) and `internal/statussvc` (pages/components/incidents, state resolution, provisional `health.check.*` consumer, `status.snapshot.published`).
- **API**: `/api/v2/widgets` (+ `/{id}`, `/import`, `/refresh`) and `/api/v2/status/pages/*` (session auth, CSRF on mutations, admin-only writes, every status response tagged `"mode":"shadow"`, `503` when a module is not running).
- **Supervisor**: `Supervisor.CallJSONWithTimeout` for long probe batches with unchanged circuit-breaker semantics (default `2 s` budget for `/healthz` and events stays).
- **Embedded UI**: bilingual `Widgets` and `Status` tabs (tile grid without iframes, shadow banner, snapshot preview, `ConfirmModal` deletions), `DELETE` support in `requestApiV2`, and `129` new `de`/`en` catalog keys; status tables stack into labelled rows below `640 px` so no column hides behind horizontal scroll at `390 px`.
- Both modules are opt-in (`--modules echo,widgets,status`); the default stays `echo`, and Uptime Kuma, Beszel, and the legacy public-status exporter are not replaced.

### Changed & Documentation (Product-Showcase README, `--syn-*` Hero-Banner & Operator-Workflow SVGs & `copywriting` Skill)

- **Zero-Raster Product-Showcase `README.md` & `docs/DEVELOPMENT.md` UI Reference (`README.md`, `docs/{DEVELOPMENT,README,ENVIRONMENTS}.md`, `.github/pull_request_template.md`)**:
  - Rewrote `README.md` (`149` lines `<= 220`, `<= 30` words per prose sentence, `0` raster images, `0` raw Mermaid fences, `0` emojis, `0` em-dashes, `0` prose exclamation marks) as a benefit-first product showcase for first-time visitors (`Why Synapse`, `From Core Deployment to Managed Fleet` with 4 expandable `<details>` modules, `Under the Hood` summary table, `Quick Start`, `For Developers` `<details>` blocks, `Documentation`, and `License`), while relocating the responsive `docs/readme/shots/dashboard-{1440,390}-dark.png` `<picture>` reference to `docs/DEVELOPMENT.md`.
- **Theme-Generated `--syn-*` Hero-Banner & Operator-Workflow Light/Dark SVGs (`scripts/readme/{build-svgs,svg-diagrams,svg-primitives}.mjs`, `scripts/readme/diagrams/operator-workflow.mmd`, `docs/readme/hero-banner-{light,dark}.svg`, `docs/readme/diagrams/operator-workflow-{light,dark}.svg`, `apps/core-web/package.json`)**:
  - Extended `npm run readme:svgs` (`0` hex literals) to generate `docs/readme/hero-banner-{light,dark}.svg` (`viewBox="0 0 900 220"`, `rx="8"`, WCAG 2.1 AA `>= 4.5:1` contrast, `<title>`/`<desc>`, SHA-256 source stamp) alongside `docs/readme/social-preview.svg` (`1280x640`), added `scripts/readme/diagrams/operator-workflow.mmd` (`flowchart LR`, `6` nodes, `2`–`3` words/node -> `viewBox="0 0 830.2 182.5"` `<= 900`, `rx="8"` via `beautiful-mermaid@1.1.3`), and added `npm run readme:diagrams:check`.
- **Audited `copywriting` Skill, Governance Precedence & Offline Showcase Tests (`.agents/skills/{copywriting,synapse-readme,THIRD_PARTY_NOTICES.md,README.md}`, `skills-lock.json`, `.agents/rules/{60,70}*.md`, `.agents/rules/reference/governance-details.md`, `apps/core-web/tests/{readme.test.ts,readme-visuals.helpers.ts}`, `playbooks/scripts/verify-lexicon-completeness.py`)**:
  - Audited and pinned `copywriting` (`coreyhaines31/marketingskills@64d38bd2457a813a7c8db1f2f7d0a0cd87bdecb1`, `MIT`) in `skills-lock.json` (`36` locked skills), wired `AGENTS.md` / `.agents/rules/` > `synapse-readme` > `copywriting` / `humanizer` / `pretty-mermaid` precedence (`AGENTS.md` `41` lines `<= 70`), updated `synapse-readme/SKILL.md`, and expanded `tests/readme.test.ts` (`10/10` passing, `593` lines `< 600`) to enforce zero-raster `README.md`, 3 Light/Dark `<picture>` SVG pairs, 6 `<details>` blocks, all 5 `.mmd` sources (`5`–`7` nodes) + 10 diagram SVGs + 2 hero-banner SVGs, and `docs/DEVELOPMENT.md` screenshot parity.

### Changed & Documentation (README Visuals Polish)

- **English Dark-Theme Product Screenshots & Fail-Fast Language Guard (`scripts/readme/capture-screenshots.mjs`, `docs/readme/shots/dashboard-{1440,390}-dark.png`, `README.md`)**:
  - Injected `localStorage["synapse_ui_locale"] = "en"` via `context.addInitScript` (`locale: "en-US"`, `Accept-Language: "en-US,en;q=0.9"`), switched setup and dashboard selectors to English (`"Synapse First-Start Admin Setup"`, `"Complete Setup & Sign In"`, `"AI Copilot"`, `"Overview"`), added fail-fast `assertEnglishUi` DOM verification rejecting German characters/words across `innerText`, `placeholder`, `aria-label`, and `title` prior to each capture, regenerated `dashboard-1440-dark.png` (`102,897` bytes) and `dashboard-390-dark.png` (`49,720` bytes), and aligned `README.md` `## Product Preview` copy and `alt` text.
- **`.mmd`-Backed `pretty-mermaid` Light/Dark Diagram SVGs & Diagram Placement (`scripts/readme/render-diagrams.mjs`, `scripts/readme/diagrams/*.mmd`, `docs/readme/diagrams/*-{light,dark}.svg`, `README.md`, `docs/{CAPABILITIES,DEVELOPMENT,ROADMAP,README}.md`, `apps/core-web/package.json`, `.gitattributes`)**:
  - Replaced raw ` ```mermaid ` fences with 4 `.mmd` sources (`architecture.mmd`, `security.mmd`, `ci-release.mmd`, `strangler-roadmap.mmd`) and 8 `--syn-*`-themed Light/Dark SVGs (`<= 8.2 KB`, rounded `rx="8"` nodes, WCAG 2.1 AA `>= 4.5:1` contrast, `<title>`/`<desc>`, zero external `@import`, trailing `sha256` source stamp) rendered via `npm run readme:diagrams` (`beautiful-mermaid@1.1.3` installed transiently via `npm ci --ignore-scripts --omit=optional` in an OS scratch directory outside the repo); kept `architecture` as the single `<picture>` diagram in `README.md` (`88` lines `<= 140`) and placed `security`, `ci-release`, and `strangler-roadmap` in `docs/{CAPABILITIES,DEVELOPMENT,ROADMAP}.md`.
- **Owner Governance Exception & Offline SVG Hygiene Tests (`.agents/rules/60-skills-and-rule-precedence.md`, `.agents/rules/reference/governance-details.md`, `.agents/skills/synapse-readme/SKILL.md`, `skills-lock.json`, `docs/DEPENDENCIES.md`, `playbooks/scripts/verify-lexicon-completeness.py`, `apps/core-web/tests/{readme.test.ts,readme-visuals.helpers.ts}`)**:
  - Documented the narrow owner-approved exception allowing `pretty-mermaid` exclusively through `npm run readme:diagrams` in an OS temp directory (`0` repo `node_modules` or `package*.json` dependency changes), regenerated agent governance files (`AGENTS.md` `41` lines), updated `synapse-readme/SKILL.md` and its local `computedHash` in `skills-lock.json`, and added offline `.mmd` diet, SHA-256 freshness, `--syn-*` palette, `viewBox` (`150..900`), WCAG contrast, and `rx="8"` guards in `tests/readme.test.ts` (`576` lines `<= 590`, `10/10` passing, `97/97` total `core-web` tests).

### Changed & Documentation (README Checkup)

- **Calm 11-Section `README.md` & Extracted Reference Guides (`README.md`, `docs/{CAPABILITIES,INSTALL,DEVELOPMENT,README}.md`)**:
  - Rewrote `README.md` (`117` lines, `<= 30`-word active-voice sentences, `<= 2` backtick terms per prose sentence) around a reader-first 11-section layout backed 1:1 by repository source code, keeping sentence 1 verbatim with `.github/repo-settings.json`, and extracted deep technical details into `docs/CAPABILITIES.md`, `docs/INSTALL.md`, and `docs/DEVELOPMENT.md`.
- **Mermaid Graphic Diet, Legacy SVG Cleanup & Social-Preview Generator (`scripts/readme/{build-svgs,svg-diagrams,svg-primitives}.mjs`, `docs/readme/social-preview.svg`)**:
  - Replaced the 8 generated `docs/readme/*-{light,dark}.svg` diagram files with 3 slim GitHub-native `flowchart LR` Mermaid diagrams in `README.md` (plus 1 in `docs/CAPABILITIES.md`, each with `accTitle`/`accDescr`, `5`–`6` nodes, `2`–`4` words/node, and zero paths, ports, or inline styles), deleted the 4 unlinked legacy `docs/assets/*.svg` files, and slimmed `npm run readme:svgs` to generate `docs/readme/social-preview.svg` deterministically from `--syn-*` tokens.
- **Authentic Dark-Theme Product Screenshots (`scripts/readme/capture-screenshots.mjs`, `docs/readme/shots/dashboard-{1440,390}-dark.png`, `apps/core-web/package.json`, `docs/ENVIRONMENTS.md`)**:
  - Added `npm run readme:shots` launching an isolated production standalone server (`synapse-e2e-data-*`, frozen clock, synthetic setup credentials, disabled CSS animations) to capture `1440x900` and `390x844` dark-theme Control Center screenshots (`<= 450 KB`), with Termux self-delegation into `/root/synapse-readme-shots` under the global `~/.cache/termux-proot-browser.lock` `flock`.
- **Third-Party Skill Security/License Audit, Governance & Offline Tests (`.agents/skills/{humanizer,pretty-mermaid,synapse-readme}`, `skills-lock.json`, `.agents/skills/THIRD_PARTY_NOTICES.md`, `.agents/rules/{60,70}*.md`, `.gitignore`, `.prettierignore`, `apps/core-web/tests/{readme.test.ts,readme-visuals.helpers.ts}`)**:
  - Audited four requested skills: pinned `humanizer` (`blader/humanizer@a32f24407364c74c812b43c15926d638bee1e072`, `MIT`) and `pretty-mermaid` (`imxv/pretty-mermaid-skills@e234ab73c2992f03c36db04fd55ebb90abca9c45`, `MIT`, text-only override) in `skills-lock.json` (`35` total skills), while rejecting `doc-coauthoring` (no explicit upstream per-skill or root license) and `hand-drawn-diagrams` (catalogue stub instructing unpinned external bundle installation).
  - Added root `/task.md` and `/TASK.md` ignore rules in `.gitignore` and `.prettierignore`, updated `synapse-readme/SKILL.md`, report/PR templates, and `verify-lexicon-completeness.py` (`283` lines `< 300`), and expanded `tests/readme.test.ts` (`10/10` tests, `97/97` total `core-web` tests) enforcing the Mermaid graphic diet, PNG magic/IHDR width/`<= 450 KB` limits, responsive `<picture>` markup, and `docs/assets/` absence.

### Fixed & Developer Tooling (Termux/`proot` Global Browser Lock & Slim Chromium Profile)

- **Workstation-Wide `flock` Serialization & Clean `proot` Branch Sync (`scripts/dev/synapse-browser.sh`, `docs/ENVIRONMENTS.md`)**:
  - Guarded `proot-distro` Playwright execution with the shared workstation lock `${TERMUX_BROWSER_LOCK:-$HOME/.cache/termux-proot-browser.lock}` (`exec flock -w 900 -E 75 -o`, `--bind "$HOME:/termux-home"`, `PROOT_BROWSER=1`) so concurrent AI agents across repositories never trip Android's 32-child-process `PhantomProcessKiller` or collide on `127.0.0.1`, switched `/root/synapse-browser` synchronization to `git checkout -f -B "$branch" FETCH_HEAD`, and enabled direct command passthrough inside the locked workspace.
- **Slim `proot` Chromium Subprocess Profile & Loopback Reuse Guard (`apps/core-web/playwright.config.ts`)**:
  - Detected `isProotBrowser` (`!process.env.CI && (process.env.PROOT_BROWSER === "1" || existsSync("/termux-home"))`) to append `--disable-gpu`, `--no-zygote`, `--renderer-process-limit=1`, `--disable-extensions`, `--disable-background-networking`, and `--mute-audio` only under `proot` (without `--single-process`), set `reuseExistingServer: !process.env.CI && !isProotBrowser`, and allowed overriding the E2E port via `SYNAPSE_E2E_PORT` or `E2E_PORT`.

### Added & Verification (`P2c` Slice 5 — `R11` Multi-Node SQLite Contention Load Test & `P2c` Close-Out)

- **`R11` Multi-Node & Multi-Process SQLite WAL Load Test & Store Hot-Path Hardening (`internal/store/{store,nodes_settings_vault,load_r11_test}.go`, `internal/events/outbox.go`, `internal/jobs/queue.go`, `.github/workflows/ci.yml`)**:
  - Separated writer vs. reader SQLite DSNs (`_txlock=immediate` on the single-connection writer pool, `_busy_timeout=15000`, `cache_size(-32000)`, `temp_store(MEMORY)`, `wal_autocheckpoint(4000)`), pre-compiled `Store.UpsertNode` prepared statements, and eliminated redundant pre-insert `SELECT` queries in `events.Publish` and `jobs.Enqueue` via `ON CONFLICT DO NOTHING`.
  - Added `internal/store/load_r11_test.go` (default light mode `8` nodes × `200` writes + `4` OS subprocesses × `20` writes in `go test`; heavy mode `SYNAPSE_R11_LOAD=1` running `50` nodes × `2,000` writes + `4` OS subprocesses × `60` writes = `100,240` mixed node/outbox/job/audit writes concurrent with reader workers in `<= 60 s`, asserting `0` `SQLITE_BUSY`, `0` lost writes, `Audit.Verify valid=true`, and `PRAGMA quick_check = ok`) plus the `R11-Load` CI job (`timeout-minutes: 5`).
- **`P2c` Architecture, Risk & Roadmap Close-Out (`docs/{ROADMAP,OPEN-QUESTIONS,RISKS}.md`, `memory/{PROJECT_STATE,MILESTONES,BLACKBOX}.md`, `scripts/readme/svg-diagrams.mjs`, `docs/readme/*.svg`, `README.md`)**:
  - Marked `P2c` complete across roadmap, milestones, risk register (`R9`, `R11`, `R14`, `R17`), `OPEN E19`, and generated Strangler/CI diagrams (`npm run readme:svgs`), setting `P3` as the next rebuild slice and documenting remaining Stage 1–6 follow-ups transparently.

### Added & Packaging (`P2c` Slice 4 — Zero-Dependency `.deb`/`.rpm` Packages, `synapse install` & `< 5 min` `Fresh-VM` CI Gate)

- **`synapse install` Bootstrapper, Hardened `systemd` Unit & Pinned `nfpm` `.deb`/`.rpm` Packaging (`docs/adr/ADR-025`, `internal/install/{installer,runner}.go`, `cmd/synapse/install_cmd.go`, `packaging/{nfpm.yaml,synapse.service,scripts/*}`, `scripts/packaging/build-packages.sh`)**:
  - Recorded `ADR-025` and implemented `synapse install` (`internal/install`, `91.4%` coverage) supporting `--dry-run`, `--root <prefix>`, `--no-start`, and `--uninstall` (`--purge` required to remove `/var/lib/synapse`), idempotently creating the `synapse` system user (`useradd`/`adduser`), `/var/lib/synapse` (`0700`, `synapse:synapse`), `/etc/synapse/synapse.env` (`0600`, non-secret settings), and hardened `/etc/systemd/system/synapse.service` (`NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `ReadWritePaths=/var/lib/synapse`, `Restart=on-failure`), polling `/healthz` up to `60 s`, and printing only the setup-token path (never token plaintext).
  - Added `packaging/nfpm.yaml` (empty `depends` per `Z8`, `/usr/bin/synapse`, `/usr/lib/systemd/system/synapse.service`, `/usr/share/doc/synapse/LICENSE`, non-starting `postinstall` and graceful `preremove`) and `scripts/packaging/build-packages.sh` building static `CGO_ENABLED=0` `linux/amd64` and `linux/arm64` `.deb` and `.rpm` packages (`2.5.1~dev+<short-sha>`) via `GOWORK=off go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.1` (`MIT`) into gitignored `dist/packages/` without modifying `go.mod`/`go.sum` or `.github/workflows/release.yml`.
- **CI `Fresh-VM` Job (`.github/workflows/ci.yml`, `docs/DEPENDENCIES.md`, `docs/ENVIRONMENTS.md`, `README.md`)**:
  - Added non-required `Fresh-VM` job (`needs: [verify]`, `permissions: contents: read`) measuring `dpkg -i` -> `synapse install` -> `/healthz` -> `POST /api/v2/auth/setup` -> `/api/v2/auth/status` -> `/api/v2/modules` (`< 300 s` hard failure threshold), verifying `ldd` static linkage (`not a dynamic executable`), `synapse` process user, and `0700` data directory permissions, plus Fedora container `rpm -ivh`, `rpm -qlp`, and `synapse --version` checks.

### Added & Feature (`P2c` Slice 3 — `/api/v2/projects`, `/api/v2/tokens` & Embedded Projects/Enrollment UI)

- **Go Core Project Registry, Read-Only Legacy `State.json` Import & Gateway Join-Token Delegation (`internal/store/migrations/0003_p2c_projects.sql`, `internal/projects/{service,tokens}.go`, `internal/api/handlers_projects_tokens.go`, `cmd/synapse/{main,frontdoor_flags}.go`, `docs/adr/ADR-024`)**:
  - Added forward-only SQLite migration `0003_p2c_projects.sql` (`projects`: `id`, `name`, `description`, `source` `native|legacy`, `created_at`, `updated_at`) and `internal/projects` (`90.3%` coverage) with startup idempotent read-only import of `<data-dir>/projects/*/State.json` (skipping and counting malformed files without writing to `State.json`), plus `GET /api/v2/projects`, `GET /api/v2/projects/{id}` (`admin`+`operator`), `POST /api/v2/projects` (`admin`+CSRF, `[a-z0-9][a-z0-9-]{2,63}`, `409` on duplicate), and `PATCH /api/v2/projects/{id}` (`admin`+CSRF; `DELETE` disabled with `405`).
  - Added `POST /api/v2/tokens` (`admin`+CSRF) delegating join-token creation to `core-gateway` (`--gateway-control-url` / `CORE_GATEWAY_URL`, default `http://127.0.0.1:8082` `/api/v1/tokens`) using read-only `.synapse-internal.token`, failing closed with `502` on gateway errors (zero fallback preview tokens) and auditing only `tier`, `expires_at`, `project_id`, and `actor` (never plaintext token values).
- **Embedded Bilingual Projects & Connect-Server Views (`ui/src/components/{ConfirmModal,ProjectsAndTokensViews}.tsx`, `ui/src/{App.tsx,api.ts,styles.css}`, `ui/src/i18n/{en,de}.ts`, `internal/ui/static/*`)**:
  - Added localized `de`/`en` (`156` keys, informal `"du"`/`"dein"`) `Projects` (list, create, rename) and `Connect Server` (tier selector, accessible `role="dialog" aria-modal="true"` `ConfirmModal` with `Escape` and `Tab`/`Shift+Tab` focus trap without `window.confirm`, one-time token display + copy button + `"visible only once"` & `https://` notice) views and rebuilt `internal/ui/static/`.

### Added & Architecture (`P2c` Slice 2 — Strangler Stage 1 Front-Door Proxy, Signed Session Bridge & Built-In TLS/ACME)

- **Strangler Stage 1 Front-Door Reverse Proxy, Signed `X-Synapse-FD-*` Bridge & Built-In TLS/ACME (`docs/adr/ADR-024`, `internal/frontdoor/{proxy,signature,tls,acme}.go`, `cmd/synapse/{main,frontdoor_flags}.go`, `apps/core-web/src/{middleware.ts,lib/frontDoorTrust.ts,lib/safeFetch.ts}`)**:
  - Recorded `ADR-024` specifying Stage 1 routing (`/healthz` & `/api/v2/*` on Go Core, embedded SPA on `/core/` when `--legacy-web-url` is active, Go-answered `/api/auth` `AuthGate` bridge + `302 / -> /core/` redirect for unauthenticated browser HTML loads, public `/api/health`, exact `:8081` enrollment allowlist `/api/v1/bootstrap/csr`, `/install.sh`, `/dl/<single-segment>`, and Go-authenticated + CSRF/Origin-checked forwarding of remaining `/api/*` + WebSocket upgrades to Next.js without applying Go's `default-src 'none'` CSP to Next responses).
  - Implemented `HKDF-SHA256` subkey derivation from read-only `<data-dir>/.synapse-internal.token` (`0600`, failing closed at startup if missing) + `HMAC-SHA256` `X-Synapse-FD-{User,Role,Ts,Sig}` signing (`±60 s` window, mandatory stripping of client `X-Synapse-FD-*` headers and `__Host-synapse_session`), additive opt-in `SYNAPSE_FRONT_DOOR=1` trust verification in `apps/core-web/src/middleware.ts` (`front-door-trust.test.ts`), and `--tls-mode off|file|acme` (`TLS >= 1.2`, `SIGHUP` certificate reload, `golang.org/x/crypto/acme` with mandatory `--acme-domain` whitelist & `0700` cache, and non-loopback plain-HTTP startup refusal unless `--insecure-http` is set).

### Added & UI (`P2c` Slice 1 — Bilingual Embedded Go-Core UI `de`/`en` & Relative Asset Base)

- **Compile-Time-Typed Bilingual Catalogs, `LanguageSwitcher` & Relative Vite Asset Base (`ui/src/i18n/{en.ts,de.ts,runtime.ts,index.tsx,LanguageSwitcher.tsx}`, `ui/src/{api.ts,App.tsx,main.tsx,styles.css}`, `ui/src/components/{AuthViews,DashboardViews}.tsx`, `ui/vite.config.ts`, `internal/ui/static/*`, `.agents/skills/synapse-text/SKILL.md`)**:
  - Added explicit `100`-key English (`en.ts` `as const`) and informal German (`de.ts`, `"du"`/`"dein"`, singular imperative) catalogs without DOM `TreeWalker`/`MutationObserver` translation, `I18nProvider` + `useI18n()` persisting `localStorage["synapse_ui_lang"]` (synchronized with `synapse_ui_locale`, default `"de"`) and setting `document.documentElement.lang` on mount, `Intl` number/timestamp formatting, localized `401`/`403`/`429`/network error catalog copy, and an accessible `DE | EN` `<button>` group (`aria-pressed`).
  - Switched `ui/vite.config.ts` to `base: "./"` so `internal/ui/static/index.html` loads relative `./assets/*` paths under both `/` and `/core/`, added `ui/src/__tests__/i18n.test.ts` (`11/11` `ui` tests passing), and updated `.agents/skills/synapse-text/SKILL.md` and `skills-lock.json` per the project owner's `2026-12-11` bilingual decision.

### Added & Governance (`G2` — Enterprise README, Generated Theme-Token SVGs, `synapse-readme` Skill & GitHub Repository Metadata)

- **Enterprise `README.md`, Deterministic `--syn-*` SVG Generator & Offline `readme.test.ts` (`README.md`, `scripts/readme/{build-svgs,svg-primitives,svg-diagrams}.mjs`, `docs/readme/*.svg`, `apps/core-web/tests/readme.test.ts`)**:
  - Replaced the legacy marketing `README.md` with a calm, code-verified 10-section enterprise specification using exclusively GitHub Actions workflow badges (`ci.yml`, `release.yml`) and `<picture>` light/dark vector diagrams (`architecture`, `security-model`, `ci-release-flow`, `strangler-migration`), while keeping legacy `docs/assets/*.svg` untouched on disk.
  - Added `scripts/readme/build-svgs.mjs` (`npm run readme:svgs` in `apps/core-web/package.json`) reading colors exclusively from `apps/core-web/src/ui/theme.css` (`--syn-*`) with zero hardcoded hex literals, generating byte-deterministic `-light.svg` / `-dark.svg` diagram pairs plus `docs/readme/social-preview.svg` (`1280x640`).
  - Added offline test suite `apps/core-web/tests/readme.test.ts` (wired into `npm test`) verifying SemVer parity across `README.md`, `apps/core-web/package.json`, `ui/package.json`, and `src/lib/version.ts`, local link/anchor/`<picture>` existence, byte-for-byte SVG freshness against a temporary `build-svgs.mjs` run, zero forbidden buzzwords (parsed directly from `.agents/skills/synapse-readme/SKILL.md`), zero non-loopback IPs/tokens/personal paths, `<= 4` GitHub-only badges, and `.github/repo-settings.json` parity.
- **Local `synapse-readme` Skill, Report/Agent Rules & Declarative GitHub Repository Metadata (`.agents/skills/synapse-readme/SKILL.md`, `.github/repo-settings.json`, `scripts/repo/github-settings.mjs`, `.github/{pull_request_template.md,release.yml,CODEOWNERS,ISSUE_TEMPLATE/*}`, `docs/REPORT_TEMPLATE.md`, `SECURITY.md`)**:
  - Added and locked `.agents/skills/synapse-readme/SKILL.md` (`33` total SHA-256-locked skills in `skills-lock.json`), added `README-Check` and `GitHub-Settings-Check` (`npm run repo:check`) to `docs/REPORT_TEMPLATE.md` (long and short forms) and `AGENTS.md` (`41` lines `<= 70`).
  - Added `.github/repo-settings.json` (single source for description, topics, feature toggles, merge-commit-only policy, security switches keeping automatic Dependabot PRs disabled, and 9 `--syn-*`-derived repository labels) plus `scripts/repo/github-settings.mjs` (`npm run repo:check` / `npm run repo:apply` via `gh`, strictly isolated from taboo GitHub settings), updated PR/issue YAML templates, `.github/release.yml` release-note categories, `.github/CODEOWNERS`, and `SECURITY.md` Private Vulnerability Reporting guidance.

### Added & Governance (`G1` — Repo Governance, Quality Ratchets, E2E & Agent Discipline)

- **Local `synapse-ui` & `synapse-text` Skills, Skill Load Policy & Compact `<= 70`-Line `AGENTS.md` (`.agents/skills/{synapse-ui,synapse-text}/SKILL.md`, `.agents/rules/*`, `.agents/scripts/render-agent-files.py`, `skills-lock.json`)**:
  - Added repository-local skills `synapse-ui` (`--syn-*` tokens, `src/ui` `Button`/`ConfirmDialog`, architecture & WCAG 2.1 AA `axe` ratchets, `390`/`1440` px before/after screenshot rule, dual-environment Playwright workflow, and mandatory `ui/` -> `internal/ui/static/` co-commit discipline) and `synapse-text` (empirical `IST` language/i18n/salutation baseline across bilingual `apps/core-web` informal `"du"` and English-only `ui/`, enforcing `STOPP-Tabelle` reporting over autonomous copy unification), bringing `skills-lock.json` to `32` SHA-256-locked skills.
  - Defined the default, on-demand, and prohibited (`antislop-ui`, `polish`, `oil-ui`, `anti-ui-slop`) skill load lists, anchored the `webapp-testing` Termux (`~/bin/synapse-browser`) vs. Desktop environment rule and single-PR/CI merge discipline in `.agents/rules/`, extracted extended governance details to `.agents/rules/reference/governance-details.md`, and compacted generated `AGENTS.md` to `<= 70` lines (`40` lines, enforced by `render-agent-files.py`).
- **Pinned Third-Party Agent Skills Expansion & Rule Precedence Overrides (`.agents/skills/*`, `skills-lock.json`, `.agents/skills/THIRD_PARTY_NOTICES.md`, `.agents/rules/60-skills-and-rule-precedence.md`)**:
  - Imported 9 audited third-party skills unmodified from pinned upstream commits (`systematic-debugging`, `verification-before-completion` from `obra/superpowers@22f0b463e7a5e579904dd6211a520321035526f7` `MIT`; `differential-review` from `trailofbits/skills@c8b882174a4a67ef0ff56ea9eb1f02fd62e764e5` `CC-BY-SA-4.0`; `golang-testing`, `golang-concurrency`, `golang-code-style` from `samber/cc-skills-golang@545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf` `MIT`; `github-actions-hardening` from `github/awesome-copilot@fd7ed59cc7f06e827716d93460fd830fab64a4ac` `MIT`; `docker-compose-patterns` from `docker/skills@26e3d50ae89aa12111519455a5e01de4481fa5ab` `Apache-2.0`; `accessibility-engineering` from `addyosmani/agent-skills@57d90c8b288b6d87787e6451f24af6e095ef4488` `MIT`) and bumped the 6 existing `trailofbits/skills` pins to `c8b882174a4a67ef0ff56ea9eb1f02fd62e764e5` (`30` total SHA-256-locked skills).
  - Added repository-rule overrides in `.agents/rules/60-skills-and-rule-precedence.md` prohibiting unapproved skill-suggested tool/package installations (`go install ...@latest`, `npx --yes ...`, etc.) and fixing WCAG 2.1 AA as the mandatory Synapse accessibility baseline (`WCAG 2.2` informational only).
- **Playwright E2E, WCAG 2.1 AA `axe` Ratchet, Dual-Environment Browser Runner & CI `E2E` Job (`apps/core-web/playwright.config.ts`, `apps/core-web/tests/e2e/*`, `scripts/dev/synapse-browser.sh`, `docs/ENVIRONMENTS.md`, `.github/workflows/ci.yml`)**:
  - Added `playwright.config.ts` and `tests/e2e/` (`smoke.spec.ts` with `390x844` and `1440x900` screenshots in gitignored `test-results/shots/`, `auth-and-rbac.spec.ts` covering first-start `.synapse-setup.token` setup + replay `403`, login/logout, unauthenticated gate + `401` API checks, and `operator` read-only RBAC restrictions, plus `axe-a11y.spec.ts` + `axe-baseline.json` ratcheting WCAG 2.1 AA compliance on Login and Dashboard) using web-first assertions, frozen UI clock, per-run isolated `SYNAPSE_DATA_DIR`, and deterministic teardown cleanup.
  - Added `tests/e2e/run-e2e.mjs` (`npm run e2e` / `npm run e2e:smoke` delegating to `~/bin/synapse-browser` on Termux or local `playwright test` on desktop/CI), `scripts/dev/synapse-browser.sh` (`HEAD` commit sync + SHA-256 `package-lock.json` stamp into `proot-distro` Ubuntu `/root/synapse-browser`), `docs/ENVIRONMENTS.md` (referenced from `AGENTS.md`), and the non-required `E2E` job (`needs: [verify]`) in `.github/workflows/ci.yml`.
- **Accessible Base UI Kit (`apps/core-web/src/ui/{theme.css,Button.tsx,ConfirmDialog.tsx,focusTrap.ts,index.ts}`, `apps/core-web/tests/confirm-dialog.test.ts`)**:
  - Added React 19 `Button` (`primary`, `secondary`, `danger`, `ghost` variants; `:focus-visible` ring; zero `forwardRef`) and WCAG-compliant `ConfirmDialog` (`role="dialog"`, `aria-modal="true"`, `aria-labelledby`/`aria-describedby`, `Escape` dismissal, `Tab`/`Shift+Tab` focus trap, and focus restoration) styled exclusively with `--syn-*` tokens in `src/ui/theme.css`, plus `tests/confirm-dialog.test.ts` wired into `npm test`.
- **Architecture Quality Ratchet Suite & Design Token Theme (`apps/core-web/tests/architecture.test.ts`, `apps/core-web/tests/architecture-baseline.json`, `apps/core-web/src/ui/theme.css`)**:
  - Created `apps/core-web/src/ui/theme.css` centralizing the active Synapse color system into semantic `--syn-*` CSS custom properties without altering existing runtime views.
  - Added `apps/core-web/tests/architecture.test.ts` + `apps/core-web/tests/architecture-baseline.json` (wired into `npm test`) enforcing non-increasing baselines for per-file hex color literals (`45` total across `8` legacy files; allowed unconditionally only in `src/ui/theme.css`), `window.confirm` / `confirm(` calls (`0`), `< 600`-line TypeScript/TSX file sizes, UI complexity budgets (`9` main navigation items, `8` max tabs per view), and `src/ui` primitive imports for newly added UI components.
- **ESLint (`next/core-web-vitals`), Prettier Config & Embedded UI-Drift CI Gate (`apps/core-web/eslint.config.mjs`, `apps/core-web/eslint-baseline.json`, `.prettierrc`, `.prettierignore`, `.github/workflows/ci.yml`)**:
  - Added flat-config `eslint.config.mjs` (`next/core-web-vitals`, `0` errors, ratcheted `--max-warnings 7` recorded in `eslint-baseline.json`) and `.prettierrc` + `.prettierignore` excluding `ui/`, `internal/ui/static/`, and protected security/crypto/auth/PKI taboo paths, plus `lint` and `format:check` scripts in `apps/core-web/package.json`.
  - Extended the existing `verify` job in `.github/workflows/ci.yml` (preserving job and status-check names) with `npm run lint` and the deterministic `P2b` `UI-Drift-Check` (`cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static`).
- **Mandatory Final Report Specification & Agent Rule (`docs/REPORT_TEMPLATE.md`, `.agents/rules/70-final-report.md`, `.agents/scripts/render-agent-files.py`, `.gitignore`)**:
  - Added `docs/REPORT_TEMPLATE.md` defining the mandatory 9-section German final report (plus the 4-section short form for small tasks), factual reporting rules (`"unbekannt"` for undetermined values, `"übersprungen (<Umgebung>: <Grund>)"` for environment-skipped checks), and gitignored persistence under `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` (plus `~/reports/` on Termux).
  - Added the `Final report (mandatory)` rule to `AGENTS.md` via `.agents/rules/70-final-report.md` and a single-line pointer to `AGENTS.md` in `CLAUDE.md`, `GEMINI.md`, and `.github/copilot-instructions.md`, and added `test-results/` to `.gitignore`.

### Added & Architecture (`P2b` — `module.v1` Supervisor, SQLite Outbox/Jobs & Embedded Minimal UI)

- **Embedded UI Architecture Decision (`docs/adr/ADR-023`, `docs/DECISIONS.md`, `docs/OPEN-QUESTIONS.md`)**:
  - **`ADR-023` (`E2`, `D8`)**: Selected **Vite + React 19 + TypeScript (`ui/`)** compiled into deterministic static assets (`internal/ui/static/`, `~205 kB` raw / `~63 kB` gzipped, `1.66 s` build, `46/47` `core-web` TSX component compatibility) and served via Go `embed.FS` under a strict zero-inline, zero-CDN `Content-Security-Policy` (`script-src 'self'; style-src 'self'`).
- **`module.v1` Child-Process Supervisor & Reference Module (`internal/modulecontract`, `internal/modules`, `modules/echo`, `docs/contracts/module.v1.md`)**:
  - Implemented `internal/modulecontract` (wire types, `N`/`N-1` contract compatibility checks, Section 8 capability rights validator, `0600` Unix-socket / `127.0.0.1` HTTP listener & client helpers, and reusable `RunTestSuite` contract verifier) and reference module `modules/echo` (`synapse module echo`).
  - Implemented `internal/modules` supervising child processes with `/manifest` + `/healthz` validation, per-request timeouts, per-module circuit breakers (`closed`/`open`/`half_open`), bounded exponential-backoff restarts with crash quarantine, graceful `SIGTERM` shutdown, SQLite `module_states` + SHA-256 audit logging, scrubbed child environments, and isolated `HKDF-SHA256` Vault subkeys (`vault:subkey:<module>`).
- **Durable SQLite Event Outbox, Leased Job Queue, `/api/v2` Routes & Embedded UI (`internal/events`, `internal/jobs`, `internal/ui`, `internal/api`, `cmd/synapse`)**:
  - Implemented `internal/events` (at-least-once SQLite `events` + `event_deliveries` + `event_cursors` outbox with `X-Synapse-Idempotency-Key` deduplication, lease-timeout crash recovery verified under hard `SIGKILL`, exponential backoff retries, and dead-lettering) and `internal/jobs` (leased SQLite `jobs` queue with crash recovery and stale-worker fencing).
  - Added `/api/v2/modules` (`GET` for `admin`+`operator`; CSRF-protected `POST` start/stop/restart for `admin`), `/api/v2/jobs` (read-only `GET` for `admin`), `/api/v2/auth/status`, and the embedded minimal cockpit UI (`/` — first-start setup wizard, login + TOTP/recovery codes, read-only nodes, module controls, and admin audit/jobs views), keeping `v2.5.1` `core-web`/`core-gateway`/Compose untouched.

### Added & Architecture (`P2a` — Go Core Foundation: ADRs, Store, Vault, Audit & Auth)

- **Architecture Decision Records (`docs/adr/ADR-020..022`, `docs/DECISIONS.md`)**:
  - **`ADR-020`**: Standardized pure-Go `modernc.org/sqlite` (`CGO_ENABLED=0`, single-writer WAL pool + concurrent reader pool, `_pragma` enforcement, `PRAGMA quick_check(1)`) and versioned forward-only embedded SQL migrations (`schema_migrations` checksum guard).
  - **`ADR-021` (`E17`)**: Selected `minisign` (`Ed25519`, `ISC`) for standalone release-binary signature verification with pure-Go `crypto/ed25519` verification scheduled for `P3` alongside safe A/B updates.
  - **`ADR-022` (`E19`, `R9`, `R17`)**: Defined the Go Core authentication schema (`Argon2id` `m=65536,t=3,p=4`, one-time `0600` `.synapse-setup.token` with `403` replay rejection, `12 h` `__Host-synapse_session` cookies with `HttpOnly; Secure; SameSite=Lax`, Vault-HMAC `X-CSRF-Token`, Vault-encrypted RFC 6238 TOTP + 8 single-use recovery codes, login rate limiting, and `admin`/`operator` RBAC).
- **Parallel Go Core Foundation (`cmd/synapse`, `internal/store`, `internal/vault`, `internal/audit`, `internal/auth`, `internal/api`, `internal/gateway/*`)**:
  - Extracted `apps/core-gateway` internals into `internal/gateway/{hub,pki,proxy}` without duplicating code or changing `v2.5.1` gateway/Compose behavior.
  - Implemented `internal/store` (SQLite state for `users`, `sessions`, `nodes`, `settings`, `vault_entries`, `audit_logs`), `internal/vault` (`AES-256-GCM` with `HKDF-SHA256` per-purpose subkeys and strictly read-only import of `v2.5.1` `Secrets.enc` + `.synapse-master.key`), `internal/audit` (`SHA-256` hash-chained append-only SQLite audit log + tamper `Verify`), `internal/auth`, and loopback-bound `cmd/synapse` (`127.0.0.1:8090`: `/healthz`, `/api/v2/auth/*`, `/api/v2/audit`, `/api/v2/nodes`, zero wildcard CORS).

## [v2.5.1] — 2026-12-10 (Close Unauthenticated Access: Default-On WebUI Auth, Split Gateway Enrollment/Control Planes, Internal Token Auth, HTTPS Env-Token Enrollment & Master-Key Pre-Hardening)

### Security & Hardening (`P1c` — Close Unauthenticated Access)

- **Authenticated `core-gateway` Control/RPC Plane & Public Enrollment Mux (`apps/core-gateway/internal_auth.go`, `enrollment_mux.go`, `main.go`, `metrics.go`, `installer_and_tunnel.go`, `internal/proxy/proxy.go`, `docker-compose.yml`, `containers/docker-compose.yml`) (`R15`, `R24`)**:
  - Split the public node-enrollment listener (`SYNAPSE_ENROLL_HTTP_ADDR`, default `:8081`, exposing only `/healthz`, `/install.sh`, `/dl/axon-linux-{amd64,arm64}`, `/api/v1/bootstrap/csr`, and token-gated `/metrics`) from the Control/RPC listener (`SYNAPSE_GATEWAY_HTTP_ADDR`, default `127.0.0.1:8082`, or `internal: true` `synapse_internal` Docker network).
  - Required constant-time `SYNAPSE_INTERNAL_TOKEN` authentication (or auto-generated `0600` `<SYNAPSE_DATA_DIR>/.synapse-internal.token`) across `/api/v1/tokens`, `/api/v1/nodes`, `/api/v1/nodes/health-targets`, `/api/v1/nodes/revoke`, `/api/v1/crl`, `/api/v1/rpc/fs`, `/api/v1/rpc/pty`, `/api/v1/pty/stream`, `/api/v1/debug`, and `/preview/*`, and removed `Access-Control-Allow-Origin: *`.
- **Default-On `core-web` Authentication, One-Time First-Start Setup Token & Central `/api/*` Middleware (`apps/core-web/src/lib/auth.ts`, `internalToken.ts`, `gatewayClient.ts`, `middleware.ts`, `instrumentation.ts`, `AuthGateOverlay.tsx`, `/api/auth`, `/api/mcp`, `/api/playbooks/webhook`, `/api/pty/stream`, `/api/preview/[...path]`) (`R16`)**:
  - Enabled WebUI authentication by default (`enabled: true`) with a first-start one-time setup token (`0600` `.synapse-setup.token` printed to console/server logs), `HttpOnly; SameSite=Strict` sessions with `12 h` default TTL and constant-time comparison (`crypto.timingSafeEqual`), and admin-only `POST /api/auth` `configure` (rejecting `enabled: false`).
  - Added central Next.js `src/middleware.ts` enforcing session/API-key authentication and read-only `operator` RBAC across all `/api/*` routes except `/api/health` and login/setup endpoints, added authenticated same-origin `/api/pty/stream` and `/api/preview/*` gateway proxies, and removed both `body.internal_ui_test` in `/api/mcp` and untrusted `body.webhook_secret` in `/api/playbooks/webhook`.
- **Closed-by-Default Debug & OpenMetrics Endpoints (`apps/core-web/src/app/api/debug/route.ts`, `/api/metrics/route.ts`, `apps/core-gateway/metrics.go`) (`R19`, `R24`)**:
  - Gated `/api/debug` behind **both** a valid `admin` session **and** `SYNAPSE_DEBUG=1` (returning `404` otherwise), and defaulted `/api/metrics`, `:8081/metrics`, and `/api/v1/metrics` to `404` whenever `SYNAPSE_METRICS_TOKEN` is unset.
- **HTTPS-Only Enrollment Helpers & Environment-Only Join Tokens (`apps/core-web/src/lib/enrollmentCommands.ts`, `useControlCenterController.ts`, `/api/mcp/route.ts`, `agents/axon/cmd/axon/main.go`, `multicore_cmds.go`, `scripts/install-axon.sh`, `apps/core-gateway/install_script.go`) (`R21`)**:
  - Updated UI and MCP enrollment helpers to emit `https://`-only install/switch commands that prompt silently (`read -r -s`) for `SYNAPSE_JOIN_TOKEN` via environment variable instead of CLI arguments, and updated `install-axon.sh`, `/install.sh`, and `axon` (`join`, `switch`, `add-core`, `run`) to consume `SYNAPSE_JOIN_TOKEN` from the environment.

### Security & Hardening (`P1b`)

- **Vault Master Key Hardening & Lossless Auto-Migration (`apps/core-web/src/lib/vault/masterKey.ts`, `secretsCrypto.ts`, `secretsMigration.ts`, `vault.ts`, `docker-compose.yml`, `containers/docker-compose.yml`, `.env.example`)**:
  - Removed all hardcoded fallback and placeholder `SYNAPSE_MASTER_KEY` defaults; known defaults and keys shorter than `32` characters are now rejected fail-closed.
  - When `SYNAPSE_MASTER_KEY` is unset, Synapse lazily generates a random `0600` `.synapse-master.key` file inside the persistent data directory on first vault access.
  - Made `Secrets.enc` decryption strict (`VaultKeyMismatchError`) so key mismatches can never silently overwrite existing secrets with `{}`.
  - Added idempotent lossless re-keying (`migrateProjectSecretsIfNeeded`) from `SYNAPSE_OLD_MASTER_KEY` and legacy defaults (including legacy `SHA-256` envelopes) with exclusive `0600` `Secrets.enc.pre-rekey-<UTC>.bak` backups, round-trip verification, and hash-chained audit logging.
- **Hardened Node & Core Installers (`scripts/install-axon.sh`, `apps/core-gateway/install_script.go`, `scripts/deploy-core.sh`, `README.md`, `.github/workflows/release.yml`)**:
  - Enforced `https://` for non-loopback Core URLs (`SYNAPSE_ALLOW_INSECURE_HTTP=1` required for isolated LAN/lab plain HTTP), fail-closed 64-hex SHA-256 verification (`sha256sum` / `shasum` / `openssl` against `?sha256=1` or GitHub Release `SHA256SUMS.txt`), explicit rejection of unsupported CPU architectures, and a `TODO(P2)` `verify_signature()` hook (`E17`).
  - Extracted `/install.sh` template into `apps/core-gateway/install_script.go` using `strings.Replace` (`@@CORE_URL@@`) instead of `fmt.Sprintf`.
  - Removed unverified third-party Docker `curl | sh` installation and timestamp-based master-key fallback from `scripts/deploy-core.sh`, enforced `umask 077` / `0600` on `.env`, and switched `SYNAPSE_DEBUG` default to `0`.
- **Unified Go `1.27.5` Toolchain (`ADR-019`)**:
  - Unified `go.work`, `proto/go.mod`, `apps/core-gateway/go.mod`, `agents/axon/go.mod`, container builder Dockerfiles (`golang:1.27.5-alpine`), and GitHub Actions workflows (`ci.yml`, `release.yml`) on Go `1.27.5`.
- **npm Package License Metadata Alignment (`apps/core-web/package.json`, `packages/mcp-server/package.json`, `.github/workflows/ci.yml`)**:
  - Replaced `"license": "MIT"` with `"license": "SEE LICENSE IN LICENSE"`, added byte-identical `LICENSE` copies to both package directories guarded by `cmp` in CI, and noted that already published `2.5.0` npm tarballs retain their immutable `"MIT"` metadata until the next publish.
- **Insecure-Defaults Security Review & Targeted Hardening (`auditChatAndMcp.ts`, `blueprints/route.ts`, `blueprintDomainAndOtaTools.ts`, `docs/RISKS.md`, `docs/OPEN-QUESTIONS.md`)**:
  - Removed the hardcoded `"synapse-mcp-hmac"` fallback in `verifyMcpRequestSignature` (rejecting empty HMAC secrets fail-closed), switched blueprint secret generation from `Math.random()` to `crypto.randomBytes(16)`, and recorded `R15`–`R25` plus decision item `E19` for `P2`.

---

## [v2.5.0] — 2026-11-02 (X.509 CRL & Instant Session Eviction, Signed Topology Bundles & Drift Simulator, Multi-Stage DAG Playbooks, Procfs Anomaly Guard, Policy-as-Code & OpenMetrics)

### Added & Improved

- **X.509 Certificate Revocation List (`CRL.json`) & Instant Yamux Session Eviction (`pki/crl.go`, `pki.go`, `hub/eviction.go`, `metrics.go`)**:
  - Added persistent `CRL.json` revocation tracking (`RevokeCertSerial`, `RevokeNode`, `IsCertRevoked`, `ListRevokedCerts`) wired into `VerifyPeerCertificate` in `ServerTLSConfig()` and `RenewClientCert`.
  - Added `POST /api/v1/nodes/revoke` & `GET /api/v1/crl` on `core-gateway` and `revoke_node` / `remove_node` in `core_manage_cluster_nodes` to immediately sever active Yamux/mTLS sessions and mark revoked nodes offline across project vaults.
- **Cryptographically Signed Topology Bundles, Dry-Run Drift Simulator (`simulate_apply`), Policy-as-Code (`.synapse/policies.json`) & Signed Audit Snapshots (`v250Enterprise.ts`, `topologyAndCanaryTools.ts`)**:
  - Extended `core_manage_topology_bundle` with `sign`, `verify`, and `simulate_apply` (`bundle_signature`, `signed_at`, `signer_fingerprint`) plus tamper rejection on `import`/`apply`.
  - Added `.synapse/policies.json` Policy-as-Code ruleset evaluation (`evaluatePolicyAsCode`) and cryptographically signed `Audit.jsonl` Chain-Tip-Hash snapshots (`createSignedAuditSnapshot` / `verifySignedAuditSnapshot`).
- **Multi-Stage DAG Playbooks (`run_dag`) & Authenticated GitOps Webhook Receiver (`v250Enterprise.ts`, `playbookAndApprovalTools.ts`, `/api/playbooks/webhook/route.ts`)**:
  - Added DAG playbook execution (`depends_on`, `on_success`, `on_failure`, automatic Pre-Flight Checkpoint `chk-...`) and `POST /api/playbooks/webhook` with `X-Synapse-Signature` (`HMAC-SHA256`) + `300s` replay protection.
- **Axon Procfs/Socket Anomaly Detector & PTY `ulimit` Resource Quota Guard (`health/anomaly.go`, `health.go`, `pty_discovery.go`, `pty.go`)**:
  - Added `/proc/net/tcp`, `/proc/self/fd`, and CPU spike inspection (`DetectProcfsAnomalies` / `AnalyzeProcfsSnapshot`) populating `AnomalyAlerts`, `OpenFDs`, and `OutboundConns` in `NodeHeartbeat`, plus configurable `ulimit -t` / `ulimit -v` and bounded `WaitTimeoutMs` quotas in `pty`.
- **OpenTelemetry / Prometheus Metrics Exporter (`/api/metrics` & `:8081/metrics`)**:
  - Added OpenMetrics text and JSON summary exporters on both `core-web` (`/api/metrics`) and `core-gateway` (`:8081/metrics`) with optional `SYNAPSE_METRICS_TOKEN` Bearer authentication.

---

## [v2.4.0] — 2026-11-02 (Zero-Trust MCP Hardening, Tamper-Evident Audit Hash-Chain, PBKDF2-SHA256 Secret Vault, mTLS Auto-Rotation & Standalone MCP Server)

### Added & Improved

- **3-Tier MCP Scope Enforcement, Per-Key Rate Limits & HMAC-SHA256 Request Signing (`auditChatAndMcp.ts`, `/api/mcp/route.ts`)**:
  - Enforced strict 3-tier scope checks (`read`, `execute`, `admin`) across all 42 MCP tools (`isAdminOnlyMcpToolCall` requires `admin` scope for `synapse_create_join_token`, secret mutations, node removal, backup restore, and approval overrides).
  - Added per-key configurable sliding-window rate limits (`rate_limit_per_min`) and optional `HMAC-SHA256` request signing (`X-Synapse-Signature` + `X-Synapse-Timestamp` 300s replay guard).
- **Tamper-Evident `Audit.jsonl` SHA-256 Hash-Chain (`auditChatAndMcp.ts`, `vault.ts`, `/api/mcp/route.ts`)**:
  - Chained every `AuditEntry` with `prev_hash` (`GENESIS` on initial vault creation) and `entry_hash` (`SHA-256`), and added `verifyAuditChain(projectId)` exposed via `GET /api/mcp`, `POST /api/mcp` (`action: "verify_audit_chain"`), and `synapse_get_project_state`.
- **mTLS 1.3 ECDHE Curve Pinning, Auto-Rotation (`StreamTypeCertRenew`), Deep Ancestor Symlink Jail & Deterministic `AllowedCommands` (`pki.go`, `diagnostics.go`, `tunnel.go`, `fs.go`, `diff.go`, `guard.go`)**:
  - Pinned TLS 1.3 ECDHE curves (`X25519` & `P-256`), added exponential reconnect backoff with cryptographic jitter (`ComputeReconnectBackoff`), and implemented zero-downtime X.509 client certificate renewal (`RenewClientCert` & `RotateTargetCertificate` over `StreamTypeCertRenew`).
  - Hardened `ResolvePath` (`TIER_2_WORKSPACE_JAIL`) with longest-existing-ancestor `filepath.EvalSymlinks` and broken-symlink target validation, and added deterministic `AllowedCommands` (`ValidateCommandWithAllowlist`) + flag-reordered `systemctl` self-lockout checks.
- **Standalone Stdio/HTTP MCP Server Package (`packages/mcp-server/`)**:
  - Added zero-dependency Node.js MCP Server (`@solidstatenetwork/synapse-mcp-server` `v2.4.0`) exposing all 42 annotated tools, 6 Lexicon resources, `signMcpPayload`, exponential retry, and offline fallback.
- **PBKDF2-SHA256 (`100,000` Iterations) Secret Vault KDF & Atomic Write-Temp-and-Rename (`vault.ts`, `lexiconGovernance.ts`, `cartridges.ts`, `disasterRecoveryTools.ts`)**:
  - Upgraded `Secrets.enc` encryption to `PBKDF2-SHA256` (`100,000` iterations + random 16-byte salt) with seamless backward-compatible decryption of legacy SHA-256 ciphertexts, and replaced all remaining direct `fs.writeFileSync` calls with `atomicWriteTextSync`.

---

## [v2.3.0] — 2026-11-01 (Lexicon-Everywhere: 4-Doc Topology Bundles, Vault Search, MCP Resources, Remote Muscle Workspace Sync & Remote FS Clean-Room Guard)

### Added & Improved

- **4-Document Lexicon & Visibility in Topology Bundles, Vault Search, `@`-Mentions & `/api/mcp` (`topologyAndCanaryTools.ts`, `searchEngine.ts`, `llmStreamHelpers.ts`, `/api/mcp/route.ts`)**:
  - Extended `SynapseTopologyBundle` (`core_manage_topology_bundle` `export` & `import`) with `visibility` (`"public" | "private"`) and `lexicon_docs` (`architecture_md`, `memory_md`, `milestones_md`, `agents_md`), automatically sanitized via `sanitizeBrainContentForVisibility`.
  - Extended `executeCoreVaultSearch` (`core_vault_search`) with `milestones` and `agents` scopes, added `@Milestones.md` and `@AGENTS.md` context mentions to `expandContextMentions`, and exposed `Milestones.md`, `AGENTS.md`, and `visibility` in `/api/mcp` (`synapse_get_project_state`, `resources/list`, `resources/read`).
- **Remote Muscle Workspace Lexicon Sync (`sync_lexicon_to_node`) & Public Clean-Room Guard on `node_fs_operation` (`lexiconGovernance.ts`, `coreTools.ts`, `/api/projects`, `orchestrator.ts`)**:
  - Added `sync_lexicon_to_node` to `core_update_brain_doc` and `POST /api/projects`, writing `AGENTS.md`, `memory/PROJECT_STATE.md`, `memory/BLACKBOX.md`, and `memory/MILESTONES.md` directly into the remote Muscle workspace (`/opt/axon/workspaces/<projectId>/`) with an automatic Pre-Flight Time-Machine Checkpoint (`checkpoint_id`).
  - Integrated `sanitizeBrainContentForVisibility` directly into `node_fs_operation` (`write_file` / `apply_unified_diff`) in `orchestrator.ts` so secrets and public clean-room leaks are automatically scrubbed before writing to remote nodes.
- **Brain Vault UI Quick-Actions (`BrainVaultAndWorkspaceViews.tsx`)**:
  - Added 1-click **`Sync Lexicon to Node`** (with Pre-Flight `checkpoint_id` status banner) and **`+ [BB-XXX]`** quick Blackbox append buttons in the Brain Vault header.

---

## [v2.2.0] — 2026-11-01 (SolidState 4-Document AI Lexicon, Public/Private Clean-Room Governance, Scoped MCP Key Tool & 100% Ephemeral PTY GC)

### Added & Improved

- **SolidState 4-Document Brain Vault Lexicon & Public/Private Clean-Room Governance (`lexiconGovernance.ts`, `vault.ts`, `promptBuilder.ts`, `BrainVaultAndWorkspaceViews.tsx`, `cartridges/solidstate-*.md`)**:
  - Expanded every project's Brain Vault to the full 4-document SolidState Lexicon (`Architecture.md`, `Memory.md` with automatic `[BB-XXX]` Blackbox numbering, `Milestones.md`, and `AGENTS.md`) with a 1-click `PUBLIC (Clean-Room)` vs. `PRIVATE (Infrastructure)` governance switcher and automatic Zero-Secret + Public Clean-Room sanitization.
- **Scoped MCP API Key Lifecycle AI/MCP Tool (`core_manage_mcp_keys`) & 100% Ephemeral PTY Garbage Collection (`workbenchAndAuthTools.ts`, `pty_discovery.go`)**:
  - Added `core_manage_mcp_keys` (`list`, `create`, `revoke` with `read`/`execute`/`admin` scopes) across the AI Orchestrator, deterministic fallback, and `/api/mcp`.
  - Added `deep-search-`, `self-heal-`, and `link-probe-` to `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go`.
- **Pre-Flight Checkpoints on Offsite Backup Restore/Delete & Intrusion IP Block + UI Badges (`disasterRecoveryTools.ts`, `/api/backups`, `secopsAndWatchdogTools.ts`, `/api/service-ops`, `AccessRulesView.tsx`, `useSystemAndInfraActions.ts`, `useCanvasOpsController.ts`)**:
  - Added automatic Pre-Flight Time-Machine Checkpoints (`checkpoint_id`) on backup restore/delete and intrusion IP block, and surfaced `checkpoint_id` badges across Cron-Runbooks, Playbooks, and Offsite Backups UI.

---

## [v2.1.0] — 2026-11-01 (1-Click Topology Bundle UI, Interactive Multi-Node Canary Control Bar & Cron/Playbook Checkpoints)

### Added & Improved

- **1-Click Topology Bundle (`synapse-stack/v2.0`) Export/Import Drawer in Brain Vault (`BrainVaultAndWorkspaceViews.tsx`, `/api/projects`)**:
  - Added `export_topology_bundle` and `import_topology_bundle` to `POST /api/projects` and integrated an interactive Topology Bundle Export/Import drawer into `BrainVaultView` displaying the Pre-Flight Time-Machine `checkpoint_id` upon import.
- **Interactive Multi-Node Canary Rollout & Fleet-Health Control Bar in Peers View (`PeersView.tsx`, `/api/projects`)**:
  - Added `verify_fleet_health` and `canary_rollout` to `POST /api/projects` and integrated a Multi-Node Canary & Fleet-Health control bar into `PeersView` with live `checkpoint_id` badge.
- **Automatic Pre-Flight Time-Machine Checkpoints on Cron-Runbook & Playbook Mutations (`studioDevOpsTools.ts`, `/api/service-ops`, `playbookAndApprovalTools.ts`, `/api/projects`)**:
  - `core_manage_cron_jobs` (`save`, `delete`), `save_cron_job`/`delete_cron_job` (`/api/service-ops`), `core_manage_playbooks` (`upsert`, `delete`), and `upsert_playbook`/`delete_playbook` (`/api/projects`) now automatically record and return a Pre-Flight Time-Machine Checkpoint (`checkpoint_id`).

---

## [v2.0.0] — 2026-11-01 (Declarative Topology Bundles, Multi-Node Canary Rollouts, Enterprise Architecture Lexicon & Domain/TLS Checkpoints)

### Added & Improved

- **Declarative Topology Bundles & Multi-Node Canary Rollout AI/MCP Tools (`topologyAndCanaryTools.ts`, `extendedToolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_topology_bundle` (`export`, `import`) to export and atomically import complete project topologies (`synapse-stack/v2.0` schema: services, mesh links, cartridges, playbooks, cron jobs, custom domains, and secret key names) with an automatic Pre-Flight Time-Machine Checkpoint (`checkpoint_id`).
  - Added `core_cluster_canary_exec` (`canary_rollout`, `verify_fleet_health`) to execute staged canary commands across assigned Muscle nodes with automatic Pre-Flight Checkpoint creation and instant canary abort on non-zero exit code.
- **Enterprise Architecture Lexicon & Governance Self-Test (`architecture/`, `memory/`, `playbooks/`, `AGENTS.md`, `.githooks/pre-commit`, `/api/debug`)**:
  - Added the `lexicon_and_governance` verification stage to `POST /api/debug` (`action: "self_test"`) validating `AGENTS.md`, `memory/PROJECT_STATE.md`, `memory/BLACKBOX.md`, `memory/MILESTONES.md`, and `.githooks/pre-commit`.
- **Automatic Pre-Flight Time-Machine Checkpoints on Domain/TLS Mutations (`blueprintDomainAndOtaTools.ts`, `/api/service-ops`, `useCanvasStudioAndDomainActions.ts`, `ReverseProxyView.tsx`)**:
  - Domain bind/unbind operations in `core_manage_domain_tls` and `/api/service-ops` (`configure_domain`) now automatically create a Pre-Flight Time-Machine Checkpoint (`checkpoint_id`) and surface it in the UI status notice.

---

## [v1.9.0] — 2026-11-01 (Service-Workbench, RBAC & AI-Endpoint AI/MCP Parity, Pre-Flight GitOps/Custom-Service Checkpoints & Studio Checkpoint Badges)

### Added & Improved

- **AI-Orchestrator & MCP Service-Workbench, RBAC & AI-Endpoint Tools (`workbenchAndAuthTools.ts`, `extendedToolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_invoke_service_action` (`GET`, `POST`, `PUT`, `DELETE`, `SQL`) and `core_manage_auth_and_ai` (`inspect_auth`, `revoke_sessions`, `configure_ai_endpoint`) so the AI Copilot and external MCP Clients have 100% full-stack control over interactive Service Action Workbench requests, WebUI RBAC/2FA status, session revocation, and LLM provider configuration.
- **Automatic Pre-Flight Time-Machine Checkpoints on GitOps Redeploy/Teardown & Custom-Service Deploy (`gitopsDeployer.ts`, `serviceMeshAndBuilder.ts`)**:
  - `deployCustomServiceOnMuscle`, `triggerGitOpsWebhookRedeploy`, and `deleteGitStackOnMuscle` now automatically record and return a Pre-Flight Time-Machine Checkpoint (`checkpoint_id`).
- **Pre-Flight Checkpoint-ID Badges in GitOps Studio & Custom-Service Builder UI (`GitOpsStudioPanel.tsx`, `useCanvasStudioAndDomainActions.ts`)**:
  - GitOps deploy/redeploy/teardown notices and the Custom-Service Builder notice now display the Pre-Flight Time-Machine `checkpoint_id` created prior to execution.

---

## [v1.8.0] — 2026-11-01 (Playbooks, Custom Cartridges & Approvals AI/MCP Parity, Complete Ephemeral PTY GC & Blueprint/OTA Checkpoint Badges)

### Added & Improved

- **AI-Orchestrator & MCP Playbook, Custom Cartridge & Approval Tools (`playbookAndApprovalTools.ts`, `extendedToolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_playbooks` (`list`, `upsert`, `delete`, `create_custom_cartridge`, `delete_custom_cartridge`) and `core_manage_approvals` (`list`, `approve`, `reject`) so the AI Copilot and external MCP Clients have 100% full-stack control over scheduled AI Playbooks, custom Rule Cartridges, and `TIER_3_SUPERVISED` approval requests.
- **Complete Ephemeral PTY Garbage Collection in Axon (`pty_discovery.go`, `pty_test.go`)**:
  - Added `svc-cleanup-`, `sys-update-`, `mesh-`, and `custom-svc-` to `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go` so all one-shot PTY sessions across service teardown, system-update checks, mesh relays, and custom service builders are automatically reaped upon completion.
- **Pre-Flight Checkpoint-ID Badges in Blueprint & System-Update UI (`useCanvasOpsController.ts`, `useSystemAndInfraActions.ts`, `SystemUpdateAndDebugTabs.tsx`, `SettingsView.tsx`, `page.tsx`)**:
  - Blueprint deploy/undeploy notices and the System-Update (OTA) header now display the Pre-Flight Time-Machine `checkpoint_id` created prior to rollout.

---

## [v1.7.0] — 2026-11-01 (Project & Diagnostics AI/MCP Parity, Container-Native OTA Updates with Pre-Flight Checkpoints & Firewall Checkpoint Badge)

### Added & Improved

- **AI-Orchestrator & MCP Project & Diagnostics Tools + Schema Modularization (`extendedToolSchemas.ts`, `projectAndDiagnosticTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Modularized `toolSchemas.ts` via `extendedToolSchemas.ts` and added `core_manage_projects` (`list`, `create`, `set_planning_only`, `audit_trail`) and `core_run_platform_self_test` (`self_test`, `toggle_debug`) so the AI Copilot and external MCP Clients have 100% full-stack control over Project Brain Vaults, Planning-Only mode, Audit trails, and Full-Platform Self-Test diagnostics.
- **Container-Native OTA Updates & Automatic Pre-Flight Time-Machine Checkpoints (`/api/system-update`)**:
  - `POST /api/system-update` (`update_core`, `update_muscle`, `update_all`) now automatically records a Pre-Flight Time-Machine Checkpoint (`recordCheckpoint`) prior to rollout and returns `checkpoint_id`, while supporting both bare-metal systemd services and rootless/Docker containers (`containers/`).
- **Pre-Flight Checkpoint-ID Badge in Firewall UI (`FirewallView.tsx`, `useFirewallAndMcpActions.ts`, `page.tsx`)**:
  - The Firewall & Port-Shield status bar now displays the Pre-Flight Time-Machine `checkpoint_id` created on Firewall policy mutations.

---

## [v1.6.0] — 2026-10-31 (Firewall, Cartridges & Cluster-Nodes AI/MCP Parity, Pre-Flight Firewall Checkpoints & Ephemeral FW-PTY Reaping)

### Added & Improved

- **AI-Orchestrator & MCP Firewall, Cartridge & Cluster-Node Tools (`firewallCartridgeAndClusterTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_firewall` (`inspect`, `toggle_port_shield`, `apply_profile`, `add_ip_rule`, `remove_ip_rule`), `core_manage_cartridges` (`list`, `toggle`, `activate`, `deactivate`), and `core_manage_cluster_nodes` (`list`, `create_join_token`, `assign_node`, `unassign_node`) so the AI Copilot and external MCP Clients have 100% full-stack control over Synapse Shield firewall policies, modular AI Rule Cartridges, and Muscle node enrollment.
- **Automatic Pre-Flight Time-Machine Checkpoints on Firewall Policy Mutations (`/api/firewall` & `firewallCartridgeAndClusterTools.ts`)**:
  - Every mutating firewall action (`toggle_port_shield`, `shield_port`, `unshield_port`, `apply_profile`, `set_profile`, `add_ip_rule`, `remove_ip_rule`) now automatically records a Pre-Flight Time-Machine Checkpoint (`actor: "Auto-Watchdog"`) and returns `checkpoint_id`.
- **Ephemeral `fw-*` PTY Garbage Collection in Axon (`pty_discovery.go`, `pty_test.go`)**:
  - Added `fw-` to `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go` so one-shot Firewall inspection and rule-sync PTY sessions (`fw-v1-*`) are automatically reaped upon completion.

---

## [v1.5.0] — 2026-10-31 (Blueprint, Domain/TLS & OTA AI/MCP Parity, Pre-Flight Blueprint Checkpoints & Full-Platform Self-Test)

### Added & Improved

- **AI-Orchestrator & MCP Blueprint, Domain/TLS & OTA System Tools (`blueprintDomainAndOtaTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_blueprint` (`list`, `deploy`, `undeploy`), `core_manage_domain_tls` (`list`, `bind`, `unbind`), and `core_system_ota_status` (`status`) so the AI Copilot and external MCP Clients can manage 1-Click Stack Blueprints, Custom Domain & Auto-TLS Reverse-Proxy bindings (`Domains.json`), and OTA system status checks.
- **Automatic Pre-Flight Time-Machine Checkpoints on Blueprint Deploy & Undeploy (`/api/blueprints`)**:
  - `POST /api/blueprints` (`deploy` & `undeploy`) now automatically records a Pre-Flight Time-Machine Checkpoint (`actor: "Auto-Watchdog"`) and returns `checkpoint_id`.
- **Full-Platform Self-Test Check `resilience_and_mcp` (`/api/debug`)**:
  - `POST /api/debug` (`action: "self_test"`) now validates the Self-Healing Policy Store, Time-Machine Checkpoints, Offsite Backups, and the complete AI/MCP Tool Registry (`SYNAPSE_TOOL_SCHEMAS.length`).

---

## [v1.4.0] — 2026-10-31 (Self-Healing & Service-Mesh AI/MCP Parity, Ephemeral Hot-Reload PTY-GC & Studio Checkpoint-Badge)

### Added & Improved

- **AI-Orchestrator & MCP Self-Healing & Service-Mesh Tools (`resilienceAndMeshTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_self_healing` (`inspect`, `configure`, `heal_now`, `simulate_crash`) and `core_probe_service_mesh` (`probe_service`, `probe_link`, `deploy_custom_service`) so the AI Copilot and external MCP Clients can manage Self-Healing policies, trigger immediate service recovery/chaos tests, probe service-mesh links, and deploy custom microservices.
- **Ephemeral `hot-reload-*` PTY Garbage Collection in Axon (`pty_discovery.go`, `pty_test.go`)**:
  - Added `hot-reload-*` to `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go` so one-shot Live-Code Hot-Reload sessions are automatically reaped upon completion.
- **Pre-Flight Checkpoint-ID Badge in Live-Code Hot-Reload Studio UI (`ReverseProxyCodeAndSqliteStudios.tsx`)**:
  - The Live-Code Hot-Reload status notice now displays both the pre-write file `snapshot_id` and the Pre-Flight Time-Machine `checkpoint_id` upon Save & Hot-Reload.

---

## [v1.3.0] — 2026-10-31 (Studio-DevOps AI/MCP Parity, Pre-Flight Hot-Reload Time-Machine Checkpoints & 1-Click SecOps Quick-Audit)

### Added & Improved

- **AI-Orchestrator & MCP Studio-DevOps Tools (`studioDevOpsTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_hot_reload_service_code` (`inspect`, `hot_reload`), `core_sqlite_studio` (`db_path`, `table`, `custom_sql`, `insert_row`), and `core_manage_cron_jobs` (`list`, `save`, `delete`, `run_now`) so the AI Copilot and external MCP Clients have 100% parity with the Studio UI.
- **Automatic Pre-Flight Time-Machine Checkpoints on Live-Code Hot-Reload (`v070-studio.ts`)**:
  - `hotReloadServiceCodeOnMuscle` now automatically records a Pre-Flight Time-Machine Checkpoint (`actor: "Auto-Watchdog"`) before modifying and restarting a live service on a Muscle node, returning `checkpoint_id`.
- **1-Click SecOps & Watchdog Quick-Audit in Studio UI (`GitOpsStudioPanel.tsx`)**:
  - Added a 1-Click **SecOps & Watchdog Check** button in the Service Workbench that runs a combined Watchdog threshold evaluation (`/api/alerts` -> `evaluate`) and SSH intrusion radar scan (`/api/service-ops` -> `intrusion_scan`).

---

## [v1.2.0] — 2026-10-31 (Autonomous SecOps/Watchdog AI & MCP Tools, Background Threshold Evaluator & Ephemeral GitOps/Blueprint PTY Reaping)

### Added & Improved

- **AI-Orchestrator & MCP SecOps/Watchdog Tools (`secopsAndWatchdogTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_alerts` (`inspect`, `configure`, `test_alert`, `evaluate`) and `core_intrusion_scan` (`scan`, `block_ip`) so the AI Copilot and external MCP Clients can inspect/configure Watchdog Alert Rules, evaluate threshold breaches, scan Linux SSH auth logs for brute-force IPs, and block attackers via UFW/IPTables.
- **Throttled Background Watchdog Threshold Evaluator (`projectTelemetrySync.ts`, `secopsAndWatchdogTools.ts`)**:
  - `syncProjectTelemetryAndWatchdog` now automatically runs `evaluateNodeWatchdogAlerts` on a 60-second cooldown across connected Muscle nodes, dispatching `WARNING`/`CRITICAL` events when `cpu_threshold`, `ram_threshold`, `disk_threshold`, or `alert_on_service_down` are breached.
- **GitOps & Blueprint Ephemeral PTY Reaping & Pre-Flight Checkpoint UI Badge (`pty_discovery.go`, `GitOpsStudioPanel.tsx`)**:
  - Added `gitops-*` and `blueprint-*` to `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go` so one-shot GitOps and Blueprint sessions are automatically reaped upon completion.
  - `GitOpsStudioPanel.tsx` now displays the Pre-Flight Time-Machine `checkpoint_id` directly in the status notice after Deploy and Teardown.

---

## [v1.1.0] — 2026-10-31 (AI/MCP Disaster-Recovery & Time-Machine Tools, Pre-Flight GitOps Checkpoints & 1-Click Studio Backup)

### Added & Improved

- **AI-Orchestrator & MCP Disaster-Recovery Tools (`disasterRecoveryTools.ts`, `toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_manage_backup` (`list`, `create`, `restore`, `delete`) and `core_manage_checkpoint` (`list`, `create`, `rollback`) so the AI Copilot and external MCP Clients can create and restore AES-256-GCM Offsite Backups and Time-Machine Server Checkpoints autonomously.
  - Added `action: "delete"` to `/api/backups`.
- **Automatic Pre-Flight Time-Machine Checkpoints in GitOps (`gitopsDeployer.ts`)**:
  - `deployGitStackOnMuscle` and `deleteGitStackOnMuscle` now automatically record a Pre-Flight Time-Machine Checkpoint (`actor: "Auto-Watchdog"`) before modifying or tearing down stacks, returning `checkpoint_id`.
- **1-Click Offsite-Backup in GitOps Studio UI (`GitOpsStudioPanel.tsx`)**:
  - Added a 1-Click **Offsite-Backup (`AES-256-GCM`)** button directly inside the Service Workbench Studio Panel.

---

## [v1.0.0] — 2026-10-31 (General Availability GA — Production OTA Sync, Ephemeral OTA-PTY GC, Cluster Self-Test & Bilingual Docs Seal)

### Added & Improved

- **Production-Standalone OTA Updater & `ota-*` Ephemeral PTY GC (`systemUpdateHelpers.ts`, `system-update/route.ts`, `pty_discovery.go`)**:
  - `gatherSystemStatus` (`/api/system-update`) now exposes `version: SYNAPSE_VERSION` (`v1.0.0`) and uses `ota-check` ephemeral PTY sessions.
  - `performCoreUpdate` automatically synchronizes `.next/static` into `.next/standalone/.next/static` on standalone deployments.
  - `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go` now automatically reaps `ota-*` sessions upon completion.
- **`v1.0.0` Cluster-Readiness Self-Test (`/api/debug`)**:
  - `GET /api/debug` and `POST /api/debug` (`action: "self_test"`) now report `version: SYNAPSE_VERSION` (`v1.0.0`) and validate Rule Cartridges, Stack Blueprints, GitOps Stacks (`GitStacks.json`), and Cron Runbooks (`CronJobs.json`) store integrity.
- **Comprehensive `v1.0.0` Documentation Seal (`README.md`, `SECURITY.md`, `CHANGELOG.md`)**:
  - Comprehensive English (`README.md`) documentation covering the full `v1.0.0` feature suite (GitOps Stack Deployer & Teardown, Interactive Live-Service-Log Inspector, Autonomous Cron-Due Scheduler, 60-Sample Telemetry Sparklines, Ephemeral-PTY GC, and Full MCP/AI Tool Parity).

---

## [v0.9.0] — 2026-10-31 (Single-Source Versioning, Interactive Live-Log Studio & AI/MCP Teardown + Telemetry Parity)

### Added & Improved

- **Single-Source-of-Truth Versioning (`apps/core-web/src/lib/version.ts`)**:
  - Exported `SYNAPSE_VERSION = "v0.9.0"` and `SYNAPSE_SEMVER = "0.9.0"` from a central module and bound all UI version badges (`ControlCenterChrome.tsx`, `CommandPaletteModal.tsx`, `CanvasModalsAndToolbar.tsx`, `ReverseProxyCodeAndSqliteStudios.tsx`, `AccessRulesView.tsx`, `AuditLogView.tsx`, `GitOpsStudioPanel.tsx`) and `/api/mcp` `serverInfo.version` to it, eliminating UI version drift permanently.
- **Interactive Live-Service-Log Inspector in Studio UI (`GitOpsStudioPanel.tsx`, `serviceMeshAndBuilder.ts`)**:
  - Added an interactive Live-Log Inspector (`tail_service_logs` via `/api/service-ops`) with port/container/systemd-unit selection, source detection badge (`docker` / `systemd` / `sqlite` / `workspace`), error line counter, configurable line count (`25` / `50` / `100`), and 1-click log inspection directly on each deployed GitOps stack.
- **100% AI-Orchestrator & MCP Server Parity (`toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Added `core_delete_git_stack` (GitOps stack teardown) and `core_get_node_telemetry_history` (read-only 60-sample CPU/RAM/Disk trend query) to both the AI Copilot and the MCP Server (`tools/list` & `tools/call`).

---

## [v0.8.0] — 2026-10-31 (Axon Ephemeral-PTY Garbage Collection, GitOps Stack Teardown & 60-Sample Telemetry Sparklines)

### Added & Improved

- **Axon Ephemeral-PTY Garbage Collection & Session-Cap (`agents/axon/internal/pty/pty.go`, `pty_discovery.go`)**:
  - `IsEphemeralSessionID`, `CloseSession`, and `PruneClosedAndExcessSessions` automatically reap one-shot diagnostic, backup, cron, and log PTY sessions (`offsite-bkp-*`, `chaos-resilience-*`, `cron-runner-*`, `service-logs-*`, `probe-*`, `security-radar-*`, `db-explorer-*`, `checkpoint-*`) upon completion and cap total idle sessions to prevent file-descriptor or memory leaks on long-running Muscle nodes.
- **Complete GitOps Stack Lifecycle — Teardown & Delete (`gitopsDeployer.ts`, `/api/service-ops`, `GitOpsStudioPanel.tsx`)**:
  - Added `deleteGitStackOnMuscle` (`POST /api/service-ops` -> `delete_git_stack`) and a 1-click **Teardown** button in `GitOpsStudioPanel.tsx` to run `docker compose down --remove-orphans`, clean up the stack directory, and remove the stack from `GitStacks.json` and `State.json`.
- **60-Sample Live Telemetry Sparklines & Standalone Static Sync (`PeersMeshAndAutomationSubTabs.tsx`, `ensure-core-ha.sh`)**:
  - Added 60-sample CPU, RAM, and Latency sparkline bars in the Server & Mesh overview (`PeersMeshAndAutomationSubTabs.tsx`).
  - Automated `.next/static` synchronization into `.next/standalone/.next/` in `package.json` and `scripts/ensure-core-ha.sh`.

---

## [v0.7.0] — 2026-10-31 (AI-Orchestrator & MCP GitOps/Log/Cron Tools, Interactive GitOps Studio UI & Background Cron Scheduler)

### Added & Improved

- **AI-Orchestrator & MCP-Server Integration (`toolSchemas.ts`, `coreTools.ts`, `autonomousFallback.ts`, `/api/mcp`)**:
  - Exposed `core_deploy_git_stack`, `core_tail_service_logs` (read-scope compatible), and `core_run_due_cron_jobs` across both the built-in Copilot and the Streamable HTTP JSON-RPC 2.0 MCP Server (`/api/mcp`).
  - Added deterministic chat workflows (`gitops:`, `logs:`, `cron-due`) in `autonomousFallback.ts`.
- **Interactive GitOps & Cron-Due Studio Panel (`GitOpsStudioPanel.tsx` & `ReverseProxyView.tsx`)**:
  - Dedicated 1-click GitOps Stack Deployer in the Service Workbench with automatic `Secrets.enc` -> `0600 .env` injection, one-time webhook token preview/copy, active stack list, and 1-click webhook redeploy.
- **Automatic Background Cron-Tick in Telemetry Sync (`projectTelemetrySync.ts`)**:
  - Integrated a throttled (60s cooldown per project) background invocation of `runDueCronJobsOnMuscle` during active Muscle node telemetry synchronization.

---

## [v0.6.0] — 2026-10-31 (Service-Mesh & Live-Log Observability, GitOps Stack-Deployer & Autonomous Cron-Due-Runner)

### Added & Improved

- **Live Service-Log-Tailer, Cross-Node Mesh-Relay & 60-Sample Telemetry History (`apps/core-web/src/lib/self-healing/serviceMeshAndBuilder.ts`)**:
  - `tailServiceLogs` (`POST /api/service-ops` -> `tail_logs` / `tail_service_logs`) retrieves live `docker logs`, `journalctl -u`, SQLite WAL state, and workspace process logs over the mTLS PTY tunnel with automated error-line detection.
  - `fetchNodeTelemetryHistory` (`POST /api/service-ops` -> `node_telemetry_history`) exposes 60-sample CPU/RAM/Disk telemetry time-series per connected Muscle node alongside cross-node mesh forwarding probes.
- **GitOps & Docker-Compose Stack-Deployer with `Secrets.enc` Injection & Webhook (`apps/core-web/src/lib/projects/gitopsDeployer.ts`)**:
  - `deployGitStackOnMuscle` (`POST /api/service-ops` -> `deploy_git_stack`) clones/updates Git repositories onto Muscle nodes, injects decrypted secrets from `Secrets.enc` into `0600` `.env` files, runs `docker compose up -d --build` or custom start commands, and auto-registers services in `State.json`.
  - `triggerGitOpsWebhookRedeploy` (`POST /api/service-ops` -> `gitops_webhook`) verifies SHA-256 hashed `syn_git_...` webhook tokens for zero-downtime GitOps redeployments.
- **Autonomous Cron-Runbook Due-Scheduler & Forensic Alerts (`apps/core-web/src/lib/v070-studio/sqliteAndCron.ts`)**:
  - `parseCronIntervalMinutes` and `runDueCronJobsOnMuscle` (`POST /api/service-ops` -> `run_due_cron_jobs`) evaluate due Cron-Runbooks and execute them over the mTLS tunnel.
  - Non-zero exit codes (`exitCode !== 0`) automatically trigger enriched `CRITICAL` forensic alerts via `dispatchAlertEvent`.

---

## [v0.5.0] — 2026-10-30 (Live Code Hot-Reload, SQLite Data Studio, Cron Runbooks, Multi-Core Mesh & Production Hardening)

### Added & Improved

- **Live Code Hot-Reload Studio, SQLite Data Studio & Scheduled Cron-Runbooks (`apps/core-web/src/lib/v070-studio.ts`)**:
  - Real-time microservice code inspection and syntax-validated hot-reload (`python3 -m py_compile` with automatic `.synapse.bak` rollback on syntax errors).
  - Embedded **SQLite Data Studio** for inspecting tables, schemas, row counts, and inserting/querying rows directly over the mTLS reverse tunnel.
  - **Cron-Runbook Manager** with one-click live execution, exit-code capture, and execution duration telemetry.
- **Autonomous Self-Healing Engine, Time-Machine Checkpoints & 1-Click Custom Service Builder**:
  - Automated crash recovery runbooks (`self-healing.ts`) with forensic log snapshots, MTTR tracking, and 24/7 Watchdog notifications (Telegram, Discord, Webhook).
  - **Time-Machine Server Checkpoints** (`checkpoints.ts`) and AES-256-GCM encrypted **Offsite Backups** (`backups/route.ts`).
  - **1-Click Custom Service Builder** (`serviceMeshAndBuilder.ts`) for deploying Python HTTP APIs, Static WebUIs, and SQLite REST microservices directly from the Control Center Canvas.
- **Multi-Core High-Availability Mesh & Deterministic Service Lifecycle (`agents/axon` & `apps/core-gateway`)**:
  - Multi-Core target deduplication and shared health collector across Primary and Standby Core Gateways.
  - Persistent `dismissed_services` tracking so removed services or auto-discovered ports (`auto-svc-*`) are never inadvertently re-imported.
- **Zero-Trust RBAC, 2FA PIN & Model Context Protocol (MCP) Server (`/api/mcp`)**:
  - Role-based access control (`Admin` vs `Operator`) with optional 6-digit 2FA PIN protection (`auth.ts`).
  - Streamable HTTP JSON-RPC 2.0 MCP Server (`/api/mcp`) with SHA-256 hashed API keys and granular `read` / `execute` / `admin` scopes.
- **Production Hardening, `.bak` Self-Healing Stores & Cross-Platform Installer**:
  - Atomic JSON persistence with automatic `.bak` self-healing (`atomicWriteJsonSync` / `safeReadJsonWithBackupSync`) across all project stores (`State.json`, `Alerts.json`, `Auth.json`, `Checkpoints.json`, `SelfHealing.json`, `ServiceLinks.json`, `CronJobs.json`).
  - Timeout- and abort-guarded `safeFetchJson` across all frontend hooks, views, Next.js API routes, and backend libraries.
  - Hardened `/install.sh` and `scripts/install-axon.sh` with automatic `curl`/`wget` fallback, SHA-256 binary integrity verification, `systemd`, `OpenRC` (Alpine Linux), and rootless daemon support.
  - Enforced automated CI/Release quality gates: `< 500` lines per Go file, `< 600` lines per TypeScript/React file, `0` explicit `any` types, `shellcheck -S warning` on all shell scripts, `>= 85%` statement coverage across all 11 Go packages (`-race`), and `>= 90%` line coverage across `apps/core-web`.

---

## [v0.4.0] — 2026-10-29 (Firewall Port-Shield, RBAC Security & Time-Machine Snapshots)

### Added & Improved

- **Interactive Firewall & Port-Shield (`apps/core-web/src/lib/firewall.ts`)**:
  - Live Port-Radar (`ss -tlnp`), one-click Port-Shielding (`ufw` / `iptables` / `nftables` with `127.0.0.1` Synapse Reverse-Tunnel whitelist), Anti-Lockout SSH protection, and 15-second Dead-Man's Switch Rollback.
- **Zero-Trust RBAC & Watchdog Alert Engine (`auth.ts`, `alerts.ts`)**:
  - Multi-role login (`Admin` / `Operator`), optional 6-digit TOTP PIN, and 24/7 Watchdog threshold alerts.

---

## [v0.3.0] — 2026-10-28 (GPU-Accelerated Control Center, Unified Service Workbench & Full Bilingual UI)

### Added & Improved

- **GPU-Accelerated Interactive Control Center Canvas (`InteractiveControlCenterCanvas.tsx` & `globals.css`)**:
  - Replaced expensive SVG `<feGaussianBlur>` filters with layered vector geometry and GPU-composited CSS `@keyframes` (`offset-path`, `stroke-dashoffset`, `will-change: offset-distance, transform`), eliminating frame drops during pan, zoom, and hover.
  - Invariant particle animation durations (`forwardDur`, `reverseDur`, `staggerSec`) across hover states so animated data-flow packets never jump or reset when highlighting nodes (`<1.3px` natural frame delta).
  - Deduplicated port socket indicators and coalesced pointer dragging via `requestAnimationFrame`.
- **Redesigned Unified Service Workbench (`apps/core-web/src/app/page.tsx`)**:
  - Fluid **Service Selector Cards** with live health status dots, category icons (`WebUI`, `API`, `DB`), node badges, and endpoint counters.
  - Single-row **Unified Workbench Header Bar** with a framed Segmented Mode Switcher (`API & DB Tester` | `Web Preview`), external proxy link, and remove action.
  - Deduplicated quick-select endpoint pills, unified Request Composer Bar, and structured Response Console with status badge and latency metrics.
- **Extensible Bilingual Localization System (`apps/core-web/src/lib/i18n.tsx`)**:
  - Full 1:1 German (`DE`) and English (`EN`) coverage across all 8 views (`Overview`, `Services`, `Servers & Mesh`, `Brain Vault`, `Files`, `Rules`, `Audit Log`, `Settings`), all modals, and the AI Copilot drawer.
  - Dedicated **Language & Localization** settings tab (`Language & Region`) plus a height-matched (`32px`) header language switcher (`DE` | `EN`).
- **Comprehensive Documentation & Interactive SVG Diagrams (`README.md`, `docs/assets/`)**:
  - Complete English primary `README.md` with custom SVG architecture diagrams.
  - Updated `hero-banner.svg`, `architecture-flow.svg`, `control-center-preview.svg`, and `ai-skills-pipeline.svg`.
- **Code Cleanup & UI Optimization**:
  - Removed unused legacy prototype component `RemoteWorkspaceExplorer.tsx` (`371` lines).
  - Unified card headers, icon badges, and semantic `<main>` layout across all Settings tabs, Audit Log filters, and Onboarding modals.

---

## [v0.2.0] — 2026-10-27 (Over-the-Air Rollout, DevOps AI Skills & Interview Mode)

### Added

- **1-Click System Update & Over-the-Air (OTA) Muscle Rollout (`/api/system-update`)**:
  - Live Git commit synchronization for the Core Plane and automated OTA binary rollout (`/usr/local/bin/axon`) with SHA-256 verification across all connected Muscle nodes.
  - NetBird-style version & update status card in the bottom-left sidebar.
- **5 Specialized DevOps AI Skills & Interactive Interview Mode**:
  - `CheckSystem` (6-phase SRE infrastructure audit), `CheckOpsec` (DevSecOps socket, SSH & firewall audit), `CheckUpdates` (Muscle & backend update inspector), `DeepForensics` (root-cause & log analysis), and `SkillSearch` (full-stack code, DB & UI search).
  - Step-by-step **DevOps Interview Mode** (`Fragen` toggle) and `@` context mention autocomplete (`@edge-node-01`, `@service:4070`, `@Architecture.md`).

---

## [v0.1.0] — 2026-10-25 ("Brain & Muscle" Reference Architecture Release)

### Added

- **Multiplexed Reverse-Tunnel Wire Protocol (`proto/tunnel.proto`)**:
  - Single outbound TCP/443 mTLS 1.3 connection multiplexed via `hashicorp/yamux` across 4 logical streams:
    - Stream 1: Atomic Filesystem Operations (`read_file`, `write_file`, `apply_unified_diff`, `list_dir`, `stat`, `delete`, octal `file_mode`).
    - Stream 2: Persistent Stateful PTY Sessions (`creack/pty`, boundary sentinel framing `__SYNAPSE_EOF_<cmd_id>:<exit_code>__`, `/proc/<pid>/cwd` resolution, `send_signal`, live `xterm.js` mirroring).
    - Stream 3: Authenticated Loopback Reverse Proxy (`/preview/<project_id>/<node_id>/<port>` -> `127.0.0.1:<port>`).
    - Stream 4: 5-Second Hardware Telemetry (`gopsutil` CPU, RAM, Disk, OS info, IPv4, and `HTTP`/`TCP`/`SYSTEMD`/`EXEC` service health probes).
- **Axon Muscle Single-Binary Agent (`agents/axon`)**:
  - Zero-CGO (`CGO_ENABLED=0`) static binary for Linux (`amd64`, `arm64`) and macOS (`amd64`, `arm64`).
  - Automated X.509 ECDSA P-256 CSR bootstrap (`axon join <token>`) and systemd enrollment script (`/install.sh`).
  - Hardcoded deterministic **Self-Lockout Prevention** (`ERR_SELF_PROTECTION_VIOLATION`) protecting the agent PID, `axon.service`, and Core Gateway tunnel route.
  - Real-time **Secret Redaction** (`[REDACTED_SECRET:KEY]`) and **16 KB Head/Tail Output Truncation** (4 KB head + 12 KB tail, full log persisted to `/tmp/axon-logs/<cmd_id>.log`).
- **Synapse Core Control Plane (`apps/core-gateway` & `apps/core-web`)**:
  - On-disk **Project Brain Vault** (`Architecture.md`, `State.json`, `Memory.md`, `Secrets.enc` AES-256-GCM, `Audit.jsonl`, `Chat.jsonl`).
  - **5-Layer XML Master-System-Prompt Assembler** (`<system_identity>`, `<project_brain_vault>`, `<infrastructure_state>`, `<active_rule_cartridges>`, `<operational_directives>`).
  - Multi-turn **ReAct AI Orchestrator** supporting OpenAI, Anthropic, Ollama, Custom API Base URLs, and deterministic execution.
  - **Autonomy Tiers**: `TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL`, and `TIER_3_SUPERVISED` (interactive command & diff approval cards in the WebUI).
  - **4 Official DevOps Rule Cartridges**: `docker-first.md`, `native-systemd.md`, `zero-trust-networking.md`, and `auto-ssl-caddy.md`.
  - **Calm 2026 Studio UI**: Reader-mode Markdown viewer (`RichMarkdownDocument`), live Mermaid topology viewer (`MermaidTopologyView`), `Ctrl+K` Command Palette, and real-time `UNHEALTHY` service auto-heal banner.
