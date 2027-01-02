# Replacement Gates and Rollback Anchors

This document defines the read-only readiness gates and rollback procedures for replacing legacy tools with Synapse modules. It aligns with `docs/ROADMAP.md` section 4 and `ADR-040`.

## Policy Summary

- Evaluation runs read-only through `internal/gatecheck` using `store.ReaderDB()` and `audit.Verify`, exposed via the `synapse gate {status,evaluate,export}` CLI, authenticated `/api/v2/gates`, `/api/v2/gates/status`, `/api/v2/gates/evaluate`, and `/api/v2/gates/export` HTTP endpoints, and the bilingual embedded `Readiness` tab (`TabID = "readiness"`, `ADR-040`).
- Day targets (`14` standard parallel shadow days, `28` security-critical `panic` parallel shadow days in `P6`, and `30` warm-standby days with a clean snapshot before final removal) are project-owner-approved durations under resolved `E16` (`[BB-150]`, [`OPEN-QUESTIONS.md`](./OPEN-QUESTIONS.md) §2), matching the compiled-in `internal/gatecheck` defaults (`DefaultShadowDaysTarget = 14`, `DefaultPanicShadowDaysTarget = 28`, `DefaultStandbyDaysTarget = 30`).
- Operational shadow-day tracking itself starts only when the project owner activates the shadow deployment. Because `internal/gatecheck` evaluates observed SQLite timestamp spans read-only without authorizing cut-over, the `synapse.replacement-gates.v1` wire/SQLite field `advisory_estimate_e16: true` (`0019_p8_coreupdate_gates.sql` `CHECK (advisory_estimate_e16 IN (1))`) and the pre-`[BB-150]` `E16 [OPEN]` label strings in `gatecheck` summaries/Markdown exports and the embedded `Readiness` tab banner remain unchanged in code for wire/schema compatibility.
- Configurable targets must stay within `1` to `3650` days (`MaxDaysTarget = 3650`). Zero values resolve to the documented defaults.
- `cutover_allowed` always remains `false`. No automated code path performs cut-over or decommissions a legacy service.
- `overall_verdict` returns `ready_for_owner_review` only when all technical criteria across all eight tracks pass and the audit chain is valid and non-empty.
- `overall_verdict` returns `blocked` when any technical criterion fails, when the audit chain is empty (`audit_chain_empty`), or when chain verification fails (`audit_chain_invalid` or `audit_verify_error`).
- Shadow-window spans ignore malformed timestamps and timestamps newer than evaluation time so future-dated or clock-skewed rows cannot inflate readiness.
- Step-by-step operator commands for parallel shadow startup, daily gate checks, canary updates, and rollback live in [`../playbooks/03-shadow-rollout-and-replacement-gate-sop.md`](../playbooks/03-shadow-rollout-and-replacement-gate-sop.md).

## Mandatory Gate Criteria

Every replacement track evaluates six criteria from `docs/ROADMAP.md` section 4:

1. `shadow_run`: Observed UTC span across the track tables meets the owner-approved `E16` target (`14` days standard, `28` days for `panic_breakglass`; operational shadow-day tracking starts only when the project owner activates the shadow deployment). Emits `advisory_estimate_e16: true` in the `synapse.replacement-gates.v1` schema.
2. `live_drill`: Verified real rows prove fault detection, delivery, triage, restore, break-glass verification, rollback, or sealed compliance artifacts exist in SQLite.
3. `rollback_plan`: The track references a valid rollback anchor inside this document.
4. `owner_signoff`: Always reports `pending_owner_signoff` with `owner_signoff_required: true`. This criterion never auto-passes.
5. `warm_standby`: Always reports `parallel_active` with the owner-approved `30`-day warm-standby target (retired service kept stopped-but-ready with a clean snapshot before removal; emits `advisory_estimate_e16: true` in the `v1` schema). This criterion never auto-passes.
6. `blackbox_audit`: Requires `audit.Verify` to confirm a valid, non-empty SHA-256 chain.

## Track 1 P3 health_status

- Evidence tables: `health_monitors`, `health_probe_samples`, `health_incidents`, `status_pages`.
- Live drill requirement: At least one recorded row in `health_incidents`.
- Rollback procedure: Keep the legacy uptime monitor enabled. Route operator checks back to the legacy status endpoint. Disable the shadow `health` module flag in Core startup config without dropping SQLite history.

## Track 2 P4 alerts_logs

- Evidence tables: `alert_rules`, `alert_deliveries`, `log_saved_queries`.
- Live drill requirement: At least one row in `alert_deliveries` with `status = 'delivered'`.
- Rollback procedure: Re-enable legacy alert routing rules and silence duplicate Synapse notification channels. Retain `alert_deliveries` and `log_saved_queries` for post-mortem inspection.

## Track 3 P5 ai_sentinel

- Evidence tables: `ai_conversations`, `ai_provider_usage`, `events` (`topic = 'ai.triage.completed'`).
- Live drill requirement: At least one event row with `topic = 'ai.triage.completed'`.
- Rollback procedure: Switch operator triage back to the legacy workflow and pause autonomous triage triggers. Leave scrubbed conversation and usage records intact in SQLite.

## Track 4 P6 backup_orch

- Evidence tables: `backup_policies`, `backup_runs`, `backup_restore_drills`.
- Live drill requirement: At least one row in `backup_restore_drills` with `verified = 1`.
- Rollback procedure: Restore scheduled backups using the legacy cron or backup controller while keeping verified Core archive files read-only on disk.

## Track 5 P6 panic_breakglass

- Evidence tables: `panic_states`, `panic_drills`, plus `store.VerifyPanicActionChain` over `panic_action_log`.
- Shadow window target: `28` days (`E16` approved security-critical `P6` parallel shadow duration; operational shadow-day tracking starts upon owner activation).
- Live drill requirement: At least one row in `panic_drills` with `verified = 1` and a valid, non-empty `panic_action_log` hash chain. An empty chain emits `panic_action_chain_empty`; a broken chain emits `panic_action_chain_invalid`.
- Rollback procedure: Execute the documented out-of-band break-glass procedure directly over protected management access (`SSH` or `WireGuard`) and keep legacy emergency controls armed until the project owner approves retirement.

## Track 6 P7 stacks_deploy_edge_security

- Evidence tables: `stacks_definitions`, `deploy_rollbacks`, `edge_routes`, `security_findings`.
- Live drill requirement: At least one row in `deploy_rollbacks` with `status = 'succeeded'`.
- Rollback procedure: Revert compose deployments, edge routes, and firewall rules to the prior known-good revision recorded by the latest checkpoint and keep external reverse-proxy configs versioned separately.

## Track 7 P7c stage6_nextjs_mjs

- Evidence tables: `blueprint_deployments`, `playbooks`, `playbook_runs`, `system_update_plans`.
- Live drill requirement: At least one row in `playbook_runs` with `status IN ('succeeded','rolled_back')` and at least one row in `system_update_plans`. Missing plans emit `system_update_plan_missing`.
- Rollback procedure: Re-route transitional `/api/*` paths to the optional legacy web add-on behind the Go front-door proxy without deleting Core SQLite records.

## Track 8 P8 archive_compliance

- Evidence tables: `archive_policies`, `archive_signed_digests`, `archive_compliance_reports`.
- Live drill requirement: At least one row in `archive_signed_digests` with `verified = 1` and at least one row in `archive_compliance_reports`. Any report row counts toward drill evidence, including `attention_required` or `non_compliant` reports produced by a drill. Missing reports emit `compliance_report_missing`.
- Clean-room remediation (`[BB-128]`, `[BB-130]`): New `internal/auth` audit entries replace raw client `"ip"` literals in `audit_logs.details_json` with Vault-HKDF-keyed `ip_tag` digests (`internal/auth/audit_redact.go`, failing closed to `"ip-unavailable"` if the Vault subkey is unavailable) and redact untrusted pre-lookup login targets (including embedded word-boundary secret-token patterns), so fresh audit chains seal from `seq=1` without `422 clean_room_violation`. `internal/gatecheck.Track8CleanRoomNote` now emits an `advisory_history_check` noting `[BB-128]` remediation for new writes while flagging historical pre-`[BB-128]` SQLite rows for cut-over review.
- Rollback procedure: Keep legacy log export scripts active and read-only alongside sealed Core digest snapshots. Never delete sealed digest artifacts during rollback.

## Persistence and Audit Discipline

- `gatecheck.Evaluate` is read-only by default (`Persist: false`) and performs zero database writes.
- Passing `Persist: true` appends one clean-room summary row to `replacement_gate_evaluations` with FIFO retention capped at `200` rows by `rowid ASC`.
- `report_sha256` is the lowercase SHA-256 hex digest of Go `json.Marshal` over the report struct with `report_sha256` cleared. Go escapes `<`, `>`, and `&` inside JSON strings. This digest binds the stored summary row offline only and does not re-hash live SQLite evidence tables.
- Every manual retirement decision requires a sequential `[BB-XXX]` record in `memory/BLACKBOX.md`.
