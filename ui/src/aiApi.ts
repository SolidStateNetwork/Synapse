// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/ai/* (ADR-009, ADR-030; 0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";

export type AIProviderKind = "openai_compat" | "anthropic";
export type AIMCPScope = "read" | "execute" | "admin";
export type AIMessageRole = "user" | "assistant" | "system" | "tool";

export interface AIToolCall {
  id: string;
  name: string;
  arguments: string;
}

export interface AIConversation {
  id: string;
  project_id: string;
  title: string;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface AIConversationCreateRequest {
  id?: string;
  project_id?: string;
  title: string;
}

export interface AIMessage {
  id: number;
  conversation_id: string;
  role: AIMessageRole | (string & {});
  content: string;
  tool_calls: AIToolCall[];
  provider_id?: string;
  model?: string;
  redacted_count: number;
  created_at: string;
}

/** Secret-free metadata returned by GET /api/v2/ai/providers (api_key is never returned). */
export interface AIProviderStatus {
  id: string;
  kind: AIProviderKind;
  base_url_host: string;
  model: string;
  priority: number;
  enabled: boolean;
  api_key_configured: boolean;
  updated_at: string;
}

export interface AIProviderPutRequest {
  kind: AIProviderKind;
  base_url: string;
  model: string;
  api_key?: string;
  clear_api_key?: boolean;
  priority: number;
  enabled: boolean;
  timeout_ms?: number;
  max_retries?: number;
  input_cost_per_million_usd?: number;
  output_cost_per_million_usd?: number;
}

export interface AIBudget {
  scope: string;
  max_tokens_daily: number;
  max_cost_usd_daily: number;
  max_requests_per_min: number;
  enabled: boolean;
  updated_at: string;
}

export interface AIBudgetPutRequest {
  scope: string;
  max_tokens_daily: number;
  max_cost_usd_daily: number;
  max_requests_per_min: number;
  enabled: boolean;
}

export interface AIUsageRecord {
  id: number;
  conversation_id?: string;
  scope: string;
  provider_id: string;
  provider_kind: string;
  model: string;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  estimated_cost_usd: number;
  error_class?: string;
  recorded_at: string;
}

/** Metadata-only view returned by GET /api/v2/ai/mcp-keys (zero plaintext keys or SHA-256 hashes). */
export interface AIMCPKeyMetadata {
  id: string;
  label: string;
  scopes: AIMCPScope[];
  created_by: string;
  expires_at?: string | null;
  revoked_at?: string | null;
  last_used_at?: string | null;
  created_at: string;
}

export interface AICreatedMCPKey {
  key: AIMCPKeyMetadata;
  plaintext_key: string;
}

export interface AIMCPKeyCreateRequest {
  label: string;
  scopes: AIMCPScope[];
  expires_at?: string;
}

/** Public HTTP chat request; never includes redact_secrets (rejected with HTTP 400 by Core). */
export interface AIChatRequest {
  conversation_id?: string;
  project_id?: string;
  title?: string;
  system_prompt?: string;
  message: string;
  max_tokens?: number;
  temperature?: number;
  scope?: string;
}

export interface AIChatResult {
  ok: boolean;
  conversation_id: string;
  user_message_id: number;
  assistant_message_id?: number;
  provider_id?: string;
  provider_kind?: string;
  model?: string;
  content: string;
  tool_calls: AIToolCall[];
  finish_reason?: string;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  estimated_cost_usd: number;
  redacted_total: number;
  tool_invoked_event_id?: number;
  error_class?: string;
  error?: string;
}

export interface AIConversationsResponse {
  ok: boolean;
  mode: "shadow";
  conversations: AIConversation[];
  module_available: boolean;
}

export interface AIConversationCreateResponse {
  ok: boolean;
  mode: "shadow";
  conversation: AIConversation;
}

export interface AIMessagesResponse {
  ok: boolean;
  mode: "shadow";
  conversation: AIConversation;
  messages: AIMessage[];
}

export interface AIChatResponse {
  ok: boolean;
  mode: "shadow";
  result: AIChatResult;
}

export interface AIProvidersResponse {
  ok: boolean;
  mode: "shadow";
  providers: AIProviderStatus[];
  module_available: boolean;
}

export interface AIProviderMutationResponse {
  ok: boolean;
  mode: "shadow";
  provider: AIProviderStatus;
}

export interface AIBudgetsResponse {
  ok: boolean;
  mode: "shadow";
  budgets: AIBudget[];
}

export interface AIBudgetMutationResponse {
  ok: boolean;
  mode: "shadow";
  budget: AIBudget;
}

export interface AIUsageResponse {
  ok: boolean;
  mode: "shadow";
  usage: AIUsageRecord[];
}

export interface AIMCPKeysResponse {
  ok: boolean;
  mode: "shadow";
  keys: AIMCPKeyMetadata[];
}

export interface AIMCPKeyCreateResponse {
  ok: boolean;
  mode: "shadow";
  key: AICreatedMCPKey;
}

export interface AIDeleteResponse {
  ok: boolean;
  mode: "shadow";
  deleted: string;
}

export interface AIMCPKeyRevokeResponse {
  ok: boolean;
  mode: "shadow";
  revoked: string;
}

export interface AIApiOptions {
  csrfToken?: string;
  fetchImpl?: FetchLike;
}

export async function listAIConversations(
  opts: AIApiOptions & { projectId?: string; limit?: number } = {}
): Promise<AIConversationsResponse> {
  const params = new URLSearchParams();
  if (opts.projectId) params.set("project_id", opts.projectId);
  if (opts.limit !== undefined) params.set("limit", String(opts.limit));
  const query = params.toString();
  return requestApiV2<AIConversationsResponse>(`/ai/conversations${query ? `?${query}` : ""}`, {
    fetchImpl: opts.fetchImpl,
  });
}

export async function createAIConversation(
  input: AIConversationCreateRequest,
  opts: AIApiOptions = {}
): Promise<AIConversationCreateResponse> {
  return requestApiV2<AIConversationCreateResponse>("/ai/conversations", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: {
      ...(input.id ? { id: input.id } : {}),
      ...(input.project_id ? { project_id: input.project_id } : {}),
      title: input.title,
    },
    fetchImpl: opts.fetchImpl,
  });
}

export async function listAIMessages(
  conversationId: string,
  opts: AIApiOptions & { limit?: number } = {}
): Promise<AIMessagesResponse> {
  const query = opts.limit !== undefined ? `?limit=${opts.limit}` : "";
  return requestApiV2<AIMessagesResponse>(
    `/ai/conversations/${encodeURIComponent(conversationId)}/messages${query}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export async function deleteAIConversation(
  conversationId: string,
  opts: AIApiOptions = {}
): Promise<AIDeleteResponse> {
  return requestApiV2<AIDeleteResponse>(`/ai/conversations/${encodeURIComponent(conversationId)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

/**
 * Calls POST /api/v2/ai/chat while strictly stripping any unexpected keys (e.g. redact_secrets)
 * and preserving HTTP 200 `{ ok: false, result }` domain outcomes carrying `error_class`.
 */
export async function sendAIChat(
  input: AIChatRequest,
  opts: AIApiOptions = {}
): Promise<AIChatResponse> {
  const cleanBody: Record<string, unknown> = { message: input.message };
  if (input.conversation_id) cleanBody.conversation_id = input.conversation_id;
  if (input.project_id) cleanBody.project_id = input.project_id;
  if (input.title) cleanBody.title = input.title;
  if (input.system_prompt) cleanBody.system_prompt = input.system_prompt;
  if (input.max_tokens !== undefined) cleanBody.max_tokens = input.max_tokens;
  if (input.temperature !== undefined) cleanBody.temperature = input.temperature;
  if (input.scope) cleanBody.scope = input.scope;

  let softDomainPayload: AIChatResponse | null = null;
  const baseFetch: FetchLike = opts.fetchImpl ?? ((u, i) => fetch(u, i));
  const wrappedFetch: FetchLike = async (url, init) => {
    const res = await baseFetch(url, init);
    if (res.status !== 200) return res;
    const raw = await res.text();
    try {
      const parsed = JSON.parse(raw) as AIChatResponse;
      if (parsed && typeof parsed === "object" && parsed.ok === false && parsed.result) {
        softDomainPayload = parsed;
        return new Response(JSON.stringify({ ...parsed, ok: true }), {
          status: 200,
          headers: res.headers,
        });
      }
    } catch {
      // Fall through so requestApiV2 reports malformed JSON uniformly.
    }
    return new Response(raw, { status: 200, headers: res.headers });
  };

  const out = await requestApiV2<AIChatResponse>("/ai/chat", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: cleanBody,
    fetchImpl: wrappedFetch,
  });
  return softDomainPayload ?? out;
}

export async function listAIProviders(opts: AIApiOptions = {}): Promise<AIProvidersResponse> {
  return requestApiV2<AIProvidersResponse>("/ai/providers", { fetchImpl: opts.fetchImpl });
}

export async function putAIProvider(
  id: string,
  input: AIProviderPutRequest,
  opts: AIApiOptions = {}
): Promise<AIProviderMutationResponse> {
  const body: Record<string, unknown> = {
    kind: input.kind,
    base_url: input.base_url,
    model: input.model,
    priority: input.priority,
    enabled: input.enabled,
  };
  if (input.clear_api_key) body.clear_api_key = true;
  else if (input.api_key) body.api_key = input.api_key;
  if (input.timeout_ms !== undefined) body.timeout_ms = input.timeout_ms;
  if (input.max_retries !== undefined) body.max_retries = input.max_retries;
  if (input.input_cost_per_million_usd !== undefined) {
    body.input_cost_per_million_usd = input.input_cost_per_million_usd;
  }
  if (input.output_cost_per_million_usd !== undefined) {
    body.output_cost_per_million_usd = input.output_cost_per_million_usd;
  }
  return requestApiV2<AIProviderMutationResponse>(`/ai/providers/${encodeURIComponent(id)}`, {
    method: "PUT",
    csrfToken: opts.csrfToken,
    body,
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteAIProvider(
  id: string,
  opts: AIApiOptions = {}
): Promise<AIDeleteResponse> {
  return requestApiV2<AIDeleteResponse>(`/ai/providers/${encodeURIComponent(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

export async function listAIBudgets(opts: AIApiOptions = {}): Promise<AIBudgetsResponse> {
  return requestApiV2<AIBudgetsResponse>("/ai/budgets", { fetchImpl: opts.fetchImpl });
}

export async function putAIBudget(
  scope: string,
  input: AIBudgetPutRequest,
  opts: AIApiOptions = {}
): Promise<AIBudgetMutationResponse> {
  return requestApiV2<AIBudgetMutationResponse>(`/ai/budgets/${encodeURIComponent(scope)}`, {
    method: "PUT",
    csrfToken: opts.csrfToken,
    body: {
      scope: input.scope,
      max_tokens_daily: input.max_tokens_daily,
      max_cost_usd_daily: input.max_cost_usd_daily,
      max_requests_per_min: input.max_requests_per_min,
      enabled: input.enabled,
    },
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteAIBudget(
  scope: string,
  opts: AIApiOptions = {}
): Promise<AIDeleteResponse> {
  return requestApiV2<AIDeleteResponse>(`/ai/budgets/${encodeURIComponent(scope)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

export async function listAIUsage(
  opts: AIApiOptions & { scope?: string; limit?: number } = {}
): Promise<AIUsageResponse> {
  const params = new URLSearchParams();
  if (opts.scope) params.set("scope", opts.scope);
  if (opts.limit !== undefined) params.set("limit", String(opts.limit));
  const query = params.toString();
  return requestApiV2<AIUsageResponse>(`/ai/usage${query ? `?${query}` : ""}`, {
    fetchImpl: opts.fetchImpl,
  });
}

/** Admin-only: never call unless user.role === "admin" (Core returns HTTP 403 for operators). */
export async function listAIMCPKeys(opts: AIApiOptions = {}): Promise<AIMCPKeysResponse> {
  return requestApiV2<AIMCPKeysResponse>("/ai/mcp-keys", { fetchImpl: opts.fetchImpl });
}

/** Admin-only: returns plaintext_key exactly once on HTTP 201. */
export async function createAIMCPKey(
  input: AIMCPKeyCreateRequest,
  opts: AIApiOptions = {}
): Promise<AIMCPKeyCreateResponse> {
  return requestApiV2<AIMCPKeyCreateResponse>("/ai/mcp-keys", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: {
      label: input.label,
      scopes: input.scopes,
      ...(input.expires_at ? { expires_at: input.expires_at } : {}),
    },
    fetchImpl: opts.fetchImpl,
  });
}

/** Admin-only: permanently revokes an MCP API key. */
export async function revokeAIMCPKey(
  id: string,
  opts: AIApiOptions = {}
): Promise<AIMCPKeyRevokeResponse> {
  return requestApiV2<AIMCPKeyRevokeResponse>(`/ai/mcp-keys/${encodeURIComponent(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}
