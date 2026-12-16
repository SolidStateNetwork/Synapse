# 🎯 MILESTONES — Synapse Engineering Roadmap

> **Purpose:** Tracks the completion of all development phases of **Synapse (`SolidStateNetwork/Synapse`)**.  
> **Current Status:** Phases 1 through 8 (`v2.5.1`) and Rebuild Slices `P0`–`P2c` plus `P3a` are completed. See scoped delivery items below, [PROJECT_STATE.md](./PROJECT_STATE.md), and dated [BLACKBOX.md](./BLACKBOX.md) evidence; historical test counts are not a current verification claim.

---

## ✅ Phase 1: Foundation — mTLS Tunnel, Go Core-Gateway & Static Axon Binary (`v0.1.0`)
- [x] **M1.1:** Protobuf & JSON wire framing (`proto/tunnel.proto` & `proto/tunnel.pb.go`, 32 MB max frame, single-write framing).
- [x] **M1.2:** ECDSA P-256 Root CA, one-time CSR join tokens & `tls.RequireAndVerifyClientCert` mTLS 1.3 server (`apps/core-gateway/internal/pki/`).
- [x] **M1.3:** Yamux stream multiplexing hub for `StreamTypeRpcFs`, `StreamTypePty`, `StreamTypePortForward`, and `StreamTypeTelemetry` (`apps/core-gateway/internal/hub/`).
- [x] **M1.4:** Static Linux Muscle agent (`agents/axon/`) with outbound-only mTLS dialer, deterministic Self-Lockout Guardrail (`internal/guard/`), and persistent stateful PTYs (`internal/pty/`).

---

## ✅ Phase 2: Project Brain Vault & AI Orchestrator Interceptor (`v0.2.0` – `v0.5.0`)
- [x] **M2.1:** Multi-Project Brain Vault (`State.json`, `Architecture.md`, `Memory.md`, `Secrets.enc`, `Audit.jsonl`, `ChatHistory.json`) with `AES-256-GCM` encryption and `.bak` self-healing.
- [x] **M2.2:** OpenAI-compatible AI Orchestrator with 42 DevOps tools, Anthropic/OpenAI prompt caching (`cache_control: ephemeral`), and deterministic offline fallback engine.
- [x] **M2.3:** 3-Tier autonomy enforcement (`TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL`, `TIER_3_SUPERVISED` approval queue) + 1-click pre-write file rollbacks.

---

## ✅ Phase 3: Full-Stack DevOps Workbench, GitOps & Self-Healing (`v1.0.0`)
- [x] **M3.1:** Interactive React-Flow Topology Canvas (`Overview`) with live telemetry sparklines, Node Inspector, and drag-and-drop service binding.
- [x] **M3.2:** Service Workbench (`GET`/`POST`/`PUT`/`DELETE` HTTP tester over the mTLS reverse proxy `:8081/proxy/...` with zero open firewall ports) & SQLite Data Studio.
- [x] **M3.3:** GitOps Stack Deployer (`.env` secret injection `0600`, webhook redeploy & teardown), live-code hot-reload with Python syntax validation & autonomous Self-Healing Watchdog (MTTR tracking & Chaos Engineering crash simulation).

---

## ✅ Phase 4: Enterprise Modularization & Strict Line-Count Governance (`v2.0.0`)
- [x] **M4.1:** 100% modularization of all Go files (`< 500` lines) and TypeScript/React files (`< 600` lines) with zero monolithic files.
- [x] **M4.2:** Local 2-Container Lab (`containers/manage.sh` for Docker Compose & rootless Linux namespaces) for isolated end-to-end verification of `synapse-core` and `synapse-muscle`.

---

## ✅ Phase 5: Model Context Protocol (`MCP`) Server & Multi-Distro Support (`v2.1.0` – `v2.2.0`)
- [x] **M5.1:** Integrated Streamable HTTP JSON-RPC 2.0 MCP Server (`/api/mcp`) with 42 tools, 6 Brain Vault resources, stack blueprint prompts, and `SHA-256` scoped API keys (`syn_mcp_...`).
- [x] **M5.2:** Multi-distro installer (`scripts/install-axon.sh` & `/install.sh`) with `curl`/`wget` fallback, `SHA-256` checksum verification, and Systemd + Alpine OpenRC support.
- [x] **M5.3:** Automatic **Pre-Flight Time-Machine Checkpoints (`chk-...`)** prior to every mutating operation (Blueprint, GitOps, Custom Service, Hot-Reload, Firewall, OTA Update).

---

## ✅ Phase 6: Declarative Topology Bundles, Multi-Node Canary Rollouts & 4-Doc AI Lexicon (`v2.0.0` – `v2.3.0`)
- [x] **M6.1:** Declarative `SynapseTopologyBundle` engine (`core_manage_topology_bundle` `export` / `diff` / `import`) for 1-click cloning of complete multi-service architectures.
- [x] **M6.2:** Multi-Node Canary Rollout Engine (`core_multi_node_rollout`) with automated canary gate, health-probe verification, and automatic rollback on failure.
- [x] **M6.3:** Complete Architecture Lexicon (`architecture/`, `memory/`, `playbooks/`, `AGENTS.md`, `GEMINI.md`, `CLAUDE.md`, `.githooks/pre-commit`) and automated lexicon completeness verifier (`playbooks/scripts/verify-lexicon-completeness.py`).
- [x] **M6.4:** **4-Document Brain Vault (`Architecture.md`, `Memory.md` with `[BB-XXX]`, `Milestones.md`, `AGENTS.md`) & Public/Private Clean-Room Governance:** Every project in Synapse automatically receives the 4-document lexicon, a `PUBLIC (Clean-Room)` vs. `PRIVATE (Infrastructure)` toggle in the UI, automatic zero-secret/IP sanitization for `public` projects, and the built-in Rule Cartridges `solidstate-private-infra` and `solidstate-public-cleanroom`.
- [x] **M6.5:** **Scoped MCP Key Tool (`core_manage_mcp_keys`) & 100% Ephemeral PTY Garbage Collection:** Dedicated AI/MCP tool for programmatic lifecycle management of `syn_mcp_...` keys plus complete reaping of short-lived diagnostic/health/test PTY sessions (`IsEphemeralSessionID` in `agents/axon/internal/pty/pty_discovery.go`) so `active_pty_sessions` remains `0` at idle.
- [x] **M6.6 (`v2.3.0`):** **Lexicon-Everywhere Integration:** 4-doc lexicon & `visibility` in Topology Bundles (`core_manage_topology_bundle`), Vault Search (`milestones` & `agents` scopes), `@Milestones.md`/`@AGENTS.md` context mentions and `/api/mcp` resources, 1-click & AI-driven synchronization of the 4-doc lexicon to the remote Muscle workspace (`sync_lexicon_to_node` with Pre-Flight Checkpoint), and automatic Public Clean-Room Guard for `node_fs_operation` (`write_file`/`apply_unified_diff`).
- [x] **M6.7 (`v2.3.0`):** **M8ven Security Audit Remediation (`Next.js ^15.5.28` & `PostCSS ^8.5.23` upgrade incl. `overrides`, `0 vulnerabilities` in `npm audit`)**, explicit MCP Tool Safety Annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) for all **42 integrated MCP tools** (`toolSchemas.ts`, `extendedToolSchemas.ts` & `/api/mcp/route.ts`), sliding-window rate limiting (`429 Too Many Requests`) on `/api/mcp`, `PRIVACY.md` (Zero-Telemetry Policy for Claude/OpenAI MCP directories), official M8ven Verified Badge (`solidstatenetwork-synapse-rv3on4?variant=verified` in `README.md`), and cross-platform Windows/Linux test suite hardening.

---

## ✅ Phase 7: Zero-Trust Security Hardening, Audit Hash-Chaining, Standalone MCP Server & Supply-Chain Integrity (`v2.4.0`)

- [x] **M7.1 (`v2.4.0`):** **3-Tier MCP Scope Enforcement (`read` / `execute` / `admin`), Per-Key Rate Limits, HMAC-SHA256 Request Signing & Tamper-Evident `Audit.jsonl` Hash Chain (`apps/core-web/src/lib/vault/`, `/api/mcp/route.ts`)**
  - [x] Strict enforcement of the `admin` scope (`isAdminOnlyMcpToolCall`) in `/api/mcp` for security-critical operations (`synapse_create_join_token`, `core_manage_secrets` `set`/`delete`/`generate_random`, `core_manage_node_enrollment` `generate_join_token`/`set_node_tier`/`remove_node`, `core_disaster_RecoveryVault` `restore_backup`, `core_manage_approvals` `approve`/`reject`, `core_configure_ai_engine` `update`).
  - [x] Configurable sliding-window rate limits per MCP API key (`rate_limit_per_min` in `McpApiKey`, default `120 req/min`) plus optional `HMAC-SHA256` request signature verification (`X-Synapse-Signature` + `X-Synapse-Timestamp` with 300s replay guard).
  - [x] Cryptographic `SHA-256` hash chaining (`prev_hash` + `entry_hash` from `GENESIS`) for every entry in `Audit.jsonl` (`appendAuditLog`) including `verifyAuditChain(projectId)` integrity verification in `/api/mcp` and `synapse_get_project_state`.

- [x] **M7.2 (`v2.4.0`):** **mTLS 1.3 Cipher/Curve Pinning, Automatic Certificate Rotation (`StreamTypeCertRenew`), Symlink-Ancestor Jail & Deterministic `AllowedCommands` (`apps/core-gateway/`, `agents/axon/`, `proto/`)**
  - [x] Explicit pinning of TLS 1.3 ECDHE curves (`tls.X25519`, `tls.CurveP256`) in `ServerTLSConfig()` (`pki.go`) and `buildTLSConfigForTarget()` (`diagnostics.go`) plus exponential reconnect backoff with cryptographic jitter (`ComputeReconnectBackoff` `1s -> 30s` `±25%`).
  - [x] Zero-downtime X.509 client certificate rotation (`StreamTypeCertRenew` in `proto/tunnel.pb.go`, `RenewClientCert` in `pki.go`, `NeedsCertRotation` & `RotateTargetCertificate` in `diagnostics.go` / `tunnel.go`) when `< 30` days remain.
  - [x] Hardening of `ResolvePath` (`agents/axon/internal/fs/fs.go` + extraction of `diff.go` `< 500` lines) in `TIER_2_WORKSPACE_JAIL` via recursive resolution of the deepest existing parent path (`filepath.EvalSymlinks`) plus `os.Lstat`/`os.Readlink` validation of broken symlinks.
  - [x] Extension of `GuardrailConfig` (`agents/axon/internal/guard/guard.go`) with a deterministic `AllowedCommands` allowlist (`ValidateCommandWithAllowlist`) and detection of flag-reordered `systemctl` and interface-lockout commands.

- [x] **M7.3 (`v2.4.0`):** **Dedicated Standalone MCP Server (`packages/mcp-server/`) for MCP Registries (M8ven, Glama, Smithery)**
  - [x] Dependency-free standalone Node.js MCP server (`packages/mcp-server/package.json` & `packages/mcp-server/index.mjs`) for Stdio & Streamable HTTP clients (`npx @solidstatenetwork/synapse-mcp-server`).
  - [x] Full exposure of all **42 tools** (including explicit boolean `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint` annotations), all **6 Lexicon & Brain Vault resources** (`Architecture.md`, `Memory.md`, `Milestones.md`, `AGENTS.md`, `State.json`, `Audit.jsonl`), `signMcpPayload` HMAC signing, timeout/retry, and offline fallback.

- [x] **M7.4 (`v2.4.0`):** **Brain Vault `PBKDF2-SHA256` Secret KDF & 100% Atomic Write-Temp-and-Rename Persistence (`apps/core-web/src/lib/vault.ts`)**
  - [x] Upgrade of key derivation for `Secrets.enc` to `PBKDF2-SHA256` (`100,000` iterations + random 16-byte salt per write) with seamless backward compatibility for existing `SHA-256`-encrypted `Secrets.enc` files.
  - [x] Migration of all remaining direct `fs.writeFileSync` calls in `vault.ts`, `lexiconGovernance.ts`, `auditChatAndMcp.ts`, `cartridges.ts`, and `disasterRecoveryTools.ts` to atomic `atomicWriteTextSync` (`write-temp-and-rename`).

- [x] **M7.5 (`v2.4.0`):** **CI/CD Supply-Chain Security, `npm audit` Gate & CycloneDX SBOM Generation (`.github/workflows/ci.yml`)**
  - [x] Integration of `npm audit --audit-level=high`, `node --check packages/mcp-server/index.mjs`, and automatic CycloneDX SBOM generation (`npm sbom --sbom-format cyclonedx`) in `.github/workflows/ci.yml`.

- [x] **M7.6 (`v2.4.0`):** **Comprehensive Test Suite Expansion (`47/47` TypeScript Tests & `>= 88%` Go Coverage Across All 11 Packages)**
  - [x] Expansion of the TypeScript test suite to **47 unit & fault-injection tests** (`src/__tests__/v240-security.test.ts` + updated `api-routes.test.ts`).
  - [x] Expansion of Go unit tests (`pki_test.go`, `hub_test.go`, `tunnel_test.go`, `fs_test.go`, `guard_test.go`, `main_test.go`) raising the mandatory CI coverage gate to **`>= 88.0%`** across all 11 Go packages.

---

## ✅ Phase 8: Autonomous Multi-Agent Workflows, mTLS CRL Revocation, Procfs Telemetry & OpenMetrics Observability (`v2.5.0` — Completed)

> **Architectural Goal for `v2.5.0`:** Evolution of Synapse into a declarative multi-agent DevOps platform with real-time Certificate Revocation Lists (CRL), procfs/socket-based process anomaly detection on Muscle nodes, OpenMetrics export, and cryptographically signed topology bundles.

- [x] **M8.1 (`v2.5.0`):** **Real-Time X.509 Certificate Revocation List (`CRL.json`) & Instant Session Eviction (`apps/core-gateway/internal/pki/`, `internal/hub/`)**
  - [x] Persistent X.509 serial-number revocation list (`CRL.json`) in `pki.Authority` (`RevokeCertSerial`, `IsCertRevoked`) with real-time verification during the TLS handshake (`VerifyPeerCertificate`) and immediate eviction of active Yamux sessions upon node removal (`remove_node`).

- [x] **M8.2 (`v2.5.0`):** **Cryptographically Signed Topology Bundles (`HMAC-SHA256`) & Dry-Run Drift Simulator (`apps/core-web/src/lib/orchestrator/`)**
  - [x] Extension of `SynapseTopologyBundle` (`core_manage_topology_bundle`) with a cryptographic bundle signature (`bundle_signature`, `signed_at`, `signer_fingerprint`) and a deterministic `simulate_apply` dry-run mode that computes all file, port, and container changes ahead of time with zero side effects.

- [x] **M8.3 (`v2.5.0`):** **Multi-Stage DAG Playbooks & Event-Driven Webhook Triggers (`apps/core-web/src/lib/vault/`, `/api/playbooks/`)**
  - [x] Support for multi-stage playbook pipelines (DAG steps with `on_success` / `on_failure` rollback branching and Pre-Flight Checkpoint) plus authenticated webhook triggers (`POST /api/playbooks/webhook`) for automated CI/CD deployments.

- [x] **M8.4 (`v2.5.0`):** **Lightweight Procfs/Socket Anomaly Detector & Resource Quota Guard in `axon` (`agents/axon/internal/health/`, `internal/pty/`)**
  - [x] Detection of unexpected outbound TCP bursts and sudden CPU/FD spikes directly inside the `axon` telemetry collector (`AnomalyAlerts` in `NodeHeartbeat`) plus configurable `ulimit`/timeout ceilings per PTY command.

- [x] **M8.5 (`v2.5.0`):** **OpenTelemetry / Prometheus Metrics Exporter (`/api/metrics` & `:8081/metrics`)**
  - [x] Prometheus/OpenMetrics-compatible endpoint for node telemetry (CPU, RAM, Disk, Yamux streams, MTTR, MCP tool latencies, and audit-chain integrity) with Bearer token protection.

- [x] **M8.6 (`v2.5.0`):** **Full-Stack E2E Test Matrix Expansion (`59/59` TypeScript Tests & `>= 90%` Go Coverage Across All 11 Packages)**
  - [x] Expansion of the automated test suite to **59 TypeScript tests** (`59/59` green) and **`>= 90.0%` Go statement coverage** across all 11 Go packages including CRL revocation, signed bundle, DAG playbook fault-injection, and 42-tool MCP handler isolation tests.

- [x] **M8.7 (`v2.5.0`):** **M8ven MCP Trust Index Verification Upgrade & Public npm Registry Publication (`apps/core-web/mcp-stdio.mjs`, `apps/core-web/src/lib/mcp/registeredTools.ts`)**
  - [x] Added self-contained zero-dependency Stdio MCP entrypoint (`apps/core-web/mcp-stdio.mjs`) with `"bin"` declarations and published `@solidstatenetwork/synapse@2.5.0` (and `@solidstatenetwork/synapse-mcp-server@2.5.0`) to the public npm registry (`https://www.npmjs.com/package/@solidstatenetwork/synapse`) for sandbox execution and publisher consistency.
  - [x] Registered all **42 MCP tools** via `server.registerTool(...)` with explicit JSON schemas, 4 boolean safety annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`), and isolated `try/catch` handlers (`registeredTools.ts` & `registeredExtendedTools.ts`).

---

## 🚧 Phase 9 (planned): Synapse Rebuild (`P0`–`P10`)

> **Full Specification:** See [`docs/ROADMAP.md`](../docs/ROADMAP.md), [`docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md), and [`docs/DECISIONS.md`](../docs/DECISIONS.md) (canonical ADR inventory).

- [x] **P0:** Decisions, `ADR-007`–`ADR-018`, sanitized English plan documentation (`docs/`), draft `module.v1` contract, and 15-module skeleton (`modules/`) *(completed in the `P0` foundation PR)*.
- [x] **P1a:** Single-source agent rules (`.agents/rules/`) + deterministic generator (`render-agent-files.py`), branch + PR + green CI workflow, pinned skills (`skills-lock.json` + `verify-skills-lock.py`), 90% coverage doc alignment, and CI drift guards *(completed in the `P0` foundation PR)*.
- [x] **P1b:** Removed hardcoded default master keys (random `0600` `.synapse-master.key` on first start, strict `VaultKeyMismatchError` decryption, and lossless legacy/default re-key migration with `.pre-rekey-*.bak` backup), hardened node/core installers (`HTTPS` required, fail-closed `SHA-256` verification, `TODO(P2)` signature hook, no third-party `curl | sh`), unified Go toolchain on `1.27.5` (`E14`, `ADR-019`), fixed `.agents/hooks.json` paths (`max_lines=55`), aligned npm package license metadata (`"SEE LICENSE IN LICENSE"` + `LICENSE` copies), completed the `insecure-defaults` review (`R15`–`R25`, `E19`), and audited `main` branch protection read-only *(completed in the `P1b` hardening PR)*.
- [x] **P1c (`v2.5.1`):** Closed all unauthenticated control/RPC/API access ahead of `P2`: split `core-gateway` `:8081` public enrollment mux from `127.0.0.1:8082` `SYNAPSE_INTERNAL_TOKEN`-authenticated Control/RPC plane (`0600` `.synapse-internal.token`, wildcard CORS removed, `internal: true` Docker network) (`R15`), enabled `core-web` authentication by default with one-time `0600` `.synapse-setup.token` console bootstrap, `12 h` constant-time sessions, central Next.js `src/middleware.ts`, same-origin `/api/pty/stream` & `/api/preview/*` proxies, and removal of `body.internal_ui_test` & untrusted `body.webhook_secret` (`R16`), gated `/api/debug` behind Admin + `SYNAPSE_DEBUG=1` (`404` default) and metrics behind `SYNAPSE_METRICS_TOKEN` (`404` default) (`R19`, `R24`), switched UI/MCP helpers and `axon` CLI/installers to `https://`-only `SYNAPSE_JOIN_TOKEN` env passing (`R21`), recorded the `E19` partial decision, and verified `G1`–`G13` including a live Docker Compose unauthenticated-rejection smoke test.
- [x] **P2a:** Go Core Foundation (Strangler Stage 1 baseline, running parallel to `v2.5.1` `core-web`/`core-gateway` with zero `v2.5.1` runtime behavior change): `ADR-020` (pure-Go `modernc.org/sqlite` WAL single-writer store + forward-only checksum-guarded migrations), `ADR-021` (`minisign` `Ed25519` release binary signing decision + `P3` rollout plan), `ADR-022` (Go Core `Argon2id` auth, `__Host-synapse_session` cookies, Vault-HMAC CSRF, Vault-encrypted RFC 6238 TOTP + 8 single-use recovery codes, login rate limiting, one-time `0600` setup token with `403` replay rejection, and `admin`/`operator` RBAC), shared `internal/gateway/{hub,pki,proxy}` extraction, `internal/{store,vault,audit,auth,api}`, standalone loopback-bound `cmd/synapse` (`127.0.0.1:8090`: `/healthz`, `/api/v2/auth/*`, `/api/v2/audit`, `/api/v2/nodes`), strictly read-only `v2.5.1` `Secrets.enc` + `.synapse-master.key` import, and `17/17 >= 90%` Go package coverage + `CGO_ENABLED=0` 4-platform builds.
- [x] **P2b:** Operable Go Core (`module.v1` Supervisor, SQLite Outbox/Jobs & Embedded Minimal UI, strictly parallel to unchanged `v2.5.1` `core-web`/`core-gateway`): `ADR-023` (`E2`: Vite + React 19 + TypeScript SPA `ui/` -> `internal/ui/static/` `embed.FS` under strict zero-inline/zero-CDN CSP), `internal/modulecontract` (wire SDK + reusable `RunTestSuite`) + reference module `modules/echo` (`synapse module echo`), `internal/modules` (child-process supervisor over `0600` Unix sockets + `127.0.0.1` HTTP fallback, `/manifest` + `/healthz`, `N`/`N-1` compatibility, timeouts, circuit breaker, bounded backoff restarts, graceful shutdown, SQLite `module_states` + audit chain, Section 8 `HKDF-SHA256` Vault subkey isolation), `internal/events` (durable SQLite outbox + `SIGKILL` crash test `G18`), `internal/jobs` (leased SQLite job queue + crash recovery), `/api/v2/modules` + `/api/v2/jobs` + `/api/v2/auth/status`, and `23/23 >= 90%` Go package coverage.
- [x] **P2c:** Strangler Stage 1 cut-over in front of transitional Next.js (`ADR-024`, `ADR-025`, `26/26 >= 90.0%` Go coverage, `94/94` `core-web` & `11/11` `ui` tests): bilingual `de`/`en` (`156` keys, informal `"du"`, `base: "./"`) embedded SPA (`ui/` -> `internal/ui/static/`), opt-in Go Front-Door reverse proxy (`--legacy-web-url` + `SYNAPSE_FRONT_DOOR=1`, `HKDF-SHA256` + `HMAC-SHA256` signed `X-Synapse-FD-*` headers, Go `/api/auth` `AuthGate` bridge, exact `:8081` enrollment allowlist, `--tls-mode off|file|acme` with `SIGHUP` reload & `golang.org/x/crypto/acme` FQDN whitelist), `/api/v2/projects` SQLite registry (read-only `State.json` import) & `POST /api/v2/tokens` `core-gateway` delegation, zero-dependency `.deb`/`.rpm` builder via pinned `nfpm@v2.49.1` + `synapse install` + `< 300 s` `Fresh-VM` CI gate (`4 s` measured), and `R11` multi-node + 4-subprocess SQLite WAL load test (`100,240` mixed writes, `0` `SQLITE_BUSY`, `0` lost writes). *(In-process `core-gateway` listener merge & legacy `/api/projects` sub-actions port in `P3`–`P7`; `minisign` signing per `ADR-021` in `P3`; `.deb`/`.rpm` `release.yml` attachment in separate task; PostgreSQL in `P8`.)*
- [x] **Slice0 UI follow-up (`BB-053`, PR #30):** Widget edit scroll/focus, reduced motion, Escape and opener focus return; permanently visible status forms named. Re-executed UI `93/93`, typecheck/build/drift; UI-only Node `38/38`, `99.59%` lines with enforced `90%` threshold (`viewHelpers` `100%`); mixed browser-script instrumentation remains `89.59%`, not full UI-component coverage. Browser `126` clean / `2` existing desktop ID-wrap warnings / `0` failures or axe violations out of `128`; visual inspection unavailable. Core-web `97/97`, TypeScript, build, lint, smoke `1/1`, E2E `6/6`, README `10/10`, diagrams `10/10`, repo `25/25`, governance and four-platform Go builds passed. All `30` first-party Go packages `>=90%` with race; unfiltered script detects dependency `flatted` (`0%`), excluded only in the explicit first-party run per prior owner authorization. Four-module vet passed. Owner accepted the `15` unchanged main `d16c8b9` gofmt findings as baseline; no Go files changed. P3 remains open.
- [ ] **P3:** First read-only modules in shadow mode (`widgets`, `status`, `health` + `axon` v3 safe update) + Replacement Gate & TS-to-Go Stage 2.
  - [x] **P3a:** `widgets` + `status` opt-in `module.v1` shadow modules (`ADR-026`): stateless module engines (`widgets` `rights: []` SSRF-guarded probes, `status` `events:consume` sanitized snapshots), Core-mediated persistence (migration `0004`, `internal/widgetsvc`, `internal/statussvc`), `/api/v2/widgets*` & `/api/v2/status/*` (`"mode":"shadow"`), `Supervisor.CallJSONWithTimeout`, and bilingual `Widgets`/`Status` UI tabs (`277` keys, `24/24` `ui` tests, `30/30 >= 90.0%` Go coverage). Default stays `echo`; no legacy tool replaced.
   - [x] **P3b Slice1a Probe Foundation (`BB-054`, PR #31):** Shared stdlib-only probe guard and stateless HTTP/TCP/TLS engine (`ADR-027` accepted for foundation; `32` first-party Go packages). Optional UTC RFC3339 `not_after` comes only from a successfully verified TLS leaf. Local engine/transport tests cover this scope; this is not complete Health Core.
   - [x] **P3b Slice1b persistence part (`BB-056`):** Migration `0005` (monitors/state, samples, incidents, certificate keys) and configuration CRUD with atomic 200-monitor ceiling; fresh/v4 upgrades, checksums, constraints and cascades tested. No service or runtime integration delivered.
   - [x] **P3b Slice1b Core service (`BB-057`):** Independently usable healthsvc validation/CRUD, injected dependencies, bounded scheduler, thresholds/incidents, samples/24-hour sample availability, daily retention, audit and transactional final health/certificate events; inventory 33 first-party packages. Race coverage healthsvc 96.8%, store 90.9%, events 91.8%; real engine and restart test passed.
    - [x] **P3b Slice1 integration (`BB-058`):** Authenticated shadow Health API/export, CLI dispatch, opt-in supervisor/scheduler lifecycle, final monitor-based status events with deprecated `component_id` compatibility, and built-binary up/down/outbox smoke. Health UI, uptime bars, host telemetry, Axon A/B and minisign remain open.
     - [x] **P3b Slice2 backend (`BB-059`):** Sample-weighted 30-day UTC health uptime, nullable no-data buckets and sanitized deterministic snapshots. UI bars and Health tab remain pending; not complete Slice2.
     - [x] **P3b Slice2 uptime preview (`BB-061`):** Accessible embedded status bars, nullable no-data states, UTC daily details and desktop/mobile browser checks. Health tab and remaining P3b scope stay open.
     - [x] **P3b Slice2 embedded Health tab (`BB-067`):** Bilingual (`de`/`en`, informal `"du"`, `374` keys) embedded **Health** shadow tab (`ui/src/components/{HealthViews,HealthForms}.tsx`, `ui/src/healthHelpers.ts`), write-only target preservation on `PATCH`, target-free `24h`/`7d`/`30d` JSON/CSV comparison export, operator read-only enforcement, and `156/156` clean Playwright + WCAG 2.1 AA `axe` matrix (`scripts/ui-check/`). Remaining `P3b` scope (`axon` v3 safe A/B update, `minisign`, host telemetry) stays open.
     - [x] **P3b Slice 3a host & container telemetry Core (`BB-068`):** Forward-only migration `0006_p3b_host_metrics.sql` (`health_host_metrics`, idempotent `UNIQUE(node_id, ts)`, daily 30-day UTC retention retaining exact cutoff, zero `remote_addr`/secret/env persistence), injectable `HostSnapshotSource` + `GatewayHostSource` (`GET /api/v1/nodes` via `X-Synapse-Internal-Token`, `3 s` timeout, no redirects, `2 MiB` cap, container vs. service derivation, 30-second periodic polling in `Start`/`Stop`), read-only shadow endpoints `GET /api/v2/health/hosts` and `GET /api/v2/health/hosts/<node_id>/metrics?limit=N` (`admin` + `operator`, `"mode":"shadow"`), and opt-in `cmd/synapse` gateway wiring (`--modules echo` default unchanged). Slice 3b embedded UI host display, `axon` v3 safe A/B update, and `minisign` remain open.
     - [x] **P3b Slice 3b embedded UI host & container telemetry (`BB-069`):** Bilingual (`de`/`en`, informal `"du"`, `401` keys) **Host & Container Telemetry** section and per-node `limit=25` **Host Metrics History** sub-card (`ui/src/components/HealthHostsSection.tsx` mounted in `HealthViews.tsx` for both `admin` and `operator`, non-blocking `/api/v2/health/hosts*` reads, locale-aware `formatBytes`/`formatPercent`/`formatHealthyRatio`/`hostMetricsPath` helpers at `100.00%` coverage, `Escape`/Close opener focus restoration, all `ui/src/` files `< 600` lines), loopback fake `core-gateway` `/api/v1/nodes` ingestion + `health-host-history` view in `scripts/ui-check/`, rebuilt `internal/ui/static/`, and `164/164` clean Playwright + WCAG 2.1 AA `axe` matrix (`16` desktop/mobile screenshots visually verified). `axon` v3 safe A/B update and `minisign` remain open.
     - [x] **P3b Slice 4a pure-Go `minisign` verifier foundation & `synapse verify` CLI (`BB-070`):** Pure-Go, zero-network `internal/minisign` (`Ed25519` / `BLAKE2b-512`, 42-byte `.pub`/`RW...` parser + `KeyRing` overlap, 4-line `.minisig` `64 KiB`-capped parser, streaming `"ED"` + `64 MiB`-bounded `"Ed"` verifier enforcing both primary and trusted-comment global signatures, signed `SHA256SUMS.txt` manifest verifier enforcing signature-before-parse, path-traversal-safe basenames, duplicate/conflict rejection, and `subtle.ConstantTimeCompare` `SHA-256` checks; inventory now `34` first-party Go packages, `internal/minisign` `98.0%`, `cmd/synapse` `91.9%`, zero `go.mod`/`go.sum` changes), air-gapped `synapse verify` CLI (`--file`/`--sig` and `--sums`/`--sums-sig`/`--artifact` modes + `--json`), and `docs/MINISIGN.md` (`ADR-021`). Offline release key provisioning, `release.yml`/`install-axon.sh` signing activation, and `axon` v3 safe A/B update remain open.
   - [ ] **P3b:** `health` module shadow closeout, `axon` v3 safe A/B update, `minisign` release signing & installer activation (`ADR-021`).
  - [ ] **P3c:** TS-to-Go Stage 2 (`metrics`, read-only `alerts`).
  - [ ] Replacement Gate for Uptime Kuma, Beszel, and the legacy public-status exporter (after a 14-day shadow run activated by the project owner).
- [ ] **P4:** Live `logs` and `alerts` engine (rules, built-in SMTP, `ntfy`/webhook, morning briefing) + Replacement Gate & TS-to-Go Stage 3.
- [ ] **P5:** `ai` module (thin Go provider layer, embedded SPA chat from `MIT`/`Apache-2.0` sources, 42-tool Go MCP server resolving duplicated `.mjs` files, sentinel port) & TS-to-Go Stage 4.
- [ ] **P6:** `backup` orchestration and `panic` break-glass module (longest parallel run + no-core fallback drill) & TS-to-Go Stage 5.
- [ ] **P7:** `stacks`, `deploy`, and `edge`/infrastructure adapters + Replacement Gate; TS-to-Go Stage 6 & shutdown of transitional Next.js server.
- [ ] **P8:** Optional add-ons (PostgreSQL + active/passive HA, optional NATS, optional external `LiteLLM`/`Bifrost`, low-priority host console replacement).
- [ ] **P9:** Primary fleet cockpit cut-over to Synapse (30-day read-only warm standby of previous cockpit, explicit owner approval).
- [ ] **P10:** Hosted single-tenant customer instances (`D1`), update channels, customer EULA (`E7`), ERP usage export, optional read-only status panel (`E9`).
