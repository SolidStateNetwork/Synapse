-- Core-owned P6c (Stage 5) checkpoints and declarative firewall policies (ADR-002, ADR-004).
-- Zero rollback_cmd, secret, token, or password columns are ever persisted in SQLite.

CREATE TABLE IF NOT EXISTS checkpoints (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    title TEXT NOT NULL,
    actor TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'manual' CHECK (kind IN ('manual', 'firewall_preflight', 'mcp_preflight', 'legacy_import')),
    summary TEXT NOT NULL DEFAULT '',
    files_json TEXT NOT NULL DEFAULT '[]',
    services_json TEXT NOT NULL DEFAULT '[]',
    policy_snapshot_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    restored_at TEXT NOT NULL DEFAULT '',
    restore_status TEXT NOT NULL DEFAULT '' CHECK (restore_status IN ('', 'restored', 'imported'))
);

CREATE TABLE IF NOT EXISTS firewall_policies (
    project_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    profile TEXT NOT NULL DEFAULT 'web_standard' CHECK (profile IN ('web_standard', 'synapse_stealth', 'custom')),
    ssh_port INTEGER NOT NULL DEFAULT 22 CHECK (ssh_port >= 1 AND ssh_port <= 65535),
    anti_lockout_active INTEGER NOT NULL DEFAULT 1 CHECK (anti_lockout_active IN (0, 1)),
    rollback_guard_s INTEGER NOT NULL DEFAULT 15 CHECK (rollback_guard_s >= 5 AND rollback_guard_s <= 300),
    shielded_ports_json TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (project_id, node_id)
);

CREATE TABLE IF NOT EXISTS firewall_ip_rules (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    ip_or_cidr TEXT NOT NULL,
    rule_action TEXT NOT NULL CHECK (rule_action IN ('allow', 'block')),
    protocol TEXT NOT NULL DEFAULT 'tcp' CHECK (protocol IN ('tcp', 'udp', 'any')),
    port INTEGER NOT NULL DEFAULT 0 CHECK (port >= 0 AND port <= 65535),
    note TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    FOREIGN KEY (project_id, node_id) REFERENCES firewall_policies(project_id, node_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_checkpoints_project_created ON checkpoints(project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_checkpoints_node_created ON checkpoints(node_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_firewall_rules_node_created ON firewall_ip_rules(project_id, node_id, created_at ASC);
