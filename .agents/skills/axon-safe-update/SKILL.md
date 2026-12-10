---
name: axon-safe-update
description: Plan, implement, or review over-the-air updates and rollback safeguards for the static axon node agent. Trigger whenever modifying agents/axon update logic, /api/system-update, or P2/P3 A/B binary self-update flows.
---

# Axon Safe Update & Anti-Lockout Protocol

## When to use

Activate this skill whenever changing `agents/axon` lifecycle/OTA code, `apps/core-web/src/app/api/system-update` (`systemUpdateHelpers.ts`), or designing the `P2`/`P3` A/B-slot updater (`synapse update` / `axon` v3).

## Inputs

- Current OTA and checkpoint specification in [`architecture/04-resilience-security-and-ota.md`](../../../architecture/04-resilience-security-and-ota.md).
- Tunnel PKI and Self-Lockout Guard specification in [`architecture/02-mtls-tunnel-and-axon-agent.md`](../../../architecture/02-mtls-tunnel-and-axon-agent.md).
- Target A/B update design in [`docs/ARCHITECTURE.md`](../../../docs/ARCHITECTURE.md) and risk `R7` in [`docs/RISKS.md`](../../../docs/RISKS.md).

## Steps

1. **Verify Binary Need & Digest:** Compare the running `axon` version, `HEAD:agents/axon` tree hash, and binary `SHA-256` checksum / cryptographic signature (`TODO(P2)`: `E17` signature verification over HTTPS only).
2. **Capture Pre-Flight Checkpoint:** Record a restorable Pre-Flight Time-Machine Checkpoint (`chk-...`) capturing the active binary digest, service unit state, and rollback reference before touching disk.
3. **Stage Without Severing Tunnel:** Stage the candidate binary into an inactive slot (`A/B` slot layout `TODO(P2)`), validate binary execution (`axon version`), and preserve `ca.crt`, `client.crt`, and `client.key` (`0600`).
4. **Respect Deterministic Self-Lockout Guard:** Never issue raw PTY kill/firewall commands that trigger `ERR_SELF_PROTECTION_VIOLATION` (`agents/axon/internal/guard`) or drop outbound `:8443` mTLS connectivity without an atomic restart supervisor (`systemd` / `OpenRC` / health-checked watchdog).
5. **Canary First & Auto-Rollback:** Roll out to a single canary node first (`R7`), verify post-restart mTLS 1.3 + Yamux tunnel reconnection within the watchdog window, and automatically revert to the previous slot on failure (`TODO(P2)` automated A/B watchdog implementation).

## Guardrails

- Never fetch agent binaries or install scripts over plain `http://` in new update code (`P1b`/`P2` mandate HTTPS + signature/checksum + one-time token).
- Never include real fleet hostnames, private IPs, or SSH keys in code, tests, or docs.

## Verification

- `bash playbooks/scripts/verify-go-coverage.sh` (`agents/axon/...` `>= 90.0%` coverage with `-race`).
- `apps/core-web` test suite (`synapse.test.ts` Test 14 and `llm-and-ota.test.ts` Test 32).

## Status

Active baseline for `v2.5.0` OTA guardrails; signed HTTPS A/B-slot rollback automation marked `TODO(P2)`.
