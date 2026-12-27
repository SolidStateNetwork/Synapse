# `scripts/ui-check/` — Embedded UI Browser Check

One committed command for the mandatory browser verification of the embedded Go Core UI (`ui/` → `internal/ui/static/`). It replaces ad-hoc scratch scripts: every run visits the same registered views, captures full-page screenshots, runs `axe-core` with the WCAG 2.1 AA tags (`wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`), measures horizontal overflow and text clipping, and records console errors and failed requests.

`apps/core-web` keeps its own suite (`cd apps/core-web && npm run e2e:smoke` / `npm run e2e`). This script only reuses the Playwright and `@axe-core/playwright` packages installed there (resolved with `createRequire`), so it adds no dependencies.

## Commands

```bash
node scripts/ui-check/run.mjs                 # full matrix (repository root)
cd ui && npm run ui:check                     # same, via ui/package.json
node scripts/ui-check/run.mjs --views widgets,status --widths 390 --langs de
node --test "scripts/ui-check/*.test.mjs"     # unit, registry-drift and real-browser self-tests
```

Prerequisites: Go (for the default build), `cd apps/core-web && npm ci` and `npx playwright install chromium`.

## What a default run does

1. Warns (never rebuilds) when `ui/src` is newer than `internal/ui/static/index.html`; `--build-ui` runs `cd ui && npm ci && npm run build` first.
2. Starts loopback-only fake runtime servers (`127.0.0.1:0`): `core-gateway`, OpenAI-compatible LLM, Proxmox Backup Server, Docker runtime (`SYNAPSE_STACKS_FAKE_RUNTIME_URL`), deploy target (`SYNAPSE_DEPLOY_FAKE_RUNTIME_URL`), edge applier & Class `(c)` adapter probes (`SYNAPSE_EDGE_FAKE_RUNTIME_URL`, `SYNAPSE_EDGE_ALLOW_LOOPBACK_HTTP=1`), security applier & `CrowdSec` LAPI (`SYNAPSE_SECURITY_FAKE_RUNTIME_URL`, `SYNAPSE_SECURITY_ALLOW_LOOPBACK_HTTP=1`), Stage 6 applier + strict `/approval/verify` (`SYNAPSE_STAGE6_FAKE_APPLIER_URL`), and Cockpit runtime + `LiteLLM` gateway (`SYNAPSE_COCKPIT_FAKE_RUNTIME_URL`, `SYNAPSE_COCKPIT_ALLOW_LOOPBACK_HTTP=1`), builds `CGO_ENABLED=0 go build -o <tmp>/synapse ./cmd/synapse` (outside the repository), and starts it with `--listen 127.0.0.1:0 --data-dir <tmp> --modules echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks,deploy,edge,security,archive --gateway-control-url <fake-gateway>`.
3. Captures the first-start setup view, then completes `POST /api/v2/auth/setup` with the one-time token and creates `admin` and `operator` accounts with random per-run passwords (never printed or written to the report).
4. Seeds fixtures over `/api/v2` across all modules and unconditional Stage 6 Core using RFC 5737/3849 and `*.example.invalid` / `127.0.0.1` clean-room values (including host telemetry, workspace log fixture, widgets, status pages, health monitors, alerts/silences/briefing, logs queries/bookmarks, AI provider/budget/chat/MCP key, backup policies/run/PBS verify/drill, panic nodes via zero-sleep RFC 6238 TOTP, stacks, deploy pipelines/releases/canary/rollback, edge adapters/routes/DNS/certs, security LAPI target/probe, FIM baseline/drift eval, blocklist entry, intrusion burst findings, posture score, archive retention policies, rollups, signed/verified audit snapshot starting from the earliest `archive.policy.created` entry, scrubbed compliance report, Stage 6 deployed blueprint, playbook + rotated webhook secret + DAG run, `https://` system-update plan, node tier, custom cartridge, clean-room lexicon doc, and Cockpit services/reload checkpoint, upgrade plan, probed write-only `LiteLLM` gateway, and persisted `N2` usage export). Per-run secrets stay strictly in memory for DOM leak checks (`X-Api-Key`, `Bearer`, `PBSAPIToken`, `syn_whk_`, `syn_pwh_`, `syn_bp_`, archive report notes secret, TOTP seeds, `LiteLLM` key, and fake URLs).
5. For every width × language × role it opens a fresh browser context (dark scheme, reduced motion, UTC, `localStorage` `synapse_ui_lang`/`synapse_ui_locale`), signs in through the login form, and visits all `69` registered views (`93` role-view pairs × `4` width×lang = **`372` total checks**) in [`views.mjs`](./views.mjs) including `deploy*`, `edge*`, `secops*`, `automation*`, `archive`/`archive-edit`/`archive-confirm`, `readiness`/`readiness-stage`/`readiness-confirm`, and `cockpit`/`cockpit-edit`/`cockpit-confirm`.
6. Stops the browser, server, and fake servers and deletes the temp directory (also on `SIGINT`/`SIGTERM`).

The operator run records admin-only tabs (`enroll`, `audit`) under `expectedAbsent` and validates `15` RBAC checks (`roleChecks`, ending with `deploy-role-rbac`, `edge-role-rbac`, `secops-role-rbac`, `automation-role-rbac`, `archive-role-rbac`, `readiness-role-rbac`, and `cockpit-role-rbac`) verifying identical read-only tables, zero mutating controls (except `archive` dual-role report export, `readiness` dual-role gate report export, and `cockpit` dual-role `N2` usage export downloads while snapshot export and mutating forms remain `admin`-only), and zero leaked secrets/URLs.

## Flags

| Flag | Purpose |
| :--- | :--- |
| `--url <base>` | Check a running instance: no build, start, setup or seed. Seeded, mutating and setup views are skipped and listed under "Not covered". |
| `--admin-user`, `--admin-password` | Admin login for `--url` (or `SYNAPSE_UI_CHECK_ADMIN_USER` / `SYNAPSE_UI_CHECK_ADMIN_PASSWORD`). Never read from repository files. |
| `--operator-user`, `--operator-password` | Optional operator login for `--url` (or `SYNAPSE_UI_CHECK_OPERATOR_*`). |
| `--binary <path>` | Use a prebuilt `synapse` binary. |
| `--no-build` | Skip the Go build; uses `--binary` or `./synapse` in the repository root. |
| `--build-ui` | Rebuild the embedded UI before the run. |
| `--modules <csv>` | Enabled modules (default `echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks,deploy,edge,security,archive`). |
| `--widths <csv>` | Viewport widths (default `1440,390`; heights `900` / `844`). |
| `--langs <csv>` | `de`, `en` (default both). |
| `--roles <csv>` | `admin`, `operator` (default both). Signed-out views always run. |
| `--views <csv>` | Only these view ids. |
| `--out <dir>` | Output directory (default `test-results/ui-check/<UTC-timestamp>/`). |
| `--warn-only` | Exit `0` despite findings. Only for collecting findings, which then belong in the report; never a substitute for a passing run. |
| `--keep-server` | Leave the spawned server running for debugging; credentials go to a `0600` file in the temp directory. |

## Checks and status per row

- **fail:** any `axe` violation, document overflow (`scrollWidth > innerWidth + 1`), elements beyond the viewport, a horizontally scrolling container at widths `<= 480` px (unless inside `[data-allow-scroll]`), console errors, page errors, failed requests or HTTP `>= 400`, `document.documentElement.lang` not matching the selected language, or a view that could not be prepared.
- **warn:** text clipped by `text-overflow: ellipsis` / `overflow: hidden`, words broken across lines, horizontally scrolling containers on desktop widths.
- Expected exception: `401` on `/api/` while signed out (session probe and the deliberate wrong password in `login-error`), documented in `checks.mjs`.

## Output

- `<out>/result.json`: `meta` (time, Git SHA, branch, mode, Node/Playwright/axe/Chromium versions, matrix), `views[]` (per row: `id`, `role`, `width`, `lang`, `status`, `axe`, `overflow`, `textWarnings`, `console`, `screenshot`), `totals`, `expectedAbsent`, `roleChecks`, `notCovered`.
- `<out>/summary.md`: compact English Markdown for the final report (header, per-view table, Findings, Expected absent, Role checks, Not covered).
- `<out>/shots/<view>-<role>-<width>-<lang>.png` full-page screenshots.
- Copies: `test-results/ui-check/latest.json` and `latest.md`. Everything stays under the gitignored `test-results/`.
- Console line: `UI CHECK: <pass>/<total> clean, <fail> failing, <warn> warnings; report: <path>`.

Exit codes: `0` clean (warnings allowed) or `--warn-only`, `1` findings, `2` usage, build, start, setup or seed failure.

## Adding views

A new `TabID` in `ui/src/App.tsx` fails `views.test.mjs` until a view with that `tab` is registered. New dialogs or forms belong in [`views.mjs`](./views.mjs) as well: give each view an `id`, `roles`, `phase`, `description`, the catalog `labels` it relies on and a `prepare()` that clicks like a user and waits for a stable marker (no fixed sleeps). Selectors use the real `ui/src/i18n` copy through [`catalog.mjs`](./catalog.mjs).

## Platforms

- **Linux, desktop PC, CI:** run the commands above directly. `SYNAPSE_CHROMIUM_NO_SANDBOX=1` adds `--no-sandbox`; `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` (or `CHROME_EXECUTABLE`) overrides the Chromium binary when reusing a pre-installed browser.
- **Windows:** same command; paths use `path`/`os.tmpdir()` and the binary gets `.exe`. Not executed in the run that introduced this script.
- **Termux:** never install Playwright in Termux. Run inside `proot-distro` Ubuntu through `~/bin/synapse-browser` (template [`scripts/dev/synapse-browser.sh`](../dev/synapse-browser.sh)), whose `node` mode starts in `apps/core-web` of the Ubuntu clone, which mirrors the committed `HEAD`:

  ```bash
  # Without Go inside proot: build a linux/arm64 binary on the Termux host first.
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o ~/synapse-ui-check/synapse ./cmd/synapse
  ~/bin/synapse-browser node ../../scripts/ui-check/run.mjs \
    --binary /termux-home/synapse-ui-check/synapse --out /termux-home/synapse-ui-check/latest
  ```

  `/termux-home` is the bind mount of the Termux home, so `--out` lands where Termux can read it; without `--out` the results stay in the Ubuntu clone under `test-results/ui-check/`. Without `--binary`, Go must be installed inside proot. This flow is documented, not executed, in the run that introduced the script.

## Limits

Only the dark theme exists. The TOTP-enabled state, an issued join token (needs a core-gateway), populated nodes/jobs tables and module failure states are not seedable without extra infrastructure and are listed under "Not covered" in every summary. The script measures; it does not diff pixels. CI integration is deferred (a possible follow-up is a non-blocking job: Go build, `npm ci` in `apps/core-web`, `npx playwright install chromium`, this script with `--warn-only`, artifact upload).
