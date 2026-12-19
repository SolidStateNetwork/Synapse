import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  type AIBudget, type AIBudgetPutRequest, type AIChatRequest, type AIConversation,
  type AIConversationCreateRequest, type AICreatedMCPKey, type AIMCPKeyCreateRequest,
  type AIMCPKeyMetadata, type AIMessage, type AIProviderPutRequest, type AIProviderStatus,
  type AIUsageRecord, createAIConversation, createAIMCPKey, deleteAIBudget,
  deleteAIConversation, deleteAIProvider, listAIBudgets, listAIConversations,
  listAIMCPKeys, listAIMessages, listAIUsage, putAIBudget, putAIProvider,
  revokeAIMCPKey, sendAIChat,
} from "../aiApi";
import {
  EMPTY_BUDGET_FORM, EMPTY_PROVIDER_FORM, type AIBudgetFormState, aiErrorClassKey,
  aiProviderKindLabelKey, budgetToForm, formatCostUSD, formatTokens, mcpKeyBadgeClass,
  mcpKeyState, mcpKeyStateLabelKey, providerToForm,
} from "../aiHelpers";
import type { ProjectRecord } from "../api";
import { useI18n } from "../i18n";
import { restoreFormFocus } from "../viewHelpers";
import { AIChatSection } from "./AIChatSection";
import { AIBudgetForm, AIMCPKeyCreateForm, AIProviderForm } from "./AIForms";
import { ConfirmModal } from "./ConfirmModal";

type PendingAIDelete =
  | { kind: "conversation"; conv: AIConversation }
  | { kind: "provider"; provider: AIProviderStatus }
  | { kind: "budget"; budget: AIBudget }
  | { kind: "mcp-key"; key: AIMCPKeyMetadata }
  | null;

export interface AIPanelProps {
  providers: AIProviderStatus[];
  projects: ProjectRecord[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function AIPanel({
  providers, projects, moduleAvailable, isAdmin, csrfToken, onReload, onError,
}: AIPanelProps): React.ReactElement {
  const { t, locale, formatDateTime, formatNumber } = useI18n();
  const [conversations, setConversations] = useState<AIConversation[]>([]);
  const [selectedConvId, setSelectedConvId] = useState("");
  const [messages, setMessages] = useState<AIMessage[]>([]);
  const [loadingMessages, setLoadingMessages] = useState(false);
  const [budgets, setBudgets] = useState<AIBudget[]>([]);
  const [usage, setUsage] = useState<AIUsageRecord[]>([]);
  const [mcpKeys, setMcpKeys] = useState<AIMCPKeyMetadata[]>([]);
  const [revealedMcpKey, setRevealedMcpKey] = useState<AICreatedMCPKey | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [reloading, setReloading] = useState(false);
  const [creatingConv, setCreatingConv] = useState(false);
  const [sendingChat, setSendingChat] = useState(false);
  const [savingProvider, setSavingProvider] = useState(false);
  const [savingBudget, setSavingBudget] = useState(false);
  const [creatingKey, setCreatingKey] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [editingProvider, setEditingProvider] = useState<AIProviderStatus | null>(null);
  const [budgetForm, setBudgetForm] = useState<AIBudgetFormState>(EMPTY_BUDGET_FORM);
  const [pendingDelete, setPendingDelete] = useState<PendingAIDelete>(null);
  const [softChatError, setSoftChatError] = useState<string | null>(null);
  const editOpener = useRef<HTMLButtonElement | null>(null);
  const editingId = editingProvider?.id ?? null;

  useEffect(() => {
    setLocalModuleAvailable(moduleAvailable);
  }, [moduleAvailable]);

  useEffect(() => {
    if (editingId === null && editOpener.current) {
      restoreFormFocus(editOpener.current);
      editOpener.current = null;
    }
  }, [editingId]);

  useEffect(() => () => {
    setRevealedMcpKey(null);
  }, []);

  const loadPanelData = useCallback(async () => {
    // CRITICAL RBAC: /api/v2/ai/mcp-keys returns 403 for operators — never fetch when !isAdmin.
    const [convRes, budgetRes, usageRes, keysRes] = await Promise.allSettled([
      listAIConversations({ limit: 50 }),
      listAIBudgets(),
      listAIUsage({ limit: 50 }),
      isAdmin ? listAIMCPKeys() : Promise.resolve(null),
    ]);
    if (convRes.status === "fulfilled") {
      const list = convRes.value.conversations || [];
      setConversations(list);
      setLocalModuleAvailable(Boolean(convRes.value.module_available));
      setSelectedConvId((prev) => (prev && list.some((c) => c.id === prev) ? prev : (list[0]?.id ?? "")));
    } else {
      onError(convRes.reason);
    }
    if (budgetRes.status === "fulfilled") setBudgets(budgetRes.value.budgets || []);
    else onError(budgetRes.reason);
    if (usageRes.status === "fulfilled") setUsage(usageRes.value.usage || []);
    else onError(usageRes.reason);
    if (keysRes.status === "fulfilled" && keysRes.value) setMcpKeys(keysRes.value.keys || []);
    else if (keysRes.status === "rejected") onError(keysRes.reason);
  }, [isAdmin, onError]);

  useEffect(() => {
    void loadPanelData();
  }, [loadPanelData]);

  useEffect(() => {
    if (!selectedConvId) {
      setMessages([]);
      return;
    }
    let cancelled = false;
    setLoadingMessages(true);
    void listAIMessages(selectedConvId, { limit: 100 })
      .then((res) => {
        if (!cancelled) setMessages(res.messages || []);
      })
      .catch((err) => {
        if (!cancelled) onError(err);
      })
      .finally(() => {
        if (!cancelled) setLoadingMessages(false);
      });
    return () => {
      cancelled = true;
    };
  }, [selectedConvId, onError]);

  const editInitial = useMemo(
    () => (editingProvider ? providerToForm(editingProvider) : EMPTY_PROVIDER_FORM),
    [editingProvider]
  );

  async function refreshAll(): Promise<void> {
    setReloading(true);
    onError(null);
    setSoftChatError(null);
    try {
      await onReload();
      await loadPanelData();
    } finally {
      setReloading(false);
    }
  }

  async function handleCreateConversation(payload: AIConversationCreateRequest): Promise<boolean> {
    setCreatingConv(true);
    onError(null);
    try {
      const res = await createAIConversation(payload, { csrfToken });
      await loadPanelData();
      setSelectedConvId(res.conversation.id);
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setCreatingConv(false);
    }
  }

  async function handleSendChat(payload: AIChatRequest): Promise<boolean> {
    setSendingChat(true);
    onError(null);
    setSoftChatError(null);
    try {
      const res = await sendAIChat(payload, { csrfToken });
      const targetConvId = res.result.conversation_id;
      await loadPanelData();
      if (targetConvId) {
        setSelectedConvId(targetConvId);
        const msgRes = await listAIMessages(targetConvId, { limit: 100 });
        setMessages(msgRes.messages || []);
      }
      if (!res.ok) {
        setSoftChatError(t(aiErrorClassKey(res.result.error_class)));
        return false;
      }
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSendingChat(false);
    }
  }

  async function handleSaveProvider(id: string, payload: AIProviderPutRequest): Promise<boolean> {
    setSavingProvider(true);
    onError(null);
    try {
      await putAIProvider(id, payload, { csrfToken });
      setEditingProvider(null);
      await onReload();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingProvider(false);
    }
  }

  async function handleSaveBudget(scope: string, payload: AIBudgetPutRequest): Promise<boolean> {
    setSavingBudget(true);
    onError(null);
    try {
      await putAIBudget(scope, payload, { csrfToken });
      await loadPanelData();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingBudget(false);
    }
  }

  async function handleCreateMCPKey(payload: AIMCPKeyCreateRequest): Promise<boolean> {
    if (!isAdmin) return false;
    setCreatingKey(true);
    setCopiedKey(false);
    onError(null);
    try {
      const res = await createAIMCPKey(payload, { csrfToken });
      setRevealedMcpKey(res.key);
      await loadPanelData();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setCreatingKey(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pendingDelete) return;
    setDeleting(true);
    onError(null);
    const target = pendingDelete;
    try {
      if (target.kind === "conversation") {
        await deleteAIConversation(target.conv.id, { csrfToken });
        if (selectedConvId === target.conv.id) setSelectedConvId("");
      } else if (target.kind === "provider") {
        await deleteAIProvider(target.provider.id, { csrfToken });
        if (editingProvider?.id === target.provider.id) {
          editOpener.current = null;
          setEditingProvider(null);
        }
        await onReload();
      } else if (target.kind === "budget") {
        await deleteAIBudget(target.budget.scope, { csrfToken });
      } else {
        await revokeAIMCPKey(target.key.id, { csrfToken });
      }
      setPendingDelete(null);
      await loadPanelData();
    } catch (err) {
      setPendingDelete(null);
      onError(err);
    } finally {
      setDeleting(false);
    }
  }

  async function handleCopyKey(): Promise<void> {
    if (!revealedMcpKey?.plaintext_key) return;
    try {
      await navigator.clipboard.writeText(revealedMcpKey.plaintext_key);
      setCopiedKey(true);
    } catch {
      setCopiedKey(false);
    }
  }

  const confirmProps = useMemo(() => {
    if (!pendingDelete) return { title: "", description: "", confirmLabel: "" };
    if (pendingDelete.kind === "conversation") {
      return {
        title: t("ai.confirm_delete_conv_title"),
        description: t("ai.confirm_delete_conv_body", { title: pendingDelete.conv.title, id: pendingDelete.conv.id }),
        confirmLabel: t("ai.confirm_delete_conv_accept"),
      };
    }
    if (pendingDelete.kind === "provider") {
      return {
        title: t("ai.confirm_delete_provider_title"),
        description: t("ai.confirm_delete_provider_body", { id: pendingDelete.provider.id, model: pendingDelete.provider.model }),
        confirmLabel: t("ai.confirm_delete_provider_accept"),
      };
    }
    if (pendingDelete.kind === "budget") {
      return {
        title: t("ai.confirm_delete_budget_title"),
        description: t("ai.confirm_delete_budget_body", { scope: pendingDelete.budget.scope }),
        confirmLabel: t("ai.confirm_delete_budget_accept"),
      };
    }
    return {
      title: t("ai.confirm_revoke_mcp_title"),
      description: t("ai.confirm_revoke_mcp_body", { label: pendingDelete.key.label, id: pendingDelete.key.id }),
      confirmLabel: t("ai.confirm_revoke_mcp_accept"),
    };
  }, [pendingDelete, t]);

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="ai-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="ai-heading" className="syn-title">{t("ai.title")}</h2>
            <p className="syn-subtitle">{t("ai.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">
              {t("ai.count_badge", { providers: formatNumber(providers.length) })}
            </span>
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("ai.refreshing") : t("ai.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("ai.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("ai.module_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("ai.operator_hint")}</p> : null}
        {softChatError ? <div className="syn-alert syn-alert-err" role="alert">{softChatError}</div> : null}
      </section>

      <AIChatSection
        conversations={conversations} selectedConversationId={selectedConvId} messages={messages}
        loadingMessages={loadingMessages} providers={providers} projects={projects}
        moduleAvailable={localModuleAvailable} isAdmin={isAdmin} creatingConversation={creatingConv}
        sendingChat={sendingChat} onSelectConversation={setSelectedConvId}
        onCreateConversation={handleCreateConversation}
        onRequestDeleteConversation={(conv) => setPendingDelete({ kind: "conversation", conv })}
        onSendChat={handleSendChat}
      />

      <section className="syn-card" aria-labelledby="ai-providers-heading">
        <div className="syn-stack">
          <div>
            <h3 id="ai-providers-heading" className="syn-title">{t("ai.providers_title")}</h3>
            <p className="syn-subtitle">{t("ai.providers_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("ai.providers_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("ai.providers_col_id")}</th><th scope="col">{t("ai.providers_col_kind")}</th>
                  <th scope="col">{t("ai.providers_col_host")}</th><th scope="col">{t("ai.providers_col_model")}</th>
                  <th scope="col">{t("ai.providers_col_priority")}</th><th scope="col">{t("ai.providers_col_api_key")}</th>
                  <th scope="col">{t("ai.providers_col_status")}</th>
                  {isAdmin ? <th scope="col">{t("ai.providers_col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {providers.length === 0 ? (
                  <tr><td colSpan={isAdmin ? 8 : 7}>{t("ai.providers_empty")}</td></tr>
                ) : providers.map((prov) => (
                  <tr key={prov.id}>
                    <td data-label={t("ai.providers_col_id")} className="syn-mono syn-ref syn-project-id">{prov.id}</td>
                    <td data-label={t("ai.providers_col_kind")}>{t(aiProviderKindLabelKey(prov.kind))}</td>
                    <td data-label={t("ai.providers_col_host")} className="syn-mono syn-ref">{prov.base_url_host}</td>
                    <td data-label={t("ai.providers_col_model")} className="syn-mono syn-ref">{prov.model}</td>
                    <td data-label={t("ai.providers_col_priority")}>{formatNumber(prov.priority)}</td>
                    <td data-label={t("ai.providers_col_api_key")}>
                      <span className={`syn-badge ${prov.api_key_configured ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>
                        {prov.api_key_configured ? t("ai.key_configured") : t("ai.key_not_set")}
                      </span>
                    </td>
                    <td data-label={t("ai.providers_col_status")}>
                      <span className={`syn-badge ${prov.enabled ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>
                        {prov.enabled ? t("ai.status_enabled") : t("ai.status_disabled")}
                      </span>
                    </td>
                    {isAdmin ? (
                      <td data-label={t("ai.providers_col_actions")}>
                        <div className="syn-actions">
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            onClick={(ev) => { editOpener.current = ev.currentTarget; setEditingProvider(prov); }}
                          >
                            {t("ai.action_edit")}
                          </button>
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            onClick={() => setPendingDelete({ kind: "provider", provider: prov })}
                          >
                            {t("ai.action_delete")}
                          </button>
                        </div>
                      </td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {isAdmin && editingProvider ? (
            <AIProviderForm
              mode="edit" initial={editInitial} editingId={editingProvider.id}
              busy={savingProvider} onSubmit={handleSaveProvider}
              onCancel={() => setEditingProvider(null)}
            />
          ) : null}
          {isAdmin ? (
            <AIProviderForm mode="create" initial={EMPTY_PROVIDER_FORM} busy={savingProvider} onSubmit={handleSaveProvider} />
          ) : null}
        </div>
      </section>

      <section className="syn-card" aria-labelledby="ai-budgets-heading">
        <div className="syn-stack">
          <div>
            <h3 id="ai-budgets-heading" className="syn-title">{t("ai.budgets_title")}</h3>
            <p className="syn-subtitle">{t("ai.budgets_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("ai.budgets_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("ai.budgets_col_scope")}</th><th scope="col">{t("ai.budgets_col_tokens_daily")}</th>
                  <th scope="col">{t("ai.budgets_col_cost_daily")}</th><th scope="col">{t("ai.budgets_col_requests_min")}</th>
                  <th scope="col">{t("ai.budgets_col_status")}</th><th scope="col">{t("ai.budgets_col_updated")}</th>
                  {isAdmin ? <th scope="col">{t("ai.budgets_col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {budgets.length === 0 ? (
                  <tr><td colSpan={isAdmin ? 7 : 6}>{t("ai.budgets_empty")}</td></tr>
                ) : budgets.map((b) => (
                  <tr key={b.scope}>
                    <td data-label={t("ai.budgets_col_scope")} className="syn-mono syn-ref syn-project-id">{b.scope}</td>
                    <td data-label={t("ai.budgets_col_tokens_daily")}>{b.max_tokens_daily > 0 ? formatTokens(b.max_tokens_daily, locale) : t("ai.unlimited")}</td>
                    <td data-label={t("ai.budgets_col_cost_daily")}>{b.max_cost_usd_daily > 0 ? formatCostUSD(b.max_cost_usd_daily, locale) : t("ai.unlimited")}</td>
                    <td data-label={t("ai.budgets_col_requests_min")}>{b.max_requests_per_min > 0 ? formatNumber(b.max_requests_per_min) : t("ai.unlimited")}</td>
                    <td data-label={t("ai.budgets_col_status")}>
                      <span className={`syn-badge ${b.enabled ? "syn-badge-ok" : "syn-badge-muted"} syn-nowrap`}>
                        {b.enabled ? t("ai.status_enabled") : t("ai.status_disabled")}
                      </span>
                    </td>
                    <td data-label={t("ai.budgets_col_updated")} className="syn-nowrap">{formatDateTime(b.updated_at)}</td>
                    {isAdmin ? (
                      <td data-label={t("ai.budgets_col_actions")}>
                        <div className="syn-actions">
                          <button className="syn-btn syn-btn-sm" type="button" onClick={() => setBudgetForm(budgetToForm(b))}>{t("ai.action_load")}</button>
                          <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "budget", budget: b })}>{t("ai.action_delete")}</button>
                        </div>
                      </td>
                    ) : null}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {isAdmin ? <AIBudgetForm form={budgetForm} busy={savingBudget} onChange={setBudgetForm} onSubmit={handleSaveBudget} /> : null}
        </div>
      </section>

      <section className="syn-card" aria-labelledby="ai-usage-heading">
        <div className="syn-stack">
          <div>
            <h3 id="ai-usage-heading" className="syn-title">{t("ai.usage_title")}</h3>
            <p className="syn-subtitle">{t("ai.usage_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("ai.usage_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("ai.usage_col_recorded_at")}</th><th scope="col">{t("ai.usage_col_scope")}</th>
                  <th scope="col">{t("ai.usage_col_provider_model")}</th><th scope="col">{t("ai.usage_col_tokens")}</th>
                  <th scope="col">{t("ai.usage_col_cost")}</th><th scope="col">{t("ai.usage_col_status")}</th>
                </tr>
              </thead>
              <tbody>
                {usage.length === 0 ? (
                  <tr><td colSpan={6}>{t("ai.usage_empty")}</td></tr>
                ) : usage.map((row) => (
                  <tr key={row.id}>
                    <td data-label={t("ai.usage_col_recorded_at")} className="syn-nowrap">{formatDateTime(row.recorded_at)}</td>
                    <td data-label={t("ai.usage_col_scope")} className="syn-mono syn-ref syn-project-id">{row.scope}</td>
                    <td data-label={t("ai.usage_col_provider_model")} className="syn-mono syn-ref">{row.provider_id} / {row.model}</td>
                    <td data-label={t("ai.usage_col_tokens")} className="syn-nowrap">
                      {t("ai.usage_tokens_breakdown", {
                        prompt: formatTokens(row.prompt_tokens, locale),
                        completion: formatTokens(row.completion_tokens, locale),
                        total: formatTokens(row.total_tokens, locale),
                      })}
                    </td>
                    <td data-label={t("ai.usage_col_cost")} className="syn-nowrap">{formatCostUSD(row.estimated_cost_usd, locale)}</td>
                    <td data-label={t("ai.usage_col_status")}>
                      <span className={`syn-badge ${row.error_class ? "syn-badge-err" : "syn-badge-ok"} syn-nowrap`}>
                        {row.error_class || t("ai.usage_status_ok")}
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? (
        <section className="syn-card" aria-labelledby="ai-mcp-keys-heading">
          <div className="syn-stack">
            <div>
              <h3 id="ai-mcp-keys-heading" className="syn-title">{t("ai.mcp_title")}</h3>
              <p className="syn-subtitle">{t("ai.mcp_subtitle")}</p>
            </div>
            {revealedMcpKey ? (
              <div className="syn-stack" role="region" aria-live="polite">
                <div className="syn-alert syn-alert-warn">{t("ai.mcp_once_warning")}</div>
                <div className="syn-token-box">
                  <code className="syn-mono">{revealedMcpKey.plaintext_key}</code>
                  <div className="syn-actions">
                    <button className="syn-btn syn-btn-primary syn-btn-sm" type="button" onClick={() => void handleCopyKey()}>
                      {copiedKey ? t("ai.mcp_copied") : t("ai.mcp_copy")}
                    </button>
                    <button className="syn-btn syn-btn-sm" type="button" onClick={() => { setRevealedMcpKey(null); setCopiedKey(false); }}>
                      {t("ai.mcp_dismiss")}
                    </button>
                  </div>
                </div>
              </div>
            ) : null}
            <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("ai.mcp_region_label")}>
              <table className="syn-table syn-table-stack">
                <thead>
                  <tr>
                    <th scope="col">{t("ai.mcp_col_id")}</th><th scope="col">{t("ai.mcp_col_label")}</th>
                    <th scope="col">{t("ai.mcp_col_scopes")}</th><th scope="col">{t("ai.mcp_col_status")}</th>
                    <th scope="col">{t("ai.mcp_col_timestamps")}</th><th scope="col">{t("ai.mcp_col_actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {mcpKeys.length === 0 ? (
                    <tr><td colSpan={6}>{t("ai.mcp_empty")}</td></tr>
                  ) : mcpKeys.map((k) => {
                    const state = mcpKeyState(k);
                    return (
                      <tr key={k.id}>
                        <td data-label={t("ai.mcp_col_id")} className="syn-mono syn-ref syn-project-id">{k.id}</td>
                        <td data-label={t("ai.mcp_col_label")}>{k.label}</td>
                        <td data-label={t("ai.mcp_col_scopes")} className="syn-mono syn-ref">{k.scopes.join(", ")}</td>
                        <td data-label={t("ai.mcp_col_status")}>
                          <span className={`${mcpKeyBadgeClass(state)} syn-nowrap`}>{t(mcpKeyStateLabelKey(state))}</span>
                        </td>
                        <td data-label={t("ai.mcp_col_timestamps")} className="syn-nowrap">
                          {formatDateTime(k.created_at)} · {k.last_used_at ? formatDateTime(k.last_used_at) : t("ai.mcp_last_used_never")}
                        </td>
                        <td data-label={t("ai.mcp_col_actions")}>
                          {state === "active" ? (
                            <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "mcp-key", key: k })}>
                              {t("ai.action_revoke")}
                            </button>
                          ) : null}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            <AIMCPKeyCreateForm busy={creatingKey} onSubmit={handleCreateMCPKey} />
          </div>
        </section>
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null} title={confirmProps.title} description={confirmProps.description}
        confirmLabel={confirmProps.confirmLabel} cancelLabel={t("ai.confirm_cancel")}
        busy={deleting} onConfirm={() => void handleConfirmDelete()} onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
