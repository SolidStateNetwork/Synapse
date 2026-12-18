package ai

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	// MaxFallbackProviders caps the ordered fallback chain length per call.
	MaxFallbackProviders = 5
	// MaxMessages caps conversation turns accepted per request.
	MaxMessages = 100
	// MaxOutputTokens caps caller-requested max_tokens.
	MaxOutputTokens = 32768
	// DefaultMaxRetries is the bounded transient retry count per provider target.
	DefaultMaxRetries = 1
	// MaxRetriesLimit caps per-provider retries configured by callers.
	MaxRetriesLimit = 2
)

func (e *Engine) handleComplete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, ErrClassInvalidRequest, "method not allowed")
		return
	}
	var req CompletionRequest
	if msg, ok := decodeStrictJSON(w, r, &req); !ok {
		writeError(w, http.StatusBadRequest, ErrClassInvalidRequest, msg)
		return
	}
	resp, err := e.Complete(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, ErrClassInvalidRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// Complete validates req, scrubs outbound context, executes bounded retries across
// the ordered provider fallback chain, scrubs inbound content and tool arguments,
// and calculates deterministic token/USD usage metrics.
func (e *Engine) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if err := validateCompletionRequest(req); err != nil {
		return CompletionResponse{}, err
	}

	outboundMsgs, outRedacted := scrubOutboundMessages(req.Messages, req.RedactSecrets)
	outboundReq := CompletionRequest{
		Messages:    outboundMsgs,
		Tools:       req.Tools,
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	}

	attempts := make([]AttemptTrace, 0, len(req.Providers))
	lastClass := ErrClassUpstreamError

	for _, target := range req.Providers {
		maxRetries := DefaultMaxRetries
		if target.MaxRetries != nil {
			maxRetries = *target.MaxRetries
		}

		for attempt := 0; attempt <= maxRetries; attempt++ {
			start := e.clock()
			res := e.callProvider(ctx, target, outboundReq)
			latencyMS := e.clock().Sub(start).Milliseconds()
			if latencyMS < 0 {
				latencyMS = 0
			}

			attempts = append(attempts, AttemptTrace{
				ProviderID: target.ID,
				StatusCode: res.statusCode,
				ErrorClass: res.errorClass,
				LatencyMS:  latencyMS,
			})

			if res.errorClass == ErrClassNone {
				scrubbedContent, cRedacted := ScrubText(res.content, req.RedactSecrets)
				scrubbedCalls := make([]ToolCall, len(res.toolCalls))
				callRedacted := 0
				for i, tc := range res.toolCalls {
					cleanArgs, n := ScrubJSONArguments(tc.Arguments, req.RedactSecrets)
					scrubbedCalls[i] = ToolCall{
						ID:        tc.ID,
						Name:      tc.Name,
						Arguments: cleanArgs,
					}
					callRedacted += n
				}
				res.usage.EstimatedCostUSD = estimateCostUSD(res.usage, target.InputCostPerMillionUSD, target.OutputCostPerMillionUSD)
				return CompletionResponse{
					OK:            true,
					ProviderID:    target.ID,
					ProviderKind:  target.Kind,
					Model:         res.model,
					Content:       scrubbedContent,
					ToolCalls:     scrubbedCalls,
					FinishReason:  res.finishReason,
					Usage:         res.usage,
					Attempts:      attempts,
					RedactedTotal: outRedacted + cRedacted + callRedacted,
				}, nil
			}

			lastClass = res.errorClass
			if !isRetryableClass(res.errorClass) || attempt >= maxRetries {
				break
			}
			if !waitBackoff(ctx, e.retryBackoff*time.Duration(attempt+1)) {
				lastClass = ErrClassTimeout
				break
			}
		}
		if ctx.Err() != nil {
			break
		}
	}

	return CompletionResponse{
		OK:            false,
		Content:       "",
		ToolCalls:     []ToolCall{},
		Attempts:      attempts,
		RedactedTotal: outRedacted,
		ErrorClass:    lastClass,
		Error:         "all configured providers failed",
	}, nil
}

func validateCompletionRequest(req CompletionRequest) error {
	if err := validateProviders(req.Providers); err != nil {
		return err
	}
	if len(req.Messages) == 0 || len(req.Messages) > MaxMessages {
		return errors.New("messages must contain between 1 and 100 entries")
	}
	hasNonSystem := false
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
		case "user", "assistant", "tool":
			hasNonSystem = true
		default:
			return errors.New("invalid message role")
		}
	}
	if !hasNonSystem {
		return errors.New("at least one non-system message is required")
	}
	if req.MaxTokens < 0 || req.MaxTokens > MaxOutputTokens {
		return errors.New("max_tokens must be between 1 and 32768")
	}
	if req.Temperature != nil && (*req.Temperature < 0 || *req.Temperature > 2 || math.IsNaN(*req.Temperature) || math.IsInf(*req.Temperature, 0)) {
		return errors.New("temperature must be between 0 and 2")
	}
	for _, t := range req.Tools {
		spec := t.normalized()
		if strings.TrimSpace(spec.Name) == "" {
			return errors.New("tool name is required")
		}
	}
	return nil
}

func validateProviders(providers []ProviderTarget) error {
	if len(providers) == 0 || len(providers) > MaxFallbackProviders {
		return errors.New("providers must contain between 1 and 5 entries")
	}
	for _, p := range providers {
		if strings.TrimSpace(p.ID) == "" || hasControlChars(p.ID) {
			return errors.New("provider id is required")
		}
		if p.Kind != ProviderOpenAICompat && p.Kind != ProviderAnthropic {
			return errors.New("unsupported provider kind")
		}
		if strings.TrimSpace(p.Model) == "" || hasControlChars(p.Model) {
			return errors.New("provider model is required")
		}
		if p.InputCostPerMillionUSD < 0 || math.IsNaN(p.InputCostPerMillionUSD) || math.IsInf(p.InputCostPerMillionUSD, 0) {
			return errors.New("invalid input_cost_per_million_usd")
		}
		if p.OutputCostPerMillionUSD < 0 || math.IsNaN(p.OutputCostPerMillionUSD) || math.IsInf(p.OutputCostPerMillionUSD, 0) {
			return errors.New("invalid output_cost_per_million_usd")
		}
		if p.MaxRetries != nil && (*p.MaxRetries < 0 || *p.MaxRetries > MaxRetriesLimit) {
			return errors.New("max_retries must be between 0 and 2")
		}
	}
	return nil
}

func scrubOutboundMessages(msgs []Message, secrets []string) ([]Message, int) {
	out := make([]Message, len(msgs))
	total := 0
	for i, m := range msgs {
		cleanContent, n := ScrubText(m.Content, secrets)
		total += n
		var cleanCalls []ToolCall
		if len(m.ToolCalls) > 0 {
			cleanCalls = make([]ToolCall, len(m.ToolCalls))
			for j, tc := range m.ToolCalls {
				cleanArgs, cn := ScrubJSONArguments(tc.Arguments, secrets)
				total += cn
				cleanCalls[j] = ToolCall{
					ID:        tc.ID,
					Name:      tc.Name,
					Arguments: cleanArgs,
				}
			}
		}
		out[i] = Message{
			Role:       m.Role,
			Content:    cleanContent,
			Name:       m.Name,
			ToolCallID: m.ToolCallID,
			ToolCalls:  cleanCalls,
		}
	}
	return out, total
}

func isRetryableClass(errClass string) bool {
	return errClass == ErrClassRateLimited || errClass == ErrClassUpstreamError || errClass == ErrClassTimeout
}

func waitBackoff(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func estimateCostUSD(u Usage, inPerMillion, outPerMillion float64) float64 {
	if inPerMillion == 0 && outPerMillion == 0 {
		return 0
	}
	raw := (float64(u.PromptTokens)*inPerMillion + float64(u.CompletionTokens)*outPerMillion) / 1_000_000.0
	return math.Round(raw*1e8) / 1e8
}
