# Module: `panic`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P6` (Implemented last among core ops modules; **must work without core UI or AI, longest parallel run** + mandatory no-core fallback drill)
- **Replaces:** Class `(a)` — legacy panic script and the legacy panic command endpoint ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Provides TOTP-protected DEFCON / emergency lockdown controls capable of isolating exposed services, tightening host firewall postures, and recording tamper-evident incident actions. **Critical resilience requirement (`Z5`):** `panic` must function when the main web UI or `ai` module is down, and remote nodes retain a local break-glass command + emergency status path when the Core itself is unreachable.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with independent `/healthz`, `/manifest`, version, and minimal dependency footprint.

## Data / Events

- **Tables:** `panic_states`, `panic_totp_verifications`, `panic_drills`, `panic_action_log`.
- **Events:** Emits `panic.level.changed`, `panic.lockdown.triggered`, `panic.drill.completed`.

## Non-Goals

- Never allows AI tools to trigger lockdown autonomously without human TOTP confirmation (`R3`), and never replaces kernel-level `WireGuard` break-glass network access (`ADR-018`).
