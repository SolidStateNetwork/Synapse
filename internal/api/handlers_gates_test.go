package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gatecheck"
)

func TestGatesAPIRBACStatusEvaluateAndExport(t *testing.T) {
	h := newAPITestHarness(t)
	adminC, adminCSR, opC, opCSR := seedArchiveUsers(t, h)
	admH := map[string]string{auth.CSRFHeaderName: adminCSR}

	// Unauth -> 401
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates", nil, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/v2/gates expected 401, got %d", r.Code)
	}
	// Bearer header -> 401
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates", nil, opC, map[string]string{"Authorization": "Bearer fake"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("bearer header expected 401, got %d", r.Code)
	}
	// Operator GET status -> 200
	stRec := h.doJSON(t, http.MethodGet, "/api/v2/gates/status", nil, opC, nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("operator GET status expected 200, got %d: %s", stRec.Code, stRec.Body.String())
	}
	if !strings.Contains(stRec.Body.String(), `"cutover_allowed":false`) || stRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected status response: %s", stRec.Body.String())
	}
	// Operator POST evaluate -> 403
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", `{}`, opC, map[string]string{auth.CSRFHeaderName: opCSR}); r.Code != http.StatusForbidden {
		t.Fatalf("operator POST evaluate expected 403, got %d", r.Code)
	}
	// Admin missing CSRF -> 403
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", `{}`, adminC, nil); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF expected 403, got %d", r.Code)
	}
	// Admin cross-origin -> 403
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", `{}`, adminC, map[string]string{auth.CSRFHeaderName: adminCSR, "Origin": "https://evil.example"}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin expected 403, got %d", r.Code)
	}
	// Method not allowed -> 405 + Allow
	mRec := h.doJSON(t, http.MethodPost, "/api/v2/gates", nil, adminC, admH)
	if mRec.Code != http.StatusMethodNotAllowed || mRec.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("expected 405 Allow=GET, got %d Allow=%q", mRec.Code, mRec.Header().Get("Allow"))
	}
	// Query validation -> 400
	for _, p := range []string{
		"/api/v2/gates?",
		"/api/v2/gates?unknown=1",
		"/api/v2/gates?verdict=invalid",
		"/api/v2/gates?limit=0",
		"/api/v2/gates?limit=201",
		"/api/v2/gates/export?format=xml",
		"/api/v2/gates/export?evaluation_id=../bad",
	} {
		if r := h.doJSON(t, http.MethodGet, p, nil, opC, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET %s expected 400, got %d: %s", p, r.Code, r.Body.String())
		}
	}
	// Unknown subpath -> 404
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates/nope", nil, opC, nil); r.Code != http.StatusNotFound {
		t.Fatalf("unknown subpath expected 404, got %d", r.Code)
	}
	// Unknown field -> 400
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", `{"bad":1}`, adminC, admH); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown field expected 400, got %d", r.Code)
	}
	// Oversized body -> 413
	big := `{"x":"` + strings.Repeat("a", maxJSONBytes+16) + `"}`
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", big, adminC, admH); r.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d", r.Code)
	}
	// Out-of-range targets -> 422
	if r := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", map[string]any{"shadow_days": -1}, adminC, admH); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid target expected 422, got %d: %s", r.Code, r.Body.String())
	}

	// Read-only evaluate (persist=false)
	evRec := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", map[string]any{"persist": false}, adminC, admH)
	if evRec.Code != http.StatusOK {
		t.Fatalf("evaluate persist=false expected 200, got %d: %s", evRec.Code, evRec.Body.String())
	}
	var evResp struct {
		OK        bool             `json:"ok"`
		Persisted bool             `json:"persisted"`
		Report    gatecheck.Report `json:"report"`
	}
	if err := json.Unmarshal(evRec.Body.Bytes(), &evResp); err != nil {
		t.Fatal(err)
	}
	if !evResp.OK || evResp.Persisted || evResp.Report.CutoverAllowed || evResp.Report.OverallVerdict != gatecheck.VerdictBlocked {
		t.Fatalf("unexpected evaluate response: %+v", evResp)
	}
	rows, err := h.store.ListReplacementGateEvaluations(context.Background(), "", 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected 0 persisted rows, got %d err=%v", len(rows), err)
	}

	// Persisted evaluate (persist=true)
	evRec2 := h.doJSON(t, http.MethodPost, "/api/v2/gates/evaluate", map[string]any{"persist": true, "shadow_days": 14, "panic_shadow_days": 28, "standby_days": 30}, adminC, admH)
	if evRec2.Code != http.StatusOK {
		t.Fatalf("evaluate persist=true expected 200, got %d: %s", evRec2.Code, evRec2.Body.String())
	}
	rows, err = h.store.ListReplacementGateEvaluations(context.Background(), "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected 1 persisted row, got %d err=%v", len(rows), err)
	}
	evalID := rows[0].ID

	// GET /api/v2/gates shows latest evaluation
	stRec2 := h.doJSON(t, http.MethodGet, "/api/v2/gates?verdict=blocked&limit=5", nil, opC, nil)
	if stRec2.Code != http.StatusOK || !strings.Contains(stRec2.Body.String(), evalID) {
		t.Fatalf("expected status to include %s, got %d: %s", evalID, stRec2.Code, stRec2.Body.String())
	}

	// Export fresh JSON (raw attachment)
	exJSON := h.doJSON(t, http.MethodGet, "/api/v2/gates/export?format=json", nil, opC, nil)
	if exJSON.Code != http.StatusOK {
		t.Fatalf("export json expected 200, got %d: %s", exJSON.Code, exJSON.Body.String())
	}
	if exJSON.Header().Get("X-Content-Type-Options") != "nosniff" ||
		exJSON.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(exJSON.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("missing attachment security headers: %v", exJSON.Header())
	}

	// Export saved evaluation as Markdown
	exMD := h.doJSON(t, http.MethodGet, "/api/v2/gates/export?format=markdown&evaluation_id="+evalID, nil, opC, nil)
	if exMD.Code != http.StatusOK || !strings.Contains(exMD.Header().Get("Content-Type"), "text/markdown") {
		t.Fatalf("export markdown expected 200 markdown, got %d headers=%v body=%s", exMD.Code, exMD.Header(), exMD.Body.String())
	}
	if !strings.Contains(exMD.Body.String(), "cutover_allowed: false") {
		t.Fatalf("missing cutover_allowed: false in markdown: %s", exMD.Body.String())
	}

	// Missing evaluation_id -> 404
	if r := h.doJSON(t, http.MethodGet, "/api/v2/gates/export?evaluation_id=gate-missing-1", nil, opC, nil); r.Code != http.StatusNotFound {
		t.Fatalf("missing eval ID expected 404, got %d", r.Code)
	}

	// Audit chain valid
	rep, err := h.audit.Verify(context.Background())
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: rep=%+v err=%v", rep, err)
	}
}
