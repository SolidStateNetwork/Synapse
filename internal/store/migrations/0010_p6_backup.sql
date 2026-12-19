-- Core-owned P6 backup policies, runs, PBS verification results, and restore drills (ADR-031).
-- Never store PBS URLs, auth_id, auth_secret, or archive encryption keys in SQLite.

CREATE TABLE IF NOT EXISTS backup_policies (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('core_archive', 'pbs_monitor')),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    interval_s INTEGER NOT NULL CHECK (interval_s >= 60 AND interval_s <= 31536000),
    drill_interval_s INTEGER NOT NULL DEFAULT 0 CHECK (drill_interval_s = 0 OR (drill_interval_s >= 3600 AND drill_interval_s <= 31536000)),
    retain_count INTEGER NOT NULL DEFAULT 7 CHECK (retain_count >= 1 AND retain_count <= 10000),
    include_lexicon INTEGER NOT NULL DEFAULT 1 CHECK (include_lexicon IN (0, 1)),
    pbs_datastore TEXT NOT NULL DEFAULT '',
    pbs_node TEXT NOT NULL DEFAULT 'localhost',
    pbs_stale_hours INTEGER NOT NULL DEFAULT 26 CHECK (pbs_stale_hours >= 1 AND pbs_stale_hours <= 87600),
    pbs_timeout_ms INTEGER NOT NULL DEFAULT 10000 CHECK (pbs_timeout_ms >= 1000 AND pbs_timeout_ms <= 30000),
    last_drill_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS backup_runs (
    id TEXT PRIMARY KEY,
    policy_id TEXT NOT NULL REFERENCES backup_policies(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    artifact_rel_path TEXT NOT NULL DEFAULT '',
    ciphertext_sha256 TEXT NOT NULL DEFAULT '' CHECK (ciphertext_sha256 = '' OR (length(ciphertext_sha256) = 64 AND ciphertext_sha256 NOT GLOB '*[^0-9a-f]*')),
    plaintext_bytes INTEGER NOT NULL DEFAULT 0 CHECK (plaintext_bytes >= 0),
    ciphertext_bytes INTEGER NOT NULL DEFAULT 0 CHECK (ciphertext_bytes >= 0),
    entry_count INTEGER NOT NULL DEFAULT 0 CHECK (entry_count >= 0),
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN ('', 'invalid_input', 'snapshot_failed', 'size_limit', 'module_unavailable', 'seal_failed', 'storage_failed')),
    started_at TEXT NOT NULL,
    completed_at TEXT NOT NULL DEFAULT '',
    last_drill_at TEXT NOT NULL DEFAULT '',
    pruned_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS backup_verify_results (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    policy_id TEXT NOT NULL REFERENCES backup_policies(id) ON DELETE CASCADE,
    healthy INTEGER NOT NULL CHECK (healthy IN (0, 1)),
    datastore TEXT NOT NULL,
    snapshot_count INTEGER NOT NULL DEFAULT 0 CHECK (snapshot_count >= 0),
    latest_backup_at TEXT NOT NULL DEFAULT '',
    stale INTEGER NOT NULL DEFAULT 0 CHECK (stale IN (0, 1)),
    unverified_count INTEGER NOT NULL DEFAULT 0 CHECK (unverified_count >= 0),
    failed_verify_count INTEGER NOT NULL DEFAULT 0 CHECK (failed_verify_count >= 0),
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN ('', 'invalid_target', 'blocked_address', 'auth_error', 'timeout', 'dns', 'tls', 'upstream_error', 'bad_response', 'module_unavailable', 'secrets_unavailable')),
    checked_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS backup_restore_drills (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    policy_id TEXT NOT NULL REFERENCES backup_policies(id) ON DELETE CASCADE,
    run_id TEXT NOT NULL REFERENCES backup_runs(id) ON DELETE CASCADE,
    verified INTEGER NOT NULL CHECK (verified IN (0, 1)),
    entry_count INTEGER NOT NULL DEFAULT 0 CHECK (entry_count >= 0),
    sqlite_header_ok INTEGER NOT NULL DEFAULT 0 CHECK (sqlite_header_ok IN (0, 1)),
    duration_ms INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN ('', 'invalid_input', 'checksum_mismatch', 'decrypt_failed', 'corrupt_archive', 'bomb_limit', 'unsafe_entry', 'missing_required', 'invalid_sqlite', 'artifact_missing', 'module_unavailable', 'secrets_unavailable')),
    checked_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_backup_runs_policy_completed ON backup_runs(policy_id, completed_at DESC);
CREATE INDEX IF NOT EXISTS idx_backup_runs_status ON backup_runs(status);
CREATE INDEX IF NOT EXISTS idx_backup_verify_policy_checked ON backup_verify_results(policy_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_backup_drills_policy_checked ON backup_restore_drills(policy_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_backup_drills_run_checked ON backup_restore_drills(run_id, checked_at DESC);
