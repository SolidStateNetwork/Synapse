# Module: `stacks`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P7` (followed by Replacement Gate for Dockge)
- **Replaces / Integrates:** Class `(a)` — replaces Dockge by porting Synapse's existing TypeScript GitOps Compose deployer to Go; integrates with optional external Docker Engine (`(c)` `[DO NOT BUILD]`, [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Manages Docker Compose stacks (declarative deploy, `0600` `.env` secret injection from Vault, container status inspection, webhook redeploy, Pre-Flight Checkpoints, and teardown) **only when Docker is present** on the target host or `axon` node. Because Docker socket access is effectively root-equivalent, all mutating actions require explicit autonomy-tier approval and full audit logging.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version; cleanly reports disabled/unavailable when Docker is absent (`ADR-010`, `N7`).

## Data / Events

- **Tables:** `stacks_definitions`, `stacks_revisions`, `stacks_deployments`.
- **Events:** Emits `stacks.deployed`, `stacks.redeployed`, `stacks.removed`, `stacks.degraded`.

## Non-Goals

- Never makes Docker a prerequisite for base Synapse installation or startup (`Z8`, `N7`), and never builds a container runtime.
