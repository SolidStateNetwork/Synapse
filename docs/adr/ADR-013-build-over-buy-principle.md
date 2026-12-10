# ADR-013: "Build Over Buy" Guiding Principle with Explicit Security Exceptions (`D6`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D6`, `Z0`, `N1`

## Context

Running ~15 separate third-party operational services alongside ~35 glue scripts creates high update churn, inconsistent authentication, and makes shipping an integrated cockpit to customers impractical. Conversely, re-implementing cryptographic primitives, proxies, or backup storage engines from scratch introduces severe security and reliability risk.

## Decision

Adopt **"build over buy"** (`Z0`) as Synapse's architectural rule: replace operational dashboards, checks, log viewers, alert engines, compose wrappers, and glue scripts with cohesive built-in Go modules (class `(a)` in [`../TOOL-REPLACEMENT.md`](../TOOL-REPLACEMENT.md)) whenever doing so reduces moving parts and improves integration. Explicitly exclude security-critical and deep infrastructure engines (class `(c)` `[DO NOT BUILD]`: cryptography, reverse proxy, VPN/WireGuard, intrusion prevention, DNS server, deduplicating backup storage, human password manager, container runtime), which Synapse integrates strictly via adapters. Every new custom module requires an ADR justifying utility, effort, and fallback (`R12`).

## Consequences

- Dramatically shrinks external service count over `P3`–`P8` while keeping security-critical layers on battle-tested upstream software.
- Increases Go codebase ownership (`R12`), mitigated by `< 500`-line file caps, `>= 90%` test coverage, minimal dependencies, and mandatory Replacement Gates.

## Alternatives Considered

- **Pure aggregator cockpit wrapping 15+ external containers:** Rejected because customer installs would remain heavy, fragile, and impossible to install in `< 5` minutes (`Z8`).
- **Build everything including proxy, VPN, or backup engine:** Rejected as unsafe (`N1`).
