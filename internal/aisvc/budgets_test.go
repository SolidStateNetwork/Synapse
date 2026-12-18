package aisvc

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestBudgetsCRUDValidationAndEnforcement(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	badBudgets := []BudgetInput{
		{Scope: "INVALID", Enabled: true},
		{Scope: "global", MaxTokensDaily: -1, Enabled: true},
		{Scope: "global", MaxCostUSDDaily: -0.01, Enabled: true},
		{Scope: "global", MaxCostUSDDaily: math.NaN(), Enabled: true},
		{Scope: "global", MaxRequestsPerMin: -1, Enabled: true},
	}
	for _, b := range badBudgets {
		if _, err := fx.svc.SetBudget(ctx, "user:admin", b); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("SetBudget(%+v) = %v, want ErrInvalidInput", b, err)
		}
	}

	if _, err := fx.svc.SetBudget(ctx, "user:admin", BudgetInput{
		Scope: ScopeGlobal, MaxTokensDaily: 1000, MaxCostUSDDaily: 0.50, MaxRequestsPerMin: 2, Enabled: true,
	}); err != nil {
		t.Fatalf("SetBudget global: %v", err)
	}
	if _, err := fx.svc.SetBudget(ctx, "user:admin", BudgetInput{
		Scope: ScopeChat, MaxTokensDaily: 400, MaxCostUSDDaily: 0.20, MaxRequestsPerMin: 0, Enabled: true,
	}); err != nil {
		t.Fatalf("SetBudget chat: %v", err)
	}
	if _, err := fx.svc.SetBudget(ctx, "user:admin", BudgetInput{
		Scope: ScopeTriage, MaxTokensDaily: 10, Enabled: false,
	}); err != nil {
		t.Fatalf("SetBudget triage disabled: %v", err)
	}

	if err := fx.svc.CheckBudget(ctx, ScopeChat); err != nil {
		t.Fatalf("initial CheckBudget(chat) failed: %v", err)
	}
	if err := fx.svc.CheckBudget(ctx, ScopeTriage); err != nil {
		t.Fatalf("disabled triage budget should pass: %v", err)
	}

	// Insert 2 requests in the last 60s -> hits global MaxRequestsPerMin=2.
	for i := 0; i < 2; i++ {
		if _, err := fx.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
			Scope: ScopeChat, ProviderID: "p1", ProviderKind: ProviderOpenAICompat, Model: "m1",
			PromptTokens: 50, CompletionTokens: 50, TotalTokens: 100, EstimatedCostUSD: 0.02,
			RecordedAt: stamp(fx.now.Add(-time.Duration(10*i) * time.Second)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fx.svc.CheckBudget(ctx, ScopeChat); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on 3rd req/min, got %v", err)
	}

	// Advance 2 minutes -> per-minute rate limit clears, 200/400 chat tokens used.
	fx.now = fx.now.Add(2 * time.Minute)
	if err := fx.svc.CheckBudget(ctx, ScopeChat); err != nil {
		t.Fatalf("expected rate limit cleared after 2m, got %v", err)
	}

	// Add 250 chat tokens -> exceeds scoped chat MaxTokensDaily=400 (still under global 1000).
	if _, err := fx.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
		Scope: ScopeChat, ProviderID: "p1", ProviderKind: ProviderOpenAICompat, Model: "m1",
		PromptTokens: 150, CompletionTokens: 100, TotalTokens: 250, EstimatedCostUSD: 0.05,
		RecordedAt: stamp(fx.now.Add(-time.Minute)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.CheckBudget(ctx, ScopeChat); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded on chat tokens, got %v", err)
	}
	// Triage still allowed because global tokens (450 < 1000) and cost (0.09 < 0.50).
	if err := fx.svc.CheckBudget(ctx, ScopeTriage); err != nil {
		t.Fatalf("expected triage still allowed, got %v", err)
	}

	// Push global daily cost >= 0.50.
	if _, err := fx.store.InsertAIProviderUsage(ctx, store.AIProviderUsageRecord{
		Scope: ScopeTriage, ProviderID: "p1", ProviderKind: ProviderOpenAICompat, Model: "m1",
		PromptTokens: 10, CompletionTokens: 10, TotalTokens: 20, EstimatedCostUSD: 0.45,
		RecordedAt: stamp(fx.now.Add(-90 * time.Second)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.CheckBudget(ctx, ScopeTriage); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded on global daily cost, got %v", err)
	}

	// Advance past midnight UTC -> daily counters reset.
	fx.now = fx.now.Add(24 * time.Hour)
	if err := fx.svc.CheckBudget(ctx, ScopeChat); err != nil {
		t.Fatalf("expected budget reset next UTC day, got %v", err)
	}

	all, err := fx.svc.ListBudgets(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("ListBudgets = %+v (%v)", all, err)
	}
	got, err := fx.svc.GetBudget(ctx, ScopeGlobal)
	if err != nil || got.MaxTokensDaily != 1000 {
		t.Fatalf("GetBudget = %+v (%v)", got, err)
	}
	if err := fx.svc.DeleteBudget(ctx, "user:admin", ScopeTriage); err != nil {
		t.Fatalf("DeleteBudget: %v", err)
	}
	if err := fx.svc.DeleteBudget(ctx, "user:admin", ScopeTriage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteBudget = %v, want ErrNotFound", err)
	}
	if _, err := fx.svc.SetBudget(ctx, "", BudgetInput{Scope: ScopeGlobal}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SetBudget bad actor = %v, want ErrInvalidInput", err)
	}
	if _, err := fx.svc.GetBudget(ctx, "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetBudget bad scope = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.DeleteBudget(ctx, "", ScopeGlobal); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteBudget bad actor = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.DeleteBudget(ctx, "user:admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DeleteBudget bad scope = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.CheckBudget(ctx, "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CheckBudget bad scope = %v, want ErrInvalidInput", err)
	}
}
