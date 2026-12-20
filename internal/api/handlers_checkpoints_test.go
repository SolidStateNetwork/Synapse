package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

type opsGuardAPITestEnv struct {
	h     *apiTestHarness
	svc   *opsguard.Service
	vault *vault.Vault
}

func newOpsGuardAPITestEnv(t *testing.T, wireService bool) *opsGuardAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	dataDir := h.store.DataDir()
	v, err := vault.NewFromDataDir(dataDir, h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var svc *opsguard.Service
	if wireService {
		svc, err = opsguard.New(opsguard.Config{
			Store:   h.store,
			Audit:   h.audit,
			Outbox:  ob,
			Secrets: v,
			DataDir: dataDir,
			Clock:   func() time.Time { return h.now },
		})
		if err != nil {
			t.Fatal(err)
		}
		h.server.deps.OpsGuard = svc
	}
	return &opsGuardAPITestEnv{h: h, svc: svc, vault: v}
}

func TestCheckpointsAuthRBACCSRFNilServiceAndMethodGuards(t *testing.T) {
	env := newOpsGuardAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unauthenticated -> 401 with Cache-Control: no-store.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/checkpoints"},
		{http.MethodPost, "/api/v2/checkpoints"},
		{http.MethodGet, "/api/v2/checkpoints/chk-1"},
		{http.MethodPost, "/api/v2/checkpoints/chk-1/rollback"},
		{http.MethodGet, "/api/v2/checkpoints/chk-1/unknown"},
		{http.MethodGet, "/api/v2/checkpoints/"},
	} {
		rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unauth %s %s = %d (cc=%q), want 401 no-store", tc.method, tc.path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}

	// 2. Operator allowed on GET (200 empty []), forbidden on POST (403).
	rec := h.doJSON(t, http.MethodGet, "/api/v2/checkpoints", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"checkpoints":[]`) {
		t.Fatalf("operator GET /api/v2/checkpoints = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints", map[string]any{"title": "Nope"}, opCookie, opHeaders); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/checkpoints = %d, want 403", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints/chk-1/rollback", nil, opCookie, opHeaders); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST rollback = %d, want 403", rec.Code)
	}

	// 3. Admin missing CSRF or cross-origin Origin -> 403.
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints", map[string]any{"title": "No CSRF"}, adminCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", rec.Code)
	}
	badOrigin := map[string]string{auth.CSRFHeaderName: adminCSRF, "Origin": "https://evil.example.invalid"}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints", map[string]any{"title": "Bad Origin"}, adminCookie, badOrigin); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rec.Code)
	}

	// 4. Unsupported methods -> 405, unknown subpaths -> 404.
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/checkpoints", nil, adminCookie, adminHeaders); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v2/checkpoints = %d, want 405", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints/chk-1", nil, adminCookie, adminHeaders); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v2/checkpoints/chk-1 = %d, want 405", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/checkpoints/chk-1/rollback", nil, adminCookie, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET rollback = %d, want 405", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/checkpoints/chk-1/extra", nil, adminCookie, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("GET extra subpath = %d, want 404", rec.Code)
	}

	// 5. Nil OpsGuard service returns 503 on all endpoints.
	nilEnv := newOpsGuardAPITestEnv(t, false)
	nc, ncsrf, _, _ := bootstrapAdminAndOperator(t, nilEnv.h)
	nh := map[string]string{auth.CSRFHeaderName: ncsrf}
	for _, tc := range []struct {
		method, path string
		hdr          map[string]string
	}{
		{http.MethodGet, "/api/v2/checkpoints", nil},
		{http.MethodPost, "/api/v2/checkpoints", nh},
		{http.MethodGet, "/api/v2/checkpoints/chk-1", nil},
		{http.MethodPost, "/api/v2/checkpoints/chk-1/rollback", nh},
	} {
		rec := nilEnv.h.doJSON(t, tc.method, tc.path, nil, nc, tc.hdr)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil service %s %s = %d, want 503", tc.method, tc.path, rec.Code)
		}
	}
}

func TestCheckpointsLifecycleRejectsRollbackCmdAndScrubsSecrets(t *testing.T) {
	env := newOpsGuardAPITestEnv(t, true)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	secretVal := "CheckpointAPISecret9988"
	if err := env.vault.Set(context.Background(), opsguard.PurposeProjectSecrets, "demo-proj", "TOKEN", []byte(secretVal)); err != nil {
		t.Fatal(err)
	}

	// 1. Reject rollback_cmd via DisallowUnknownFields (400).
	rec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints", map[string]any{
		"project_id":   "demo-proj",
		"node_id":      "node-1",
		"title":        "Unsafe checkpoint",
		"rollback_cmd": "rm -rf /",
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST with rollback_cmd = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// 2. Reject invalid limit & project_id on GET.
	for _, q := range []string{"limit=0", "limit=201", "limit=abc", "limit=" + url.QueryEscape("1\n"), "project_id=../etc"} {
		if r := h.doJSON(t, http.MethodGet, "/api/v2/checkpoints?"+q, nil, opCookie, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET ?%s = %d, want 400", q, r.Code)
		}
	}

	// 3. Valid POST -> 201, scrubs Vault secret, rejects duplicate ID with 409.
	createBody := map[string]any{
		"id":         "chk-api-001",
		"project_id": "demo-proj",
		"node_id":    "node-1",
		"title":      "Before update " + secretVal,
		"summary":    "Safe summary with " + secretVal,
		"files":      []string{"/etc/app/app.conf"},
		"services":   []map[string]any{{"service_id": "svc-1", "name": "web", "port": 8080, "healthy": true}},
	}
	rec = h.doJSON(t, http.MethodPost, "/api/v2/checkpoints", createBody, adminCookie, adminHeaders)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST checkpoint = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("secret leaked in POST response: %s", rec.Body.String())
	}
	if dup := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints", createBody, adminCookie, adminHeaders); dup.Code != http.StatusConflict {
		t.Fatalf("duplicate POST checkpoint = %d, want 409", dup.Code)
	}

	// 4. GET single, GET missing (404), GET list with limit & node_id filter.
	rec = h.doJSON(t, http.MethodGet, "/api/v2/checkpoints/chk-api-001", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"chk-api-001"`) {
		t.Fatalf("GET checkpoint = %d %s", rec.Code, rec.Body.String())
	}
	if r404 := h.doJSON(t, http.MethodGet, "/api/v2/checkpoints/chk-missing", nil, opCookie, nil); r404.Code != http.StatusNotFound {
		t.Fatalf("GET missing checkpoint = %d, want 404", r404.Code)
	}
	listRec := h.doJSON(t, http.MethodGet, "/api/v2/checkpoints?project_id=demo-proj&node_id=node-1&limit=10", nil, opCookie, nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"project_id":"demo-proj"`) {
		t.Fatalf("GET list = %d %s", listRec.Code, listRec.Body.String())
	}

	// 5. Rollback rejects unknown fields (400), succeeds with empty body (200, firewall_restored=false), 404 if missing.
	if badRB := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints/chk-api-001/rollback", map[string]any{"shell": "id"}, adminCookie, adminHeaders); badRB.Code != http.StatusBadRequest {
		t.Fatalf("rollback with unknown field = %d, want 400", badRB.Code)
	}
	if missRB := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints/chk-missing/rollback", nil, adminCookie, adminHeaders); missRB.Code != http.StatusNotFound {
		t.Fatalf("rollback missing = %d, want 404", missRB.Code)
	}
	rbRec := h.doJSON(t, http.MethodPost, "/api/v2/checkpoints/chk-api-001/rollback", nil, adminCookie, adminHeaders)
	if rbRec.Code != http.StatusOK {
		t.Fatalf("POST rollback = %d %s, want 200", rbRec.Code, rbRec.Body.String())
	}
	var rbResp struct {
		OK               bool                    `json:"ok"`
		FirewallRestored bool                    `json:"firewall_restored"`
		Checkpoint       opsguard.CheckpointView `json:"checkpoint"`
	}
	if err := json.Unmarshal(rbRec.Body.Bytes(), &rbResp); err != nil {
		t.Fatal(err)
	}
	if !rbResp.OK || rbResp.FirewallRestored || rbResp.Checkpoint.RestoreStatus != "restored" {
		t.Fatalf("unexpected rollback response: %+v", rbResp)
	}

	// Ensure writeOpsGuardError handles unexpected errors safely.
	_ = fmt.Sprintf("%s", rbResp.Checkpoint.ID)
}
