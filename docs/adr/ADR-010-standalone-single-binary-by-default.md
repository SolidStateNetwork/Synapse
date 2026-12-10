# ADR-010: Standalone All-in-One Binary by Default; Nodes and HA Optional (`D3`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D3`, `Z4`, `N7`

## Context

In `v2.5.0`, deploying Synapse typically assumes Docker Compose (`core-gateway` + `core-web` containers) and separate `axon` node enrollment. Single-server customer setups and fast fleet recovery suffer if external databases, message brokers, or container engines are prerequisites just to boot the control plane.

## Decision

Synapse runs standalone by default as a single all-in-one binary on a single Linux host. Remote `axon` agents, Docker/OCI deployment, PostgreSQL, active/passive HA, NATS JetStream, and external AI gateways are strictly optional add-ons; the Core binary must always start and operate without any of them (`N7`).

## Consequences

- Baseline fault tolerance works out of the box via supervised child processes (`module.v1`), circuit breakers, and scheduled online SQLite backups.
- Small customer servers require only the single Synapse binary; multi-node fleets add `axon` binaries over outbound mTLS 1.3 and optionally enable PostgreSQL-backed active/passive HA (`P8`).
- Every module and feature flag must degrade cleanly when optional add-ons (such as Docker for `stacks`) are absent.

## Alternatives Considered

- **Docker Compose as mandatory deployment unit:** Rejected because requiring Docker on every target host violates `Z8`.
- **Mandatory distributed cluster / HA topology:** Rejected as unnecessary operational weight for single-server customer deployments.
