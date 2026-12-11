---
name: synapse-readme
description: Maintain the enterprise README.md, deterministic theme-token SVG diagrams (docs/readme/), and GitHub repository metadata (.github/repo-settings.json via repo:check / repo:apply). Load on demand for README, documentation, release, or repository metadata changes, and verify on every task run.
---

# Synapse Enterprise README, Generated SVGs & GitHub Repository Metadata

## When to use

Load on demand whenever editing [`README.md`](../../../README.md), [`docs/readme/`](../../../docs/readme/), [`scripts/readme/build-svgs.mjs`](../../../scripts/readme/build-svgs.mjs), [`.github/repo-settings.json`](../../../.github/repo-settings.json), [`scripts/repo/github-settings.mjs`](../../../scripts/repo/github-settings.mjs), release/version metadata, or public architecture/documentation structure. In addition, every task run must check whether `README.md` requires an update against this skill (`README-Check`) and run `cd apps/core-web && npm run repo:check` (`GitHub-Settings-Check`).

## 1. Structure & Tone (`README.md`)

- **Tone:** Calm, structured, factual enterprise engineering prose in 100% English. Zero emojis in headings, zero marketing superlatives, zero unverified claims, and zero AI filler clichés.
- **Evidence Requirement:** Every capability, tool count, port, protocol, or workflow described in `README.md` must be verifiable in repository source code. Drop any claim without a direct code proof.
- **Clean-Room & Environment Boundary:** Never include public server IPs, real hostnames/domains, tokens, credentials, Windows drive paths (`C:\`), or developer-specific environment paths. Loopback addresses (`127.0.0.1`, `localhost`) with ports are permitted for architecture documentation. Personal workstation and mobile browser-runner setups belong exclusively in [`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md) and are referenced from `README.md` via a single link.
- **Mandatory 10-Section Layout:**
  1. **Title & Single-Sentence Summary:** `# Synapse` followed by a concise one-sentence description (`<= 350` characters) that matches `description` in `.github/repo-settings.json` verbatim.
  2. **Badges:** Only GitHub-native Actions workflow badges — at most **`4` badges** (`ci.yml` and `release.yml`). Never use `shields.io`, npm, M8ven, or static language/stack badges.
  3. **Generated Architecture & Flow Diagrams:** Embedded via `<picture>` (`prefers-color-scheme: dark` + light fallback) from `docs/readme/`:
     - System architecture (`core-web` `:3000`, Go Core `cmd/synapse` `127.0.0.1:8090` with embedded UI, `core-gateway` enrollment `:8081` & internal control `127.0.0.1:8082`, `axon` agent over outbound mTLS 1.3 + Yamux `:8443`, SQLite store/Vault/Audit).
     - Security, RBAC & module isolation (`admin`/`operator` RBAC, session/CSRF/TOTP, `TIER_1`–`TIER_3` + Self-Lockout Guard, `module.v1` supervisor with isolated child processes).
     - CI & release pipeline (`<type>/<slug>` branch -> PR -> 2 required checks -> merge commit -> `main` CI run -> owner-created `vX.Y.Z` tag -> `release.yml` multi-arch binaries, GHCR images, OCI provenance & SBOM attestations).
     - Strangler migration status (`apps/core-web` Next.js -> `cmd/synapse` Go Core across `P2a`/`P2b`/`P2c`–`P7`, strictly derived from [`docs/ROADMAP.md`](../../../docs/ROADMAP.md)).
  4. **Status & Version:** Read directly from [`apps/core-web/package.json`](../../../apps/core-web/package.json), [`ui/package.json`](../../../ui/package.json), and [`apps/core-web/src/lib/version.ts`](../../../apps/core-web/src/lib/version.ts) — never invent or hardcode an unsynchronized version string.
  5. **Quick Start:** Verified deployment and HTTPS `axon` node enrollment steps matching `scripts/deploy-core.sh`, `scripts/install-axon.sh`, and `containers/manage.sh`.
  6. **Project Structure:** Concise one-line entries covering `apps/`, `cmd/`, `internal/`, `modules/`, `ui/`, `agents/`, `playbooks/`, `docs/`, `.agents/`, and `.github/`.
  7. **Tests & Quality Gates:** Concise summary of the enforced local and CI verification commands from `AGENTS.md`.
  8. **Release Process:** Concise summary of tag-driven release verification and pointers to `synapse-release` and `.github/release.yml`.
  9. **Documentation:** Direct links to [`docs/ARCHITECTURE.md`](../../../docs/ARCHITECTURE.md), [`docs/ROADMAP.md`](../../../docs/ROADMAP.md), [`docs/DECISIONS.md`](../../../docs/DECISIONS.md) (`docs/adr/`), [`SECURITY.md`](../../../SECURITY.md), [`docs/contracts/module.v1.md`](../../../docs/contracts/module.v1.md), [`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md), [`docs/REPORT_TEMPLATE.md`](../../../docs/REPORT_TEMPLATE.md), and [`docs/README.md`](../../../docs/README.md).
  10. **License:** Concise reference to [`LICENSE`](../../../LICENSE) without altering license terms.

## 2. Forbidden Marketing Buzzwords (Single Source of Truth)

`README.md` is tested offline by [`apps/core-web/tests/readme.test.ts`](../../../apps/core-web/tests/readme.test.ts), which parses the fenced list below directly from this skill file. None of these case-insensitive phrases may appear in `README.md`:

<!-- FORBIDDEN_PHRASES_START -->
- `seamless`
- `seamlessly`
- `cutting-edge`
- `revolutionary`
- `effortless`
- `effortlessly`
- `next-generation`
- `next-gen`
- `game-changer`
- `game-changing`
- `unlock`
- `supercharge`
- `blazing fast`
- `blazingly fast`
- `world-class`
- `in today's fast-paced`
- `state-of-the-art`
- `best-in-class`
- `unparalleled`
- `empower`
- `magic`
<!-- FORBIDDEN_PHRASES_END -->

## 3. Generated SVG Diagram Rules (`docs/readme/`)

- **Generator Only:** Every SVG under `docs/readme/` is produced deterministically by `scripts/readme/build-svgs.mjs` (`cd apps/core-web && npm run readme:svgs`) using Node.js built-in modules only. Never hand-edit files in `docs/readme/`.
- **Design Tokens Only (`--syn-*`):** `scripts/readme/build-svgs.mjs` parses color values exclusively from [`apps/core-web/src/ui/theme.css`](../../../apps/core-web/src/ui/theme.css) (`--syn-*` custom properties) and derives light/dark surfaces algorithmically from those parsed token values without hardcoding new hex color literals.
- **Light/Dark Pairs & Social Preview:** Emit `-light.svg` and `-dark.svg` pairs for every README diagram (referenced via `<picture>` with meaningful `alt` attributes), plus `docs/readme/social-preview.svg` (`1280x640` dark variant containing the title and single-sentence summary).
- **Accessible Vector Text:** Render labels as native SVG `<text>` elements with `<title>` / `<desc>` metadata — never embed rasterized screenshots or bitmap text-as-image (`<image>` data URIs).

## 4. When `README.md` Must Be Updated

Update `README.md` (and regenerate `docs/readme/*.svg` when diagrams are affected) in the **same pull request** whenever a change:

1. Adds, renames, or removes a public HTTP listener, port, CLI subcommand, or top-level API surface.
2. Introduces, promotes, or retires a `module.v1` module, workspace package, or top-level repository directory.
3. Bumps the repository semantic version or prepares a release.
4. Changes installation, node enrollment, local test/gate commands, or the CI/release workflow.

If none of these triggers apply, leave `README.md` untouched and record `unverändert (<konkreter Grund>)` under `README-Check` in the final report.

## 5. GitHub Repository Metadata (`.github/repo-settings.json`)

- **Single Source of Truth:** [`.github/repo-settings.json`](../../../.github/repo-settings.json) defines the repository `description` (identical to sentence 1 of `README.md`, `<= 350` chars), `homepage`, `topics` (lowercase kebab-case, `<= 20`, all backed by code), feature switches (`has_wiki`, `has_projects`, `has_discussions`, `has_issues`), merge policy (`allow_merge_commit: true`, `allow_squash_merge: false`, `allow_rebase_merge: false`, `delete_branch_on_merge: true`), security switches (`secret_scanning`, `secret_scanning_push_protection`, `dependabot_alerts`, `dependabot_security_updates: false`, `private_vulnerability_reporting`), and the managed repository labels (`security`, `core`, `ui`, `gateway`, `axon`, `ci`, `docs`, `release`, `governance`, with hex colors derived from `--syn-*` tokens and `token` provenance recorded per label).
- **Change & Verification Workflow:**
  1. Edit `.github/repo-settings.json` first (keeping `description` synchronized with `README.md`) and verify offline invariants via `cd apps/core-web && npm test`.
  2. Merge the pull request into `main` after green required checks.
  3. On `main`, apply changes via `cd apps/core-web && npm run repo:apply` (`node ../../scripts/repo/github-settings.mjs --apply`) and confirm drift-free state via `cd apps/core-web && npm run repo:check` (`EXIT 0`). Never run `repo:check` or `repo:apply` inside GitHub Actions CI.
  4. Never create `.github/dependabot.yml` or enable automatic Dependabot security-update PRs (enforces the single-PR-at-a-time rule).
- **GitHub Settings Taboo List (Never Read Secrets or Mutate Any of These):**
  - Branch protection rules and repository rulesets
  - Repository visibility (`public` / `private`)
  - Actions secrets and variables
  - GitHub Actions workflow permissions and runner settings
  - Collaborators, teams, and repository permissions
  - Webhooks and GitHub Apps / integrations
  - Deploy keys
  - GitHub Pages settings
