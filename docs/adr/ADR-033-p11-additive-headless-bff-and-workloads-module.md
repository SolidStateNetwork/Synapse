# ADR-033: P11 Additive Headless BFF Mode, Local Axon Capability Gates, and Stateless Workloads Module

- **Status:** Accepted (Scheduled for `P11` after `P10`)
- **Date:** 2026-12-20
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `Z5`, `N4`, `ADR-002`, `ADR-007`, `ADR-015`, `ADR-018`, `ADR-023`, `ADR-032`, `docs/contracts/module.v1.md`, `docs/contracts/workloads.p11.md`

## Context

The active Synapse rebuild roadmap (`P0`–`P10`) delivers a standalone single-binary operations cockpit with an embedded Vite/React UI (`ADR-007`, `ADR-015`, `ADR-023`) and outbound mTLS 1.3 `axon` agents. Separately, some fleet deployments use an external cockpit (`ops-cockpit`) as the sole operator frontend over L2/L3-isolated DMZ hypervisor workloads (Proxmox VE, ZFS, Docker Compose inside LXCs, and system/user `systemd`). Rather than deprecating the standalone cockpit, deleting `ui/` or `apps/core-web`, or removing existing Yamux stream types (`0..5`), Synapse needs a strictly additive post-roadmap expansion (`P11`) that executes only after `P10`.

## Decision

1. **Additive dual-mode runtime (`Q1`):** Preserve `ADR-007`, `ADR-015`, `ADR-020`–`ADR-032`, `cmd/synapse` + embedded `ui/` (`ui.enabled: true` default), `apps/core-web`, and `proto/tunnel.proto` stream types (`0..5`). Add an opt-in `--headless` flag (`ui.enabled: false` / `SYNAPSE_UI_ENABLED=false`) on `cmd/synapse` returning `404` on non-API/non-health routes when enabled.
2. **Go `1.27.5` (`CGO_ENABLED=0`), additive streams, and immutable local capability gates (`Q1`, `Q3`):** Retain Go `1.27.5` (`CGO_ENABLED=0`, zero SQLite/CGO in `agents/axon`, `GOMEMLIMIT=32MiB`, `< 40 MB` agent RSS) across Core, `modules/workloads`, and `agents/axon`. Add additive Yamux enum entries `STREAM_TYPE_WORKLOAD_RPC = 6` and `STREAM_TYPE_WORKLOAD_LOGS = 7` gated by immutable `/etc/synapse/agent.yaml` (`0600`, `chattr +i`) defaults (`capabilities.pty_enabled: false`, `capabilities.rpc_fs_enabled: false`, `capabilities.port_forward_enabled: false`, `capabilities.workloads_enabled: true`). When gated off, `axon` leaves `PtyMgr`/`FsEngine` uninitialized (`nil`) and rejects those streams locally regardless of hub claims.
3. **Stateless `module.v1` workload engine (`Q1`, `N4`):** Implement top-down workload orchestration (Proxmox `:8006` pinned CA, `/sbin/zfs`, fixed-argv `/usr/bin/lxc-attach -n <vmid> --clear-env`, Unix `/run/docker.sock`, system/user `systemd`) in a stateless `module.v1` engine (`modules/workloads`, `rights: []`, stdlib + `internal/modulecontract` only) paired with taboo-safe Core service `internal/workloadsvc` (zero direct `internal/vault`/`internal/auth` imports). Full wire schemas and milestone DoDs live in [`docs/contracts/workloads.p11.md`](../contracts/workloads.p11.md).
4. **Dual-mode step-up authorization (`Q2`):** Every Tier-3 mutation requires a `180 s` single-use grant bound to `(actor, action, target_id, params_sha256)` with deterministic AI/MCP actor rejection (`ADR-032`). Standalone mode (`ui.enabled: true`) mints grants via Vault-backed RFC 6238 TOTP; headless BFF mode (`ui.enabled: false`) verifies detached `Ed25519`-signed `X-Synapse-BFF-*` step-up assertions against pinned `/etc/synapse/bff-stepup.pub` (`±60 s` skew, bounded nonce replay cache).
5. **Zero-magic-VMID Anti-Lockout, per-stack `image_tag_env`, and direct ZFS pre-snapshots (`Q3`–`Q5`):** Compile in universal life-support denials (`wg*`, `ssh`/`sshd`, `nftables*`, `netbird-traefik*`, `netbird-server*`, `corosync*`, `pve-cluster*`/`pvedaemon*`/`pveproxy*`, `proxmox-backup*`, `synapse*`/`axon*`) plus dynamic `role: pbs` auto-discovery (PVE LXC tags or active `proxmox-backup-proxy.service`) and additive-only `protected_targets` in `agent.yaml` — zero hardcoded fleet VMIDs in Go code. Compose rolling deploys pull directly from `ghcr.io` inside DMZ LXCs using local `0600` `/root/.docker/config.json`, read a configurable per-stack `image_tag_env`, verify pulled `sha256:...` digests, and retain the previous digest for `--pull never` rollback. Tier-3 app/container mutations default to direct `/sbin/zfs snapshot` (`max 5` per dataset, `72h` TTL, zero `[pve:pending]` drift); the Proxmox LXC snapshot API is reserved strictly for LXC config/resource updates.

## Consequences

- Zero disruption to the active `P6`–`P10` roadmap, existing ADRs, standalone embedded UI, or running `v2.5.1` stack.
- Public clean-room hygiene is preserved across all tracked files using generic aliases (`edge-gateway`, `pve-node-a`, `pve-node-b`, `ops-cockpit`, `<REDACTED>`); concrete hostnames and VMIDs live solely in runtime config outside this repository.
- When `P11 M1` begins, modifying `agents/axon/internal/tunnel/tunnel.go` (`483` lines) requires keeping new stream handlers in `workload_streams.go` and executing a `differential-review` audit.

## Alternatives Considered

- **Deprecating `ADR-007`/`ADR-015`/`ADR-023` and deleting `ui/` / `STREAM_TYPE_PTY`:** Rejected by the project owner; breaks the standalone single-binary cockpit product.
- **Rewriting Core/Agent in Rust:** Rejected; discards `47` audited, race-tested Go `1.27.5` packages (`PKI/CRL`, `Vault`, `Audit`, `TOTP`, `minisign`, `ScrubLine`) while Go comfortably meets `< 40 MB` agent RSS (`14–24 MB` target).
- **Hardcoding fleet-specific backup VMIDs in Go code:** Rejected; violates clean-room portability in favor of dynamic `role: pbs` discovery plus additive `protected_targets`.
- **Using Proxmox LXC snapshot API as default for container deploys:** Rejected; triggers `[pve:pending]` config drift in `/etc/pve/lxc/<vmid>.conf`, whereas direct `/sbin/zfs snapshot` is sub-second and pause-free.
