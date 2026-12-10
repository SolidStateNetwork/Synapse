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
- **GitHub Security Advisories:** Use the ["Report a vulnerability"](https://github.com/SolidStateNetwork/Synapse/security/advisories/new) button in the **Security** tab of this repository.

Please include:
1. Type of issue (e.g., Autonomy Tier bypass, mTLS handshake issue, secret redaction bypass, SSRF, or command injection).
2. Full paths of the source file(s) related to the manifestation of the issue (`apps/core-gateway`, `apps/core-web`, `agents/axon`, or `packages/mcp-server`).
3. Step-by-step instructions to reproduce the issue.

We will acknowledge receipt of your vulnerability report within **48 hours** and strive to release a verified patch within **7 days**.

## Built-In Security Architecture

Synapse (`v2.5.0`) enforces a defense-in-depth security model that **never relies solely on LLM system prompts**:

1. **Zero-Inbound Muscle Architecture:** Muscle nodes (`axon`) initiate outbound **TLS 1.3 mTLS** connections with pinned ECDHE curves (`X25519` / `P-256`) and automatic X.509 certificate rotation (`StreamTypeCertRenew`) to the Core Gateway (`:8443`) using ECDSA P-256 certificates and single-use, TTL-bound Join Tokens.
2. **Hard Autonomy Tiers (`TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL`, `TIER_3_SUPERVISED`):** Enforced both in the Core Orchestrator Interceptor and inside the Axon Go binary (`internal/fs/fs.go` with longest-existing-ancestor `filepath.EvalSymlinks` + broken-symlink target validation).
3. **Self-Lockout & Optional Command Allowlist Guardrail:** `agents/axon/internal/guard/guard.go` blocks commands that would stop `axon.service`, kill the agent's own PID, sever outbound Core/SSH connectivity, or violate a node's deterministic `allowed_commands` allowlist.
4. **Encrypted Secrets (`PBKDF2-SHA256` + `AES-256-GCM`) & Automatic Redaction:** Secrets are stored encrypted at rest in `Secrets.enc` using `PBKDF2-SHA256` (`100,000` iterations + random 16-byte salt) and automatically scrubbed from all PTY outputs (`[REDACTED_SECRET:KEY]`) before reaching LLM context windows or UI logs.
5. **3-Tier Scoped MCP API Keys, HMAC Request Signing & Hash-Chained Audit Log:** External MCP clients authenticate via `SHA-256` hashed `syn_mcp_...` tokens with strict `read` / `execute` / `admin` scope separation, per-key sliding-window rate limits, optional `HMAC-SHA256` request signing (`X-Synapse-Signature` / `X-Synapse-Timestamp` 300s replay guard), and a tamper-evident SHA-256 hash chain in `Audit.jsonl`.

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
2. **One-Time CSR Join Tokens (`apps/core-gateway/internal/pki/pki.go`):**
   - Join tokens (`syn_join_...`) are single-use (consumed immediately upon the first `SignNodeCSR` exchange; replay attempts are rejected), carry a `30`-minute default TTL, and live exclusively in `core-gateway` process memory (never persisted to disk). Prefer passing `SYNAPSE_JOIN_TOKEN` as an environment variable rather than a CLI argument so it does not appear in process listings.
3. **Hardened Core Bootstrap (`scripts/deploy-core.sh`):**
   - Does not execute third-party `curl | sh` Docker installers, generates `SYNAPSE_MASTER_KEY` solely from `openssl rand` or `/dev/urandom`, writes `.env` under `umask 077` (`chmod 600`), and defaults `SYNAPSE_DEBUG` to `0`.

## Package Licensing Note

Both npm package manifests (`apps/core-web/package.json` and `packages/mcp-server/package.json`) declare `"license": "SEE LICENSE IN LICENSE"` and ship byte-identical copies of the repository [`LICENSE`](./LICENSE) (`Synapse Source-Available Non-Commercial License`), enforced by `cmp` in CI. Note that previously published npm registry versions (`2.5.0`) still display the historical `"MIT"` metadata field because published npm tarballs are immutable; updated metadata takes effect on the next registry publish.
