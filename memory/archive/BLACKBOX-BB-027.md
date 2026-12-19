### [BB-027] 2026-12-10 14:10 (CET) – [ARCH-LEXICON / v2.5.0] Read nested OCI indexes for image attestations
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Run `48551830106` built both images with the `docker-container` builder, provenance, and SBOM, then failed the OCI check. Buildx stores the attestation manifest inside a nested image index; `index.json` itself only points at that index.
- **Completed Steps:**
  1. `playbooks/scripts/verify-oci-attestations.py` now follows nested OCI indexes and reads in-toto layers from attestation manifests.
- **Verification:** Local fixtures cover a flat attestation index, a nested index, a missing SBOM, and a missing attestation. The pull-request `release.yml` run on this commit is the image-level check.
