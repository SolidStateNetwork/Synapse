# ADR-032: P6 Stateless Break-Glass Panic Module and No-Core Fallback Boundary

- **Status:** Accepted (`Slice 2a–2c`)
- **Date:** 2026-12-20
- **Deciders:** the project owner
- **Plan Reference:** `Z5`, `R3`, `R4`, `E16`, `N4`, `ADR-002`, `ADR-018`, `ADR-026`–`ADR-031`, `docs/contracts/module.v1.md`

## Context

Phase `P6` positions `panic` as the final core operational module (`modules/panic`) because emergency DEFCON/lockdown controls carry the highest operational risk and must remain functional even when the embedded web UI, the `ai` module, or the Synapse Core itself is unavailable (`Z5`, `R4`). Under `R3` and `ADR-018`, autonomous AI/MCP actors must never trigger lockdown mutations without explicit human verification, and independent break-glass network paths (kernel `WireGuard`, `sshd`, outbound mTLS reverse tunnel, and loopback) must never be severed. Under `ADR-026`–`ADR-031`, every `module.v1` engine runs as a stateless, least-privilege process without direct SQLite or Vault access.

## Decision

1. **Stateless `module.v1` engine (`P6 Slice 2a`):** `modules/panic` declares `package panicmod` (so Go's predeclared `panic(...)` built-in is never shadowed inside the package or by future callers) with `ModuleName = "panic"`, `ModuleVersion = "0.1.0"`, `rights: []`, and `MaxRequestBytes = 1 << 20` (`1 MiB`). It imports exclusively Go standard library packages and `internal/modulecontract` (`0` cross-module Go imports, `0` `internal/auth`/`internal/vault`/`internal/store` imports, `0` `os/exec` shell calls, `0` outbound HTTP/network clients), guaranteeing `Z5` independence from the web UI and `ai` module. All HTTP responses emit `Cache-Control: no-store`, enforce `X-Synapse-Module-Token`, and reject unknown JSON fields and trailing tokens without echoing request secrets.
2. **Mandatory human RFC 6238 TOTP verification and deterministic AI/MCP rejection (`R3`):** Every DEFCON/lockdown state change (both escalation and release back to `DEFCON_5`) requires valid human RFC 6238 TOTP verification (`HMAC-SHA1`, Base32 `NoPadding` normalization, `30 s` step, `6` digits, `[-1, 0, +1]` skew window, `subtle.ConstantTimeCompare`, strict replay guard `matched_step > last_accepted_step`, `defer clear(secretBytes)`). Requests from `source` in `{"ai", "mcp", "ai_orchestrator"}` or `actor` prefixed with `"ai:"` / `"mcp:"` (case-insensitive) are deterministically rejected with `error_class: "ai_actor_forbidden"` before any secret check.
3. **Unconditional preservation of break-glass network and SSH access (`ADR-002`, `ADR-018`):** Transition planning always preserves loopback (`loopback_preserved: true`), `ssh_port` (default `22`), kernel `WireGuard` `wireguard_port` (default `51820`), and outbound mTLS reverse-tunnel `core_tunnel_port` (default `8443`). Protected ports are returned sorted and deduplicated in `protected_ports` and automatically stripped from `candidate_app_ports` and default lists. Explicitly placing any protected port in `extra_shield_ports` fails closed with `error_class: "protected_port_violation"`.
4. **Sealed `AES-256-GCM` no-core break-glass bundle and hash-chained offline drill (`R4`, `Z5`):** `modules/panic` exposes both HTTP endpoints (`POST /v1/seal-breakglass-bundle`, `POST /v1/verify-breakglass-drill`) and exported pure-Go functions (`SealBreakGlassBundle`, `OpenBreakGlassBundle`, `VerifyBreakGlassDrill`) for `Slice 2c`'s local no-core CLI. Bundles use `format: "synapse-panic-breakglass-v1"`, a 32-byte key, a 12-byte CSPRNG nonce, and bound AAD `synapse-panic-breakglass-v1|<node_id>|<key_id>|<issued_at>|<expires_at>`. Drill verification checks `expected_ciphertext_sha256` in constant time before decryption, enforces bundle expiry (`bundle_expired`), exercises AI rejection, TOTP escalation with protected-port preservation, replay rejection, TOTP release to `DEFCON_5`, and verifies a `SHA-256`-chained offline action log (`action_chain_valid`, `final_chain_hash`) strictly in memory with zero secret/key/code echoes. This prepares Core migration `0012` / `internal/panicsvc` (`Slice 2b`), CLI/API and live no-core drill (`Slice 2c`), embedded UI (`Slice 2d`), and the extended `P6` Replacement Gate (`E16`).

## Consequences

- `Slice 2a` delivers an offline-testable `46`th first-party Go package (`modules/panic`, `package panicmod`) with zero `go.mod`/`go.sum`, `cmd/synapse`, `internal/api`, `internal/store`, UI, or taboo-path changes; default `--modules` stays `echo`.
- Future `P6` slices (`2b`–`2d`) wire durable persistence, Vault storage, no-core node CLI break-glass execution, `/api/v2/panic/*`, live fallback drills, and embedded UI on top of this stateless contract without allowing autonomous AI lockdown or severing break-glass connectivity.

## Alternatives Considered

- **Naming the Go package `package panic`:** Rejected because it shadows Go's predeclared `panic(...)` built-in inside the package and in callers importing it without an alias.
- **Allowing autonomous AI/MCP lockdown or unauthenticated release to `DEFCON_5`:** Rejected (`R3`); violates mandatory human verification for both escalation and release.
- **Shelling out to `iptables`/`nft`/`wg` inside `modules/panic`:** Rejected (`ADR-018`, `N4`, `Z5`); keeps the engine stateless, shell-free, and safe to execute offline drills strictly in memory.
- **Direct SQLite or Vault access inside `modules/panic`:** Rejected; violates `N4`, `ADR-020`, and `ADR-026`–`ADR-031`.
