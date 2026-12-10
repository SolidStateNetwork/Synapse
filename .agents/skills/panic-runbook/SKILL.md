---
name: panic-runbook
description: Design, review, or drill the break-glass panic module and its no-core fallback path. Trigger only when working on modules/panic, emergency lockdown workflows, or P6 break-glass drills.
---

# Break-Glass Panic Module & Drill Runbook (`P6` Skeleton)

## When to use

Activate this skill when specifying, implementing, or drilling the `panic` module ([`modules/panic/README.md`](../../../modules/panic/README.md)) during Phase `P6` or reviewing break-glass resilience boundaries (`Z5`).

## Inputs

- Module stub [`modules/panic/README.md`](../../../modules/panic/README.md) and contract [`docs/contracts/module.v1.md`](../../../docs/contracts/module.v1.md).
- Phase `P6` and Replacement Gate rules in [`docs/ROADMAP.md`](../../../docs/ROADMAP.md) (`E16`).
- Security boundaries in [`docs/RISKS.md`](../../../docs/RISKS.md) (`R3`, `R4`) and [`docs/adr/ADR-018-do-not-build-security-and-storage-cores.md`](../../../docs/adr/ADR-018-do-not-build-security-and-storage-cores.md).

## Steps

1. **Prerequisites (`TODO(P6)`):** Enforce human TOTP verification for every DEFCON / lockdown state change; ensure `panic` runs as an isolated `module.v1` process with zero dependency on the main embedded SPA or the `ai` module (`Z5`).
2. **No-Core Fallback Path (`TODO(P6)`):** Maintain a deterministic local CLI break-glass command and emergency status endpoint on managed nodes so operators can trigger or release lockdown even when the Synapse Core or edge host is unreachable (`R4`).
3. **Mandatory Drill & Extended Parallel Gate (`TODO(P6)`):** Schedule `panic` last among core operational modules, run the longest parallel shadow window (`E16`), and pass an explicit live no-core fallback drill + rollback test before retiring legacy panic tooling.

## Guardrails

- Never allow AI/MCP tools to invoke lockdown mutations autonomously without human TOTP confirmation (`R3`).
- Never sever independent break-glass kernel `WireGuard` access (`ADR-018`) or `sshd` self-protection rules.
- Zero real fleet hostnames, IPs, or emergency credentials in repository files.

## Verification

- Automated unit/race tests (`>= 90.0%` Go coverage) and offline-Core / offline-UI fault-injection drill (`TODO(P6)`).
- Prepend drill evidence as a `[BB-XXX]` record in `memory/BLACKBOX.md` (`blackbox-entry` skill).

## Status

`TODO(P6)` — documentation skeleton only; no `panic` runtime code exists prior to Phase `P6`.
