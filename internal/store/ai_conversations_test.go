package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestMigration0009FreshUpgradeCascadeAndChecksums(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v9", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v9 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 9 {
			t.Fatalf("applied migrations = %d (LatestSchemaVersion=%d), want >= 9", len(applied), LatestSchemaVersion)
		}
		if applied[8].Version != 9 || applied[8].Name != "p5_ai" {
			t.Fatalf("unexpected v9 migration metadata: %+v", applied[8])
		}

		for _, tbl := range []string{
			"ai_conversations",
			"ai_messages",
			"ai_provider_usage",
			"ai_budgets",
			"ai_mcp_keys",
		} {
			var tblCount int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`,
				tbl,
			).Scan(&tblCount); err != nil || tblCount != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, tblCount, err)
			}
		}

		for _, idx := range []string{
			"idx_ai_conversations_updated",
			"idx_ai_messages_conversation_id",
			"idx_ai_provider_usage_scope_recorded",
			"idx_ai_provider_usage_recorded",
			"idx_ai_mcp_keys_hash",
		} {
			var idxCount int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`,
				idx,
			).Scan(&idxCount); err != nil || idxCount != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, idxCount, err)
			}
		}

		forbidden := map[string]bool{
			"api_key": true, "raw_key": true, "plaintext_key": true,
			"secret": true, "secrets": true, "prompt": true,
			"messages": true, "token": true, "password": true,
		}
		for _, tbl := range []string{"ai_provider_usage", "ai_budgets", "ai_mcp_keys"} {
			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatalf("pragma table_info(%s): %v", tbl, err)
			}
			for rows.Next() {
				var cid, notNull, pk int
				var name, colType string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
					_ = rows.Close()
					t.Fatalf("scan column: %v", err)
				}
				if forbidden[name] {
					_ = rows.Close()
					t.Fatalf("forbidden secret/prompt column %q in %s", name, tbl)
				}
			}
			_ = rows.Close()
		}
	})

	t.Run("upgrade-v8-to-v9-preserves-existing-rows-and-verifies-checksum", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), DefaultDBFilename)
		migs, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatalf("load migrations: %v", err)
		}
		if len(migs) != LatestSchemaVersion {
			t.Fatalf("loaded %d migrations, want %d", len(migs), LatestSchemaVersion)
		}

		rawDB, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatalf("open raw v8 db: %v", err)
		}
		if err := ApplyMigrations(ctx, rawDB, migs[:8]); err != nil {
			_ = rawDB.Close()
			t.Fatalf("apply v1..v8: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO health_monitors(id,name,kind,target,interval_s,timeout_ms,expected_status,enabled,created_at,updated_at)
			 VALUES ('mon-v8','Legacy V8 Monitor','http','https://example.com',60,3000,200,1,'2026-12-18T00:00:00Z','2026-12-18T00:00:00Z')`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v8 health monitor: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO alert_rules(id,name,enabled,event_types_json,severities_json,entity_filter,channels_json,quiet_hours_json,escalation_json,created_at,updated_at)
			 VALUES ('rule-v8','Legacy V8 Rule',1,'["health.check.down"]','["critical"]','','["webhook"]','','[]','2026-12-18T00:00:00Z','2026-12-18T00:00:00Z')`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v8 alert rule: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO log_saved_queries(id,name,source,target,level,contains,limit_lines,created_by,created_at,updated_at)
			 VALUES ('qry-v8','Legacy V8 Query','docker','synapse-core','error','',100,'user:admin','2026-12-18T00:00:00Z','2026-12-18T00:00:00Z')`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v8 log saved query: %v", err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatalf("close raw v8 db: %v", err)
		}

		st, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("upgrade v8 -> v9 failed: %v", err)
		}
		defer st.Close()

		if mon, err := st.GetHealthMonitor(ctx, "mon-v8"); err != nil || mon.Name != "Legacy V8 Monitor" {
			t.Fatalf("v8 health monitor not preserved: %+v (%v)", mon, err)
		}
		if rule, err := st.GetAlertRule(ctx, "rule-v8"); err != nil || rule.Name != "Legacy V8 Rule" {
			t.Fatalf("v8 alert rule not preserved: %+v (%v)", rule, err)
		}
		if qry, err := st.GetLogSavedQuery(ctx, "qry-v8"); err != nil || qry.Name != "Legacy V8 Query" {
			t.Fatalf("v8 log saved query not preserved: %+v (%v)", qry, err)
		}

		if err := st.InsertAIConversation(ctx, AIConversationRecord{
			ID:        "conv-after-v9",
			ProjectID: "demo",
			Title:     "Post-upgrade chat",
			CreatedBy: "user:admin",
			CreatedAt: "2026-12-19T00:00:00Z",
			UpdatedAt: "2026-12-19T00:00:00Z",
		}); err != nil {
			t.Fatalf("InsertAIConversation after v9 upgrade: %v", err)
		}
		if _, err := st.InsertAIMessage(ctx, AIMessageRecord{
			ConversationID: "conv-after-v9",
			Role:           "user",
			Content:        "hello",
			CreatedAt:      "2026-12-19T00:00:01Z",
		}); err != nil {
			t.Fatalf("InsertAIMessage after v9 upgrade: %v", err)
		}

		tampered := append([]Migration{}, migs...)
		tampered[8].Checksum = "tampered-v9-checksum"
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on v9 tamper, got %v", err)
		}
	})

	t.Run("sql-check-constraints", func(t *testing.T) {
		st := openTestStore(t)
		if err := st.InsertAIConversation(ctx, AIConversationRecord{
			ID: "conv-check", Title: "Check", CreatedBy: "user:admin",
			CreatedAt: "2026-12-19T00:00:00Z", UpdatedAt: "2026-12-19T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}

		if _, err := st.InsertAIMessage(ctx, AIMessageRecord{
			ConversationID: "conv-check", Role: "admin", Content: "bad role",
			CreatedAt: "2026-12-19T00:00:01Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for invalid ai_messages.role")
		}
		if _, err := st.InsertAIMessage(ctx, AIMessageRecord{
			ConversationID: "conv-check", Role: "user", Content: "neg redact", RedactedCount: -1,
			CreatedAt: "2026-12-19T00:00:01Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for negative ai_messages.redacted_count")
		}
		if err := st.UpsertAIBudget(ctx, AIBudgetRecord{
			Scope: "bad-tok", MaxTokensDaily: -1, Enabled: true, UpdatedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for negative max_tokens_daily")
		}
		if err := st.UpsertAIBudget(ctx, AIBudgetRecord{
			Scope: "bad-cost", MaxCostUSDDaily: -0.01, Enabled: true, UpdatedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for negative max_cost_usd_daily")
		}
		if err := st.UpsertAIBudget(ctx, AIBudgetRecord{
			Scope: "bad-rpm", MaxRequestsPerMin: -1, Enabled: true, UpdatedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for negative max_requests_per_min")
		}
		if _, err := st.WriterDB().ExecContext(
			ctx,
			`INSERT INTO ai_budgets(scope,max_tokens_daily,max_cost_usd_daily,max_requests_per_min,enabled,updated_at)
			 VALUES ('bad-en',0,0.0,0,2,'2026-12-19T00:00:00Z')`,
		); err == nil {
			t.Fatal("expected CHECK failure for invalid ai_budgets.enabled=2")
		}
		if _, err := st.InsertAIProviderUsage(ctx, AIProviderUsageRecord{
			Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "m1",
			PromptTokens: -1, RecordedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for negative prompt_tokens")
		}
		if _, err := st.InsertAIProviderUsage(ctx, AIProviderUsageRecord{
			Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "m1",
			EstimatedCostUSD: -0.1, RecordedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for negative estimated_cost_usd")
		}
		if _, err := st.InsertAIProviderUsage(ctx, AIProviderUsageRecord{
			Scope: "chat", ProviderID: "p1", ProviderKind: "openai_compat", Model: "m1",
			ErrorClass: "arbitrary_error_text", RecordedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for invalid error_class")
		}
		if err := st.InsertAIMCPKey(ctx, AIMCPKeyRecord{
			ID: "bad-key", Label: "Raw Key", KeyHashSHA256: "syn_mcp_plaintext_forbidden",
			Scopes: []string{"read"}, CreatedBy: "user:admin", CreatedAt: "2026-12-19T00:00:00Z",
		}); err == nil {
			t.Fatal("expected CHECK failure for non-SHA256-hex key_hash_sha256")
		}
	})
}

func TestAIConversationsAndMessagesCRUDCascadeAndCapacity(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	empty, err := st.ListAIConversations(ctx, "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListAIConversations = %#v, %v", empty, err)
	}
	if _, err := st.GetAIConversation(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAIConversation missing = %v, want ErrNotFound", err)
	}
	if err := st.UpdateAIConversationTitle(ctx, "missing", "New Title", "2026-12-19T00:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateAIConversationTitle missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteAIConversation(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteAIConversation missing = %v, want ErrNotFound", err)
	}

	c1 := AIConversationRecord{
		ID: "conv-1", ProjectID: "proj-a", Title: "Alpha Chat", CreatedBy: "user:admin",
		CreatedAt: "2026-12-19T01:00:00Z", UpdatedAt: "2026-12-19T01:00:00Z",
	}
	if err := st.InsertAIConversation(ctx, c1); err != nil {
		t.Fatalf("InsertAIConversation c1: %v", err)
	}
	if err := st.InsertAIConversation(ctx, c1); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate InsertAIConversation = %v, want ErrConflict", err)
	}

	ensured, created, err := st.EnsureAIConversation(ctx, AIConversationRecord{
		ID: "conv-1", ProjectID: "other", Title: "Ignored", CreatedBy: "other",
		CreatedAt: "2026-12-19T02:00:00Z", UpdatedAt: "2026-12-19T02:00:00Z",
	})
	if err != nil || created || ensured.Title != "Alpha Chat" || ensured.ProjectID != "proj-a" {
		t.Fatalf("EnsureAIConversation existing = %+v created=%v err=%v", ensured, created, err)
	}

	ensured2, created2, err := st.EnsureAIConversation(ctx, AIConversationRecord{
		ID: "conv-2", ProjectID: "proj-b", Title: "Beta Chat", CreatedBy: "user:admin",
		CreatedAt: "2026-12-19T02:00:00Z", UpdatedAt: "2026-12-19T02:00:00Z",
	})
	if err != nil || !created2 || ensured2.ID != "conv-2" {
		t.Fatalf("EnsureAIConversation new = %+v created=%v err=%v", ensured2, created2, err)
	}

	if err := st.UpdateAIConversationTitle(ctx, "conv-1", "Alpha Renamed", "2026-12-19T03:00:00Z"); err != nil {
		t.Fatalf("UpdateAIConversationTitle: %v", err)
	}

	all, err := st.ListAIConversations(ctx, "", 999)
	if err != nil || len(all) != 2 || all[0].ID != "conv-1" || all[0].Title != "Alpha Renamed" || all[1].ID != "conv-2" {
		t.Fatalf("ListAIConversations order = %+v (%v)", all, err)
	}
	filtered, err := st.ListAIConversations(ctx, "proj-b", 10)
	if err != nil || len(filtered) != 1 || filtered[0].ID != "conv-2" {
		t.Fatalf("ListAIConversations project filter = %+v (%v)", filtered, err)
	}

	// Messages: missing parent returns ErrNotFound.
	if _, err := st.InsertAIMessage(ctx, AIMessageRecord{
		ConversationID: "missing", Role: "user", Content: "hi", CreatedAt: "2026-12-19T03:01:00Z",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("InsertAIMessage missing parent = %v, want ErrNotFound", err)
	}

	m1, err := st.InsertAIMessage(ctx, AIMessageRecord{
		ConversationID: "conv-2", Role: "user", Content: "First question", RedactedCount: 1,
		CreatedAt: "2026-12-19T04:00:00Z",
	})
	if err != nil || m1.ID <= 0 || m1.ToolCalls == nil || len(m1.ToolCalls) != 0 {
		t.Fatalf("InsertAIMessage m1 = %+v (%v)", m1, err)
	}
	m2, err := st.InsertAIMessage(ctx, AIMessageRecord{
		ConversationID: "conv-2", Role: "assistant", Content: "Checking status",
		ToolCalls:  []AIToolCallRecord{{ID: "tc-1", Name: "synapse_list_peers", Arguments: "{}"}},
		ProviderID: "primary", Model: "gpt-test", CreatedAt: "2026-12-19T04:00:05Z",
	})
	if err != nil || len(m2.ToolCalls) != 1 || m2.ToolCalls[0].Name != "synapse_list_peers" {
		t.Fatalf("InsertAIMessage m2 = %+v (%v)", m2, err)
	}
	_, err = st.InsertAIMessage(ctx, AIMessageRecord{
		ConversationID: "conv-2", Role: "tool", Content: "ok", CreatedAt: "2026-12-19T04:00:06Z",
	})
	if err != nil {
		t.Fatalf("InsertAIMessage m3: %v", err)
	}

	// Inserting message into conv-2 must bump updated_at above conv-1.
	bumped, err := st.GetAIConversation(ctx, "conv-2")
	if err != nil || bumped.UpdatedAt != "2026-12-19T04:00:06Z" {
		t.Fatalf("conv-2 updated_at not bumped: %+v (%v)", bumped, err)
	}

	msgs, err := st.ListAIMessages(ctx, "conv-2", 0)
	if err != nil || len(msgs) != 3 || msgs[0].Role != "user" || msgs[1].Role != "assistant" || msgs[2].Role != "tool" {
		t.Fatalf("ListAIMessages all = %+v (%v)", msgs, err)
	}
	latestTwo, err := st.ListAIMessages(ctx, "conv-2", 2)
	if err != nil || len(latestTwo) != 2 || latestTwo[0].Role != "assistant" || latestTwo[1].Role != "tool" {
		t.Fatalf("ListAIMessages bounded latest 2 = %+v (%v)", latestTwo, err)
	}

	// Cascade delete removes messages.
	if err := st.DeleteAIConversation(ctx, "conv-2"); err != nil {
		t.Fatalf("DeleteAIConversation conv-2: %v", err)
	}
	var remaining int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM ai_messages WHERE conversation_id='conv-2'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expected cascade delete of ai_messages, remaining=%d err=%v", remaining, err)
	}

	// Atomic 500-conversation cap.
	for i := 1; i < MaxAIConversations; i++ {
		if err := st.InsertAIConversation(ctx, AIConversationRecord{
			ID: fmt.Sprintf("cap-%03d", i), Title: "Cap", CreatedBy: "user:admin",
			CreatedAt: "2026-12-19T05:00:00Z", UpdatedAt: "2026-12-19T05:00:00Z",
		}); err != nil {
			t.Fatalf("insert cap %d: %v", i, err)
		}
	}
	if err := st.InsertAIConversation(ctx, AIConversationRecord{
		ID: "cap-overflow", Title: "Overflow", CreatedBy: "user:admin",
		CreatedAt: "2026-12-19T05:00:00Z", UpdatedAt: "2026-12-19T05:00:00Z",
	}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("501st InsertAIConversation = %v, want ErrCapacityExceeded", err)
	}
	if _, _, err := st.EnsureAIConversation(ctx, AIConversationRecord{
		ID: "cap-overflow-ensure", Title: "Overflow", CreatedBy: "user:admin",
		CreatedAt: "2026-12-19T05:00:00Z", UpdatedAt: "2026-12-19T05:00:00Z",
	}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("501st EnsureAIConversation = %v, want ErrCapacityExceeded", err)
	}
}
