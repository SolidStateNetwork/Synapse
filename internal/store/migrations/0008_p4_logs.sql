-- Core-owned P4 saved log queries and stream bookmarks persistence (ADR-029).
-- Never persist raw log lines, opaque cursors containing raw payloads, or Vault secrets in SQLite.

CREATE TABLE IF NOT EXISTS log_saved_queries (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('journald','docker','workspace')),
    target TEXT NOT NULL,
    level TEXT NOT NULL DEFAULT '' CHECK (level IN ('','info','warn','error')),
    contains TEXT NOT NULL DEFAULT '',
    limit_lines INTEGER NOT NULL DEFAULT 100 CHECK (limit_lines BETWEEN 1 AND 500),
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS log_stream_bookmarks (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('journald','docker','workspace')),
    target TEXT NOT NULL,
    anchor_ts TEXT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_log_stream_bookmarks_anchor ON log_stream_bookmarks(anchor_ts DESC, id ASC);
