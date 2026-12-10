---
name: synapse-release
description: Verify version parity and prepare a Synapse release across Go binaries, npm packages, Dockerfiles, and GitHub Actions. Trigger whenever bumping Synapse versions, auditing release readiness, or inspecting .github/workflows/release.yml.
---

# Synapse Release Readiness & Version Parity

## When to use

Activate this skill when auditing release readiness, synchronizing semantic version strings across the monorepo, or reviewing `.github/workflows/release.yml` builds.

## Inputs

- Target semantic version `X.Y.Z` (currently `2.5.0`) and release tag `vX.Y.Z`.
- Release workflow [`.github/workflows/release.yml`](../../../.github/workflows/release.yml) and parity test `23` in [`apps/core-web/src/__tests__/api-routes.test.ts`](../../../apps/core-web/src/__tests__/api-routes.test.ts).

## Steps

1. **Confirm Owner Authorization:** Never create/push a `vX.Y.Z` tag or trigger `workflow_dispatch` on `release.yml` without explicit sign-off from the project owner.
2. **Synchronize All Single-Source Version Locations:**
   - `apps/core-web/src/lib/version.ts` (`SYNAPSE_SEMVER = "X.Y.Z"`)
   - `apps/core-web/package.json` (`"version": "X.Y.Z"`)
   - `packages/mcp-server/package.json` (`"version": "X.Y.Z"`)
   - `apps/core-gateway/main.go` (`/healthz` `"version": "vX.Y.Z"`)
   - `agents/axon/cmd/axon/main.go` (`version = "vX.Y.Z"`)
   - `SECURITY.md` (supported branch `X.Y.x`) and `CHANGELOG.md` (`## [vX.Y.Z]`)
   - Build ldflags in `.github/workflows/ci.yml`, `containers/core/Dockerfile`, and `containers/muscle/Dockerfile`.
3. **Check MCP Entrypoint Parity:** Ensure `cmp apps/core-web/mcp-stdio.mjs packages/mcp-server/index.mjs` exits `0` (until `P5` consolidates MCP in Go).
4. **Verify PR Dry-Run Pipeline:** Open a PR against `main`; `release.yml` runs on pull requests with `PUBLISH=false`, building `axon` (`linux`/`darwin` `amd64`+`arm64`), `core-gateway` (`linux` `amd64`+`arm64`), and `SHA256SUMS.txt`. Both images are built with the `docker-container` Buildx driver, provenance, and an SBOM, exported as OCI archives, and checked by `playbooks/scripts/verify-oci-attestations.py`. The pull request does not push to GHCR and does not create a GitHub Release or git tag.
5. **Future Single-Binary Packaging (`TODO(P2)`):** Add `.deb`/`.rpm` packaging (`nfpm`), cryptographic signing (`cosign` or `minisign`, `E17`), and the `< 5 min` fresh-VM CI acceptance test in `P2`.

## Guardrails

- Never weaken the `>= 90.0%` Go per-package coverage gate or `< 500` Go / `< 600` TS line limits.
- Never alter `release.yml` `GITHUB_TOKEN` permissions (`contents`, `packages`, `id-token`, `attestations`) without explicit owner instruction.
- Never push tags or commits directly to `main` unapproved.

## Verification

- `cd apps/core-web && npm ci && npm audit --audit-level=high && npx tsc --noEmit && npm test && npm run build` (Test `23` asserts version parity).
- `bash playbooks/scripts/verify-go-coverage.sh` and `node --check packages/mcp-server/index.mjs`.
- Green `Synapse CI & Release Verification` and `Synapse Release` checks on the PR.

## Status

Active for `v2.5.x` verification; single-binary installer packaging and cryptographic signing steps marked `TODO(P2)`.
