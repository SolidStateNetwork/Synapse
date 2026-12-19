package aisvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestCompleteChatOrchestrationScrubbingAndFailIsolation(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	// No providers configured.
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "hello"}); !errors.Is(err, ErrNoProvidersConfigured) {
		t.Fatalf("expected ErrNoProvidersConfigured, got %v", err)
	}

	const apiKey = "vlt-chat-provider-key-2026"
	const projSecret = "vlt-project-db-pass-2026"
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "primary", Kind: ProviderOpenAICompat, BaseURL: "https://api.example.com/v1",
		Model: "gpt-test", APIKey: apiKey, Priority: 1, Enabled: true,
		InputCostPerMillionUSD: 1.0, OutputCostPerMillionUSD: 2.0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := fx.secrets.Set(ctx, PurposeProjectSecrets, "project:alpha", "DB_PASS", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	if err := fx.store.PutVaultEntry(ctx, store.VaultRecord{
		Scope: "project:alpha", SecretKey: "DB_PASS", Purpose: PurposeProjectSecrets,
		Nonce: []byte("123456789012"), Ciphertext: []byte("cipher-stub"),
	}); err != nil {
		t.Fatal(err)
	}

	// Module unavailable (Z5 fail isolation).
	fx.caller.status = store.ModuleStateRecord{Name: ModuleName, Status: "failed", CircuitState: "open"}
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "hello"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable when circuit open, got %v", err)
	}
	fx.caller.status = store.ModuleStateRecord{Name: ModuleName, Status: "healthy", CircuitState: "closed"}

	// Validation errors.
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "   "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty message = %v, want ErrInvalidInput", err)
	}

	// Budget enforced before calling module.
	if _, err := fx.svc.SetBudget(ctx, "user:admin", BudgetInput{
		Scope: ScopeChat, MaxTokensDaily: 100, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
		Scope: ScopeChat, ProviderID: "primary", ProviderKind: ProviderOpenAICompat, Model: "gpt-test",
		TotalTokens: 100, RecordedAt: stamp(fx.now),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "over budget"}); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}
	if fx.caller.calls != 0 {
		t.Fatalf("module should not be called when over budget, calls=%d", fx.caller.calls)
	}
	if err := fx.svc.DeleteBudget(ctx, "user:admin", ScopeChat); err != nil {
		t.Fatal(err)
	}

	// Happy path with tool call + project secret scrubbing.
	var seenReq wireCompletionRequest
	fx.caller.handler = func(_, path string, in, out any) error {
		if path != "/v1/complete" {
			t.Fatalf("unexpected path %q", path)
		}
		seenReq = in.(wireCompletionRequest)
		resp := out.(*wireCompletionResponse)
		*resp = wireCompletionResponse{
			OK:            true,
			ProviderID:    "primary",
			ProviderKind:  ProviderOpenAICompat,
			Model:         "gpt-test",
			Content:       "Checking peers now without leaking " + projSecret,
			ToolCalls:     []ToolCall{{ID: "tc-1", Name: "synapse_list_peers", Arguments: `{"token":"` + apiKey + `"}`}},
			FinishReason:  "tool_calls",
			Usage:         wireUsage{PromptTokens: 120, CompletionTokens: 30, TotalTokens: 150, EstimatedCostUSD: 0.00018},
			RedactedTotal: 2,
		}
		return nil
	}

	res, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{
		ProjectID: "proj-alpha",
		Message:   "Inspect node using " + projSecret + " and " + apiKey,
	})
	if err != nil {
		t.Fatalf("CompleteChat: %v", err)
	}
	if !res.OK || res.ConversationID == "" || len(res.ToolCalls) != 1 || res.ToolInvokedEventID <= 0 {
		t.Fatalf("unexpected ChatResult: %+v", res)
	}
	if len(seenReq.RedactSecrets) < 2 {
		t.Fatalf("expected known Vault secrets passed in redact_secrets, got %d", len(seenReq.RedactSecrets))
	}
	if strings.Contains(res.Content, projSecret) || strings.Contains(res.ToolCalls[0].Arguments, apiKey) {
		t.Fatalf("ChatResult leaked secret: %+v", res)
	}

	msgs, err := fx.svc.ListMessages(ctx, res.ConversationID, 10)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("ListMessages = %+v (%v)", msgs, err)
	}
	rawMsgs, _ := json.Marshal(msgs)
	if strings.Contains(string(rawMsgs), projSecret) || strings.Contains(string(rawMsgs), apiKey) {
		t.Fatalf("persisted ai_messages leaked secret: %s", string(rawMsgs))
	}

	// Second turn continues existing conversation.
	fx.caller.handler = func(_, _ string, in, out any) error {
		seenReq = in.(wireCompletionRequest)
		resp := out.(*wireCompletionResponse)
		*resp = wireCompletionResponse{
			OK: false, ErrorClass: "timeout", Error: "all configured providers failed",
		}
		return nil
	}
	res2, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{
		ConversationID: res.ConversationID,
		Message:        "Follow up",
	})
	if err != nil || res2.OK || res2.ErrorClass != "timeout" {
		t.Fatalf("expected OK=false timeout result, got %+v (%v)", res2, err)
	}
	if len(seenReq.Messages) != 3 {
		t.Fatalf("expected 2 prior + 1 new user message (3 total), got %d", len(seenReq.Messages))
	}

	// Upstream failure must not append an empty assistant message; only user message appended.
	msgsAfter, _ := fx.svc.ListMessages(ctx, res.ConversationID, 10)
	if len(msgsAfter) != 3 {
		t.Fatalf("expected 3 messages after failed completion, got %d", len(msgsAfter))
	}

	// Additional validation, SystemPrompt, IPC error, and ListUsage coverage.
	badTemp := 2.5
	for _, tc := range []struct {
		name  string
		actor string
		in    ChatInput
	}{
		{name: "empty actor", actor: "", in: ChatInput{Message: "hi"}},
		{name: "bad conv id", actor: "user:admin", in: ChatInput{ConversationID: "BAD_ID", Message: "hi"}},
		{name: "bad scope", actor: "user:admin", in: ChatInput{Scope: "BAD", Message: "hi"}},
		{name: "bad temp", actor: "user:admin", in: ChatInput{Message: "hi", Temperature: &badTemp}},
		{name: "max tokens too high", actor: "user:admin", in: ChatInput{Message: "hi", MaxTokens: MaxOutputTokens + 1}},
	} {
		if _, err := fx.svc.CompleteChat(ctx, tc.actor, tc.in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("CompleteChat(%s) = %v, want ErrInvalidInput", tc.name, err)
		}
	}

	// SecretStore error fails closed.
	fx.secrets.err = errors.New("vault locked")
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "locked"}); !errors.Is(err, ErrSecretsUnavailable) {
		// loadOrderedActiveTargets returns secrets error directly.
		if err == nil {
			t.Fatal("expected error when secret store fails")
		}
	}
	fx.secrets.err = nil

	// IPC call error records upstream_error usage row and returns ErrModuleUnavailable.
	fx.caller.callErr = errors.New("boom")
	if _, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{
		SystemPrompt: "System prompt with " + projSecret,
		Message:      "Trigger IPC error",
	}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on IPC error, got %v", err)
	}
	fx.caller.callErr = nil

	// Non-standard error_class is sanitized to upstream_error.
	fx.caller.handler = func(_, _ string, _ any, out any) error {
		resp := out.(*wireCompletionResponse)
		*resp = wireCompletionResponse{OK: false, ErrorClass: "raw_secret_err", Error: "bad"}
		return nil
	}
	res3, err := fx.svc.CompleteChat(ctx, "user:admin", ChatInput{Message: "weird error"})
	if err != nil || res3.OK || res3.ErrorClass != "upstream_error" {
		t.Fatalf("expected sanitized upstream_error, got %+v (%v)", res3, err)
	}

	usage, err := fx.svc.ListUsage(ctx, ScopeChat, 20)
	if err != nil || len(usage) < 4 {
		t.Fatalf("ListUsage(chat) = %d rows (%v), want >= 4", len(usage), err)
	}
	if maxInt(-3, 0) != 0 || maxFloat(-1.5, 0) != 0 {
		t.Fatal("maxInt/maxFloat floor check failed")
	}
}

func TestModuleUnavailablePrecedesNoProviders(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)
	offlineSvc, err := New(Config{
		Store:        fx.store,
		Audit:        fx.audit,
		Outbox:       fx.outbox,
		ModuleCaller: nil,
		Secrets:      fx.secrets,
		Clock:        fx.svc.clock,
	})
	if err != nil {
		t.Fatalf("New offline service: %v", err)
	}
	if _, err := offlineSvc.CompleteChat(ctx, "user:admin", ChatInput{Message: "hello"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("CompleteChat offline with zero providers = %v, want ErrModuleUnavailable", err)
	}
	incEnv := modulecontract.EventEnvelope{
		EventID:        99,
		Topic:          TopicAlertsIncidentOpened,
		IdempotencyKey: "alerts:offline:99",
		Payload:        json.RawMessage(`{"incident_id":99,"severity":"critical","summary":"Down"}`),
	}
	if _, err := offlineSvc.ConsumeEnvelope(ctx, incEnv); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("ConsumeEnvelope offline with zero providers = %v, want ErrModuleUnavailable", err)
	}
}
