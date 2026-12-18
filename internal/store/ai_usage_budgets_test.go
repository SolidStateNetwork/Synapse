package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestAIProviderUsageAndRollingWindowSum(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	emptySum, err := st.SumAIUsageSince(ctx, "global", "2026-12-19T00:00:00Z")
	if err != nil || emptySum.RequestCount != 0 || emptySum.TotalTokens != 0 || emptySum.EstimatedCostUSD != 0 {
		t.Fatalf("empty SumAIUsageSince = %+v (%v)", emptySum, err)
	}
	emptyList, err := st.ListAIProviderUsage(ctx, "", 0)
	if err != nil || emptyList == nil || len(emptyList) != 0 {
		t.Fatalf("empty ListAIProviderUsage = %#v (%v)", emptyList, err)
	}

	rows := []AIProviderUsageRecord{
		{
			ConversationID: "c-old", Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "m1",
			PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150, EstimatedCostUSD: 0.05,
			RecordedAt: "2026-12-18T23:59:59Z",
		},
		{
			ConversationID: "c-1", Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "m1",
			PromptTokens: 200, CompletionTokens: 100, TotalTokens: 300, EstimatedCostUSD: 0.12,
			RecordedAt: "2026-12-19T00:10:00Z",
		},
		{
			ConversationID: "", Scope: "triage", ProviderID: "p2", ProviderKind: "anthropic", Model: "m2",
			PromptTokens: 80, CompletionTokens: 20, TotalTokens: 100, EstimatedCostUSD: 0.03,
			ErrorClass: "", RecordedAt: "2026-12-19T00:10:30Z",
		},
		{
			ConversationID: "c-2", Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "m1",
			ErrorClass: "timeout", RecordedAt: "2026-12-19T00:10:50Z",
		},
	}
	for _, r := range rows {
		inserted, err := st.InsertAIProviderUsage(ctx, r)
		if err != nil || inserted.ID <= 0 {
			t.Fatalf("InsertAIProviderUsage failed: %+v (%v)", inserted, err)
		}
	}

	globalSum, err := st.SumAIUsageSince(ctx, "global", "2026-12-19T00:00:00Z")
	if err != nil {
		t.Fatalf("SumAIUsageSince global: %v", err)
	}
	if globalSum.RequestCount != 3 || globalSum.PromptTokens != 280 || globalSum.CompletionTokens != 120 || globalSum.TotalTokens != 400 || math.Abs(globalSum.EstimatedCostUSD-0.15) > 1e-9 {
		t.Fatalf("unexpected globalSum = %+v", globalSum)
	}

	chatSum, err := st.SumAIUsageSince(ctx, "chat", "2026-12-19T00:00:00Z")
	if err != nil {
		t.Fatalf("SumAIUsageSince chat: %v", err)
	}
	if chatSum.RequestCount != 2 || chatSum.TotalTokens != 300 || math.Abs(chatSum.EstimatedCostUSD-0.12) > 1e-9 {
		t.Fatalf("unexpected chatSum = %+v", chatSum)
	}

	minuteSum, err := st.SumAIUsageSince(ctx, "", "2026-12-19T00:10:20Z")
	if err != nil || minuteSum.RequestCount != 2 || minuteSum.TotalTokens != 100 {
		t.Fatalf("unexpected minuteSum = %+v (%v)", minuteSum, err)
	}

	listedAll, err := st.ListAIProviderUsage(ctx, "", 999)
	if err != nil || len(listedAll) != 4 || listedAll[0].ErrorClass != "timeout" {
		t.Fatalf("unexpected ListAIProviderUsage all = %+v (%v)", listedAll, err)
	}
	listedTriage, err := st.ListAIProviderUsage(ctx, "triage", 10)
	if err != nil || len(listedTriage) != 1 || listedTriage[0].Scope != "triage" {
		t.Fatalf("unexpected ListAIProviderUsage triage = %+v (%v)", listedTriage, err)
	}
}

func TestAIBudgetsUpsertGetListDeleteAndCap(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	empty, err := st.ListAIBudgets(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListAIBudgets = %#v (%v)", empty, err)
	}
	if _, err := st.GetAIBudget(ctx, "global"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAIBudget missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteAIBudget(ctx, "global"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteAIBudget missing = %v, want ErrNotFound", err)
	}

	bGlobal := AIBudgetRecord{
		Scope: "global", MaxTokensDaily: 10000, MaxCostUSDDaily: 2.5, MaxRequestsPerMin: 20,
		Enabled: true, UpdatedAt: "2026-12-19T00:00:00Z",
	}
	if err := st.UpsertAIBudget(ctx, bGlobal); err != nil {
		t.Fatalf("UpsertAIBudget global: %v", err)
	}
	bChat := AIBudgetRecord{
		Scope: "chat", MaxTokensDaily: 5000, MaxCostUSDDaily: 1.0, MaxRequestsPerMin: 10,
		Enabled: false, UpdatedAt: "2026-12-19T00:00:00Z",
	}
	if err := st.UpsertAIBudget(ctx, bChat); err != nil {
		t.Fatalf("UpsertAIBudget chat: %v", err)
	}

	bGlobal.MaxTokensDaily = 20000
	bGlobal.UpdatedAt = "2026-12-19T01:00:00Z"
	if err := st.UpsertAIBudget(ctx, bGlobal); err != nil {
		t.Fatalf("UpsertAIBudget update: %v", err)
	}
	got, err := st.GetAIBudget(ctx, "global")
	if err != nil || got.MaxTokensDaily != 20000 || !got.Enabled {
		t.Fatalf("GetAIBudget = %+v (%v)", got, err)
	}
	list, err := st.ListAIBudgets(ctx)
	if err != nil || len(list) != 2 || list[0].Scope != "chat" || list[1].Scope != "global" {
		t.Fatalf("ListAIBudgets = %+v (%v)", list, err)
	}
	if err := st.DeleteAIBudget(ctx, "chat"); err != nil {
		t.Fatalf("DeleteAIBudget chat: %v", err)
	}
}

func TestAIMCPKeysLifecycleHashOnlyAndClosedDB(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	empty, err := st.ListAIMCPKeys(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListAIMCPKeys = %#v (%v)", empty, err)
	}
	if _, err := st.GetAIMCPKey(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAIMCPKey missing = %v, want ErrNotFound", err)
	}
	if _, err := st.GetAIMCPKeyByHash(ctx, sha256Hex("missing")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAIMCPKeyByHash missing = %v, want ErrNotFound", err)
	}
	if err := st.TouchAIMCPKey(ctx, "missing", "2026-12-19T01:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TouchAIMCPKey missing = %v, want ErrNotFound", err)
	}
	if err := st.RevokeAIMCPKey(ctx, "missing", "2026-12-19T01:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RevokeAIMCPKey missing = %v, want ErrNotFound", err)
	}

	hash1 := sha256Hex("syn_mcp_synthetic_key_one")
	exp := "2027-01-01T00:00:00Z"
	k1 := AIMCPKeyRecord{
		ID: "key-1", Label: "CLI Read", KeyHashSHA256: hash1,
		Scopes: []string{"read"}, CreatedBy: "user:admin", ExpiresAt: &exp,
		CreatedAt: "2026-12-19T00:00:00Z",
	}
	if err := st.InsertAIMCPKey(ctx, k1); err != nil {
		t.Fatalf("InsertAIMCPKey k1: %v", err)
	}
	if err := st.InsertAIMCPKey(ctx, k1); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate id InsertAIMCPKey = %v, want ErrConflict", err)
	}
	dupHash := k1
	dupHash.ID = "key-dup-hash"
	if err := st.InsertAIMCPKey(ctx, dupHash); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate hash InsertAIMCPKey = %v, want ErrConflict", err)
	}

	hash2 := sha256Hex("syn_mcp_synthetic_key_two")
	if err := st.InsertAIMCPKey(ctx, AIMCPKeyRecord{
		ID: "key-2", Label: "Admin Key", KeyHashSHA256: hash2,
		Scopes: []string{"read", "execute", "admin"}, CreatedBy: "user:admin",
		CreatedAt: "2026-12-19T00:05:00Z",
	}); err != nil {
		t.Fatalf("InsertAIMCPKey k2: %v", err)
	}

	got, err := st.GetAIMCPKeyByHash(ctx, hash1)
	if err != nil || got.ID != "key-1" || got.ExpiresAt == nil || *got.ExpiresAt != exp {
		t.Fatalf("GetAIMCPKeyByHash = %+v (%v)", got, err)
	}
	rawJSON, _ := json.Marshal(got)
	if strings.Contains(string(rawJSON), hash1) || strings.Contains(string(rawJSON), "key_hash") {
		t.Fatalf("AIMCPKeyRecord JSON leaked hash: %s", string(rawJSON))
	}

	if err := st.TouchAIMCPKey(ctx, "key-1", "2026-12-19T00:10:00Z"); err != nil {
		t.Fatalf("TouchAIMCPKey: %v", err)
	}
	if err := st.RevokeAIMCPKey(ctx, "key-1", "2026-12-19T00:20:00Z"); err != nil {
		t.Fatalf("RevokeAIMCPKey: %v", err)
	}
	// Second revoke preserves original revoked_at timestamp via COALESCE.
	if err := st.RevokeAIMCPKey(ctx, "key-1", "2026-12-19T00:30:00Z"); err != nil {
		t.Fatalf("RevokeAIMCPKey repeat: %v", err)
	}
	after, err := st.GetAIMCPKey(ctx, "key-1")
	if err != nil || after.LastUsedAt == nil || *after.LastUsedAt != "2026-12-19T00:10:00Z" ||
		after.RevokedAt == nil || *after.RevokedAt != "2026-12-19T00:20:00Z" {
		t.Fatalf("GetAIMCPKey after touch/revoke = %+v (%v)", after, err)
	}

	listed, err := st.ListAIMCPKeys(ctx)
	if err != nil || len(listed) != 2 || listed[0].ID != "key-2" || listed[1].ID != "key-1" {
		t.Fatalf("ListAIMCPKeys ordering = %+v (%v)", listed, err)
	}

	for i := 2; i < MaxAIMCPKeys; i++ {
		id := fmt.Sprintf("kcap-%03d", i)
		if err := st.InsertAIMCPKey(ctx, AIMCPKeyRecord{
			ID: id, Label: "Cap", KeyHashSHA256: sha256Hex("k-" + id),
			Scopes: []string{"read"}, CreatedBy: "user:admin", CreatedAt: "2026-12-19T00:00:00Z",
		}); err != nil {
			t.Fatalf("InsertAIMCPKey %d: %v", i, err)
		}
	}
	if err := st.InsertAIMCPKey(ctx, AIMCPKeyRecord{
		ID: "kcap-overflow", Label: "Overflow", KeyHashSHA256: sha256Hex("overflow"),
		Scopes: []string{"read"}, CreatedBy: "user:admin", CreatedAt: "2026-12-19T00:00:00Z",
	}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("201st InsertAIMCPKey = %v, want ErrCapacityExceeded", err)
	}

	// Closed DB error paths.
	_ = st.Close()
	if err := st.InsertAIConversation(ctx, AIConversationRecord{ID: "x"}); err == nil {
		t.Fatal("expected error on closed InsertAIConversation")
	}
	if _, _, err := st.EnsureAIConversation(ctx, AIConversationRecord{ID: "x"}); err == nil {
		t.Fatal("expected error on closed EnsureAIConversation")
	}
	if _, err := st.GetAIConversation(ctx, "x"); err == nil {
		t.Fatal("expected error on closed GetAIConversation")
	}
	if _, err := st.ListAIConversations(ctx, "", 10); err == nil {
		t.Fatal("expected error on closed ListAIConversations")
	}
	if err := st.UpdateAIConversationTitle(ctx, "x", "t", "2026-12-19T00:00:00Z"); err == nil {
		t.Fatal("expected error on closed UpdateAIConversationTitle")
	}
	if err := st.DeleteAIConversation(ctx, "x"); err == nil {
		t.Fatal("expected error on closed DeleteAIConversation")
	}
	if _, err := st.InsertAIMessage(ctx, AIMessageRecord{ConversationID: "x"}); err == nil {
		t.Fatal("expected error on closed InsertAIMessage")
	}
	if _, err := st.ListAIMessages(ctx, "x", 10); err == nil {
		t.Fatal("expected error on closed ListAIMessages")
	}
	if _, err := st.InsertAIProviderUsage(ctx, AIProviderUsageRecord{}); err == nil {
		t.Fatal("expected error on closed InsertAIProviderUsage")
	}
	if _, err := st.ListAIProviderUsage(ctx, "", 10); err == nil {
		t.Fatal("expected error on closed ListAIProviderUsage")
	}
	if _, err := st.SumAIUsageSince(ctx, "global", "2026-12-19T00:00:00Z"); err == nil {
		t.Fatal("expected error on closed SumAIUsageSince")
	}
	if err := st.UpsertAIBudget(ctx, AIBudgetRecord{Scope: "global"}); err == nil {
		t.Fatal("expected error on closed UpsertAIBudget")
	}
	if _, err := st.GetAIBudget(ctx, "global"); err == nil {
		t.Fatal("expected error on closed GetAIBudget")
	}
	if _, err := st.ListAIBudgets(ctx); err == nil {
		t.Fatal("expected error on closed ListAIBudgets")
	}
	if err := st.DeleteAIBudget(ctx, "global"); err == nil {
		t.Fatal("expected error on closed DeleteAIBudget")
	}
	if err := st.InsertAIMCPKey(ctx, AIMCPKeyRecord{ID: "x"}); err == nil {
		t.Fatal("expected error on closed InsertAIMCPKey")
	}
	if _, err := st.GetAIMCPKey(ctx, "x"); err == nil {
		t.Fatal("expected error on closed GetAIMCPKey")
	}
	if _, err := st.GetAIMCPKeyByHash(ctx, hash1); err == nil {
		t.Fatal("expected error on closed GetAIMCPKeyByHash")
	}
	if _, err := st.ListAIMCPKeys(ctx); err == nil {
		t.Fatal("expected error on closed ListAIMCPKeys")
	}
	if err := st.TouchAIMCPKey(ctx, "x", "2026-12-19T00:00:00Z"); err == nil {
		t.Fatal("expected error on closed TouchAIMCPKey")
	}
	if err := st.RevokeAIMCPKey(ctx, "x", "2026-12-19T00:00:00Z"); err == nil {
		t.Fatal("expected error on closed RevokeAIMCPKey")
	}
}
