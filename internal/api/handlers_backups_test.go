package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestBackupsHandlersAuthRBACCSRFMethodsAndNilService(t *testing.T) {
	env := newBackupsAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unauthenticated requests return 401 with mode=shadow across all routes.
	allRoutes := []struct{ method, path string }{
		{http.MethodGet, "/api/v2/backups/status"},
		{http.MethodGet, "/api/v2/backups/policies"},
		{http.MethodPost, "/api/v2/backups/policies"},
		{http.MethodGet, "/api/v2/backups/policies/pol-1"},
		{http.MethodPatch, "/api/v2/backups/policies/pol-1"},
		{http.MethodDelete, "/api/v2/backups/policies/pol-1"},
		{http.MethodGet, "/api/v2/backups/runs"},
		{http.MethodGet, "/api/v2/backups/runs/run-1"},
		{http.MethodGet, "/api/v2/backups/verify-results"},
		{http.MethodGet, "/api/v2/backups/drills"},
		{http.MethodPost, "/api/v2/backups/policies/pol-1/run"},
		{http.MethodPost, "/api/v2/backups/policies/pol-1/verify-pbs"},
		{http.MethodPost, "/api/v2/backups/runs/run-1/drill"},
		{http.MethodPost, "/api/v2/backups/evaluate-due"},
		{http.MethodGet, "/api/v2/backups/unknown"},
	}
	for _, tc := range allRoutes {
		rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("unauth %s %s = %d %s, want 401 shadow", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("expected Cache-Control: no-store on %s %s, got %q", tc.method, tc.path, cc)
		}
	}

	// 2. Operator allowed on all GET list/status routes (200, empty [] arrays, mode=shadow).
	opGetChecks := []struct {
		path string
		want string
	}{
		{"/api/v2/backups/status", `"module_available":true`},
		{"/api/v2/backups/policies", `"policies":[]`},
		{"/api/v2/backups/runs", `"runs":[]`},
		{"/api/v2/backups/verify-results", `"verify_results":[]`},
		{"/api/v2/backups/drills", `"drills":[]`},
	}
	for _, tc := range opGetChecks {
		rec := h.doJSON(t, http.MethodGet, tc.path, nil, opCookie, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("operator GET %s = %d %s, want 200 with %s", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}

	// 3. Operator forbidden (403) on ALL mutating routes.
	mutatingRoutes := []struct{ method, path string }{
		{http.MethodPost, "/api/v2/backups/policies"},
		{http.MethodPatch, "/api/v2/backups/policies/pol-1"},
		{http.MethodDelete, "/api/v2/backups/policies/pol-1"},
		{http.MethodPost, "/api/v2/backups/policies/pol-1/run"},
		{http.MethodPost, "/api/v2/backups/policies/pol-1/verify-pbs"},
		{http.MethodPost, "/api/v2/backups/runs/run-1/drill"},
		{http.MethodPost, "/api/v2/backups/evaluate-due"},
	}
	for _, tc := range mutatingRoutes {
		rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, opCookie, opHeaders)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		// 4. Admin without CSRF, invalid CSRF, or cross-origin Origin returns 403.
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, nil); r.Code != http.StatusForbidden {
			t.Fatalf("admin missing CSRF %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, map[string]string{
			auth.CSRFHeaderName: "bad-csrf-token",
		}); r.Code != http.StatusForbidden {
			t.Fatalf("admin invalid CSRF %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, map[string]string{
			auth.CSRFHeaderName: adminCSRF,
			"Origin":            "https://evil.example.invalid",
		}); r.Code != http.StatusForbidden {
			t.Fatalf("admin cross-origin %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// 5. Unsupported HTTP methods return 405.
	badMethods := []struct{ method, path string }{
		{http.MethodPost, "/api/v2/backups/status"},
		{http.MethodPut, "/api/v2/backups/policies"},
		{http.MethodPost, "/api/v2/backups/policies/pol-1"},
		{http.MethodPost, "/api/v2/backups/runs"},
		{http.MethodDelete, "/api/v2/backups/runs/run-1"},
		{http.MethodPost, "/api/v2/backups/verify-results"},
		{http.MethodPost, "/api/v2/backups/drills"},
		{http.MethodGet, "/api/v2/backups/policies/pol-1/run"},
		{http.MethodGet, "/api/v2/backups/policies/pol-1/verify-pbs"},
		{http.MethodGet, "/api/v2/backups/runs/run-1/drill"},
		{http.MethodGet, "/api/v2/backups/evaluate-due"},
	}
	for _, tc := range badMethods {
		rec := h.doJSON(t, tc.method, tc.path, nil, adminCookie, adminHeaders)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("unsupported %s %s = %d %s, want 405", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 6. Unknown subpaths and empty segments return 404 after auth.
	for _, p := range []string{
		"/api/v2/backups/",
		"/api/v2/backups/unknown",
		"/api/v2/backups/policies/pol-1/other",
		"/api/v2/backups/policies//run",
		"/api/v2/backups/runs//drill",
	} {
		rec := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("GET %s = %d %s, want 404 shadow", p, rec.Code, rec.Body.String())
		}
	}

	// 7. Nil deps.Backups fails closed with 503 shadow.
	h.server.deps.Backups = nil
	rec := h.doJSON(t, http.MethodGet, "/api/v2/backups/status", nil, adminCookie, nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("nil Backups service = %d %s, want 503 shadow", rec.Code, rec.Body.String())
	}
}

func TestBackupsHandlersPoliciesCRUDPatchMergeValidationAndErrors(t *testing.T) {
	env := newBackupsAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	rawPost := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8090"+path, strings.NewReader(body))
		req.Host = "127.0.0.1:8090"
		req.AddCookie(adminCookie)
		req.Header.Set(auth.CSRFHeaderName, adminCSRF)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.server.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Strict JSON decoding rejects unknown fields, trailing tokens, and null.
	for _, body := range []string{
		`{"id":"p1","name":"P","kind":"core_archive","interval_s":3600,"unknown":1}`,
		`{"id":"p1","name":"P","kind":"core_archive","interval_s":3600}{"extra":true}`,
		`null`,
		``,
	} {
		if rec := rawPost("/api/v2/backups/policies", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("strict POST body %q = %d %s, want 400", body, rec.Code, rec.Body.String())
		}
	}

	// 2. Invalid query limits, IDs, and control chars return 400.
	badQueries := []string{
		"/api/v2/backups/runs?limit=0",
		"/api/v2/backups/runs?limit=501",
		"/api/v2/backups/runs?limit=abc",
		"/api/v2/backups/runs?policy_id=BAD_ID",
		"/api/v2/backups/runs?policy_id=bad%0a",
		"/api/v2/backups/verify-results?limit=0",
		"/api/v2/backups/verify-results?policy_id=BAD",
		"/api/v2/backups/drills?limit=501",
		"/api/v2/backups/drills?policy_id=BAD",
		"/api/v2/backups/drills?run_id=BAD",
		"/api/v2/backups/policies/BAD",
		"/api/v2/backups/runs/BAD",
	}
	for _, p := range badQueries {
		if rec := h.doJSON(t, http.MethodGet, p, nil, opCookie, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", p, rec.Code, rec.Body.String())
		}
	}

	// 3. Create core_archive policy (201) -> duplicate (409) -> missing (404).
	coreBody := map[string]any{
		"id": "core-main", "name": "Core Main", "kind": "core_archive",
		"enabled": true, "interval_s": 3600, "drill_interval_s": 7200,
		"retain_count": 3, "include_lexicon": true,
	}
	rec := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies", coreBody, adminCookie, adminHeaders)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) ||
		!strings.Contains(rec.Body.String(), `"enabled":true`) || !strings.Contains(rec.Body.String(), `"include_lexicon":true`) {
		t.Fatalf("POST core_archive = %d %s", rec.Code, rec.Body.String())
	}
	if dup := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies", coreBody, adminCookie, adminHeaders); dup.Code != http.StatusConflict {
		t.Fatalf("duplicate POST policy = %d, want 409", dup.Code)
	}
	if miss := h.doJSON(t, http.MethodGet, "/api/v2/backups/policies/missing-pol", nil, opCookie, nil); miss.Code != http.StatusNotFound {
		t.Fatalf("missing GET policy = %d, want 404", miss.Code)
	}
	if missRun := h.doJSON(t, http.MethodGet, "/api/v2/backups/runs/missing-run", nil, opCookie, nil); missRun.Code != http.StatusNotFound {
		t.Fatalf("missing GET run = %d, want 404", missRun.Code)
	}

	// 4. PATCH partial merge preserves enabled, include_lexicon, intervals, retain_count.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/backups/policies/core-main", map[string]any{
		"name": "Core Main Renamed",
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) ||
		!strings.Contains(rec.Body.String(), `"include_lexicon":true`) ||
		!strings.Contains(rec.Body.String(), `"retain_count":3`) ||
		!strings.Contains(rec.Body.String(), `"drill_interval_s":7200`) {
		t.Fatalf("PATCH partial merge did not preserve fields: %d %s", rec.Code, rec.Body.String())
	}

	// Reject id/kind change and invalid zero values on PATCH (400).
	badPatches := []map[string]any{
		{"id": "other-id"},
		{"kind": "pbs_monitor"},
		{"retain_count": 0},
		{"pbs_stale_hours": 0},
		{"pbs_timeout_ms": 0},
		{"pbs_timeout_ms": 500},
		{"interval_s": 10},
	}
	for _, bp := range badPatches {
		if r := h.doJSON(t, http.MethodPatch, "/api/v2/backups/policies/core-main", bp, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
			t.Fatalf("bad PATCH %+v = %d %s, want 400", bp, r.Code, r.Body.String())
		}
	}

	// Toggle booleans explicitly to false.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/backups/policies/core-main", map[string]any{
		"enabled": false, "include_lexicon": false, "retain_count": 2,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) ||
		!strings.Contains(rec.Body.String(), `"include_lexicon":false`) ||
		!strings.Contains(rec.Body.String(), `"retain_count":2`) {
		t.Fatalf("PATCH toggle false failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. PBS monitor write-only Vault credentials preservation, partial update, and clear.
	const pbsSecret = "pbs-handler-super-secret-2026"
	const pbsSecret2 = "pbs-handler-rotated-secret-2026"
	const pbsAuthID = "synapse@pbs!api"
	rec = h.doJSON(t, http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "pbs-mon", "name": "PBS Monitor", "kind": "pbs_monitor",
		"enabled": true, "interval_s": 3600, "pbs_datastore": "prod-ds",
		"pbs_base_url": env.pbsSrv.URL, "pbs_auth_id": pbsAuthID, "pbs_auth_secret": pbsSecret,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"pbs_configured":true`) ||
		strings.Contains(rec.Body.String(), pbsSecret) || strings.Contains(rec.Body.String(), pbsAuthID) {
		t.Fatalf("POST pbs_monitor = %d %s", rec.Code, rec.Body.String())
	}

	// PATCH non-secret fields preserves Vault PBS credentials.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/backups/policies/pbs-mon", map[string]any{
		"pbs_node": "pve2", "pbs_stale_hours": 12, "pbs_timeout_ms": 4000,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pbs_configured":true`) ||
		!strings.Contains(rec.Body.String(), `"pbs_node":"pve2"`) ||
		!strings.Contains(rec.Body.String(), `"pbs_stale_hours":12`) ||
		strings.Contains(rec.Body.String(), pbsSecret) {
		t.Fatalf("PATCH pbs_monitor preserve failed: %d %s", rec.Code, rec.Body.String())
	}

	// PATCH rotating only pbs_auth_secret preserves URL and auth_id.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/backups/policies/pbs-mon", map[string]any{
		"pbs_auth_secret": pbsSecret2,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pbs_configured":true`) ||
		strings.Contains(rec.Body.String(), pbsSecret2) {
		t.Fatalf("PATCH pbs_monitor rotate secret failed: %d %s", rec.Code, rec.Body.String())
	}

	// PATCH clear_pbs_credentials deletes Vault credentials.
	rec = h.doJSON(t, http.MethodPatch, "/api/v2/backups/policies/pbs-mon", map[string]any{
		"clear_pbs_credentials": true,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pbs_configured":false`) {
		t.Fatalf("PATCH clear_pbs_credentials failed: %d %s", rec.Code, rec.Body.String())
	}

	// Operator GET single policy succeeds (200); DELETE removes policy (200).
	if r := h.doJSON(t, http.MethodGet, "/api/v2/backups/policies/pbs-mon", nil, opCookie, nil); r.Code != http.StatusOK {
		t.Fatalf("operator GET policy = %d, want 200", r.Code)
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/backups/policies/pbs-mon", nil, adminCookie, adminHeaders); r.Code != http.StatusOK ||
		!strings.Contains(r.Body.String(), `"deleted":"pbs-mon"`) {
		t.Fatalf("DELETE policy = %d %s", r.Code, r.Body.String())
	}

	// 6. Capacity cap (409) when reaching MaxBackupPolicies.
	for i := 0; i < store.MaxBackupPolicies; i++ {
		id := fmt.Sprintf("cap-%03d", i)
		if i == 0 {
			continue // core-main already exists
		}
		if err := h.store.CreateBackupPolicy(context.Background(), store.BackupPolicyRecord{
			ID: id, Name: id, Kind: backupsvc.KindCoreArchive, Enabled: false,
			IntervalS: 3600, RetainCount: 1, PBSNode: "localhost", PBSStaleHours: 24, PBSTimeoutMS: 5000,
			CreatedAt: "2026-12-19T12:00:00Z", UpdatedAt: "2026-12-19T12:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/backups/policies", map[string]any{
		"id": "cap-overflow", "name": "Overflow", "kind": "core_archive", "interval_s": 3600,
	}, adminCookie, adminHeaders); r.Code != http.StatusConflict {
		t.Fatalf("capacity overflow POST = %d %s, want 409", r.Code, r.Body.String())
	}

	// Also verify default error mapping covers ErrPathViolation (400), ErrArchiveTooLarge (413), ErrSecretsUnavailable (503), and 502.
	for _, tc := range []struct {
		err  error
		code int
	}{
		{backupsvc.ErrPathViolation, http.StatusBadRequest},
		{backupsvc.ErrArchiveTooLarge, http.StatusRequestEntityTooLarge},
		{backupsvc.ErrSecretsUnavailable, http.StatusServiceUnavailable},
		{os.ErrPermission, http.StatusBadGateway},
	} {
		rec := httptest.NewRecorder()
		writeBackupsError(rec, tc.err)
		if rec.Code != tc.code {
			t.Fatalf("writeBackupsError(%v) = %d, want %d", tc.err, rec.Code, tc.code)
		}
		if strings.Contains(rec.Body.String(), "permission") {
			t.Fatalf("writeBackupsError leaked raw error: %s", rec.Body.String())
		}
	}
}
