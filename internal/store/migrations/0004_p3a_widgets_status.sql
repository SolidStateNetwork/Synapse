-- 0004_p3a_widgets_status.sql
-- Synapse P3a forward-only schema: core-mediated persistence for the read-only
-- widgets and status module.v1 modules running in shadow mode (ADR-026).

CREATE TABLE IF NOT EXISTS widgets_items (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL DEFAULT 'default',
    title TEXT NOT NULL,
    url TEXT NOT NULL,
    icon TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    open_mode TEXT NOT NULL DEFAULT 'new_tab' CHECK (open_mode IN ('new_tab', 'same_tab')),
    auth_hint TEXT NOT NULL DEFAULT 'none' CHECK (auth_hint IN ('none', 'vpn', 'sso', 'login')),
    check_kind TEXT NOT NULL DEFAULT 'none' CHECK (check_kind IN ('none', 'http', 'api')),
    check_url TEXT NOT NULL DEFAULT '',
    check_expected_status INTEGER NOT NULL DEFAULT 200,
    check_timeout_ms INTEGER NOT NULL DEFAULT 3000,
    check_interval_s INTEGER NOT NULL DEFAULT 60,
    roles_json TEXT NOT NULL DEFAULT '[]',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_widgets_items_order ON widgets_items(tenant_id, category, sort_order, id);

CREATE TABLE IF NOT EXISTS widgets_ping_cache (
    item_id TEXT PRIMARY KEY REFERENCES widgets_items(id) ON DELETE CASCADE,
    state TEXT NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown', 'online', 'offline', 'degraded')),
    http_status INTEGER NOT NULL DEFAULT 0,
    latency_ms INTEGER NOT NULL DEFAULT 0,
    error_class TEXT NOT NULL DEFAULT '',
    checked_at TEXT NOT NULL DEFAULT '',
    last_change_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS status_pages (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL DEFAULT 'default',
    slug TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS status_components (
    id TEXT PRIMARY KEY,
    page_id TEXT NOT NULL REFERENCES status_pages(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    source_kind TEXT NOT NULL DEFAULT 'manual' CHECK (source_kind IN ('manual', 'widget', 'health')),
    source_ref TEXT NOT NULL DEFAULT '',
    manual_state TEXT NOT NULL DEFAULT 'unknown',
    observed_state TEXT NOT NULL DEFAULT 'unknown',
    observed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_status_components_page ON status_components(page_id, sort_order, name, id);

CREATE TABLE IF NOT EXISTS status_public_incidents (
    id TEXT PRIMARY KEY,
    page_id TEXT NOT NULL REFERENCES status_pages(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL CHECK (severity IN ('minor', 'major', 'maintenance')),
    state TEXT NOT NULL CHECK (state IN ('open', 'resolved')),
    started_at TEXT NOT NULL,
    resolved_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_status_incidents_page ON status_public_incidents(page_id, started_at);
