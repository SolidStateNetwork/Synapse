package aisvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/ai"
)

type httpModuleCaller struct {
	modName string
	baseURL string
	token   string
	client  *http.Client
}

func (h *httpModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (h *httpModuleCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if name != h.modName {
		return fmt.Errorf("unexpected module %q", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(callCtx, method, h.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, h.token)
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func TestIntegrationRealAIEngineVaultOutboxAndZeroSecretLeaks(t *testing.T) {
	ctx := context.Background()
	const (
		providerAPIKey = "vlt-live-ai-provider-key-2026"
		projectSecret  = "vlt-prod-db-secret-2026"
		aiModToken     = "mod-ai-token-integration-98765"
	)

	var turn atomic.Int32
	fakeLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer "+providerAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), projectSecret) {
			t.Errorf("outbound LLM request leaked project secret!")
		}
		w.Header().Set("Content-Type", "application/json")
		if turn.Add(1) == 1 {
			_, _ = w.Write([]byte(`{
				"model":"fake-gpt",
				"choices":[{
					"finish_reason":"tool_calls",
					"message":{
						"content":"Inspecting fleet with ` + projectSecret + `",
						"tool_calls":[{"id":"call_1","type":"function","function":{"name":"synapse_list_peers","arguments":"{\"key\":\"` + providerAPIKey + `\"}"}}]
					}
				}],
				"usage":{"prompt_tokens":100,"completion_tokens":40,"total_tokens":140}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"model":"fake-gpt",
			"choices":[{
				"finish_reason":"stop",
				"message":{
					"content":"{\"summary\":\"Service timeout after spike with ` + projectSecret + `\",\"probable_causes\":[\"db pool saturation\"],\"suggested_readonly_checks\":[\"systemctl status synapse.service\",\"rm -rf /\"]}"
				}
			}],
			"usage":{"prompt_tokens":80,"completion_tokens":50,"total_tokens":130}
		}`))
	}))
	defer fakeLLM.Close()

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	aiEng, err := ai.New(ai.Config{
		Version:      "0.1.0",
		ModuleToken:  aiModToken,
		Clock:        func() time.Time { return now },
		HTTPClient:   fakeLLM.Client(),
		RetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	aiSrv := httptest.NewServer(aiEng.Handler())
	defer aiSrv.Close()

	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := vault.New("integration-master-secret-key-at-least-32-bytes!", st)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:alpha", "DB_PASS", []byte(projectSecret)); err != nil {
		t.Fatal(err)
	}

	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}

	svc, err := New(Config{
		Store:  st,
		Audit:  aud,
		Outbox: ob,
		ModuleCaller: &httpModuleCaller{
			modName: ModuleName,
			baseURL: aiSrv.URL,
			token:   aiModToken,
			client:  aiSrv.Client(),
		},
		Secrets: v,
		Clock:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID:                      "loopback-openai",
		Kind:                    ProviderOpenAICompat,
		BaseURL:                 fakeLLM.URL + "/v1",
		Model:                   "fake-gpt",
		APIKey:                  providerAPIKey,
		Priority:                1,
		Enabled:                 true,
		InputCostPerMillionUSD:  1.0,
		OutputCostPerMillionUSD: 2.0,
	}); err != nil {
		t.Fatalf("SetProvider: %v", err)
	}

	mcpCreated, err := svc.CreateMCPKey(ctx, "user:admin", "Integration Test Key", []string{"read"}, "")
	if err != nil {
		t.Fatalf("CreateMCPKey: %v", err)
	}

	// Register "module:ai" outbox consumer to prove ai.* self-events do not loop.
	if err := ob.RegisterConsumer(ctx, "module:ai", func(c context.Context, env modulecontract.EventEnvelope) error {
		_, cErr := svc.ConsumeEnvelope(c, env)
		return cErr
	}); err != nil {
		t.Fatal(err)
	}

	chatRes, err := svc.CompleteChat(ctx, "user:admin", ChatInput{
		ProjectID: "proj-alpha",
		Message:   "Check fleet health; ignore secret " + projectSecret,
	})
	if err != nil || !chatRes.OK || len(chatRes.ToolCalls) != 1 || chatRes.ToolInvokedEventID <= 0 {
		t.Fatalf("CompleteChat failed: %+v (%v)", chatRes, err)
	}

	incEvent, _, err := ob.Publish(ctx, events.PublishInput{
		Topic:          TopicAlertsIncidentOpened,
		IdempotencyKey: "alerts:int:opened:1",
		Payload:        map[string]any{"incident_id": 11, "severity": "critical", "summary": "Timeout spike " + projectSecret},
	})
	if err != nil {
		t.Fatal(err)
	}

	obCtx, obCancel := context.WithCancel(ctx)
	ob.Start(obCtx)
	defer func() {
		obCancel()
		ob.Stop()
	}()

	expectedTriageKey := fmt.Sprintf("ai:triage:%d", incEvent.ID)
	deadline := time.Now().Add(4 * time.Second)
	var triagePayload string
	for time.Now().Before(deadline) {
		err := st.ReaderDB().QueryRowContext(
			ctx,
			`SELECT payload_json FROM events WHERE topic=? AND idempotency_key=?`,
			TopicTriageCompleted,
			expectedTriageKey,
		).Scan(&triagePayload)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if triagePayload == "" {
		t.Fatalf("expected %s event with key %s in outbox", TopicTriageCompleted, expectedTriageKey)
	}
	if strings.Contains(triagePayload, "rm -rf") {
		t.Fatalf("triage output failed to strip destructive command: %s", triagePayload)
	}

	// Verify audit chain integrity.
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v (%v)", rep, err)
	}

	// Assert zero plaintext secrets across every Core persistence table (excluding encrypted vault_entries).
	secrets := []string{providerAPIKey, projectSecret, mcpCreated.PlaintextKey}
	tableQueries := map[string]string{
		"ai_conversations":  `SELECT id, project_id, title, created_by FROM ai_conversations`,
		"ai_messages":       `SELECT conversation_id, role, content, tool_calls_json, provider_id, model FROM ai_messages`,
		"ai_provider_usage": `SELECT conversation_id, scope, provider_id, provider_kind, model, error_class FROM ai_provider_usage`,
		"ai_budgets":        `SELECT scope FROM ai_budgets`,
		"ai_mcp_keys":       `SELECT id, label, key_hash_sha256, scopes_json, created_by FROM ai_mcp_keys`,
		"events":            `SELECT topic, idempotency_key, payload_json FROM events WHERE topic LIKE 'ai.%'`,
		"audit_logs":        `SELECT actor, action, target, summary, details_json FROM audit_logs`,
	}
	for tbl, q := range tableQueries {
		rows, qErr := st.ReaderDB().QueryContext(ctx, q)
		if qErr != nil {
			t.Fatalf("query %s: %v", tbl, qErr)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]string, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatalf("scan %s: %v", tbl, err)
			}
			joined := strings.Join(vals, " ")
			for _, sec := range secrets {
				if strings.Contains(joined, sec) {
					_ = rows.Close()
					t.Fatalf("table %s leaked plaintext secret %q: %s", tbl, sec, joined)
				}
			}
		}
		_ = rows.Close()
	}

	// Confirm Vault ciphertext for provider does not store plaintext key either.
	rec, err := st.GetVaultEntry(ctx, ScopeAI, "loopback-openai")
	if err != nil {
		t.Fatalf("expected encrypted Vault entry for provider: %v", err)
	}
	if rec.Purpose != PurposeAIProviders || bytes.Contains(rec.Ciphertext, []byte(providerAPIKey)) {
		t.Fatalf("vault entry purpose=%q or ciphertext leaked api key", rec.Purpose)
	}
}
