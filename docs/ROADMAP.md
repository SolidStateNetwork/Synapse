# Rebuild Roadmap (`P0`–`P10`)

> **Status:** Accepted (`2026-12-10`). No calendar dates are assigned until effort measurements from `P2` exist.

## 1. Ordering Principle

Delivery proceeds from high-utility, low-risk **read-only modules** in shadow mode toward mutating operational modules, keeping security-critical break-glass capabilities (`panic`) last with the longest parallel validation window. No running tool or script is retired before passing the **Replacement Gate** (Section 4).

### Progress at a Glance

Slices `P0` through `P2c` are complete on `main`, delivering the pure-Go SQLite WAL store, `module.v1` supervisor, bilingual embedded UI, opt-in Stage 1 Front-Door proxy, and `.deb`/`.rpm` Fresh-VM packaging. Phases `P3` through `P7` port the remaining modules and transitional Next.js routes stepwise ahead of optional scale and rollout phases `P8` through `P10`.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./readme/diagrams/strangler-roadmap-dark.svg" />
  <img src="./readme/diagrams/strangler-roadmap-light.svg" alt="Slices P2a through P2c are complete and phases P3 through P7 are planned on the roadmap" />
</picture>

## 2. Phases (`P0`–`P10`)

### `P0` — Decisions, ADRs, Plan Documentation & Module Skeleton _(done in this PR)_

- Supersede the earlier internal retirement decision via [`ADR-007`](./adr/ADR-007-re-establish-synapse-as-main-cockpit.md) and record core architectural decisions [`ADR-008`–`ADR-018`](./DECISIONS.md) (`D1`–`D11`, including `Z0` build-over-buy, `Z8` `< 5 min` single-binary install, `D4` SQLite default + outbox bus, `D8`/`D9` embedded UI + stepwise TS-to-Go Strangler migration).
- Publish sanitized English plan documentation under `docs/` and directory stubs for all 15 planned modules under `modules/`.

### `P1` — Repository Hygiene & Security Pre-Work

#### `P1a` — Single Rule Source, Skills Pinning & Drift Guards _(done in this PR)_

- Single governance source in `.agents/rules/` with deterministic generator `.agents/scripts/render-agent-files.py` (`--check` in CI).
- Replace the legacy direct-to-`main` push rule everywhere with **branch + pull request + green CI + merge commit**.
- Pin audited third-party skills and local skill skeletons in `.agents/skills/` backed by `skills-lock.json` and `.agents/scripts/verify-skills-lock.py`.
- Align documented Go coverage numbers in `README.md` and `CONTRIBUTING.md` with the enforced `>= 90%` gate and guard the duplicated MCP entrypoint (`cmp apps/core-web/mcp-stdio.mjs packages/mcp-server/index.mjs`) in CI until `P5`.

#### `P1b` — Runtime Pre-Hardening, Toolchain & Licensing _(done in this PR)_

- Removed hardcoded fallback and placeholder master keys across `vault.ts`, `docker-compose.yml`, `containers/docker-compose.yml`, and `.env.example`; lazily generates a random `0600` `.synapse-master.key` on first vault access with strict `VaultKeyMismatchError` decryption and lossless re-key migration (`Secrets.enc.pre-rekey-<UTC>.bak`).
- Hardened `scripts/install-axon.sh`, `/install.sh` (`apps/core-gateway/install_script.go`), and `scripts/deploy-core.sh` to require `https://` (`SYNAPSE_ALLOW_INSECURE_HTTP=1` for isolated LAN/lab only), enforce fail-closed `SHA-256` checksum verification (`?sha256=1` or GitHub Release `SHA256SUMS.txt`), retain one-time CSR join tokens, reserve detached signature verification via `TODO(P2)` ([`OPEN E17`](./OPEN-QUESTIONS.md)), and drop third-party `curl | sh` Docker installation.
- Decided [`E14`](./OPEN-QUESTIONS.md) via [`ADR-019`](./adr/ADR-019-unify-go-toolchain-on-current-stable.md) and unified the Go toolchain version (`1.27.5`) across `go.work`, `go.mod`, Dockerfiles, and GitHub Actions workflows.
- Evaluated the `insecure-defaults` security review checklist across Go, TypeScript, shell scripts, and Compose/Dockerfiles: fixed small safe findings (empty MCP HMAC fallback rejection and CSPRNG blueprint secrets) and recorded larger architectural findings `R15`–`R25` in [`RISKS.md`](./RISKS.md) plus [`OPEN E19`](./OPEN-QUESTIONS.md).
- Aligned `"license": "SEE LICENSE IN LICENSE"` in `apps/core-web/package.json` (`package-lock.json` root entry) and `packages/mcp-server/package.json` with byte-identical `LICENSE` copies guarded by `cmp` in CI matching the root `Synapse Source-Available Non-Commercial License`.
- Audited GitHub branch protection and merge settings on `main` read-only; configuring GitHub branch protection rules remains an explicit project owner action. _(Note: deduplicating the two identical MCP `.mjs` files belongs to `P5`.)_

#### `P1c` — Close Unauthenticated Access (`v2.5.1`) _(done in this PR)_

- **`R15` (`core-gateway`):** Split the public node-enrollment listener (`:8081`: `/healthz`, `/install.sh`, `/dl/*`, `/api/v1/bootstrap/csr`, token-gated `/metrics`; all control routes `404`) from the internal Control/RPC listener (`127.0.0.1:8082` or `internal: true` Docker network), authenticated every Control/RPC & `/preview/*` route with constant-time `SYNAPSE_INTERNAL_TOKEN` (`0600` `.synapse-internal.token`), and removed `Access-Control-Allow-Origin: *`.
- **`R16` (`core-web`):** Enabled WebUI authentication by default (`enabled: true`) with a first-start one-time setup token (`0600` `.synapse-setup.token` printed to console/logs), admin-only `POST /api/auth` `configure`, `12 h` `HttpOnly; SameSite=Strict` sessions verified in constant time, central Next.js `src/middleware.ts` across `/api/*`, authenticated same-origin `/api/pty/stream` and `/api/preview/*` gateway proxies, and removal of `body.internal_ui_test` in `/api/mcp` and untrusted `body.webhook_secret` in `/api/playbooks/webhook`.
- **`R19 + R24`:** Closed `/api/debug` by default (`404` unless Admin session **and** `SYNAPSE_DEBUG=1`) and defaulted `/api/metrics`, `:8081/metrics`, and `/api/v1/metrics` to `404` when `SYNAPSE_METRICS_TOKEN` is unset.
- **`R21` & `v2.5.1` Sync:** Updated UI and MCP enrollment helpers to emit `https://`-only install/switch commands using silent `read -r -s` + `SYNAPSE_JOIN_TOKEN` environment variables (supported across `install-axon.sh`, `/install.sh`, and `axon` CLI), recorded the `E19` partial decision in [`OPEN-QUESTIONS.md`](./OPEN-QUESTIONS.md), and bumped the runtime version to `v2.5.1`.

### `P2` — Single-Binary Foundation (`Z8`) & Migration Stage 1

#### `P2a` — Go Core Foundation (`cmd/synapse`: ADRs, Store, Vault, Audit, Auth) _(done in this PR)_

- Recorded [`ADR-020`](./adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md) (pure-Go `modernc.org/sqlite` WAL single-writer store & forward-only SQL migrations), [`ADR-021`](./adr/ADR-021-release-binary-signing-with-minisign.md) (`minisign` `Ed25519` binary signing plan for `P3`), and [`ADR-022`](./adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md) (Go Core `Argon2id` auth, `__Host-` sessions, CSRF, Vault TOTP/recovery codes, and `admin`/`operator` RBAC).
- Extracted shared `core-gateway` internals (`internal/gateway/{hub,pki,proxy}`) without copying code while keeping `apps/core-gateway` (`v2.5.1`) behavior unchanged.
- Delivered standalone parallel `cmd/synapse` binary (`127.0.0.1:8090` default loopback, `CGO_ENABLED=0` across `linux`/`darwin` `amd64`/`arm64`) with `internal/store`, `internal/vault` (HKDF-SHA256 AES-256-GCM + strictly read-only `v2.5.1` `Secrets.enc` import), `internal/audit` (SHA-256 hash chain + tamper `Verify`), `internal/auth`, and `internal/api` (`/healthz`, `/api/v2/auth/*`, `/api/v2/audit`, `/api/v2/nodes`), leaving the `v2.5.1` Compose/WebUI stack untouched.

#### `P2b` — `module.v1` Supervisor, SQLite Outbox/Jobs & Embedded Minimal UI _(done in this PR)_

- Decided [`E2`](./OPEN-QUESTIONS.md) via [`ADR-023`](./adr/ADR-023-embedded-ui-stack-vite-react-spa.md): selected **Vite + React 19 + TypeScript (`ui/`)** embedded via Go `embed.FS` (`internal/ui/static/`, `~205 kB` raw / `~63 kB` gzipped, `1.66 s` build, `46/47` `core-web` component reuse, strict zero-inline/zero-CDN CSP).
- Delivered `internal/modulecontract` (wire SDK + reusable `module.v1` contract test suite), `internal/modules` (child-process supervisor over `0600` Unix sockets with `127.0.0.1` HTTP fallback, `/manifest` + `/healthz` checks, `N`/`N-1` compatibility, timeouts, circuit breaker, bounded backoff restarts, graceful shutdown, SQLite `module_states` + audit chain, and Section 8 `HKDF-SHA256` Vault subkey isolation), and reference module `modules/echo` (`synapse module echo`).
- Delivered `internal/events` (durable SQLite at-least-once outbox with idempotency keys, lease crash recovery verified via `SIGKILL` subprocess crash test `G18`, exponential backoff, and dead-lettering) and `internal/jobs` (SQLite leased job queue with stale-worker fencing and crash recovery), plus `/api/v2/modules`, `/api/v2/jobs`, `/api/v2/auth/status`, and the embedded minimal UI (`/`), running strictly in parallel to unchanged `v2.5.1` `core-web`/`core-gateway`.

#### `P2c` — Strangler Stage 1 Cut-Over in Front of Next.js, `.deb`/`.rpm` Packaging & Fresh-VM Test _(done in this PR)_

- **Bilingual Embedded UI & Relative Asset Base (`ui/`):** Added compile-time-typed `de`/`en` catalogs (`156` keys, informal `"du"`), `LanguageSwitcher` (`localStorage["synapse_ui_lang"]` synchronized with `synapse_ui_locale`), `base: "./"` for `/` and `/core/` mounting, `ProjectsPanel`, `ConnectServerPanel`, and accessible `ConfirmModal` (`0` `window.confirm`, `0` WCAG 2.1 AA `axe` violations).
- **TS-to-Go Stage 1 Front-Door & Built-In TLS/ACME ([`ADR-024`](./adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md)):** Delivered opt-in Front-Door mode (`cmd/synapse --legacy-web-url` + `SYNAPSE_FRONT_DOOR=1` in `apps/core-web/src/middleware.ts`) sharing Go `__Host-synapse_session` and `X-CSRF-Token` validation (`E19`) via `HKDF-SHA256` + `HMAC-SHA256` signed `X-Synapse-FD-{User,Role,Ts,Sig}` headers (`±60 s`), answering `/api/auth` (`AuthGate` bridge) and `/core/` on Go, forwarding the exact `:8081` enrollment allowlist (`/api/v1/bootstrap/csr`, `/install.sh`, `/dl/<single-segment>`), and adding `--tls-mode off|file|acme` (`SIGHUP` cert reload, `golang.org/x/crypto/acme` FQDN whitelist + `0700` cache, non-loopback plain-HTTP refusal).
- **Go `projects` Registry & `tokens` Delegation:** Added SQLite migration `0003_p2c_projects.sql` (`v3`), idempotent read-only startup import of `<data-dir>/projects/*/State.json`, `/api/v2/projects` (`GET`/`POST`/`PATCH`, `405` on `DELETE`), and `POST /api/v2/tokens` delegating to `core-gateway` (`127.0.0.1:8082` `/api/v1/tokens`) with `502` fail-closed semantics and zero secret leaks.
- **Zero-Dependency `.deb`/`.rpm` Packaging, `synapse install`, `< 5 min` Fresh-VM Gate & `R11` Load Test ([`ADR-025`](./adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md)):** Added `synapse install` (`--dry-run`, `--root`, `--no-start`, `--uninstall`, `--purge`, hardened `systemd` unit), static `.deb`/`.rpm` builder via pinned `nfpm@v2.49.1` (`Z8`), `< 300 s` `Fresh-VM` CI job (measured `4 s` end-to-end on `ubuntu-latest`), and `internal/store/load_r11_test.go` + `R11-Load` CI job (`50` nodes × `2,000` writes + `4` OS subprocesses, `0` `SQLITE_BUSY`, `0` lost writes).
- **Explicitly Deferred Beyond `P2c`:** In-process Go code merge of the `core-gateway` `:8081`/`:8082`/`:8443` listeners into `cmd/synapse` (currently reverse-proxied in Stage 1), legacy multi-action `/api/projects` sub-actions (Cartridges, Lexicon, Bundle, Vault) and the 4 Next.js handlers still reading `src/lib/auth.ts` directly (`P3`–`P7`), `minisign` binary signing (`ADR-021`, `P3`), attaching `.deb`/`.rpm` artifacts to `.github/workflows/release.yml` (separate release-pipeline order), and optional PostgreSQL (`P8`).

### `P3` — First Read-Only Modules in Shadow Mode & Migration Stage 2 _(in progress)_

- **`P3a` (delivered, [`ADR-026`](./adr/ADR-026-p3a-widgets-status-shadow-modules.md)):** `widgets` and `status` as opt-in `module.v1` shadow modules (`--modules echo,widgets,status`) with Core-mediated persistence (migration `0004`), `/api/v2/widgets/*` and `/api/v2/status/*`, and bilingual embedded UI tabs. Uptime Kuma, Beszel, and the legacy public-status exporter stay active.
- **`P3b Slice1a` (Probe Foundation, PR #31, `BB-054`):** Shared stdlib-only network guard and stateless HTTP/TCP/TLS engine with verified leaf expiry; ADR-027 is accepted for this foundation. This is not complete Health Core. Slice1b store/service and Slice1c API/CLI/supervisor wiring, final events/status integration and full up/down/outbox smoke remain pending.
- **`P3b Slice1 integration` (`BB-058`):** Authenticated health CRUD/samples/incidents/refresh and target-free JSON/CSV export, CLI dispatch, opt-in supervisor/scheduler lifecycle, final monitor-based status events and legacy compatibility are integrated. Built-binary local-port up/down/outbox and echo-only default smoke passed. Slice1 is complete; Health UI, uptime bars, host telemetry, Axon A/B and minisign remain open, so P3/P3b remain open.
- **`P3b Slice2 backend` (`BB-059`):** Core sample-weighted 30-day UTC uptime buckets and nullable aggregate are forwarded only for health sources through validated, sanitized, deterministic status snapshots.
- **`P3b Slice2 UI` (`BB-061`, `BB-067`):** Accessible 30-day UTC status uptime bars (`BB-061`) and the bilingual (`de`/`en`) embedded **Health** tab (`BB-067`, monitor CRUD with write-only target PATCH preservation, samples, incidents, manual refresh, target-free comparison export, operator read-only mode, and `156/156` clean `scripts/ui-check/` verification) are integrated.
- **`P3b Slice 3a` (`BB-068`):** Core host and container telemetry persistence (migration `0006` `health_host_metrics` with idempotent `(node_id, ts)` deduplication and daily 30-day UTC retention), read-only `core-gateway` `/api/v1/nodes` snapshot ingestion (`GatewayHostSource` / `HostSnapshotSource`), and authenticated `/api/v2/health/hosts*` shadow endpoints are integrated while keeping `--modules echo` as default.
- **`P3b Slice 3b` (`BB-069`):** Bilingual (`de`/`en`) **Host & Container Telemetry** section and per-node **Host Metrics History** sub-card (`ui/src/components/HealthHostsSection.tsx`) inside the embedded **Health** tab for both `admin` and `operator` roles, backed by loopback fake-`core-gateway` `/api/v1/nodes` ingestion and `164/164` clean Playwright + WCAG 2.1 AA `axe` verification (`scripts/ui-check/`).
- **`P3b Slice 4a` (`BB-070`):** Pure-Go `internal/minisign` (`Ed25519` / `BLAKE2b-512`) detached signature and signed `SHA256SUMS.txt` verifier (`KeyRing` rotation overlap, streaming `"ED"` + `64 MiB`-bounded `"Ed"`, mandatory primary + trusted-comment global signature verification, path-traversal-safe basename matching, constant-time `SHA-256` comparison; `34` first-party Go packages), air-gapped `synapse verify` CLI subcommand (`--file`/`--sig` and `--sums`/`--sums-sig`/`--artifact` modes plus `--json`), and [`MINISIGN.md`](./MINISIGN.md) (`ADR-021`). Offline release key provisioning, `.github/workflows/release.yml` signing, `scripts/install-axon.sh` verification activation, and `axon` v3 safe A/B rollout remain open, so `P3b` stays open.
- **`P3b Slice 5a` (`BB-071`):** Safe A/B binary slot staging, Pre-Flight Checkpoint (`chk-axon-...`), HTTPS-only digest/signature/self-test verification, post-restart mTLS tunnel watchdog auto-rollback, and single-canary-first gate engine in `agents/axon/internal/updater` (`slots.go`, `state.go`, `fetch.go`, `manager.go`, `rollback.go`, `watchdog.go`, `canary.go`; `35` first-party Go packages, `95.2%` statement coverage, zero external dependencies, mTLS identity preservation). Wiring into `agents/axon/cmd/axon` (`Slice 5b`), live fleet canary rollout, and `Slice 4b` release/installer `minisign` signing activation remain open, so `P3b` stays open.
- **`P3b` (open):** Wire `agents/axon/internal/updater` into `agents/axon/cmd/axon` (`Slice 5b`) and execute single-canary-first `axon` v3 rollout across edge host, fleet host A, and fleet host B, and activate `minisign` release signing and installer enforcement (`Slice 4b`, `ADR-021`) once the offline release keypair is provisioned.
- Run Replacement Gate for Uptime Kuma, Beszel, and the legacy public-status exporter (open; starts only after a 14-day shadow run activated by the project owner).
- **TS-to-Go Stage 2 (`P3c`, delivered, `BB-072`):** Ported `GET /api/v2/metrics` (closed-by-default `404` when `SYNAPSE_METRICS_TOKEN` is unset, constant-time token or `admin` session auth rejecting `syn_sess_` bearer tokens and unprivileged `operator` sessions, dual OpenMetrics `text/plain; version=0.0.4` and JSON output across 17 live Go Core counters with zero target/IP/secret labels) and read-only `GET /api/v2/alerts` (`admin` + `operator` session auth, `405` on mutating methods deferring to `P4`, strict `^[a-z0-9][a-z0-9-]{1,63}$` `project_id` validation, `2 MiB`-bounded read-only `Alerts.json`/`.bak` inspection with `*_configured` boolean secret redaction, and unified `health_incidents`) to Go Core while keeping `v2.5.1` `apps/core-web` routes unchanged.

### `P4` — Live Logs, Alerting Engine & Migration Stage 3 _(in progress)_

- **`P4 Slice 1a` (delivered, [`ADR-028`](./adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md)):** Permanently consolidates `notify` into `modules/alerts` and delivers the stateless `module.v1` `modules/alerts` engine (`rights: []`, `36` first-party Go packages, `POST /v1/evaluate` for rule/UTC quiet-hours/silence/escalation evaluation, `POST /v1/briefing` for clean-room morning-briefing formatting with `SHA-256` `content_hash`, and `POST /v1/deliver` for `probeguard`-validated `ntfy`, `HMAC-SHA256` signed webhooks, and TLS 1.2+ CRLF-guarded `net/smtp`). Default `--modules` remains `echo`.
- **`P4 Slice 1b` (delivered, `BB-074`, [`ADR-028`](./adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md)):** Delivers forward-only Core SQLite migration `0007_p4_alerts.sql` (`LatestSchemaVersion = 7`: `alert_rules`, `alert_silences`, `alert_incidents` with partial unique active `dedup_key` index, secret-free `alert_deliveries`, `alert_briefings`), atomic store CRUD + `CommitAlertTransition` (`internal/store/alerts_{rules,incidents}.go`), and `internal/alertsvc` (`37` first-party Go packages: rule/silence CRUD, Vault-encrypted channel credentials under scope `"alerts"` and purpose `"module:alerts:channels"`, transactional `HandleEvent` / `ConsumeEnvelope` outbox orchestration, `AcknowledgeIncident`, and `GenerateBriefing`). Default `--modules` remains `echo`; legacy alert/briefing scripts and read-only `GET /api/v2/alerts` remain unchanged.
- **`P4 Slice 1c` (delivered, `BB-075`, [`ADR-028`](./adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md)):** Wires `synapse module alerts` CLI dispatch, opt-in supervisor & `"module:alerts"` outbox consumer registration (`--modules ...,alerts`; default `--modules` stays `echo`), and the authenticated `/api/v2/alerts/*` shadow management API (`rules`, `silences`, secret-free Vault `channels`, `incidents`, `incidents/<id>/ack`, `deliveries`, and `briefings` returning `503` when the module is disabled) while preserving `P3c` read-only `GET /api/v2/alerts` (`405` on `POST /api/v2/alerts`), `apps/core-web` `/api/alerts`, and legacy scripts unchanged, verified by built-binary OS subprocess smoke tests.
- **`P4 Slice 1d` (delivered, `BB-076`, [`ADR-028`](./adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md)):** Delivers the bilingual (`de`/`en`, informal `"du"`, `560` keys) embedded **Alerts** shadow tab (`ui/src/{alertsApi,alertsHelpers}.ts`, `ui/src/i18n/alerts{De,En}.ts`, `ui/src/components/{AlertsViews,AlertsForms}.tsx`, rebuilt `internal/ui/static/`) with non-blocking `Promise.allSettled` reads, shadow/module-inactive notices, incident acknowledgement for both `admin` and `operator`, `admin`-only rule/silence CRUD + write-only Vault channel forms (never pre-filling or echoing secrets, `ConfirmModal` deletes) + morning-briefing generation, and **`180/180` clean** Playwright + WCAG 2.1 AA `axe` verification (`scripts/ui-check/`).
- **`P4` `logs` (open):** Deliver `logs` (read-only `journald`/Docker log streaming via `axon`).
- Run Replacement Gate for Dozzle, the legacy alert script, and the legacy morning-briefing script (`ntfy` and host Postfix relay stay).
- **TS-to-Go Stage 3 (in progress):** `/api/v2/alerts/*` management routes delivered (`P4 Slice 1c`, `BB-075`); `debug` diagnostics and `service-ops` remain open.

### `P5` — Built-In AI Provider Layer, Embedded Chat, Go MCP Server & Migration Stage 4

- Deliver `ai`: Go provider layer (OpenAI-compatible, native Anthropic, Ollama, Gemini, xAI `[UNVERIFIED]`), embedded SPA chat (`MIT`/`Apache-2.0` UI sources only + `THIRD_PARTY_NOTICES`), Go MCP server (all 42 tools), and port of the legacy sentinel agent (read-only default).
- **TS-to-Go Stage 4:** Port `orchestrator` and `mcp` (`42` tools: read-only inspection/search/log/status tools first, then mutating tools aligned with module phases, keeping autonomy tiers, approvals, pre-flight checkpoints, and audit chain). Resolves the duplicated `apps/core-web/mcp-stdio.mjs` / `packages/mcp-server/index.mjs` files into one Go implementation (with a thin stdio shim only if needed). Run Replacement Gate for the legacy sentinel; re-evaluate standard metric charts vs Grafana and small-scale log search vs Loki.

### `P6` — Backup Orchestration, Break-Glass Panic & Migration Stage 5

- Deliver `backup` orchestration (schedules, PBS status/verify, restore drills, encrypted offsite sync — PBS engine stays) and `panic` (TOTP-protected lockdown/DEFCON operating without Core UI or AI, plus local no-core node command).
- `panic` runs last among core ops modules with the longest parallel run and mandatory no-core fallback drill. Run Replacement Gate for legacy backup-drill, PBS-verify, offsite-backup, restore, and panic scripts/endpoints.
- **TS-to-Go Stage 5:** Port `backups`, `checkpoints`, and `firewall`.

### `P7` — Stacks, Application Deploy, Edge Adapters & Migration Stage 6

- Deliver `stacks` (gated Docker Compose management when Docker is present), `deploy` (canary + rollback application deployments), and `edge` / hypervisor / IPS / DNS control adapters (manage routes and policies without replacing underlying engines).
- Run Replacement Gate for Dockge and the legacy deploy CLIs.
- **TS-to-Go Stage 6 (Completion):** Port `blueprints`, `playbooks` (`webhook`), and `system-update`. Once all 15 `/api/*` routes and the MCP server pass parallel verification in Go and the project owner approves, **retire and remove the transitional Next.js server add-on**.

### `P8` — Optional Enterprise & Scale Add-Ons

- PostgreSQL + active/passive HA across fleet host A and fleet host B (verify `synapse db migrate-to-postgres`, failover drill, restore drill), optional NATS JetStream if node scale requires it, optional `LiteLLM`/`Bifrost` integration tests, and low-priority host web-console replacement (`Linux Cockpit` capabilities via `axon`).

### `P9` — Primary Cockpit Cut-Over

- Switch primary fleet routing to Synapse; keep the current operations cockpit running read-only for 30 days, then decommission after explicit approval by the project owner. Re-evaluate class `(c)` boundaries only on concrete need.

### `P10` — Customer Rollout

- Single-tenant hosted server + single-binary Synapse instance per customer (`D1`), release update channels (`stable`/`beta`/`canary`), customer EULA (`E7`), pilot customer onboarding, usage export to the project owner's ERP (`N2`), and optional cross-customer read-only status panel (`E9`).

## 3. Summary of TypeScript-to-Go Backend Migration Stages (`D9`)

| Stage                                         | Phase | `/api/*` Routes & Subsystems Ported to Go                                                                                                                                                                                                                                                                                                                                                                                                                             | Transitional Next.js Add-On State                                                                                                                         |
| :-------------------------------------------- | :---- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Stage 1** _(delivered in `P2c`, `ADR-024`)_ | `P2`  | Opt-in Go Front-Door proxy (`--legacy-web-url`), signed `X-Synapse-FD-*` session/CSRF bridge (`SYNAPSE_FRONT_DOOR=1`), `--tls-mode off\|file\|acme`, Go `auth` (`/api/v2/auth/*` + `/api/auth` `AuthGate` bridge), `/api/v2/projects` SQLite registry (read-only `State.json` import), `POST /api/v2/tokens` -> `core-gateway`, exact `:8081` enrollment proxy _(in-process `core-gateway` listener merge & legacy `/api/projects` sub-actions remain for `P3`–`P7`)_ | Optional add-on serves remaining transitional `/api/*` routes (incl. `/api/projects` sub-actions & 4 handlers reading `lib/auth.ts`) behind Go Core proxy |
| **Stage 2** _(delivered in `P3c`, `BB-072`)_  | `P3`  | `GET /api/v2/metrics` (OpenMetrics/JSON, closed-by-default `404` without `SYNAPSE_METRICS_TOKEN`), `GET /api/v2/alerts` (read-only secret-redacted `Alerts.json`/`.bak` + unified `health_incidents`; mutating `POST /api/alerts` deferred to Stage 3)                                                                                                                                                                                          | Serves remaining mutating & AI routes                                                                                                                     |
| **Stage 3** _(in progress: `alerts` `/api/v2/alerts/*` in `P4 Slice 1c`, `BB-075`)_ | `P4`  | `/api/v2/alerts/*` (delivered: rules, silences, secret-free Vault channels, incidents/ack, deliveries, briefings); `debug`, `service-ops` (open)                                                                                                                                                                                                                                                                                                                            | Serves remaining AI, backup, firewall & blueprint routes                                                                                                  |
| **Stage 4**                                   | `P5`  | `orchestrator`, `mcp` (42 tools: read-only first, then mutating; eliminates duplicated `.mjs` MCP files)                                                                                                                                                                                                                                                                                                                                                              | Serves remaining 6 routes                                                                                                                                 |
| **Stage 5**                                   | `P6`  | `backups`, `checkpoints`, `firewall`                                                                                                                                                                                                                                                                                                                                                                                                                                  | Serves remaining 3 routes                                                                                                                                 |
| **Stage 6**                                   | `P7`  | `blueprints`, `playbooks` (`webhook`), `system-update`                                                                                                                                                                                                                                                                                                                                                                                                                | **Switched off and removed** after parallel proof + owner approval                                                                                        |

## 4. Mandatory Replacement Gate

Every replacement of a legacy script, third-party tool, or the current operations cockpit requires all six steps:

1. **Parallel Shadow Run:** At least **14 days** (`[Estimate, OPEN E16]`; longer for `panic`) of parallel operation delivering matching metrics, health states, and alerts.
2. **Live Alert / Failure Drill:** At least one injected fault or alert drill detected and handled accurately by both the legacy system and the new Synapse module.
3. **Documented Rollback Plan:** Verified procedure to revert operators/routing back to the previous tool within minutes.
4. **Explicit Project Owner Sign-Off:** No cut-over happens automatically.
5. **30-Day Warm Standby:** Keep the retired service stopped-but-ready (with a clean snapshot) for **30 days** (`[OPEN E16]`) before final removal.
6. **Blackbox Audit Record:** Prepend a `[BB-XXX]` entry in [`../memory/BLACKBOX.md`](../memory/BLACKBOX.md).

## 5. Never Touched Early (Class `(c)` — Adapters Only)

The following foundational systems are **not** replaced by custom engines and only receive read/control adapters in later phases (`D11`, [`TOOL-REPLACEMENT.md`](./TOOL-REPLACEMENT.md)):

- Reverse proxy & edge TLS router (`Traefik`)
- Overlay mesh VPN & identity (`NetBird`) and kernel break-glass VPN (`WireGuard`)
- Intrusion prevention & community threat engine (`CrowdSec`)
- DNS filter & DoH/DoT/DNSSEC server (`AdGuard Home`)
- Hypervisor & storage (`Proxmox VE + ZFS`) and deduplicating backup store (`Proxmox Backup Server`)
- Human password manager (`Vaultwarden`)
