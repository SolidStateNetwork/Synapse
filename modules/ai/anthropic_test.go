package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicMessagesAndToolUseMapping(t *testing.T) {
	t.Parallel()

	for _, baseSuffix := range []string{"", "/v1", "/v1/messages"} {
		t.Run("suffix_"+strings.ReplaceAll(baseSuffix, "/", "_"), func(t *testing.T) {
			t.Parallel()

			var sawPath, sawKey, sawVersion string
			var sawBody map[string]any

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sawPath = r.URL.Path
				sawKey = r.Header.Get("x-api-key")
				sawVersion = r.Header.Get("anthropic-version")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &sawBody)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{
					"model": "claude-test",
					"stop_reason": "tool_use",
					"content": [
						{"type": "text", "text": "Inspecting now."},
						{"type": "tool_use", "id": "tu_1", "name": "read_logs", "input": {"limit": 20}}
					],
					"usage": {
						"input_tokens": 50,
						"cache_creation_input_tokens": 10,
						"cache_read_input_tokens": 40,
						"output_tokens": 25
					}
				}`)
			}))
			defer srv.Close()

			eng := newLoopbackTestEngine(t)
			zero := 0
			resp, err := eng.Complete(context.Background(), CompletionRequest{
				Messages: []Message{
					{Role: "system", Content: "System rule one."},
					{Role: "user", Content: "Show logs"},
					{
						Role:    "assistant",
						Content: "Checking.",
						ToolCalls: []ToolCall{
							{ID: "tu_0", Name: "list_nodes", Arguments: `{"filter":"all"}`},
						},
					},
					{Role: "tool", ToolCallID: "tu_0", Content: "node-1"},
					{Role: "tool", ToolCallID: "tu_0b", Content: "node-2"},
				},
				Tools: []ToolDefinition{
					{
						Type: "function",
						Function: &ToolFunctionSpec{
							Name:        "read_logs",
							Description: "Read logs",
							Parameters:  map[string]any{"type": "object"},
						},
					},
				},
				Providers: []ProviderTarget{
					{
						ID:                      "anthropic-primary",
						Kind:                    ProviderAnthropic,
						BaseURL:                 srv.URL + baseSuffix,
						Model:                   "claude-test",
						APIKey:                  "ant-test-key",
						MaxRetries:              &zero,
						InputCostPerMillionUSD:  3.0,
						OutputCostPerMillionUSD: 15.0,
					},
				},
			})
			if err != nil {
				t.Fatalf("Complete unexpected error: %v", err)
			}
			if !resp.OK || resp.ProviderID != "anthropic-primary" || resp.ProviderKind != ProviderAnthropic {
				t.Fatalf("unexpected response: %+v", resp)
			}
			if sawPath != "/v1/messages" {
				t.Fatalf("path = %q, want /v1/messages", sawPath)
			}
			if sawKey != "ant-test-key" {
				t.Fatalf("x-api-key = %q, want ant-test-key", sawKey)
			}
			if sawVersion != "2023-06-01" {
				t.Fatalf("anthropic-version = %q, want 2023-06-01", sawVersion)
			}
			if sawBody["system"] != "System rule one." {
				t.Fatalf("system = %#v, want System rule one.", sawBody["system"])
			}
			if int(sawBody["max_tokens"].(float64)) != 1024 {
				t.Fatalf("default max_tokens = %#v, want 1024", sawBody["max_tokens"])
			}
			if resp.Content != "Inspecting now." || resp.FinishReason != "tool_use" {
				t.Fatalf("unexpected content/finish: %q / %q", resp.Content, resp.FinishReason)
			}
			if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "tu_1" || resp.ToolCalls[0].Name != "read_logs" || resp.ToolCalls[0].Arguments != `{"limit":20}` {
				t.Fatalf("unexpected tool calls: %+v", resp.ToolCalls)
			}
			if resp.Usage.PromptTokens != 100 || resp.Usage.CompletionTokens != 25 || resp.Usage.TotalTokens != 125 {
				t.Fatalf("unexpected usage: %+v", resp.Usage)
			}
			// (100*3 + 25*15)/1_000_000 = 0.000675
			if resp.Usage.EstimatedCostUSD != 0.000675 {
				t.Fatalf("estimated_cost_usd = %.8f, want 0.000675", resp.Usage.EstimatedCostUSD)
			}
		})
	}

	t.Run("empty content and malformed json return bad_response", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{`{"model":"c","content":[]}`, `{bad-json`} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			eng := newLoopbackTestEngine(t)
			zero := 0
			resp, err := eng.Complete(context.Background(), CompletionRequest{
				Messages:  []Message{{Role: "user", Content: "hi"}},
				Providers: []ProviderTarget{{ID: "a", Kind: ProviderAnthropic, BaseURL: srv.URL, Model: "c", APIKey: "k", MaxRetries: &zero}},
			})
			srv.Close()
			if err != nil || resp.OK || resp.ErrorClass != ErrClassBadResponse {
				t.Fatalf("body=%s expected bad_response, got resp=%+v err=%v", body, resp, err)
			}
		}
	})
}
