-- Core-owned P5 AI conversations, scrubbed messages, token/cost usage, budgets, and hashed MCP keys (ADR-030).
-- Never store plaintext LLM provider API keys, prompts in usage rows, Vault secrets, or plaintext MCP keys in SQLite.

CREATE TABLE IF NOT EXISTS ai_conversations (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_conversations_updated ON ai_conversations(updated_at DESC);

CREATE TABLE IF NOT EXISTS ai_messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id TEXT NOT NULL REFERENCES ai_conversations(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK(role IN ('system','user','assistant','tool')),
    content TEXT NOT NULL,
    tool_calls_json TEXT NOT NULL DEFAULT '[]',
    provider_id TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    redacted_count INTEGER NOT NULL DEFAULT 0 CHECK(redacted_count >= 0),
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_messages_conversation_id ON ai_messages(conversation_id, id ASC);

CREATE TABLE IF NOT EXISTS ai_provider_usage (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id TEXT NOT NULL DEFAULT '',
    scope TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    provider_kind TEXT NOT NULL CHECK(provider_kind IN ('','openai_compat','anthropic')),
    model TEXT NOT NULL,
    prompt_tokens INTEGER NOT NULL DEFAULT 0 CHECK(prompt_tokens >= 0),
    completion_tokens INTEGER NOT NULL DEFAULT 0 CHECK(completion_tokens >= 0),
    total_tokens INTEGER NOT NULL DEFAULT 0 CHECK(total_tokens >= 0),
    estimated_cost_usd REAL NOT NULL DEFAULT 0.0 CHECK(estimated_cost_usd >= 0.0),
    error_class TEXT NOT NULL DEFAULT '' CHECK(error_class IN (
        '', 'invalid_request', 'invalid_target', 'blocked_address',
        'auth_error', 'rate_limited', 'timeout', 'upstream_error', 'bad_response'
    )),
    recorded_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_provider_usage_scope_recorded ON ai_provider_usage(scope, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_ai_provider_usage_recorded ON ai_provider_usage(recorded_at DESC);

CREATE TABLE IF NOT EXISTS ai_budgets (
    scope TEXT PRIMARY KEY,
    max_tokens_daily INTEGER NOT NULL DEFAULT 0 CHECK(max_tokens_daily >= 0),
    max_cost_usd_daily REAL NOT NULL DEFAULT 0.0 CHECK(max_cost_usd_daily >= 0.0),
    max_requests_per_min INTEGER NOT NULL DEFAULT 0 CHECK(max_requests_per_min >= 0),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ai_mcp_keys (
    id TEXT PRIMARY KEY,
    label TEXT NOT NULL,
    key_hash_sha256 TEXT NOT NULL UNIQUE CHECK(length(key_hash_sha256) = 64 AND key_hash_sha256 NOT GLOB '*[^0-9a-f]*'),
    scopes_json TEXT NOT NULL,
    created_by TEXT NOT NULL,
    expires_at TEXT,
    revoked_at TEXT,
    last_used_at TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_mcp_keys_hash ON ai_mcp_keys(key_hash_sha256);
