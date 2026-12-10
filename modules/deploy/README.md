# Module: `deploy`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P7` (followed by Replacement Gate for legacy deploy CLIs)
- **Replaces:** Class `(a)` — legacy application deploy CLIs for customer web applications, web frontends, and ERP rollouts ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Orchestrates repeatable application rollouts with Pre-Flight Checkpoints, canary health verification, signed topology bundle drift checks, and 1-click rollback across standalone or `axon`-managed hosts.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `deploy_pipelines`, `deploy_releases`, `deploy_canary_checks`, `deploy_rollbacks`.
- **Events:** Emits `deploy.started`, `deploy.canary.passed`, `deploy.failed`, `deploy.rolled_back`.

## Non-Goals

- Does not alter or absorb the deployed customer web applications or ERP systems themselves, and never executes production mutations without configured autonomy-tier approval and checkpoints.
