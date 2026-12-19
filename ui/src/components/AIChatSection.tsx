import React, { useId, useState } from "react";
import type { ProjectRecord } from "../api";
import type {
  AIChatRequest,
  AIConversation,
  AIConversationCreateRequest,
  AIMessage,
  AIProviderStatus,
} from "../aiApi";
import {
  EMPTY_CHAT_FORM,
  EMPTY_CONVERSATION_FORM,
  type AIChatFormState,
  type AIConversationFormState,
  aiRoleBadgeClass,
  aiRoleLabelKey,
  buildChatPayload,
  buildConversationCreatePayload,
  canSubmitAIChat,
  hasEnabledAIProvider,
  summarizeToolCallChip,
} from "../aiHelpers";
import { type TranslationKey, useI18n } from "../i18n";

export interface AIChatSectionProps {
  conversations: AIConversation[];
  selectedConversationId: string;
  messages: AIMessage[];
  loadingMessages: boolean;
  providers: AIProviderStatus[];
  projects: ProjectRecord[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  creatingConversation: boolean;
  sendingChat: boolean;
  onSelectConversation: (conversationId: string) => void;
  onCreateConversation: (payload: AIConversationCreateRequest) => Promise<boolean>;
  onRequestDeleteConversation: (conv: AIConversation) => void;
  onSendChat: (payload: AIChatRequest) => Promise<boolean>;
}

export function AIChatSection({
  conversations,
  selectedConversationId,
  messages,
  loadingMessages,
  providers,
  projects,
  moduleAvailable,
  isAdmin,
  creatingConversation,
  sendingChat,
  onSelectConversation,
  onCreateConversation,
  onRequestDeleteConversation,
  onSendChat,
}: AIChatSectionProps): React.ReactElement {
  const { t, formatDateTime, formatNumber } = useI18n();
  const uid = useId();
  const [newConv, setNewConv] = useState<AIConversationFormState>(EMPTY_CONVERSATION_FORM);
  const [convError, setConvError] = useState<TranslationKey | null>(null);
  const [chatForm, setChatForm] = useState<AIChatFormState>(EMPTY_CHAT_FORM);
  const [chatError, setChatError] = useState<TranslationKey | null>(null);

  const selectedConv = conversations.find((c) => c.id === selectedConversationId) ?? null;
  const enabledProvider = hasEnabledAIProvider(providers);
  const canSend = canSubmitAIChat(moduleAvailable, providers, sendingChat);
  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <section className="syn-card" aria-labelledby="ai-chat-heading">
      <div className="syn-stack">
        <div>
          <h3 id="ai-chat-heading" className="syn-title">
            {t("ai.chat_title")}
          </h3>
          <p className="syn-subtitle">{t("ai.chat_subtitle")}</p>
        </div>

        <div className="syn-grid syn-align-end">
          <div className="syn-field">
            <label className="syn-label" htmlFor="ai-conversation-select">
              {t("ai.chat_conv_label")}
            </label>
            <select
              id="ai-conversation-select"
              name="ai_conversation_select"
              className="syn-input"
              value={selectedConversationId}
              onChange={(ev) => onSelectConversation(ev.target.value)}
            >
              <option value="">{t("ai.chat_conv_auto")}</option>
              {conversations.map((conv) => (
                <option key={conv.id} value={conv.id}>
                  {conv.title} ({conv.id})
                </option>
              ))}
            </select>
          </div>
          {isAdmin && selectedConv ? (
            <div className="syn-actions">
              <button
                className="syn-btn syn-btn-sm"
                type="button"
                onClick={() => onRequestDeleteConversation(selectedConv)}
              >
                {t("ai.chat_conv_delete")}
              </button>
            </div>
          ) : null}
        </div>

        <form
          className="syn-widget-tile"
          aria-labelledby="ai-new-conv-heading"
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildConversationCreatePayload(newConv);
            if (!built.ok) {
              setConvError(built.errorKey);
              return;
            }
            setConvError(null);
            void onCreateConversation(built.payload).then((ok) => {
              if (ok) setNewConv(EMPTY_CONVERSATION_FORM);
            });
          }}
        >
          <h4 id="ai-new-conv-heading" className="syn-widget-title">
            {t("ai.chat_new_title_heading")}
          </h4>
          <div className="syn-grid syn-align-end">
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("conv-title")}>
                {t("ai.chat_new_title_label")}
              </label>
              <input
                id={fid("conv-title")}
                name="ai_conv_title"
                className="syn-input"
                maxLength={120}
                autoComplete="off"
                placeholder={t("ai.chat_new_title_placeholder")}
                value={newConv.title}
                onChange={(ev) => {
                  setConvError(null);
                  setNewConv((prev) => ({ ...prev, title: ev.target.value }));
                }}
              />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("conv-project")}>
                {t("ai.chat_new_project_label")}
              </label>
              <input
                id={fid("conv-project")}
                name="ai_conv_project"
                className="syn-input syn-mono"
                list={fid("project-options")}
                maxLength={128}
                spellCheck={false}
                autoComplete="off"
                placeholder={t("ai.chat_new_project_placeholder")}
                value={newConv.projectId}
                onChange={(ev) => {
                  setConvError(null);
                  setNewConv((prev) => ({ ...prev, projectId: ev.target.value }));
                }}
              />
              <datalist id={fid("project-options")}>
                {projects.map((p) => (
                  <option key={p.id} value={p.id} />
                ))}
              </datalist>
            </div>
            <div className="syn-actions">
              <button className="syn-btn" type="submit" disabled={creatingConversation}>
                {creatingConversation ? t("ai.chat_new_creating") : t("ai.chat_new_submit")}
              </button>
            </div>
          </div>
          {convError ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t(convError)}
            </div>
          ) : null}
        </form>

        <div
          className="syn-stack"
          role="log"
          aria-live="polite"
          aria-label={t("ai.chat_transcript_label")}
        >
          {loadingMessages ? (
            <p className="syn-subtitle">{t("ai.chat_loading_messages")}</p>
          ) : messages.length === 0 ? (
            <p className="syn-subtitle">{t("ai.chat_empty_messages")}</p>
          ) : (
            <ul className="syn-chat-list">
              {messages.map((msg) => (
                <li
                  key={msg.id}
                  className={msg.role === "user" ? "syn-chat-msg syn-chat-msg-user" : "syn-chat-msg"}
                >
                  <div className="syn-section-head">
                    <div className="syn-actions">
                      <span className={`${aiRoleBadgeClass(msg.role)} syn-nowrap`}>
                        {t(aiRoleLabelKey(msg.role))}
                      </span>
                      {msg.provider_id || msg.model ? (
                        <span className="syn-badge syn-badge-muted syn-nowrap">
                          {[msg.provider_id, msg.model].filter(Boolean).join(" / ")}
                        </span>
                      ) : null}
                      {msg.redacted_count > 0 ? (
                        <span className="syn-badge syn-badge-warn syn-nowrap">
                          {t("ai.chat_redacted_badge", { count: formatNumber(msg.redacted_count) })}
                        </span>
                      ) : null}
                    </div>
                    <span className="syn-subtitle syn-nowrap">{formatDateTime(msg.created_at)}</span>
                  </div>
                  <div className="syn-pre-wrap">{msg.content}</div>
                  {msg.tool_calls && msg.tool_calls.length > 0 ? (
                    <div className="syn-widget-meta">
                      <span>{t("ai.chat_tools_label")}</span>
                      {msg.tool_calls.map((call, idx) => (
                        <span key={`${call.id || call.name}-${idx}`} className="syn-badge syn-mono syn-chat-chip">
                          {summarizeToolCallChip(call)}
                        </span>
                      ))}
                    </div>
                  ) : null}
                </li>
              ))}
            </ul>
          )}
        </div>

        {!moduleAvailable ? (
          <div className="syn-alert syn-alert-warn" role="status">
            {t("ai.chat_disabled_module")}
          </div>
        ) : !enabledProvider ? (
          <div className="syn-alert syn-alert-warn" role="status">
            {t("ai.chat_disabled_no_provider")}
          </div>
        ) : null}

        <form
          aria-labelledby="ai-chat-heading"
          onSubmit={(ev) => {
            ev.preventDefault();
            if (!canSend) return;
            const built = buildChatPayload({
              ...chatForm,
              conversationId: selectedConversationId,
              projectId: selectedConv?.project_id || newConv.projectId,
            });
            if (!built.ok) {
              setChatError(built.errorKey);
              return;
            }
            setChatError(null);
            void onSendChat(built.payload).then((ok) => {
              if (ok) {
                setChatForm((prev) => ({ ...prev, message: "" }));
              }
            });
          }}
        >
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("system-prompt")}>
                {t("ai.chat_system_label")}
              </label>
              <input
                id={fid("system-prompt")}
                name="ai_chat_system"
                className="syn-input"
                autoComplete="off"
                placeholder={t("ai.chat_system_placeholder")}
                value={chatForm.systemPrompt}
                onChange={(ev) => {
                  setChatError(null);
                  setChatForm((prev) => ({ ...prev, systemPrompt: ev.target.value }));
                }}
              />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("max-tokens")}>
                {t("ai.chat_max_tokens_label")}
              </label>
              <input
                id={fid("max-tokens")}
                name="ai_chat_max_tokens"
                className="syn-input"
                type="number"
                min={1}
                max={32768}
                value={chatForm.maxTokens}
                onChange={(ev) => {
                  setChatError(null);
                  setChatForm((prev) => ({ ...prev, maxTokens: ev.target.value }));
                }}
              />
            </div>
          </div>

          <div className="syn-field">
            <label className="syn-label" htmlFor="ai-chat-prompt">
              {t("ai.chat_prompt_label")}
            </label>
            <textarea
              id="ai-chat-prompt"
              name="ai_chat_message"
              className="syn-input syn-textarea"
              rows={3}
              required
              disabled={!moduleAvailable || !enabledProvider || sendingChat}
              placeholder={t("ai.chat_prompt_placeholder")}
              value={chatForm.message}
              onChange={(ev) => {
                setChatError(null);
                setChatForm((prev) => ({ ...prev, message: ev.target.value }));
              }}
            />
          </div>

          {chatError ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t(chatError)}
            </div>
          ) : null}

          <div className="syn-actions">
            <button className="syn-btn syn-btn-primary" type="submit" disabled={!canSend}>
              {sendingChat ? t("ai.chat_sending") : t("ai.chat_send")}
            </button>
          </div>
        </form>
      </div>
    </section>
  );
}
