// Package aisvc owns Core SQLite AI conversations, scrubbed message history,
// token/cost usage accounting, budget/rate-limit enforcement, Vault-encrypted
// provider configurations, hashed MCP API key lifecycle, and fail-isolated
// modules/ai IPC orchestration without cross-module Go imports (ADR-030, N4).
package aisvc

import (
	"encoding/json"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// ModuleName is the canonical module.v1 identifier for the AI provider module.
	ModuleName = "ai"
	// ScopeAI is the dedicated Vault scope for encrypted AI provider configs.
	ScopeAI = "ai"
	// PurposeAIProviders is the domain-separated HKDF-SHA256 Vault purpose for AI provider configs.
	PurposeAIProviders = "module:ai:providers"
	// PurposeProjectSecrets is the Vault purpose enumerated read-only for secret scrubbing.
	PurposeProjectSecrets = "project-secrets"

	// ProviderOpenAICompat routes requests to <base_url>/chat/completions.
	ProviderOpenAICompat = "openai_compat"
	// ProviderAnthropic routes requests to native Anthropic Messages <base_url>/v1/messages.
	ProviderAnthropic = "anthropic"

	// ScopeGlobal aggregates usage across all AI scopes for global budgets.
	ScopeGlobal = "global"
	// ScopeChat tracks interactive completion/chat usage.
	ScopeChat = "chat"
	// ScopeTriage tracks read-only sentinel outbox triage usage.
	ScopeTriage = "triage"

	// TopicAlertsIncidentOpened is the alerts outbox topic triaged read-only by aisvc.
	TopicAlertsIncidentOpened = "alerts.incident.opened"
	// TopicLogsErrorBurst is the logs outbox topic triaged read-only by aisvc.
	TopicLogsErrorBurst = "logs.error_burst.detected"
	// TopicTriageCompleted is published after successful sentinel triage (ignored on consume).
	TopicTriageCompleted = "ai.triage.completed"
	// TopicToolInvoked is published with sanitized metadata when a completion returns tool calls.
	TopicToolInvoked = "ai.tool.invoked"

	// RedactedPlaceholder replaces detected secrets before persistence or IPC transmission.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	// MCPKeyPrefix identifies Synapse MCP API keys.
	MCPKeyPrefix = "syn_mcp_"

	// MaxActiveProviders caps simultaneously enabled providers in the fallback chain.
	MaxActiveProviders = 5
	// MaxOutputTokens caps requested max_tokens per completion call.
	MaxOutputTokens = 32768
	// MinProviderTimeoutMS is the lower bound for provider timeout_ms.
	MinProviderTimeoutMS = 1000
	// MaxProviderTimeoutMS is the upper bound for provider timeout_ms.
	MaxProviderTimeoutMS = 60000
	// DefaultProviderTimeoutMS is applied when timeout_ms is omitted.
	DefaultProviderTimeoutMS = 15000
	// MaxRetriesLimit caps per-provider retry count.
	MaxRetriesLimit = 2
	// MinRedactionSecretLen skips short strings (< 6 chars) to prevent over-redaction.
	MinRedactionSecretLen = 6

	// DefaultCallTimeout bounds IPC calls to modules/ai when provider timeouts are smaller.
	DefaultCallTimeout = 30 * time.Second
	// CallTimeoutPad adds IPC headroom above the summed provider fallback budget.
	CallTimeoutPad = 5 * time.Second
)

// Type aliases reuse Core store records without exposing internal SQL details.
type Conversation = store.AIConversationRecord
type MessageRecord = store.AIMessageRecord
type ToolCall = store.AIToolCallRecord
type UsageRecord = store.AIProviderUsageRecord
type Budget = store.AIBudgetRecord
type MCPKeyMetadata = store.AIMCPKeyRecord

// ConversationInput creates a new AI conversation.
type ConversationInput struct {
	ID        string `json:"id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Title     string `json:"title"`
}

// ProviderInput defines a write-only provider target stored encrypted in Vault.
type ProviderInput struct {
	ID                      string  `json:"id"`
	Kind                    string  `json:"kind"`
	BaseURL                 string  `json:"base_url"`
	Model                   string  `json:"model"`
	APIKey                  string  `json:"api_key,omitempty"`
	ClearAPIKey             bool    `json:"clear_api_key,omitempty"`
	Priority                int     `json:"priority"`
	Enabled                 bool    `json:"enabled"`
	TimeoutMS               int     `json:"timeout_ms,omitempty"`
	MaxRetries              *int    `json:"max_retries,omitempty"`
	InputCostPerMillionUSD  float64 `json:"input_cost_per_million_usd,omitempty"`
	OutputCostPerMillionUSD float64 `json:"output_cost_per_million_usd,omitempty"`
}

// ProviderStatus is the secret-free metadata view of a configured AI provider.
// It never returns api_key, credentials, URL userinfo, or query strings.
type ProviderStatus struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	BaseURLHost      string `json:"base_url_host"`
	Model            string `json:"model"`
	Priority         int    `json:"priority"`
	Enabled          bool   `json:"enabled"`
	APIKeyConfigured bool   `json:"api_key_configured"`
	UpdatedAt        string `json:"updated_at"`
}

// BudgetInput configures a daily token/cost budget and per-minute rate limit.
// Zero disables a single dimension.
type BudgetInput struct {
	Scope             string  `json:"scope"`
	MaxTokensDaily    int64   `json:"max_tokens_daily"`
	MaxCostUSDDaily   float64 `json:"max_cost_usd_daily"`
	MaxRequestsPerMin int     `json:"max_requests_per_min"`
	Enabled           bool    `json:"enabled"`
}

// ToolFunctionSpec describes a callable tool's JSON schema.
type ToolFunctionSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// ToolDefinition matches modules/ai's flat or OpenAI-nested tool declaration format.
type ToolDefinition struct {
	Type        string            `json:"type,omitempty"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Parameters  map[string]any    `json:"parameters,omitempty"`
	Function    *ToolFunctionSpec `json:"function,omitempty"`
}

// ChatInput requests a scrubbed chat completion orchestrated through modules/ai.
type ChatInput struct {
	ConversationID string           `json:"conversation_id,omitempty"`
	ProjectID      string           `json:"project_id,omitempty"`
	Title          string           `json:"title,omitempty"`
	SystemPrompt   string           `json:"system_prompt,omitempty"`
	Message        string           `json:"message"`
	Tools          []ToolDefinition `json:"tools,omitempty"`
	MaxTokens      int              `json:"max_tokens,omitempty"`
	Temperature    *float64         `json:"temperature,omitempty"`
	Scope          string           `json:"scope,omitempty"`
	RedactSecrets  []string         `json:"-"`
}

// ChatResult returns the scrubbed assistant reply, usage accounting, and metadata.
type ChatResult struct {
	OK                 bool       `json:"ok"`
	ConversationID     string     `json:"conversation_id"`
	UserMessageID      int64      `json:"user_message_id"`
	AssistantMessageID int64      `json:"assistant_message_id,omitempty"`
	ProviderID         string     `json:"provider_id,omitempty"`
	ProviderKind       string     `json:"provider_kind,omitempty"`
	Model              string     `json:"model,omitempty"`
	Content            string     `json:"content"`
	ToolCalls          []ToolCall `json:"tool_calls"`
	FinishReason       string     `json:"finish_reason,omitempty"`
	PromptTokens       int        `json:"prompt_tokens"`
	CompletionTokens   int        `json:"completion_tokens"`
	TotalTokens        int        `json:"total_tokens"`
	EstimatedCostUSD   float64    `json:"estimated_cost_usd"`
	RedactedTotal      int        `json:"redacted_total"`
	ToolInvokedEventID int64      `json:"tool_invoked_event_id,omitempty"`
	ErrorClass         string     `json:"error_class,omitempty"`
	Error              string     `json:"error,omitempty"`
}

// ToolInvokedOutboxPayload is emitted to events.Outbox when tool calls are returned.
// It carries only tool names and counts, never raw arguments or secrets.
type ToolInvokedOutboxPayload struct {
	ConversationID string   `json:"conversation_id"`
	MessageID      int64    `json:"message_id"`
	Actor          string   `json:"actor"`
	ProviderID     string   `json:"provider_id"`
	Model          string   `json:"model"`
	ToolNames      []string `json:"tool_names"`
	ToolCount      int      `json:"tool_count"`
	OccurredAt     string   `json:"occurred_at"`
}

// TriageResult summarizes outbox sentinel triage handling.
type TriageResult struct {
	OK                      bool     `json:"ok"`
	Skipped                 bool     `json:"skipped,omitempty"`
	SourceTopic             string   `json:"source_topic"`
	SourceEventID           int64    `json:"source_event_id"`
	ProviderID              string   `json:"provider_id,omitempty"`
	ProviderKind            string   `json:"provider_kind,omitempty"`
	Model                   string   `json:"model,omitempty"`
	Summary                 string   `json:"summary,omitempty"`
	ProbableCauses          []string `json:"probable_causes"`
	SuggestedReadOnlyChecks []string `json:"suggested_readonly_checks"`
	TotalTokens             int      `json:"total_tokens"`
	EstimatedCostUSD        float64  `json:"estimated_cost_usd"`
	RedactedTotal           int      `json:"redacted_total"`
	OutboxEventID           int64    `json:"outbox_event_id,omitempty"`
	OutboxDeduplicated      bool     `json:"outbox_deduplicated,omitempty"`
	ErrorClass              string   `json:"error_class,omitempty"`
	Error                   string   `json:"error,omitempty"`
}

// TriageCompletedOutboxPayload is published on ai.triage.completed with zero secrets or raw targets.
type TriageCompletedOutboxPayload struct {
	SourceTopic             string   `json:"source_topic"`
	SourceEventID           int64    `json:"source_event_id"`
	ProviderID              string   `json:"provider_id"`
	Model                   string   `json:"model"`
	Summary                 string   `json:"summary"`
	ProbableCauses          []string `json:"probable_causes"`
	SuggestedReadOnlyChecks []string `json:"suggested_readonly_checks"`
	RedactedTotal           int      `json:"redacted_total"`
	CompletedAt             string   `json:"completed_at"`
}

// CreatedMCPKey returns the plaintext MCP key exactly once at creation time.
type CreatedMCPKey struct {
	Key          MCPKeyMetadata `json:"key"`
	PlaintextKey string         `json:"plaintext_key"`
}

// Local JSON wire DTOs mirror modules/ai without cross-module Go imports (N4, module.v1).

type wireProviderTarget struct {
	ID                      string  `json:"id"`
	Kind                    string  `json:"kind"`
	BaseURL                 string  `json:"base_url"`
	Model                   string  `json:"model"`
	APIKey                  string  `json:"api_key,omitempty"`
	TimeoutMS               int     `json:"timeout_ms,omitempty"`
	MaxRetries              *int    `json:"max_retries,omitempty"`
	InputCostPerMillionUSD  float64 `json:"input_cost_per_million_usd,omitempty"`
	OutputCostPerMillionUSD float64 `json:"output_cost_per_million_usd,omitempty"`
}

type wireMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

type wireUsage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
}

type wireCompletionRequest struct {
	Messages      []wireMessage        `json:"messages"`
	Tools         []ToolDefinition     `json:"tools,omitempty"`
	Providers     []wireProviderTarget `json:"providers"`
	MaxTokens     int                  `json:"max_tokens,omitempty"`
	Temperature   *float64             `json:"temperature,omitempty"`
	RedactSecrets []string             `json:"redact_secrets,omitempty"`
}

type wireCompletionResponse struct {
	OK            bool       `json:"ok"`
	ProviderID    string     `json:"provider_id,omitempty"`
	ProviderKind  string     `json:"provider_kind,omitempty"`
	Model         string     `json:"model,omitempty"`
	Content       string     `json:"content"`
	ToolCalls     []ToolCall `json:"tool_calls"`
	FinishReason  string     `json:"finish_reason,omitempty"`
	Usage         wireUsage  `json:"usage"`
	RedactedTotal int        `json:"redacted_total"`
	ErrorClass    string     `json:"error_class,omitempty"`
	Error         string     `json:"error,omitempty"`
}

type wireTriageRequest struct {
	Topic         string               `json:"topic"`
	Payload       json.RawMessage      `json:"payload"`
	Providers     []wireProviderTarget `json:"providers"`
	RedactSecrets []string             `json:"redact_secrets,omitempty"`
}

type wireTriageResponse struct {
	OK                      bool      `json:"ok"`
	Topic                   string    `json:"topic"`
	ProviderID              string    `json:"provider_id,omitempty"`
	ProviderKind            string    `json:"provider_kind,omitempty"`
	Model                   string    `json:"model,omitempty"`
	Summary                 string    `json:"summary"`
	ProbableCauses          []string  `json:"probable_causes"`
	SuggestedReadOnlyChecks []string  `json:"suggested_readonly_checks"`
	Usage                   wireUsage `json:"usage"`
	RedactedTotal           int       `json:"redacted_total"`
	ErrorClass              string    `json:"error_class,omitempty"`
	Error                   string    `json:"error,omitempty"`
}
