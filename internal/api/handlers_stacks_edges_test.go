package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
)

func TestStacksHandlersEdgeCasesAndErrorPaths(t *testing.T) {
	env := newStacksAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHdr := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Create one stack for edge-case assertions.
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks", map[string]any{
		"id": "edge-stk", "project_id": "proj-1", "node_id": "local-node", "name": "Edge Stack",
		"non_secret_env": map[string]string{"APP_ENV": "prod"},
	}, adminCookie, adminHdr); r.Code != http.StatusCreated {
		t.Fatalf("create edge-stk = %d %s", r.Code, r.Body.String())
	}

	// Table of 400/404/409 validation & error branches across CRUD and action routes.
	cases := []struct {
		name   string
		method string
		path   string
		body   any
		cookie *http.Cookie
		hdr    map[string]string
		want   int
	}{
		{"status bad node_id", http.MethodGet, "/api/v2/stacks/status?node_id=BAD", nil, opCookie, nil, http.StatusBadRequest},
		{"list control limit", http.MethodGet, "/api/v2/stacks?limit=1%0a", nil, opCookie, nil, http.StatusBadRequest},
		{"create bad json", http.MethodPost, "/api/v2/stacks", map[string]any{"unknown": true}, adminCookie, adminHdr, http.StatusBadRequest},
		{"create duplicate", http.MethodPost, "/api/v2/stacks", map[string]any{"id": "edge-stk", "project_id": "proj-1", "node_id": "local-node", "name": "Dup"}, adminCookie, adminHdr, http.StatusConflict},
		{"get missing", http.MethodGet, "/api/v2/stacks/no-such", nil, opCookie, nil, http.StatusNotFound},
		{"patch bad json", http.MethodPatch, "/api/v2/stacks/edge-stk", map[string]any{"id": "edge-stk"}, adminCookie, adminHdr, http.StatusBadRequest},
		{"patch missing", http.MethodPatch, "/api/v2/stacks/no-such", map[string]any{"name": "X"}, adminCookie, adminHdr, http.StatusNotFound},
		{"delete bad json", http.MethodDelete, "/api/v2/stacks/edge-stk", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"delete missing", http.MethodDelete, "/api/v2/stacks/no-such", nil, adminCookie, adminHdr, http.StatusNotFound},
		{"revisions bad limit", http.MethodGet, "/api/v2/stacks/edge-stk/revisions?limit=999", nil, opCookie, nil, http.StatusBadRequest},
		{"deployments bad limit", http.MethodGet, "/api/v2/stacks/edge-stk/deployments?limit=0", nil, opCookie, nil, http.StatusBadRequest},
		{"set secret bad json", http.MethodPut, "/api/v2/stacks/edge-stk/secrets", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"set secret missing", http.MethodPut, "/api/v2/stacks/no-such/secrets", map[string]any{"key": "DB_PASSWORD", "value": "secret-123"}, adminCookie, adminHdr, http.StatusNotFound},
		{"del secret bad json", http.MethodDelete, "/api/v2/stacks/edge-stk/secrets/DB_PASSWORD", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"del secret missing", http.MethodDelete, "/api/v2/stacks/no-such/secrets/DB_PASSWORD", nil, adminCookie, adminHdr, http.StatusNotFound},
		{"remove no approval", http.MethodPost, "/api/v2/stacks/edge-stk/remove", map[string]any{}, adminCookie, adminHdr, http.StatusConflict},
		{"remove with approval", http.MethodPost, "/api/v2/stacks/edge-stk/remove", map[string]any{"approval_id": "apr-1"}, adminCookie, adminHdr, http.StatusOK},
		{"refresh bad json", http.MethodPost, "/api/v2/stacks/edge-stk/refresh-status", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"rotate bad json", http.MethodPost, "/api/v2/stacks/edge-stk/webhook/rotate", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"rotate missing", http.MethodPost, "/api/v2/stacks/no-such/webhook/rotate", nil, adminCookie, adminHdr, http.StatusNotFound},
		{"disable bad json", http.MethodDelete, "/api/v2/stacks/edge-stk/webhook", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"disable missing", http.MethodDelete, "/api/v2/stacks/no-such/webhook", nil, adminCookie, adminHdr, http.StatusNotFound},
		{"import empty project", http.MethodPost, "/api/v2/stacks/import-legacy", map[string]any{"project_id": ""}, adminCookie, adminHdr, http.StatusBadRequest},
		{"rollback bad json", http.MethodPost, "/api/v2/stacks/edge-stk/rollback", map[string]any{"x": 1}, adminCookie, adminHdr, http.StatusBadRequest},
		{"delete inactive ok", http.MethodDelete, "/api/v2/stacks/edge-stk", nil, adminCookie, adminHdr, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := h.doJSON(t, tc.method, tc.path, tc.body, tc.cookie, tc.hdr)
			if r.Code != tc.want {
				t.Fatalf("%s: got %d %s, want %d", tc.name, r.Code, r.Body.String(), tc.want)
			}
		})
	}

	// Webhook header edge cases: empty bearer, empty custom header, control char, duplicate header.
	for _, tc := range []struct {
		name string
		hdrs func(h http.Header)
	}{
		{"empty bearer", func(hdr http.Header) { hdr.Set("Authorization", "Bearer   ") }},
		{"empty custom", func(hdr http.Header) { hdr.Set(webhookTokenHeader, "   ") }},
		{"control char", func(hdr http.Header) { hdr.Set(webhookTokenHeader, "syn_whk_\nabc") }},
		{"duplicate header", func(hdr http.Header) {
			hdr.Add(webhookTokenHeader, "a")
			hdr.Add(webhookTokenHeader, "b")
		}},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/stacks/webhook", nil)
		tc.hdrs(req.Header)
		rec := httptest.NewRecorder()
		h.server.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("webhook %s = %d, want 401", tc.name, rec.Code)
		}
	}

	// Nil body null JSON rejected with 400 on optional-body route.
	req := httptest.NewRequest(http.MethodPost, "/api/v2/stacks/edge-stk/redeploy", bytes.NewBufferString("null"))
	req.AddCookie(adminCookie)
	req.Header.Set(auth.CSRFHeaderName, adminCSRF)
	rec := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("null body redeploy = %d, want 400", rec.Code)
	}

	// writeStacksError status mappings for remaining sentinels.
	for errVal, wantCode := range map[error]int{
		stackssvc.ErrCheckpointFailed:   http.StatusServiceUnavailable,
		stackssvc.ErrSecretsUnavailable: http.StatusServiceUnavailable,
		stackssvc.ErrCapacity:           http.StatusConflict,
	} {
		w := httptest.NewRecorder()
		writeStacksError(w, errVal)
		if w.Code != wantCode {
			t.Fatalf("writeStacksError(%v) = %d, want %d", errVal, w.Code, wantCode)
		}
	}

	// Syntactically valid vs invalid webhook token helpers.
	if isSyntacticallyValidWebhookToken(stackssvc.WebhookTokenPrefix + "short") {
		t.Fatal("expected short webhook token rejected")
	}
	if isSyntacticallyValidWebhookToken(stackssvc.WebhookTokenPrefix + strings.Repeat("Z", webhookHexBodyLen)) {
		t.Fatal("expected uppercase non-hex webhook token rejected")
	}

	// Nil Stacks on POST /api/v2/stacks returns 503.
	h.server.deps.Stacks = nil
	r := h.doJSON(t, http.MethodPost, "/api/v2/stacks", map[string]any{"id": "x"}, adminCookie, adminHdr)
	var parsed map[string]any
	_ = json.Unmarshal(r.Body.Bytes(), &parsed)
	if r.Code != http.StatusServiceUnavailable || parsed["mode"] != "shadow" {
		t.Fatalf("nil Stacks POST = %d %s", r.Code, r.Body.String())
	}
}
