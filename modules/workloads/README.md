# Module: `workloads`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P11` (scheduled strictly after `P10` — additive post-roadmap expansion)
- **Replaces / Integrates:** Class `(a)` + `(c)` adapter — top-down workload orchestration over Proxmox VE (`:8006`), ZFS, Docker Compose (via `lxc-attach --clear-env` or local Unix socket), and system/user `systemd` without replacing those underlying cores ([`ADR-033`](../../docs/adr/ADR-033-p11-additive-headless-bff-and-workloads-module.md)).

## Purpose

Provides a stateless, schema-validated inventory, dual-stage secret-redacted log scrubbing, Anti-Lockout validation, and Tier-2/Tier-3 rollout-planning engine for both standalone Synapse deployments and headless external-cockpit (`ops-cockpit`, `--headless` / `ui.enabled: false`) deployments.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) (`rights: []`, stdlib + `internal/modulecontract` only, dedicated `/healthz` and `/manifest`) and conforms to the complete [`workloads.p11.md`](../../docs/contracts/workloads.p11.md) specification (Draft 2020-12 JSON Schemas, dual-mode step-up grants, zero-magic-VMID `role: pbs` Anti-Lockout, per-stack `image_tag_env`, direct `/sbin/zfs snapshot` retention).

## Planned Data / Events

- **Tables (Core-mediated SQLite migration after `P10`):** `workload_snapshots_meta`, `workload_intents`, `workload_stepup_grants`, `workload_bff_nonces`.
- **Events:** Emits `workload.updated`, `workload.intent.accepted`, `workload.intent.succeeded`, `workload.intent.rolled_back`, `workload.intent.failed`.

## Non-Goals

- Never embeds or replaces the standalone `ui/` (`ADR-015`, `ADR-023`), never exposes TCP `docker.sock` or arbitrary shell/file RPCs, never hardcodes fleet-specific VMIDs in Go code, and never replaces Proxmox VE, ZFS, PBS, Docker Engine, or `systemd` cores (`ADR-018`).
