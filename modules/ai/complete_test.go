package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompleteValidationErrors(t *testing.T) {
	t.Parallel()

	validProvider := ProviderTarget{
		ID:      "p1",
		Kind:    ProviderOpenAICompat,
		BaseURL: "https://example.com/v1",
		Model:   "m1",
	}
	validMsg := []Message{{Role: "user", Content: "hi"}}
	tooManyProviders := make([]ProviderTarget, MaxFallbackProviders+1)
	for i := range tooManyProviders {
		tooManyProviders[i] = validProvider
	}
	tooManyMessages := make([]Message, MaxMessages+1)
	for i := range tooManyMessages {
		tooManyMessages[i] = Message{Role: "user", Content: "hi"}
	}
	badTemp := 2.5
	negTemp := -0.1

	cases := []struct {
		name string
		req  CompletionRequest
	}{
		{name: "zero providers", req: CompletionRequest{Messages: validMsg}},
		{name: "too many providers", req: CompletionRequest{Messages: validMsg, Providers: tooManyProviders}},
		{name: "zero messages", req: CompletionRequest{Providers: []ProviderTarget{validProvider}}},
		{name: "too many messages", req: CompletionRequest{Messages: tooManyMessages, Providers: []ProviderTarget{validProvider}}},
		{name: "system only messages", req: CompletionRequest{Messages: []Message{{Role: "system", Content: "sys"}}, Providers: []ProviderTarget{validProvider}}},
		{name: "invalid role", req: CompletionRequest{Messages: []Message{{Role: "admin", Content: "hi"}}, Providers: []ProviderTarget{validProvider}}},
		{name: "empty provider id", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{{Kind: ProviderOpenAICompat, BaseURL: "https://example.com/v1", Model: "m"}}}},
		{name: "invalid provider kind", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{{ID: "p", Kind: "unknown", BaseURL: "https://example.com/v1", Model: "m"}}}},
		{name: "empty model", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{{ID: "p", Kind: ProviderOpenAICompat, BaseURL: "https://example.com/v1"}}}},
		{name: "negative input cost", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{{ID: "p", Kind: ProviderOpenAICompat, BaseURL: "https://example.com/v1", Model: "m", InputCostPerMillionUSD: -1}}}},
		{name: "negative output cost", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{{ID: "p", Kind: ProviderOpenAICompat, BaseURL: "https://example.com/v1", Model: "m", OutputCostPerMillionUSD: -1}}}},
		{name: "temperature too high", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{validProvider}, Temperature: &badTemp}},
		{name: "temperature negative", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{validProvider}, Temperature: &negTemp}},
		{name: "negative max tokens", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{validProvider}, MaxTokens: -5}},
		{name: "max tokens over cap", req: CompletionRequest{Messages: validMsg, Providers: []ProviderTarget{validProvider}, MaxTokens: MaxOutputTokens + 1}},
	}

	eng := newLoopbackTestEngine(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := eng.Complete(context.Background(), tc.req); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			raw, _ := json.Marshal(tc.req)
			req := httptest.NewRequest(http.MethodPost, "/v1/complete", bytes.NewReader(raw))
			rec := httptest.NewRecorder()
			eng.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("HTTP status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCompleteRetryAndFallbackChain(t *testing.T) {
	t.Parallel()

	t.Run("transient 429 retries once and succeeds", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"recovered"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
		}))
		defer srv.Close()

		eng := newLoopbackTestEngine(t)
		resp, err := eng.Complete(context.Background(), CompletionRequest{
			Messages:  []Message{{Role: "user", Content: "ping"}},
			Providers: []ProviderTarget{{ID: "primary", Kind: ProviderOpenAICompat, BaseURL: srv.URL, Model: "m1"}},
		})
		if err != nil || !resp.OK || len(resp.Attempts) != 2 {
			t.Fatalf("unexpected resp=%+v err=%v", resp, err)
		}
		if resp.Attempts[0].ErrorClass != ErrClassRateLimited || resp.Attempts[0].StatusCode != 429 {
			t.Fatalf("unexpected first attempt: %+v", resp.Attempts[0])
		}
		if resp.Content != "recovered" {
			t.Fatalf("content = %q, want recovered", resp.Content)
		}
	})

	t.Run("500 retries once then falls back to secondary anthropic", func(t *testing.T) {
		t.Parallel()
		var primaryCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer primary.Close()

		secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"model":"claude-sec","stop_reason":"end_turn","content":[{"type":"text","text":"fallback ok"}],"usage":{"input_tokens":20,"output_tokens":10}}`)
		}))
		defer secondary.Close()

		eng := newLoopbackTestEngine(t)
		resp, err := eng.Complete(context.Background(), CompletionRequest{
			Messages: []Message{{Role: "user", Content: "help"}},
			Providers: []ProviderTarget{
				{ID: "p-openai", Kind: ProviderOpenAICompat, BaseURL: primary.URL, Model: "gpt-x"},
				{ID: "p-anthropic", Kind: ProviderAnthropic, BaseURL: secondary.URL, Model: "claude-sec", APIKey: "sec-key", InputCostPerMillionUSD: 5, OutputCostPerMillionUSD: 25},
			},
		})
		if err != nil || !resp.OK || primaryCalls.Load() != 2 || len(resp.Attempts) != 3 {
			t.Fatalf("unexpected resp=%+v primaryCalls=%d err=%v", resp, primaryCalls.Load(), err)
		}
		if resp.ProviderID != "p-anthropic" || resp.Content != "fallback ok" {
			t.Fatalf("unexpected winner: %+v", resp)
		}
		// (20*5 + 10*25)/1_000_000 = 0.00035
		if resp.Usage.EstimatedCostUSD != 0.00035 {
			t.Fatalf("cost = %.8f, want 0.00035", resp.Usage.EstimatedCostUSD)
		}
	})

	t.Run("401 skips retry and immediately falls back", func(t *testing.T) {
		t.Parallel()
		var primaryCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `bad key very-secret-primary-key`)
		}))
		defer primary.Close()

		secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"model":"m2","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"sec ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
		}))
		defer secondary.Close()

		eng := newLoopbackTestEngine(t)
		resp, err := eng.Complete(context.Background(), CompletionRequest{
			Messages: []Message{{Role: "user", Content: "hi"}},
			Providers: []ProviderTarget{
				{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: primary.URL, Model: "m1", APIKey: "very-secret-primary-key"},
				{ID: "p2", Kind: ProviderOpenAICompat, BaseURL: secondary.URL, Model: "m2"},
			},
		})
		if err != nil || !resp.OK || primaryCalls.Load() != 1 || len(resp.Attempts) != 2 {
			t.Fatalf("expected immediate fallback: primaryCalls=%d resp=%+v err=%v", primaryCalls.Load(), resp, err)
		}
		if resp.Attempts[0].ErrorClass != ErrClassAuthError {
			t.Fatalf("first error_class = %q, want auth_error", resp.Attempts[0].ErrorClass)
		}
		raw, _ := json.Marshal(resp)
		if strings.Contains(string(raw), "very-secret-primary-key") {
			t.Fatalf("response leaked primary key: %s", string(raw))
		}
	})

	t.Run("all providers failing returns OK false with attempts", func(t *testing.T) {
		t.Parallel()
		failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer failSrv.Close()

		zero := 0
		eng := newLoopbackTestEngine(t)
		resp, err := eng.Complete(context.Background(), CompletionRequest{
			Messages: []Message{{Role: "user", Content: "hi"}},
			Providers: []ProviderTarget{
				{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: failSrv.URL, Model: "m1", MaxRetries: &zero},
				{ID: "p2", Kind: ProviderOpenAICompat, BaseURL: failSrv.URL, Model: "m2", MaxRetries: &zero},
			},
		})
		if err != nil || resp.OK || resp.ErrorClass != ErrClassUpstreamError || len(resp.Attempts) != 2 {
			t.Fatalf("unexpected all-fail resp=%+v err=%v", resp, err)
		}
	})
}

func TestCompleteTwoWaySecretScrubbingHTTP(t *testing.T) {
	t.Parallel()

	var outboundSeen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		outboundSeen = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"model": "m1",
			"choices": [{
				"finish_reason": "tool_calls",
				"message": {
					"role": "assistant",
					"content": "Found vault-secret-alpha and token=inline-secret-value",
					"tool_calls": [{
						"id": "c1",
						"type": "function",
						"function": {"name": "note", "arguments": "{\"msg\":\"sk-1234567890abcdef and vault-secret-alpha\"}"}
					}]
				}
			}],
			"usage": {"prompt_tokens": 50, "completion_tokens": 20}
		}`)
	}))
	defer srv.Close()

	eng, err := New(Config{ModuleToken: "tok", RetryBackoff: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	payload := CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "Context has vault-secret-alpha"},
			{Role: "user", Content: "Check Bearer live-bearer-token-99 and vault-secret-alpha"},
		},
		Providers:     []ProviderTarget{{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: srv.URL, Model: "m1"}},
		RedactSecrets: []string{"vault-secret-alpha"},
	}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/v1/complete", bytes.NewReader(raw))
	req.Header.Set("X-Synapse-Module-Token", "tok")
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if strings.Contains(outboundSeen, "vault-secret-alpha") || strings.Contains(outboundSeen, "live-bearer-token-99") {
		t.Fatalf("outbound request leaked secret to upstream LLM: %s", outboundSeen)
	}

	var resp CompletionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, secret := range []string{"vault-secret-alpha", "inline-secret-value", "sk-1234567890abcdef"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("inbound response leaked %q: %s", secret, rec.Body.String())
		}
	}
	if resp.RedactedTotal < 4 {
		t.Fatalf("redacted_total = %d, want >= 4", resp.RedactedTotal)
	}

	// Context cancellation during retry backoff exits cleanly with timeout class.
	cancelCtx, cancel := context.WithCancel(context.Background())
	var hits atomic.Int32
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			go func() { cancel() }()
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv500.Close)

	slowBackoffEng, _ := New(Config{RetryBackoff: 200 * time.Millisecond})
	respCancel, errCancel := slowBackoffEng.Complete(cancelCtx, CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		Providers: []ProviderTarget{{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: srv500.URL, Model: "m1"}},
	})
	if errCancel != nil || respCancel.OK || respCancel.ErrorClass != ErrClassTimeout {
		t.Fatalf("expected timeout on canceled backoff, got resp=%+v err=%v", respCancel, errCancel)
	}
	tooManyRetries := MaxRetriesLimit + 1
	if _, err := eng.Complete(context.Background(), CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		Providers: []ProviderTarget{{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: srv500.URL, Model: "m1", MaxRetries: &tooManyRetries}},
	}); err == nil {
		t.Fatal("expected error for max_retries > MaxRetriesLimit")
	}
	if _, err := eng.Complete(context.Background(), CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		Tools:     []ToolDefinition{{Description: "missing name"}},
		Providers: []ProviderTarget{{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: srv500.URL, Model: "m1"}},
	}); err == nil {
		t.Fatal("expected error for missing tool name")
	}
}
