# Playbook 03 — Parallel Shadow Rollout & Replacement-Gate Operations (SOP)

This Standard Operating Procedure (SOP) defines the operator workflow for running the Go Core (`cmd/synapse`) in parallel shadow mode alongside the active `v2.5.1` runtime, recording replacement-gate evidence across all eight tracks, executing single-canary-first self-updates (`R7`), and performing offline no-core break-glass recovery or `< 5 min` rollback.

Related references: [`docs/REPLACEMENT_GATES.md`](../docs/REPLACEMENT_GATES.md), [`docs/MINISIGN.md`](../docs/MINISIGN.md), [`docs/OPEN-QUESTIONS.md`](../docs/OPEN-QUESTIONS.md), [`docs/ROADMAP.md`](../docs/ROADMAP.md), [`docs/RISKS.md`](../docs/RISKS.md), and [`playbooks/02-container-lab-and-release-sop.md`](./02-container-lab-and-release-sop.md).

Clean-room placeholder conventions used in examples:

- `<CORE_DATA_DIR>`: active `v2.5.1` state root (default `/var/lib/synapse`).
- `<SHADOW_DATA_DIR>`: isolated `0700` Go Core shadow state root (or snapshot copy).
- `<AXON_CONFIG_DIR>`: read-only node mTLS identity directory (default `/etc/axon`).
- `<AXON_UPDATER_DIR>`: node A/B updater root (default `/var/lib/axon/updater`, must differ from `<AXON_CONFIG_DIR>`).
- `<CANARY_NODE_ID>`: identifier of the single designated canary node (`R7`).
- `<RELEASE_BASE_URL>`: `https://` release origin hosting binaries, manifests, and signatures.
- `<PUBKEY_PATH>`: path to a `minisign` `.pub` file.
- `<BUNDLE_PATH>` / `<KEY_FILE_0600>`: isolated offline break-glass bundle and `0600` key file (32 raw bytes or Base64-encoded 32 bytes).
- `<EVAL_ID>`: persisted evaluation identifier from `replacement_gate_evaluations`.

---

## 1. Pre-Flight Checklist

Complete every item before starting parallel shadow services. Leave active `v2.5.1` `core-web` (`:3000`), `core-gateway` (`:8081`, `127.0.0.1:8082`, `:8443`), and `axon` daemons unmodified.

1. **Back up active `v2.5.1` state:** Snapshot or archive `<CORE_DATA_DIR>` (covering `projects/<id>/{State.json,Secrets.enc,Audit.jsonl}`, `.synapse-master.key`, `.synapse-internal.token`, and PKI files) together with external reverse-proxy configurations to offline or read-only backup storage.
2. **Verify disk headroom and `0700`/`0600` permissions:** Confirm `<SHADOW_DATA_DIR>` (regular non-symlink directory, mode `0700`), `<SHADOW_DATA_DIR>/core-updates`, and `<AXON_UPDATER_DIR>` (separate from `<AXON_CONFIG_DIR>`) are owned by the unprivileged service user (`synapse:synapse` or `UID/GID 10001` in containers). Reserve disk space for SQLite WAL files (`synapse.db*`), `0600` `.synbak` backup envelopes, and `64 MiB`-capped A/B binary slots (`slots/slot-a`, `slots/slot-b`).
3. **Verify the SQLite SHA-256 audit chain:** Run the standalone integrity check against `<SHADOW_DATA_DIR>` (or set `SYNAPSE_DATA_DIR`):

   ```bash
   synapse --data-dir <SHADOW_DATA_DIR> --verify-audit
   ```

   Expect exit code `0` and JSON stdout containing `"valid":true`. Double-check `<SHADOW_DATA_DIR>` carefully because `--verify-audit` calls `resolveOrCreateDataDir` and `store.OpenDataDir` (creating a missing directory or empty migrated `synapse.db`). Note that `synapse --verify-audit` reports `"valid":true` on an empty newly initialized database (`0` entries), whereas `synapse gate` requires a valid **and non-empty** chain (emitting `audit_chain_empty` until at least one audit entry is recorded).
4. **Verify `E16` shadow-window targets and record project owner shadow-activation start:** Per resolved `E16` (`[BB-150]`, [`docs/OPEN-QUESTIONS.md`](../docs/OPEN-QUESTIONS.md) §2), the project owner approved **`14` standard parallel shadow days** (`DefaultShadowDaysTarget`), **`28` security-critical `panic` (`P6`) parallel shadow days** (`DefaultPanicShadowDaysTarget`), and **`30` warm-standby days** with a clean snapshot before removal (`DefaultStandbyDaysTarget`), configurable within `1..3650` days (`MaxDaysTarget`). Operational shadow-day tracking itself starts **only** when the project owner activates the shadow deployment; `internal/gatecheck` retains `advisory_estimate_e16: true` in the `synapse.replacement-gates.v1` wire/SQLite schema (`0019_p8_coreupdate_gates.sql`) and keeps `cutover_allowed` unconditionally `false`.
5. **Confirm offline `minisign` key status (`Wave 3B` / `P3b Slice 4b`):** Parallel shadow startup and observation do **not** require a pinned production `minisign` public key in source code. Offline `Ed25519` release key generation (`minisign -G`) and `.github/workflows/release.yml` / `scripts/install-axon.sh` signing enforcement remain gated behind Wave 3B (`P3b Slice 4b`, [`docs/MINISIGN.md`](../docs/MINISIGN.md) and [`docs/adr/ADR-021-release-binary-signing-with-minisign.md`](../docs/adr/ADR-021-release-binary-signing-with-minisign.md)). When running offline verification commands:
   - `synapse verify` requires at least one `--pubkey <RW...>` or `--pubkey-file <PUBKEY_PATH>` in Mode 1 (`--file <path> --sig <path.minisig> [--json]`) or Mode 2 (`--sums <SHA256SUMS.txt> --sums-sig <SHA256SUMS.txt.minisig> --artifact <path> [--artifact-name <name>] [--json]`).
   - `synapse update check` and `synapse update stage` fail closed (`keys_not_configured`) unless at least one public key is supplied via `--pubkey`, `--pubkey-file`, `SYNAPSE_COREUPDATE_MINISIGN_PUB`, or `SYNAPSE_COREUPDATE_MINISIGN_PUB_FILE`.

---

## 2. Opt-In Parallel Shadow Startup

### 2.1 Safe Defaults and Read-Only `v2.5.1` Import

- `synapse` binds to `--listen 127.0.0.1:8090` (env `SYNAPSE_CORE_HTTP_ADDR`), `--tls-mode off` (env `SYNAPSE_TLS_MODE`, values `off|file|acme`), and `--modules echo` (env `SYNAPSE_ENABLED_MODULES`; pass `none` to start zero child modules).
- Non-loopback `--listen` with `--tls-mode off` fails closed unless `--insecure-http` (env `SYNAPSE_INSECURE_HTTP=1` or `true`, default `false`) is explicitly passed.
- TLS options: `--tls-mode file` uses `--tls-cert` (`SYNAPSE_TLS_CERT`) and `--tls-key` (`SYNAPSE_TLS_KEY`) with `SIGHUP` reload. `--tls-mode acme` uses repeatable `--acme-domain` (`SYNAPSE_ACME_DOMAINS`), `--acme-email` (`SYNAPSE_ACME_EMAIL`), `--acme-cache-dir` (`SYNAPSE_ACME_CACHE_DIR`, default `<data-dir>/acme`), and optional `--acme-http-addr` (`SYNAPSE_ACME_HTTP_ADDR`).
- On startup, `cmd/synapse` imports legacy `Secrets.enc` (with `.synapse-master.key`) and `State.json` files into `<data-dir>/synapse.db` strictly read-only. First start writes a one-time `0600` setup token at `<data-dir>/.synapse-setup.token`.

### 2.2 Default `--modules echo` vs. Opt-In Module List

Default startup registers only `echo`. Opt into all 14 built-in `module.v1` engines explicitly when running full parallel shadow observation (`notify` is permanently consolidated into `alerts` per `ADR-028`):

```text
--modules echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks,deploy,edge,security,archive
```

Enabling `logs` jails workspace log reads under `SYNAPSE_LOGS_WORKSPACE_ROOT` (default `<data-dir>/workspaces`, mode `0700`).

### 2.3 Coexistence Modes (`--legacy-web-url` vs. `--embed-gateway`)

| Mode | Flags / Environment Variables | Impact on Running `v2.5.1` |
| :--- | :--- | :--- |
| **Standalone Parallel Shadow** *(recommended start)* | Leave `--legacy-web-url` empty (`SYNAPSE_LEGACY_WEB_URL=""`) and `--embed-gateway=false` (`SYNAPSE_EMBED_GATEWAY=0`, default). Set `--gateway-control-url http://127.0.0.1:8082` (env `CORE_GATEWAY_URL`, CLI alias `--gateway-url`; pass `off` or `none` to disable) with `0600` `.synapse-internal.token` (`SYNAPSE_INTERNAL_TOKEN`). | Zero port collision; `v2.5.1` `core-web` (`:3000`) and `core-gateway` (`:8081`, `127.0.0.1:8082`, `:8443`) remain untouched. |
| **Strangler Stage 1 Front-Door (`ADR-024`)** | Set `--legacy-web-url http://127.0.0.1:3000` (`SYNAPSE_LEGACY_WEB_URL`) and `--gateway-enroll-url http://127.0.0.1:8081` (`SYNAPSE_GATEWAY_ENROLL_URL`, auto-defaulted when `--legacy-web-url` is set unless `off`/`none`), with `SYNAPSE_FRONT_DOOR=1` on `apps/core-web`. | Go Core fronts transitional Next.js using signed `X-Synapse-FD-*` headers and Go session auth. |
| **Embedded Gateway (`ADR-042`)** | Pass `--embed-gateway` (`SYNAPSE_EMBED_GATEWAY=1` or `true`, default `false`). Optional listener overrides: `--enroll-listen` (`SYNAPSE_ENROLL_HTTP_ADDR`, default `:8081`), numeric-loopback-only `--gateway-control-listen` (`SYNAPSE_GATEWAY_CONTROL_ADDR`, fallback `SYNAPSE_GATEWAY_HTTP_ADDR`, default `127.0.0.1:8082`), `--tunnel-listen` (`SYNAPSE_TUNNEL_LISTEN_ADDR`, default `:8443`). | Do **not** bind default ports alongside an active `v2.5.1` `core-gateway`; run on an isolated host/container or override all three listen addresses. |

### 2.4 Closed-by-Default Flags and Environment Variables

Keep all diagnostic, runtime-applier, and loopback-HTTP opt-in variables **unset** during passive shadow observation:

- `SYNAPSE_METRICS_TOKEN`: unset returns `404` on `GET /api/v2/metrics` (and embedded `:8081/metrics`).
- `SYNAPSE_DEBUG`: unset returns `404` on `/api/v2/debug` (requires `SYNAPSE_DEBUG=1` and an `admin` session).
- `SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER` and `SYNAPSE_STACKS_FAKE_RUNTIME_URL`: unset keeps local `docker compose` execution closed.
- `SYNAPSE_DEPLOY_LOCAL_MANIFEST_DIR`, `SYNAPSE_EDGE_LOCAL_MANIFEST_DIR`, `SYNAPSE_SECURITY_LOCAL_MANIFEST_DIR`, `SYNAPSE_STAGE6_LOCAL_MANIFEST_DIR`, `SYNAPSE_COCKPIT_LOCAL_MANIFEST_DIR`: unset keeps all local manifest appliers closed (`0` `os/exec`).
- `SYNAPSE_DEPLOY_FAKE_RUNTIME_URL`, `SYNAPSE_EDGE_FAKE_RUNTIME_URL`, `SYNAPSE_SECURITY_FAKE_RUNTIME_URL`, `SYNAPSE_COCKPIT_FAKE_RUNTIME_URL`, `SYNAPSE_STAGE6_FAKE_APPLIER_URL`: unset in real shadow environments (loopback test adapters only).
- `SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP`, `SYNAPSE_EDGE_ALLOW_LOOPBACK_HTTP`, `SYNAPSE_SECURITY_ALLOW_LOOPBACK_HTTP`, `SYNAPSE_COCKPIT_ALLOW_LOOPBACK_HTTP`, `SYNAPSE_COREUPDATE_ALLOW_LOOPBACK_HTTP`: unset enforces strict `HTTPS` transport.
- Optional MCP/Stage 6 configuration when exercised: `SYNAPSE_MCP_HMAC_SECRET`, `SYNAPSE_MCP_AUTONOMY_TIER`, and `SYNAPSE_STAGE6_MINISIGN_PUB`.

### 2.5 Example Standalone Shadow Startup

```bash
synapse \
  --listen 127.0.0.1:8090 \
  --data-dir <SHADOW_DATA_DIR> \
  --modules echo,widgets,status,health,alerts,logs,ai,backup,panic,stacks,deploy,edge,security,archive \
  --gateway-control-url http://127.0.0.1:8082
```

Verify readiness on `http://127.0.0.1:8090/healthz`, retrieve `<SHADOW_DATA_DIR>/.synapse-setup.token` for initial admin setup, and confirm `synapse --version` reports the expected build.

---

## 3. Daily Shadow Observation & Evidence Recording

### 3.1 `synapse gate` CLI Commands

`synapse gate <status|evaluate|export>` delegates evaluation to read-only `internal/gatecheck` (`store.ReaderDB()` + `audit.Verify`), except that the CLI entrypoint calls `resolveOrCreateDataDir` and `store.OpenDataDir` first — double-check `--data-dir` because a mistyped or empty path will create a `0700` directory and initialize/migrate `synapse.db` before running:

```bash
# List recent persisted evaluations (--limit 1..200, default 20)
synapse gate status --data-dir <SHADOW_DATA_DIR> --limit 20

# Read-only Markdown check across all 8 tracks (--persist defaults to false)
synapse gate evaluate --data-dir <SHADOW_DATA_DIR> --format markdown

# Persist a clean-room summary row (FIFO cap 200) and append gates.evaluate audit entry
synapse gate evaluate --data-dir <SHADOW_DATA_DIR> --persist --json

# Export a specific persisted evaluation (omit --evaluation-id to evaluate live read-only)
synapse gate export --data-dir <SHADOW_DATA_DIR> --evaluation-id <EVAL_ID> --format markdown
```

All 9 flags share one `FlagSet` in `cmd/synapse/gate_cmd.go` (`--format`, `--limit`, and `--evaluation-id` are validated across all subcommands before `switch sub`, so malformed values fail even when ignored): `--data-dir` applies to all subcommands; `--limit` (`1..200`, default `20`) applies only to `status` (which always emits JSON and ignores valid `--format`, `--json`, `--shadow-days`, `--panic-shadow-days`, `--standby-days`, `--persist`, and `--evaluation-id`); `--format` (`json|markdown`, default `json`) and `--json` (forces `json`) apply to `evaluate` and `export`; `--persist` (default `false`) and `--shadow-days`, `--panic-shadow-days`, `--standby-days` (`1..3650` validated solely on `evaluate` in `internal/gatecheck/service.go`, `0` uses defaults) apply only to `evaluate` (live `export` ignores day overrides); and `--evaluation-id` applies only to `export`.

### 3.2 Eight Replacement-Gate Tracks & Mandatory Criteria

Every track evaluates six criteria (`docs/ROADMAP.md` section 4): `shadow_run` (`E16` approved target: `14d` standard / `28d` `panic`, starting upon owner shadow-deployment activation; `v1` wire field `advisory_estimate_e16: true`), `live_drill`, `rollback_plan`, `owner_signoff` (always `pending_owner_signoff`), `warm_standby` (always `parallel_active`, `30d` approved `E16` target with clean snapshot), and `blackbox_audit` (valid non-empty SHA-256 chain). `overall_verdict` returns `ready_for_owner_review` or `blocked`; `cutover_allowed` stays `false`.

| Track | ID | Phase | Shadow Target (`E16`) | Required Live-Drill Evidence | Rollback Anchor |
| :---: | :--- | :---: | :---: | :--- | :--- |
| 1 | `health_status` | `P3` | `14d` | `health_incidents >= 1` | [`#track-1-p3-health_status`](../docs/REPLACEMENT_GATES.md#track-1-p3-health_status) |
| 2 | `alerts_logs` | `P4` | `14d` | `alert_deliveries` with `status = 'delivered' >= 1` | [`#track-2-p4-alerts_logs`](../docs/REPLACEMENT_GATES.md#track-2-p4-alerts_logs) |
| 3 | `ai_sentinel` | `P5` | `14d` | `events` with `topic = 'ai.triage.completed' >= 1` | [`#track-3-p5-ai_sentinel`](../docs/REPLACEMENT_GATES.md#track-3-p5-ai_sentinel) |
| 4 | `backup_orch` | `P6` | `14d` | `backup_restore_drills` with `verified = 1 >= 1` | [`#track-4-p6-backup_orch`](../docs/REPLACEMENT_GATES.md#track-4-p6-backup_orch) |
| 5 | `panic_breakglass` | `P6` | `28d` | `panic_drills` with `verified = 1 >= 1` + valid non-empty `panic_action_log` chain | [`#track-5-p6-panic_breakglass`](../docs/REPLACEMENT_GATES.md#track-5-p6-panic_breakglass) |
| 6 | `stacks_deploy_edge_security` | `P7` | `14d` | `deploy_rollbacks` with `status = 'succeeded' >= 1` | [`#track-6-p7-stacks_deploy_edge_security`](../docs/REPLACEMENT_GATES.md#track-6-p7-stacks_deploy_edge_security) |
| 7 | `stage6_nextjs_mjs` | `P7c` | `14d` | `playbook_runs` with `status IN ('succeeded','rolled_back') >= 1` + `system_update_plans >= 1` | [`#track-7-p7c-stage6_nextjs_mjs`](../docs/REPLACEMENT_GATES.md#track-7-p7c-stage6_nextjs_mjs) |
| 8 | `archive_compliance` | `P8` | `14d` | `archive_signed_digests` with `verified = 1 >= 1` + `archive_compliance_reports >= 1` | [`#track-8-p8-archive_compliance`](../docs/REPLACEMENT_GATES.md#track-8-p8-archive_compliance) |

Track 8 note (`Track8CleanRoomNote`, `[BB-128]`): new `internal/auth` audit entries emit HMAC `ip_tag` digests; historical pre-`[BB-128]` `audit_logs` rows containing raw-IP literals remain flagged as `advisory_history_check` for `422 clean_room_violation` review before archive cut-over.

### 3.3 `Readiness` UI Tab, `synapse usage export`, and Non-Destructive Panic Drill

- **Embedded `Readiness` tab (`TabID = "readiness"`):** Sign in to the embedded Go Core SPA to review the readiness advisory banner (which retains the pre-`[BB-150]` `E16 [OPEN]` `v1` wire/UI label alongside `cutover_allowed: false` and `owner_signoff_required: true`), per-track criterion rows, Core A/B slot status, and JSON/Markdown downloads backed by `/api/v2/gates`, `/api/v2/gates/status`, `/api/v2/gates/evaluate`, `/api/v2/gates/export`, and `/api/v2/core-update*`.
- **Clean-room `N2` usage export check (`cmd/synapse/usage_cmd.go`):** Requires an existing `synapse.db` unless `--persist` is passed (`--from`/`--to` are aliases of `--period-start`/`--period-end`; `--format` is `json|csv`, default `json`; `--json` conflicts with `--format csv`):

  ```bash
  synapse usage export \
    --data-dir <SHADOW_DATA_DIR> \
    --tenant-id default \
    --from 2026-12-01T00:00:00Z \
    --to 2026-12-30T00:00:00Z \
    --format json
  ```

- **Non-destructive break-glass drill (`cmd/synapse/panic_cmd.go`):** Runs in `no-core-local` mode with zero firewall mutation. Use `--data-dir` (derives the key from local `.synapse-master.key` / `SYNAPSE_MASTER_KEY` or accepts `--key-file` / `SYNAPSE_PANIC_BREAKGLASS_KEY_B64`) or isolated `--bundle` (requires `--key-file` or `SYNAPSE_PANIC_BREAKGLASS_KEY_B64`):

  ```bash
  synapse panic drill --data-dir <SHADOW_DATA_DIR> --node <CANARY_NODE_ID>
  # Or isolated no-core bundle check:
  synapse panic drill --bundle <BUNDLE_PATH> --key-file <KEY_FILE_0600>
  ```

  Confirm JSON output reports `"ok":true`, `"verified":true`, `"decrypt_ok":true`, `"ai_blocked":true`, `"lockdown_verified":true`, `"protected_ports_preserved":true`, `"replay_blocked":true`, `"release_verified":true`, and `"action_chain_valid":true`. To populate SQLite Track 5 evidence (`panic_drills` and `panic_action_log`), also run an authenticated drill from the `Panic` UI tab (`POST /api/v2/panic/drills`) while `modules/panic` is active.

---

## 4. Single-Canary-First Self-Update Procedure (`R7`)

### 4.1 Stop-on-Failure and Canary Gating Rules

1. Always update **one** designated canary node (`<CANARY_NODE_ID>`, `SelectCanaryBatch`) before touching any remaining node.
2. Advance to remaining fleet nodes **only** when `axon update confirm` exits `0` with `"confirmed": true`, `"rolled_back": false`, `"no_pending_update": false`, empty `failed_slot` and `rollback_reason`, and `"can_proceed_fleet_rollout": true` (`CanProceedFleetRollout`).
3. **Stop immediately** on any download, checksum, signature, self-test, `pending_confirmation`, restart, or watchdog error; inspect `status` and roll back before retrying. Never bypass signature pairing errors when keys are configured.

### 4.2 Node Agent A/B Self-Update (`axon update`)

`axon update <status|stage|apply|confirm|rollback>` keeps `--root-dir` (default `/var/lib/axon/updater`, env `AXON_UPDATE_ROOT_DIR`) strictly separate from read-only `--config-dir` (default `/etc/axon`), preserving `0600` mTLS identity files (`config.json`, `ca.crt`, `node.crt`, `node.key`; legacy compatibility filenames `client.crt`/`client.key` are also left untouched when present) byte-for-byte. `--json` defaults to `true`. Optional key env vars: `AXON_UPDATE_MINISIGN_PUB`, `AXON_UPDATE_MINISIGN_PUB_FILE` (loopback-only test opt-in: `AXON_UPDATE_ALLOW_LOOPBACK_HTTP=1` or `--allow-loopback-http`).

```bash
# 1. Inspect active slot and pending confirmation state
axon update status --root-dir <AXON_UPDATER_DIR> --config-dir <AXON_CONFIG_DIR>

# 2. Stage candidate binary into inactive slot (creates chk-axon-... checkpoint + 0600 staged-plan.json)
#    Optional first-run seeding: --bootstrap-from /usr/local/bin/axon --bootstrap-version v2.5.1
#    Optional paired signature (when Wave 3B keys exist): --pubkey-file <PUBKEY_PATH> --sig-url <URL> (or --sig-file <PATH>)
#    Optional TLS CA bundle: --ca-file <CA_PEM_PATH> · --timeout defaults/caps at 2m
axon update stage \
  --root-dir <AXON_UPDATER_DIR> \
  --config-dir <AXON_CONFIG_DIR> \
  --url <RELEASE_BASE_URL>/axon-linux-amd64 \
  --sha256 <EXPECTED_64_HEX_SHA256> \
  --target-version v2.5.1

# 3. Promote staged-plan.json, flip current pointer, and restart systemd unit (re-pass key+sig flags if keys are set)
axon update apply \
  --root-dir <AXON_UPDATER_DIR> \
  --config-dir <AXON_CONFIG_DIR> \
  --restart-systemd \
  --systemd-unit axon.service

# 4. Run live mTLS 1.3 watchdog across all active Core targets (--timeout default 30s, max 60s)
axon update confirm --root-dir <AXON_UPDATER_DIR> --config-dir <AXON_CONFIG_DIR> --timeout 30s
```

Verify `"checkpoint_id": "chk-axon-..."` after `stage` and `"can_proceed_fleet_rollout": true` after `confirm`. On failure, `confirm` automatically rolls back to the previous slot and exits `1`; for manual rollback (avoid URLs or secrets in `--reason`), run:

```bash
axon update rollback \
  --root-dir <AXON_UPDATER_DIR> \
  --config-dir <AXON_CONFIG_DIR> \
  --restart-systemd \
  --systemd-unit axon.service \
  --reason "canary validation failed"
```

### 4.3 Go Core Binary A/B Self-Update (`synapse update`)

`synapse update <status|check|stage|apply|confirm|rollback>` stores slots strictly under `<data-dir>/core-updates/` (`slots/slot-{a,b}/synapse`, `current`, `update-state.json`, `checkpoints/chk-core-...`, `.update.lock`), leaving `synapse.db*`, `.synapse-master.key`, and `0600` tokens untouched. `--channel` defaults to `stable` (`stable|beta|canary`, env `SYNAPSE_COREUPDATE_CHANNEL`). `--json` defaults to `false`. `check`/`stage` require a `minisign` public key (`--pubkey`, `--pubkey-file`, `SYNAPSE_COREUPDATE_MINISIGN_PUB`, or `SYNAPSE_COREUPDATE_MINISIGN_PUB_FILE`). Loopback HTTP testing requires `--allow-loopback-http` or `SYNAPSE_COREUPDATE_ALLOW_LOOPBACK_HTTP=1`.

```bash
# 1. Inspect current Core slot and checkpoints (up to 20)
synapse update status --data-dir <SHADOW_DATA_DIR> --json

# 2. Check channel manifest (HTTPS required)
synapse update check --data-dir <SHADOW_DATA_DIR> --channel stable \
  --manifest-url <RELEASE_BASE_URL>/manifest.json --pubkey-file <PUBKEY_PATH> --json

# 3. Stage candidate (writes chk-core-... checkpoint; runs --version + isolated --verify-audit self-test)
synapse update stage --data-dir <SHADOW_DATA_DIR> --channel stable \
  --manifest-url <RELEASE_BASE_URL>/manifest.json --pubkey-file <PUBKEY_PATH> --json

# 4. Switch active slot pointer (sets pending_confirmation: true), then restart synapse service
synapse update apply --data-dir <SHADOW_DATA_DIR> --json

# 5. Confirm via /healthz watchdog (--timeout default 15s, max 60s; auto-rolls back on failure)
#    Use --allow-loopback-http only when probing http://127.0.0.1:8090/healthz
#    Omitting --healthz-url performs manual confirmation without probing
synapse update confirm --data-dir <SHADOW_DATA_DIR> \
  --healthz-url https://127.0.0.1:8090/healthz --timeout 15s --json
```

---

## 5. Emergency No-Core Break-Glass & `< 5 min` Rollback Procedure

### 5.1 Offline No-Core Break-Glass (`synapse panic`)

When Core, AI, and WebUI are unreachable, connect via out-of-band `SSH` or `WireGuard` and run `synapse panic <status|lockdown|release|drill>` (`ADR-032`, `E4`, `R4`, `R21`). Zero CLI secret flags exist:

- `--bundle` and `--data-dir` are mutually exclusive; optional `--state-file` overrides the tamper-evident `0600` offline state file.
- `--key-file` is accepted on `lockdown`, `release`, and `drill` (**not** `status`). Isolated `--bundle` mode requires `--key-file` or `SYNAPSE_PANIC_BREAKGLASS_KEY_B64`; `--data-dir` mode falls back to local `.synapse-master.key` / `SYNAPSE_MASTER_KEY`.
- `--target` (`DEFCON_1`, `DEFCON_2`, or `DEFCON_3`) is accepted **only** on `lockdown`. `release` always targets `DEFCON_5`.
- `SYNAPSE_PANIC_ACTOR` defaults to `cli:breakglass`; AI/MCP actors are deterministically rejected (`ai_actor_forbidden`). Supply TOTP via `--totp-stdin` or `SYNAPSE_PANIC_TOTP_CODE` (never as a CLI argument).

```bash
# Check offline panic state (does not take --key-file)
synapse panic status --bundle <BUNDLE_PATH>

# Escalate to DEFCON_1 while reading TOTP silently (preserves loopback, ssh_port, wireguard_port, core_tunnel_port)
read -r -s -p "TOTP code: " TOTP_INPUT && printf '\n'
printf '%s\n' "$TOTP_INPUT" | synapse panic lockdown \
  --bundle <BUNDLE_PATH> --key-file <KEY_FILE_0600> \
  --target DEFCON_1 --reason "out-of-band containment" --totp-stdin
unset TOTP_INPUT

# Release back to DEFCON_5 once the incident is resolved
read -r -s -p "TOTP code: " TOTP_INPUT && printf '\n'
printf '%s\n' "$TOTP_INPUT" | synapse panic release \
  --bundle <BUNDLE_PATH> --key-file <KEY_FILE_0600> \
  --reason "incident resolved" --totp-stdin
unset TOTP_INPUT
```

### 5.2 `< 5 min` Binary Slot & Legacy Cockpit Rollback

1. **Revert the binary slot:** Run `synapse update rollback --data-dir <SHADOW_DATA_DIR> --reason "operator rollback to previous slot" --json` (max `512` bytes, no `://` or `//` URLs in `--reason`) and restart `synapse.service`, or run `axon update rollback` on affected nodes.
2. **Revert operator routing and disable shadow modules:** Point external reverse-proxy upstreams and operator workflows back to the unchanged `v2.5.1` cockpit (`core-web` `:3000`, `core-gateway` `:8081`/`:8443`) and follow the track-specific anchor in [`docs/REPLACEMENT_GATES.md`](../docs/REPLACEMENT_GATES.md) (`#track-1-p3-health_status` through `#track-8-p8-archive_compliance`).
3. **Preserve history during rollback:** Stop `synapse.service` (or set `--modules echo`) **without** passing `--purge` to `synapse install --uninstall`, keeping `<SHADOW_DATA_DIR>/synapse.db*`, hash-chained audit logs, `.synbak` backups, and sealed `archive` digests intact for post-mortem inspection.

### 5.3 30-Day Warm Standby & Blackbox `[BB-XXX]` Audit Record

- After explicit project owner sign-off on any replacement track, keep the retired legacy service or cockpit **stopped-but-ready with a clean snapshot** for **30 days** (resolved `E16`, `[BB-150]`, [`docs/ROADMAP.md`](../docs/ROADMAP.md) section 4; starts after the owner-activated `14`/`28`-day parallel shadow window and explicit owner sign-off) before final decommissioning.
- Prepend a sequential `[BB-XXX]` entry in [`memory/BLACKBOX.md`](../memory/BLACKBOX.md) documenting every manual cut-over decision, emergency `synapse panic` lockdown/release, or rollback (with timestamp, actor, checkpoint ID, affected track, and verification output).
