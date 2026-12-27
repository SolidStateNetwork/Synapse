-- Core-owned P8 Slice 3b host cockpit units, upgrade plans, gateway checks, and N2 ERP usage exports (ADR-041).
-- Strictly secret-free, token-free, password-free, key-free, URL-free, IP-free, command-free, and shell-free.

CREATE TABLE IF NOT EXISTS cockpit_service_units (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    unit_name TEXT NOT NULL CHECK (length(unit_name) BETWEEN 1 AND 136),
    display_name TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 120),
    autonomy_tier TEXT NOT NULL DEFAULT 'TIER_2_WORKSPACE_JAIL' CHECK (autonomy_tier IN ('TIER_2_WORKSPACE_JAIL','TIER_3_SUPERVISED')),
    life_support INTEGER NOT NULL DEFAULT 0 CHECK (life_support IN (0,1)),
    last_action TEXT NOT NULL DEFAULT '' CHECK (last_action IN ('','reload','restart')),
    last_status TEXT NOT NULL DEFAULT 'registered' CHECK (last_status IN ('registered','reloaded','restarted','failed','blocked')),
    last_checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(last_checkpoint_id) <= 128),
    last_plan_sha256 TEXT NOT NULL DEFAULT '' CHECK (last_plan_sha256 = '' OR (length(last_plan_sha256) = 64 AND last_plan_sha256 NOT GLOB '*[^0-9a-f]*')),
    updated_at TEXT NOT NULL CHECK (length(updated_at) BETWEEN 1 AND 64),
    UNIQUE(node_id, unit_name)
);

CREATE TABLE IF NOT EXISTS cockpit_upgrade_plans (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL CHECK (length(node_id) BETWEEN 1 AND 64),
    mode TEXT NOT NULL CHECK (mode IN ('security_only','full_minor')),
    reboot_policy TEXT NOT NULL DEFAULT 'never' CHECK (reboot_policy IN ('never','maintenance_window')),
    packages_json TEXT NOT NULL DEFAULT '[]' CHECK (length(CAST(packages_json AS BLOB)) BETWEEN 2 AND 8192 AND json_valid(packages_json) AND json_type(packages_json) = 'array'),
    package_count INTEGER NOT NULL DEFAULT 0 CHECK (package_count BETWEEN 0 AND 64),
    autonomy_tier TEXT NOT NULL DEFAULT 'TIER_3_SUPERVISED' CHECK (autonomy_tier = 'TIER_3_SUPERVISED'),
    plan_sha256 TEXT NOT NULL CHECK (length(plan_sha256) = 64 AND plan_sha256 NOT GLOB '*[^0-9a-f]*'),
    approval_id TEXT NOT NULL DEFAULT '' CHECK (length(approval_id) <= 128),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    status TEXT NOT NULL DEFAULT 'planned' CHECK (status IN ('planned','applied','failed')),
    actor TEXT NOT NULL DEFAULT '' CHECK (length(actor) <= 96),
    created_at TEXT NOT NULL CHECK (length(created_at) BETWEEN 1 AND 64),
    applied_at TEXT NOT NULL DEFAULT '' CHECK (length(applied_at) <= 64)
);

CREATE TABLE IF NOT EXISTS cockpit_gateway_checks (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    gateway_id TEXT NOT NULL CHECK (length(gateway_id) BETWEEN 1 AND 64),
    gateway_kind TEXT NOT NULL CHECK (gateway_kind IN ('litellm','bifrost')),
    display_name TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 120),
    reachable INTEGER NOT NULL DEFAULT 0 CHECK (reachable IN (0,1)),
    health_status INTEGER NOT NULL DEFAULT 0 CHECK (health_status BETWEEN 0 AND 599),
    models_status INTEGER NOT NULL DEFAULT 0 CHECK (models_status BETWEEN 0 AND 599),
    latency_ms INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    model_count INTEGER NOT NULL DEFAULT 0 CHECK (model_count >= 0),
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN (
        '', 'invalid_request', 'invalid_target', 'blocked_address', 'redirect_blocked',
        'auth_error', 'rate_limited', 'timeout', 'tls_error', 'upstream_error',
        'bad_response', 'response_too_large'
    )),
    checked_at TEXT NOT NULL CHECK (length(checked_at) BETWEEN 1 AND 64)
);

CREATE TABLE IF NOT EXISTS erp_usage_exports (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL CHECK (length(tenant_id) BETWEEN 1 AND 64),
    period_start TEXT NOT NULL CHECK (length(period_start) BETWEEN 1 AND 64),
    period_end TEXT NOT NULL CHECK (length(period_end) BETWEEN 1 AND 64),
    format TEXT NOT NULL CHECK (format IN ('json','csv')),
    total_ai_units INTEGER NOT NULL DEFAULT 0 CHECK (total_ai_units >= 0),
    total_cost_micro_usd INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_micro_usd >= 0),
    host_metric_samples INTEGER NOT NULL DEFAULT 0 CHECK (host_metric_samples >= 0),
    probe_samples INTEGER NOT NULL DEFAULT 0 CHECK (probe_samples >= 0),
    archive_rollups INTEGER NOT NULL DEFAULT 0 CHECK (archive_rollups >= 0),
    row_count INTEGER NOT NULL DEFAULT 0 CHECK (row_count >= 0),
    content_hash TEXT NOT NULL CHECK (length(content_hash) = 64 AND content_hash NOT GLOB '*[^0-9a-f]*'),
    actor TEXT NOT NULL DEFAULT '' CHECK (length(actor) <= 96),
    created_at TEXT NOT NULL CHECK (length(created_at) BETWEEN 1 AND 64)
);

CREATE INDEX IF NOT EXISTS idx_cockpit_service_units_proj_node_updated ON cockpit_service_units(project_id, node_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_cockpit_upgrade_plans_proj_created ON cockpit_upgrade_plans(project_id, created_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_cockpit_gateway_checks_gw_checked ON cockpit_gateway_checks(gateway_id, checked_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_erp_usage_exports_tenant_created ON erp_usage_exports(tenant_id, created_at DESC, id ASC);
