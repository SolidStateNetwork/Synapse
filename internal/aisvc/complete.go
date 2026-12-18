package aisvc

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// CompleteChat enforces budgets and rate limits, scrubs context with Vault secrets,
// invokes modules/ai POST /v1/complete, persists scrubbed messages and usage accounting,
// publishes ai.tool.invoked when tool calls are returned, and appends a secret-free audit record.
func (s *Service) CompleteChat(ctx context.Context, actor string, in ChatInput) (ChatResult, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return ChatResult{}, err
	}
	if strings.TrimSpace(in.Message) == "" || in.MaxTokens < 0 || in.MaxTokens > MaxOutputTokens {
		return ChatResult{}, ErrInvalidInput
	}
	if in.Temperature != nil && (math.IsNaN(*in.Temperature) || math.IsInf(*in.Temperature, 0) || *in.Temperature < 0 || *in.Temperature > 2) {
		return ChatResult{}, ErrInvalidInput
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = ScopeChat
	}
	if _, err := validateScope(scope); err != nil {
		return ChatResult{}, err
	}
	convID := strings.TrimSpace(in.ConversationID)
	if convID == "" {
		convID, err = generateSlugID("conv")
		if err != nil {
			return ChatResult{}, err
		}
	} else if err := ValidateID(convID); err != nil {
		return ChatResult{}, err
	}

	if err := s.CheckBudget(ctx, scope); err != nil {
		return ChatResult{}, err
	}
	targets, providerKeys, callBudget, err := s.loadOrderedActiveTargets(ctx)
	if err != nil {
		return ChatResult{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return ChatResult{}, ErrModuleUnavailable
	}
	redactSecrets, err := s.resolveRedactSecrets(ctx, append(slices.Clone(providerKeys), in.RedactSecrets...))
	if err != nil {
		return ChatResult{}, err
	}

	nowStr := stamp(s.clock())
	titleSrc := strings.TrimSpace(in.Title)
	if titleSrc == "" {
		titleSrc = in.Message
	}
	if _, _, err := s.store.EnsureAIConversation(ctx, Conversation{
		ID:        convID,
		ProjectID: strings.TrimSpace(in.ProjectID),
		Title:     sanitizeTitle(titleSrc, redactSecrets),
		CreatedBy: cleanActor,
		CreatedAt: nowStr,
		UpdatedAt: nowStr,
	}); err != nil {
		return ChatResult{}, err
	}

	prior, err := s.store.ListAIMessages(ctx, convID, 98)
	if err != nil {
		return ChatResult{}, err
	}
	scrubbedUser, userRedacted := scrubMessageText(in.Message, redactSecrets)
	userMsg, err := s.store.InsertAIMessage(ctx, MessageRecord{
		ConversationID: convID,
		Role:           "user",
		Content:        scrubbedUser,
		ToolCalls:      []ToolCall{},
		RedactedCount:  userRedacted,
		CreatedAt:      nowStr,
	})
	if err != nil {
		return ChatResult{}, err
	}

	wireMsgs := make([]wireMessage, 0, len(prior)+2)
	if sys := strings.TrimSpace(in.SystemPrompt); sys != "" {
		cleanSys, _ := scrubMessageText(sys, redactSecrets)
		wireMsgs = append(wireMsgs, wireMessage{Role: "system", Content: cleanSys})
	}
	for _, m := range prior {
		wireMsgs = append(wireMsgs, wireMessage{
			Role:      m.Role,
			Content:   m.Content,
			ToolCalls: m.ToolCalls,
		})
	}
	wireMsgs = append(wireMsgs, wireMessage{Role: "user", Content: scrubbedUser})

	wireReq := wireCompletionRequest{
		Messages:      wireMsgs,
		Tools:         in.Tools,
		Providers:     targets,
		MaxTokens:     in.MaxTokens,
		Temperature:   in.Temperature,
		RedactSecrets: redactSecrets,
	}
	callCtx, cancel := context.WithTimeout(ctx, callBudget)
	var wireResp wireCompletionResponse
	callErr := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/complete", wireReq, &wireResp, callBudget)
	cancel()
	if callErr != nil {
		_, _ = s.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
			ConversationID: convID,
			Scope:          scope,
			ProviderID:     targets[0].ID,
			ProviderKind:   targets[0].Kind,
			Model:          targets[0].Model,
			ErrorClass:     "upstream_error",
			RecordedAt:     stamp(s.clock()),
		})
		return ChatResult{}, ErrModuleUnavailable
	}

	cleanErrClass := sanitizeErrorClass(wireResp.ErrorClass)
	usageKind := wireResp.ProviderKind
	if usageKind != ProviderOpenAICompat && usageKind != ProviderAnthropic {
		usageKind = targets[0].Kind
	}
	usageProvID := wireResp.ProviderID
	if usageProvID == "" {
		usageProvID = targets[0].ID
	}
	usageModel := wireResp.Model
	if usageModel == "" {
		usageModel = targets[0].Model
	}
	doneAt := stamp(s.clock())
	if _, err := s.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
		ConversationID:   convID,
		Scope:            scope,
		ProviderID:       usageProvID,
		ProviderKind:     usageKind,
		Model:            usageModel,
		PromptTokens:     maxInt(wireResp.Usage.PromptTokens, 0),
		CompletionTokens: maxInt(wireResp.Usage.CompletionTokens, 0),
		TotalTokens:      maxInt(wireResp.Usage.TotalTokens, 0),
		EstimatedCostUSD: maxFloat(wireResp.Usage.EstimatedCostUSD, 0),
		ErrorClass:       cleanErrClass,
		RecordedAt:       doneAt,
	}); err != nil {
		return ChatResult{}, err
	}

	if !wireResp.OK {
		return ChatResult{
			OK:             false,
			ConversationID: convID,
			UserMessageID:  userMsg.ID,
			ToolCalls:      []ToolCall{},
			RedactedTotal:  userRedacted + wireResp.RedactedTotal,
			ErrorClass:     cleanErrClass,
			Error:          "ai completion failed",
		}, nil
	}

	// Defense-in-depth scrub on assistant reply & tool arguments before persisting in Core SQLite.
	cleanContent, extraC := scrubMessageText(wireResp.Content, redactSecrets)
	cleanCalls := make([]ToolCall, 0, len(wireResp.ToolCalls))
	toolNames := make([]string, 0, len(wireResp.ToolCalls))
	extraTC := 0
	for _, tc := range wireResp.ToolCalls {
		cleanArgs, n := scrubMessageText(tc.Arguments, redactSecrets)
		extraTC += n
		cleanCalls = append(cleanCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Name,
			Arguments: cleanArgs,
		})
		if tc.Name != "" {
			toolNames = append(toolNames, tc.Name)
		}
	}
	totalRedacted := userRedacted + wireResp.RedactedTotal + extraC + extraTC

	assistantMsg, err := s.store.InsertAIMessage(ctx, MessageRecord{
		ConversationID: convID,
		Role:           "assistant",
		Content:        cleanContent,
		ToolCalls:      cleanCalls,
		ProviderID:     usageProvID,
		Model:          usageModel,
		RedactedCount:  wireResp.RedactedTotal + extraC + extraTC,
		CreatedAt:      doneAt,
	})
	if err != nil {
		return ChatResult{}, err
	}

	var toolEventID int64
	if len(cleanCalls) > 0 {
		ev, _, pubErr := s.outbox.Publish(ctx, events.PublishInput{
			Topic:          TopicToolInvoked,
			IdempotencyKey: fmt.Sprintf("ai:tool:%s:%d", convID, assistantMsg.ID),
			Payload: ToolInvokedOutboxPayload{
				ConversationID: convID,
				MessageID:      assistantMsg.ID,
				Actor:          cleanActor,
				ProviderID:     usageProvID,
				Model:          usageModel,
				ToolNames:      toolNames,
				ToolCount:      len(cleanCalls),
				OccurredAt:     doneAt,
			},
		})
		if pubErr != nil {
			return ChatResult{}, pubErr
		}
		toolEventID = ev.ID
	}

	if err := s.auditAction(ctx, cleanActor, "ai.completion.completed", convID, "AI completion completed", map[string]any{
		"conversation_id": convID,
		"scope":           scope,
		"provider_id":     usageProvID,
		"model":           usageModel,
		"total_tokens":    wireResp.Usage.TotalTokens,
		"tool_count":      len(cleanCalls),
		"redacted_total":  totalRedacted,
	}); err != nil {
		return ChatResult{}, err
	}

	return ChatResult{
		OK:                 true,
		ConversationID:     convID,
		UserMessageID:      userMsg.ID,
		AssistantMessageID: assistantMsg.ID,
		ProviderID:         usageProvID,
		ProviderKind:       usageKind,
		Model:              usageModel,
		Content:            cleanContent,
		ToolCalls:          cleanCalls,
		FinishReason:       wireResp.FinishReason,
		PromptTokens:       wireResp.Usage.PromptTokens,
		CompletionTokens:   wireResp.Usage.CompletionTokens,
		TotalTokens:        wireResp.Usage.TotalTokens,
		EstimatedCostUSD:   wireResp.Usage.EstimatedCostUSD,
		RedactedTotal:      totalRedacted,
		ToolInvokedEventID: toolEventID,
	}, nil
}

func maxInt(v, floor int) int {
	if v < floor {
		return floor
	}
	return v
}

func maxFloat(v, floor float64) float64 {
	if v < floor || math.IsNaN(v) || math.IsInf(v, 0) {
		return floor
	}
	return v
}
