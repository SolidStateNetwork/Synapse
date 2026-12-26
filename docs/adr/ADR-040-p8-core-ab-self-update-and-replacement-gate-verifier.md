# ADR-040: P8 Core A/B Self-Updater (`internal/coreupdate`) and Read-Only Replacement-Gate Readiness Suite (`internal/gatecheck`)

- **Status:** Accepted (Slice 2a: `internal/coreupdate` engine; Slice 2b–2d scheduled)
- **Date:** 2026-12-26
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `Z5`, `Z8`, `D1`, `D7`, `E16`, `E17`, `N4`, `R7`, `R21`, `ADR-002`, `ADR-004`, `ADR-018`, `ADR-020`, `ADR-021`, `ADR-026`–`ADR-039`, `docs/ROADMAP.md` §4, `docs/OPEN-QUESTIONS.md`

## Context

The `axon` node agent ships an A/B slot updater (`agents/axon/internal/updater`, protected taboo path) and Go Core ships a pure-Go `minisign` verifier (`internal/minisign`, `ADR-021`). `cmd/synapse` lacks a Core A/B self-updater with channel manifests (`stable`, `beta`, `canary`), pre-staging signature verification, `os.OpenRoot` confinement, and `/healthz` auto-rollback. Meanwhile `docs/ROADMAP.md` §4 requires six evidence checks before retiring any legacy tool or `apps/core-web`, while `E16` remains `[OPEN]`.

## Decision

Deliver Wave 2C (`P8 Slice 2a–2d`) with zero `go.mod`/`go.sum` changes and zero edits to §3 taboo paths (`agents/axon/**`, `internal/{vault,auth,audit}/**`, `internal/gateway/{pki,hub}/**`, `apps/core-web/**`, `packages/mcp-server/**`, `internal/mcp/server.go`, `cmd/synapse/modules_wiring.go`, `release.yml`, `ADR-020`–`ADR-023`, `ui/src/styles.css`, `ui/package*.json`, `ui/src/__tests__/{i18n,layout}.test.ts`). Default `--modules` remains `echo`.

### 1. Slice 2a — `internal/coreupdate` (60th First-Party Go Package)

- **Imports:** Only Go stdlib, `internal/minisign`, and `internal/probeguard`.
- **Channel Manifest & Anti-Rollback:** Channels `stable`, `beta`, `canary`. `ChannelManifest` (`<= 256 KiB`, strict `DisallowUnknownFields()` + trailing-token check) has `{schema_version:"synapse.core-update.manifest.v1", channel, generated_at, releases:[{version, min_version?, published_at, sums_url, sums_sig_url, artifacts:[{os, arch, name, url, sha256, size_bytes}]}]}`. Versions use SemVer 2.0.0 with optional leading `v`; `ParseChannelManifest` rejects duplicate `(os, arch)` entries, `min_version > version`, and non-lowercase 64-hex `sha256` digests. `SelectRelease` enforces `min_version` (`ErrMinVersionNotMet`) and blocks downgrades (`ErrDowngradeBlocked`).
- **Transport & Pre-Staging Signature Gate:** `ValidateFetchURL` runs `probeguard.ValidateTargetURL`, rejects `u.Fragment`/`u.RawFragment`, userinfo, zoned IPv6 (`%`), `Is4In6()`, and trailing-dot `localhost.`. HTTPS (`TLS 1.2+`, `Proxy: nil`, `DisableKeepAlives: true`, redirects -> `ErrRedirectBlocked`) is mandatory; private RFC1918/ULA HTTPS stays allowed per `probeguard.IsBlockedIP`. Plain `http://` is permitted only when `AllowLoopbackHTTP == true` and host is `127.0.0.1`, `::1`, or case-insensitive `localhost` where **every** DNS answer is loopback, pinned at dial time with `net.Dialer.Control`. Candidate downloads cap at `64 MiB` (`ErrDownloadTooLarge`), `SHA256SUMS.txt` at `4 MiB`, `.minisig` at `64 KiB`. `minisign.KeyRing` must be non-empty; **never** call `VerifyArtifactWithSums` (bypasses `os.OpenRoot`). Verify `SHA256SUMS.txt` signature first, compare lowercase 64-hex manifest `sha256` with `subtle.ConstantTimeCompare` against `ChecksumResult.SHA256Hex`, bind `version=<v>` and `channel=<c>` when present in verified `TrustedComment` (both required when `RequireSignedComment`), stream candidate to a temp `0600` file inside the jailed root, and run `minisign.VerifyChecksumManifest` **before** promoting to a slot (unlinking temp file on any error). Raw `*url.Error` values are unwrapped so URLs/tokens/redirect targets never leak into returned errors or persisted state.
- **Jailed A/B Layout (`os.OpenRoot`):** Reject symlinked `<DataDir>`. Open `<DataDir>/core-updates/` via `os.OpenRoot` + `os.Lstat`/`os.SameFile`. Use fd-level `f.Chmod` only (never `root.Chmod`), `O_CREATE|O_EXCL`, pre-`Rename` `Lstat` + `os.SameFile`, and parent-dir `Sync()`. Layout: `0700` dirs (`core-updates`, `slots`, `slots/slot-{a,b}`, `checkpoints`), `0700` binaries (`slots/slot-{a,b}/synapse`), `0600` `current` pointer file (`"slots/slot-{a,b}/synapse\n"`; reads matching relative symlinks via `root.Lstat`+`root.Readlink` and cross-checks against `update-state.json`), `0600` `update-state.json` (`<= 64 KiB` enforced on write), `0600` `checkpoints/chk-core-<UTC>-<12hex>.json` (FIFO cap `50` on disk, separate from SQLite `0011` so binary recovery survives DB issues), and an advisory lockfile `.update.lock` (`flock`/`LOCK_EX|LOCK_NB` on POSIX, inode-verified fallback) coordinating concurrent CLI/HTTP writers. Symlink/escape/non-regular returns `ErrPathViolation`; malformed content/pointer target/split-brain returns `ErrCorruptState`. Live `<DataDir>/synapse.db*`, `.synapse-master.key`, and `.synapse-*.token` are never opened for write, modified, or chmodded.
- **Self-Test, Switch & Watchdog:** `Stage` verifies signature/digest **before** creating `chk-core-...` and promoting to inactive slot, then runs injectable `BinaryValidator` (default `ExecBinaryValidator`: fixed-argv zero-shell `<bin> --version` matching target version and `<bin> --data-dir <ephemeral0700OutsideDataDir> --verify-audit` with `defer os.RemoveAll`, scrubbed env, `10s` timeout, `WaitDelay: 2s`, mutex-guarded `64 KiB` capped output, exit `0`, strict JSON `Valid == true`). `Apply` fails with `ErrPendingConfirmation` (`409`) if already pending, otherwise swaps `current`, stores `previous_*`, and sets `PendingConfirmation: true` (reverting `current` on `writeUpdateState` failure). Binary restart is external (`systemd`/operator). `Confirm` clears `PendingConfirmation`. `Rollback` restores `previous_slot` (`ErrNoRollbackSlot` / `409` if empty). `ConfirmOrRollback` probes loopback `/healthz` with `requireLoopback: true` even for HTTPS `localhost`, requiring HTTP `200`, `"status":"ok"`, `"service":"synapse-core"`, and normalized `"version" == <active_version>`, then confirms/rolls back via locked CAS matching `(active_slot, active_version, active_sha256)`.

### 2. Slice 2b — Migration `0019_p8_coreupdate_gates.sql`, `internal/gatecheck` (61st Package) & `docs/REPLACEMENT_GATES.md`

- **Schema (`LatestSchemaVersion = 19`):** Update `internal/store/{migrations.go,store_test.go,widgets_status_test.go,archive_constraints_test.go}`. Zero forbidden substrings (`secret`, `token`, `password`, `key`, `url`, `ip`, `command`, `shell`); FIFO cap `200` rows/table (`rowid ASC`):
  - `core_update_events(id, action, channel, outcome, active_slot, target_slot, from_version, to_version, artifact_sha256, signer_id, checkpoint_id, actor, reason_class, created_at)`: `action IN ('check','stage','apply','confirm','rollback','auto_rollback')`, `channel IN ('stable','beta','canary','')`, `outcome IN ('ok','noop','rejected','failed','rolled_back')`, slots `IN ('a','b','')`, lowercase 64-hex-or-empty `artifact_sha256`, uppercase 16-hex-or-empty `signer_id`, bounded text `length(...)`.
  - `replacement_gate_evaluations(id, overall_verdict, ready_tracks, blocked_tracks, shadow_days_target, panic_shadow_days_target, standby_days_target, advisory_estimate_e16, owner_signoff_required, audit_chain_valid, audit_entry_count, tracks_json, report_sha256, actor, evaluated_at)`: `overall_verdict IN ('ready_for_owner_review','blocked')`, `advisory_estimate_e16 IN (1)`, `owner_signoff_required IN (1)`, `ready_tracks + blocked_tracks = 8`, `length(tracks_json) BETWEEN 2 AND 65536 AND json_valid(tracks_json)`, lowercase 64-hex `report_sha256`.
- **Read-Only `internal/gatecheck` (strict `N4`, stdlib + `internal/{audit,store}`, `0` `os/exec`, `0` network):** Evaluates 8 tracks via `store.ReaderDB()` + `audit.Verify` (empty chain `TotalEntries == 0` -> `"blocked"` `audit_chain_empty`): `health_status` (`health_monitors`, `health_probe_samples`, `health_incidents`, `status_pages`), `alerts_logs` (`alert_rules`, `alert_deliveries`, `log_saved_queries`), `ai_sentinel` (`ai_conversations`, `ai_provider_usage`, `events` `ai.triage.completed`), `backup_orch` (`backup_policies`, `backup_runs`, `backup_restore_drills`), `panic_breakglass` (`panic_states`, `panic_drills`, `VerifyPanicActionChain`), `stacks_deploy_edge_security` (`stacks_definitions`, `deploy_rollbacks`, `edge_routes`, `security_findings`), `stage6_nextjs_mjs` (`blueprint_deployments`, `playbooks`, `playbook_runs`, `system_update_plans`), and `archive_compliance` (`archive_policies`, `archive_signed_digests`, `archive_compliance_reports`; notes open `internal/auth` raw-`"ip"` `422` clean-room condition). Criteria 4 (`owner_signoff_required: true`) and 5 (`standby_days_target: 30`, `"parallel_active"`) never auto-pass; `ready_for_owner_review` means all technical criteria (shadow window `>= 14`/`28` advisory `[OPEN E16]`, live drill, `docs/REPLACEMENT_GATES.md#track-*` rollback anchor, audit chain) pass while `cutover_allowed` remains `false`.

### 3. Slice 2c — CLI, HTTP API (`0` Diff in `modules_wiring.go`) & Binary Smoke Test

- **CLI (`cmd/synapse/{main,update_cmd,gate_cmd}.go`):** Repeatable `--pubkey`/`--pubkey-file` combine into a `minisign.KeyRing`; URL rules match HTTP API; CLI `update` mutations persist to `core_update_events` + `audit_logs` when DB exists. `synapse gate evaluate` exits `0` on valid report (including `overall_verdict:"blocked"`) and `1` on runtime/input error. `/api/v2/core-update` manages the Core binary itself (distinct from Stage 6 `/api/v2/system-update` multi-node plans).

| Route | Methods | Role | Status Codes |
| :--- | :--- | :--- | :--- |
| `/api/v2/core-update`, `/api/v2/core-update/status`, `/events` | `GET` | `operator`/`admin` | `200`, `400`, `401`, `405`, `503` |
| `/api/v2/core-update/{check,stage,apply,confirm,rollback}` | `POST` | `admin`+CSRF | `200`, `400`, `401`, `403`, `405`, `409`, `413`, `422` (never `401`), `503` |
| `/api/v2/gates`, `/api/v2/gates/status` | `GET` | `operator`/`admin` | `200`, `400`, `401`, `405`, `503` |
| `/api/v2/gates/evaluate` | `POST` | `admin`+CSRF | `200`, `400`, `401`, `403`, `405`, `413`, `422`, `503` |
| `/api/v2/gates/export?format=json\|markdown` | `GET` | `operator`/`admin` | `200` (raw attachment, `nosniff`, `no-store`), `400`, `401`, `405`, `503` |

### 4. Slice 2d — Bilingual Embedded `Readiness` Tab (`TabID = "readiness"`)

- Add `ui/src/{readinessApi,readinessHelpers}.ts`, single-line double-quoted `ui/src/i18n/readiness{En,De}.ts` (informal `"du"`, `0` formal `"Sie"`), `ui/src/components/Readiness{Views,Forms}.tsx`, `ui/src/__tests__/readinessHelpers.test.ts` (imported by `viewHelpers.test.ts` carrying `localizeApiError` + layout ratchets). Wire `ui/src/i18n/{en,de,runtime}.ts`, `ui/src/App.tsx`, `ui/src/components/AppTabPanels.tsx`, `ui/src/shadowSnapshot.ts`, `scripts/ui-check/{catalog,server,bootstrap,views,matrix,run}.mjs`, `scripts/ui-check/views.test.mjs`, and `scripts/ui-check/README.md` (`66` views / `89` pairs / `356` checks, `14/14` role checks incl. `readinessRoleCheck`; new views `readiness`, `readiness-stage`, `readiness-confirm`).
- `ConfirmModal` bodies and inputs never echo keys, tokens, full digests, or checkpoint IDs; the Slots & Checkpoints table renders truncated 12-hex digests and safe checkpoint IDs.

## Verification

- `Slice 2a`: `-race -cover` (`>= 90%`) on `internal/coreupdate` (manifest, SemVer, fragment/mixed-DNS/`Is4In6`/redirect/64-MiB, pre-staging tamper rejection, `os.OpenRoot` symlink escape, fd-`Chmod`, stale-version `ConfirmOrRollback` rollback, byte-identical preserved Core files) + `playbooks/scripts/verify-go-coverage.sh` in CI.
- `Slice 2b–2d`: 4-module `go vet`, 4-platform `CGO_ENABLED=0` build, `update_gate_smoke_test.go`, `ui/` double build + `internal/ui/static` drift check, `scripts/ui-check/` `356/356`, `verify-lexicon-completeness.py` (`< 300`), and `>= 8` PNG visual inspections.

## Consequences

- Operators gain verified A/B Core updates and honest read-only readiness tracking with zero legacy cut-over or taboo-path risk.
- Production manifests fail closed until the project owner provisions offline `minisign` release keys (`ADR-021`).

## Alternatives Considered

- **Reusing `agents/axon/internal/updater` directly:** Rejected (taboo path, no channel manifests, no `os.OpenRoot`).
- **Post-write signature verification:** Rejected (exposes unverified executable on disk).
- **Auto cut-over on elapsed shadow days:** Rejected (`E16 [OPEN]`, `ROADMAP.md` §4 requires explicit owner sign-off).
- **HTTP `401` on signature failure:** Rejected (collides with session auth and causes UI logout).
