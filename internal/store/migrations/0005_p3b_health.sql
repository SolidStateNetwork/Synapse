-- Core-owned shadow health persistence (ADR-027). Never edit applied migrations.
CREATE TABLE IF NOT EXISTS health_monitors (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL DEFAULT 'default',
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    kind TEXT NOT NULL CHECK (kind IN ('http', 'tcp', 'tls')),
    target TEXT NOT NULL,
    expected_status INTEGER NOT NULL DEFAULT 200 CHECK (expected_status BETWEEN 100 AND 599),
    timeout_ms INTEGER NOT NULL DEFAULT 3000 CHECK (timeout_ms BETWEEN 1000 AND 10000),
    interval_s INTEGER NOT NULL DEFAULT 60 CHECK (interval_s BETWEEN 15 AND 3600),
    failure_threshold INTEGER NOT NULL DEFAULT 3 CHECK (failure_threshold BETWEEN 1 AND 10),
    recovery_threshold INTEGER NOT NULL DEFAULT 1 CHECK (recovery_threshold BETWEEN 1 AND 5),
    cert_warn_days_json TEXT NOT NULL DEFAULT '[14,7,3,1]',
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown', 'up', 'down', 'degraded')),
    consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    consecutive_successes INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_successes >= 0),
    checked_at TEXT NOT NULL DEFAULT '',
    last_change_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_health_monitors_tenant ON health_monitors(tenant_id, id);

CREATE TABLE IF NOT EXISTS health_probe_samples (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    monitor_id TEXT NOT NULL REFERENCES health_monitors(id) ON DELETE CASCADE,
    ts TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('up', 'down', 'degraded')),
    latency_ms INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    http_status INTEGER NOT NULL DEFAULT 0,
    error_class TEXT NOT NULL DEFAULT '' CHECK (error_class IN ('', 'dns', 'connect', 'timeout', 'tls', 'status_mismatch', 'blocked', 'invalid', 'other')),
    cert_days_left INTEGER,
    not_after TEXT
);
CREATE INDEX IF NOT EXISTS idx_health_samples_monitor_ts ON health_probe_samples(monitor_id, ts);
CREATE INDEX IF NOT EXISTS idx_health_samples_ts ON health_probe_samples(ts);

CREATE TABLE IF NOT EXISTS health_incidents (
    id TEXT PRIMARY KEY,
    monitor_id TEXT NOT NULL REFERENCES health_monitors(id) ON DELETE CASCADE,
    started_at TEXT NOT NULL,
    resolved_at TEXT NOT NULL DEFAULT '',
    last_error_class TEXT NOT NULL DEFAULT '' CHECK (last_error_class IN ('', 'dns', 'connect', 'timeout', 'tls', 'status_mismatch', 'blocked', 'invalid', 'other'))
);
CREATE INDEX IF NOT EXISTS idx_health_incidents_monitor ON health_incidents(monitor_id, started_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_health_incidents_open ON health_incidents(monitor_id) WHERE resolved_at = '';

-- Exact verified leaf expiry identifies a certificate; rounded days never do.
CREATE TABLE IF NOT EXISTS health_cert_notifications (
    monitor_id TEXT NOT NULL REFERENCES health_monitors(id) ON DELETE CASCADE,
    threshold INTEGER NOT NULL CHECK (threshold > 0),
    not_after TEXT NOT NULL,
    PRIMARY KEY (monitor_id, threshold, not_after)
);
