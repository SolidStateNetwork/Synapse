# ADR-025: Zero-Dependency `.deb`/`.rpm` Packaging (`nfpm`), `synapse install`, and `< 5 min` Fresh-VM Gate

- **Status:** Accepted
- **Date:** 2026-12-11
- **Deciders:** the project owner
- **Plan Reference:** `Z8`, `D1`, `D7`, `ADR-010`, `ADR-014`, `ADR-021`, `ADR-022`

## Context

`ADR-014` (`D7`) requires a standalone Synapse Core installation on a clean Linux host in under five minutes from a single static binary or OS package with zero runtime package dependencies (`Z8`). In `P2c`, operators need reproducible `.deb` and `.rpm` artifacts, an idempotent `synapse install` host bootstrapper, and an automated CI Fresh-VM proof without altering `.github/workflows/release.yml` or adding `go.mod` dependencies.

## Decision

1. **Build-Time Packaging via Pinned `nfpm` (`scripts/packaging/build-packages.sh`, `packaging/nfpm.yaml`):**
   - Build static `CGO_ENABLED=0` `linux/amd64` and `linux/arm64` binaries (`-X main.version=v2.5.1 -X main.commit=<sha>`) and invoke `go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.1` (`MIT`, `GOWORK=off`, zero `go.mod`/`go.sum` edits) writing `.deb` and `.rpm` packages to gitignored `dist/packages/`.
   - Development builds stamp package versions as `2.5.1~dev+<short-sha>` (`2.5.1` on exact release tags). Packages declare **zero** runtime `depends` (`Z8`) and ship `/usr/bin/synapse`, `/usr/lib/systemd/system/synapse.service`, and `/usr/share/doc/synapse/LICENSE`.
   - `postinstall` prepares the `synapse` system user and directories (`synapse install --no-start`) without auto-starting the daemon; `preremove` stops `synapse.service` while preserving `/var/lib/synapse`. Attaching `.deb`/`.rpm` artifacts to `release.yml` and `minisign` verification (`ADR-021`, `P3`) remain separate tasks.
2. **`synapse install` Subcommand (`internal/install`, `cmd/synapse`):**
   - Requires `root` unless `--dry-run` or `--root <prefix>` is specified.
   - Idempotently creates the `synapse` system user (`useradd`/`adduser` detection), `/var/lib/synapse` (`0700`, `synapse:synapse`), `/etc/synapse` (`0755`), `/etc/synapse/synapse.env` (`0600`, non-secret settings only; Vault auto-generates `0600` `.synapse-master.key` on first start), and hardened `/etc/systemd/system/synapse.service` (`NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `ReadWritePaths=/var/lib/synapse`, `Restart=on-failure`).
   - Runs `systemctl daemon-reload` and `systemctl enable --now synapse.service` (unless `--no-start`), polls `/healthz` for up to `60 s`, and prints only the `/var/lib/synapse/.synapse-setup.token` path (never token plaintext). `--uninstall` removes service/config while preserving `/var/lib/synapse` unless `--purge` is also passed.
3. **CI `Fresh-VM` Gate (`.github/workflows/ci.yml`):**
   - Non-required `Fresh-VM` job (`needs: [verify]`) measures `dpkg -i` -> `synapse install` -> `/healthz` -> `POST /api/v2/auth/setup` -> `/api/v2/auth/status` -> `/api/v2/modules` and fails if total elapsed wall time exceeds `300 s`, asserting static linkage (`ldd`), `synapse` service user, and `0700` data directory, followed by `.rpm` installation and content inspection in a Fedora container.

## Consequences

- Operators and CI verify `< 5 min` zero-dependency Debian/Ubuntu and Fedora/RHEL installation end-to-end on every PR while keeping `go.mod` and `release.yml` untouched.
- Local non-root workstations and Termux test `synapse install` deterministically via `--dry-run`, `--root <tmp>`, and fake command runners while `dpkg`/`systemd`/Fedora container steps execute in Linux CI.

## Alternatives Considered

- **Auto-start daemon inside package `postinstall`:** Rejected so operators can inspect or edit `/etc/synapse/synapse.env` (TLS/Front-Door settings) before first exposure.
- **Require `fpm` (Ruby) or `dpkg-deb`/`rpmbuild` host toolchains:** Rejected in favor of pure-Go `nfpm@v2.49.1` for portable cross-format builds.
