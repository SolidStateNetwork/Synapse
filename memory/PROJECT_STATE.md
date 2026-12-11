# 🌐 PROJECT STATE — Synapse Architecture & Subsystem Matrix

> **Purpose:** This file is the central **Single Source of Truth** for all subsystems, port allocations, security tiers, and verification metrics of **Synapse (`SolidStateNetwork/Synapse`)**.  
> **MANDATORY FOR AI AGENTS:** Read before every code change and update after every architecture or feature change!

---

## 1. Platform Metadata

| Property | Value |
| :--- | :--- |
| **Project Name** | **Synapse** — Distributed AI DevOps & Infrastructure Control Center |
| **Repository** | `git@github.com:SolidStateNetwork/Synapse.git` (`https://github.com/SolidStateNetwork/Synapse`) |
| **Current Version** | **`v2.5.1`** |
| **License** | Source-Available (Non-Commercial) — see [`LICENSE`](../LICENSE) |
| **Architectural Paradigm** | **Core ("The Brain")** & **Muscle ("The Hands")** over Outbound-Only **mTLS 1.3 + Yamux Multiplexing** |
| **Code Quality Gates** | Go `< 500` lines/file (`>= 90%` coverage across 26 packages) · TypeScript/React `< 600` lines/file (`97/97` `core-web` incl. `G1` architecture ratchets, `src/ui`, `G2`/`BB-046` `readme.test.ts`, & `P2c` `front-door-trust.test.ts` + `11/11` `ui` tests) |

---

## 2. Subsystem Matrix (Production Inventory)

| Subsystem ID | Component | Monorepo Path | Primary Function | Port / Protocol | Status |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`ARCH-LEXICON`** | **Architecture & AI Lexicon** | `architecture/`, `docs/`, `docs/readme/`, `modules/`, `memory/`, `playbooks/`, `scripts/{readme,repo,packaging,dev}/`, `packaging/`, `.agents/rules/`, `.agents/skills/`, `.agents/scripts/`, `.github/repo-settings.json`, `skills-lock.json`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `.github/copilot-instructions.md` | Full specifications (`00`–`04` + rebuild `docs/` + `CAPABILITIES`/`INSTALL`/`DEVELOPMENT`), ADRs (`001`–`025`), Blackbox, Single-Repo governance (`AGENTS.md` `<= 70` lines + `governance-details.md`), calm `<= 140`-line `README.md` (`88` lines) + `.mmd`-backed `--syn-*` Light/Dark `pretty-mermaid` diagram SVGs (`render-diagrams.mjs`) + English dark-theme product screenshots (`capture-screenshots.mjs` with `assertEnglishUi`) + deterministic `--syn-*` `social-preview.svg` (`build-svgs.mjs`), declarative GitHub metadata (`repo-settings.json` + `github-settings.mjs`), `flock`-serialized Termux/`proot` browser runner (`synapse-browser.sh`), mandatory `REPORT_TEMPLATE.md` final reporting, single-PR + green CI workflow, `35` SHA-256-locked skills (`synapse-ui`, `synapse-text`, `synapse-readme`, `humanizer`, `pretty-mermaid`, etc.) & Pre-Commit guardrails | Git / Markdown | 🟢 `PRODUCTION (v2.5.1)` |
| **`SYNAPSE-CORE-P2C`** | **Go Core (`P2c` Stage 1 Front-Door, Projects/Tokens, `synapse install`, `.deb`/`.rpm` & Bilingual UI)** | `cmd/synapse/`, `internal/{store,vault,audit,auth,api,frontdoor,projects,install,modulecontract,modules,events,jobs,ui}/`, `packaging/`, `scripts/packaging/`, `modules/echo/`, `ui/`, `internal/gateway/{hub,pki,proxy}/` | Strangler Stage 1 Go Core (`ADR-020`–`ADR-025`): pure-Go SQLite WAL store + migrations (`0001`–`0003`), HKDF-SHA256 `AES-256-GCM` Vault + module subkeys, SHA-256 hash-chained SQLite audit log, `Argon2id` + `__Host-` sessions + CSRF + Vault TOTP, `/api/v2/projects` & `POST /api/v2/tokens`, `synapse install` (`--dry-run`, `--root`, `--no-start`, `--uninstall`, `--purge`, hardened `systemd` unit + `/healthz` readiness) & zero-dependency `.deb`/`.rpm` packaging via pinned `nfpm@v2.49.1`, `module.v1` supervisor + `modules/echo`, SQLite event outbox + leased job queue, embedded bilingual (`de`/`en`, `156` keys) Vite + React 19 UI under strict CSP, optional Front-Door reverse proxy, and `--tls-mode off|file|acme` | `127.0.0.1:8090` (Loopback HTTP default) or `HTTPS` (`file`/`acme`) + `0600` Unix Sockets | 🟢 `STAGE 1 FRONT-DOOR (P2c)` |
| **`PROTO-WIRE`** | **Wire Framing & Protobuf** | `proto/tunnel.proto`, `proto/tunnel.pb.go` | Length-prefixed JSON wire framing (`MaxFrameSize = 32 MB`) for 5 Yamux stream types (`1..5` incl. `StreamTypeCertRenew` & `AnomalyAlert`) | Yamux Binary Frame | 🟢 `PRODUCTION (100.0% Cov)` |
| **`CORE-GATEWAY`** | **mTLS 1.3 Hub, CRL & PKI Authority** | `apps/core-gateway/`, `internal/gateway/{hub,pki,proxy}/` | ECDSA P-256 Root CA, `CRL.json` revocation (`RevokeCertSerial`, `EvictNode`), auto-cert rotation, Yamux hub, public enrollment mux (`:8081`), `SYNAPSE_INTERNAL_TOKEN`-authenticated Control/RPC API (`127.0.0.1:8082`), token-gated `/metrics` (`404` default) & reverse proxy | `8443/tcp` (mTLS 1.3)<br>`8081/tcp` (Enrollment HTTP)<br>`127.0.0.1:8082` (Control HTTP) | 🟢 `PRODUCTION (v2.5.1)` |
| **`AXON-AGENT`** | **Static Linux Muscle Agent** | `agents/axon/` | Outbound mTLS 1.3 client (`X25519`/`P-256` pinned + auto-rotation), `SYNAPSE_JOIN_TOKEN` env bootstrap, procfs/socket `AnomalyAlerts`, PTY resource quota guard (`ulimit`), Ephemeral PTY GC & ancestor-symlink jail | Outbound `-> 8443/tcp` | 🟢 `PRODUCTION (v2.5.1)` |
| **`CORE-WEB`** | **Next.js 15 Control Center UI** | `apps/core-web/src/` | Default-on WebUI RBAC auth (`0600` `.synapse-setup.token` first-start setup, `12 h` `HttpOnly` sessions, central `src/middleware.ts` with optional `SYNAPSE_FRONT_DOOR=1` signed-header trust mode), React-Flow Topology Canvas, same-origin `/api/pty/stream` & `/api/preview/*`, Service Workbench, GitOps Deployer, Brain Vault, closed-by-default `/api/debug` & `/api/metrics` | `3000/tcp` (HTTP) | 🟢 `PRODUCTION (v2.5.1)` |
| **`AI-ORCHESTRATOR`** | **42-Tool AI Engine & Interceptor** | `apps/core-web/src/lib/orchestrator/` | OpenAI-compatible tool loop, signed topology bundles + `simulate_apply`, multi-stage DAG playbooks, Pre-Flight Checkpoints (`chk-...`) & offline fallback | Internal (`core-web`) | 🟢 `PRODUCTION (42 Tools)` |
| **`MCP-SERVER`** | **Built-In + Standalone MCP Server** | `apps/core-web/src/app/api/mcp/`, `apps/core-web/src/lib/mcp/`, `apps/core-web/mcp-stdio.mjs`, `packages/mcp-server/` | Streamable HTTP JSON-RPC 2.0 + standalone Stdio/HTTP server (`42` registered tools with isolated handlers & full annotations, `read`/`execute`/`admin` scopes, mandatory API-key/session auth without test bypass, HMAC signing, 6 lexicon resources) | `/api/mcp` (`POST`/`GET`) + Stdio | 🟢 `PRODUCTION (v2.5.1)` |
| **`BRAIN-VAULT`** | **4-Doc Lexicon, PBKDF2 Secret Vault & Hash-Chained Audit** | `apps/core-web/src/lib/vault.ts`, `src/lib/vault/` | `State.json` (`.bak` self-healing), `Architecture.md`, `Memory.md`, `Milestones.md`, `AGENTS.md`, `Secrets.enc` (`PBKDF2-SHA256` + `AES-256-GCM`, random `0600` `.synapse-master.key`, strict decryption & lossless legacy-key auto-migration) & `Audit.jsonl` (`SHA-256` hash chain) | `/var/lib/synapse/projects/<id>/` | 🟢 `PRODUCTION (v2.5.1)` |
| **`RULE-CARTRIDGES`** | **Modular AI Architecture Rules** | `cartridges/*.md`, `src/lib/cartridges.ts` | 7 files in `cartridges/` (`auto-ssl-caddy`, `docker-first`, `native-systemd`, `solidstate-private-infra`, `solidstate-public-cleanroom`, `strict-security-telemetry-headers`, `zero-trust-networking`), 4 protected built-ins + custom cartridges | Markdown / Prompt Injection | 🟢 `PRODUCTION (7 Files / 4 Protected)` |
| **`CONTAINER-LAB`** | **2-Container Local Lab** | `containers/manage.sh`, `containers/docker-compose.yml` | Reproducible 2-container environment (`synapse-core` + `synapse-muscle`) via Docker Compose or rootless Linux namespaces | `3000`, `8081`, `8443` | 🟢 `PRODUCTION` |

---

## 3. The 3 Security & Autonomy Tiers (`AutonomyTier`)

| Tier | Identifier | Enforcement Layer | Behavior |
| :--- | :--- | :--- | :--- |
| 🔴 **Tier 1** | `TIER_1_UNLEASHED` | Core Interceptor + `axon` (`internal/guard`) | Full server administration by the AI; only the `Self-Lockout Guardrail` (`axon.service`, `sshd`, own PID, Core tunnel firewall) and optional `AllowedCommands` are deterministically blocked. |
| 🟡 **Tier 2** | `TIER_2_WORKSPACE_JAIL` *(Default)* | Core Interceptor + `axon` (`internal/fs`) | All filesystem operations are strictly confined to `/opt/axon/workspaces/<project_id>/`; recursive `filepath.EvalSymlinks` validation of the deepest existing parent path + `os.Lstat`/`os.Readlink` validation of broken symlinks. |
| 🟢 **Tier 3** | `TIER_3_SUPERVISED` | Core Interceptor (`pending_approvals`) | Read-only tools execute immediately; **every** mutating file, PTY, service, or firewall action pauses and requires explicit operator approval in the WebUI. |

---

## 4. Current Test & Verification Status

- **Go Unit & Race Tests (`26` Packages):** All **26 packages** across all 4 Go workspace modules (`.`, `proto`, `apps/core-gateway`, `agents/axon`) achieve **`>= 90.0%`** statement coverage (`cmd/synapse` `91.7%`, `internal/api` `92.4%`, `internal/audit` `91.2%`, `internal/auth` `90.3%`, `internal/events` `91.2%`, `internal/frontdoor` `91.1%`, `internal/gateway/hub` `91.7%`, `internal/gateway/pki` `92.2%`, `internal/gateway/proxy` `95.9%`, `internal/install` `91.4%`, `internal/jobs` `93.6%`, `internal/modulecontract` `93.2%`, `internal/modules` `90.4%`, `internal/projects` `90.3%`, `internal/store` `90.7%`, `internal/ui` `95.0%`, `internal/vault` `90.4%`, `modules/echo` `96.3%`, `proto` `100.0%`, `apps/core-gateway` `90.9%`, `agents/axon/cmd/axon` `90.6%`, `internal/fs` `91.2%`, `internal/guard` `94.9%`, `internal/health` `90.8%`, `internal/pty` `91.5%`, `internal/tunnel` `90.2%`).
- **GitHub Actions:** `ci.yml` (Go 1.27.5, Node.js 22, `>= 90%` Go coverage, ShellCheck on `scripts/`, `scripts/dev/`, `scripts/packaging/` & `packaging/scripts/`, deterministic `ui/` -> `internal/ui/static` drift check, `core-web` ESLint `next/core-web-vitals` `--max-warnings 7`, follow-up `E2E` Playwright + WCAG 2.1 AA `axe` job, `Fresh-VM` `< 300 s` `.deb` + `systemd` + `/api/v2` setup + Fedora container `.rpm` job, and `R11-Load` `100,240`-write multi-node + 4-subprocess SQLite WAL contention job) runs on pushes to `main`, tags, and pull requests. `release.yml` uses a `docker-container` Buildx builder for both images, with provenance and SBOM on every run. Pull requests export OCI archives and check the attestations; `v*.*.*` tags and `workflow_dispatch` of an existing tag also push to GHCR and publish the GitHub Release with `GITHUB_TOKEN` (no extra repository secrets).
- **TypeScript / Next.js 15 Test Suite (`13` Test Suites, `97/97` Tests Passing):**
  - `tests/architecture.test.ts` (`G1` Architecture Ratchets: `--syn-*` hex-color isolation `45` baseline, `window.confirm` `0` baseline, `< 600` line ceiling, `9` main nav / `8` max tabs UI budgets, and `src/ui` component import boundary)
  - `tests/confirm-dialog.test.ts` (`G1` Base UI Kit: `Button` variants/sizes and accessible `ConfirmDialog` `aria-modal`, `Escape`, and `Tab`/`Shift+Tab` focus trap)
  - `tests/readme.test.ts` (`G2` / `BB-046` README, Diagram SVG, English Screenshot & Metadata Gate: SemVer parity, local link/anchor/`<picture>` verification & `docs/assets/` absence, byte-for-byte `social-preview.svg` drift & `--syn-*` token check, `synapse-readme` buzzword ban, clean-room IP/token/path check, `<= 4` GitHub workflow badges, `.github/repo-settings.json` parity, zero raw Mermaid fences + `.mmd` diet + offline Light/Dark SVG hygiene/SHA-256/WCAG `>= 4.5:1`/`rx="8"` checks, PNG header/width/`<= 450 KB` screenshot check, and `<= 150`-line 11-section layout check)
  - `src/__tests__/synapse.test.ts` (Vault, Orchestrator, Cartridges, 4-Doc Lexicon, Clean-Room Guard)
  - `src/__tests__/fault-injection.test.ts` (Corrupted JSON self-healing, rate limiting, guardrail faults)
  - `src/__tests__/api-routes.test.ts` (All REST & MCP endpoints incl. `v2.5.1` single-source version synchronization & hardened installer guardrails)
  - `src/__tests__/core-deep.test.ts` (Prompts, search engine, topology bundles, canary rollouts)
  - `src/__tests__/llm-and-ota.test.ts` (Streaming LLM tool loops, OTA updater, Pre-Flight Checkpoints)
  - `src/__tests__/v240-security.test.ts` (3-tier MCP scopes, per-key rate limits, HMAC-SHA256 signing & replay protection, `Audit.jsonl` SHA-256 hash chain & tamper detection, `PBKDF2-SHA256` secret KDF + legacy upgrade, atomic writes & standalone `packages/mcp-server` 42-tool parity)
  - `src/__tests__/v250-enterprise.test.ts` (Cryptographically signed topology bundles + tamper detection + `simulate_apply` drift simulator, multi-stage DAG playbooks with `on_success`/`on_failure` rollback & Pre-Flight Checkpoint, `POST /api/playbooks/webhook`, `GET /api/metrics` OpenMetrics exporter, `remove_node` CRL revocation & 42-tool isolated MCP handler registration)
  - `src/__tests__/p1b-hardening.test.ts` (Rejection of known default & `< 32`-char master keys, random `0600` `.synapse-master.key` generation, lossless legacy/default & `SYNAPSE_OLD_MASTER_KEY` re-key migration with exclusive `.pre-rekey-*.bak` backup, strict `VaultKeyMismatchError` write protection, and MCP HMAC empty-secret rejection)
  - `src/__tests__/p1c-auth-hardening.test.ts` (Auto-generated `0600` `.synapse-internal.token`, default-on WebUI auth with one-time `.synapse-setup.token`, `12 h` session TTL & constant-time comparison, central `src/middleware.ts` `/api/*` protection & operator RBAC, removal of `internal_ui_test` and body `webhook_secret`, `404`-by-default `/api/debug` & `/api/metrics`, and `https://` + `SYNAPSE_JOIN_TOKEN` enrollment command helpers)
  - `src/__tests__/front-door-trust.test.ts` (`P2c` Front-Door Trust Mode `ADR-024`: `HKDF-SHA256` subkey derivation from read-only `.synapse-internal.token`, `HMAC-SHA256` `±60 s` signature window & tamper rejection, `SYNAPSE_FRONT_DOOR=1` rejection of unsigned requests/legacy cookies/API keys, `admin` vs read-only `operator` RBAC enforcement, and byte-identical legacy behavior when unset)

---

## 5. Rebuild Track (planned)

- **Status:** `P0`, `P1a`, `P1b`, `P1c` (`v2.5.1`), `P2a`, `P2b`, and **`P2c`** done; **next slice: `P3`** (`widgets`, `status`, and `health` read-only modules in shadow mode + `axon` v3 safe A/B rollout + TS-to-Go Stage 2 `metrics` & read-only `alerts`).
- **References:** [`docs/ROADMAP.md`](../docs/ROADMAP.md) (`P0`–`P10`), [`docs/DECISIONS.md`](../docs/DECISIONS.md) (`ADR-007`–`ADR-025`), [`docs/RISKS.md`](../docs/RISKS.md) (`R1`–`R25`), and [`modules/README.md`](../modules/README.md) (`modules/echo` + 15 planned `module.v1` modules).
- **Runtime Invariant:** Front-Door mode (`--legacy-web-url` + `SYNAPSE_FRONT_DOOR=1`) is strictly opt-in; by default (`--legacy-web-url` empty and `SYNAPSE_FRONT_DOOR` unset), both standalone `cmd/synapse` (`127.0.0.1:8090`, embedded SPA on `/`) and the `v2.5.1` Compose/WebUI/Installer stack operate completely unchanged.
