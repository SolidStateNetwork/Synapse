-- Core-owned P8 Slice 2b Core A/B self-update event log and read-only replacement-gate evaluations (ADR-040).
-- Strictly secret-free, token-free, password-free, key-free, URL-free, IP-free, command-free, and shell-free.

CREATE TABLE IF NOT EXISTS core_update_events (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    action TEXT NOT NULL CHECK (action IN ('check','stage','apply','confirm','rollback','auto_rollback')),
    channel TEXT NOT NULL DEFAULT '' CHECK (channel IN ('stable','beta','canary','')),
    outcome TEXT NOT NULL CHECK (outcome IN ('ok','noop','rejected','failed','rolled_back')),
    active_slot TEXT NOT NULL DEFAULT '' CHECK (active_slot IN ('a','b','')),
    target_slot TEXT NOT NULL DEFAULT '' CHECK (target_slot IN ('a','b','')),
    from_version TEXT NOT NULL DEFAULT '' CHECK (length(from_version) <= 64),
    to_version TEXT NOT NULL DEFAULT '' CHECK (length(to_version) <= 64),
    artifact_sha256 TEXT NOT NULL DEFAULT '' CHECK (artifact_sha256 = '' OR (length(artifact_sha256) = 64 AND artifact_sha256 NOT GLOB '*[^0-9a-f]*')),
    signer_id TEXT NOT NULL DEFAULT '' CHECK (signer_id = '' OR (length(signer_id) = 16 AND signer_id NOT GLOB '*[^0-9A-F]*')),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    actor TEXT NOT NULL DEFAULT '' CHECK (length(actor) <= 96),
    reason_class TEXT NOT NULL DEFAULT '' CHECK (length(reason_class) <= 64),
    created_at TEXT NOT NULL CHECK (length(created_at) BETWEEN 1 AND 64)
);

CREATE TABLE IF NOT EXISTS replacement_gate_evaluations (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    overall_verdict TEXT NOT NULL CHECK (overall_verdict IN ('ready_for_owner_review','blocked')),
    ready_tracks INTEGER NOT NULL CHECK (ready_tracks BETWEEN 0 AND 8),
    blocked_tracks INTEGER NOT NULL CHECK (blocked_tracks BETWEEN 0 AND 8),
    shadow_days_target INTEGER NOT NULL CHECK (shadow_days_target BETWEEN 1 AND 3650),
    panic_shadow_days_target INTEGER NOT NULL CHECK (panic_shadow_days_target BETWEEN 1 AND 3650),
    standby_days_target INTEGER NOT NULL CHECK (standby_days_target BETWEEN 1 AND 3650),
    advisory_estimate_e16 INTEGER NOT NULL DEFAULT 1 CHECK (advisory_estimate_e16 IN (1)),
    owner_signoff_required INTEGER NOT NULL DEFAULT 1 CHECK (owner_signoff_required IN (1)),
    audit_chain_valid INTEGER NOT NULL CHECK (audit_chain_valid IN (0,1)),
    audit_entry_count INTEGER NOT NULL CHECK (audit_entry_count >= 0),
    tracks_json TEXT NOT NULL CHECK (length(CAST(tracks_json AS BLOB)) BETWEEN 2 AND 65536 AND json_valid(tracks_json) AND json_type(tracks_json) = 'array'),
    report_sha256 TEXT NOT NULL CHECK (length(report_sha256) = 64 AND report_sha256 NOT GLOB '*[^0-9a-f]*'),
    actor TEXT NOT NULL DEFAULT '' CHECK (length(actor) <= 96),
    evaluated_at TEXT NOT NULL CHECK (length(evaluated_at) BETWEEN 1 AND 64),
    CHECK (ready_tracks + blocked_tracks = 8),
    CHECK (overall_verdict != 'ready_for_owner_review' OR (ready_tracks = 8 AND blocked_tracks = 0 AND audit_chain_valid = 1 AND audit_entry_count >= 1))
);

CREATE INDEX IF NOT EXISTS idx_core_update_events_created_at ON core_update_events(created_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_core_update_events_action_outcome ON core_update_events(action, outcome, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_replacement_gate_evals_evaluated_at ON replacement_gate_evaluations(evaluated_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_replacement_gate_evals_verdict_evaluated ON replacement_gate_evaluations(overall_verdict, evaluated_at DESC);
