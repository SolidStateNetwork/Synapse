package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/ai"
)

type inProcessAICaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
	callErr   error
}

func newInProcessAICaller(t *testing.T, llmClient *http.Client, nowFn func() time.Time) *inProcessAICaller {
	t.Helper()
	const tok = "inproc-ai-module-token"
	eng, err := ai.New(ai.Config{
		Version:      ai.ModuleVersion,
		ModuleToken:  tok,
		Clock:        nowFn,
		HTTPClient:   llmClient,
		RetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcessAICaller{
		available: true,
		token:     tok,
		handler:   eng.Handler(),
	}
}

func (c *inProcessAICaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcessAICaller) setCallErr(err error) {
	c.mu.Lock()
	c.callErr = err
	c.mu.Unlock()
}

func (c *inProcessAICaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcessAICaller) CallJSONWithTimeout(
	ctx context.Context,
	_, method, path string,
	reqBody, dst any,
	_ time.Duration,
) error {
	c.mu.Lock()
	errOverride := c.callErr
	c.mu.Unlock()
	if errOverride != nil {
		return errOverride
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://ai.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type aiAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	outbox *events.Outbox
	caller *inProcessAICaller
	svc    *aisvc.Service
	llmSrv *httptest.Server
	llmMu  sync.Mutex
	llmFn  func(w http.ResponseWriter, r *http.Request)
}

func newAIAPITestEnv(t *testing.T) *aiAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	env := &aiAPITestEnv{h: h}
	env.llmSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.llmMu.Lock()
		fn := env.llmFn
		env.llmMu.Unlock()
		if fn == nil {
			http.Error(w, "unconfigured", http.StatusInternalServerError)
			return
		}
		fn(w, r)
	}))
	t.Cleanup(env.llmSrv.Close)

	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	caller := newInProcessAICaller(t, env.llmSrv.Client(), func() time.Time { return h.now })
	svc, err := aisvc.New(aisvc.Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       ob,
		ModuleCaller: caller,
		Secrets:      v,
		Clock:        func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.AI = svc
	env.vault = v
	env.outbox = ob
	env.caller = caller
	env.svc = svc
	return env
}

func (e *aiAPITestEnv) setLLM(fn func(w http.ResponseWriter, r *http.Request)) {
	e.llmMu.Lock()
	e.llmFn = fn
	e.llmMu.Unlock()
}

func TestAIHandlersAuthCSRFMethodsUnknownAndNilService(t *testing.T) {
	env := newAIAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unauthenticated requests return 401 with mode=shadow across all /api/v2/ai/* routes.
	unauthCases := []struct{ method, path string }{
		{http.MethodGet, "/api/v2/ai/providers"},
		{http.MethodPut, "/api/v2/ai/providers/p-1"},
		{http.MethodDelete, "/api/v2/ai/providers/p-1"},
		{http.MethodGet, "/api/v2/ai/budgets"},
		{http.MethodPut, "/api/v2/ai/budgets/chat"},
		{http.MethodDelete, "/api/v2/ai/budgets/chat"},
		{http.MethodGet, "/api/v2/ai/usage"},
		{http.MethodGet, "/api/v2/ai/conversations"},
		{http.MethodPost, "/api/v2/ai/conversations"},
		{http.MethodDelete, "/api/v2/ai/conversations/conv-1"},
		{http.MethodGet, "/api/v2/ai/conversations/conv-1/messages"},
		{http.MethodPost, "/api/v2/ai/chat"},
		{http.MethodGet, "/api/v2/ai/mcp-keys"},
		{http.MethodPost, "/api/v2/ai/mcp-keys"},
		{http.MethodDelete, "/api/v2/ai/mcp-keys/mcpk-1"},
		{http.MethodGet, "/api/v2/ai/unknown"},
	}
	for _, tc := range unauthCases {
		rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("unauth %s %s = %d %s, want 401 shadow", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Missing/invalid CSRF and cross-origin Origin return 403.
	csrfCases := []struct {
		method string
		path   string
		cookie *http.Cookie
	}{
		{http.MethodPost, "/api/v2/ai/conversations", opCookie},
		{http.MethodDelete, "/api/v2/ai/conversations/conv-1", adminCookie},
		{http.MethodPost, "/api/v2/ai/chat", opCookie},
	}
	for _, tc := range csrfCases {
		if rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, tc.cookie, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
		if rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, tc.cookie, map[string]string{
			auth.CSRFHeaderName: "invalid-csrf-token",
		}); rec.Code != http.StatusForbidden {
			t.Fatalf("invalid CSRF %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{"message": "hi"}, opCookie, map[string]string{
		auth.CSRFHeaderName: opCSRF,
		"Origin":            "https://evil.example.invalid",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST /api/v2/ai/chat = %d, want 403", rec.Code)
	}

	// 3. Unsupported HTTP methods return 405.
	badMethods := []struct{ method, path string }{
		{http.MethodPut, "/api/v2/ai/conversations"},
		{http.MethodGet, "/api/v2/ai/conversations/conv-1"},
		{http.MethodPatch, "/api/v2/ai/conversations/conv-1"},
		{http.MethodPost, "/api/v2/ai/conversations/conv-1/messages"},
		{http.MethodGet, "/api/v2/ai/chat"},
		{http.MethodPost, "/api/v2/ai/usage"},
	}
	for _, tc := range badMethods {
		rec := h.doJSON(t, tc.method, tc.path, nil, adminCookie, adminHeaders)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("unsupported %s %s = %d %s, want 405", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 4. Operator cannot DELETE conversations.
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/ai/conversations/conv-1", nil, opCookie, opHeaders); rec.Code != http.StatusForbidden {
		t.Fatalf("operator DELETE conversation = %d, want 403", rec.Code)
	}

	// 5. Unknown subpaths return 404 after authentication.
	for _, p := range []string{
		"/api/v2/ai/",
		"/api/v2/ai/unknown",
		"/api/v2/ai/conversations/c1/other",
		"/api/v2/ai/conversations//messages",
	} {
		rec := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("GET %s = %d %s, want 404 shadow", p, rec.Code, rec.Body.String())
		}
	}

	// 6. Nil deps.AI fails closed with 503 shadow.
	h.server.deps.AI = nil
	rec := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations", nil, adminCookie, nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("nil AI service = %d %s, want 503 shadow", rec.Code, rec.Body.String())
	}
}

func TestAIHandlersConversationsMessagesChatAndUsage(t *testing.T) {
	env := newAIAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// Empty lists serialize as [] (never null).
	rec := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"conversations":[]`) ||
		!strings.Contains(rec.Body.String(), `"module_available":true`) || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("GET empty conversations = %d %s", rec.Code, rec.Body.String())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/usage", nil, opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"usage":[]`) {
		t.Fatalf("GET empty usage = %d %s", r.Code, r.Body.String())
	}
	// Invalid query limits and scope/project_id return 400.
	for _, p := range []string{
		"/api/v2/ai/conversations?limit=0",
		"/api/v2/ai/conversations?limit=501",
		"/api/v2/ai/conversations?limit=abc",
		"/api/v2/ai/conversations?project_id=bad%0a",
		"/api/v2/ai/usage?limit=0",
		"/api/v2/ai/usage?limit=501",
		"/api/v2/ai/usage?scope=INVALID_SCOPE",
	} {
		if r := h.doJSON(t, http.MethodGet, p, nil, opCookie, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", p, r.Code, r.Body.String())
		}
	}

	// Conversations create (operator allowed), duplicate (409), bad slug/unknown field (400).
	convRec := h.doJSON(t, http.MethodPost, "/api/v2/ai/conversations", map[string]any{
		"id": "conv-ops-1", "project_id": "proj-alpha", "title": "Ops Triage",
	}, opCookie, opHeaders)
	if convRec.Code != http.StatusCreated || !strings.Contains(convRec.Body.String(), `"id":"conv-ops-1"`) {
		t.Fatalf("POST conversation = %d %s, want 201", convRec.Code, convRec.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/conversations", map[string]any{
		"id": "conv-ops-1", "title": "Duplicate",
	}, opCookie, opHeaders); r.Code != http.StatusConflict {
		t.Fatalf("duplicate conversation = %d, want 409", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/conversations", map[string]any{
		"id": "BAD_ID", "title": "Bad",
	}, opCookie, opHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("invalid conversation id = %d, want 400", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/conversations", `{"title":"x","unknown":1}`, opCookie, opHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown field conversation = %d, want 400", r.Code)
	}

	// Project filter and messages empty array, missing 404, bad id/limit 400.
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations?project_id=proj-alpha&limit=10", nil, opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"conv-ops-1"`) {
		t.Fatalf("GET conversations?project_id = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations/conv-ops-1/messages", nil, opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"messages":[]`) {
		t.Fatalf("GET empty messages = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations/missing-conv/messages", nil, opCookie, nil); r.Code != http.StatusNotFound {
		t.Fatalf("GET missing messages = %d, want 404", r.Code)
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations/BAD_ID/messages", nil, opCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("GET bad id messages = %d, want 400", r.Code)
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations/conv-ops-1/messages?limit=501", nil, opCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("GET messages limit=501 = %d, want 400", r.Code)
	}

	// POST /api/v2/ai/chat rejects external redact_secrets (400), no providers (400), and module unavailable (503).
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{
		"message": "hi", "redact_secrets": []string{"guess"},
	}, opCookie, opHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("chat with redact_secrets = %d %s, want 400", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{
		"message": "hi",
	}, opCookie, opHeaders); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "no enabled ai providers configured") {
		t.Fatalf("chat without providers = %d %s, want 400", r.Code, r.Body.String())
	}
	env.caller.setAvailable(false)
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{
		"message": "hi",
	}, opCookie, opHeaders); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("chat module unavailable = %d %s, want 503", r.Code, r.Body.String())
	}
	env.caller.setAvailable(true)

	// Seed project secret + provider API key and verify two-way scrubbing on live chat completion.
	const projSecret = "vlt-api-proj-secret-2026"
	const provKey = "vlt-api-provider-key-2026"
	if err := env.vault.Set(context.Background(), vault.PurposeProjectSecrets, "project:alpha", "DB_PASS", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.SetProvider(context.Background(), "user:admin", aisvc.ProviderInput{
		ID: "local-llm", Kind: aisvc.ProviderOpenAICompat, BaseURL: env.llmSrv.URL + "/v1",
		Model: "fake-gpt", APIKey: provKey, Priority: 1, Enabled: true,
		InputCostPerMillionUSD: 1.0, OutputCostPerMillionUSD: 2.0,
	}); err != nil {
		t.Fatal(err)
	}
	env.setLLM(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), projSecret) {
			t.Errorf("outbound LLM request leaked project secret")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"fake-gpt","choices":[{"finish_reason":"stop","message":{"content":"Status OK; leaked? ` + projSecret + ` and ` + provKey + `"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	})

	chatRec := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{
		"conversation_id": "conv-ops-1",
		"message":         "Check status with " + projSecret,
	}, opCookie, opHeaders)
	chatBody := chatRec.Body.String()
	if chatRec.Code != http.StatusOK || !strings.Contains(chatBody, `"ok":true`) ||
		!strings.Contains(chatBody, `"mode":"shadow"`) || !strings.Contains(chatBody, aisvc.RedactedPlaceholder) ||
		strings.Contains(chatBody, projSecret) || strings.Contains(chatBody, provKey) {
		t.Fatalf("POST /api/v2/ai/chat unexpected or leaked secret: %d %s", chatRec.Code, chatBody)
	}
	if gotCC := chatRec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", gotCC)
	}

	// Verify persisted messages and usage records are secret-free.
	msgRec := h.doJSON(t, http.MethodGet, "/api/v2/ai/conversations/conv-ops-1/messages?limit=10", nil, opCookie, nil)
	if msgRec.Code != http.StatusOK || strings.Contains(msgRec.Body.String(), projSecret) ||
		strings.Contains(msgRec.Body.String(), provKey) || !strings.Contains(msgRec.Body.String(), aisvc.RedactedPlaceholder) {
		t.Fatalf("GET messages unexpected or leaked secret: %d %s", msgRec.Code, msgRec.Body.String())
	}
	usageRec := h.doJSON(t, http.MethodGet, "/api/v2/ai/usage?scope=chat&limit=10", nil, opCookie, nil)
	if usageRec.Code != http.StatusOK || !strings.Contains(usageRec.Body.String(), `"provider_id":"local-llm"`) ||
		strings.Contains(usageRec.Body.String(), provKey) || strings.Contains(usageRec.Body.String(), projSecret) {
		t.Fatalf("GET usage unexpected or leaked secret: %d %s", usageRec.Code, usageRec.Body.String())
	}

	// Rate limit (429) and daily budget exceeded (429).
	if _, err := env.svc.SetBudget(context.Background(), "user:admin", aisvc.BudgetInput{
		Scope: aisvc.ScopeChat, MaxRequestsPerMin: 1, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{"message": "rate limited"}, opCookie, opHeaders); r.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited chat = %d %s, want 429", r.Code, r.Body.String())
	}
	if _, err := env.svc.SetBudget(context.Background(), "user:admin", aisvc.BudgetInput{
		Scope: aisvc.ScopeChat, MaxTokensDaily: 10, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{"message": "over budget"}, opCookie, opHeaders); r.Code != http.StatusTooManyRequests {
		t.Fatalf("budget-exceeded chat = %d %s, want 429", r.Code, r.Body.String())
	}
	_ = env.svc.DeleteBudget(context.Background(), "user:admin", aisvc.ScopeChat)

	// Upstream domain error returns 200 with ok=false and sanitized error_class.
	env.setLLM(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream failure "+provKey, http.StatusBadGateway)
	})
	failRec := h.doJSON(t, http.MethodPost, "/api/v2/ai/chat", map[string]any{
		"conversation_id": "conv-ops-1", "message": "trigger upstream fail",
	}, opCookie, opHeaders)
	if failRec.Code != http.StatusOK || !strings.Contains(failRec.Body.String(), `"ok":false`) ||
		strings.Contains(failRec.Body.String(), provKey) {
		t.Fatalf("upstream fail chat = %d %s", failRec.Code, failRec.Body.String())
	}

	// Admin deletes conversation (200), second delete (404), bad id (400).
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/conversations/conv-ops-1", nil, adminCookie, adminHeaders); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"deleted":"conv-ops-1"`) {
		t.Fatalf("DELETE conversation = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/conversations/conv-ops-1", nil, adminCookie, adminHeaders); r.Code != http.StatusNotFound {
		t.Fatalf("second DELETE conversation = %d, want 404", r.Code)
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/conversations/BAD_ID", nil, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("DELETE bad conversation id = %d, want 400", r.Code)
	}
}
