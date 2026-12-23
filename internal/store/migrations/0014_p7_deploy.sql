-- Core-owned P7 Slice 2b canary application deploy pipelines, releases, canary checks, and rollbacks (ADR-035).
-- Strictly secret-free, key-free, and rollback_cmd-free.

CREATE TABLE IF NOT EXISTS deploy_pipelines (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    name TEXT NOT NULL,
    environment TEXT NOT NULL CHECK (environment IN ('dev', 'staging', 'prod')),
    strategy TEXT NOT NULL CHECK (strategy IN ('canary', 'rolling', 'all_at_once')),
    target_nodes_json TEXT NOT NULL DEFAULT '[]',
    canary_nodes_json TEXT NOT NULL DEFAULT '[]',
    canary_count INTEGER NOT NULL DEFAULT 0 CHECK (canary_count >= 0),
    canary_probe_json TEXT NOT NULL DEFAULT '{}',
    auto_rollback INTEGER NOT NULL DEFAULT 1 CHECK (auto_rollback IN (0, 1)),
    require_topology_verify INTEGER NOT NULL DEFAULT 0 CHECK (require_topology_verify IN (0, 1)),
    active_release_id TEXT NOT NULL DEFAULT '',
    last_known_good_release_id TEXT NOT NULL DEFAULT '',
    current_status TEXT NOT NULL DEFAULT 'idle' CHECK (current_status IN ('idle', 'deploying', 'healthy', 'degraded', 'rolled_back', 'failed', 'disabled')),
    status_reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS deploy_releases (
    id TEXT PRIMARY KEY,
    pipeline_id TEXT NOT NULL REFERENCES deploy_pipelines(id) ON DELETE CASCADE,
    release_number INTEGER NOT NULL CHECK (release_number >= 1),
    artifact_ref TEXT NOT NULL,
    artifact_sha256 TEXT NOT NULL CHECK (length(artifact_sha256) = 64 AND artifact_sha256 NOT GLOB '*[^0-9a-f]*'),
    plan_sha256 TEXT NOT NULL DEFAULT '',
    topology_fingerprint TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('planned', 'canary_running', 'promoted', 'rolled_back', 'failed', 'blocked', 'disabled')),
    autonomy_tier TEXT NOT NULL DEFAULT '' CHECK (autonomy_tier IN ('', 'TIER_2_WORKSPACE_JAIL', 'TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '',
    checkpoint_id TEXT NOT NULL DEFAULT '',
    actor TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    error_class TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(pipeline_id, release_number)
);

CREATE TABLE IF NOT EXISTS deploy_canary_checks (
    id TEXT PRIMARY KEY,
    pipeline_id TEXT NOT NULL REFERENCES deploy_pipelines(id) ON DELETE CASCADE,
    release_id TEXT NOT NULL DEFAULT '',
    passed INTEGER NOT NULL CHECK (passed IN (0, 1)),
    samples_attempted INTEGER NOT NULL DEFAULT 0 CHECK (samples_attempted >= 0),
    samples_passed INTEGER NOT NULL DEFAULT 0 CHECK (samples_passed >= 0),
    last_status_code INTEGER NOT NULL DEFAULT 0 CHECK (last_status_code >= 0 AND last_status_code <= 599),
    max_observed_latency_ms INTEGER NOT NULL DEFAULT 0 CHECK (max_observed_latency_ms >= 0),
    error_class TEXT NOT NULL DEFAULT '',
    recommend_rollback INTEGER NOT NULL CHECK (recommend_rollback IN (0, 1)),
    checked_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS deploy_rollbacks (
    id TEXT PRIMARY KEY,
    pipeline_id TEXT NOT NULL REFERENCES deploy_pipelines(id) ON DELETE CASCADE,
    from_release_id TEXT NOT NULL DEFAULT '',
    to_release_id TEXT NOT NULL,
    to_artifact_sha256 TEXT NOT NULL CHECK (length(to_artifact_sha256) = 64 AND to_artifact_sha256 NOT GLOB '*[^0-9a-f]*'),
    trigger_kind TEXT NOT NULL CHECK (trigger_kind IN ('auto_canary', 'auto_stage_error', 'manual')),
    reason TEXT NOT NULL DEFAULT '',
    checkpoint_id TEXT NOT NULL DEFAULT '',
    approval_id TEXT NOT NULL DEFAULT '',
    actor TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('succeeded', 'failed')),
    error_class TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_deploy_pipelines_project_env ON deploy_pipelines(project_id, environment);
CREATE INDEX IF NOT EXISTS idx_deploy_releases_pipeline_num ON deploy_releases(pipeline_id, release_number DESC);
CREATE INDEX IF NOT EXISTS idx_deploy_canary_pipeline_time ON deploy_canary_checks(pipeline_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_deploy_rollbacks_pipeline_time ON deploy_rollbacks(pipeline_id, created_at DESC);
