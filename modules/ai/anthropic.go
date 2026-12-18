package ai

import (
	"context"
	"encoding/json"
	"strings"
)

const anthropicAPIVersion = "2023-06-01"

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
}

type anthropicContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
}

type anthropicResponse struct {
	Model      string                  `json:"model"`
	StopReason string                  `json:"stop_reason"`
	Content    []anthropicContentBlock `json:"content"`
	Usage      struct {
		InputTokens              int `json:"input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
}

func buildAnthropicEndpoint(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	switch {
	case strings.HasSuffix(trimmed, "/v1/messages"):
		return trimmed
	case strings.HasSuffix(trimmed, "/v1"):
		return trimmed + "/messages"
	default:
		return trimmed + "/v1/messages"
	}
}

func (e *Engine) callAnthropic(
	ctx context.Context,
	target ProviderTarget,
	req CompletionRequest,
) providerResult {
	if strings.TrimSpace(target.APIKey) == "" {
		return providerResult{errorClass: ErrClassAuthError}
	}

	var systemParts []string
	msgs := make([]anthropicMessage, 0, len(req.Messages))
	var pendingToolResults []anthropicContentBlock

	flushToolResults := func() {
		if len(pendingToolResults) == 0 {
			return
		}
		msgs = append(msgs, anthropicMessage{
			Role:    "user",
			Content: pendingToolResults,
		})
		pendingToolResults = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if trimmed := strings.TrimSpace(m.Content); trimmed != "" {
				systemParts = append(systemParts, trimmed)
			}
		case "tool":
			pendingToolResults = append(pendingToolResults, anthropicContentBlock{
				Type:      "tool_result",
				ToolUseID: m.ToolCallID,
				Content:   m.Content,
			})
		case "assistant":
			flushToolResults()
			if len(m.ToolCalls) > 0 {
				blocks := make([]anthropicContentBlock, 0, len(m.ToolCalls)+1)
				if m.Content != "" {
					blocks = append(blocks, anthropicContentBlock{Type: "text", Text: m.Content})
				}
				for _, tc := range m.ToolCalls {
					rawInput := json.RawMessage(`{}`)
					if trimmed := strings.TrimSpace(tc.Arguments); trimmed != "" && json.Valid([]byte(trimmed)) {
						rawInput = json.RawMessage(trimmed)
					}
					blocks = append(blocks, anthropicContentBlock{
						Type:  "tool_use",
						ID:    tc.ID,
						Name:  tc.Name,
						Input: rawInput,
					})
				}
				msgs = append(msgs, anthropicMessage{Role: "assistant", Content: blocks})
			} else {
				msgs = append(msgs, anthropicMessage{Role: "assistant", Content: m.Content})
			}
		default:
			flushToolResults()
			msgs = append(msgs, anthropicMessage{Role: "user", Content: m.Content})
		}
	}
	flushToolResults()

	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxOutputTokens
	}
	payload := anthropicRequest{
		Model:       target.Model,
		MaxTokens:   maxTokens,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    msgs,
		Temperature: req.Temperature,
	}
	if len(req.Tools) > 0 {
		payload.Tools = make([]anthropicTool, 0, len(req.Tools))
		for _, t := range req.Tools {
			spec := t.normalized()
			schema := spec.Parameters
			if schema == nil {
				schema = map[string]any{"type": "object"}
			}
			payload.Tools = append(payload.Tools, anthropicTool{
				Name:        spec.Name,
				Description: spec.Description,
				InputSchema: schema,
			})
		}
	}

	headers := map[string]string{
		"x-api-key":         target.APIKey,
		"anthropic-version": anthropicAPIVersion,
	}

	body, code, errClass := e.doProviderHTTP(ctx, target, buildAnthropicEndpoint(target.BaseURL), headers, payload)
	if errClass != ErrClassNone {
		return providerResult{statusCode: code, errorClass: errClass}
	}

	var parsed anthropicResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return providerResult{statusCode: code, errorClass: ErrClassBadResponse}
	}

	var textParts []string
	toolCalls := make([]ToolCall, 0)
	for _, block := range parsed.Content {
		switch block.Type {
		case "text":
			textParts = append(textParts, block.Text)
		case "tool_use":
			args := "{}"
			if len(block.Input) > 0 {
				args = string(block.Input)
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:        block.ID,
				Name:      block.Name,
				Arguments: args,
			})
		}
	}
	if len(textParts) == 0 && len(toolCalls) == 0 {
		return providerResult{statusCode: code, errorClass: ErrClassBadResponse}
	}

	model := strings.TrimSpace(parsed.Model)
	if model == "" {
		model = target.Model
	}
	promptTokens := parsed.Usage.InputTokens + parsed.Usage.CacheCreationInputTokens + parsed.Usage.CacheReadInputTokens
	completionTokens := parsed.Usage.OutputTokens
	return providerResult{
		model:        model,
		content:      strings.Join(textParts, "\n"),
		toolCalls:    toolCalls,
		finishReason: parsed.StopReason,
		usage: Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
		statusCode: code,
	}
}
