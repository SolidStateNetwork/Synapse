-- Core-owned P6 Slice 2b break-glass panic state and audit ledger (ADR-032).
-- Strictly secret-free and code-free: zero TOTP seed, key, or 6-digit code columns.

CREATE TABLE IF NOT EXISTS panic_states (
    node_id TEXT PRIMARY KEY,
    current_level TEXT NOT NULL DEFAULT 'DEFCON_5' CHECK (current_level IN ('DEFCON_5', 'DEFCON_4', 'DEFCON_3', 'DEFCON_2', 'DEFCON_1')),
    lockdown_active INTEGER NOT NULL DEFAULT 0 CHECK (lockdown_active IN (0, 1)),
    recommended_firewall_profile TEXT NOT NULL DEFAULT 'web_standard' CHECK (recommended_firewall_profile IN ('web_standard', 'synapse_stealth', 'custom')),
    pause_nonessential_jobs INTEGER NOT NULL DEFAULT 0 CHECK (pause_nonessential_jobs IN (0, 1)),
    freeze_ai_mutations INTEGER NOT NULL DEFAULT 0 CHECK (freeze_ai_mutations IN (0, 1)),
    shield_ports_json TEXT NOT NULL DEFAULT '[]',
    protected_ports_json TEXT NOT NULL DEFAULT '[22,8443,51820]',
    ssh_port INTEGER NOT NULL DEFAULT 22 CHECK (ssh_port >= 1 AND ssh_port <= 65535),
    wireguard_port INTEGER NOT NULL DEFAULT 51820 CHECK (wireguard_port >= 1 AND wireguard_port <= 65535),
    core_tunnel_port INTEGER NOT NULL DEFAULT 8443 CHECK (core_tunnel_port >= 1 AND core_tunnel_port <= 65535),
    totp_configured INTEGER NOT NULL DEFAULT 0 CHECK (totp_configured IN (0, 1)),
    last_accepted_step INTEGER NOT NULL DEFAULT 0 CHECK (last_accepted_step >= 0),
    pre_lockdown_checkpoint_id TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT 'system',
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS panic_totp_verifications (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id TEXT NOT NULL,
    actor TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT 'human',
    purpose TEXT NOT NULL CHECK (purpose IN ('activate_totp', 'transition', 'rotate_totp')),
    verified INTEGER NOT NULL CHECK (verified IN (0, 1)),
    matched_step INTEGER NOT NULL DEFAULT 0 CHECK (matched_step >= 0),
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN ('', 'invalid_input', 'ai_actor_forbidden', 'totp_required', 'invalid_code', 'replayed_code', 'rate_limited', 'totp_not_configured', 'module_unavailable')),
    checked_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS panic_drills (
    id TEXT PRIMARY KEY,
    node_id TEXT NOT NULL,
    key_id TEXT NOT NULL,
    actor TEXT NOT NULL,
    verified INTEGER NOT NULL CHECK (verified IN (0, 1)),
    decrypt_ok INTEGER NOT NULL DEFAULT 0 CHECK (decrypt_ok IN (0, 1)),
    ai_blocked INTEGER NOT NULL DEFAULT 0 CHECK (ai_blocked IN (0, 1)),
    lockdown_verified INTEGER NOT NULL DEFAULT 0 CHECK (lockdown_verified IN (0, 1)),
    protected_ports_preserved INTEGER NOT NULL DEFAULT 0 CHECK (protected_ports_preserved IN (0, 1)),
    replay_blocked INTEGER NOT NULL DEFAULT 0 CHECK (replay_blocked IN (0, 1)),
    release_verified INTEGER NOT NULL DEFAULT 0 CHECK (release_verified IN (0, 1)),
    action_chain_valid INTEGER NOT NULL DEFAULT 0 CHECK (action_chain_valid IN (0, 1)),
    action_count INTEGER NOT NULL DEFAULT 0 CHECK (action_count >= 0),
    final_chain_hash TEXT NOT NULL DEFAULT '',
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN ('', 'invalid_input', 'checksum_mismatch', 'decrypt_failed', 'bundle_expired', 'totp_failed', 'replay_not_blocked', 'protected_port_violation', 'chain_invalid', 'totp_not_configured', 'module_unavailable', 'secrets_unavailable')),
    checked_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS panic_action_log (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id TEXT NOT NULL,
    actor TEXT NOT NULL,
    source TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('totp_activated', 'level_changed', 'lockdown_triggered', 'lockdown_released', 'bundle_sealed', 'drill_completed', 'transition_rejected')),
    previous_level TEXT NOT NULL DEFAULT '',
    target_level TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    checkpoint_id TEXT NOT NULL DEFAULT '',
    prev_hash TEXT NOT NULL,
    entry_hash TEXT NOT NULL CHECK (length(entry_hash) = 64 AND entry_hash NOT GLOB '*[^0-9a-f]*'),
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_panic_totp_verifications_node_checked ON panic_totp_verifications(node_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_panic_drills_node_checked ON panic_drills(node_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS idx_panic_action_log_node_seq ON panic_action_log(node_id, seq DESC);
