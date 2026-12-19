### [BB-026] 2026-12-10 14:05 (CET) – [ARCH-LEXICON / v2.5.0] Drop the separate Buildx driver check
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Run `48551157622` still failed in `Require the docker-container builder` (exit 255) after `[BB-025]`. `docker buildx inspect` printed `Driver: docker-container` during builder boot, then the follow-up pipeline exited with no stdout. `awk` exits at the first `Driver:` line, `docker` receives SIGPIPE, and `pipefail` fails the step. The check never reached the image build.
- **Completed Steps:**
  1. Removed the separate driver-check step from `.github/workflows/release.yml`. `docker/setup-buildx-action@v4` already creates and bootstraps the `docker-container` builder `synapse-release`, and `playbooks/scripts/verify-oci-attestations.py` still requires provenance and an SBOM in the pull-request OCI exports.
- **Verification:** The removed step is what failed run `48551157622`. Attestation output is checked by the pull-request OCI verifier in `release.yml` on this commit.
