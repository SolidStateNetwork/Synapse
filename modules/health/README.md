# Module: `health`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P3` (Read-only shadow mode first, then Replacement Gate; TS-to-Go Stage 2)
- **Replaces:** Class `(a)` — Uptime Kuma, Beszel + Agent, and legacy fleet/telemetry scripts ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Executes scheduled HTTP, TCP, TLS-certificate expiry, and ICMP/ping probes, records uptime and latency history, and aggregates host/container resource telemetry (`procfs`, socket anomalies, Docker stats when present) from remote `axon` agents or the local standalone host. Must remain operational even if the embedded web UI or `ai` module is unavailable (`Z5`).

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) as an isolated child process (or container) with its own `/healthz`, `/manifest`, and semantic version.

## Data / Events

- **Tables:** `health_monitors`, `health_probe_samples`, `health_host_metrics`, `health_incidents`.
- **Events:** Emits `health.check.down`, `health.check.recovered`, `health.cert.expiring`, `health.node.anomaly`.

## Non-Goals

- Does not dispatch external notifications directly (handled by `alerts` via the outbox bus) and does not replace ad-hoc custom Grafana dashboards (`(b)`).
