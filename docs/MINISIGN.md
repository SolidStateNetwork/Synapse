# Minisign Release Verification and Key Operations (`ADR-021`)

Back to [README](../README.md) · Documentation index: [docs/README.md](./README.md) · Decision: [ADR-021](./adr/ADR-021-release-binary-signing-with-minisign.md)

> **Rollout Status (`P3b` Slice 4a & Slice 5b):** The pure-Go `internal/minisign` verifier (`Ed25519` and `BLAKE2b-512`), the air-gapped `synapse verify` CLI subcommand, and the `axon update` CLI signature gate (`agents/axon/cmd/axon/update_minisign.go`, `Slice 5b`) are active on `main`. Automated `.minisig` emission in `.github/workflows/release.yml`, signature enforcement in `scripts/install-axon.sh`, and mandatory release-key enforcement on `axon update` activate in `Slice 4b` after the project owner provisions the offline release signing keypair. No production public key constant is pinned in source code until that provisioning step completes.

## 1. Wire Format and Fail-Closed Guarantees

Synapse implements the `minisign` detached signature format in pure Go (`CGO_ENABLED=0`, standard library `crypto/ed25519`, `crypto/sha256`, `crypto/subtle`, and `golang.org/x/crypto/blake2b`) with zero runtime network calls:

- **Public Key (`.pub` or `RW...`):** 42 decoded bytes consisting of the 2-byte `"Ed"` header (`0x45, 0x64`), an 8-byte little-endian `uint64` key ID, and a 32-byte `Ed25519` public key.
- **Detached Signature (`.minisig`, capped at `64 KiB`):** 4 lines containing an untrusted comment, a 74-byte primary signature payload (`"ED"` prehashed `BLAKE2b-512` or legacy `"Ed"` pure `Ed25519`, 8-byte key ID, and 64-byte signature), a required `trusted comment: ` line, and a 64-byte global `Ed25519` signature over `signature[0:64] || trusted_comment_text`.
- **Streaming and Bounds:** Prehashed `"ED"` verification streams arbitrary binary sizes in constant memory through `blake2b.New512(nil)`. Legacy non-prehashed `"Ed"` inputs cap reads at `64 MiB`. Both the primary payload signature and the global trusted-comment signature must pass under the same matched key ID.
- **Signed Checksum Manifests (`SHA256SUMS.txt`):** `VerifyChecksumManifest` verifies `SHA256SUMS.txt` against `SHA256SUMS.txt.minisig` before parsing entries or reading the target artifact. It accepts GNU (`<64-hex>  <basename>`) and BSD/binary (`<64-hex> *<basename>`) lines, rejects duplicate entries or path-traversal names, and compares the streamed artifact `SHA-256` digest with `subtle.ConstantTimeCompare`.

## 2. Offline Key Generation and Escrow (`minisign -G`)

The project owner generates and stores the release signing private key strictly on an offline workstation:

```bash
# Generate an encrypted Ed25519 secret key and public key file offline
minisign -G -p synapse-release-current.pub -s synapse-release-current.key
```

Operational escrow rules:

1. Protect `synapse-release-current.key` with a strong interactive passphrase and store encrypted offline backups outside CI runners and developer laptops.
2. Never commit `*.key` files or unencrypted secret key material to Git.
3. Record the 16-character uppercase hexadecimal key ID printed in `synapse-release-current.pub` before provisioning the public key in a dedicated release-activation pull request.
4. Sign release manifests with prehashed `"ED"` (`minisign -S -s synapse-release-current.key -m SHA256SUMS.txt -t "release:vX.Y.Z"`).

## 3. Key-Rotation Overlap Procedure (`KeyRing`)

`internal/minisign.KeyRing` and `synapse verify` accept multiple pinned public keys (`current` and `next`) so key rotation never breaks deployed verifiers:

1. **Generate `next` offline:** Create `synapse-release-next.key` and `synapse-release-next.pub` on the offline signing host.
2. **Ship the overlap window (`current` + `next`):** Publish a release whose verifiers pin both `current` and `next` public keys while continuing to sign artifacts with `current`.
3. **Cut over signing to `next`:** Once deployed agents and operators hold the dual-key overlap release, switch release signing from `current` to `next`.
4. **Retire `current`:** After the overlap window closes (or immediately via an emergency revocation release if compromised), remove `current` from the pinned key ring so signatures carrying the retired key ID fail closed with `ErrKeyIDMismatch`.

## 4. Air-Gapped Verification with `synapse verify`

`synapse verify` performs offline cryptographic verification and exits `0` on verified artifacts or `1` on any signature, key-ID, manifest, checksum, or I/O error.

### Mode 1: Direct Detached File Signature (`.minisig`)

Verify a standalone file directly against its `.minisig` file using one or more `--pubkey` strings or `--pubkey-file` paths:

```bash
synapse verify \
  --file ./synapse-linux-amd64 \
  --sig ./synapse-linux-amd64.minisig \
  --pubkey "<CURRENT_MINISIGN_PUBKEY_RW...>" \
  --pubkey-file ./synapse-release-next.pub
```

### Mode 2: Signed `SHA256SUMS.txt` Manifest and Artifact (`ADR-021` Release Flow)

Verify `SHA256SUMS.txt` against `SHA256SUMS.txt.minisig` first, then verify the target artifact's `SHA-256` digest against the signed manifest entry:

```bash
synapse verify \
  --sums ./SHA256SUMS.txt \
  --sums-sig ./SHA256SUMS.txt.minisig \
  --artifact ./axon-linux-amd64 \
  --pubkey-file ./synapse-release-current.pub \
  --json
```

When downloading an artifact to a temporary filename (for example `axon.download.tmp`), pass `--artifact-name axon-linux-amd64` to match the exact basename listed in `SHA256SUMS.txt`.

### JSON Output Contract (`--json`)

Passing `--json` prints a single compact JSON object to `stdout` containing `ok`, `mode` (`"file"` or `"sums"`), `key_id`, `algorithm` (`"ED"` or `"Ed"`), `trusted_comment`, `sha256`, and `artifact` (plus `error` when `ok` is `false`).
