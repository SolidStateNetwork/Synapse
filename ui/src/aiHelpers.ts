// Pure validation, payload-building, RBAC/state, and locale-formatting helpers for the embedded AI tab (ADR-009, ADR-030).
import type {
  AIBudget,
  AIBudgetPutRequest,
  AIChatRequest,
  AIConversationCreateRequest,
  AIMCPKeyCreateRequest,
  AIMCPKeyMetadata,
  AIMCPScope,
  AIProviderKind,
  AIProviderPutRequest,
  AIProviderStatus,
  AIToolCall,
} from "./aiApi.ts";
import type { TranslationKey } from "./i18n/en.ts";
import type { SupportedLocale } from "./i18n/runtime.ts";

export const AI_SLUG_PATTERN = "[a-z0-9][a-z0-9\\-]{1,47}";
export const AI_MAX_COST_DIGITS = 6;
export const AI_PROVIDER_KINDS: readonly AIProviderKind[] = ["openai_compat", "anthropic"];
export const AI_MCP_SCOPES: readonly AIMCPScope[] = ["read", "execute", "admin"];

const SLUG_RE = /^[a-z0-9][a-z0-9-]{1,47}$/;
const INT_RE = /^\d+$/;
const FLOAT_RE = /^\d+(?:\.\d+)?$/;
const RFC3339_UTC_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;
const CONTROL_RE = /[\u0000-\u001f\u007f]/;
const LOOPBACK_HOST_RE = /^(?:127\.0\.0\.1|localhost|\[::1\]|::1)(?::\d{1,5})?$/i;

export interface AIProviderFormState {
  id: string;
  kind: AIProviderKind;
  baseUrl: string;
  model: string;
  apiKey: string;
  clearApiKey: boolean;
  priority: string;
  enabled: boolean;
  timeoutMs: string;
  maxRetries: string;
  inputCostPerMillion: string;
  outputCostPerMillion: string;
}

export const EMPTY_PROVIDER_FORM: AIProviderFormState = {
  id: "",
  kind: "openai_compat",
  baseUrl: "",
  model: "",
  apiKey: "",
  clearApiKey: false,
  priority: "1",
  enabled: true,
  timeoutMs: "15000",
  maxRetries: "1",
  inputCostPerMillion: "",
  outputCostPerMillion: "",
};

export interface AIBudgetFormState {
  scope: string;
  maxTokensDaily: string;
  maxCostUsdDaily: string;
  maxRequestsPerMin: string;
  enabled: boolean;
}

export const EMPTY_BUDGET_FORM: AIBudgetFormState = {
  scope: "global",
  maxTokensDaily: "0",
  maxCostUsdDaily: "0",
  maxRequestsPerMin: "0",
  enabled: true,
};

export interface AIConversationFormState {
  title: string;
  projectId: string;
}

export const EMPTY_CONVERSATION_FORM: AIConversationFormState = {
  title: "",
  projectId: "",
};

export interface AIChatFormState {
  conversationId: string;
  projectId: string;
  systemPrompt: string;
  message: string;
  maxTokens: string;
  temperature: string;
}

export const EMPTY_CHAT_FORM: AIChatFormState = {
  conversationId: "",
  projectId: "",
  systemPrompt: "",
  message: "",
  maxTokens: "",
  temperature: "",
};

export interface AIMCPKeyFormState {
  label: string;
  scopes: AIMCPScope[];
  expiresAt: string;
}

export const EMPTY_MCP_KEY_FORM: AIMCPKeyFormState = {
  label: "",
  scopes: ["read"],
  expiresAt: "",
};

export type BuildResult<T> = ({ ok: true } & T) | { ok: false; errorKey: TranslationKey };

export function isValidAISlug(raw: string): boolean {
  return SLUG_RE.test(raw.trim());
}

function isBlockedHostLiteral(hostname: string): boolean {
  const lower = hostname.toLowerCase().replace(/^\[|\]$/g, "");
  if (lower.includes("%")) return true;
  if (lower === "0.0.0.0" || lower === "::" || lower === "255.255.255.255") return true;
  if (lower.startsWith("169.254.") || lower.startsWith("::ffff:169.254.")) return true;
  if (lower.startsWith("fe80:")) return true;
  return false;
}

export function isValidProviderBaseUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > 2048 || CONTROL_RE.test(trimmed) || /[ \t]/.test(trimmed)) {
    return false;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return false;
  if (parsed.username !== "" || parsed.password !== "" || !parsed.hostname) return false;
  if (parsed.port) {
    const port = Number.parseInt(parsed.port, 10);
    if (!Number.isInteger(port) || port < 1 || port > 65535) return false;
  }
  return !isBlockedHostLiteral(parsed.hostname);
}

/** Reconstructs a safe editable base URL from GET host metadata (never contains credentials). */
export function defaultBaseUrlFromStatus(status: AIProviderStatus): string {
  const scheme = LOOPBACK_HOST_RE.test(status.base_url_host) ? "http" : "https";
  const suffix = status.kind === "openai_compat" ? "/v1" : "";
  return `${scheme}://${status.base_url_host}${suffix}`;
}

export function providerToForm(status: AIProviderStatus): AIProviderFormState {
  return {
    id: status.id,
    kind: status.kind,
    baseUrl: defaultBaseUrlFromStatus(status),
    model: status.model,
    apiKey: "",
    clearApiKey: false,
    priority: String(status.priority),
    enabled: status.enabled,
    timeoutMs: "15000",
    maxRetries: "1",
    inputCostPerMillion: "",
    outputCostPerMillion: "",
  };
}

function parseOptionalNonNegInt(raw: string, min: number, max: number): number | "invalid" | undefined {
  const trimmed = raw.trim();
  if (trimmed === "") return undefined;
  if (!INT_RE.test(trimmed)) return "invalid";
  const value = Number.parseInt(trimmed, 10);
  if (!Number.isInteger(value) || value < min || value > max) return "invalid";
  return value;
}

function parseOptionalNonNegFloat(raw: string): number | "invalid" | undefined {
  const trimmed = raw.trim();
  if (trimmed === "") return undefined;
  if (!FLOAT_RE.test(trimmed)) return "invalid";
  const value = Number(trimmed);
  if (!Number.isFinite(value) || value < 0) return "invalid";
  return value;
}

/**
 * Builds PUT /api/v2/ai/providers/<id> payload.
 * On edit, leaving apiKey blank with clearApiKey=false omits both keys so Vault preserves the secret.
 */
export function buildProviderPutPayload(
  form: AIProviderFormState,
  mode: "create" | "edit",
  editingId?: string
): BuildResult<{ id: string; payload: AIProviderPutRequest }> {
  const id = (mode === "edit" && editingId ? editingId : form.id).trim();
  if (!isValidAISlug(id)) return { ok: false, errorKey: "ai.provider_err_id" };
  if (!isValidProviderBaseUrl(form.baseUrl)) return { ok: false, errorKey: "ai.provider_err_base_url" };
  const model = form.model.trim();
  if (!model || model.length > 128 || CONTROL_RE.test(model)) {
    return { ok: false, errorKey: "ai.provider_err_model" };
  }
  const apiKey = form.apiKey.trim();
  if (!form.clearApiKey && (CONTROL_RE.test(apiKey) || /[ \t]/.test(apiKey))) {
    return { ok: false, errorKey: "ai.provider_err_api_key" };
  }
  const priority = parseOptionalNonNegInt(form.priority, 0, 10000);
  if (priority === "invalid" || priority === undefined) {
    return { ok: false, errorKey: "ai.provider_err_priority" };
  }
  const timeoutMs = parseOptionalNonNegInt(form.timeoutMs, 1000, 60000);
  if (timeoutMs === "invalid") return { ok: false, errorKey: "ai.provider_err_timeout" };
  const maxRetries = parseOptionalNonNegInt(form.maxRetries, 0, 2);
  if (maxRetries === "invalid") return { ok: false, errorKey: "ai.provider_err_retries" };
  const inCost = parseOptionalNonNegFloat(form.inputCostPerMillion);
  const outCost = parseOptionalNonNegFloat(form.outputCostPerMillion);
  if (inCost === "invalid" || outCost === "invalid") {
    return { ok: false, errorKey: "ai.provider_err_cost" };
  }

  const payload: AIProviderPutRequest = {
    kind: form.kind,
    base_url: form.baseUrl.trim(),
    model,
    priority,
    enabled: form.enabled,
  };
  if (form.clearApiKey) {
    payload.clear_api_key = true;
  } else if (apiKey !== "") {
    payload.api_key = apiKey;
  }
  if (timeoutMs !== undefined) payload.timeout_ms = timeoutMs;
  if (maxRetries !== undefined) payload.max_retries = maxRetries;
  if (inCost !== undefined) payload.input_cost_per_million_usd = inCost;
  if (outCost !== undefined) payload.output_cost_per_million_usd = outCost;
  return { ok: true, id, payload };
}

export function budgetToForm(budget: AIBudget): AIBudgetFormState {
  return {
    scope: budget.scope,
    maxTokensDaily: String(budget.max_tokens_daily),
    maxCostUsdDaily: String(budget.max_cost_usd_daily),
    maxRequestsPerMin: String(budget.max_requests_per_min),
    enabled: budget.enabled,
  };
}

export function buildBudgetPutPayload(
  form: AIBudgetFormState
): BuildResult<{ scope: string; payload: AIBudgetPutRequest }> {
  const scope = form.scope.trim();
  if (!isValidAISlug(scope)) return { ok: false, errorKey: "ai.budget_form_err_scope" };
  const tokens = parseOptionalNonNegInt(form.maxTokensDaily, 0, Number.MAX_SAFE_INTEGER);
  const cost = parseOptionalNonNegFloat(form.maxCostUsdDaily);
  const reqs = parseOptionalNonNegInt(form.maxRequestsPerMin, 0, 1_000_000);
  if (tokens === "invalid" || cost === "invalid" || reqs === "invalid") {
    return { ok: false, errorKey: "ai.budget_form_err_numbers" };
  }
  return {
    ok: true,
    scope,
    payload: {
      scope,
      max_tokens_daily: tokens ?? 0,
      max_cost_usd_daily: cost ?? 0,
      max_requests_per_min: reqs ?? 0,
      enabled: form.enabled,
    },
  };
}

export function buildConversationCreatePayload(
  form: AIConversationFormState
): BuildResult<{ payload: AIConversationCreateRequest }> {
  const title = form.title.trim();
  if (!title || title.length > 120 || CONTROL_RE.test(title)) {
    return { ok: false, errorKey: "ai.chat_err_invalid_title" };
  }
  const projectId = form.projectId.trim();
  if (projectId.length > 128 || CONTROL_RE.test(projectId)) {
    return { ok: false, errorKey: "ai.chat_err_invalid_project" };
  }
  const payload: AIConversationCreateRequest = { title };
  if (projectId) payload.project_id = projectId;
  return { ok: true, payload };
}

export function buildChatPayload(form: AIChatFormState): BuildResult<{ payload: AIChatRequest }> {
  const message = form.message.trim();
  if (!message) return { ok: false, errorKey: "ai.chat_err_empty_message" };
  const convId = form.conversationId.trim();
  if (convId && !isValidAISlug(convId)) return { ok: false, errorKey: "ai.chat_err_invalid_slug" };
  const maxTokens = parseOptionalNonNegInt(form.maxTokens, 1, 32768);
  if (maxTokens === "invalid") return { ok: false, errorKey: "ai.chat_err_invalid_max_tokens" };
  const temp = parseOptionalNonNegFloat(form.temperature);
  if (temp === "invalid" || (temp !== undefined && temp > 2)) {
    return { ok: false, errorKey: "ai.chat_err_invalid_temperature" };
  }
  const payload: AIChatRequest = { message };
  if (convId) payload.conversation_id = convId;
  const projectId = form.projectId.trim();
  if (projectId) payload.project_id = projectId;
  const sys = form.systemPrompt.trim();
  if (sys) payload.system_prompt = sys;
  if (maxTokens !== undefined) payload.max_tokens = maxTokens;
  if (temp !== undefined) payload.temperature = temp;
  return { ok: true, payload };
}

export function normalizeMCPScopes(scopes: readonly AIMCPScope[]): AIMCPScope[] {
  const set = new Set(scopes);
  return AI_MCP_SCOPES.filter((sc) => set.has(sc));
}

export function toggleMCPScope(current: readonly AIMCPScope[], target: AIMCPScope): AIMCPScope[] {
  const set = new Set(current);
  if (set.has(target)) set.delete(target);
  else set.add(target);
  return normalizeMCPScopes([...set]);
}

export function buildMCPKeyCreatePayload(
  form: AIMCPKeyFormState,
  nowMs = Date.now()
): BuildResult<{ payload: AIMCPKeyCreateRequest }> {
  const label = form.label.trim();
  if (!label || label.length > 80 || CONTROL_RE.test(label)) {
    return { ok: false, errorKey: "ai.mcp_form_err_label" };
  }
  const scopes = normalizeMCPScopes(form.scopes);
  if (scopes.length === 0) return { ok: false, errorKey: "ai.mcp_form_err_scopes" };
  const rawExp = form.expiresAt.trim();
  if (rawExp) {
    if (!RFC3339_UTC_RE.test(rawExp)) return { ok: false, errorKey: "ai.mcp_form_err_expires" };
    const parsed = Date.parse(rawExp);
    if (!Number.isFinite(parsed) || parsed <= nowMs) {
      return { ok: false, errorKey: "ai.mcp_form_err_expires" };
    }
    return { ok: true, payload: { label, scopes, expires_at: rawExp } };
  }
  return { ok: true, payload: { label, scopes } };
}

export type AIMCPKeyState = "active" | "revoked" | "expired";

export function mcpKeyState(key: AIMCPKeyMetadata, nowMs = Date.now()): AIMCPKeyState {
  if (key.revoked_at) return "revoked";
  if (key.expires_at) {
    const exp = Date.parse(key.expires_at);
    if (Number.isFinite(exp) && exp <= nowMs) return "expired";
  }
  return "active";
}

export function mcpKeyBadgeClass(state: AIMCPKeyState): string {
  if (state === "active") return "syn-badge syn-badge-ok";
  if (state === "expired") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-err";
}

export function mcpKeyStateLabelKey(state: AIMCPKeyState): TranslationKey {
  if (state === "active") return "ai.mcp_state_active";
  if (state === "expired") return "ai.mcp_state_expired";
  return "ai.mcp_state_revoked";
}

export function hasEnabledAIProvider(providers: readonly AIProviderStatus[]): boolean {
  return providers.some((p) => p.enabled);
}

export function canSubmitAIChat(
  moduleAvailable: boolean,
  providers: readonly AIProviderStatus[],
  busy: boolean
): boolean {
  return moduleAvailable && hasEnabledAIProvider(providers) && !busy;
}

export function formatTokens(tokens: number, locale: SupportedLocale): string {
  const safe = Number.isFinite(tokens) && tokens > 0 ? Math.trunc(tokens) : 0;
  return new Intl.NumberFormat(locale === "de" ? "de-DE" : "en-US").format(safe);
}

export function formatCostUSD(usd: number, locale: SupportedLocale): string {
  const safe = Number.isFinite(usd) && usd > 0 ? usd : 0;
  const subCent = safe > 0 && safe < 0.01;
  return new Intl.NumberFormat(locale === "de" ? "de-DE" : "en-US", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: subCent ? 4 : 2,
    maximumFractionDigits: subCent ? AI_MAX_COST_DIGITS : 4,
  }).format(safe);
}

export function aiRoleBadgeClass(role: string): string {
  if (role === "assistant") return "syn-badge syn-badge-ok";
  if (role === "tool") return "syn-badge syn-badge-warn";
  if (role === "system") return "syn-badge syn-badge-muted";
  return "syn-badge";
}

export function aiRoleLabelKey(role: string): TranslationKey {
  if (role === "assistant") return "ai.chat_role_assistant";
  if (role === "system") return "ai.chat_role_system";
  if (role === "tool") return "ai.chat_role_tool";
  return "ai.chat_role_user";
}

export function aiProviderKindLabelKey(kind: AIProviderKind): TranslationKey {
  return kind === "anthropic" ? "ai.kind_anthropic" : "ai.kind_openai_compat";
}

export function aiErrorClassKey(errorClass: string | undefined): TranslationKey {
  switch (errorClass) {
    case "invalid_target":
      return "ai.err_class_invalid_target";
    case "blocked_address":
      return "ai.err_class_blocked_address";
    case "auth_error":
      return "ai.err_class_auth_error";
    case "rate_limited":
      return "ai.err_class_rate_limited";
    case "timeout":
      return "ai.err_class_timeout";
    case "upstream_error":
      return "ai.err_class_upstream_error";
    case "bad_response":
      return "ai.err_class_bad_response";
    case "module_unavailable":
      return "ai.err_class_module_unavailable";
    default:
      return "ai.err_class_other";
  }
}

export function summarizeToolCallChip(call: AIToolCall, maxArgs = 72): string {
  const cleanArgs = call.arguments.replace(/\s+/g, " ").trim();
  if (!cleanArgs) return `${call.name}()`;
  const clipped = cleanArgs.length > maxArgs ? `${cleanArgs.slice(0, maxArgs - 1)}…` : cleanArgs;
  return `${call.name}(${clipped})`;
}
