-- Core-owned P7c Stage 6 blueprints, playbooks, project node assignments, update plans, and governance.
-- Strictly secret-free, token-free, password-free, key-free, command-free, external-URL-free, and external-IP-free.

CREATE TABLE IF NOT EXISTS blueprint_deployments (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    blueprint_id TEXT NOT NULL CHECK (length(blueprint_id) BETWEEN 1 AND 64),
    port INTEGER NOT NULL CHECK (port BETWEEN 1024 AND 65535 AND port NOT IN (22, 51820, 8443)),
    bind_address TEXT NOT NULL DEFAULT '127.0.0.1' CHECK (bind_address IN ('127.0.0.1','::1','0.0.0.0')),
    cors_policy TEXT NOT NULL DEFAULT 'same-origin' CHECK (cors_policy IN ('same-origin','none')),
    autonomy_tier TEXT NOT NULL CHECK (autonomy_tier IN ('TIER_1_UNLEASHED','TIER_2_WORKSPACE_JAIL','TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '' CHECK (length(approval_id) <= 128),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    current_status TEXT NOT NULL CHECK (current_status IN ('deployed','disabled','failed','undeployed')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 240),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(project_id, node_id, blueprint_id)
);

CREATE TABLE IF NOT EXISTS playbooks (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    cron_expr TEXT NOT NULL DEFAULT '' CHECK (length(cron_expr) <= 64),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    steps_json TEXT NOT NULL CHECK (length(steps_json) BETWEEN 2 AND 65536 AND json_valid(steps_json)),
    webhook_configured INTEGER NOT NULL DEFAULT 0 CHECK (webhook_configured IN (0,1)),
    last_status TEXT NOT NULL DEFAULT 'idle' CHECK (last_status IN ('idle','succeeded','failed','rolled_back')),
    last_run_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS playbook_runs (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    playbook_id TEXT NOT NULL REFERENCES playbooks(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    trigger_kind TEXT NOT NULL CHECK (trigger_kind IN ('manual','webhook','mcp','schedule')),
    status TEXT NOT NULL CHECK (status IN ('succeeded','failed','rolled_back')),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    summary TEXT NOT NULL DEFAULT '' CHECK (length(summary) <= 240),
    steps_executed INTEGER NOT NULL DEFAULT 0 CHECK (steps_executed >= 0),
    started_at TEXT NOT NULL,
    finished_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS project_node_assignments (
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    autonomy_tier TEXT NOT NULL DEFAULT 'TIER_2_WORKSPACE_JAIL' CHECK (autonomy_tier IN ('TIER_1_UNLEASHED','TIER_2_WORKSPACE_JAIL','TIER_3_SUPERVISED')),
    assigned_by TEXT NOT NULL DEFAULT '' CHECK (length(assigned_by) <= 96),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (project_id, node_id)
);

CREATE TABLE IF NOT EXISTS system_update_plans (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    target_kind TEXT NOT NULL CHECK (target_kind IN ('core','axon','fleet')),
    target_version TEXT NOT NULL CHECK (length(target_version) BETWEEN 1 AND 64),
    target_nodes_json TEXT NOT NULL DEFAULT '[]' CHECK (length(target_nodes_json) BETWEEN 2 AND 8192 AND json_valid(target_nodes_json)),
    canary_node_id TEXT NOT NULL DEFAULT '' CHECK (length(canary_node_id) <= 64),
    canary_verified INTEGER NOT NULL DEFAULT 0 CHECK (canary_verified IN (0,1)),
    artifact_sha256 TEXT NOT NULL CHECK (length(artifact_sha256) = 64 AND artifact_sha256 GLOB '[0-9a-f]*' AND artifact_sha256 NOT GLOB '*[^0-9a-f]*'),
    plan_sha256 TEXT NOT NULL CHECK (length(plan_sha256) = 64 AND plan_sha256 GLOB '[0-9a-f]*' AND plan_sha256 NOT GLOB '*[^0-9a-f]*'),
    signature_alg TEXT NOT NULL DEFAULT '' CHECK (signature_alg IN ('','Ed','ED')),
    autonomy_tier TEXT NOT NULL DEFAULT 'TIER_3_SUPERVISED' CHECK (autonomy_tier IN ('TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '' CHECK (length(approval_id) <= 128),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    current_status TEXT NOT NULL DEFAULT 'planned' CHECK (current_status IN ('planned','canary_applied','applied','disabled','failed','rolled_back')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 240),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK (NOT (target_kind = 'fleet' AND current_status = 'applied' AND canary_verified = 0))
);

CREATE TABLE IF NOT EXISTS project_governance (
    project_id TEXT PRIMARY KEY CHECK (length(project_id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    visibility TEXT NOT NULL DEFAULT 'private' CHECK (visibility IN ('private','public')),
    active_cartridges_json TEXT NOT NULL DEFAULT '[]' CHECK (length(active_cartridges_json) BETWEEN 2 AND 8192 AND json_valid(active_cartridges_json)),
    updated_by TEXT NOT NULL DEFAULT '' CHECK (length(updated_by) <= 96),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_blueprint_deployments_project_node ON blueprint_deployments(project_id, node_id);
CREATE INDEX IF NOT EXISTS idx_playbooks_project_id ON playbooks(project_id, id);
CREATE INDEX IF NOT EXISTS idx_playbook_runs_playbook_created ON playbook_runs(playbook_id, created_at);
CREATE INDEX IF NOT EXISTS idx_project_nodes_node_id ON project_node_assignments(node_id, project_id);
CREATE INDEX IF NOT EXISTS idx_system_update_plans_project_created ON system_update_plans(project_id, created_at);
CREATE INDEX IF NOT EXISTS idx_project_governance_visibility ON project_governance(visibility, project_id);
