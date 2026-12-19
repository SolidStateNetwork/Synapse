### [BB-025] 2026-12-10 14:00 (CET) – [ARCH-LEXICON / v2.5.0] Read the Buildx driver without `inspect --format`
- **Actor:** Cursor Grok 4.7
- **Type:** `RELEASE`
- **Affected Modules:** `ARCH-LEXICON`
- **Goal / Context:** Pull request CI for `[BB-024]` created the `docker-container` builder, then failed in the following step because hosted-runner Buildx `v0.39.1` rejects `docker buildx inspect --format` (exit 125). The image build never started.
- **Completed Steps:**
  1. The driver check in `.github/workflows/release.yml` now parses the plain `Driver:` line from `docker buildx inspect synapse-release`.
- **Verification:** The previous run already printed `Driver: docker-container` from `inspect --bootstrap`. The corrected check is exercised by the pull-request run of `release.yml`.
