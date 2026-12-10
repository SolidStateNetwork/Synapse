# ADR-007: Re-Establish Synapse as the Main Operations Cockpit

- **Status:** Accepted (supersedes an earlier internal operations decision from November 2026)
- **Date:** 2026-12-10
- **Deciders:** the project owner

## Context

Synapse (`v2.5.0`, Go `core-gateway`, static `axon` mTLS node agent, Next.js 15 `core-web`, and 42 MCP tools) was previously marked for retirement in an earlier internal operations decision in November 2026, while the current operations cockpit and roughly 15 third-party services plus custom operations scripts continued to run the fleet. Operating a fragmented stack of ad-hoc scripts and separate dashboards cannot scale cleanly to hosted customer servers or single-file installations.

## Decision

Synapse is re-established and rebuilt as the primary operations cockpit for both the project owner's fleet and hosted single-tenant customer instances. It replaces the current operations cockpit and selected class `(a)` tools progressively, strictly after each module passes the parallel-run Replacement Gate. The earlier internal retirement decision is hereby superseded.

## Consequences

- Adopts the guiding principle "build over buy" (`Z0`, `ADR-013`) and the `< 5 min` single-file zero-dependency base install goal (`Z8`, `ADR-014`).
- Commits the project to phases `P0`–`P10` ([`../ROADMAP.md`](../ROADMAP.md)), fault-isolated `module.v1` sub-processes, and a stepwise TypeScript-to-Go backend migration (`ADR-016`).
- Prevents a second premature cut-over or abandonment (`R2`) by enforcing explicit phase acceptance criteria and the mandatory Replacement Gate before shutting down any running tool.

## Alternatives Considered

- **Keep the current operations cockpit and third-party sprawl:** Rejected because it relies on host-specific scripts and ~15 separate services that cannot be shipped as a standalone customer product.
- **Big-bang rewrite before parallel operation:** Rejected (`N5`); every running tool stays active until its Synapse module proves parity in shadow mode.
