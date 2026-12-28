# 🔐 02 — mTLS 1.3 Tunnel, PKI & Axon Muscle Agent

This document specifies the security and communication architecture between the **Synapse Core Gateway** (`apps/core-gateway`) and **Axon Muscle Nodes** (`agents/axon`).

---

## 1. Zero-Trust Enrollment & ECDSA P-256 PKI (`internal/gateway/pki`)

Synapse does not use static shared passwords for server connectivity. Instead, it enforces a dedicated **Mutual TLS 1.3 (mTLS) Public Key Infrastructure**:

1. **Core Root CA Initialization:**
   - On first startup, `core-gateway` generates a self-signed **ECDSA P-256 Root CA certificate** (`ca.crt` & `ca.key`, mode `0600`) inside `<SYNAPSE_DATA_DIR>/pki/`.
2. **One-Time CSR Join Token (`syn_join_...`):**
   - An operator or MCP client requests a short-lived one-time token (default: `30`-minute TTL) via `POST /api/v1/tokens` on the `SYNAPSE_INTERNAL_TOKEN`-authenticated control plane (`127.0.0.1:8082`), via `/api/v2/tokens`, or via `synapse_create_join_token` / `core_manage_cluster_nodes`, bound to a specific autonomy tier (`TIER_1`–`TIER_3`).
3. **Local Key Generation & Verified CSR Exchange:**
   - The Muscle server generates its private key pair (`node.key`, mode `0600`) **exclusively locally** on the target host.
   - Via `POST /api/v1/bootstrap/csr` on the public enrollment listener (`:8081`), `axon` sends only a **Certificate Signing Request (CSR)** together with the one-time token (`SYNAPSE_JOIN_TOKEN`).
   - On `https://` bootstrap URLs (`R18`, `agents/axon/internal/tunnel/{tls_verify,tls_verify_pin}.go`), `axon` verifies the Core endpoint with TLS 1.2+, `Proxy: nil`, disabled redirects, and `x509.SystemCertPool()` WebPKI roots, plus optional `--ca-file` (`SYNAPSE_CA_FILE`, regular non-symlink PEM `<= 2 MiB`) and constant-time `--ca-sha256` (`SYNAPSE_CA_SHA256`, validating both the TLS peer chain and returned `CACertPEM` with self-signature checks when issuer equals subject and `BasicConstraintsValid && IsCA` enforcement on both single- and multi-certificate `CACertPEM` bundles; `extractVerifiedPinnedCert` enforces `IsCA` before sending any HTTP request; combining both enforces intersection `AND` validation, and zero production `InsecureSkipVerify: true` remains). Unpinned plain `http://` is accepted by `validateBootstrapURL` when neither `--ca-file` nor `--ca-sha256` is set and is intended strictly for loopback tests and isolated container labs (no host restriction is enforced in code).
   - `SignNodeCSR` (`internal/gateway/pki/pki.go`) validates the join token (existence, unused, unexpired) and tier lock inside `a.mu` (`ErrTierMismatch` mapped to HTTP `403 Forbidden` in both `apps/core-gateway/enrollment_mux.go` with generic `401` on non-active/invalid tokens and `413` above `1 MiB`, and `internal/gatewayembed/enroll_mux.go` which delegates `req` directly to `SignNodeCSR` under `tokenMu` after `preValidateCSRPEM` checks PEM type, zero trailing bytes, key strength, signature, and `pki.ValidateClientCSRDNSNames`), validates CSR PEM/DER/key strength/signature/DNS SANs (`ValidateClientCSRDNSNames`: `<= 8` entries, `1..253` ASCII `[A-Za-z0-9._-]` bytes, non-empty labels without leading hyphens, no `*` wildcards, no `.`/`..` empty labels, case-insensitive rejection of `synapse-core-gateway` and `core-gateway`, while allowing OS hostnames and `localhost`) and signs outside `a.mu`, then re-acquires `a.mu` to re-verify and atomically mark `entry.Used = true` (no pre-signing reservation or rollback). `ListTokens()` returns shallow copies. Both initial enrollment (`identity.go`) and automatic renewal (`RotateTargetCertificate` in `diagnostics.go`, verifying cert/key match with atomic `0600` temp-file writes, symlink refusal, and key rollback on rename failure) write `node.crt` and `node.key` with mode `0600`.
   - **Legacy Filename Compatibility:** Existing `config.json` files and `agents/axon/internal/updater` tests referencing custom `client.crt` / `client.key` paths continue to be preserved by `LoadIdentity` and the A/B updater.
4. **Real-Time Certificate Revocation (`CRL.json`) & Auto-Rotation (`StreamTypeCertRenew`):**
   - Revoked certificate serial numbers are persisted atomically to `CRL.json` (`internal/gateway/pki/crl.go`: regular-file/symlink pre-check across both paths, same-directory temp file `0600`, `Sync()`, `Close()`, `os.Rename`, best-effort parent-dir `fsync`, and merging `loadCRL()` capped at `8 MiB`) via `RevokeCertSerial` / `RevokeNode` (in-memory revocation remains active on disk write failure) and checked during every TLS 1.3 handshake (`VerifyPeerCertificate`), with instant eviction of active Yamux sessions (`EvictNode`). `RenewClientCert` (`internal/gateway/pki/pki.go`) validates every renewal CSR through `validateCSRAndKey` (PEM type, zero trailing bytes, ECDSA `>= 256` / Ed25519 / RSA `2048..4096`, signature, and `ValidateClientCSRDNSNames`).
   - On tunnel connect (`connectAndServeTarget` in `tunnel.go`), `certRotationLoopForTarget` (`agents/axon/internal/tunnel/cert_renew.go`) performs an immediate expiry check and then repeats every `DefaultCertCheckInterval` (`12` hours) until `ctx.Done()` or `session.CloseChan()` (`connectAndServeTarget` waits for it via `sync.WaitGroup`). When certificate expiry is `<= 30` days away (`DefaultCertRenewWindow`), `axon` requests renewal over `StreamTypeCertRenew` (`node.crt` and `node.key` written with mode `0600`), logging explicit warnings via `log.Printf` whenever `NeedsCertRotation` or `RotateTargetCertificate` returns an error.
   - `axon debug` / `axon doctor` (`RunDiagnostics` in `agents/axon/internal/tunnel/diagnostics.go`) probes `/healthz` with a per-target TLS 1.2+ HTTP client (`ca.crt` plus system roots) and always verifies mTLS 1.3 reachability directly via `buildTLSConfigForTarget` (reusing `ReadRegularCAFile`, no `/api/v1/nodes` probe on `:8081`).

---

## 2. Multiplexed Yamux Tunnel Over TLS 1.3 (`:8443`)

Once `axon` holds `ca.crt`, `node.crt`, and `node.key` (mode `0600`), the agent establishes a persistent outbound TCP connection to the Core Gateway tunnel port (`:8443`):

- **Strict TLS 1.3 Configuration:** `MinVersion: tls.VersionTLS13`, `ClientAuth: tls.RequireAndVerifyClientCert`, pinned ECDHE curves (`tls.X25519`, `tls.CurveP256`).
- **Stream Multiplexing (`hashicorp/yamux`):** Over this single outbound TCP connection, the Core Gateway opens concurrent, isolated virtual streams to the Muscle node on demand (control endpoints served exclusively on the authenticated internal control listener `127.0.0.1:8082`):
  - **Heartbeat & Telemetry Stream:** Reports CPU, RAM, and disk utilization, OS architecture, network IPs, procfs/socket `AnomalyAlerts`, and live status of registered services every 5 seconds (stored in a 60-sample ring buffer in the Gateway hub).
  - **PTY Execution Streams (`/api/v1/rpc/pty`):** Executes shell commands inside persistent (`default-<project>`) or ephemeral one-shot PTY sessions with optional `ulimit` resource quotas.
  - **Filesystem RPC Streams (`/api/v1/rpc/fs`):** Atomic file operations (`read_file`, `write_file`, `list_dir`, `stat`, `delete`, `apply_unified_diff`) with automatic pre-write snapshots.
  - **Live-Preview Reverse-Proxy Streams (`/preview/<project>/<node>/<port>`):** Tunnels HTTP/WebSocket traffic from the browser cockpit directly to `127.0.0.1:<port>` on the Muscle server without opening public firewall ports.

---

## 3. Ephemeral PTY Garbage Collection (`pty_discovery.go`)

To ensure automated background probes, health checks, and one-shot deployments never leave orphaned shell processes (`bash`/`sh`) on the Muscle server, `IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go` classifies temporary sessions by prefix (`ephemeralPrefixes`, 21 exact entries):

- **Automatically Reaped One-Shot Prefixes:**
  - `offsite-bkp-`, `offsite-restore-`, `chaos-resilience-`, `cron-runner-` (offsite backups, chaos drills & cron jobs)
  - `service-logs-`, `probe-`, `security-radar-`, `db-explorer-`, `deep-search-`, `link-probe-` (logs, probes, security radar & forensic search)
  - `checkpoint-`, `ota-`, `gitops-`, `blueprint-`, `self-heal-` (checkpoints, OTA updates, GitOps, blueprints & self-healing)
  - `hot-reload-`, `fw-`, `svc-cleanup-`, `sys-update-`, `mesh-`, `custom-svc-` (hot-reload, firewall sync, teardown, system updates & service mesh)
- **Persistent Operator Sessions:**
  - Sessions such as `default-<project_id>` or interactive WebUI terminals persist across individual commands so working directories (`cd`) and environment variables are preserved.

---

## 4. Deterministic Self-Lockout Guard (`agents/axon/internal/guard`)

Even in `TIER_1_UNLEASHED` mode, `axon` deterministically validates every command before execution to prevent self-sabotage (returning `"Self-Lockout Guardrail: ..."` messages):

1. **Process & Service Self-Protection:** Blocks `kill` targeting the `axon` PID, `pkill` targeting `axon` (including flag variants), `killall axon`, and `systemctl stop/disable/mask/kill` targeting `axon`, `ssh`, or `sshd` (including flag-reordered invocations).
2. **Firewall Anti-Lockout:** Blocks specific lockout patterns across `ufw` (deny/reject outgoing or port 22/ssh), `iptables` (`-P OUTPUT DROP`, `-F`, `-i lo -j DROP/REJECT`), `nft` (`nft ... flush ruleset` and piped `flush ruleset | nft`), `deny`/`drop`/`reject` rules targeting `CorePort`, `CoreHost`, or port 22, plus `ifconfig`/`ip link set ... down` (including flags and `ip l set`) targeting loopback and common NIC/VPN interfaces (`lo`, `eth0`, `ens*`, `enp*s*`, `wg*`, `tailscale*`, `netbird*`, `wt*`). Regex guardrails act as defense-in-depth, not a hard sandbox.
3. **Destructive Root & Block-Device Protection:** Blocks destructive filesystem commands targeting the root filesystem (`rm -rf /`, `rm -rf /*`, `--no-preserve-root`) and command-position block-device formatting (`mkfs`, `mkfs.*`, `mke2fs`).
