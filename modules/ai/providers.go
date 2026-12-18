package ai

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// ProviderOpenAICompat routes requests to <base_url>/chat/completions (OpenAI, Gemini compat, Ollama, xAI, LiteLLM/Bifrost).
	ProviderOpenAICompat = "openai_compat"
	// ProviderAnthropic routes requests to native Anthropic Messages <base_url>/v1/messages.
	ProviderAnthropic = "anthropic"

	defaultMaxOutputTokens = 1024
	discardRespLimit       = 4 << 10
)

var errResponseTooLarge = errors.New("ai: upstream response exceeds 2 MiB limit")

// ProviderTarget configures a single per-call upstream LLM target in an ordered fallback chain.
type ProviderTarget struct {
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

// ToolFunctionSpec describes a callable tool's JSON schema.
type ToolFunctionSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// ToolDefinition accepts either flat {name, description, parameters} or OpenAI {type, function: {...}}.
type ToolDefinition struct {
	Type        string            `json:"type,omitempty"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Parameters  map[string]any    `json:"parameters,omitempty"`
	Function    *ToolFunctionSpec `json:"function,omitempty"`
}

func (t ToolDefinition) normalized() ToolFunctionSpec {
	if t.Function != nil {
		return *t.Function
	}
	return ToolFunctionSpec{
		Name:        t.Name,
		Description: t.Description,
		Parameters:  t.Parameters,
	}
}

// ToolCall is the provider-agnostic representation of a model-requested tool invocation.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Message is one turn in a unified conversation request.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// Usage captures normalized token counts and deterministic USD cost estimates (N2: no invoicing).
type Usage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
}

// AttemptTrace records one sanitized provider attempt with zero credentials or upstream error text.
type AttemptTrace struct {
	ProviderID string `json:"provider_id"`
	StatusCode int    `json:"status_code"`
	ErrorClass string `json:"error_class"`
	LatencyMS  int64  `json:"latency_ms"`
}

// CompletionRequest is the JSON body accepted by POST /v1/complete.
type CompletionRequest struct {
	Messages      []Message        `json:"messages"`
	Tools         []ToolDefinition `json:"tools,omitempty"`
	Providers     []ProviderTarget `json:"providers"`
	MaxTokens     int              `json:"max_tokens,omitempty"`
	Temperature   *float64         `json:"temperature,omitempty"`
	RedactSecrets []string         `json:"redact_secrets,omitempty"`
}

// CompletionResponse is returned by POST /v1/complete.
type CompletionResponse struct {
	OK            bool           `json:"ok"`
	ProviderID    string         `json:"provider_id,omitempty"`
	ProviderKind  string         `json:"provider_kind,omitempty"`
	Model         string         `json:"model,omitempty"`
	Content       string         `json:"content"`
	ToolCalls     []ToolCall     `json:"tool_calls"`
	FinishReason  string         `json:"finish_reason,omitempty"`
	Usage         Usage          `json:"usage"`
	Attempts      []AttemptTrace `json:"attempts"`
	RedactedTotal int            `json:"redacted_total"`
	ErrorClass    string         `json:"error_class,omitempty"`
	Error         string         `json:"error,omitempty"`
}

type providerResult struct {
	model        string
	content      string
	toolCalls    []ToolCall
	finishReason string
	usage        Usage
	statusCode   int
	errorClass   string
}

func clampProviderTimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return DefaultProviderTimeoutMS * time.Millisecond
	case ms < MinProviderTimeoutMS:
		return MinProviderTimeoutMS * time.Millisecond
	case ms > MaxProviderTimeoutMS:
		return MaxProviderTimeoutMS * time.Millisecond
	default:
		return time.Duration(ms) * time.Millisecond
	}
}

func (e *Engine) callProvider(
	ctx context.Context,
	target ProviderTarget,
	req CompletionRequest,
) providerResult {
	switch target.Kind {
	case ProviderOpenAICompat:
		return e.callOpenAICompat(ctx, target, req)
	case ProviderAnthropic:
		return e.callAnthropic(ctx, target, req)
	default:
		return providerResult{errorClass: ErrClassInvalidTarget}
	}
}

func (e *Engine) doProviderHTTP(
	ctx context.Context,
	target ProviderTarget,
	endpoint string,
	headers map[string]string,
	payload any,
) ([]byte, int, string) {
	if err := e.guard.ValidateURL(target.BaseURL); err != nil {
		return nil, 0, ErrClassInvalidTarget
	}
	if hasControlChars(target.APIKey) || strings.ContainsAny(target.APIKey, " \t") {
		return nil, 0, ErrClassInvalidTarget
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, 0, ErrClassInvalidTarget
	}
	if err := e.guard.ValidateURL(u.String()); err != nil {
		return nil, 0, ErrClassInvalidTarget
	}

	reqCtx, cancel := context.WithTimeout(ctx, clampProviderTimeout(target.TimeoutMS))
	defer cancel()

	if err := e.guard.CheckHost(reqCtx, u.Hostname()); err != nil {
		return nil, 0, classifyProviderError(err)
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, ErrClassInvalidTarget
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u.String(), bytes.NewReader(rawBody))
	if err != nil {
		return nil, 0, ErrClassInvalidTarget
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "synapse-ai/"+e.version)
	for k, v := range headers {
		if v != "" {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := e.httpClient.Do(httpReq)
	if err != nil {
		return nil, 0, classifyProviderError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardRespLimit))
		return nil, resp.StatusCode, ErrClassInvalidTarget
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardRespLimit))
		return nil, resp.StatusCode, classifyHTTPStatus(resp.StatusCode)
	}

	body, err := readBoundedBody(resp.Body, MaxResponseBytes)
	if err != nil {
		if errors.Is(err, errResponseTooLarge) {
			return nil, resp.StatusCode, ErrClassBadResponse
		}
		return nil, resp.StatusCode, classifyProviderError(err)
	}
	return body, resp.StatusCode, ErrClassNone
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errResponseTooLarge
	}
	return data, nil
}

func classifyHTTPStatus(code int) string {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrClassAuthError
	case code == http.StatusTooManyRequests:
		return ErrClassRateLimited
	case code >= 500:
		return ErrClassUpstreamError
	default:
		return ErrClassBadResponse
	}
}

func classifyProviderError(err error) string {
	if err == nil {
		return ErrClassNone
	}
	var netErr net.Error
	var certErr *tls.CertificateVerificationError
	var authErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	switch {
	case errors.Is(err, probeguard.ErrInvalidURL):
		return ErrClassInvalidTarget
	case errors.Is(err, probeguard.ErrBlocked):
		return ErrClassBlockedAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrClassTimeout
	case errors.As(err, &certErr), errors.As(err, &authErr), errors.As(err, &hostErr):
		return ErrClassUpstreamError
	default:
		return ErrClassUpstreamError
	}
}

func buildOpenAIEndpoint(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(trimmed, "/chat/completions") {
		return trimmed
	}
	return trimmed + "/chat/completions"
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content"`
	Name       string           `json:"name,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

type openAIToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAITool struct {
	Type     string           `json:"type"`
	Function ToolFunctionSpec `json:"function"`
}

type openAIRequest struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	Tools       []openAITool    `json:"tools,omitempty"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Temperature *float64        `json:"temperature,omitempty"`
}

type openAIResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content   *string          `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func (e *Engine) callOpenAICompat(
	ctx context.Context,
	target ProviderTarget,
	req CompletionRequest,
) providerResult {
	msgs := make([]openAIMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := openAIMessage{
			Role:       m.Role,
			Name:       m.Name,
			ToolCallID: m.ToolCallID,
		}
		if len(m.ToolCalls) > 0 {
			if m.Content != "" {
				om.Content = m.Content
			} else {
				om.Content = nil
			}
			om.ToolCalls = make([]openAIToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				args := tc.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				om.ToolCalls = append(om.ToolCalls, openAIToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: openAIToolFunction{
						Name:      tc.Name,
						Arguments: args,
					},
				})
			}
		} else {
			om.Content = m.Content
		}
		msgs = append(msgs, om)
	}

	payload := openAIRequest{
		Model:       target.Model,
		Messages:    msgs,
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	}
	if len(req.Tools) > 0 {
		payload.Tools = make([]openAITool, 0, len(req.Tools))
		for _, t := range req.Tools {
			payload.Tools = append(payload.Tools, openAITool{
				Type:     "function",
				Function: t.normalized(),
			})
		}
	}

	headers := map[string]string{}
	if target.APIKey != "" {
		headers["Authorization"] = "Bearer " + target.APIKey
	}

	body, code, errClass := e.doProviderHTTP(ctx, target, buildOpenAIEndpoint(target.BaseURL), headers, payload)
	if errClass != ErrClassNone {
		return providerResult{statusCode: code, errorClass: errClass}
	}

	var parsed openAIResponse
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Choices) == 0 {
		return providerResult{statusCode: code, errorClass: ErrClassBadResponse}
	}
	choice := parsed.Choices[0]
	var content string
	if choice.Message.Content != nil {
		content = *choice.Message.Content
	}
	toolCalls := make([]ToolCall, 0, len(choice.Message.ToolCalls))
	for _, tc := range choice.Message.ToolCalls {
		toolCalls = append(toolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	model := strings.TrimSpace(parsed.Model)
	if model == "" {
		model = target.Model
	}
	totalTokens := parsed.Usage.TotalTokens
	if totalTokens == 0 {
		totalTokens = parsed.Usage.PromptTokens + parsed.Usage.CompletionTokens
	}
	return providerResult{
		model:        model,
		content:      content,
		toolCalls:    toolCalls,
		finishReason: choice.FinishReason,
		usage: Usage{
			PromptTokens:     parsed.Usage.PromptTokens,
			CompletionTokens: parsed.Usage.CompletionTokens,
			TotalTokens:      totalTokens,
		},
		statusCode: code,
	}
}
