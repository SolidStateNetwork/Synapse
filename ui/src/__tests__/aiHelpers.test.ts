import test from "node:test";
import assert from "node:assert/strict";
import {
  AI_MAX_COST_DIGITS,
  AI_SLUG_PATTERN,
  EMPTY_BUDGET_FORM,
  EMPTY_CHAT_FORM,
  EMPTY_CONVERSATION_FORM,
  EMPTY_MCP_KEY_FORM,
  EMPTY_PROVIDER_FORM,
  aiErrorClassKey,
  aiProviderKindLabelKey,
  aiRoleBadgeClass,
  aiRoleLabelKey,
  budgetToForm,
  buildBudgetPutPayload,
  buildChatPayload,
  buildConversationCreatePayload,
  buildMCPKeyCreatePayload,
  buildProviderPutPayload,
  canSubmitAIChat,
  defaultBaseUrlFromStatus,
  formatCostUSD,
  formatTokens,
  hasEnabledAIProvider,
  isValidAISlug,
  isValidProviderBaseUrl,
  mcpKeyBadgeClass,
  mcpKeyState,
  mcpKeyStateLabelKey,
  normalizeMCPScopes,
  providerToForm,
  summarizeToolCallChip,
  toggleMCPScope,
} from "../aiHelpers.ts";

test("slug pattern compiles with /v and validates canonical identifiers", () => {
  const rx = new RegExp(`^(?:${AI_SLUG_PATTERN})$`, "v");
  for (const good of ["local-openai", "global", "chat", "triage", "ab", `a${"0".repeat(47)}`]) {
    assert.equal(rx.test(good), true, good);
    assert.equal(isValidAISlug(good), true, good);
  }
  for (const bad of ["", "a", "-bad", "Upper", "bad_id", "with space", `a${"0".repeat(48)}`]) {
    assert.equal(rx.test(bad), false, bad);
    assert.equal(isValidAISlug(bad), false, bad);
  }
});

test("isValidProviderBaseUrl enforces http(s), forbids credentials/SSRF literals, allows loopback", () => {
  assert.equal(isValidProviderBaseUrl("http://127.0.0.1:11434/v1"), true);
  assert.equal(isValidProviderBaseUrl("http://localhost:8080/v1"), true);
  assert.equal(isValidProviderBaseUrl("https://api.example.com/v1"), true);
  assert.equal(isValidProviderBaseUrl("https://api.example.com:8443"), true);

  for (const bad of [
    "",
    "   ",
    "ftp://api.example.com/v1",
    "https://user:pass@api.example.com/v1",
    "http://0.0.0.0:11434/v1",
    "http://169.254.169.254/latest/meta-data",
    "http://255.255.255.255/v1",
    "http://[fe80::1]/v1",
    "http://[::1%lo]/v1",
    "https://api.example.com/has space",
    "https://api.example.com/\nfoo",
    "https://api.example.com:99999/v1",
    "not a url",
  ]) {
    assert.equal(isValidProviderBaseUrl(bad), false, bad);
  }
});

test("defaultBaseUrlFromStatus and providerToForm never prefill API keys", () => {
  assert.equal(
    defaultBaseUrlFromStatus({
      id: "local-openai",
      kind: "openai_compat",
      base_url_host: "127.0.0.1:11434",
      model: "llama-test",
      priority: 1,
      enabled: true,
      api_key_configured: true,
      updated_at: "2026-12-19T00:00:00Z",
    }),
    "http://127.0.0.1:11434/v1"
  );
  assert.equal(
    defaultBaseUrlFromStatus({
      id: "local-host",
      kind: "openai_compat",
      base_url_host: "localhost:8080",
      model: "m",
      priority: 1,
      enabled: true,
      api_key_configured: false,
      updated_at: "2026-12-19T00:00:00Z",
    }),
    "http://localhost:8080/v1"
  );
  assert.equal(
    defaultBaseUrlFromStatus({
      id: "local-v6",
      kind: "anthropic",
      base_url_host: "[::1]:9000",
      model: "claude",
      priority: 2,
      enabled: true,
      api_key_configured: false,
      updated_at: "2026-12-19T00:00:00Z",
    }),
    "http://[::1]:9000"
  );
  assert.equal(
    defaultBaseUrlFromStatus({
      id: "cloud-ant",
      kind: "anthropic",
      base_url_host: "api.example.com",
      model: "claude",
      priority: 3,
      enabled: true,
      api_key_configured: true,
      updated_at: "2026-12-19T00:00:00Z",
    }),
    "https://api.example.com"
  );

  const form = providerToForm({
    id: "cloud-oai",
    kind: "openai_compat",
    base_url_host: "api.example.com",
    model: "gpt-test",
    priority: 5,
    enabled: false,
    api_key_configured: true,
    updated_at: "2026-12-19T00:00:00Z",
  });
  assert.equal(form.apiKey, "");
  assert.equal(form.clearApiKey, false);
  assert.equal(form.baseUrl, "https://api.example.com/v1");
  assert.equal(form.priority, "5");
  assert.equal(form.enabled, false);
});

test("buildProviderPutPayload preserves blank keys on edit and honors clear_api_key", () => {
  const createRes = buildProviderPutPayload(
    {
      ...EMPTY_PROVIDER_FORM,
      id: "local-openai",
      kind: "openai_compat",
      baseUrl: "http://127.0.0.1:11434/v1",
      model: "llama-test",
      apiKey: "tok-fixture-value",
      priority: "1",
      enabled: true,
      timeoutMs: "15000",
      maxRetries: "1",
      inputCostPerMillion: "1.5",
      outputCostPerMillion: "3.0",
    },
    "create"
  );
  assert.equal(createRes.ok, true);
  if (createRes.ok) {
    assert.equal(createRes.id, "local-openai");
    assert.equal(createRes.payload.api_key, "tok-fixture-value");
    assert.equal(createRes.payload.clear_api_key, undefined);
    assert.equal(createRes.payload.timeout_ms, 15000);
    assert.equal(createRes.payload.max_retries, 1);
    assert.equal(createRes.payload.input_cost_per_million_usd, 1.5);
    assert.equal(createRes.payload.output_cost_per_million_usd, 3);
  }

  // Edit with blank key and clearApiKey=false omits both api_key and clear_api_key.
  const preserveRes = buildProviderPutPayload(
    {
      ...EMPTY_PROVIDER_FORM,
      id: "local-openai",
      kind: "openai_compat",
      baseUrl: "http://127.0.0.1:11434/v1",
      model: "llama-updated",
      apiKey: "   ",
      clearApiKey: false,
      priority: "2",
      enabled: true,
      timeoutMs: "",
      maxRetries: "",
      inputCostPerMillion: "",
      outputCostPerMillion: "",
    },
    "edit",
    "local-openai"
  );
  assert.equal(preserveRes.ok, true);
  if (preserveRes.ok) {
    assert.equal("api_key" in preserveRes.payload, false);
    assert.equal("clear_api_key" in preserveRes.payload, false);
    assert.equal("timeout_ms" in preserveRes.payload, false);
    assert.equal("max_retries" in preserveRes.payload, false);
  }

  // Edit with clearApiKey=true sends clear_api_key: true and never sends api_key.
  const clearRes = buildProviderPutPayload(
    {
      ...EMPTY_PROVIDER_FORM,
      id: "local-openai",
      kind: "anthropic",
      baseUrl: "https://api.example.com",
      model: "claude-test",
      apiKey: "should-ignore",
      clearApiKey: true,
      priority: "0",
      enabled: false,
    },
    "edit",
    "local-openai"
  );
  assert.equal(clearRes.ok, true);
  if (clearRes.ok) {
    assert.equal(clearRes.payload.clear_api_key, true);
    assert.equal("api_key" in clearRes.payload, false);
  }

  // Invalid branches.
  const baseValid = {
    ...EMPTY_PROVIDER_FORM,
    id: "good-id",
    baseUrl: "https://api.example.com/v1",
    model: "m1",
    priority: "1",
  };
  assert.equal(buildProviderPutPayload({ ...baseValid, id: "BAD" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, baseUrl: "ftp://bad" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, model: "  " }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, model: "x".repeat(129) }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, apiKey: "has space" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, priority: "-1" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, priority: "10001" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, priority: "abc" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, timeoutMs: "500" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, timeoutMs: "70000" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, maxRetries: "3" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, inputCostPerMillion: "-1" }, "create").ok, false);
  assert.equal(buildProviderPutPayload({ ...baseValid, outputCostPerMillion: "NaN" }, "create").ok, false);
});

test("budgetToForm and buildBudgetPutPayload validate non-negative finite dimensions (0 = unlimited)", () => {
  const form = budgetToForm({
    scope: "global",
    max_tokens_daily: 500000,
    max_cost_usd_daily: 25,
    max_requests_per_min: 120,
    enabled: true,
    updated_at: "2026-12-19T00:00:00Z",
  });
  const okRes = buildBudgetPutPayload(form);
  assert.equal(okRes.ok, true);
  if (okRes.ok) {
    assert.equal(okRes.scope, "global");
    assert.deepEqual(okRes.payload, {
      scope: "global",
      max_tokens_daily: 500000,
      max_cost_usd_daily: 25,
      max_requests_per_min: 120,
      enabled: true,
    });
  }

  const zeroRes = buildBudgetPutPayload({
    ...EMPTY_BUDGET_FORM,
    scope: "chat",
    maxTokensDaily: "",
    maxCostUsdDaily: "",
    maxRequestsPerMin: "",
    enabled: false,
  });
  assert.equal(zeroRes.ok, true);
  if (zeroRes.ok) {
    assert.equal(zeroRes.payload.max_tokens_daily, 0);
    assert.equal(zeroRes.payload.max_cost_usd_daily, 0);
    assert.equal(zeroRes.payload.max_requests_per_min, 0);
  }

  assert.equal(buildBudgetPutPayload({ ...EMPTY_BUDGET_FORM, scope: "INVALID" }).ok, false);
  assert.equal(buildBudgetPutPayload({ ...EMPTY_BUDGET_FORM, scope: "chat", maxTokensDaily: "-5" }).ok, false);
  assert.equal(buildBudgetPutPayload({ ...EMPTY_BUDGET_FORM, scope: "chat", maxTokensDaily: "1.5" }).ok, false);
  assert.equal(buildBudgetPutPayload({ ...EMPTY_BUDGET_FORM, scope: "chat", maxCostUsdDaily: "-0.1" }).ok, false);
  assert.equal(buildBudgetPutPayload({ ...EMPTY_BUDGET_FORM, scope: "chat", maxCostUsdDaily: "Infinity" }).ok, false);
  assert.equal(buildBudgetPutPayload({ ...EMPTY_BUDGET_FORM, scope: "chat", maxRequestsPerMin: "-1" }).ok, false);
});

test("buildConversationCreatePayload and buildChatPayload omit empty optional fields", () => {
  const convOk = buildConversationCreatePayload({
    ...EMPTY_CONVERSATION_FORM,
    title: "  Fleet Review  ",
    projectId: "edge-lab",
  });
  assert.equal(convOk.ok, true);
  if (convOk.ok) {
    assert.deepEqual(convOk.payload, { title: "Fleet Review", project_id: "edge-lab" });
  }
  const convNoProj = buildConversationCreatePayload({ title: "Quick Chat", projectId: "  " });
  assert.equal(convNoProj.ok, true);
  if (convNoProj.ok) {
    assert.deepEqual(convNoProj.payload, { title: "Quick Chat" });
  }
  assert.equal(buildConversationCreatePayload({ title: "  ", projectId: "" }).ok, false);
  assert.equal(buildConversationCreatePayload({ title: "x".repeat(121), projectId: "" }).ok, false);
  assert.equal(buildConversationCreatePayload({ title: "ok", projectId: "x".repeat(129) }).ok, false);
  assert.equal(buildConversationCreatePayload({ title: "ok", projectId: "bad\nproj" }).ok, false);

  const chatOk = buildChatPayload({
    ...EMPTY_CHAT_FORM,
    conversationId: "ops-fleet-check",
    message: "  Summarize status  ",
    systemPrompt: "Be concise",
    maxTokens: "512",
    temperature: "0.2",
  });
  assert.equal(chatOk.ok, true);
  if (chatOk.ok) {
    assert.deepEqual(chatOk.payload, {
      conversation_id: "ops-fleet-check",
      message: "Summarize status",
      system_prompt: "Be concise",
      max_tokens: 512,
      temperature: 0.2,
    });
  }

  const chatMinimal = buildChatPayload({ ...EMPTY_CHAT_FORM, message: "Hello" });
  assert.equal(chatMinimal.ok, true);
  if (chatMinimal.ok) {
    assert.deepEqual(chatMinimal.payload, { message: "Hello" });
  }

  assert.equal(buildChatPayload({ ...EMPTY_CHAT_FORM, message: "   " }).ok, false);
  assert.equal(buildChatPayload({ ...EMPTY_CHAT_FORM, message: "hi", conversationId: "BAD" }).ok, false);
  assert.equal(buildChatPayload({ ...EMPTY_CHAT_FORM, message: "hi", maxTokens: "0" }).ok, false);
  assert.equal(buildChatPayload({ ...EMPTY_CHAT_FORM, message: "hi", maxTokens: "40000" }).ok, false);
  assert.equal(buildChatPayload({ ...EMPTY_CHAT_FORM, message: "hi", temperature: "2.5" }).ok, false);
  assert.equal(buildChatPayload({ ...EMPTY_CHAT_FORM, message: "hi", temperature: "-0.1" }).ok, false);
});

test("MCP scope helpers, payload builder, and key state classification", () => {
  assert.deepEqual(normalizeMCPScopes(["admin", "read", "read", "execute"]), ["read", "execute", "admin"]);
  assert.deepEqual(toggleMCPScope(["read"], "execute"), ["read", "execute"]);
  assert.deepEqual(toggleMCPScope(["read", "execute"], "read"), ["execute"]);

  const fixedNow = Date.parse("2026-12-19T10:00:00Z");
  const okKey = buildMCPKeyCreatePayload(
    {
      ...EMPTY_MCP_KEY_FORM,
      label: "ops-ci-reader",
      scopes: ["execute", "read"],
      expiresAt: "2027-01-01T00:00:00Z",
    },
    fixedNow
  );
  assert.equal(okKey.ok, true);
  if (okKey.ok) {
    assert.deepEqual(okKey.payload, {
      label: "ops-ci-reader",
      scopes: ["read", "execute"],
      expires_at: "2027-01-01T00:00:00Z",
    });
  }
  const okNoExp = buildMCPKeyCreatePayload({ label: "no-exp", scopes: ["read"], expiresAt: "" }, fixedNow);
  assert.equal(okNoExp.ok, true);
  if (okNoExp.ok) {
    assert.equal("expires_at" in okNoExp.payload, false);
  }

  assert.equal(buildMCPKeyCreatePayload({ label: "  ", scopes: ["read"], expiresAt: "" }, fixedNow).ok, false);
  assert.equal(buildMCPKeyCreatePayload({ label: "x".repeat(81), scopes: ["read"], expiresAt: "" }, fixedNow).ok, false);
  assert.equal(buildMCPKeyCreatePayload({ label: "ok", scopes: [], expiresAt: "" }, fixedNow).ok, false);
  assert.equal(buildMCPKeyCreatePayload({ label: "ok", scopes: ["read"], expiresAt: "not-a-date" }, fixedNow).ok, false);
  assert.equal(
    buildMCPKeyCreatePayload({ label: "ok", scopes: ["read"], expiresAt: "2026-12-19T09:00:00Z" }, fixedNow).ok,
    false
  );

  const baseMeta = {
    id: "mcpk-1",
    label: "k",
    scopes: ["read" as const],
    created_by: "user:admin",
    created_at: "2026-12-19T00:00:00Z",
  };
  assert.equal(mcpKeyState(baseMeta, fixedNow), "active");
  assert.equal(mcpKeyState({ ...baseMeta, revoked_at: "2026-12-19T01:00:00Z" }, fixedNow), "revoked");
  assert.equal(mcpKeyState({ ...baseMeta, expires_at: "2026-12-19T09:00:00Z" }, fixedNow), "expired");
  assert.equal(mcpKeyState({ ...baseMeta, expires_at: "2027-01-01T00:00:00Z" }, fixedNow), "active");
  assert.equal(mcpKeyBadgeClass("active"), "syn-badge syn-badge-ok");
  assert.equal(mcpKeyBadgeClass("expired"), "syn-badge syn-badge-warn");
  assert.equal(mcpKeyBadgeClass("revoked"), "syn-badge syn-badge-err");
  assert.equal(mcpKeyStateLabelKey("active"), "ai.mcp_state_active");
  assert.equal(mcpKeyStateLabelKey("expired"), "ai.mcp_state_expired");
  assert.equal(mcpKeyStateLabelKey("revoked"), "ai.mcp_state_revoked");
});

test("chat availability, locale formatters, labels, badges, and tool-call chips", () => {
  const enabledProv = {
    id: "p1",
    kind: "openai_compat" as const,
    base_url_host: "127.0.0.1:11434",
    model: "m",
    priority: 1,
    enabled: true,
    api_key_configured: true,
    updated_at: "2026-12-19T00:00:00Z",
  };
  assert.equal(hasEnabledAIProvider([]), false);
  assert.equal(hasEnabledAIProvider([{ ...enabledProv, enabled: false }]), false);
  assert.equal(hasEnabledAIProvider([enabledProv]), true);
  assert.equal(canSubmitAIChat(false, [enabledProv], false), false);
  assert.equal(canSubmitAIChat(true, [], false), false);
  assert.equal(canSubmitAIChat(true, [enabledProv], true), false);
  assert.equal(canSubmitAIChat(true, [enabledProv], false), true);

  assert.equal(formatTokens(12345, "en"), "12,345");
  assert.ok(formatTokens(12345, "de").includes("12") && formatTokens(12345, "de").includes("345"));
  assert.equal(formatTokens(-3, "en"), "0");

  assert.equal(AI_MAX_COST_DIGITS, 6);
  const subCentEn = formatCostUSD(0.00045, "en");
  assert.ok(subCentEn.includes("0.00045"), subCentEn);
  const normalEn = formatCostUSD(1.25, "en");
  assert.ok(normalEn.includes("1.25"), normalEn);
  const zeroDe = formatCostUSD(Number.NaN, "de");
  assert.ok(zeroDe.includes("0,00"), zeroDe);

  assert.equal(aiRoleBadgeClass("assistant"), "syn-badge syn-badge-ok");
  assert.equal(aiRoleBadgeClass("user"), "syn-badge");
  assert.equal(aiRoleBadgeClass("tool"), "syn-badge syn-badge-warn");
  assert.equal(aiRoleBadgeClass("system"), "syn-badge syn-badge-muted");

  assert.equal(aiRoleLabelKey("user"), "ai.chat_role_user");
  assert.equal(aiRoleLabelKey("assistant"), "ai.chat_role_assistant");
  assert.equal(aiRoleLabelKey("system"), "ai.chat_role_system");
  assert.equal(aiRoleLabelKey("tool"), "ai.chat_role_tool");

  assert.equal(aiProviderKindLabelKey("anthropic"), "ai.kind_anthropic");
  assert.equal(aiProviderKindLabelKey("openai_compat"), "ai.kind_openai_compat");

  for (const cls of [
    "invalid_target",
    "blocked_address",
    "auth_error",
    "rate_limited",
    "timeout",
    "upstream_error",
    "bad_response",
    "module_unavailable",
    "unknown_x",
  ]) {
    assert.ok(aiErrorClassKey(cls).startsWith("ai.err_class_"));
  }

  assert.equal(
    summarizeToolCallChip({ id: "c1", name: "synapse_get_project_state", arguments: '{"project_id":"edge-lab"}' }),
    'synapse_get_project_state({"project_id":"edge-lab"})'
  );
  const longChip = summarizeToolCallChip({ id: "c2", name: "node_deep_search", arguments: "a".repeat(200) });
  assert.ok(longChip.endsWith("…)"), longChip);
  assert.equal(summarizeToolCallChip({ id: "c3", name: "ping", arguments: "" }), "ping()");
});
