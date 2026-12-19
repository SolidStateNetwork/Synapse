package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

func TestAIAdminRBACCSRFAndMethods(t *testing.T) {
	env := newAIAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// Operator can read providers & budgets (200).
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/providers", nil, opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"providers":[]`) {
		t.Fatalf("operator GET providers = %d %s, want 200", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/budgets", nil, opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"budgets":[]`) {
		t.Fatalf("operator GET budgets = %d %s, want 200", r.Code, r.Body.String())
	}

	// Operator gets 403 on all admin-only provider/budget writes AND ALL /mcp-keys routes.
	opForbidden := []struct{ method, path string }{
		{http.MethodPut, "/api/v2/ai/providers/p-1"},
		{http.MethodDelete, "/api/v2/ai/providers/p-1"},
		{http.MethodPut, "/api/v2/ai/budgets/chat"},
		{http.MethodDelete, "/api/v2/ai/budgets/chat"},
		{http.MethodGet, "/api/v2/ai/mcp-keys"},
		{http.MethodPost, "/api/v2/ai/mcp-keys"},
		{http.MethodDelete, "/api/v2/ai/mcp-keys/mcpk-1"},
	}
	for _, tc := range opForbidden {
		r := h.doJSON(t, tc.method, tc.path, map[string]any{}, opCookie, opHeaders)
		if r.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d %s, want 403", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// Missing/invalid CSRF returns 403 on admin mutations.
	adminMutations := []struct{ method, path string }{
		{http.MethodPut, "/api/v2/ai/providers/p-1"},
		{http.MethodDelete, "/api/v2/ai/providers/p-1"},
		{http.MethodPut, "/api/v2/ai/budgets/chat"},
		{http.MethodDelete, "/api/v2/ai/budgets/chat"},
		{http.MethodPost, "/api/v2/ai/mcp-keys"},
		{http.MethodDelete, "/api/v2/ai/mcp-keys/mcpk-1"},
	}
	for _, tc := range adminMutations {
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, nil); r.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, map[string]string{
			auth.CSRFHeaderName: "bad-csrf",
		}); r.Code != http.StatusForbidden {
			t.Fatalf("invalid CSRF %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Unsupported HTTP methods return 405.
	badMethods := []struct{ method, path string }{
		{http.MethodPost, "/api/v2/ai/providers"},
		{http.MethodGet, "/api/v2/ai/providers/p-1"},
		{http.MethodPost, "/api/v2/ai/budgets"},
		{http.MethodGet, "/api/v2/ai/budgets/chat"},
		{http.MethodPut, "/api/v2/ai/mcp-keys"},
		{http.MethodGet, "/api/v2/ai/mcp-keys/mcpk-1"},
	}
	for _, tc := range badMethods {
		if r := h.doJSON(t, tc.method, tc.path, nil, adminCookie, adminHeaders); r.Code != http.StatusMethodNotAllowed {
			t.Fatalf("unsupported %s %s = %d %s, want 405", tc.method, tc.path, r.Code, r.Body.String())
		}
	}
}

func TestAIAdminProvidersBudgetsAndZeroSecretLeak(t *testing.T) {
	env := newAIAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, _, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	const apiKey = "vlt-admin-provider-secret-9988"

	// Mismatched body id, unknown field, invalid URL/SSRF, and missing body return 400 without secret echo.
	if r := h.doJSON(t, http.MethodPut, "/api/v2/ai/providers/p-alpha", map[string]any{
		"id": "p-other", "kind": "openai_compat", "base_url": "https://api.example.com/v1", "model": "m1",
	}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("mismatched provider id = %d %s, want 400", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPut, "/api/v2/ai/providers/p-ssrf", map[string]any{
		"kind": "openai_compat", "base_url": "http://169.254.169.254/v1", "model": "m1", "api_key": apiKey,
	}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest || strings.Contains(r.Body.String(), apiKey) {
		t.Fatalf("SSRF provider = %d %s, want 400 without secret", r.Code, r.Body.String())
	}

	// PUT populates ID from path, hides api_key and query params in response.
	putRec := h.doJSON(t, http.MethodPut, "/api/v2/ai/providers/p-alpha", map[string]any{
		"kind": "openai_compat", "base_url": "https://api.example.com/v1?secret_q=1",
		"model": "gpt-test", "api_key": apiKey, "priority": 1, "enabled": true,
	}, adminCookie, adminHeaders)
	if putRec.Code != http.StatusOK || !strings.Contains(putRec.Body.String(), `"api_key_configured":true`) ||
		strings.Contains(putRec.Body.String(), apiKey) || strings.Contains(putRec.Body.String(), "secret_q") {
		t.Fatalf("PUT provider unexpected or leaked secret: %d %s", putRec.Code, putRec.Body.String())
	}
	if gotCC := putRec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("PUT provider Cache-Control = %q, want no-store", gotCC)
	}

	// Empty api_key preserves existing secret; clear_api_key clears it.
	updRec := h.doJSON(t, http.MethodPut, "/api/v2/ai/providers/p-alpha", map[string]any{
		"kind": "openai_compat", "base_url": "https://api.example.com/v1",
		"model": "gpt-test-2", "priority": 1, "enabled": true,
	}, adminCookie, adminHeaders)
	if updRec.Code != http.StatusOK || !strings.Contains(updRec.Body.String(), `"api_key_configured":true`) {
		t.Fatalf("update preserving key = %d %s", updRec.Code, updRec.Body.String())
	}
	clrRec := h.doJSON(t, http.MethodPut, "/api/v2/ai/providers/p-alpha", map[string]any{
		"kind": "openai_compat", "base_url": "https://api.example.com/v1",
		"model": "gpt-test-2", "clear_api_key": true, "priority": 1, "enabled": true,
	}, adminCookie, adminHeaders)
	if clrRec.Code != http.StatusOK || !strings.Contains(clrRec.Body.String(), `"api_key_configured":false`) {
		t.Fatalf("clear api_key = %d %s", clrRec.Code, clrRec.Body.String())
	}

	// Capacity: 6th enabled provider returns 409.
	for i := 2; i <= 5; i++ {
		r := h.doJSON(t, http.MethodPut, fmt.Sprintf("/api/v2/ai/providers/p-%d", i), map[string]any{
			"kind": "openai_compat", "base_url": "https://api.example.com/v1", "model": "m1", "priority": i, "enabled": true,
		}, adminCookie, adminHeaders)
		if r.Code != http.StatusOK {
			t.Fatalf("PUT p-%d = %d %s", i, r.Code, r.Body.String())
		}
	}
	if r := h.doJSON(t, http.MethodPut, "/api/v2/ai/providers/p-6", map[string]any{
		"kind": "openai_compat", "base_url": "https://api.example.com/v1", "model": "m1", "priority": 6, "enabled": true,
	}, adminCookie, adminHeaders); r.Code != http.StatusConflict {
		t.Fatalf("6th enabled provider = %d %s, want 409", r.Code, r.Body.String())
	}

	// GET providers never leaks api_key or query string.
	listRec := h.doJSON(t, http.MethodGet, "/api/v2/ai/providers", nil, adminCookie, nil)
	if listRec.Code != http.StatusOK || strings.Contains(listRec.Body.String(), apiKey) || strings.Contains(listRec.Body.String(), "secret_q") {
		t.Fatalf("GET providers leaked secret: %d %s", listRec.Code, listRec.Body.String())
	}

	// DELETE provider (200), second delete (404).
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/providers/p-alpha", nil, adminCookie, adminHeaders); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"deleted":"p-alpha"`) {
		t.Fatalf("DELETE provider = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/providers/p-alpha", nil, adminCookie, adminHeaders); r.Code != http.StatusNotFound {
		t.Fatalf("second DELETE provider = %d, want 404", r.Code)
	}

	// Budgets: mismatched scope (400), PUT populates scope from path (200), GET list, DELETE (200/404).
	if r := h.doJSON(t, http.MethodPut, "/api/v2/ai/budgets/chat", map[string]any{
		"scope": "global", "max_tokens_daily": 1000, "enabled": true,
	}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("mismatched budget scope = %d %s, want 400", r.Code, r.Body.String())
	}
	bPut := h.doJSON(t, http.MethodPut, "/api/v2/ai/budgets/chat", map[string]any{
		"max_tokens_daily": 5000, "max_cost_usd_daily": 1.25, "max_requests_per_min": 20, "enabled": true,
	}, adminCookie, adminHeaders)
	if bPut.Code != http.StatusOK || !strings.Contains(bPut.Body.String(), `"scope":"chat"`) {
		t.Fatalf("PUT budget = %d %s", bPut.Code, bPut.Body.String())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/ai/budgets", nil, adminCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"scope":"chat"`) {
		t.Fatalf("GET budgets = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/budgets/chat", nil, adminCookie, adminHeaders); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"deleted":"chat"`) {
		t.Fatalf("DELETE budget = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/budgets/chat", nil, adminCookie, adminHeaders); r.Code != http.StatusNotFound {
		t.Fatalf("second DELETE budget = %d, want 404", r.Code)
	}

	// Audit log contains zero plaintext provider apiKey.
	audRec := h.doJSON(t, http.MethodGet, "/api/v2/audit?limit=50", nil, adminCookie, nil)
	if audRec.Code != http.StatusOK || strings.Contains(audRec.Body.String(), apiKey) {
		t.Fatalf("audit leaked provider API key: %d %s", audRec.Code, audRec.Body.String())
	}
}

func TestAIAdminMCPKeysLifecyclePlaintextShownOnce(t *testing.T) {
	env := newAIAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, _, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Empty list returns [].
	emptyRec := h.doJSON(t, http.MethodGet, "/api/v2/ai/mcp-keys", nil, adminCookie, nil)
	if emptyRec.Code != http.StatusOK || !strings.Contains(emptyRec.Body.String(), `"keys":[]`) {
		t.Fatalf("GET empty mcp-keys = %d %s", emptyRec.Code, emptyRec.Body.String())
	}
	if gotCC := emptyRec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("GET mcp-keys Cache-Control = %q, want no-store", gotCC)
	}

	// Invalid create payloads return 400.
	if r := h.doJSON(t, http.MethodPost, "/api/v2/ai/mcp-keys", map[string]any{
		"label": "", "scopes": []string{"read"},
	}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("empty label mcp key = %d, want 400", r.Code)
	}

	// Create MCP key -> 201 with plaintext_key shown once and Cache-Control: no-store.
	createRec := h.doJSON(t, http.MethodPost, "/api/v2/ai/mcp-keys", map[string]any{
		"label":  "CLI Agent",
		"scopes": []string{"read", "execute"},
	}, adminCookie, adminHeaders)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v2/ai/mcp-keys = %d %s, want 201", createRec.Code, createRec.Body.String())
	}
	if gotCC := createRec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("POST mcp-keys Cache-Control = %q, want no-store", gotCC)
	}
	var created struct {
		OK   bool   `json:"ok"`
		Mode string `json:"mode"`
		Key  struct {
			Key struct {
				ID string `json:"id"`
			} `json:"key"`
			PlaintextKey string `json:"plaintext_key"`
		} `json:"key"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create mcp key: %v", err)
	}
	if !created.OK || created.Mode != "shadow" || created.Key.Key.ID == "" || !strings.HasPrefix(created.Key.PlaintextKey, "syn_mcp_") {
		t.Fatalf("unexpected create mcp key response: %s", createRec.Body.String())
	}
	sum := sha256.Sum256([]byte(created.Key.PlaintextKey))
	hashHex := hex.EncodeToString(sum[:])

	// GET /api/v2/ai/mcp-keys exposes neither plaintext_key nor SHA-256 hash.
	listRec := h.doJSON(t, http.MethodGet, "/api/v2/ai/mcp-keys", nil, adminCookie, nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), created.Key.Key.ID) ||
		strings.Contains(listRec.Body.String(), created.Key.PlaintextKey) ||
		strings.Contains(listRec.Body.String(), hashHex) {
		t.Fatalf("GET mcp-keys unexpected or leaked key/hash: %d %s", listRec.Code, listRec.Body.String())
	}

	// Audit log contains neither plaintext_key nor hash.
	audRec := h.doJSON(t, http.MethodGet, "/api/v2/audit?limit=50", nil, adminCookie, nil)
	if audRec.Code != http.StatusOK || strings.Contains(audRec.Body.String(), created.Key.PlaintextKey) ||
		strings.Contains(audRec.Body.String(), hashHex) {
		t.Fatalf("audit leaked MCP key or hash: %d %s", audRec.Code, audRec.Body.String())
	}

	// DELETE revokes key (200), missing returns 404.
	delRec := h.doJSON(t, http.MethodDelete, "/api/v2/ai/mcp-keys/"+created.Key.Key.ID, nil, adminCookie, adminHeaders)
	if delRec.Code != http.StatusOK || !strings.Contains(delRec.Body.String(), `"revoked":"`+created.Key.Key.ID+`"`) {
		t.Fatalf("DELETE mcp-key = %d %s", delRec.Code, delRec.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/ai/mcp-keys/missing-key", nil, adminCookie, adminHeaders); r.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing mcp-key = %d, want 404", r.Code)
	}
}
