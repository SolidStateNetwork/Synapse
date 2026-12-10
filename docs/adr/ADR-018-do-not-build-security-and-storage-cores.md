# ADR-018: Confirm Class `(c)` `[DO NOT BUILD]` Infrastructure & Security Cores (`D11`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D11`, `E15`, `N1`

## Context

Applying "build over buy" (`Z0`) requires a hard, honest boundary so engineering effort never drifts into rewriting security-critical network, cryptographic, or storage engines where subtle bugs cause data loss or compromise.

## Decision

Confirm all class `(c)` `[DO NOT BUILD]` classifications in [`../TOOL-REPLACEMENT.md`](../TOOL-REPLACEMENT.md): reverse proxy (`Traefik`), overlay mesh VPN/IdP (`NetBird`), kernel VPN (`WireGuard`), intrusion prevention (`CrowdSec`), DNS filter/resolver (`AdGuard Home`), hypervisor (`Proxmox VE + ZFS`), deduplicating backup storage engine (`Proxmox Backup Server`), human password manager (`Vaultwarden`), container engine (`Docker`), and cryptographic primitives (Go `crypto/*` and `golang.org/x/crypto` only). Synapse never re-implements these engines; it only builds monitoring, orchestration, and configuration adapters (`edge`, `security`, `backup`, `stacks`) or links them via `widgets`.

## Consequences

- Focuses custom development exclusively on high-leverage control-plane modules where tight integration reduces operational friction.
- Preserves independent break-glass access (such as kernel WireGuard) and proven deduplicated backup storage even if Synapse is offline.

## Alternatives Considered

- **Custom Go reverse proxy, custom WireGuard control mesh for human users, or custom backup deduplication store:** Rejected due to disproportionate security risk and maintenance burden (`N1`, `R12`).
