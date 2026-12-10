# ADR-019: Unify Go Toolchain on Current Stable Release (`1.27.5`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `E14`, `R13`, `Z8`

## Context

Prior to slice `P1b`, the repository split its Go toolchain declarations across two versions: `go.work`, `proto/go.mod`, `apps/core-gateway/go.mod`, and `agents/axon/go.mod` declared `go 1.23.0` while the three Go builder Dockerfiles (`apps/core-gateway/Dockerfile`, `containers/core/Dockerfile`, `containers/muscle/Dockerfile`) used `golang:1.23-alpine`, whereas GitHub Actions (`.github/workflows/ci.yml` and `.github/workflows/release.yml`) ran Go `1.24`. That split had already caused compatibility friction in `BB-021` (`testing.T.Context`) and risked subtle compiler, `go vet`, standard-library, or coverage drift between container builds and CI. Separately, risk `R13` noted that an evaluated optional third-party module (`github.com/maximhq/bifrost/core`) declares `go 1.27.4`.

## Decision

Unify the entire repository on a single, exact, patch-pinned stable Go toolchain version (`1.27.5` as of `2026-12-10`) across every Go declaration and builder without adding `toolchain` directives or altering `require` blocks or `go.sum` files:

1. **Workspace & Modules:** `go.work`, `proto/go.mod`, `apps/core-gateway/go.mod`, and `agents/axon/go.mod` set `go 1.27.5`.
2. **Container Builders:** `apps/core-gateway/Dockerfile`, `containers/core/Dockerfile`, and `containers/muscle/Dockerfile` pin `golang:1.27.5-alpine`.
3. **CI & Release Workflows:** `.github/workflows/ci.yml` and `.github/workflows/release.yml` set `go-version: "1.27.5"`.
4. **Toolchain Bump Procedure:** Future Go updates happen in one atomic pull request that updates all files listed above, the toolchain matrix in [`../DEPENDENCIES.md`](../DEPENDENCIES.md), and version references in repository documentation, gated on the `>= 90%` Go race/coverage check across all packages and green container builds in CI.
5. **External Add-On Boundary & Legacy Builders:** `Bifrost` remains strictly an optional external out-of-process add-on (`R13` is defused because `1.27.5 >= 1.27.4`, while in-process embedding remains unplanned per `ADR-009`). The earlier `BB-021` intent of preserving compilation on Go `1.23` is superseded; Go `1.23` and `1.24` builders are no longer supported.

## Consequences

- Guarantees identical Go compiler, standard-library, `go vet`, `-race`, and statement-coverage behavior across local developers, Docker image builds, CI verification, and multi-arch release binaries.
- Resolves `E14` and defuses `R13` without introducing new Go module dependencies.
- Requires contributors and container environments building from source to use Go `1.27.5+`.

## Alternatives Considered

- **Unify on Go `1.24`:** Rejected because `1.27.5` is the active upstream stable release receiving current security and runtime fixes and already satisfies the `>= 1.27.4` floor identified in `R13`.
- **Keep the `1.23` (`go.mod`) / `1.24` (CI) split:** Rejected because diverging build and verification toolchains mask version-specific regressions and force manual stdlib workarounds.
