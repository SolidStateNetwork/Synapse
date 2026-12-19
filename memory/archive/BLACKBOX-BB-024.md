### [BB-024] 2026-12-10 14:10 (CET) – [ARCH-LEXICON / v2.5.0] Release images use a Buildx driver that can store attestations
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** The first `v2.5.0` publish (`release.yml` on tag `v2.5.0`) failed in `Build & Push synapse-core-gateway Docker Image` because provenance and SBOM were requested from the default `docker` driver, which cannot store attestations. Pull requests had set `provenance` and `sbom` to false, so that path never ran. Login to GHCR succeeded and no image or GitHub Release was published.
- **Completed Steps:**
  1. Added `docker/setup-buildx-action@v4` with an explicit `docker-container` builder (`synapse-release`) and a step that fails unless `docker buildx inspect` reports that driver.
  2. Built both images on every run with `provenance: true`, `sbom: true`, and `load: false`. Pull requests export `type=oci` archives, and `playbooks/scripts/verify-oci-attestations.py` requires an attestation manifest plus SLSA provenance and an SBOM. A publish sets `push: true` and leaves `outputs` empty so Buildx uses the registry exporter with those same attestations.
  3. Checked `SHA256SUMS.txt` with `sha256sum -c` during the binary step. `gh release create` now passes `--verify-tag` and `--target` so a missing tag aborts instead of creating a tag on the default branch.
- **Verification:** Fixture OCI archives for the attestation checker (pass and fail). Lexicon verifier, agent-file render check, and skills lock. Image builds run in pull-request CI because this environment has no Docker daemon.
