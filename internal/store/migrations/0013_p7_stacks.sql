-- Core-owned P7 Slice 1b gated Docker Compose stacks metadata, revisions, and deployments (ADR-034).
-- Strictly secret-free, rendered_env-free, and start_command-free.

CREATE TABLE IF NOT EXISTS stacks_definitions (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    name TEXT NOT NULL,
    filename TEXT NOT NULL DEFAULT 'compose.yaml',
    repo_url TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT 'main',
    compose_path TEXT NOT NULL DEFAULT 'compose.yaml',
    active_revision_id TEXT DEFAULT '',
    current_status TEXT NOT NULL DEFAULT 'pending' CHECK (current_status IN ('pending', 'deployed', 'starting', 'stopped', 'degraded', 'removed', 'disabled', 'error')),
    status_reason TEXT NOT NULL DEFAULT '',
    policy_json TEXT NOT NULL DEFAULT '{}',
    non_secret_env_json TEXT NOT NULL DEFAULT '{}',
    secret_keys_json TEXT NOT NULL DEFAULT '[]',
    webhook_enabled INTEGER NOT NULL DEFAULT 0 CHECK (webhook_enabled IN (0, 1)),
    webhook_key_hash_sha256 TEXT NOT NULL DEFAULT '' CHECK (webhook_key_hash_sha256 = '' OR (length(webhook_key_hash_sha256) = 64 AND webhook_key_hash_sha256 NOT GLOB '*[^0-9a-f]*')),
    webhook_key_prefix TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT 'core' CHECK (source IN ('core', 'legacy_import')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS stacks_revisions (
    id TEXT PRIMARY KEY,
    stack_id TEXT NOT NULL REFERENCES stacks_definitions(id) ON DELETE CASCADE,
    revision_number INTEGER NOT NULL CHECK (revision_number >= 1),
    compose_text TEXT NOT NULL,
    normalized_sha256 TEXT NOT NULL DEFAULT '',
    env_sha256 TEXT NOT NULL DEFAULT '',
    env_scrubbed_preview TEXT NOT NULL DEFAULT '',
    injected_secret_keys_json TEXT NOT NULL DEFAULT '[]',
    required_autonomy_tier TEXT NOT NULL CHECK (required_autonomy_tier IN ('TIER_2_WORKSPACE_JAIL', 'TIER_3_SUPERVISED')),
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE(stack_id, revision_number)
);

CREATE TABLE IF NOT EXISTS stacks_deployments (
    id TEXT PRIMARY KEY,
    stack_id TEXT NOT NULL REFERENCES stacks_definitions(id) ON DELETE CASCADE,
    revision_id TEXT DEFAULT '',
    action TEXT NOT NULL CHECK (action IN ('create', 'update', 'redeploy', 'rollback', 'remove', 'webhook_redeploy', 'legacy_import')),
    status TEXT NOT NULL CHECK (status IN ('succeeded', 'failed', 'blocked', 'disabled')),
    actor TEXT NOT NULL,
    autonomy_tier TEXT NOT NULL DEFAULT '' CHECK (autonomy_tier IN ('', 'TIER_1_UNLEASHED', 'TIER_2_WORKSPACE_JAIL', 'TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '',
    checkpoint_id TEXT NOT NULL DEFAULT '',
    env_changed INTEGER NOT NULL DEFAULT 0 CHECK (env_changed IN (0, 1)),
    summary TEXT NOT NULL DEFAULT '',
    error_class TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_stacks_defs_project_node ON stacks_definitions(project_id, node_id);
CREATE INDEX IF NOT EXISTS idx_stacks_revs_stack_num ON stacks_revisions(stack_id, revision_number DESC);
CREATE INDEX IF NOT EXISTS idx_stacks_deploys_stack_created ON stacks_deployments(stack_id, created_at DESC);
