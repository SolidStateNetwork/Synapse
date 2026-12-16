-- Core-owned shadow host and container telemetry persistence (P3b Slice 3a).
-- Never persist raw remote_addr, secrets, or container env/command details.
CREATE TABLE IF NOT EXISTS health_host_metrics (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id TEXT NOT NULL CHECK (length(trim(node_id)) > 0),
    ts TEXT NOT NULL CHECK (length(trim(ts)) > 0),
    online INTEGER NOT NULL DEFAULT 0 CHECK (online IN (0, 1)),
    cpu_percent REAL NOT NULL CHECK (cpu_percent >= 0 AND cpu_percent <= 100),
    ram_percent REAL NOT NULL CHECK (ram_percent >= 0 AND ram_percent <= 100),
    ram_used_bytes INTEGER NOT NULL DEFAULT 0 CHECK (ram_used_bytes >= 0),
    ram_total_bytes INTEGER NOT NULL DEFAULT 0 CHECK (ram_total_bytes >= 0),
    disk_percent REAL NOT NULL CHECK (disk_percent >= 0 AND disk_percent <= 100),
    disk_used_bytes INTEGER NOT NULL DEFAULT 0 CHECK (disk_used_bytes >= 0),
    disk_total_bytes INTEGER NOT NULL DEFAULT 0 CHECK (disk_total_bytes >= 0),
    services_total INTEGER NOT NULL DEFAULT 0 CHECK (services_total >= 0),
    services_healthy INTEGER NOT NULL DEFAULT 0 CHECK (services_healthy >= 0),
    containers_total INTEGER NOT NULL DEFAULT 0 CHECK (containers_total >= 0),
    containers_healthy INTEGER NOT NULL DEFAULT 0 CHECK (containers_healthy >= 0),
    os_arch TEXT NOT NULL DEFAULT '',
    hostname TEXT NOT NULL DEFAULT '',
    UNIQUE(node_id, ts)
);
CREATE INDEX IF NOT EXISTS idx_health_host_metrics_node_ts ON health_host_metrics(node_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_health_host_metrics_ts ON health_host_metrics(ts);
