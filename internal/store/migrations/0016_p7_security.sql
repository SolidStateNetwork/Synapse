-- Core-owned P7 Slice 4b security LAPI targets, FIM baselines, findings, blocklist entries, and posture scores.
-- Strictly secret-free, token-free, and URL-credential-free.

CREATE TABLE IF NOT EXISTS security_lapi_targets (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    endpoint_mode TEXT NOT NULL DEFAULT 'both' CHECK (endpoint_mode IN ('decisions','alerts','both')),
    auth_scheme TEXT NOT NULL DEFAULT 'api_key' CHECK (auth_scheme IN ('none','api_key','bearer')),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    last_reachable INTEGER NOT NULL DEFAULT 0 CHECK (last_reachable IN (0,1)),
    last_error_class TEXT NOT NULL DEFAULT '' CHECK (last_error_class IN ('','invalid_target','blocked_address','auth_error','redirect_blocked','timeout','dns','tls','upstream_error','bad_response','module_unavailable','vault_unavailable')),
    last_summary_json TEXT NOT NULL DEFAULT '{}' CHECK (length(last_summary_json) <= 4096),
    last_checked_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS security_fim_baselines (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    files_json TEXT NOT NULL DEFAULT '[]' CHECK (length(files_json) <= 131072),
    baseline_sha256 TEXT NOT NULL CHECK (length(baseline_sha256) = 64 AND baseline_sha256 GLOB '[0-9a-f]*' AND baseline_sha256 NOT GLOB '*[^0-9a-f]*'),
    last_status TEXT NOT NULL DEFAULT 'clean' CHECK (last_status IN ('clean','drift_detected')),
    last_modified_count INTEGER NOT NULL DEFAULT 0 CHECK (last_modified_count >= 0),
    last_added_count INTEGER NOT NULL DEFAULT 0 CHECK (last_added_count >= 0),
    last_removed_count INTEGER NOT NULL DEFAULT 0 CHECK (last_removed_count >= 0),
    last_evaluated_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS security_findings (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL DEFAULT '' CHECK (length(project_id) <= 64),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    category TEXT NOT NULL CHECK (category IN ('intrusion','fim','lapi','blocklist')),
    baseline_id TEXT DEFAULT NULL REFERENCES security_fim_baselines(id) ON DELETE CASCADE,
    lapi_target_id TEXT DEFAULT NULL REFERENCES security_lapi_targets(id) ON DELETE CASCADE,
    code TEXT NOT NULL DEFAULT '' CHECK (length(code) <= 64),
    severity TEXT NOT NULL CHECK (severity IN ('low','medium','high','critical')),
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
    summary TEXT NOT NULL CHECK (length(summary) <= 240),
    event_count INTEGER NOT NULL DEFAULT 1 CHECK (event_count >= 1),
    source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','anomaly_event','fim_eval','lapi_probe')),
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    resolved_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS security_blocklist_entries (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    cidr_or_ip TEXT NOT NULL CHECK (length(cidr_or_ip) BETWEEN 2 AND 64),
    protocol TEXT NOT NULL DEFAULT 'any' CHECK (protocol IN ('any','tcp','udp')),
    port INTEGER NOT NULL DEFAULT 0 CHECK (port BETWEEN 0 AND 65535 AND port NOT IN (22, 51820, 8443)),
    reason TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 240),
    autonomy_tier TEXT NOT NULL CHECK (autonomy_tier IN ('TIER_1_UNLEASHED','TIER_2_WORKSPACE_JAIL','TIER_3_SUPERVISED')),
    approval_id TEXT NOT NULL DEFAULT '' CHECK (length(approval_id) <= 128),
    checkpoint_id TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint_id) <= 128),
    plan_sha256 TEXT NOT NULL CHECK (length(plan_sha256) = 64 AND plan_sha256 GLOB '[0-9a-f]*' AND plan_sha256 NOT GLOB '*[^0-9a-f]*'),
    current_status TEXT NOT NULL CHECK (current_status IN ('applied','disabled','failed')),
    status_reason TEXT NOT NULL DEFAULT '' CHECK (length(status_reason) <= 240),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(node_id, cidr_or_ip, protocol, port)
);

CREATE TABLE IF NOT EXISTS security_audit_scores (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default',
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL DEFAULT 'local-node',
    score INTEGER NOT NULL CHECK (score BETWEEN 0 AND 100),
    grade TEXT NOT NULL CHECK (grade IN ('A','B','C','D','E','F')),
    fim_drift_count INTEGER NOT NULL DEFAULT 0 CHECK (fim_drift_count >= 0),
    open_intrusion_count INTEGER NOT NULL DEFAULT 0 CHECK (open_intrusion_count >= 0),
    lapi_reachable INTEGER NOT NULL DEFAULT 0 CHECK (lapi_reachable IN (0,1)),
    anti_lockout_active INTEGER NOT NULL DEFAULT 1 CHECK (anti_lockout_active IN (0,1)),
    failed_blocklist_count INTEGER NOT NULL DEFAULT 0 CHECK (failed_blocklist_count >= 0),
    penalties_json TEXT NOT NULL DEFAULT '{}' CHECK (length(penalties_json) <= 4096),
    evaluated_at TEXT NOT NULL,
    UNIQUE(project_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_security_lapi_node_id ON security_lapi_targets(node_id, id);
CREATE INDEX IF NOT EXISTS idx_security_fim_project_node ON security_fim_baselines(project_id, node_id);
CREATE INDEX IF NOT EXISTS idx_security_findings_cat_status_seen ON security_findings(category, status, last_seen_at);
CREATE INDEX IF NOT EXISTS idx_security_findings_baseline_id ON security_findings(baseline_id);
CREATE INDEX IF NOT EXISTS idx_security_findings_lapi_target_id ON security_findings(lapi_target_id);
CREATE INDEX IF NOT EXISTS idx_security_blocklist_project_node ON security_blocklist_entries(project_id, node_id);
CREATE INDEX IF NOT EXISTS idx_security_scores_project_node ON security_audit_scores(project_id, node_id);
