# Module: `panic`

- **Status:** `IMPLEMENTED (P6 Slice 2a–2d: stateless module.v1 engine, Core SQLite 0012 & internal/panicsvc, opt-in CLI/supervisor, standalone no-core CLI, /api/v2/panic/* shadow API, live fallback drill & bilingual embedded UI; E16 gate pending)`
- **Phase:** `P6` (`ADR-032`; implemented last among core ops modules — **must work without Core UI or `ai` module, longest parallel run `E16`** + mandatory live no-core fallback drill)
- **Replaces:** Class `(a)` — legacy panic script and legacy panic command endpoint ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Provides the stateless, fail-isolated `module.v1` break-glass panic engine (`package panicmod`, `ModuleName = "panic"`, `ModuleVersion = "0.1.0"`, `rights: []`, `MaxRequestBytes = 1 MiB`) so Go's predeclared `panic(...)` built-in is never shadowed:

- **RFC 6238 Human TOTP Verifier (`POST /v1/verify-totp`):** Pure stdlib `HMAC-SHA1`, Base32 `NoPadding` normalization, `30 s` step, `6` digits, `[-1, 0, +1]` skew window, `subtle.ConstantTimeCompare`, strict replay rejection (`matched_step > last_accepted_step`), `defer clear(secretBytes)`, and deterministic `R3` AI/MCP rejection (`ai_actor_forbidden`).
- **DEFCON State Machine & Protected Port Planner (`POST /v1/evaluate-transition`):** Evaluates `DEFCON_5` through `DEFCON_1`, requiring valid human TOTP verification on every transition (including release back to `DEFCON_5`), preserving loopback (`ADR-002`), `ssh_port` (`22`), kernel `WireGuard` `wireguard_port` (`51820`, `ADR-018`), and outbound mTLS `core_tunnel_port` (`8443`), stripping protected ports from candidate/default lists, and failing closed (`protected_port_violation`) if explicitly targeted in `extra_shield_ports`.
- **No-Core Break-Glass Bundle & Offline Drill Verifier (`POST /v1/seal-breakglass-bundle`, `POST /v1/verify-breakglass-drill`):** Also exports pure-Go `SealBreakGlassBundle`, `OpenBreakGlassBundle`, `VerifyBreakGlassDrill`, `AppendOfflineAction`, and `VerifyOfflineActionChain` used by the standalone `synapse panic` CLI. Seals `synapse-panic-breakglass-v1` payloads with `AES-256-GCM` (32-byte key, 12-byte CSPRNG nonce, bound metadata AAD), checks `expected_ciphertext_sha256` in constant time before decryption, validates expiry, and runs an in-memory drill verifying AI block, TOTP escalation with protected ports preserved, replay block, TOTP release to `DEFCON_5`, and a `SHA-256`-chained offline action log with zero secret/key/code echoes.

## Contract & Isolation

Implements [`module.v1`](../../docs/contracts/module.v1.md) with `GET /healthz`, `GET /manifest`, `X-Synapse-Module-Token`, `Cache-Control: no-store` on every response, and strict `DisallowUnknownFields` JSON decoding with trailing-token rejection. Imports **exclusively Go standard library packages and `internal/modulecontract`** (`0` cross-module Go imports, `0` DB/Vault imports, `0` `os/exec` shell calls, `0` outbound HTTP/network clients).

## Core Integration & Embedded UI (`Slice 2b`–`2d`, Delivered)

- **Core (`Slice 2b`, delivered):** Forward-only SQLite migration `0012_p6_panic.sql` (`LatestSchemaVersion = 12`: secret-free `panic_states`, `panic_totp_verifications`, `panic_drills`, `panic_action_log`) and `internal/panicsvc` (zero `modules/*`/`internal/vault`/`internal/auth` production imports, Vault TOTP enroll/rotate/activate, `5/300s` sliding-window brute-force cap, optional nil-safe `FirewallCoordinator`, symlink-jailed `0600` `.breakglass.json`, offline drill persistence, and `SHA-256` hash-chain verification).
- **CLI, Supervisor & Shadow API (`Slice 2c`, delivered):** Opt-in `synapse module panic` (`--modules ...,panic`, default remains `echo`), `opsguardFirewallCoordinator` preserving pre-lockdown checkpoints and `ssh_port`, standalone offline no-core `synapse panic {status,lockdown,release,drill}` (`cmd/synapse/panic_cmd{,_state}.go`, zero CLI flag secrets per `R21`, tamper-evident `0600` offline state file), authenticated `"mode": "shadow"` `/api/v2/panic/*` endpoints (`internal/api/handlers_panic{,_actions}.go`, rejecting `syn_mcp_` Bearer tokens with `401`, external `actor`/`source` with `400`, and invalid TOTP codes with `422`), and compiled-binary live offline-AI/offline-UI/no-core fallback drill (`R3`, `R4`, `Z5`).
- **UI (`Slice 2d`, delivered):** Bilingual (`de`/`en`, informal `"du"`) embedded **Panic** shadow tab (`ui/src/{panicApi,panicHelpers}.ts`, `ui/src/components/Panic{Views,Forms}.tsx`, `ui/src/i18n/panic{De,En}.ts`, rebuilt `internal/ui/static/`) with shadow & `Z5` offline banners, 4 responsive stacked tables, `admin`-only TOTP enroll/rotate/activate, `ConfirmModal`-gated DEFCON transition, sealed no-core bundle export, drill runner, `operator` read-only view, and zero-sleep RFC 6238 TOTP seeding in `scripts/ui-check/` (`244/244` Playwright + WCAG 2.1 AA `axe` checks). Only the extended operational `P6` Replacement Gate (`E16`) remains open.
- **Emitted Events:** `panic.level.changed`, `panic.lockdown.triggered`, `panic.drill.completed`.

## Non-Goals

- Never allows AI/MCP actors to trigger lockdown autonomously without human TOTP confirmation (`R3`).
- Never replaces or severs kernel `WireGuard` break-glass network access (`ADR-018`) or `sshd` self-protection (`ADR-002`).
- Default `cmd/synapse --modules` remains `echo`.
