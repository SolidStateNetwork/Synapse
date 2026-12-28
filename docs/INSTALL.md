# Synapse Installation and Runtime Guide

Back to [README](../README.md) · Documentation index: [docs/README.md](./README.md)

This guide covers deploying the `v2.5.1` Docker Compose control plane and enrolling Linux hosts over HTTPS. It also explains the local two-container lab, the `cmd/synapse` Go Core flags, and source-built `.deb` and `.rpm` packages.

## 1. Deploy the Control Plane (`Core`) with Docker Compose

The `v2.5.1` Docker Compose stack (`core-web` and `core-gateway`) is the default production runtime. Download `deploy-core.sh` and `SHA256SUMS.txt` from the latest GitHub Release, verify the checksum before execution, and start the services:

```bash
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/deploy-core.sh
curl -fsSLO https://github.com/SolidStateNetwork/Synapse/releases/latest/download/SHA256SUMS.txt
sha256sum --ignore-missing -c SHA256SUMS.txt
bash deploy-core.sh
```

What `deploy-core.sh` configures:

- Generates a `0600` `.env` file with 256-bit random `SYNAPSE_MASTER_KEY` and `SYNAPSE_INTERNAL_TOKEN` values if `.env` does not exist.
- Starts `synapse-core-gateway` (`:8081` public enrollment, `:8443` mTLS 1.3 hub, and `:8082` on an internal Docker network) plus `synapse-core-web` (`:3000`).
- Prints instructions to read the one-time setup token from `docker logs synapse-core-web` (stored at `/var/lib/synapse/.synapse-setup.token` with mode `0600`).

Non-root container runtime (`UID/GID 10001`, `R22`) and upgrade migration:

- All four Dockerfiles (`apps/core-gateway`, `apps/core-web`, `containers/core`, and `containers/muscle`) run as dedicated unprivileged system users with `UID/GID 10001` (`synapse:synapse` or `axon:axon`, `/sbin/nologin`) and pre-create writable data, config, and cache directories with mode `0700` owned by `10001:10001` before `VOLUME`.
- Fresh named Docker volumes (`synapse_vault` in `docker-compose.yml` and `synapse_lab_*` in `containers/docker-compose.yml`) inherit `10001:10001` ownership automatically.
- **Upgrade notice (pre-`[BB-140]` `root`-owned volumes or custom host bind mounts):** Stop the stack and transfer ownership before starting the non-root images (replace `<compose_volume>` with the actual name from `docker volume ls`, e.g., `<project>_synapse_vault`):
  - Named volume: `docker run --rm -v <compose_volume>:/data alpine:3.20 chown -R 10001:10001 /data`
  - Custom host bind mount: `sudo chown -R 10001:10001 <host-data-dir>`

Optional reverse-SSH NAT-bridge host-key pinning (`R20`):

- Disabled by default unless `SYNAPSE_SSH_REVERSE_HOST` is explicitly set (`SYNAPSE_REMOTE_TUNNEL_PORT` defaults to `9443` on Unix / `8443` on Windows in Go and `9443` in Bash; `SYNAPSE_REMOTE_HTTP_PORT` defaults to `9081` on Unix / `8081` on Windows in Go and `9081` in Bash).
- Enforces `StrictHostKeyChecking=yes`, `GlobalKnownHostsFile=/dev/null`, `UpdateHostKeys=no`, `VerifyHostKeyDNS=no`, and `BatchMode=yes` against `SYNAPSE_SSH_KNOWN_HOSTS` (default `<SYNAPSE_DATA_DIR>/ssh_known_hosts`).
- Fails closed without spawning `ssh` or writing systemd units when the `known_hosts` file is missing, empty, comment-only, a symlink, non-regular, or larger than `4 MiB`, or when paths contain unsafe characters.

Expose `:3000` and `:8081` behind an HTTPS reverse proxy (`https://<YOUR_CORE_DOMAIN>`) and keep `:8443/tcp` reachable for outbound `axon` mTLS 1.3 tunnels. Open the WebUI to set the administrator password, or forward `127.0.0.1:3000` over SSH for local testing.

## 2. Enroll a Linux Host (`Muscle`) over HTTPS

Create a single-use join token in the Control Center (`Servers & Mesh -> Connect Server`) and run on the target Linux host (`amd64` or `arm64`):

```bash
read -r -s -p "Join token: " SYNAPSE_JOIN_TOKEN; echo
curl -fsSL https://<YOUR_CORE_DOMAIN>/install.sh -o install-axon.sh
sudo SYNAPSE_JOIN_TOKEN="$SYNAPSE_JOIN_TOKEN" sh install-axon.sh --core https://<YOUR_CORE_DOMAIN> --tier TIER_2_WORKSPACE_JAIL
unset SYNAPSE_JOIN_TOKEN
```

Installer security behavior (`scripts/install-axon.sh` and `apps/core-gateway/install_script.go`):

- Passing `SYNAPSE_JOIN_TOKEN` via silent `read -r -s` and an environment variable keeps the one-time token out of `ps` listings and shell history.
- Non-loopback URLs require `https://`. Plain `http://` works only on `127.0.0.1` or `localhost`, or when `SYNAPSE_ALLOW_INSECURE_HTTP=1` is set on an isolated lab network.
- The installer verifies the `axon` binary `SHA-256` digest fail-closed before execution.
- It then generates a local `ECDSA P-256` keypair and CSR, exchanges the CSR on `/api/v1/bootstrap/csr`, and configures `systemd` or Alpine `OpenRC`.
- **Bootstrap TLS Verification and CA Pinning (`R18`):** `axon join`, `axon add-core`, `axon switch`, and inline `axon run` verify `https://` endpoints with TLS 1.2+, `Proxy: nil`, disabled redirects, and the host WebPKI root store (`x509.SystemCertPool()`). For direct self-signed or private Core CAs, pass `--ca-file <pem>` (env `SYNAPSE_CA_FILE`, regular non-symlink file) or `--ca-sha256 <64-hex>` (env `SYNAPSE_CA_SHA256`, constant-time verification of both the TLS chain and returned `CACertPEM`; combining both enforces intersection validation). For WebPKI/ACME reverse-proxy deployments, omit `--ca-sha256` so the outer HTTPS certificate validates against system roots. Setting either option rejects plain `http://` bootstrap URLs; unpinned plain `http://` remains permitted only for local loopback tests and isolated container labs. `axon debug` / `axon doctor` verifies each target's HTTP probes against its own `ca.crt` combined with system roots.
- **Safe A/B Self-Updates (`P3b Slice 5b`, `R7`):** Enrolled nodes expose `axon update <status|stage|apply|confirm|rollback>` (`agents/axon/cmd/axon/update_cmd.go`) over `agents/axon/internal/updater` with `HTTPS`-only downloads (TLS 1.2+, redirects blocked, `Proxy: nil`; `--allow-loopback-http` or `AXON_UPDATE_ALLOW_LOOPBACK_HTTP=1` for local loopback tests only), pure-Go `minisign` (`"ED"`/`"Ed"`) signature verification (`--pubkey`/`--pubkey-file` or `AXON_UPDATE_MINISIGN_PUB`/`AXON_UPDATE_MINISIGN_PUB_FILE` + `--sig-file`/`--sig-url`, fail-closed pairing), `AXON_UPDATE_ROOT_DIR` override (default `/var/lib/axon/updater`), `chk-axon-...` Pre-Flight Checkpoints, zero secrets in CLI flags (`R21`), optional fixed-argv `--restart-systemd` (`axon*.service` with `--`), watchdog confirmation via a side-effect-free context-aware strict mTLS 1.3 handshake probe across all active Core targets (never `InsecureSkipVerify`), JSON error/rollback envelopes on `stderr` (`confirm` exits `1` on rollback), and read-only `--config-dir` preserving `0600` mTLS identity files.

## 3. Local 2-Container Lab

`containers/manage.sh` runs an isolated two-container lab (`synapse-core` and `synapse-muscle`) using Docker Compose (`containers/docker-compose.yml`) or a rootless Linux namespace fallback:

- In Docker Compose mode, both containers run as `UID/GID 10001` with named Docker volumes (`synapse_lab_core_data:/var/lib/synapse`, `synapse_lab_muscle_config:/etc/axon`, and `synapse_lab_muscle_workspaces:/opt/axon/workspaces`) so Docker initializes `0700` `10001:10001` ownership automatically.
- On initial enrollment (when `/etc/axon/config.json` and `/etc/axon/node.crt` are missing or empty via `test -s` in the muscle volume), `manage.sh` mints the one-time join token inside `synapse-core` via `docker exec` without exposing tokens in host or container CLI arguments.
- `bash containers/manage.sh down` (or `stop`) stops and removes containers while preserving named volumes. `bash containers/manage.sh logs` prints the last 30 lines via `docker compose logs --tail=30`. `bash containers/manage.sh clean` removes containers, named volumes (`down -v --remove-orphans`), and local namespace artifacts.

```bash
bash containers/manage.sh up
bash containers/manage.sh status
bash containers/manage.sh logs
bash containers/manage.sh clean
```

## 4. Build and Run the Go Core (`cmd/synapse`)

Slices `P2a` through `P2c` provide the static single-binary Go Core (`CGO_ENABLED=0`) with pure-Go SQLite WAL storage and `module.v1` supervision (`modules/echo`). It embeds the bilingual Vite and React 19 UI on `/` in standalone mode and on `/core/` in Front-Door mode:

```bash
CGO_ENABLED=0 go build -o bin/synapse ./cmd/synapse
./bin/synapse --listen 127.0.0.1:8090
```

Key CLI flags (`cmd/synapse/main.go` and `cmd/synapse/frontdoor_flags.go`, [ADR-024](./adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md)):

- `--listen` (env `SYNAPSE_CORE_HTTP_ADDR`, default `127.0.0.1:8090`): HTTP or HTTPS bind address. Non-loopback addresses refuse plain HTTP unless `--insecure-http` is set.
- `--data-dir` (override `SYNAPSE_DATA_DIR`), `--modules` (default `echo`), `--verify-audit`, and `--version`.
- `--legacy-web-url` (env `SYNAPSE_LEGACY_WEB_URL`): enables opt-in Stage 1 Front-Door proxying ahead of `apps/core-web` (`SYNAPSE_FRONT_DOOR=1`) and `core-gateway` (`--gateway-enroll-url` `:8081`, `--gateway-control-url` `127.0.0.1:8082`, alias `--gateway-url`).
- `--embed-gateway` (env `SYNAPSE_EMBED_GATEWAY` accepting `1`/`true`/`0`/`false`, default `false`): opt-in in-process embedding of the `R15`-split enrollment listener (`--enroll-listen` / `SYNAPSE_ENROLL_HTTP_ADDR`, default `:8081`, plain HTTP on all interfaces unless bound to `127.0.0.1` or fronted by a TLS reverse proxy), loopback-only authenticated control listener (`--gateway-control-listen` / `SYNAPSE_GATEWAY_CONTROL_ADDR` with fallback `SYNAPSE_GATEWAY_HTTP_ADDR`, default `127.0.0.1:8082`), and mTLS 1.3 + Yamux tunnel listener (`--tunnel-listen` / `SYNAPSE_TUNNEL_LISTEN_ADDR`, default `:8443`) via `internal/gatewayembed` ([ADR-042](./adr/ADR-042-opt-in-embedded-mtls-gateway-listeners-in-single-binary-core.md)). Unless explicitly overridden via `--gateway-control-url`, `--gateway-url`, `CORE_GATEWAY_URL`, `--gateway-enroll-url`, or `SYNAPSE_GATEWAY_ENROLL_URL`, Core automatically targets the bound embedded listeners (`--gateway-enroll-url=off`/`none` disables Front-Door enrollment forwarding; `--gateway-control-url=off`/`none` disables join-token delegation, host polling, and gateway debug probing).
- `--tls-mode off|file|acme`: terminates TLS from certificate files (`--tls-cert`, `--tls-key`, reloaded on `SIGHUP`) or ACME (`--acme-domain` allowlist, `--acme-email`, `0700` `--acme-cache-dir`, `--acme-http-addr`).
- `synapse verify`: verifies standalone `.minisig` signatures (`--file` and `--sig`) or signed `SHA256SUMS.txt` manifests (`--sums`, `--sums-sig`, and `--artifact`) completely offline using explicit `--pubkey` / `--pubkey-file` key rings (see [MINISIGN.md](./MINISIGN.md) and [ADR-021](./adr/ADR-021-release-binary-signing-with-minisign.md)).
- `synapse panic <status|lockdown|release|drill>`: operates standalone without a running Core HTTP server, web UI, `ai` module, or network access using either isolated `--bundle` + `0600` `--key-file` (or `SYNAPSE_PANIC_BREAKGLASS_KEY_B64`) or local `--data-dir` Vault subkey derivation. TOTP codes are read strictly from `SYNAPSE_PANIC_TOTP_CODE` or `--totp-stdin`, never from CLI flags (`R21`), and every state change updates a `SHA-256` tamper-evident `0600` offline state file ([ADR-032](./adr/ADR-032-p6-break-glass-panic-module-and-no-core-fallback.md)).
- `--modules ...,stacks` (`synapse module stacks`): enables the opt-in shadow Compose stacks module and `/api/v2/stacks/*` API ([ADR-034](./adr/ADR-034-p7-gated-compose-stacks-module-and-docker-boundary.md)). Runtime execution stays closed by default (`status: "disabled"`) unless `SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER=1` is set on a host with Docker Compose v2 (or a loopback-only `SYNAPSE_STACKS_FAKE_RUNTIME_URL` is set for tests).
- `--modules ...,deploy` (`synapse module deploy`): enables the opt-in shadow canary application deploy module and `/api/v2/deploy/*` API ([ADR-035](./adr/ADR-035-p7-canary-application-deploy-module-and-rollback-contract.md)). Target execution stays closed by default (`503` / `targets_unavailable`, zero `os/exec`) unless `SYNAPSE_DEPLOY_LOCAL_MANIFEST_DIR` (`"1"` for `0700` `<DataDir>/deploy-targets`, or an explicit absolute path outside system directories) or a loopback-only `SYNAPSE_DEPLOY_FAKE_RUNTIME_URL` is set for tests.
- `--modules ...,edge` (`synapse module edge`): enables the opt-in shadow edge control & certificate-monitor module, `"module:edge"` outbox consumer, and `/api/v2/edge/*` API ([ADR-036](./adr/ADR-036-p7-edge-control-adapters-and-certificate-monitor.md)). Route/DNS execution stays closed by default (`"disabled"` / `503` on applied deletes, zero `os/exec`) unless `SYNAPSE_EDGE_LOCAL_MANIFEST_DIR` (`"1"` for `0700` `<DataDir>/edge-manifests`, or an explicit absolute path outside system directories) or a loopback-only `SYNAPSE_EDGE_FAKE_RUNTIME_URL` is set for tests; `SYNAPSE_EDGE_ALLOW_LOOPBACK_HTTP=1` opts in loopback HTTP adapter probing.
- `--modules ...,security` (`synapse module security`): enables the opt-in shadow security posture, FIM, intrusion evaluation, `ADR-002` blocklist, and `CrowdSec` LAPI module, `"module:security"` outbox consumer, and `/api/v2/security/*` API ([ADR-037](./adr/ADR-037-p7-security-posture-fim-and-crowdsec-lapi-boundary.md)). Blocklist execution stays closed by default (`"disabled"` / `503` on applied deletes, zero `os/exec`) unless `SYNAPSE_SECURITY_LOCAL_MANIFEST_DIR` (`"1"` for `0700` `<DataDir>/security-manifests`, or an explicit absolute path outside system directories) or a loopback-pinned `SYNAPSE_SECURITY_FAKE_RUNTIME_URL` is set (setting both fails closed with a conflict error); `SYNAPSE_SECURITY_ALLOW_LOOPBACK_HTTP=1` opts in loopback HTTP LAPI probing.
- `--modules ...,archive` (`synapse module archive`): enables the opt-in shadow telemetry rollup compaction, canonical `HMAC-SHA256` audit snapshot sealing/verification, and clean-room compliance report module, `"module:archive"` outbox consumer, and `/api/v2/archive/*` API ([ADR-039](./adr/ADR-039-p8-long-term-telemetry-archive-and-compliance-module.md)). Default `--modules` stays `echo`; offline read routes remain available with `module_available: false` when disabled while module-backed mutations return `503`. Raw snapshot exports (`GET /api/v2/archive/snapshots/{id}/export`) require `admin`, and verification failures always return `422` (never `401`).

## 5. Build Zero-Dependency `.deb` / `.rpm` Packages and Run `synapse install`

Static `linux/amd64` and `linux/arm64` `.deb` and `.rpm` packages with empty runtime `Depends` ([ADR-025](./adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md)) build from source via `scripts/packaging/build-packages.sh` (`nfpm@v2.49.1`, [DEPENDENCIES.md](./DEPENDENCIES.md)). The `Fresh-VM` CI job tests them on every pull request; publishing package files to GitHub Releases is scheduled separately.

```bash
# Build static .deb and .rpm packages into dist/packages/
bash scripts/packaging/build-packages.sh

# Preview planned host changes without root privileges
./bin/synapse install --dry-run

# Install and bootstrap on a disposable Debian/Ubuntu VM
sudo dpkg -i dist/packages/synapse_*_amd64.deb
sudo synapse install
```

`synapse install` (`internal/install/installer.go`) supports `--dry-run`, `--root <dir>`, `--no-start`, and `--uninstall` (`--purge` removes `/var/lib/synapse`). On a live host it creates the `synapse` system user, `/var/lib/synapse` (`0700`), `/etc/synapse/synapse.env` (`0600`), and the hardened `/etc/systemd/system/synapse.service` unit. It then polls `/healthz` up to `60 s` and prints only the `/var/lib/synapse/.synapse-setup.token` file path.
