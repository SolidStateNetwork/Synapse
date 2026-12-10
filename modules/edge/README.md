# Module: `edge`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P7`
- **Replaces / Integrates:** Class `(c)` control/visibility adapters for `Traefik`, `NetBird`, `AdGuard Home`, and external DNS provider APIs (`[DO NOT BUILD]` engines) + Class `(a)` port of the legacy certificate-renewal monitor ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Inspects and manages reverse-proxy route bindings, DNS records/filtering rules, mesh-VPN peer status, and TLS certificate renewal health from a single audited control surface with Pre-Flight Checkpoints.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `edge_routes`, `edge_dns_records`, `edge_certificates`, `edge_adapter_targets`.
- **Events:** Consumes `health.cert.expiring`; emits `edge.route.updated`, `edge.cert.renewed`, `edge.dns.changed`.

## Non-Goals

- Never re-implements a reverse-proxy data plane, VPN tunnel engine, or DNS resolver (`N1`, `ADR-017`, `ADR-018`).
