# Synapse Development, Project Structure, and CI Guide

Back to [README](../README.md) · Documentation index: [docs/README.md](./README.md)

This document lists the repository layout, the sequential local verification gates, the GitHub Actions CI checks, and the owner-gated release process. Workstation, Cloud VM, and Termux `proot-distro` browser setups are documented in [ENVIRONMENTS.md](./ENVIRONMENTS.md).

## Project Structure

- `apps/`: Production `v2.5.1` services `apps/core-web` (Next.js 15 Control Center, Orchestrator, `/api/mcp`) and `apps/core-gateway` (mTLS 1.3 hub `:8443`, PKI, enrollment `:8081`, control `127.0.0.1:8082`).
- `cmd/`: Single-binary Go Core entrypoint (`cmd/synapse`, loopback `127.0.0.1:8090`, `synapse install`, `synapse verify`, `synapse mcp stdio`, `synapse panic`, `synapse update`, `synapse gate`, `synapse usage`, and `synapse module <name>` subcommands).
- `internal/`: Go Core packages (`store`, `vault`, `audit`, `auth`, `api`, `frontdoor`, `projects`, `install`, `minisign`, `modulecontract`, `modules`, `events`, `jobs`, `ui`, `widgetsvc`, `statussvc`, `healthsvc`, `alertsvc`, `logsvc`, `aisvc`, `mcp`, `mcpbridge`, `backupsvc`, `opsguard`, `panicsvc`, `stackssvc`, `deploysvc`, `edgesvc`, `securitysvc`, `stage6svc`, `archivesvc`, `coreupdate`, `gatecheck`, `cockpitsvc`, `probeguard`, and `gateway/{hub,pki,proxy}`).
- `packaging/`: Zero-dependency `.deb` and `.rpm` `nfpm` manifest (`nfpm.yaml`), hardened `synapse.service` unit, and package lifecycle scripts (`ADR-025`).
- `modules/`: Isolated `module.v1` modules (`modules/echo` reference implementation, opt-in `P3a`/`P3b`/`P4`/`P5`/`P6` shadow modules `modules/widgets`, `modules/status`, `modules/health`, `modules/alerts`, `modules/logs`, `modules/ai`, `modules/backup` with Core `0010` / `internal/backupsvc`, opt-in CLI/supervisor, `/api/v2/backups/*`, and bilingual embedded Backups tab per `ADR-026`–`ADR-031`, `modules/panic` `package panicmod` with Core `0012` / `internal/panicsvc`, opt-in CLI/supervisor, standalone no-core `synapse panic` CLI, `/api/v2/panic/*` shadow API, and bilingual embedded Panic shadow tab per `ADR-032`, `P7 Slice 1a–1d` `modules/stacks` with Core `0013` / `internal/stackssvc`, opt-in CLI/supervisor, closed-by-default runtime adapter, `/api/v2/stacks/*` shadow API + webhook, and bilingual embedded Stacks shadow tab per `ADR-034`, `P7 Slice 2a–2d` stateless `modules/deploy` canary & rollback engine with Core `0014` / `internal/deploysvc`, opt-in CLI/supervisor, closed-by-default `TargetApplier`, `/api/v2/deploy/*` shadow API, and bilingual embedded Deploy shadow tab per `ADR-035`, `P7 Slice 3a–3d` stateless `modules/edge` edge control & certificate-monitor engine with Core `0015` / taboo-safe `internal/edgesvc`, opt-in CLI/supervisor, closed-by-default `EdgeApplier`, `/api/v2/edge/*` shadow API, and bilingual embedded Edge shadow tab per `ADR-036`, `P7 Slice 4a–4d` stateless `modules/security` posture/FIM/intrusion/blocklist/`CrowdSec` LAPI engine with Core `0016` / taboo-safe `internal/securitysvc`, opt-in CLI/supervisor, closed-by-default `SecurityApplier`, `/api/v2/security/*` shadow API, and bilingual embedded `SecOps` shadow tab per `ADR-037`, unconditional Core `P7c` Stage 6 `internal/stage6svc` / `internal/mcpbridge` / bilingual embedded `Automation` tab per `ADR-038`, and `P8 Slice 1a–1d` stateless `modules/archive` telemetry rollup, signed audit snapshot & compliance report engine with Core `0018` / taboo-safe `internal/archivesvc`, opt-in CLI/supervisor & `"module:archive"` outbox consumer, `/api/v2/archive*` shadow API, and bilingual embedded `Archive` shadow tab per `ADR-039`, with remaining planned `P8`–`P11` directories).
- `ui/`: Bilingual (`de` and `en`) Vite 6 + React 19 + TypeScript SPA compiled deterministically into `internal/ui/static/` for Go `embed.FS` (`ADR-023`).
- `agents/`: Static Linux node agent (`agents/axon`) with outbound mTLS 1.3 + Yamux client, PTY runner, symlink workspace jail, Self-Lockout Guard, and safe A/B binary slot updater engine (`internal/updater`).
- `packages/`: Dependency-free standalone Node.js Stdio and HTTP MCP server package (`packages/mcp-server`).
- `proto/`: Shared Go wire-framing package (`tunnelv1`, 32 MB max frame) for `core-gateway` and `axon`.
- `containers/`: Local two-container lab (`synapse-core` and `synapse-muscle`) managed via `containers/manage.sh`.
- `cartridges/`: Runtime AI policy Rule Cartridges (`cartridges/*.md`) loaded by the Synapse Orchestrator.
- `scripts/`: Deployment and enrollment scripts (`deploy-core.sh`, `install-axon.sh`), `.deb`/`.rpm` builder (`scripts/packaging/`), Termux runner (`scripts/dev/`), README generators (`scripts/readme/`), and repo check (`scripts/repo/`).
- `playbooks/`: Engineering Standard Operating Procedures and verification scripts (`verify-lexicon-completeness.py`, `verify-go-coverage.sh`, `verify-oci-attestations.py`).
- `architecture/`: Active `v2.5.1` runtime architecture specifications (`00` through `04`).
- `memory/`: Subsystem inventory (`PROJECT_STATE.md`), milestone tracker (`MILESTONES.md`), and chronological engineering log (`BLACKBOX.md`).
- `docs/`: Single-binary rebuild specifications, ADRs (`docs/adr/`), `module.v1` contract, environments, report template, and `docs/readme/` (`hero-banner-{light,dark}.svg`, `social-preview.svg`, `diagrams/*-{light,dark}.svg`, and `shots/*.png`).
- `.agents/`: Single-source governance rules (`.agents/rules/`), generator and lock scripts (`.agents/scripts/`), and SHA-256-pinned agent skills (`.agents/skills/`).
- `.github/`: GitHub Actions workflows, repository metadata source (`repo-settings.json`), release-note categories (`release.yml`), `CODEOWNERS`, and issue/PR templates.

## Sequential Local Quality Gates

Run verification commands sequentially rather than in parallel. File ceilings keep Go `< 500` lines, TS/TSX `< 600` lines (`0` `any`), Python `< 300` lines, docs `< 400` lines, and `AGENTS.md` `<= 70` lines.

```bash
# 1. Formatting, linting & shell hygiene (run formatters only on touched files when modifying existing trees)
gofmt -l cmd internal modules proto apps/core-gateway agents/axon
go vet ./... && go vet -C proto ./... && go vet -C apps/core-gateway ./... && go vet -C agents/axon ./...
cd apps/core-web && npm run lint && cd ../..
shellcheck -S warning .agents/scripts/run-lexicon-hook.sh .githooks/pre-commit scripts/*.sh scripts/dev/*.sh scripts/packaging/*.sh packaging/scripts/*.sh

# 2. Clean-room lexicon, generated agent files, SHA-256 skills lock & governance/hook tests
python3 playbooks/scripts/verify-lexicon-completeness.py
python3 .agents/scripts/render-agent-files.py --check
python3 .agents/scripts/verify-skills-lock.py
python3 -m unittest discover -s .agents/scripts -p 'test_*.py' -v

# 3. Go statement coverage (>= 90.0% across all 62 packages, with -race on Linux/CI)
bash playbooks/scripts/verify-go-coverage.sh

# 4. Embedded Go-Core UI drift check, TypeScript typecheck, unit/ratchet/README tests & production build
cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static && cd ..
cd apps/core-web && npm audit --audit-level=high && npx tsc --noEmit && npm test && npm run build && cd ../..

# 5. Deterministic hero-banner/social-preview & diagram SVGs, docs UI screenshots, Playwright E2E/axe & GitHub metadata check
cd apps/core-web && npm run readme:svgs && git diff --exit-code ../../docs/readme/hero-banner-light.svg ../../docs/readme/hero-banner-dark.svg ../../docs/readme/social-preview.svg
# Local-only diagram rebuild (needs npm registry network access for scratch npm ci; verified offline via SHA-256 in CI):
cd apps/core-web && npm run readme:diagrams && npm run readme:diagrams:check
cd apps/core-web && npm run readme:shots
cd apps/core-web && npm run e2e:smoke && npm run e2e && npm run repo:check

# 6. Embedded Go-Core UI browser check (mandatory after ui/ changes; needs Go plus apps/core-web Playwright + Chromium)
node --test "scripts/ui-check/*.test.mjs"   # unit, TabID-registry drift and real-browser self-tests (also part of cd ui && npm test)
node scripts/ui-check/run.mjs                # or: cd ui && npm run ui:check
```

The embedded UI browser check ([`scripts/ui-check/`](../scripts/ui-check/README.md)) builds a temporary `synapse`, seeds it over `/api/v2`, and checks every view registered in `scripts/ui-check/views.mjs` at `1440`/`390` px in `de`/`en` as admin and operator: WCAG 2.1 AA `axe`, horizontal overflow, text clipping, console errors, and failed requests. It writes `test-results/ui-check/<UTC-timestamp>/{result.json,summary.md,shots/}` plus `test-results/ui-check/latest.{json,md}` (gitignored) and exits `0` when clean, `1` on findings, and `2` on usage, build, or setup errors. Paste `summary.md` into the final report.

## Control Center UI Baseline Captures

While `README.md` uses exclusively `--syn-*` Light/Dark vector SVGs, reproducible English dark-theme Control Center captures (`1440x900` desktop and `390x844` mobile, generated via `cd apps/core-web && npm run readme:shots`) are tracked under `docs/readme/shots/` as an internal UI verification reference:

<picture>
  <source media="(max-width: 640px)" srcset="./readme/shots/dashboard-390-dark.png" />
  <img src="./readme/shots/dashboard-1440-dark.png" alt="Synapse Control Center dashboard in English dark theme showing the topology canvas, sidebar navigation, and Copilot drawer" width="100%" />
</picture>

## CI Workflows and Release Process

Every change ships on a single `<type>/<slug>` branch via pull request against `main` without `--no-verify` or parallel open PRs. Pull requests merge exclusively with a merge commit (`gh pr merge --merge --delete-branch`) once all checks pass:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./readme/diagrams/ci-release-dark.svg" />
  <img src="./readme/diagrams/ci-release-light.svg" alt="Pull requests pass required verification checks before merge commits and owner release tags trigger attested builds" />
</picture>

1. `Go (core-gateway + axon) & Next.js (core-web + mcp-server) Verification` (`ci.yml` required check): Checks clean-room rules, generated agent files, pinned skills, license parity, file-size limits, and ShellCheck. It also runs 4-platform static Go builds, `>= 90.0%` Go coverage across 62 packages, `UI-Drift-Check`, ESLint, `tsc --noEmit`, unit/README tests, Next.js build, and CycloneDX SBOM generation.
2. `Build & Publish Multi-Arch Binaries + GHCR Docker Images` (`release.yml` required check): Cross-compiles release binaries in dry-run mode (`PUBLISH=false`) on pull requests. It exports multi-arch OCI container archives and verifies Buildx provenance and SBOM attestations via `playbooks/scripts/verify-oci-attestations.py`.
3. Follow-up `ci.yml` jobs (must also pass before merge):
   - `E2E`: Runs the Playwright E2E and WCAG 2.1 AA `axe` suite against a production standalone `core-web` server.
   - `Fresh-VM`: Builds `.deb` and `.rpm` packages, bootstraps `synapse.service` via `dpkg -i` and `sudo synapse install` in `< 300 s`, checks `ldd`, and tests Fedora `.rpm` install.
   - `R11-Load`: Runs `SYNAPSE_R11_LOAD=1` (`100,240` mixed SQLite WAL writes across 50 nodes and 4 subprocesses in `<= 60 s`), requiring zero `SQLITE_BUSY` or lost writes.
4. Tagged releases (`vX.Y.Z`, project owner only): After checking version parity ([synapse-release](../.agents/skills/synapse-release/SKILL.md) and [release SOP](../playbooks/02-container-lab-and-release-sop.md)), the project owner pushes an explicit `vX.Y.Z` tag. That tag runs `release.yml` (`PUBLISH=true`) to publish multi-arch binaries, installers, `SHA256SUMS.txt`, attested GHCR images, and categorized release notes ([.github/release.yml](../.github/release.yml)).
