-- Core-owned P8 Slice 1b archive retention policies, metric rollups, signed audit digests, and compliance reports (ADR-039).
-- Strictly secret-free, token-free, and key-free.

CREATE TABLE IF NOT EXISTS archive_policies (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default' CHECK (length(tenant_id) BETWEEN 1 AND 64),
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL DEFAULT 'local-node' CHECK (length(node_id) BETWEEN 1 AND 64),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    metric_kind TEXT NOT NULL CHECK (metric_kind IN ('cpu_pct','ram_pct','disk_pct','availability_pct','latency_ms')),
    window_kind TEXT NOT NULL CHECK (window_kind IN ('hourly','daily','monthly')),
    retention_days INTEGER NOT NULL DEFAULT 90 CHECK (retention_days BETWEEN 1 AND 3650),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    last_pruned_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS archive_rollups (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default' CHECK (length(tenant_id) BETWEEN 1 AND 64),
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    node_id TEXT NOT NULL DEFAULT 'local-node' CHECK (length(node_id) BETWEEN 1 AND 64),
    policy_id TEXT DEFAULT NULL REFERENCES archive_policies(id) ON DELETE CASCADE,
    metric_kind TEXT NOT NULL CHECK (metric_kind IN ('cpu_pct','ram_pct','disk_pct','availability_pct','latency_ms')),
    window_kind TEXT NOT NULL CHECK (window_kind IN ('hourly','daily','monthly')),
    bucket_start TEXT NOT NULL CHECK (length(bucket_start) BETWEEN 1 AND 64),
    bucket_end TEXT NOT NULL CHECK (length(bucket_end) BETWEEN 1 AND 64),
    sample_count INTEGER NOT NULL CHECK (sample_count >= 1),
    min_value REAL NOT NULL,
    max_value REAL NOT NULL,
    avg_value REAL NOT NULL,
    p95_value REAL NOT NULL,
    rollup_sha256 TEXT NOT NULL CHECK (length(rollup_sha256) = 64 AND rollup_sha256 GLOB '[0-9a-f]*' AND rollup_sha256 NOT GLOB '*[^0-9a-f]*'),
    created_at TEXT NOT NULL,
    UNIQUE(tenant_id, project_id, node_id, metric_kind, window_kind, bucket_start)
);

CREATE TABLE IF NOT EXISTS archive_signed_digests (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default' CHECK (length(tenant_id) BETWEEN 1 AND 64),
    project_id TEXT NOT NULL DEFAULT '' CHECK (length(project_id) <= 64),
    policy_id TEXT DEFAULT NULL REFERENCES archive_policies(id) ON DELETE CASCADE,
    first_seq INTEGER NOT NULL CHECK (first_seq >= 1),
    last_seq INTEGER NOT NULL CHECK (last_seq >= first_seq),
    entry_count INTEGER NOT NULL CHECK (entry_count >= 1),
    head_hash TEXT NOT NULL CHECK (length(head_hash) = 64 AND head_hash GLOB '[0-9a-f]*' AND head_hash NOT GLOB '*[^0-9a-f]*'),
    tip_hash TEXT NOT NULL CHECK (length(tip_hash) = 64 AND tip_hash GLOB '[0-9a-f]*' AND tip_hash NOT GLOB '*[^0-9a-f]*'),
    prev_snapshot_sha256 TEXT NOT NULL DEFAULT '' CHECK (prev_snapshot_sha256 = '' OR (length(prev_snapshot_sha256) = 64 AND prev_snapshot_sha256 GLOB '[0-9a-f]*' AND prev_snapshot_sha256 NOT GLOB '*[^0-9a-f]*')),
    snapshot_sha256 TEXT NOT NULL CHECK (length(snapshot_sha256) = 64 AND snapshot_sha256 GLOB '[0-9a-f]*' AND snapshot_sha256 NOT GLOB '*[^0-9a-f]*'),
    signer_fingerprint TEXT NOT NULL CHECK (length(signer_fingerprint) = 23 AND substr(signer_fingerprint, 1, 7) = 'sha256:' AND substr(signer_fingerprint, 8) GLOB '[0-9a-f]*' AND substr(signer_fingerprint, 8) NOT GLOB '*[^0-9a-f]*'),
    signature_hmac_sha256 TEXT NOT NULL CHECK (length(signature_hmac_sha256) = 64 AND signature_hmac_sha256 GLOB '[0-9a-f]*' AND signature_hmac_sha256 NOT GLOB '*[^0-9a-f]*'),
    artifact_rel_path TEXT NOT NULL DEFAULT '' CHECK (length(artifact_rel_path) <= 256 AND instr(artifact_rel_path, '..') = 0 AND substr(artifact_rel_path, 1, 1) != '/'),
    verified INTEGER NOT NULL DEFAULT 0 CHECK (verified IN (0,1)),
    verified_at TEXT NOT NULL DEFAULT '',
    sealed_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS archive_compliance_reports (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    tenant_id TEXT NOT NULL DEFAULT 'default' CHECK (length(tenant_id) BETWEEN 1 AND 64),
    project_id TEXT NOT NULL CHECK (length(project_id) BETWEEN 1 AND 64),
    policy_id TEXT DEFAULT NULL REFERENCES archive_policies(id) ON DELETE CASCADE,
    period_label TEXT NOT NULL CHECK (length(period_label) BETWEEN 1 AND 64),
    overall_status TEXT NOT NULL CHECK (overall_status IN ('compliant','attention_required','non_compliant')),
    summary_json TEXT NOT NULL CHECK (length(summary_json) <= 16384 AND json_valid(summary_json)),
    markdown TEXT NOT NULL CHECK (length(markdown) <= 65536),
    redactions_applied INTEGER NOT NULL DEFAULT 0 CHECK (redactions_applied >= 0),
    content_sha256 TEXT NOT NULL CHECK (length(content_sha256) = 64 AND content_sha256 GLOB '[0-9a-f]*' AND content_sha256 NOT GLOB '*[^0-9a-f]*'),
    generated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_archive_policies_tenant_project ON archive_policies(tenant_id, project_id);
CREATE INDEX IF NOT EXISTS idx_archive_rollups_policy_id ON archive_rollups(policy_id);
CREATE INDEX IF NOT EXISTS idx_archive_rollups_metric_window_bucket ON archive_rollups(metric_kind, window_kind, bucket_start);
CREATE INDEX IF NOT EXISTS idx_archive_digests_sealed_at ON archive_signed_digests(sealed_at);
CREATE INDEX IF NOT EXISTS idx_archive_reports_status_generated ON archive_compliance_reports(overall_status, generated_at);
