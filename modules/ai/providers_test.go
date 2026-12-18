package ai

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

func probeguardErrForTest() error {
	return probeguard.ErrInvalidURL
}

func newLoopbackTestEngine(t *testing.T) *Engine {
	t.Helper()
	eng, err := New(Config{
		RetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	return eng
}

func TestOpenAICompatChatAndToolsRoundTrip(t *testing.T) {
	t.Parallel()

	var sawAuth string
	var sawPath string
	var sawBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		sawAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sawBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"model": "gpt-test",
			"choices": [{
				"finish_reason": "tool_calls",
				"message": {
					"role": "assistant",
					"content": null,
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "inspect_logs", "arguments": "{\"unit\":\"sshd\"}"}
					}]
				}
			}],
			"usage": {"prompt_tokens": 120, "completion_tokens": 30, "total_tokens": 150}
		}`)
	}))
	defer srv.Close()

	eng := newLoopbackTestEngine(t)
	zero := 0
	resp, err := eng.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "Be concise."},
			{Role: "user", Content: "Check sshd"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{ID: "call_0", Name: "list_nodes", Arguments: `{}`},
				},
			},
			{Role: "tool", ToolCallID: "call_0", Name: "list_nodes", Content: `["node-a"]`},
		},
		Tools: []ToolDefinition{
			{
				Name:        "inspect_logs",
				Description: "Read unit logs",
				Parameters:  map[string]any{"type": "object"},
			},
			{
				Type: "function",
				Function: &ToolFunctionSpec{
					Name:        "list_nodes",
					Description: "List nodes",
					Parameters:  map[string]any{"type": "object"},
				},
			},
		},
		Providers: []ProviderTarget{
			{
				ID:                      "openai-primary",
				Kind:                    ProviderOpenAICompat,
				BaseURL:                 srv.URL + "/v1",
				Model:                   "gpt-test",
				APIKey:                  "test-key-openai",
				MaxRetries:              &zero,
				InputCostPerMillionUSD:  2.0,
				OutputCostPerMillionUSD: 10.0,
			},
		},
	})
	if err != nil {
		t.Fatalf("Complete unexpected error: %v", err)
	}
	if !resp.OK || resp.ProviderID != "openai-primary" || resp.ProviderKind != ProviderOpenAICompat {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if sawPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", sawPath)
	}
	if sawAuth != "Bearer test-key-openai" {
		t.Fatalf("Authorization = %q, want Bearer test-key-openai", sawAuth)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "call_1" || resp.ToolCalls[0].Name != "inspect_logs" || resp.ToolCalls[0].Arguments != `{"unit":"sshd"}` {
		t.Fatalf("unexpected tool_calls: %+v", resp.ToolCalls)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", resp.FinishReason)
	}
	if resp.Usage.PromptTokens != 120 || resp.Usage.CompletionTokens != 30 || resp.Usage.TotalTokens != 150 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	toolsSlice, ok := sawBody["tools"].([]any)
	if !ok || len(toolsSlice) != 2 {
		t.Fatalf("expected 2 forwarded tools, got %#v", sawBody["tools"])
	}
}

func TestOpenAICompatWithoutAPIKeyOmitsAuthorization(t *testing.T) {
	t.Parallel()

	var authHeaderPresent bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, authHeaderPresent = r.Header["Authorization"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"ollama-local","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	defer srv.Close()

	eng := newLoopbackTestEngine(t)
	resp, err := eng.Complete(context.Background(), CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "ping"}},
		Providers: []ProviderTarget{{ID: "ollama", Kind: ProviderOpenAICompat, BaseURL: srv.URL + "/v1", Model: "ollama-local"}},
	})
	if err != nil || !resp.OK || authHeaderPresent || resp.Usage.TotalTokens != 12 {
		t.Fatalf("unexpected result: ok=%v err=%v authPresent=%v usage=%+v", resp.OK, err, authHeaderPresent, resp.Usage)
	}
}

func TestProviderGuardrailsAndErrorClassification(t *testing.T) {
	t.Parallel()

	var redirectTargetHit atomic.Bool
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(redirectTarget.Close)

	redirectSrc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
	}))
	t.Cleanup(redirectSrc.Close)

	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Repeat("a", MaxResponseBytes+1024)))
	}))
	t.Cleanup(oversized.Close)

	malformed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{not-json`)
	}))
	t.Cleanup(malformed.Close)

	emptyChoices := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"x","choices":[]}`)
	}))
	t.Cleanup(emptyChoices.Close)

	const leakedKey = "super-secret-upstream-api-key-9988"
	echoesKey401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid api key `+leakedKey+`"}`)
	}))
	t.Cleanup(echoesKey401.Close)

	echoesKey500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `internal boom `+leakedKey)
	}))
	t.Cleanup(echoesKey500.Close)

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(1500 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)

	zero := 0
	cases := []struct {
		name      string
		target    ProviderTarget
		wantClass string
		wantCode  int
	}{
		{
			name:      "metadata link-local blocked",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: "http://169.254.169.254/v1", Model: "m", MaxRetries: &zero},
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "unspecified address blocked",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: "http://0.0.0.0:11434/v1", Model: "m", MaxRetries: &zero},
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "zoned ipv6 blocked",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: "http://[fe80::1%25eth0]:11434/v1", Model: "m", MaxRetries: &zero},
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "invalid scheme rejected",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: "file:///etc/passwd", Model: "m", MaxRetries: &zero},
			wantClass: ErrClassInvalidTarget,
		},
		{
			name:      "url userinfo rejected",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: "https://user:pass@example.com/v1", Model: "m", MaxRetries: &zero},
			wantClass: ErrClassInvalidTarget,
		},
		{
			name:      "control char in api key rejected",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: redirectSrc.URL, Model: "m", APIKey: "bad\r\nkey", MaxRetries: &zero},
			wantClass: ErrClassInvalidTarget,
		},
		{
			name:      "redirect never followed",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: redirectSrc.URL, Model: "m", MaxRetries: &zero},
			wantClass: ErrClassInvalidTarget,
			wantCode:  http.StatusFound,
		},
		{
			name:      "oversized response rejected",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: oversized.URL, Model: "m", MaxRetries: &zero},
			wantClass: ErrClassBadResponse,
			wantCode:  http.StatusOK,
		},
		{
			name:      "malformed json rejected",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: malformed.URL, Model: "m", MaxRetries: &zero},
			wantClass: ErrClassBadResponse,
			wantCode:  http.StatusOK,
		},
		{
			name:      "empty choices rejected",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: emptyChoices.URL, Model: "m", MaxRetries: &zero},
			wantClass: ErrClassBadResponse,
			wantCode:  http.StatusOK,
		},
		{
			name:      "401 never echoes api key or body",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: echoesKey401.URL, Model: "m", APIKey: leakedKey, MaxRetries: &zero},
			wantClass: ErrClassAuthError,
			wantCode:  http.StatusUnauthorized,
		},
		{
			name:      "500 never echoes api key or body",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: echoesKey500.URL, Model: "m", APIKey: leakedKey, MaxRetries: &zero},
			wantClass: ErrClassUpstreamError,
			wantCode:  http.StatusInternalServerError,
		},
		{
			name:      "anthropic missing key returns auth_error",
			target:    ProviderTarget{ID: "p1", Kind: ProviderAnthropic, BaseURL: "https://example.com", Model: "claude-test", MaxRetries: &zero},
			wantClass: ErrClassAuthError,
		},
		{
			name:      "timeout enforced at min clamp 1000ms",
			target:    ProviderTarget{ID: "p1", Kind: ProviderOpenAICompat, BaseURL: slow.URL, Model: "m", TimeoutMS: 100, MaxRetries: &zero},
			wantClass: ErrClassTimeout,
		},
	}

	eng := newLoopbackTestEngine(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp, err := eng.Complete(context.Background(), CompletionRequest{
				Messages:  []Message{{Role: "user", Content: "hello"}},
				Providers: []ProviderTarget{tc.target},
			})
			if err != nil {
				t.Fatalf("Complete returned validation error: %v", err)
			}
			if resp.OK {
				t.Fatalf("expected OK=false, got %+v", resp)
			}
			if resp.ErrorClass != tc.wantClass {
				t.Fatalf("error_class = %q, want %q; attempts=%+v", resp.ErrorClass, tc.wantClass, resp.Attempts)
			}
			if tc.wantCode != 0 && (len(resp.Attempts) != 1 || resp.Attempts[0].StatusCode != tc.wantCode) {
				t.Fatalf("unexpected attempts status code: %+v", resp.Attempts)
			}
			rawResp, _ := json.Marshal(resp)
			if strings.Contains(string(rawResp), leakedKey) || strings.Contains(string(rawResp), "internal boom") {
				t.Fatalf("response leaked upstream secret or raw error body: %s", string(rawResp))
			}
		})
	}
	if redirectTargetHit.Load() {
		t.Fatal("SSRF redirect target was hit")
	}

	// DNS resolving to link-local metadata must be blocked before dial.
	dnsBlockedEng, err := New(Config{
		Guard: NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("169.254.169.254")}, nil
		}),
	})
	if err != nil {
		t.Fatalf("New dnsBlockedEng: %v", err)
	}
	resp, err := dnsBlockedEng.Complete(context.Background(), CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		Providers: []ProviderTarget{{ID: "dns-ssrf", Kind: ProviderOpenAICompat, BaseURL: "https://metadata.example/v1", Model: "m", MaxRetries: &zero}},
	})
	if err != nil || resp.ErrorClass != ErrClassBlockedAddress {
		t.Fatalf("expected DNS blocked_address, got resp=%+v err=%v", resp, err)
	}

	// DNS empty result and lookup error map to upstream_error.
	dnsEmptyEng, _ := New(Config{
		Guard: NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
			return nil, nil
		}),
	})
	if r, e := dnsEmptyEng.Complete(context.Background(), CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		Providers: []ProviderTarget{{ID: "dns-empty", Kind: ProviderOpenAICompat, BaseURL: "https://empty.example/v1", Model: "m", MaxRetries: &zero}},
	}); e != nil || r.ErrorClass != ErrClassUpstreamError {
		t.Fatalf("expected upstream_error on empty DNS, got r=%+v e=%v", r, e)
	}

	dnsErrEng, _ := New(Config{
		Guard: NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
			return nil, net.UnknownNetworkError("boom")
		}),
	})
	if r, e := dnsErrEng.Complete(context.Background(), CompletionRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		Providers: []ProviderTarget{{ID: "dns-err", Kind: ProviderOpenAICompat, BaseURL: "https://err.example/v1", Model: "m", MaxRetries: &zero}},
	}); e != nil || r.ErrorClass != ErrClassUpstreamError {
		t.Fatalf("expected upstream_error on DNS error, got r=%+v e=%v", r, e)
	}

	if got := clampProviderTimeout(120000); got != MaxProviderTimeoutMS*time.Millisecond {
		t.Fatalf("upper clamp = %v, want %v", got, MaxProviderTimeoutMS*time.Millisecond)
	}
	if got := clampProviderTimeout(2500); got != 2500*time.Millisecond {
		t.Fatalf("mid timeout = %v, want 2.5s", got)
	}
	if got := buildOpenAIEndpoint("https://example.com/v1/chat/completions"); got != "https://example.com/v1/chat/completions" {
		t.Fatalf("buildOpenAIEndpoint = %q", got)
	}
	if got := classifyHTTPStatus(http.StatusBadRequest); got != ErrClassBadResponse {
		t.Fatalf("400 class = %q, want bad_response", got)
	}
	if got := classifyHTTPStatus(http.StatusForbidden); got != ErrClassAuthError {
		t.Fatalf("403 class = %q, want auth_error", got)
	}
	if got := classifyProviderError(nil); got != ErrClassNone {
		t.Fatalf("nil error class = %q, want empty", got)
	}
	if got := classifyProviderError(probeguardErrForTest()); got != ErrClassInvalidTarget {
		t.Fatalf("ErrInvalidURL class = %q, want invalid_target", got)
	}
}
