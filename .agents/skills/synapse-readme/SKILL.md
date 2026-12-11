---
name: synapse-readme
description: Maintain the calm, human-readable README.md, .mmd-sourced Light/Dark SVG diagrams (docs/readme/diagrams/ via readme:diagrams), English dark-theme product screenshots (docs/readme/shots/ via readme:shots), deterministic social-preview SVG (docs/readme/social-preview.svg via readme:svgs), and GitHub repository metadata (.github/repo-settings.json via repo:check / repo:apply). Load on demand for README, documentation, UI layout, release, or repository metadata changes, and verify on every task run.
---

# Synapse README, Light/Dark Diagram SVGs, English Screenshots, Social-Preview SVG & Repository Metadata

## When to use

Load on demand whenever editing [`README.md`](../../../README.md), [`docs/CAPABILITIES.md`](../../../docs/CAPABILITIES.md), [`docs/INSTALL.md`](../../../docs/INSTALL.md), [`docs/DEVELOPMENT.md`](../../../docs/DEVELOPMENT.md), [`docs/ROADMAP.md`](../../../docs/ROADMAP.md), [`docs/readme/`](../../../docs/readme/), [`scripts/readme/`](../../../scripts/readme/), [`.github/repo-settings.json`](../../../.github/repo-settings.json), [`scripts/repo/github-settings.mjs`](../../../scripts/repo/github-settings.mjs), visible Control Center UI views, or release/version metadata. Every task run must evaluate `README.md` against this skill (`README-Check`: prose, `.mmd`/SVG diagrams, `readme:svgs`, and `readme:shots`) and execute `cd apps/core-web && npm run repo:check` (`GitHub-Settings-Check`).

## 1. Structure & Tone (`README.md`)

- **Tone & Prose Discipline:** Calm, concrete, human-readable English in active voice (`<= 150` lines total, target `90`–`130` lines; sentences `<= 30` words; avoid more than `2` backtick spans per prose sentence). Zero emojis in headings or prose, zero marketing clichés, zero forced triads or `"not only X, but Y"` contrasts, and zero unverified claims. Deep technical reference material belongs in `docs/{CAPABILITIES,INSTALL,DEVELOPMENT}.md`.
- **Evidence Requirement:** Every capability, tool count, port, flag, protocol, or metric in `README.md` must have a direct proof in repository source code. Omit claims without code proof or mark roadmap items explicitly as planned when backed by [`docs/ROADMAP.md`](../../../docs/ROADMAP.md).
- **Clean-Room & Environment Boundary:** Never include public server IPs, real hostnames or domains (beyond `<YOUR_CORE_DOMAIN>` and `github.com` links), tokens, secrets, Windows drive paths (`C:\`), or personal workstation paths. Loopback addresses (`127.0.0.1`, `localhost`) are allowed. Developer and Termux `proot-distro` setups live in [`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md).
- **Mandatory 11-Section Layout (Exact Order):**
  1. **Title & Single-Sentence Summary:** `# Synapse` followed by a single sentence (`<= 350` characters) matching `description` in `.github/repo-settings.json` verbatim.
  2. **Badges:** Exclusively GitHub-native Actions workflow badges (`ci.yml` and `release.yml`, `1`–`4` badges total; zero `shields.io` or third-party badges).
  3. **`## Product Preview`:** One to two factual sentences noting that the preview shows the English dark-theme UI (with German also available per `LOCALE_REGISTRY` in `src/lib/i18n.tsx`), followed by `<picture>` elements switching by viewport width (`media="(max-width: 640px)"` for `390` px mobile, `<img>` for `1440` px desktop, `alt >= 25` chars mentioning `"English"` and `"dark theme"`).
  4. **`## What Synapse Does`:** `4`–`6` single-sentence bullets in plain language (`<= 2` backtick terms each) plus a link to [`docs/CAPABILITIES.md`](../../../docs/CAPABILITIES.md).
  5. **`## How It Fits Together`:** Single Light/Dark `<picture>` SVG architecture diagram (`./docs/readme/diagrams/architecture-{dark,light}.svg` from `scripts/readme/diagrams/architecture.mmd`, `alt >= 25` chars) plus `2`–`4` sentences stating key ports and protocols.
  6. **`## Quick Start`:** Checksum-verified `deploy-core.sh` commands, silent-token HTTPS `install-axon.sh` enrollment commands, and a short pointer to [`docs/INSTALL.md`](../../../docs/INSTALL.md).
  7. **`## Status and Roadmap`:** Active version (`apps/core-web/package.json`, `ui/package.json`, `apps/core-web/src/lib/version.ts`) and Strangler Stage 1 status in `3`–`5` sentences without an inline diagram (the Strangler progress SVG diagram lives in [`docs/ROADMAP.md`](../../../docs/ROADMAP.md)).
  8. **`## Security at a Glance`:** `3`–`5` short bullets (default-on RBAC auth, autonomy tiers, `module.v1` isolation, Pre-Flight Checkpoints and audit chain, zero inbound node ports) plus links to `docs/CAPABILITIES.md` (which embeds the security SVG diagram) and `SECURITY.md`.
  9. **`## Development and CI`:** `4`–`6` sentences covering single-PR merge-commit workflow, required checks, follow-up `E2E` / `Fresh-VM` / `R11-Load` jobs, and owner-only tags without an inline diagram (the CI/release SVG diagram lives in [`docs/DEVELOPMENT.md`](../../../docs/DEVELOPMENT.md)), plus links to `docs/DEVELOPMENT.md` and [`docs/ENVIRONMENTS.md`](../../../docs/ENVIRONMENTS.md).
  10. **`## Documentation`:** Compact grouped links to `docs/`, `SECURITY.md`, `architecture/`, `memory/`, `AGENTS.md`, `CONTRIBUTING.md`, `PRIVACY.md`, and `CHANGELOG.md`.
  11. **`## License`:** Concise reference to [`LICENSE`](../../../LICENSE) without altering license terms.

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

## 3. Mermaid Graphic Diet, Light/Dark Diagram SVGs & Social-Preview SVG Rules

- **Mermaid Graphic Diet (`scripts/readme/diagrams/*.mmd`) & Rendered SVGs (`docs/readme/diagrams/`):**
  - Neither `README.md` nor any `docs/*.md` file may contain raw ```` ```mermaid ```` fences. Canonical diagram sources live in `scripts/readme/diagrams/<name>.mmd` (`flowchart LR` or `flowchart TB`) and render to `docs/readme/diagrams/<name>-{light,dark}.svg` via `cd apps/core-web && npm run readme:diagrams` (`scripts/readme/render-diagrams.mjs`).
  - Include `accTitle:` and `accDescr:` (one short screen-reader sentence) in every `.mmd` file; the renderer converts them into `<title>` and `<desc>` inside the SVG (`role="img"`, `aria-labelledby`).
  - Keep `5`–`7` unique nodes in `README.md` diagrams (`architecture.mmd`) and `3`–`7` in `docs/*.md` diagrams (`security.mmd`, `ci-release.mmd`, `strangler-roadmap.mmd`), declared as `ID["Label"]` with `2`–`4` words and `<= 32` characters per node label.
  - Use `-->` (active/completed) or `-.->` (optional/planned) edges with optional `|Label|` of at most `2` words.
  - Never put `/`, `:digits` (ports), file extensions (`.go`, `.ts`, `.md`, `.json`, `.sh`), IPs, URLs, backticks, trailing sentence punctuation, emojis, `subgraph`, `style`, `classDef`, or `linkStyle` inside `.mmd` sources.
  - Rendered SVGs derive all colors from `--syn-*` tokens in `apps/core-web/src/ui/theme.css` (`>= 4.5:1` WCAG 2.1 AA contrast for `--fg`/`--bg` and `--muted`/`--bg`), round node corners (`rx="8"`), omit external `@import`/scripts/images, stay within `viewBox` width `150..900` and `<= 30 KB`, carry a trailing `sha256:<hex>` source stamp verified offline in `tests/readme.test.ts`, and embed via `<picture>` (`prefers-color-scheme: dark` -> `-dark.svg`, `<img src="...-light.svg">`). `README.md` embeds `1`–`2` diagrams (`1` target: `architecture`), and each `.mmd` is embedded once across `README.md` and `docs/*.md`.
- **Directory Layout & Social-Preview SVG (`docs/readme/social-preview.svg`):**
  - `docs/readme/` contains exclusively `diagrams/` (`<name>-{light,dark}.svg`), `shots/` (`*.png`), and `social-preview.svg` (generated deterministically by `scripts/readme/build-svgs.mjs` via `cd apps/core-web && npm run readme:svgs`). Legacy `docs/assets/` must not exist.
  - `social-preview.svg` derives all colors exclusively from `--syn-*` custom properties in [`apps/core-web/src/ui/theme.css`](../../../apps/core-web/src/ui/theme.css) and uses native SVG `<text>` + `<title>`/`<desc>` elements without raster `<image>` embeds.

## 4. When `README.md` and Assets Must Be Updated

Update in the **same pull request** whenever a change:

1. Visibly alters UI layout or styling of a screenshot-covered Control Center view -> regenerate `cd apps/core-web && npm run readme:shots` and inspect all PNGs.
2. Changes architecture, HTTP listeners/ports, CLI flags, `module.v1` supervision, installation/enrollment commands, CI/release workflows, or Strangler roadmap phase status -> update affected `README.md` and `docs/{CAPABILITIES,INSTALL,DEVELOPMENT,ROADMAP}.md` prose, edit `scripts/readme/diagrams/*.mmd`, and run `cd apps/core-web && npm run readme:diagrams` (local step requiring npm registry network access for `npm ci` in an OS temp directory; verified offline via SHA-256 stamp in CI).
3. Bumps the semantic version or edits `.github/repo-settings.json` `description` -> update `README.md` and regenerate `docs/readme/social-preview.svg` via `cd apps/core-web && npm run readme:svgs`.

If none of these triggers apply, leave `README.md` and `docs/readme/` untouched and record `aktualisiert: nein (<konkreter Grund>)` under `README-Check` in the final report.

## 5. GitHub Repository Metadata (`.github/repo-settings.json`)

- **Single Source of Truth:** [`.github/repo-settings.json`](../../../.github/repo-settings.json) defines `description` (verbatim match to sentence 1 of `README.md`, `<= 350` chars), `homepage`, `topics` (lowercase kebab-case, `<= 20`), feature switches, merge-commit-only policy (`allow_merge_commit: true`, `allow_squash_merge: false`, `allow_rebase_merge: false`, `delete_branch_on_merge: true`), security switches (`dependabot_security_updates: false`), and 9 `--syn-*`-derived labels.
- **Verification & Taboos:** Check offline parity via `cd apps/core-web && npm test` and live drift read-only via `cd apps/core-web && npm run repo:check`. Never create `.github/dependabot.yml`, never run `repo:check`/`repo:apply` in CI, only run `repo:apply` on `main` when explicitly instructed, and never touch Branch Protection, rulesets, visibility, secrets/variables, workflow permissions, collaborators, webhooks, deploy keys, or Pages.

## 6. Product Screenshots (`docs/readme/shots/`)

- **Authentic English Dark-Theme Captures Only:** Because `apps/core-web` and `ui/` implement `color-scheme: dark` exclusively and `README.md` is written in English, capture honest English dark-theme screenshots named `<view>-<390|1440>-dark.png` (reserving `-light.png` pairs until a real light theme ships). Never inject fake light CSS or alter app code for screenshots.
- **English Locale & Fail-Fast Language Guard (`scripts/readme/capture-screenshots.mjs`):** Run `cd apps/core-web && npm run readme:shots` against a production standalone server bound to `127.0.0.1` with an isolated `synapse-e2e-data-*` directory, `localStorage["synapse_ui_locale"] = "en"` injected via `context.addInitScript` before first navigation (`locale: "en-US"`, `Accept-Language: "en-US,en;q=0.9"`), synthetic credentials, frozen clock, disabled CSS animations/transitions, `deviceScaleFactor: 1`, and `fullPage: false` at `1440x900` and `390x844`. Before each screenshot, `assertEnglishUi` verifies `document.documentElement.lang === "en"`, `localStorage.synapse_ui_locale === "en"`, visible `"AI Copilot"` and `"Overview"` buttons, and zero `[äöüÄÖÜß]` characters or German UI blocklist words across `innerText`, `placeholder`, `aria-label`, and `title`. Each PNG must stay `<= 450 KB` (`460,800` bytes) and match its filename width in the PNG `IHDR` header; visually verify 100% English UI, zero setup tokens, zero personal/real data, and zero error dialogs before committing. Tests never assert byte-for-byte PNG equality across machines.
- **Termux Serialization:** On Termux, `capture-screenshots.mjs` never runs Playwright natively; it acquires `${TERMUX_BROWSER_LOCK:-$HOME/.cache/termux-proot-browser.lock}` (`flock -w 900 -E 75 -o`), builds and captures inside an isolated `/root/synapse-readme-shots` directory in `proot-distro` Ubuntu using the slim Chromium flags, and copies only `docs/readme/shots/*.png` back to the working tree. `docs/readme/shots/` is the sole allowed path for committed screenshots (`test-results/shots/` stays gitignored).

## 7. Skill Precedence and Writing Workflow

- **Strict Precedence:** `AGENTS.md` / `.agents/rules/*.md` > `synapse-readme` > `humanizer`, `pretty-mermaid` (and any prose/diagram helpers such as `doc-coauthoring`, `hand-drawn-diagrams`).
- **Scope & Execution Guard:** Load `humanizer` and `pretty-mermaid` on demand strictly for `README.md` and `docs/` prose/Mermaid syntax. Never apply them to `AGENTS.md`, `.agents/rules/`, ADRs, `BLACKBOX.md`, `CHANGELOG.md`, source code, code comments, commit messages, or reports; never alter facts, numbers, versions, commands, identifiers, paths, warnings, or the `FORBIDDEN_PHRASES` block; and never run `pretty-mermaid` `scripts/*.mjs` or `npm install` (the sole owner-approved rendering entrypoint is `cd apps/core-web && npm run readme:diagrams`, which runs `npm ci --ignore-scripts --omit=optional` from the pinned skill lockfile in an OS scratch directory outside the repo).
- **6-Step Authoring Workflow:** (1) Prove every claim in source code -> (2) Order sections for a first-time 30-second reader -> (3) Move deep technical reference material to `docs/` -> (4) Apply a prose-only `humanizer` pass (`<= 30` words/sentence) -> (5) Verify the `.mmd` graphic diet, render Light/Dark SVGs via `npm run readme:diagrams` (`--check`), and visually inspect both themes -> (6) Run `tests/readme.test.ts` and `verify-lexicon-completeness.py`.
