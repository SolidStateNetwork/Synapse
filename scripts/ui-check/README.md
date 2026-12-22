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
2. Starts a loopback-only fake `core-gateway` HTTP server (`127.0.0.1:0`) with a per-run random `SYNAPSE_INTERNAL_TOKEN` (`>= 32` chars, never logged) answering exclusively `GET /api/v1/nodes` (`404` on `/api/v1/tokens`) with two synthetic `*.example.invalid` nodes, a loopback-only fake OpenAI-compatible LLM server (`127.0.0.1:0`) answering `POST /v1/chat/completions` (per-run random Bearer API key, never logged), a loopback-only fake Proxmox Backup Server (`127.0.0.1:0`) validating `Authorization: PBSAPIToken=<authId>:<perRunRandomSecret>` (never logged) on `GET /api2/json/admin/datastore/fleet-pbs/snapshots` and `GET /api2/json/nodes/localhost/tasks?typefilter=verify`, and a loopback-only fake Docker runtime server (`127.0.0.1:0`, `SYNAPSE_STACKS_FAKE_RUNTIME_URL`, `SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER=""`) answering `/docker-available`, `/containers`, `/apply` (never reads `.env`), and `/remove`, then builds `CGO_ENABLED=0 go build -o <tmp>/synapse ./cmd/synapse` (outside the repository) and starts it with `SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP=1 --listen 127.0.0.1:0 --data-dir <tmp> --modules echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks --gateway-control-url <fake-gateway>`, reading the port from the `listening on` line.
3. Captures the first-start setup view, then completes `POST /api/v2/auth/setup` with the one-time token and creates `admin` and `operator` accounts with random per-run passwords (never printed or written to the report).
4. Waits for `GatewayHostSource` to persist the two synthetic host & container telemetry rows into SQLite `health_host_metrics`, writes a deterministic clean-room workspace log fixture at `<dataDir>/workspaces/demo/app.log` (covering `INFO`/`WARN`/`ERROR` lines and a synthetic `Authorization: Bearer syn-demo-token-fixture` marker for `ScrubLine` and `detect-burst` verification without systemd or Docker), and seeds fixtures over `/api/v2` (projects, six widgets with up/down/unknown probes and an admin-only tile, a write-only loopback webhook channel with a throwaway secret that is never logged or persisted in reports, two alert rules, one active silence, four health monitors covering HTTP/TCP/TLS/paused states triggering an open alert incident and webhook delivery via the SQLite outbox, one generated morning briefing, two saved log queries, one log stream bookmark, one enabled `local-openai` AI provider pointing to the loopback fake LLM, one `global` AI budget, one real `POST /api/v2/ai/chat` scrubbed round-trip with a sanitized tool-call chip, one MCP API key whose plaintext is discarded immediately, two Backup policies (`core-daily-state` with one run and one restore drill, plus `pbs-fleet-verify` verified against the loopback fake PBS), two Panic break-glass nodes seeded via zero-sleep RFC 6238 TOTP (`step - 1` activate -> `step` drill/transition: `global` at `DEFCON_5` with sealed bundle + verified drill, and `edge-node-01` at `DEFCON_2` lockdown; seeds kept strictly in memory for DOM leak checks and never logged or written to reports), two Stacks definitions (`edge-cache` `TIER_2` with random Vault secret `CACHE_AUTH_TOKEN` + rotated `syn_whk_` webhook token, and `app-proxy` `TIER_3` with `127.0.0.1:8088:8080` + `approval_id`, both deployed and refreshed against the loopback fake Docker runtime; secrets kept strictly in memory for DOM leak checks), and a populated and an empty status page with open and resolved incidents) against a local `127.0.0.1` probe target. Fixtures only use `192.0.2.x`, `example.com`, `*.invalid` and `127.0.0.1`.
5. For every width × language × role it opens a fresh browser context (dark scheme, reduced motion, UTC, `localStorage` `synapse_ui_lang`/`synapse_ui_locale`), signs in through the login form and visits every registered view in [`views.mjs`](./views.mjs) (including `health`, `health-host-history`, `alerts`/`alerts-edit`/`alerts-confirm`, `logs`/`logs-edit`/`logs-confirm`, `ai`/`ai-provider-edit`/`ai-confirm`, `backups`/`backups-edit`/`backups-confirm`, `panic`/`panic-totp-enroll`/`panic-confirm`, and `stacks`/`stacks-edit`/`stacks-confirm` across `admin` and `operator`, for `260` total checks).
6. Stops the browser, server, fake gateway, fake AI server, fake PBS server, fake Docker runtime server and probe target and deletes the temp directory (also on `SIGINT`/`SIGTERM`).

The operator run records admin-only tabs (`enroll`, `audit`) under `expectedAbsent` and compares visible widget tiles, read-only health controls, Alerts read-only + Acknowledge RBAC controls, Logs live query/burst + read-only metadata RBAC controls, AI chat/providers/budgets/usage read-only + zero MCP keys RBAC controls, Backups read-only tables + zero mutating controls or leaked PBS tokens, Panic read-only tables + zero mutating controls or leaked TOTP seeds, and Stacks read-only tables + zero mutating controls or leaked Vault/webhook secrets with the admin run (`roleChecks`, including `backups-role-rbac`, `panic-role-rbac`, and `stacks-role-rbac`).

## Flags

| Flag | Purpose |
| :--- | :--- |
| `--url <base>` | Check a running instance: no build, start, setup or seed. Seeded, mutating and setup views are skipped and listed under "Not covered". |
| `--admin-user`, `--admin-password` | Admin login for `--url` (or `SYNAPSE_UI_CHECK_ADMIN_USER` / `SYNAPSE_UI_CHECK_ADMIN_PASSWORD`). Never read from repository files. |
| `--operator-user`, `--operator-password` | Optional operator login for `--url` (or `SYNAPSE_UI_CHECK_OPERATOR_*`). |
| `--binary <path>` | Use a prebuilt `synapse` binary. |
| `--no-build` | Skip the Go build; uses `--binary` or `./synapse` in the repository root. |
| `--build-ui` | Rebuild the embedded UI before the run. |
| `--modules <csv>` | Enabled modules (default `echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks`). |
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

- **Linux, desktop PC, CI:** run the commands above directly. `SYNAPSE_CHROMIUM_NO_SANDBOX=1` adds `--no-sandbox`.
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
