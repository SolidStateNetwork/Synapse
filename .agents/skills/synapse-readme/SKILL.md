---
name: synapse-readme
description: Maintain the product-showcase README.md (zero raster images, expandable <details> depth), --syn-* Light/Dark hero-banner and social-preview SVGs (docs/readme/ via readme:svgs), .mmd-sourced Light/Dark diagram SVGs (docs/readme/diagrams/ via readme:diagrams), internal English dark-theme UI screenshots in docs (docs/readme/shots/ via readme:shots), and GitHub repository metadata (.github/repo-settings.json via repo:check / repo:apply). Load on demand for README, documentation, UI layout, release, or repository metadata changes, and evaluate relevance on every task run.
---

# Synapse Product-Showcase README, `--syn-*` Light/Dark SVGs, Docs Screenshots & Repository Metadata

## When to use

Load on demand whenever editing [`README.md`](../../../README.md), [`docs/CAPABILITIES.md`](../../../docs/CAPABILITIES.md), [`docs/INSTALL.md`](../../../docs/INSTALL.md), [`docs/DEVELOPMENT.md`](../../../docs/DEVELOPMENT.md), [`docs/ROADMAP.md`](../../../docs/ROADMAP.md), [`docs/readme/`](../../../docs/readme/), [`scripts/readme/`](../../../scripts/readme/), [`.github/repo-settings.json`](../../../.github/repo-settings.json), [`scripts/repo/github-settings.mjs`](../../../scripts/repo/github-settings.mjs), visible Control Center UI views, or release/version metadata. Every task run must evaluate relevance and record its impact decision. Validate affected prose and offline evidence; regenerate only affected assets using the triggers in section 4. Run live `cd apps/core-web && npm run repo:check` only when repository metadata is affected or explicitly requested, not for unrelated or read-only chat.

## 1. Product-Showcase Structure, Zero-Raster Policy & Tone (`README.md`)

- **Mandatory Authoring Pipeline:** `copywriting` (product-showcase structure, clear visitor outcomes before implementation mechanics) -> `humanizer` (calm, factual, active-voice English with zero exclamation points, zero emojis, zero em-dashes `—`, zero forced triads, zero negation lists, and zero `"not X, but Y"` contrasts) -> `pretty-mermaid` (`npm run readme:diagrams`) and `readme:svgs` (`npm run readme:svgs`) (exclusively `--syn-*` Light/Dark SVGs `<= 900 px` in `README.md`).
- **Zero-Raster Policy & Line Budget:** `README.md` must stay `<= 220` lines total (including GitHub-native `<details><summary>...</summary>...</details>` blocks so the collapsed first-visit view stays brief and calm; prose sentences `<= 30` words). `README.md` embeds **zero raster images** (`*.png`, `*.jpg`, `*.jpeg`, `*.webp`, `*.gif`) and **zero raw ```` ```mermaid ```` fences**. Reproducible English dark-theme screenshots (`docs/readme/shots/dashboard-{1440,390}-dark.png`) stay in the repo for UI proof and are referenced in [`docs/DEVELOPMENT.md`](../../../docs/DEVELOPMENT.md).
- **Evidence & Clean-Room Boundary:** Every capability, tool count, port, flag, protocol, or metric in `README.md` must be backed by repository source code (or marked planned per [`docs/ROADMAP.md`](../../../docs/ROADMAP.md)). Never include public server IPs, real hostnames/domains (beyond `<YOUR_CORE_DOMAIN>` and `github.com`), tokens, secrets, Windows drive paths (`C:\`), or personal workstation paths (`127.0.0.1` and `localhost` allowed).
- **Mandatory 8-Section Product-Showcase Layout (Exact H2 Order):**
  1. **Hero Banner, Title, Summary & Badges:** `<picture>` embedding `./docs/readme/hero-banner-{dark,light}.svg` (`viewBox="0 0 900 220"`, `alt >= 25` chars), `# Synapse`, a single-sentence summary (`<= 350` chars) matching `.github/repo-settings.json` `description` verbatim, and `1`–`4` GitHub-native Actions workflow badges (`ci.yml`, `release.yml`; zero `shields.io` or third-party badges).
  2. **`## Why Synapse`:** `3` short problem/solution paragraphs for first-time visitors without prior context (zero-port outbound Linux fleet control; shared 42-tool inventory across Copilot, `/api/mcp`, and Stdio; deterministic autonomy tiers, Pre-Flight Checkpoints, and tamper-evident audit logs instead of unchecked root access).
  3. **`## From Core Deployment to Managed Fleet`:** `<picture>` embedding `./docs/readme/diagrams/operator-workflow-{dark,light}.svg` (`alt >= 25` chars), followed by `4` compact product modules (`###` heading + `1`–`2` calm visible sentences + `<details><summary>...</summary>...</details>` technical breakdown):
     - ``### Zero-Port Outbound Node Agents (`axon`)``
     - `### Control Center and 42-Tool MCP Server`
     - `### Deterministic Guardrails, Checkpoints, and Audit`
     - ``### Supervised Go Core and Isolated Modules (`v2.5.1`)``
  4. **`## Under the Hood`:** `<picture>` embedding `./docs/readme/diagrams/architecture-{dark,light}.svg` (`alt >= 25` chars) plus a compact overview table (`Version 2.5.1`, stack, runtime and `.deb`/`.rpm` packaging, Strangler Stage 1 status with `P2a` through `P2c` completed and `P3` through `P7` in [`docs/ROADMAP.md`](../../../docs/ROADMAP.md)).
  5. **`## Quick Start`:** Copyable checksum-verified `deploy-core.sh` block, copyable silent-token (`read -r -s` + `SYNAPSE_JOIN_TOKEN`) HTTPS `install-axon.sh` block, and link to [`docs/INSTALL.md`](../../../docs/INSTALL.md).
  6. **`## For Developers`:** Expandable `<details>` blocks for **`Security at a Glance`** (compact bullets + links to [`docs/CAPABILITIES.md`](../../../docs/CAPABILITIES.md) and [`SECURITY.md`](../../../SECURITY.md)) and **`Development, Coverage, and CI Workflow`** (single-PR merge-commit workflow, `ci.yml` `>= 90.0%` Go coverage, `release.yml` dry-run attestations, `E2E` / `Fresh-VM` / `R11-Load` jobs, owner-only tags, and links to [`docs/DEVELOPMENT.md`](../../../docs/DEVELOPMENT.md) and [`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md)).
  7. **`## Documentation`:** Calm grouped index linking `docs/`, `SECURITY.md`, `architecture/`, `memory/`, `AGENTS.md`, `CONTRIBUTING.md`, `PRIVACY.md`, and `CHANGELOG.md`.
  8. **`## License`:** Concise reference to [`LICENSE`](../../../LICENSE) (`Synapse Source-Available Non-Commercial License`).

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

## 3. `--syn-*` Hero-Banner, Social-Preview & `.mmd` Light/Dark Diagram SVG Rules

- **Hero-Banner & Social-Preview SVGs (`scripts/readme/build-svgs.mjs` via `npm run readme:svgs`):**
  - `docs/readme/` contains exclusively `hero-banner-light.svg` (`viewBox="0 0 900 220"`), `hero-banner-dark.svg` (`viewBox="0 0 900 220"`), `social-preview.svg` (`viewBox="0 0 1280 640"`), `diagrams/` (`<name>-{light,dark}.svg`), and `shots/` (`*.png`). Legacy `docs/assets/` must not exist.
  - All SVGs derive colors exclusively from `--syn-*` custom properties in [`apps/core-web/src/ui/theme.css`](../../../apps/core-web/src/ui/theme.css) (`0` raw hex literals in generator scripts, `>= 4.5:1` WCAG 2.1 AA text contrast, `rx="8"` rounded cards/pills, `<title>`/`<desc>` with `role="img"`, zero `<script>`/`<image>`/`<foreignObject>`/`@import`/external URLs).
- **Mermaid Graphic Diet (`scripts/readme/diagrams/*.mmd`) & Rendered SVGs (`docs/readme/diagrams/`):**
  - Neither `README.md` nor any `docs/*.md` file may contain raw ```` ```mermaid ```` fences. Canonical sources live in `scripts/readme/diagrams/<name>.mmd` (`flowchart LR` or `flowchart TB`) and render to `docs/readme/diagrams/<name>-{light,dark}.svg` via `cd apps/core-web && npm run readme:diagrams` (`--check` verifies zero drift).
  - Every `.mmd` file declares `accTitle:` and `accDescr:`, keeps `5`–`7` unique nodes for `README.md` diagrams (`operator-workflow.mmd`, `architecture.mmd`) and `3`–`7` for `docs/*.md` diagrams (`security.mmd`, `ci-release.mmd`, `strangler-roadmap.mmd`), uses `ID["Label"]` with `2`–`4` words (`<= 32` chars; `2`–`3` words preferred in `operator-workflow.mmd`), `-->` or `-.->` edges (`<= 2`-word `|Label|`), and zero `/`, `:port`, file extensions, IPs, URLs, backticks, trailing punctuation, emojis, `subgraph`, `style`, `classDef`, or `linkStyle`.
  - Rendered diagram SVGs use `--syn-*` Light/Dark palettes (`>= 4.5:1` WCAG 2.1 AA contrast), `rx="8"` rounded node corners, `viewBox` width `150..900`, `<= 30 KB`, and a trailing `sha256:<hex>` source stamp verified offline in `tests/readme.test.ts`. `README.md` embeds exactly the `3` `<picture>` SVG pairs (`hero-banner`, `operator-workflow`, `architecture`), and each `.mmd` is embedded once across `README.md` and `docs/*.md`.

## 4. When `README.md` and Assets Must Be Updated

Update in the **same pull request** whenever a change:

1. Visibly alters UI layout or styling of a screenshot-covered Control Center view -> regenerate `cd apps/core-web && npm run readme:shots` (referenced in `docs/DEVELOPMENT.md`) and inspect all PNGs.
2. Changes architecture, HTTP listeners/ports, CLI flags, `module.v1` supervision, installation/enrollment commands, CI/release workflows, or Strangler roadmap phase status -> review the corresponding claims in `README.md` and `docs/{CAPABILITIES,INSTALL,DEVELOPMENT,ROADMAP}.md`. Update only affected claims. Edit and regenerate only diagrams whose depicted content changes; a documentation-only reference correction does not trigger diagram rendering.
3. Bumps the semantic version or edits `.github/repo-settings.json` `description` -> update `README.md` and regenerate `hero-banner-{light,dark}.svg` + `social-preview.svg` via `cd apps/core-web && npm run readme:svgs`.

If none of these triggers apply, leave `README.md` and `docs/readme/` untouched and record `aktualisiert: nein (<konkreter Grund>)` under `README-Check` in the final report. Separate screenshot capture, automated axe checks, and visual inspection with evidence paths. If image capability or the permitted environment is unavailable, report `übersprungen (<Umgebung>: <Grund>)` for that step and name the outstanding reviewer/environment; captured PNGs never imply visual inspection.

## 5. GitHub Repository Metadata (`.github/repo-settings.json`)

- **Single Source of Truth:** [`.github/repo-settings.json`](../../../.github/repo-settings.json) defines `description` (verbatim match to sentence 1 after `# Synapse` in `README.md`, `<= 350` chars), `homepage`, `topics` (lowercase kebab-case, `<= 20`), feature switches, merge-commit-only policy (`allow_merge_commit: true`, `allow_squash_merge: false`, `allow_rebase_merge: false`, `delete_branch_on_merge: true`), security switches (`dependabot_security_updates: false`), and 9 `--syn-*`-derived labels.
- **Verification & Taboos:** Check offline parity via `cd apps/core-web && npm test` and live drift read-only via `cd apps/core-web && npm run repo:check`. Never create `.github/dependabot.yml`, never run `repo:check`/`repo:apply` in CI, only run `repo:apply` on `main` when explicitly instructed, and never touch Branch Protection, rulesets, visibility, secrets/variables, workflow permissions, collaborators, webhooks, deploy keys, or Pages.

## 6. Internal Docs Product Screenshots (`docs/readme/shots/`)

- **Authentic English Dark-Theme Captures (`docs/DEVELOPMENT.md` Only, Zero Raster in `README.md`):** Capture honest English dark-theme screenshots (`<view>-<390|1440>-dark.png`, `<= 450 KB`, matching PNG `IHDR` widths) via `cd apps/core-web && npm run readme:shots` (`scripts/readme/capture-screenshots.mjs` with `localStorage["synapse_ui_locale"] = "en"`, `assertEnglishUi`, and Termux `~/.cache/termux-proot-browser.lock` `flock` into `/root/synapse-readme-shots`). Reference committed `docs/readme/shots/*.png` in `docs/DEVELOPMENT.md`, never in `README.md`.

## 7. Skill Precedence and Writing Workflow

- **Strict Precedence:** `AGENTS.md` / `.agents/rules/*.md` > `synapse-readme` > `copywriting`, `humanizer`, `pretty-mermaid` (and any prose/diagram helpers such as `doc-coauthoring`, `hand-drawn-diagrams`).
- **Scope & Execution Guard:** Load `copywriting`, `humanizer`, and `pretty-mermaid` on demand strictly for `README.md` and `docs/` prose/Mermaid syntax. Never apply them to `AGENTS.md`, `.agents/rules/`, ADRs, `BLACKBOX.md`, `CHANGELOG.md`, source code, comments, commit messages, or reports; never alter facts, numbers, versions, commands, identifiers, paths, warnings, or `FORBIDDEN_PHRASES`; and never run `pretty-mermaid` `scripts/*.mjs` or `npm install` (sole approved entrypoint: `cd apps/core-web && npm run readme:diagrams` in an OS scratch dir).
- **Authoring Workflow:** (1) Prove every claim in source code -> (2) Structure value-first presentation with `copywriting` and `<details>` depth -> (3) Run `humanizer` prose pass (`0` `!`, `0` emojis, `0` `—`, `<= 30` words/sentence) -> (4) Render `--syn-*` SVGs via `npm run readme:svgs` and `npm run readme:diagrams` (`--check`) and inspect PNG previews -> (5) Verify `tests/readme.test.ts` and `verify-lexicon-completeness.py`.
