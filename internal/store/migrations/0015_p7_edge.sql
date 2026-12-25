-- Core-owned P7 Slice 3b edge adapter targets, routes, DNS records, and TLS certificates.
-- Strictly secret-free, token-free, and URL-credential-free.

CREATE TABLE IF NOT EXISTS edge_adapter_targets (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    kind TEXT NOT NULL CHECK (kind IN ('traefik','netbird','adguard','dns_api')),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    auth_scheme TEXT NOT NULL DEFAULT 'none' CHECK (auth_scheme IN ('none','bearer','basic')),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    last_reachable INTEGER NOT NULL DEFAULT 0 CHECK (last_reachable IN (0,1)),
    last_error_class TEXT NOT NULL DEFAULT '' CHECK (last_error_class IN ('','invalid_target','blocked_address','auth_error','redirect_blocked','timeout','dns','tls','upstream_error','bad_response','module_unavailable','vault_unavailable')),
    last_summary_json TEXT NOT NULL DEFAULT '{}' CHECK (length(last_summary_json) <= 4096),
    last_checked_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS edge_routes (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    domain TEXT NOT NULL CHECK (length(domain) BETWEEN 3 AND 253),
    path_prefix TEXT NOT NULL DEFAULT '/' CHECK (length(path_prefix) BETWEEN 1 AND 256),
    upstream_service TEXT NOT NULL CHECK (length(upstream_service) BETWEEN 1 AND 64),
    upstream_port INTEGER NOT NULL CHECK (upstream_port BETWEEN 1 AND 65535 AND upstream_port NOT IN (22, 51820, 8443)),
    tls_mode TEXT NOT NULL CHECK (tls_mode IN ('auto_tls','passthrough','internal_only')),
    strip_prefix INTEGER NOT NULL DEFAULT 0 CHECK (strip_prefix IN (0,1)),
    autonomy_tier TEXT NOT NULL CHECK (autonomy_tier IN ('TIER_1_UNLEASHED','TIER_2_WORKSPACE_JAIL','TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '' CHECK (length(approval_id) <= 128),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    plan_sha256 TEXT NOT NULL CHECK (length(plan_sha256) = 64 AND plan_sha256 GLOB '[0-9a-f]*' AND plan_sha256 NOT GLOB '*[^0-9a-f]*'),
    current_status TEXT NOT NULL CHECK (current_status IN ('applied','disabled','failed')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 240),
    source TEXT NOT NULL DEFAULT 'native' CHECK (source IN ('native','legacy_import')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(domain, path_prefix)
);

CREATE TABLE IF NOT EXISTS edge_dns_records (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    zone TEXT NOT NULL CHECK (length(zone) BETWEEN 3 AND 253),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 253),
    record_type TEXT NOT NULL CHECK (record_type IN ('A','AAAA','CNAME','TXT')),
    value TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 255),
    ttl_seconds INTEGER NOT NULL CHECK (ttl_seconds BETWEEN 60 AND 86400),
    proxied INTEGER NOT NULL DEFAULT 0 CHECK (proxied IN (0,1) AND NOT (record_type = 'TXT' AND proxied = 1)),
    autonomy_tier TEXT NOT NULL CHECK (autonomy_tier IN ('TIER_1_UNLEASHED','TIER_2_WORKSPACE_JAIL','TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '' CHECK (length(approval_id) <= 128),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    plan_sha256 TEXT NOT NULL CHECK (length(plan_sha256) = 64 AND plan_sha256 GLOB '[0-9a-f]*' AND plan_sha256 NOT GLOB '*[^0-9a-f]*'),
    current_status TEXT NOT NULL CHECK (current_status IN ('applied','disabled','failed')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 240),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS edge_certificates (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL DEFAULT '' CHECK (length(project_id) <= 64),
    domain TEXT NOT NULL CHECK (length(domain) BETWEEN 3 AND 253),
    monitor_id TEXT NOT NULL DEFAULT '' CHECK (length(monitor_id) <= 64),
    not_after TEXT NOT NULL CHECK (length(not_after) BETWEEN 10 AND 64),
    auto_renew INTEGER NOT NULL DEFAULT 1 CHECK (auto_renew IN (0,1)),
    state TEXT NOT NULL CHECK (state IN ('healthy','renewal_due','critical','expired','invalid_expiry')),
    days_left INTEGER NOT NULL,
    renew_recommended INTEGER NOT NULL DEFAULT 0 CHECK (renew_recommended IN (0,1)),
    last_renewed_at TEXT NOT NULL DEFAULT '',
    last_evaluated_at TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','health_event')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_edge_adapters_kind_id ON edge_adapter_targets(kind, id);
CREATE INDEX IF NOT EXISTS idx_edge_routes_project_id ON edge_routes(project_id, id);
CREATE INDEX IF NOT EXISTS idx_edge_dns_project_zone ON edge_dns_records(project_id, zone, name);
CREATE INDEX IF NOT EXISTS idx_edge_certs_state_not_after ON edge_certificates(state, not_after);
CREATE INDEX IF NOT EXISTS idx_edge_certs_monitor_id ON edge_certificates(monitor_id);
