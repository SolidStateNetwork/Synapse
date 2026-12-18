### [BB-021] 2026-12-08 20:15 (UTC) – [ARCH-LEXICON / v2.5.0] Repair GitHub Actions CI and Release Workflows
- **Actor:** Cursor Grok 4.7
- **Type:** `TEST`
- **Affected Modules:** `ARCH-LEXICON` | `CORE-WEB`
- **Goal / Context:** The latest `ci.yml` run on `main` failed because the v2.5.0 governance rename in `AGENTS.md` (`Strict Single-Repository Isolation`) no longer matched the stale assertion `Strict Single-Repository Scope`. Both workflows also drifted from the current toolchain and from the 90% Go coverage gate.
- **Completed Steps:**
  1. Updated the version-parity assertion in `apps/core-web/src/__tests__/api-routes.test.ts` to require `Strict Single-Repository Isolation` and the sibling-directory rule. Replaced `t.Context()` in `agents/axon/internal/tunnel/identity_test.go` with `context.Background()` so the Go 1.23 module still compiles (`testing.T.Context` exists only in Go 1.24).
  2. Moved the Go race and `>= 90%` per-package gate into `playbooks/scripts/verify-go-coverage.sh`, and made a non-zero `go test` status fail the gate even when a coverage percentage is still printed.
  3. Updated `.github/workflows/ci.yml` to Node 24 actions (`actions/checkout@v7`, `actions/setup-go@v7`, `actions/setup-node@v7`), Go 1.24 module caching, ShellCheck on `scripts/`, and read-only `contents` permission. Removed the tag-only `release-binaries` job so it no longer races with `.github/workflows/release.yml` on the same GitHub Release.
  4. Updated `.github/workflows/release.yml` to the same Go 1.24 / 90% gate, rejected non-semver publish tags, and added a pull-request path that builds binaries and both Docker images with `push: false`. Publishing still uses `secrets.GITHUB_TOKEN` only, and only for `v*.*.*` tags or `workflow_dispatch`.
  5. Removed deprecated `devIndicators.appIsrStatus` and `devIndicators.buildActivity` from `apps/core-web/next.config.ts`. Next.js 15.5 ignores both keys and warned on every production build.
- **Verification:** `python3 playbooks/scripts/verify-lexicon-completeness.py` (PASSED), `shellcheck -S warning` (0 warnings), `bash playbooks/scripts/verify-go-coverage.sh` (11/11 packages `>= 90.0%`, tunnel `90.2%`), `npm test` (`59/59`), `npx tsc --noEmit` (0 errors), `npm audit --audit-level=high` (exit 0), and `npm run build` (exit 0). Docker image publish is not run locally; pull requests build both images with `push: false`.
