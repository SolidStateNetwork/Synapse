-- Core-owned P4 alerting, silence, incident, delivery, and morning-briefing persistence (ADR-028).
-- Never store plaintext credentials, webhook URLs, SMTP passwords, or ntfy tokens in SQLite.

CREATE TABLE IF NOT EXISTS alert_rules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    event_types_json TEXT NOT NULL,
    severities_json TEXT NOT NULL,
    entity_filter TEXT NOT NULL DEFAULT '',
    channels_json TEXT NOT NULL,
    quiet_hours_json TEXT NOT NULL DEFAULT '',
    escalation_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS alert_silences (
    id TEXT PRIMARY KEY,
    reason TEXT NOT NULL,
    matcher_json TEXT NOT NULL,
    starts_at TEXT NOT NULL,
    ends_at TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_silences_window ON alert_silences(ends_at, starts_at);

CREATE TABLE IF NOT EXISTS alert_incidents (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    dedup_key TEXT NOT NULL,
    rule_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    severity TEXT NOT NULL CHECK(severity IN ('info','warning','critical')),
    state TEXT NOT NULL CHECK(state IN ('open','acknowledged','resolved')),
    step INTEGER NOT NULL DEFAULT 0 CHECK(step >= 0),
    summary TEXT NOT NULL,
    opened_at TEXT NOT NULL,
    acknowledged_at TEXT,
    resolved_at TEXT,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_incidents_state_updated ON alert_incidents(state, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_alert_incidents_dedup_key ON alert_incidents(dedup_key);
CREATE UNIQUE INDEX IF NOT EXISTS idx_alert_incidents_active_dedup
    ON alert_incidents(dedup_key) WHERE state IN ('open','acknowledged');

CREATE TABLE IF NOT EXISTS alert_deliveries (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    incident_id INTEGER REFERENCES alert_incidents(id) ON DELETE SET NULL,
    dedup_key TEXT NOT NULL,
    channel TEXT NOT NULL CHECK(channel IN ('ntfy','webhook','smtp')),
    status TEXT NOT NULL CHECK(status IN ('queued','delivered','failed')),
    status_code INTEGER NOT NULL DEFAULT 0,
    error_class TEXT NOT NULL DEFAULT '' CHECK(error_class IN (
        '', 'invalid_target', 'blocked_address', 'timeout', 'dns', 'tls',
        'http_error', 'smtp_error', 'not_configured', 'module_unavailable', 'secret_error'
    )),
    attempted_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_deliveries_dedup_attempted
    ON alert_deliveries(dedup_key, attempted_at DESC);

CREATE TABLE IF NOT EXISTS alert_briefings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    generated_at TEXT NOT NULL,
    window_hours INTEGER NOT NULL CHECK(window_hours BETWEEN 1 AND 168),
    severity TEXT NOT NULL CHECK(severity IN ('ok','warning','critical')),
    subject TEXT NOT NULL,
    text_body TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    delivered INTEGER NOT NULL DEFAULT 0 CHECK(delivered IN (0, 1))
);
CREATE INDEX IF NOT EXISTS idx_alert_briefings_generated ON alert_briefings(generated_at DESC);
