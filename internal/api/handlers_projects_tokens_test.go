package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

func bootstrapAdminAndOperator(t *testing.T, h *apiTestHarness) (*http.Cookie, string, *http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	setupTok, _, err := h.auth.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	resSetup := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token":       setupTok,
		"admin_username":    "admin",
		"admin_password":    "AdminStrongPass!2026",
		"operator_username": "ops",
		"operator_password": "OperatorStrongPass!2026",
	}, nil, nil)
	if resSetup.Code != http.StatusOK {
		t.Fatalf("setup expected 200, got %d: %s", resSetup.Code, resSetup.Body.String())
	}
	adminCookie := extractSessionCookie(t, resSetup)
	var adminPayload struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(resSetup.Body.Bytes(), &adminPayload)

	resOpLogin := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "ops",
		"password": "OperatorStrongPass!2026",
	}, nil, nil)
	if resOpLogin.Code != http.StatusOK {
		t.Fatalf("operator login expected 200, got %d: %s", resOpLogin.Code, resOpLogin.Body.String())
	}
	opCookie := extractSessionCookie(t, resOpLogin)
	var opPayload struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(resOpLogin.Body.Bytes(), &opPayload)
	return adminCookie, adminPayload.CSRFToken, opCookie, opPayload.CSRFToken
}

func TestProjectsAndTokensAPIHandlersRBACCSRFAndGatewayFailures(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHdr := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHdr := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unconfigured services return 503 cleanly.
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/projects", nil, adminCookie, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured GET /api/v2/projects expected 503, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/projects/alpha", nil, adminCookie, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured GET /api/v2/projects/alpha expected 503, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/projects", map[string]any{"id": "alpha-one", "name": "Alpha"}, adminCookie, adminHdr); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured POST /api/v2/projects expected 503, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/projects/alpha", map[string]any{"name": "Alpha2"}, adminCookie, adminHdr); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured PATCH /api/v2/projects/alpha expected 503, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{"tier": "TIER_2_WORKSPACE_JAIL"}, adminCookie, adminHdr); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured POST /api/v2/tokens expected 503, got %d", rec.Code)
	}

	// Wire Projects + TokenIssuer with fake core-gateway.
	const internalTok = "syn_internal_api_test_token_projects_p2c_2026_abcdef987654"
	const gatewayJoinTok = "syn_join_FAKE_GATEWAY_SECRET_TOKEN_2026_DO_NOT_AUDIT"
	gatewayHealthy := true

	fakeGw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(projects.InternalTokenHeader) != internalTok || !gatewayHealthy {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"gateway unavailable"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"` + gatewayJoinTok + `","project_id":"edge-cluster","tier":"TIER_3_SUPERVISED","expires_at":"2026-12-11T15:00:00Z"}`))
	}))
	defer fakeGw.Close()

	dataDir := h.store.DataDir()
	_ = os.WriteFile(filepath.Join(dataDir, projects.InternalTokenFilename), []byte(internalTok+"\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(dataDir, "projects", "legacy-one"), 0o700)
	_ = os.WriteFile(filepath.Join(dataDir, "projects", "legacy-one", "State.json"), []byte(`{"project_id":"legacy-one","name":"Legacy One","description":"From State.json"}`), 0o600)

	projSvc, err := projects.NewService(h.store, h.audit)
	if err != nil {
		t.Fatal(err)
	}
	if rep, impErr := projSvc.ImportLegacyStateFiles(context.Background(), dataDir); impErr != nil || rep.Imported != 1 {
		t.Fatalf("ImportLegacyStateFiles expected 1 import, got %+v (%v)", rep, impErr)
	}
	tokIssuer, err := projects.NewTokenIssuer(projects.TokenIssuerConfig{
		GatewayControlURL: fakeGw.URL,
		DataDir:           dataDir,
		Audit:             h.audit,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Dependencies{
		Store:    h.store,
		Audit:    h.audit,
		Auth:     h.auth,
		NodeHub:  h.nodeHub,
		Projects: projSvc,
		Tokens:   tokIssuer,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server = srv

	// 2. Unauthenticated -> 401 across all endpoints.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/projects"},
		{http.MethodPost, "/api/v2/projects"},
		{http.MethodGet, "/api/v2/projects/legacy-one"},
		{http.MethodGet, "/api/v2/projects/legacy-one/extra"},
		{http.MethodPost, "/api/v2/tokens"},
	} {
		if rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// 3. Operator RBAC: GET /api/v2/projects & GET /api/v2/projects/{id} -> 200; POST/PATCH/DELETE/tokens -> 403!
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/projects", nil, opCookie, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "legacy-one") {
		t.Fatalf("operator GET /api/v2/projects expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/projects/legacy-one", nil, opCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/v2/projects/legacy-one expected 200, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/projects", map[string]any{"id": "edge-cluster", "name": "Edge"}, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/projects expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/projects/legacy-one", map[string]any{"name": "Blocked"}, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator PATCH expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{"tier": "TIER_2_WORKSPACE_JAIL"}, opCookie, opHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/tokens expected 403, got %d", rec.Code)
	}

	// 4. Admin CSRF enforcement & Project lifecycle (create 201, duplicate 409, bad ID 400, PATCH 200, missing 404, DELETE 405).
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/projects", map[string]any{"id": "edge-cluster", "name": "Edge"}, adminCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("admin POST without CSRF expected 403, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/projects", "{broken", adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/projects", map[string]any{"id": "BAD_ID", "name": "Edge"}, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid project ID expected 400, got %d", rec.Code)
	}
	recCreate := h.doJSON(t, http.MethodPost, "/api/v2/projects", map[string]any{
		"id":          "edge-cluster",
		"name":        "Edge Cluster",
		"description": "Production edge hosts",
	}, adminCookie, adminHdr)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create project expected 201, got %d: %s", recCreate.Code, recCreate.Body.String())
	}
	if recDup := h.doJSON(t, http.MethodPost, "/api/v2/projects", map[string]any{"id": "edge-cluster", "name": "Dup"}, adminCookie, adminHdr); recDup.Code != http.StatusConflict {
		t.Fatalf("duplicate project expected 409, got %d", recDup.Code)
	}

	if recPatchBad := h.doJSON(t, http.MethodPatch, "/api/v2/projects/edge-cluster", "{bad", adminCookie, adminHdr); recPatchBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid PATCH JSON expected 400, got %d", recPatchBad.Code)
	}
	if recPatchEmpty := h.doJSON(t, http.MethodPatch, "/api/v2/projects/edge-cluster", map[string]any{}, adminCookie, adminHdr); recPatchEmpty.Code != http.StatusBadRequest {
		t.Fatalf("empty PATCH expected 400, got %d", recPatchEmpty.Code)
	}
	if recPatch404 := h.doJSON(t, http.MethodPatch, "/api/v2/projects/unknown", map[string]any{"name": "Nope"}, adminCookie, adminHdr); recPatch404.Code != http.StatusNotFound {
		t.Fatalf("PATCH unknown project expected 404, got %d", recPatch404.Code)
	}
	if recGet404 := h.doJSON(t, http.MethodGet, "/api/v2/projects/unknown", nil, adminCookie, nil); recGet404.Code != http.StatusNotFound {
		t.Fatalf("GET unknown project expected 404, got %d", recGet404.Code)
	}
	if recNested := h.doJSON(t, http.MethodGet, "/api/v2/projects/edge-cluster/extra", nil, adminCookie, nil); recNested.Code != http.StatusNotFound {
		t.Fatalf("nested path expected 404, got %d", recNested.Code)
	}
	recPatch := h.doJSON(t, http.MethodPatch, "/api/v2/projects/edge-cluster", map[string]any{
		"name":        "Edge Cluster Renamed",
		"description": "Updated description",
	}, adminCookie, adminHdr)
	if recPatch.Code != http.StatusOK || !strings.Contains(recPatch.Body.String(), "Edge Cluster Renamed") {
		t.Fatalf("PATCH expected 200, got %d: %s", recPatch.Code, recPatch.Body.String())
	}
	// DELETE is explicitly forbidden (405).
	if recDel := h.doJSON(t, http.MethodDelete, "/api/v2/projects/edge-cluster", nil, adminCookie, adminHdr); recDel.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v2/projects/{id} expected 405, got %d", recDel.Code)
	}
	if recDelRoot := h.doJSON(t, http.MethodDelete, "/api/v2/projects", nil, adminCookie, adminHdr); recDelRoot.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v2/projects expected 405, got %d", recDelRoot.Code)
	}

	// 5. POST /api/v2/tokens: 405 on GET, 400 on invalid JSON/tier, 201 on valid gateway response, 502 without fallback on gateway error.
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/tokens", nil, adminCookie, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v2/tokens expected 405, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/tokens", "{bad", adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON /api/v2/tokens expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{"tier": "INVALID"}, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid tier expected 400, got %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{"project_id": "../escape"}, adminCookie, adminHdr); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid project_id expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	recTok := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{
		"project_id": "edge-cluster",
		"tier":       "TIER_3_SUPERVISED",
	}, adminCookie, adminHdr)
	if recTok.Code != http.StatusCreated || !strings.Contains(recTok.Body.String(), gatewayJoinTok) || !strings.Contains(recTok.Body.String(), "https://") {
		t.Fatalf("POST /api/v2/tokens expected 201, got %d: %s", recTok.Code, recTok.Body.String())
	}

	gatewayHealthy = false
	recTokFail := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{
		"project_id": "edge-cluster",
		"tier":       "TIER_2_WORKSPACE_JAIL",
	}, adminCookie, adminHdr)
	if recTokFail.Code != http.StatusBadGateway || strings.Contains(recTokFail.Body.String(), "syn_join_") {
		t.Fatalf("offline gateway expected 502 with ZERO fallback token, got %d: %s", recTokFail.Code, recTokFail.Body.String())
	}

	disabledIssuer, dErr := projects.NewTokenIssuer(projects.TokenIssuerConfig{
		GatewayControlURL: "off",
		DataDir:           dataDir,
		Audit:             h.audit,
	})
	if dErr != nil {
		t.Fatalf("NewTokenIssuer(off) failed: %v", dErr)
	}
	h.server.deps.Tokens = disabledIssuer
	recTokOff := h.doJSON(t, http.MethodPost, "/api/v2/tokens", map[string]any{
		"project_id": "edge-cluster",
		"tier":       "TIER_2_WORKSPACE_JAIL",
	}, adminCookie, adminHdr)
	if recTokOff.Code != http.StatusBadGateway || strings.Contains(recTokOff.Body.String(), "syn_join_") {
		t.Fatalf("disabled off TokenIssuer expected 502 with ZERO fallback token, got %d: %s", recTokOff.Code, recTokOff.Body.String())
	}

	// 6. Verify audit chain integrity and ensure plaintext join token never leaked into audit entries.
	recAudit := h.doJSON(t, http.MethodGet, "/api/v2/audit", nil, adminCookie, nil)
	if recAudit.Code != http.StatusOK || strings.Contains(recAudit.Body.String(), gatewayJoinTok) || !strings.Contains(recAudit.Body.String(), `"valid":true`) {
		t.Fatalf("audit verification failed or leaked secret: %d %s", recAudit.Code, recAudit.Body.String())
	}
}
