# Security Policy

## Supported Versions

Currently supported versions of **Synapse** receiving security updates:

| Version | Supported |
| :--- | :--- |
| `2.5.x` (Current — CRL Session Eviction, Signed Topology Bundles, DAG Playbooks, Procfs Anomaly Guard & OpenMetrics) | ✅ Yes |
| `2.4.x` (Zero-Trust Security, Hash-Chained Audit & Standalone MCP) | ✅ Yes |
| `2.3.x` (Lexicon-Everywhere & 42-Tool MCP Safety Annotations) | ✅ Yes |
| `2.2.x` (Full-Stack DevOps Workbench, Pre-Flight Checkpoints & OTA) | ✅ Yes |
| `2.1.x` (Model Context Protocol Server & Multi-Distro Support) | ✅ Yes |
| `2.0.x` (Enterprise Modular Architecture) | ✅ Yes |
| `< 2.0.0` | ❌ No |

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues, discussions, or pull requests.

Instead, please report them privately via:
- **GitHub Private Vulnerability Reporting:** Open **Security -> Report a vulnerability** ([`https://github.com/SolidStateNetwork/Synapse/security/advisories/new`](https://github.com/SolidStateNetwork/Synapse/security/advisories/new)) in this repository.

Please include:
1. Type of issue (e.g., Autonomy Tier bypass, mTLS handshake issue, secret redaction bypass, SSRF, or command injection).
2. Full paths of the source file(s) related to the manifestation of the issue (`cmd/synapse`, `internal/*`, `modules/*`, `ui/`, `apps/core-gateway`, `apps/core-web`, `agents/axon`, or `packages/mcp-server`).
3. Step-by-step instructions to reproduce the issue.

We will acknowledge receipt of your vulnerability report within **48 hours** and strive to release a verified patch within **7 days**.

## Built-In Security Architecture

Synapse (`v2.5.1`) enforces a defense-in-depth security model that **never relies solely on LLM system prompts**:

1. **Zero-Inbound Muscle Architecture:** Muscle nodes (`axon`) initiate outbound **TLS 1.3 mTLS** connections with pinned ECDHE curves (`X25519` / `P-256`) and automatic X.509 certificate rotation (`StreamTypeCertRenew` on connect and every `12` hours via `certRotationLoopForTarget` in `agents/axon/internal/tunnel/cert_renew.go` when `<= 30` days remain, logging explicit warnings on check/rotation errors, validating cert/key match, and writing renewed `node.crt` and `node.key` with mode `0600`) to the Core Gateway (`:8443`) using ECDSA P-256 certificates, single-use TTL-bound Join Tokens, and atomic `0600` `CRL.json` revocation (`Sync`, `Close`, `os.Rename`, regular-file/symlink refusal).
2. **Hard Autonomy Tiers (`TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL`, `TIER_3_SUPERVISED`):** Enforced both in the Core Orchestrator Interceptor and inside the Axon Go binary (`internal/fs/fs.go` with longest-existing-ancestor `filepath.EvalSymlinks` + broken-symlink target validation).
3. **Self-Lockout & Optional Command Allowlist Guardrail:** `agents/axon/internal/guard/guard.go` blocks commands that would stop `axon.service`, kill the agent's own PID (or `pkill ... axon`), sever outbound Core/SSH/loopback connectivity (including flag-reordered or piped `nft` `flush ruleset`, `ip [flags] l[i[nk]] set ... lo ... down`, and `ifconfig ... lo ... down`), format block devices (`mkfs` / `mkfs.*` / `mke2fs` at command position), or violate a node's deterministic `allowed_commands` allowlist.
4. **Encrypted Secrets (`PBKDF2-SHA256` + `AES-256-GCM`) & Automatic Redaction:** Secrets are stored encrypted at rest in `Secrets.enc` using `PBKDF2-SHA256` (`100,000` iterations + random 16-byte salt) and automatically scrubbed from all PTY outputs (`[REDACTED_SECRET:KEY]`) before reaching LLM context windows or UI logs.
5. **3-Tier Scoped MCP API Keys, HMAC Request Signing & Hash-Chained Audit Log:** External MCP clients authenticate via `SHA-256` hashed `syn_mcp_...` tokens with strict `read` / `execute` / `admin` scope separation, per-key sliding-window rate limits, optional `HMAC-SHA256` request signing (`X-Synapse-Signature` / `X-Synapse-Timestamp` 300s replay guard), and a tamper-evident SHA-256 hash chain in `Audit.jsonl`.

## Authentication & Control-Plane Isolation (`v2.5.1`)

Starting with `v2.5.1` (`P1c`), no Synapse instance with default settings allows shell, file, join-token, or node access without authentication:

1. **Default-On WebUI Authentication & First-Start Setup Flow (`apps/core-web`):**
   - Authentication is permanently enabled (`enabled: true`) and cannot be disabled via `POST /api/auth`.
   - **First Start:** When no administrator password exists in `.synapse-auth.json`, `core-web` generates a single-use setup token (`syn_setup_...`), writes it exclusively (`0600`) to `<SYNAPSE_DATA_DIR>/.synapse-setup.token`, and logs it to stdout (`[synapse-auth] Initial admin setup required. One-time setup token: ...`).
   - Completing setup in the WebUI (or via `POST /api/auth` with `action: "setup"`, `setup_token`, and an `admin_password` of at least `8` characters) verifies and deletes `.synapse-setup.token` in constant time and issues an `HttpOnly; SameSite=Strict` `synapse_session` cookie (`Secure` automatically over HTTPS).
   - Sessions expire after **`12` hours** by default (`SYNAPSE_SESSION_TTL_HOURS`, bounded to `1..168` hours) and are validated with constant-time comparison (`crypto.timingSafeEqual`). Subsequent `POST /api/auth` `configure` requests require an active `admin` session.
2. **Central `/api/*` Middleware & Closed Debug/Metrics Defaults:**
   - Next.js `src/middleware.ts` enforces session authentication across every `/api/*` endpoint except `/api/health` and `/api/auth` (`GET` status + `POST` `login`/`unlock`/`logout`/`setup`). Read-only `operator` sessions are restricted to `GET`/`HEAD` requests.
   - `/api/mcp` requires either a scoped `Bearer syn_mcp_...` API key or an active WebUI session (with `body.internal_ui_test` removed). `/api/playbooks/webhook` verifies `HMAC-SHA256` exclusively against the server-side `SYNAPSE_WEBHOOK_SECRET` (or an active `admin` session), ignoring any secret supplied in the request body.
   - `/api/debug` returns `404` unless **both** a valid `admin` session **and** `SYNAPSE_DEBUG=1` are present.
   - `/api/metrics`, `:8081/metrics`, and `/api/v1/metrics` default to disabled (`404`) when `SYNAPSE_METRICS_TOKEN` is unset, and verify configured tokens in constant time (standalone `core-gateway` accepts `X-Synapse-Metrics-Token`, `Authorization: Bearer`, or `?token=`; embedded `gatewayembed` accepts headers only and rejects `?token=` with HTTP `401`).
3. **Split Enrollment (`:8081`) vs. Internal Control/RPC Plane (`127.0.0.1:8082` + `SYNAPSE_INTERNAL_TOKEN`):**
   - **Public Enrollment Listener (`SYNAPSE_ENROLL_HTTP_ADDR`, default `:8081`):** Standalone `core-gateway` exposes **only** `/healthz`, `/install.sh`, `/dl/axon-linux-{amd64,arm64}`, `/api/v1/bootstrap/csr` (single-use join token), and token-gated `/metrics`; embedded `gatewayembed` serves only `/healthz`, `/api/v1/bootstrap/csr`, and header-only `/metrics` (returning `404` on `/install.sh` and `/dl/*`). All Control/RPC routes return `404` on `:8081`, and `Access-Control-Allow-Origin: *` is omitted.
   - **Internal Control/RPC Listener (`SYNAPSE_GATEWAY_HTTP_ADDR`, default `127.0.0.1:8082`):** Serves `/api/v1/tokens`, `/api/v1/nodes`, `/api/v1/nodes/health-targets`, `/api/v1/nodes/revoke`, `/api/v1/crl`, `/api/v1/rpc/fs`, `/api/v1/rpc/pty`, `/api/v1/pty/stream`, `/api/v1/debug`, and `/preview/*`. Every route requires `SYNAPSE_INTERNAL_TOKEN` (`>= 32` characters, or the shared `0600` `<SYNAPSE_DATA_DIR>/.synapse-internal.token` file auto-generated on startup), verified via constant-time SHA-256 comparison. Browser terminals and service previews route same-origin through authenticated `/api/pty/stream` and `/api/preview/*`.
   - In `docker-compose.yml`, port `8081` (enrollment) and `8443` (mTLS tunnel) are published while `core-gateway:8082` stays exclusively on the `internal: true` `synapse_internal` Docker network.
4. **Upgrade Notice for Existing Instances (`<= v2.5.0` -> `v2.5.1`):**
   - **Instances without an Admin password:** Enter First-Start Setup mode immediately after upgrading; read the one-time setup token from `docker compose logs core-web` (or `<SYNAPSE_DATA_DIR>/.synapse-setup.token`) to set an Admin password.
   - **Instances with an existing Admin password:** Automatically enforce `enabled: true` on startup; legacy sessions without an `expires_at` timestamp are invalidated and require signing in again.
   - **Custom Deployments & Reverse Proxies:** Ensure `core-web` and `core-gateway` share `/var/lib/synapse` (for `.synapse-internal.token`) or set an explicit `SYNAPSE_INTERNAL_TOKEN` (`>= 32` chars) on both services, point `CORE_GATEWAY_URL` to `http://127.0.0.1:8082` (or `http://core-gateway:8082` on an internal Docker network), and forward external TLS traffic only to `:3000` (WebUI) and `:8081` (node enrollment), never to `:8082`.
5. **Non-Root Container Runtime (`UID/GID 10001`, `R22`) & Volume Migration Notice:**
   - All four container images (`apps/core-gateway/Dockerfile`, `apps/core-web/Dockerfile`, `containers/core/Dockerfile`, and `containers/muscle/Dockerfile`) run as dedicated unprivileged system users (`UID/GID 10001`, `/sbin/nologin`, avoiding UID `1000` in `node:22-alpine`): `synapse:synapse` for Core images and `axon:axon` for the Muscle image.
   - Writable data, config, and cache directories are provisioned with mode `0700` owned by `10001:10001` before `VOLUME`, while binaries and `/app/.next` receive explicit `0755` `root:root` (subdirectories under `/app/.next` retain copied builder permissions).
   - Fresh named Docker volumes (`synapse_vault` in `docker-compose.yml`, `synapse_lab_*` in `containers/docker-compose.yml`) inherit `10001:10001` ownership automatically. Pre-`[BB-140]` `root`-owned volumes or custom host bind mounts require `chown -R 10001:10001` before starting upgraded containers.
6. **Optional Reverse-SSH Host-Key Pinning (`SYNAPSE_SSH_KNOWN_HOSTS`, `R20`):**
   - Disabled by default unless `SYNAPSE_SSH_REVERSE_HOST` is explicitly configured (with `SYNAPSE_REMOTE_TUNNEL_PORT` defaulting to `9443` on Unix/`8443` on Windows in Go and `9443` in Bash, and `SYNAPSE_REMOTE_HTTP_PORT` defaulting to `9081` on Unix/`8081` on Windows in Go and `9081` in Bash).
   - Both `apps/core-gateway/installer_and_tunnel.go` and `scripts/ensure-core-ha.sh` enforce `-o StrictHostKeyChecking=yes -o UserKnownHostsFile=<path> -o GlobalKnownHostsFile=/dev/null -o UpdateHostKeys=no -o VerifyHostKeyDNS=no -o BatchMode=yes` (plus `-o IdentitiesOnly=yes` in Go) and `--` before `remoteHost`.
   - Both fail closed when `SYNAPSE_SSH_KNOWN_HOSTS` (default `<SYNAPSE_DATA_DIR>/ssh_known_hosts`) is missing, empty, comment-only, a symlink, non-regular, or larger than `4 MiB`, reject unsafe path/host characters and invalid ports (`1..65535`), verify `ssh_known_hosts` via post-open `os.SameFile` before closing the fd in Go, and validate non-empty `SYNAPSE_SSH_KEY_PATH` via `validateSSHReverseHost` + `os.Lstat` (empty value falls back to `~/.ssh/*`).

## Master Key Management

Starting with slice `P1b`, Synapse removes all hardcoded fallback and placeholder vault master keys and enforces fail-closed decryption:

1. **Key Resolution Order (Lazy on First Vault Access):**
   - **Environment Override (`SYNAPSE_MASTER_KEY`):** When `SYNAPSE_MASTER_KEY` is non-empty, Synapse validates that it is at least **`32` characters** long and does **not** match any publicly known former default value. Invalid or default values are rejected immediately before reading or writing `Secrets.enc`.
   - **Automatic Key File (`.synapse-master.key`):** When `SYNAPSE_MASTER_KEY` is unset or empty, Synapse resolves `<SYNAPSE_DATA_DIR>/.synapse-master.key` (or `<dirname(SYNAPSE_VAULT_DIR)>/.synapse-master.key`, which maps to `/var/lib/synapse/.synapse-master.key` in Docker Compose). If the file does not exist yet, Synapse generates `48` cryptographically random bytes (`base64url`-encoded) and creates the file exclusively (`O_CREAT | O_EXCL`) with POSIX mode `0600`.
   - **Windows / NTFS Note:** POSIX `0600` file mode bits are not enforced by NTFS; on Windows workstations, protect the data directory via user-profile isolation and NTFS ACLs, or supply `SYNAPSE_MASTER_KEY` via a restricted service environment.
2. **Rejected Public Default Strings:**
   The following four legacy defaults and template placeholders are permanently blocked:
   - `synapse-production-aes-256-gcm-master-key`
   - `synapse-local-aes-256-gcm-master-key`
   - `synapse-default-aes-256-gcm-master-secret-key-2026`
   - `change-me-in-production-aes-256-gcm-master-key`
3. **Strict Decryption & Automatic Lossless Migration:**
   - Decryption failures (`VaultKeyMismatchError`) never return `{}` on write or read paths, preventing accidental overwrite of `Secrets.enc` when the wrong key is active.
   - When an existing `Secrets.enc` cannot be decrypted with the active key, Synapse automatically checks `SYNAPSE_OLD_MASTER_KEY` (optional, comma-separated) followed by the four legacy defaults above (supporting both `PBKDF2-SHA256` and legacy `SHA-256` envelopes).
   - On a match, Synapse creates an exclusive `0600` backup `Secrets.enc.pre-rekey-<UTC yyyymmddThhmmssZ>.bak` (aborting without modification if the backup cannot be written), re-encrypts `Secrets.enc` with the active master key, verifies a full decrypt round-trip, and appends an audit record (`vault re-keyed from a legacy/default master key`).
   - **Rotating from `.synapse-master.key` to `SYNAPSE_MASTER_KEY` (or Rotating Custom Keys):** Set `SYNAPSE_MASTER_KEY=<new-random-key>` and `SYNAPSE_OLD_MASTER_KEY=<previous-key-or-file-contents>` for one startup cycle, verify your secrets in the Brain Vault, and then unset `SYNAPSE_OLD_MASTER_KEY`.
4. **Backup Guidance:**
   - Always back up `.synapse-master.key` (or your external `SYNAPSE_MASTER_KEY`) together with your `/var/lib/synapse` project directories; without the master key, `Secrets.enc` and encrypted offsite backups cannot be recovered.
   - Remove `Secrets.enc.pre-rekey-*.bak` files manually once you have verified the migrated vault, as those backups remain encrypted under the previous key.

## Installer & Node Enrollment Security

1. **HTTPS Requirement & Fail-Closed SHA-256 Verification (`scripts/install-axon.sh` & `/install.sh`):**
   - `require_secure_url` enforces `https://` for all remote Core URLs (allowing plain `http://` only for loopback `127.0.0.1` / `localhost` / `[::1]` or when `SYNAPSE_ALLOW_INSECURE_HTTP=1` is explicitly set with a warning on isolated LAN/lab networks). Until built-in HTTPS/ACME ships in `P2`, deploy a TLS-terminating reverse proxy in front of Core Gateway (`:8081`) and Core Web (`:3000`).
   - `verify_sha256` is strictly fail-closed: it requires an exact 64-character hexadecimal SHA-256 digest (from `?sha256=1` over TLS or from `SHA256SUMS.txt` on the matching GitHub Release fallback) and one of `sha256sum`, `shasum -a 256`, or `openssl dgst -sha256`; any missing tool or mismatch deletes the temporary binary and aborts installation.
   - Unknown CPU architectures abort immediately instead of falling back to `amd64`. Detached cryptographic signature verification (`cosign` / `minisign`, decision `E17`) is reserved via `verify_signature()` (`TODO(P2)`).
2. **One-Time CSR Join Tokens & CSR Validation (`internal/gateway/pki/pki.go`):**
   - Join tokens (`syn_join_...`) are single-use (`SignNodeCSR` validates token existence, expiry, unused state, and tier lock inside `a.mu`, validates CSR PEM/DER/key strength/signature/DNS SANs and signs outside `a.mu`, then re-acquires `a.mu` to re-verify and atomically mark `entry.Used = true` with no pre-signing reservation or rollback; explicit `req.Tier` mismatches fail closed with `ErrTierMismatch` / HTTP `403 Forbidden` in both `apps/core-gateway/enrollment_mux.go` and `internal/gatewayembed/enroll_mux.go` with generic `401` on non-active/invalid tokens and `413` above `1 MiB` / `64 KiB`), carry a `30`-minute default TTL, and live exclusively in `core-gateway` process memory (never persisted to disk). Both `SignNodeCSR` and `RenewClientCert` invoke `validateCSRAndKey`, enforcing `CERTIFICATE REQUEST` PEM type, zero trailing bytes, ECDSA `>= 256` / Ed25519 / RSA `2048..4096`, signature validity, and `ValidateClientCSRDNSNames` (`<= 8` entries, `1..253` ASCII `[A-Za-z0-9._-]` bytes, non-empty labels without leading hyphens, no `*` wildcards, no `.`/`..` empty labels, case-insensitive rejection of `synapse-core-gateway` and `core-gateway`, while allowing OS hostnames and `localhost`; reused directly in `internal/gatewayembed/enroll_mux.go` `preValidateCSRPEM` for HTTP `400` pre-burn rejection). UI and MCP helpers generate `https://`-only enrollment commands that prompt silently (`read -r -s`) and pass `SYNAPSE_JOIN_TOKEN` via environment variable (consumed by `install-axon.sh`, `/install.sh`, and `axon join`/`switch`/`add-core`/`run`) so tokens never appear in shell history or process listings (`ps aux`).
3. **Verified CSR Bootstrap TLS 1.2+ & Constant-Time CA Pinning (`R18`, `agents/axon/internal/tunnel/{tls_verify,tls_verify_pin}.go`):**
   - Production code contains zero `InsecureSkipVerify: true` uses. `axon join`, `axon add-core`, `axon switch`, and inline `axon run` verify `https://` CSR bootstrap endpoints with `MinVersion: tls.VersionTLS12`, `Proxy: nil`, disabled redirects, `RawQuery` rejection, and `x509.SystemCertPool()` WebPKI roots by default.
   - For direct self-signed or private Core CAs, operators can supply `--ca-file <pem>` (`SYNAPSE_CA_FILE`, bounded `<= 2 MiB` non-symlink regular PEM file validated with `os.SameFile` TOCTOU checks) and/or `--ca-sha256 <64-hex>` (`SYNAPSE_CA_SHA256`, constant-time SHA-256 CA fingerprint verification over the TLS peer chain and returned `CACertPEM`, with self-signature checks when issuer equals subject and `BasicConstraintsValid && IsCA` enforcement on both `extractVerifiedPinnedCert` and single-/multi-certificate `CACertPEM` bundles in `tls_verify_pin.go`). Combining both enforces strict intersection (`AND`) validation, and setting either rejects plain `http://` bootstrap URLs (unpinned plain `http://` is accepted by `validateBootstrapURL` when neither flag is set and is intended only for loopback tests and isolated container labs).
   - `axon debug` / `axon doctor` builds per-target TLS 1.2+ HTTP clients trusting each target's regular `ca.crt` alongside system roots for `/healthz` and always verifies mTLS 1.3 reachability directly via `buildTLSConfigForTarget` (`ReadRegularCAFile`; stale `GET /api/v1/nodes` probe on `:8081` removed).
4. **Hardened Core Bootstrap (`scripts/deploy-core.sh`):**
   - Does not execute third-party `curl | sh` Docker installers, generates `SYNAPSE_MASTER_KEY` solely from `openssl rand` or `/dev/urandom`, writes `.env` under `umask 077` (`chmod 600`), and defaults `SYNAPSE_DEBUG` to `0`.

## Go Core (`cmd/synapse`) Embedded UI CSP & `module.v1` Privilege Isolation (`P2b`)

In parallel Strangler Stage 1 mode (`cmd/synapse`, default loopback `127.0.0.1:8090`), `P2b` enforces two additional browser and process security boundaries:

1. **Strict Zero-Inline Content-Security-Policy (`ADR-023`, `internal/ui`, `internal/api`):**
   - Every response from `cmd/synapse` (embedded Vite + React 19 minimal UI and `/api/v2/*` JSON routes) sets:
     `Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; font-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'`
     alongside `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, and `Permissions-Policy: camera=(), microphone=(), geolocation=()`.
   - Zero `'unsafe-inline'`, zero `'unsafe-eval'`, and zero external CDN or font URLs are permitted. The embedded UI communicates exclusively with same-origin `/api/v2/*` endpoints using `__Host-synapse_session` (`HttpOnly; Secure; SameSite=Lax; Path=/`) and `X-CSRF-Token`.
2. **`module.v1` Child-Process & Vault Subkey Isolation (`internal/modules`, `docs/contracts/module.v1.md` Section 8):**
   - Supervised modules (`synapse module <name>`, such as `modules/echo`) run as separate OS child processes communicating exclusively over `0600` local Unix domain sockets (or `127.0.0.1` loopback HTTP fallback).
   - Before spawning a module process, the Core supervisor scrubs `SYNAPSE_MASTER_KEY`, `SYNAPSE_OLD_MASTER_KEY`, `SYNAPSE_INTERNAL_TOKEN`, `SYNAPSE_WEBHOOK_SECRET`, `SYNAPSE_METRICS_TOKEN`, and `SYNAPSE_JOIN_TOKEN` from the child environment and provisions a per-spawn 256-bit `SYNAPSE_MODULE_TOKEN` verified in constant time via `X-Synapse-Module-Token`.
   - Each module's `/manifest` `rights` array is validated against Core's allowlist; cross-module rights (e.g., `echo` requesting `vault:subkey:panic`) are rejected immediately, terminating and isolating the child process and appending a hash-chained audit record. Modules granted `vault:subkey:<name>` receive **only** their own domain-separated `HKDF-SHA256` subkey (`module:<name>:<slot>`) and can never access the root master key or other Vault purposes (`auth-totp`, `auth-csrf`, `project-secrets`).

## Package Licensing Note

All repository npm package manifests (`apps/core-web/package.json`, `packages/mcp-server/package.json`, and build-time `ui/package.json`) declare `"license": "SEE LICENSE IN LICENSE"` and ship byte-identical copies of the repository [`LICENSE`](./LICENSE) (`Synapse Source-Available Non-Commercial License`), enforced by `cmp` in CI. Note that previously published npm registry versions (`2.5.0`) still display the historical `"MIT"` metadata field because published npm tarballs are immutable; updated metadata takes effect on the next registry publish.
