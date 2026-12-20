# P11 Contract Specification — Additive Headless BFF Mode & Hypervisor Workloads

> **Status:** `PLANNED (Scheduled for P11 after P10)` — No runtime code exists yet.  
> **Decision Record:** [`ADR-033`](../adr/ADR-033-p11-additive-headless-bff-and-workloads-module.md) · **Module Stub:** [`modules/workloads/README.md`](../../modules/workloads/README.md) · **Base Contract:** [`module.v1.md`](./module.v1.md)

This specification defines the complete additive post-roadmap architecture for **Phase `P11` (`M1`–`M6`)**. It preserves `ADR-007`, `ADR-015`, `ADR-020`–`ADR-032`, `cmd/synapse` + embedded `ui/` (`ui.enabled: true` default), `apps/core-web`, and `proto/tunnel.proto` stream types (`0..5`) intact. All examples use public clean-room aliases (`ops-cockpit`, `edge-gateway`, `pve-node-a`, `pve-node-b`, `<REDACTED>`).

---

## 1. Stack, Resource Budgets & FIM Discipline

| Component | Runtime & Build | Target Budget & Isolation |
| :--- | :--- | :--- |
| `cmd/synapse` (`--headless` / `ui.enabled: false`) | Go `1.27.5` (`CGO_ENABLED=0`) | Reuses audited `internal/{store,vault,audit,minisign,gateway/pki,gateway/hub,modules}`. Returns `404` (`no-store`) for non-`/api/` and non-`/healthz` routes only when `--headless` is set. |
| `modules/workloads` | Go `1.27.5` (`module.v1`, `rights: []`) | Stateless child process (`synapse module workloads`, stdlib + `internal/modulecontract` only, `0600` Unix socket). Zero direct SQLite, Vault, or shell access. |
| `internal/workloadsvc` | Go `1.27.5` (Core service) | Taboo-safe narrow Go interfaces (`SecretStore`, `Audit`, `Outbox`, `ModuleCaller`); zero direct `internal/vault` or `internal/auth` imports. |
| `agents/axon` (on `edge-gateway`, `pve-node-a`, `pve-node-b`) | Go `1.27.5` (`CGO_ENABLED=0`, zero SQLite) | `GOMEMLIMIT=32MiB`, `GOGC=100`, `MemoryHigh=32M`, `MemoryMax=40M` (`14–24 MB` target RSS). Leaves `PtyMgr`/`FsEngine` `nil` when disabled by local capability gates. |

**Why Go `1.27.5` over Rust / TypeScript / Python:** Rust trims roughly `8–12 MB` idle RSS but forces a full rewrite of `47` race-tested Go packages (`PKI/CRL`, `Yamux`, `Vault`, `Audit`, `TOTP`, `minisign`, `ScrubLine`). TypeScript and Python exceed the `< 40 MB` agent cap and break single-binary FIM rules.

**Host Filesystem & FIM (`chattr +i`):**

| Path | Mode | Immutable (`+i`) / FIM | Purpose |
| :--- | :--- | :---: | :--- |
| `/usr/local/sbin/axon` | `0755` | Yes (`+i` + SHA-256) | Static agent binary (verified via `minisign` before unlock/swap) |
| `/etc/synapse/agent.yaml` | `0600` | Yes (`+i` + SHA-256) | Node alias, capability gates, additive denials, workload allowlists |
| `/etc/synapse/bff-stepup.pub` | `0644` | Yes (`+i` + SHA-256) | Pinned `Ed25519` public key for Headless BFF step-up verification |
| `/var/lib/synapse/` | `0700` | No (mutable) | Local PKI keys/certs (`0600`), SQLite/WAL (Core only), cached state |
| `/run/synapse/` | `0700` | No (`tmpfs`) | Runtime lockfiles, `0600` Unix sockets, heartbeat state |

---

## 2. Clean-Room Topology, Capability Gates & Top-Down DMZ Inspection

### 2.1 Fleet Role Matrix (Generic Aliases Only)

| Alias | OS / Role | Workload Classes | DMZ Isolated | Hard-Protected (`role: pbs` / Core) |
| :--- | :--- | :--- | :---: | :--- |
| `ops-cockpit` | External React 19 UI + BFF | Sole UI in Headless BFF mode (`ui.enabled: false`) | No | N/A (consumes `/api/v2/workloads/*`) |
| `edge-gateway` | Debian 13 Tier-1 Edge | Reverse proxy, IPS, VPN control, SIEM, `cmd/synapse`, hardened Compose | Partial | Edge/VPN/SSH/firewall/agent units |
| `pve-node-a` | PVE 9.3, ZFS `tank` | ERP systemd LXCs, DMZ Compose replica, hot-standby data LXC, backup LXC | Replica: Yes | Hypervisor/VPN/SSH/agent + `role: pbs` |
| `pve-node-b` | PVE 9.3, ZFS `tank` | DMZ Compose primary/stage, primary data LXC, user-systemd AI UI LXC, analytics LXC, backup LXC | DMZ/AI: Yes | Hypervisor/VPN/SSH/agent + `role: pbs` |

### 2.2 mTLS 1.3 PKI, Anti-Spoofing & Three Top-Down Hypervisor Planes

- **mTLS 1.3 Transport:** ECDSA P-256 Root CA, 30-day leaf client certs (`CN=node:<node_id>`, `URI=spiffe://synapse.internal/node/<node_id>`), `MinVersion: tls.VersionTLS13`, `ClientAuth: tls.RequireAndVerifyClientCert`, `X25519`/`P-256`, real-time `CRL.json` lookup in `VerifyPeerCertificate`, `StreamTypeCertRenew` auto-rotation at `< 10` days, and `< 100 ms` `EvictNode` revocation.
- **Anti-Spoofing Invariant:** `node_id` is extracted solely from the verified peer certificate CN/SAN; mismatched RPC payload claims fail with `ERR_IDENTITY_MISMATCH`.
- **Plane A — PVE REST API (`https://127.0.0.1:8006/api2/json/...`):** Pinned strictly to `/etc/pve/pve-root-ca.pem` (never `InsecureSkipVerify: true`) with least-privilege `PVEAPIToken=<REDACTED>` (`snapshot_mode: "pve_config"` only for LXC config/resource updates).
- **Plane B — Direct Host ZFS (`/sbin/zfs`):** Read-only `zfs list -Hp -o name,used,avail,refer,quota,mountpoint` telemetry plus default Tier-3 pre-snapshots (`/sbin/zfs snapshot <dataset>@synapse-pre-<ts>-<id>`), sub-second with zero container pause and zero `[pve:pending]` drift in `/etc/pve/lxc/<vmid>.conf`. Auto-pruned at `max 5` per dataset and `72h` TTL.
- **Plane C — Hardened Top-Down `lxc-attach` (Zero Agents in DMZ LXCs):** Fixed-argv `/usr/bin/lxc-attach -n <vmid> --clear-env --keep-var PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin -- <binary> ...`. Never invokes `/bin/sh` or `bash`, sets `cmd.ExtraFiles = nil` (`O_CLOEXEC` host FD isolation), bounds output with `io.LimitReader(stdout, 2<<20)` (`2 MiB`), and supports user-scope `systemd` via `--uid <uid> --gid <gid> --set-var XDG_RUNTIME_DIR=/run/user/<uid>`.

**ASCII Tier-3 Rolling Deploy & Instant Rollback Flow:**

```text
ops-cockpit BFF (session + TOTP verified once)
  -> POST /api/v2/workloads/intents (Ed25519 X-Synapse-BFF-* headers)
  -> cmd/synapse --headless (verify Ed25519, skew <=60s, nonce, params_sha256)
  -> modules/workloads POST /v1/validate-intent (schema + Anti-Lockout)
  -> Audit INTENT_ACCEPTED (SHA-256 chain)
  -> Yamux STREAM_TYPE_WORKLOAD_RPC (6) -> axon (pve-node-b)
  -> Local capability gate + role:pbs Anti-Lockout re-check
  -> /sbin/zfs snapshot tank/subvol-<id>-disk-0@synapse-pre-<ts>-<id>
  -> Prune synapse-pre-* (>5 per dataset or >72h TTL)
  -> lxc-attach --clear-env -- docker inspect (save old_digest)
  -> lxc-attach --clear-env -- update <image_tag_env>=sha-... + docker compose pull (ghcr.io)
  -> Verify pulled sha256:... repo digest == expected_digest
  -> lxc-attach --clear-env -- docker compose up -d --no-build --wait <service>
  -> Run canary probe:
       PASS -> INTENT_SUCCEEDED -> Audit + SSE event
       FAIL -> docker compose up -d --no-build --pull never (old_digest) -> INTENT_ROLLED_BACK
```

### 2.3 Reference `/etc/synapse/agent.yaml` (Additive Gate & Per-Stack `image_tag_env`)

```yaml
node_alias: "pve-node-b"
core_gateway_addr: "<REDACTED>:8443"

capabilities:
  pty_enabled: false
  rpc_fs_enabled: false
  port_forward_enabled: false
  workloads_enabled: true
  allowed_streams: ["telemetry", "cert_renew", "workload_rpc", "workload_logs"]

anti_lockout:
  protected_targets:
    - "systemd:example-relay.service"

proxmox:
  enabled: true
  api_url: "https://127.0.0.1:8006/api2/json"
  ca_cert_path: "/etc/pve/pve-root-ca.pem"
  token_id_file: "/var/lib/synapse/secrets/pve-token-id"
  token_secret_file: "/var/lib/synapse/secrets/pve-token-secret"
  pbs_discovery_tags: ["pbs"]
  pbs_service_probe: "proxmox-backup-proxy.service"

zfs:
  enabled: true
  binary: "/sbin/zfs"
  pools: ["tank"]
  snapshot_prefix: "synapse-pre-"
  max_snapshots_per_dataset: 5
  snapshot_ttl: "72h"

compose_stacks:
  - workload_id: "pve-node-b/lxc/saas-primary/compose/web"
    compose_dir: "/opt/stacks/saas-web"
    env_file: "/opt/stacks/saas-web/.env"
    service: "web"
    image_tag_env: "SAAS_WEB_IMAGE_TAG"
    registry_config: "/root/.docker/config.json"
    canary_profile: "http-health-200"
    dmz_isolated: true
  - workload_id: "pve-node-b/lxc/portal-stage/compose/api"
    compose_dir: "/opt/stacks/portal-api"
    env_file: "/opt/stacks/portal-api/.env"
    service: "api"
    image_tag_env: "PORTAL_API_IMAGE_TAG"
    registry_config: "/root/.docker/config.json"
    canary_profile: "http-ready-200"
    dmz_isolated: true

systemd_units:
  - workload_id: "pve-node-b/lxc/ai-ui/systemd-user/agent-ui"
    scope: "user"
    uid: 1001
    gid: 1001
    unit: "agent-ui.service"
    dmz_isolated: true
```

Additive `proto/tunnel.proto` entries (`0..5` untouched): `STREAM_TYPE_WORKLOAD_RPC = 6`, `STREAM_TYPE_WORKLOAD_LOGS = 7`.

---

## 3. Provider Interfaces, Dual-Mode Step-Up & REST/SSE API

### 3.1 Go `WorkloadProvider` & `SnapshotProvider` Contract

```go
type WorkloadProvider interface {
	Name() string // "proxmox" | "docker_compose" | "systemd" | "kubernetes"
	Capabilities() []Capability
	ListWorkloads(ctx context.Context) ([]WorkloadDescriptor, error)
	GetWorkload(ctx context.Context, workloadID string) (WorkloadDescriptor, error)
	StreamLogs(ctx context.Context, req LogStreamRequest, emit func(LogEvent) error) error
	ExecuteIntent(ctx context.Context, req VerifiedIntent) (IntentOutcome, error)
}

type SnapshotProvider interface {
	CreatePreSnapshot(ctx context.Context, mode SnapshotMode, target SnapshotTarget) (SnapshotRef, error)
	VerifySnapshot(ctx context.Context, ref SnapshotRef) error
	PruneSnapshots(ctx context.Context, dataset string, maxKeep int, maxAgeSeconds int64) (int, error)
}
```

### 3.2 Dual-Mode Step-Up Authorization (`180 s` Single-Use)

Binding hash: `SHA256(actor + "|" + action + "|" + target_id + "|" + canonical_params_sha256)`. AI/MCP actors are deterministically denied (`ERR_AI_ACTOR_FORBIDDEN`).

- **Mode A (`ui.enabled: true`):** Vault-backed RFC 6238 TOTP (`ADR-032`, `5/300s` rate limit, monotonic step guard, `defer clear(secretBytes)`) mints `stp_...` tokens stored in `workload_stepup_grants`.
- **Mode B (`ui.enabled: false`):** Upstream `ops-cockpit` BFF sends mTLS/loopback request with detached `Ed25519` headers: `X-Synapse-BFF-Actor`, `X-Synapse-BFF-Role` (`admin`), `X-Synapse-BFF-StepUp-Method` (`totp` | `scratch_code`), `X-Synapse-BFF-Timestamp` (`±60 s` skew), `X-Synapse-BFF-Nonce` (CSPRNG `>= 128` bit, single-use `workload_bff_nonces`), `X-Synapse-BFF-Params-SHA256`, and `X-Synapse-BFF-Signature`.

*(Optional confirmation before `P11 M1`: `Ed25519` vs. `HMAC-SHA256` BFF signing algorithm, and `/api/v2/workloads/*` canonical Core path prefix.)*

### 3.3 REST & SSE Endpoint Matrix

| Method & Path | Tier / Auth | Purpose |
| :--- | :--- | :--- |
| `GET /api/v2/workloads` | T1 (`operator`/`admin`) | Hierarchical tree with `role`, `dmz_isolated`, `protected`, `image_tag_env`, `image_digest` |
| `GET /api/v2/workloads/{id}` | T1 (`operator`/`admin`) | Full descriptor incl. ZFS usage, retained rollback digest, `allowed_intents` |
| `GET /api/v2/workloads/events/stream` | T1 (SSE) | `text/event-stream` (`node.heartbeat`, `workload.updated`, `intent.updated`) |
| `GET /api/v2/workloads/{id}/logs/stream` | T1 (SSE) | Dual-stage secret-redacted log tail (`<= 500 lines/s`, explicit `dropped_lines`) |
| `POST /api/v2/workloads/step-up/totp` | T3 Standalone (`admin`) | Mints `180 s` single-use `stp_...` grant bound to intent tuple |
| `POST /api/v2/workloads/intents/dry-run` | T1–T3 (`admin`) | Side-effect-free validation (schema, allowlist, Anti-Lockout, snapshot target) |
| `POST /api/v2/workloads/intents` | T2 (`admin`) / T3 (`admin` + Step-Up or BFF) | Requires `Idempotency-Key`; returns `202 Accepted` + `intent_id` |
| `GET /api/v2/workloads/intents/{intent_id}` | T1 (`operator`/`admin`) | Status (`pending`/`snapshotting`/`executing`/`probing`/`succeeded`/`rolled_back`/`failed`) |

---

## 4. Draft 2020-12 JSON Schemas

### 4.1 `WorkloadDescriptor`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "WorkloadDescriptor",
  "type": "object",
  "additionalProperties": false,
  "required": [
    "workload_id", "node_id", "provider", "kind", "role", "name", "status",
    "dmz_isolated", "protected", "allowed_intents", "telemetry", "updated_at"
  ],
  "properties": {
    "workload_id": { "type": "string", "pattern": "^[a-z0-9][a-z0-9._:/-]{1,127}$" },
    "parent_workload_id": { "type": ["string", "null"] },
    "node_id": { "type": "string", "pattern": "^[a-z0-9][a-z0-9-]{1,63}$" },
    "provider": { "type": "string", "enum": ["proxmox", "docker_compose", "systemd", "kubernetes"] },
    "kind": { "type": "string", "enum": ["lxc", "compose_service", "systemd_unit", "systemd_user_unit", "k8s_deployment"] },
    "role": { "type": "string", "enum": ["edge", "hypervisor", "app", "dmz", "data", "pbs"] },
    "name": { "type": "string", "minLength": 1, "maxLength": 128 },
    "status": { "type": "string", "enum": ["running", "stopped", "degraded", "failed", "unknown"] },
    "dmz_isolated": { "type": "boolean" },
    "protected": { "type": "boolean" },
    "anti_lockout_reason": { "type": ["string", "null"], "maxLength": 160 },
    "image_tag_env": { "type": ["string", "null"], "pattern": "^[A-Z][A-Z0-9_]{1,63}$" },
    "image_tag": { "type": ["string", "null"], "maxLength": 255 },
    "image_digest": { "type": ["string", "null"], "pattern": "^sha256:[0-9a-f]{64}$" },
    "previous_digest_retained": { "type": ["string", "null"], "pattern": "^sha256:[0-9a-f]{64}$" },
    "restart_count": { "type": "integer", "minimum": 0 },
    "zfs_datasets": { "type": "array", "items": { "type": "string", "maxLength": 128 } },
    "allowed_intents": {
      "type": "array",
      "items": {
        "type": "string",
        "enum": [
          "probe.run", "systemd.restart", "compose.restart", "compose.rolling_deploy",
          "compose.digest_rollback", "lxc.start", "lxc.stop", "lxc.reboot", "lxc.config_update"
        ]
      }
    },
    "telemetry": {
      "type": "object",
      "additionalProperties": false,
      "required": ["cpu_percent", "ram_used_bytes", "ram_limit_bytes"],
      "properties": {
        "cpu_percent": { "type": "number", "minimum": 0 },
        "ram_used_bytes": { "type": "integer", "minimum": 0 },
        "ram_limit_bytes": { "type": "integer", "minimum": 0 },
        "zfs_used_bytes": { "type": ["integer", "null"], "minimum": 0 },
        "zfs_quota_bytes": { "type": ["integer", "null"], "minimum": 0 }
      }
    },
    "updated_at": { "type": "string", "format": "date-time" }
  }
}
```

### 4.2 `TypedIntentRequest`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "TypedIntentRequest",
  "type": "object",
  "additionalProperties": false,
  "required": ["schema_version", "idempotency_key", "action", "target_id", "params", "reason"],
  "properties": {
    "schema_version": { "const": "workload-intent.v1" },
    "idempotency_key": { "type": "string", "pattern": "^[A-Za-z0-9_-]{16,64}$" },
    "target_id": { "type": "string", "pattern": "^[a-z0-9][a-z0-9._:/-]{1,127}$" },
    "reason": { "type": "string", "minLength": 5, "maxLength": 240 },
    "step_up_token": { "type": "string", "pattern": "^stp_[A-Za-z0-9_-]{32,128}$" },
    "action": {
      "type": "string",
      "enum": [
        "probe.run", "systemd.restart", "compose.restart", "compose.rolling_deploy",
        "compose.digest_rollback", "lxc.start", "lxc.stop", "lxc.reboot", "lxc.config_update"
      ]
    },
    "params": { "type": "object" }
  },
  "allOf": [
    {
      "if": { "properties": { "action": { "const": "compose.rolling_deploy" } } },
      "then": {
        "properties": {
          "params": {
            "type": "object",
            "additionalProperties": false,
            "required": ["image_tag_env", "image_tag", "expected_digest", "canary_profile"],
            "properties": {
              "image_tag_env": { "type": "string", "pattern": "^[A-Z][A-Z0-9_]{1,63}$" },
              "image_tag": { "type": "string", "pattern": "^sha-[0-9a-f]{7,40}$" },
              "expected_digest": { "type": "string", "pattern": "^sha256:[0-9a-f]{64}$" },
              "canary_profile": { "type": "string", "pattern": "^[a-z0-9][a-z0-9-]{1,48}$" },
              "snapshot_mode": { "const": "zfs_direct" },
              "auto_rollback": { "type": "boolean", "default": true }
            }
          }
        }
      }
    },
    {
      "if": { "properties": { "action": { "const": "compose.digest_rollback" } } },
      "then": {
        "properties": {
          "params": {
            "type": "object",
            "additionalProperties": false,
            "required": ["target_digest", "canary_profile"],
            "properties": {
              "target_digest": { "type": "string", "pattern": "^sha256:[0-9a-f]{64}$" },
              "canary_profile": { "type": "string", "pattern": "^[a-z0-9][a-z0-9-]{1,48}$" },
              "snapshot_mode": { "const": "zfs_direct" }
            }
          }
        }
      }
    },
    {
      "if": { "properties": { "action": { "enum": ["lxc.start", "lxc.stop", "lxc.reboot"] } } },
      "then": {
        "properties": {
          "params": {
            "type": "object",
            "additionalProperties": false,
            "properties": {
              "timeout_s": { "type": "integer", "minimum": 10, "maximum": 180 },
              "snapshot_mode": { "type": "string", "enum": ["zfs_direct"], "default": "zfs_direct" },
              "skip_snapshot": { "const": false }
            }
          }
        }
      }
    },
    {
      "if": { "properties": { "action": { "const": "lxc.config_update" } } },
      "then": {
        "properties": {
          "params": {
            "type": "object",
            "additionalProperties": false,
            "required": ["snapshot_mode", "changes"],
            "properties": {
              "snapshot_mode": { "const": "pve_config" },
              "changes": { "type": "object" }
            }
          }
        }
      }
    }
  ]
}
```

---

## 5. Dual-Stage Log Redaction, Anti-Lockout Floor & Milestones (`M1`–`M6`)

- **Stage 1 (`agents/axon`, pre-transit):** UTF-8 cleanup, ANSI CSI/OSC/DCS stripping, control-char removal, `8 KiB` line cap, and compiled regex masking (`[REDACTED_SECRET]`) for PEM blocks, `Bearer`/`Cookie`, `PVEAPIToken`, PG/Redis/MinIO URIs, JWTs, `syn_*`/`ghp_*`/`github_pat_*`/`sk-*`, 44-char WireGuard keys, and `password=/secret=/token=/api_key=`.
- **Stage 2 (`modules/workloads` via `internal/workloadsvc`, pre-SSE):** Longest-first exact Vault secret dictionary scrub (`len >= 6`, reusing `modules/logs/scrub.go` semantics) plus `<= 500 lines/s` rate cap emitting explicit `dropped_lines`.
- **Compiled-In Zero-Magic-VMID Anti-Lockout (`internal/lockout/denylist.go`):** Enforced identically on Core and Agent; blocks `wg*`, `ssh`/`sshd`, `nftables*`, `netbird-traefik*`, `netbird-server*`, `corosync*`, `pve-cluster*`/`pvedaemon*`/`pveproxy*`, `proxmox-backup*`, `synapse*`/`axon*`, and any dynamically discovered `role: pbs` guest (zero hardcoded VMIDs). Runtime YAML `protected_targets` is union-only (`403 ERR_ANTI_LOCKOUT_VIOLATION`).

| Milestone | Scope & Key Packages | Definition of Done (DoD) & Automated Security Tests |
| :--- | :--- | :--- |
| **`M1`** | `--headless` (`ui.enabled: false`), additive `proto/tunnel.proto` (`6`, `7`), `agents/axon` local capability gates (`workload_streams.go` alongside `483`-line `tunnel.go`), `modules/workloads` skeleton + SQLite migration | Default standalone `ui/` unchanged; `--headless` returns `404` on `/`; `axon` starts with `PtyMgr == nil` & `FsEngine == nil`; `>= 90%` `-race`; `< 25 MB` idle RSS. Test: hub requesting `PTY`/`RPC_FS` rejected locally (`ERR_CAPABILITY_DISABLED`); `differential-review` green. |
| **`M2`** | Read-only `ProxmoxProvider` (`:8006` pinned CA + `/sbin/zfs list` + `role: pbs` auto-discovery), `DockerComposeProvider` (`lxc-attach --clear-env` + Unix socket), `SystemdProvider` (system & user scope), `GET /api/v2/workloads*` | Full fleet tree with `role`, `dmz_isolated`, `protected`, `image_tag_env`, `image_digest`, ZFS quotas; `< 30 MB` RSS under 10s polling. Test: zero `/bin/sh`/`bash`, `--clear-env` always set, zero `InsecureSkipVerify`, `> 2 MiB` truncated, `role: pbs` auto-tagged. |
| **`M3`** | Dual-stage redacted log tailing (`axon` Stage 1 + `modules/workloads` Stage 2 Vault scrub), SSE `/logs/stream` & `/events/stream` | Clean SSE reconnect (`Last-Event-ID`), zero goroutine leaks, `< 35 MB` RSS under burst. Test: `>= 30`-fixture secret corpus (incl. ANSI-split & exact Vault secrets) yields `0` leaks on wire & SSE; fuzz `ScrubLine`. |
| **`M4`** | Tier-2 `probe.run`, `systemd.restart`, `compose.restart`, `Idempotency-Key` dedup, dual-layer zero-magic-VMID `internal/lockout/denylist.go` | Allowlisted restarts audited + streamed; replayed idempotency keys deduplicate. Test: exhaustive deny-list across core units + dynamic `role: pbs` rejected at both Core and Agent; additive-only YAML enforced. |
| **`M5`** | Dual-mode Tier-3 (`Vault TOTP` + `Ed25519` BFF assertions), direct `/sbin/zfs snapshot` (`max 5 / 72h`), `pve_config` snapshot for LXC config updates, per-stack `image_tag_env` rolling deploy, `sha256` digest check & `--pull never` rollback | End-to-end deploy creates ZFS snapshot with zero `[pve:pending]` drift; failed canary rolls back automatically. Test: expired/reused/swapped grants rejected (`403`); `5/300s` TOTP lockout; snapshot failure aborts fail-closed; `:latest` rejected; `role: pbs` blocked even with valid Tier-3 grant. |
| **`M6`** | Strictly-scoped MCP workload adapter (read + Tier-2 only), red-team suite, `24 h` `< 40 MB` RSS soak, clean-room rollout runbook | Red-team suite 100% green; runbook validated in local lab. Test: MCP `tools/list` exposes zero PTY/FS/Tier-3 tools; `chattr +i` tamper detection, TLS downgrade rejection, zero DMZ egress verified. |
