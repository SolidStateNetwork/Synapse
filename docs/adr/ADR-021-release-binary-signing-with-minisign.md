# ADR-021: Cryptographic Signing of Release Binaries with `minisign` (`Ed25519`)

- **Status:** Accepted *(implementation scheduled for `P3`)*
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `E17`, `Z0`, `Z8`, `R7`

## Context

`P1b` hardened `scripts/install-axon.sh`, `/install.sh`, and `.github/workflows/release.yml` with `https://` transport enforcement and fail-closed `SHA-256` checksum verification (`SHA256SUMS.txt`), while reserving a `TODO(P2)` `verify_signature()` hook under open question `E17`. Checksums alone detect accidental corruption, not tampering of release assets if a distribution endpoint is compromised. Both `synapse` (`Z8`) and `axon` (`R7`) require offline-capable signature verification without pulling heavy external runtimes or CLI tools onto minimal Linux hosts.

## Decision

Adopt **`minisign` (`Ed25519` static public-key signatures, `ISC` license)** as the release-binary signing format for standalone `synapse` and `axon` artifacts, while keeping existing BuildKit SLSA provenance and SBOM OCI attestations on GHCR container images:

1. **Signing Target & Format:** Sign `SHA256SUMS.txt` (producing `SHA256SUMS.txt.minisig`) and standalone release binaries using an offline-generated `Ed25519` keypair (`minisign` deterministic format: 2-byte algorithm header + 8-byte key ID + 64-byte `Ed25519` signature + trusted comment signature).
2. **In-Process Pure-Go Verification:** Embed only the pinned public key constant inside `synapse`, `axon`, and `scripts/install-axon.sh`. Verify `.minisig` signatures in pure Go using standard library `crypto/ed25519` (`CGO_ENABLED=0`, zero external Sigstore/OIDC dependencies).
3. **Staged Delivery Plan (`P3`, Not Implemented in `P2a`):** `P2a` records this architectural decision without changing `.github/workflows/release.yml` or existing `v2.5.1` installers. In `P3` (alongside the `axon` v3 safe A/B self-update rollout), provision the encrypted release signing key in GitHub Actions, emit `.minisig` files in `release.yml`, implement the pure-Go verifier package, and activate `verify_signature()` in `install-axon.sh` and `install_script.go`.

## Consequences

- Enables deterministic, zero-network, air-gap-compatible signature verification inside static Go binaries (`< 100` lines of Go stdlib `crypto/ed25519` code, `Z0`, `Z8`).
- Requires strict offline escrow of the `Ed25519` private key and a documented key-rotation overlap window (pinning `current` + `next` public keys before rotation) in `P3`.

## Alternatives Considered

- **`cosign` keyless OIDC (Sigstore / Fulcio / Rekor):** Rejected for standalone binaries because embedded bundle/transparency-log verification pulls a large Protobuf/TUF dependency tree into static binaries and complicates air-gapped verification; OCI images already retain SLSA attestations in GHCR.
- **OpenPGP / `gpg` detached signatures:** Rejected due to OpenPGP parser complexity and missing `gpg` binaries on minimal Linux distributions.
