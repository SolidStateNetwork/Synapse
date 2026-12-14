# ADR-027: P3b Health Shadow Probes and Shared Network Policy

- **Status:** Accepted for Probe Foundation, persistence, Core service and Slice1 integration
- **Date:** 2026-12-14
- **Deciders:** The project owner

## Context

P3a keeps module engines stateless and persistence in Core (ADR-026).
Health needs the same SSRF policy as widgets without diverging security copies.
The module contract forbids cross-module imports and reserves shared wire types
for the contract SDK; it does not prohibit shared, stateless stdlib utilities.

## Decision

- Permit module imports only from stdlib, `internal/modulecontract`, and the
  stdlib-only `internal/probeguard` network-policy utility. No module imports
  another module; probeguard contains no wire types, persistence or capabilities.
  This refines N4 without weakening process, permission or SDK isolation.
- Extract widgets URL validation and dial-time IP checking without changing
  its accepted URL syntax, DNS policy, transport behavior or error classes.
- Deliver health as an opt-in stateless HTTP/TCP/TLS engine with `rights: []`.
  Default activation remains `echo`; no existing monitoring tool is retired.
- Keep monitor configuration and current state/counters together in Core's
  `health_monitors` table so threshold transitions can be atomic with samples
  and incidents. Forward-only migration `0005` belongs to the persistence part.
- Core owns thresholds, 30-day sample retention, incidents, audit, durable
  idempotent events and sanitized JSON/CSV exports; modules never access SQLite.
- Final health events use `monitor_id`; status resolves matching `source_ref`
  values and continues accepting deprecated `component_id` payloads.
- TLS verification is strict. ICMP is excluded: raw sockets/capabilities conflict
  with non-root static deployment; use TCP connect instead. Host telemetry and
  uptime UI remain separate later slices, not delivered by this decision.

## Consequences

Slice1a delivers probeguard and the stateless probe engine, not complete Health Core.
Slice1b persistence adds migration `0005` and configuration CRUD (200-monitor cap).
Counters remain in `health_monitors`; CRUD preserves them. Samples retain optional
verified leaf `not_after`; notification keys use (monitor, threshold, exact expiry).
Core service commits results/incidents/cert keys and outbox events in one transaction;
[service details](../health-service.md) cover validation, thresholds, retention and API.
Slice1 integration adds authenticated shadow API/export, opt-in supervisor lifecycle and monitor-based status resolution. The default remains echo-only and all external access remains Core-authenticated.
Uptime Kuma, Beszel and the legacy exporter stay active; replacement requires
owner approval and a subsequent 14-day shadow comparison.

## Alternatives Considered

Duplicating the guard risks drift. Moving policy into the wire SDK confuses
transport contracts with network security. In-process plugins remain prohibited.
