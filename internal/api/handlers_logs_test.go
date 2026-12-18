package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/logs"
)

type inProcessLogsCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
	callErr   error
}

func newInProcessLogsCaller(t *testing.T, workspaceDir string, nowFn func() time.Time) *inProcessLogsCaller {
	t.Helper()
	const tok = "inproc-logs-module-token"
	eng, err := logs.New(logs.Config{
		Version:       logs.ModuleVersion,
		ModuleToken:   tok,
		WorkspaceRoot: workspaceDir,
		Clock:         nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcessLogsCaller{
		available: true,
		token:     tok,
		handler:   eng.Handler(),
	}
}

func (c *inProcessLogsCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcessLogsCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcessLogsCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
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
	req := httptest.NewRequestWithContext(ctx, method, "http://logs.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type logsAPITestEnv struct {
	h            *apiTestHarness
	vault        *vault.Vault
	outbox       *events.Outbox
	caller       *inProcessLogsCaller
	svc          *logsvc.Service
	workspaceDir string
}

func newLogsAPITestEnv(t *testing.T) *logsAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	workspaceDir := filepath.Join(h.store.DataDir(), "workspaces")
	if err := os.MkdirAll(filepath.Join(workspaceDir, "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	caller := newInProcessLogsCaller(t, workspaceDir, func() time.Time { return h.now })
	svc, err := logsvc.New(logsvc.Config{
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
	h.server.deps.Logs = svc
	return &logsAPITestEnv{h: h, vault: v, outbox: ob, caller: caller, svc: svc, workspaceDir: workspaceDir}
}

func TestLogsHandlersAuthRBACCSRFMethodAndUnknownRoutes(t *testing.T) {
	env := newLogsAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// 1. Unauthenticated requests return 401 across all /api/v2/logs/* routes.
	unauthCases := []struct{ method, path string }{
		{http.MethodGet, "/api/v2/logs/queries"},
		{http.MethodPost, "/api/v2/logs/queries"},
		{http.MethodGet, "/api/v2/logs/queries/q-1"},
		{http.MethodPatch, "/api/v2/logs/queries/q-1"},
		{http.MethodDelete, "/api/v2/logs/queries/q-1"},
		{http.MethodGet, "/api/v2/logs/bookmarks"},
		{http.MethodPost, "/api/v2/logs/bookmarks"},
		{http.MethodDelete, "/api/v2/logs/bookmarks/b-1"},
		{http.MethodPost, "/api/v2/logs/query"},
		{http.MethodPost, "/api/v2/logs/detect-burst"},
	}
	for _, tc := range unauthCases {
		rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("%s %s unauth = %d %s, want 401 shadow", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Missing CSRF on mutating / POST endpoints returns 403.
	csrfCases := []struct {
		method string
		path   string
		cookie *http.Cookie
	}{
		{http.MethodPost, "/api/v2/logs/queries", adminCookie},
		{http.MethodPatch, "/api/v2/logs/queries/q-1", adminCookie},
		{http.MethodDelete, "/api/v2/logs/queries/q-1", adminCookie},
		{http.MethodPost, "/api/v2/logs/bookmarks", adminCookie},
		{http.MethodDelete, "/api/v2/logs/bookmarks/b-1", adminCookie},
		{http.MethodPost, "/api/v2/logs/query", opCookie},
		{http.MethodPost, "/api/v2/logs/detect-burst", opCookie},
	}
	for _, tc := range csrfCases {
		rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, tc.cookie, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s missing CSRF = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. Operator RBAC: 403 on admin-only saved-query & bookmark mutations.
	opForbidden := []struct{ method, path string }{
		{http.MethodPost, "/api/v2/logs/queries"},
		{http.MethodPatch, "/api/v2/logs/queries/q-1"},
		{http.MethodDelete, "/api/v2/logs/queries/q-1"},
		{http.MethodPost, "/api/v2/logs/bookmarks"},
		{http.MethodDelete, "/api/v2/logs/bookmarks/b-1"},
	}
	for _, tc := range opForbidden {
		rec := h.doJSON(t, tc.method, tc.path, map[string]any{}, opCookie, opHeaders)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 4. Method-not-allowed (405) and unknown subpaths (404).
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/logs/queries", nil, adminCookie, adminHeaders); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v2/logs/queries = %d, want 405", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/logs/query", nil, opCookie, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v2/logs/query = %d, want 405", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/logs/detect-burst", nil, opCookie, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v2/logs/detect-burst = %d, want 405", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/logs/bookmarks/b-1", map[string]any{}, adminCookie, adminHeaders); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PATCH /api/v2/logs/bookmarks/b-1 = %d, want 405", rec.Code)
	}
	for _, unknownPath := range []string{"/api/v2/logs/unknown", "/api/v2/logs/queries//bad", "/api/v2/logs/queries/a/b"} {
		if rec := h.doJSON(t, http.MethodGet, unknownPath, nil, adminCookie, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", unknownPath, rec.Code)
		}
	}
}

func TestLogsHandlersCRUDLiveQueryBurstScrubbingAndOffline503(t *testing.T) {
	env := newLogsAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	// Seed a real project secret in Vault and a workspace log file containing it.
	const vaultSecret = "vlt-api-handler-secret-998877"
	if err := env.vault.Set(context.Background(), vault.PurposeProjectSecrets, "project:web", "JWT_SECRET", []byte(vaultSecret)); err != nil {
		t.Fatal(err)
	}
	tsStr := h.now.UTC().Add(-30 * time.Second).Format(time.RFC3339)
	logContent := strings.Join([]string{
		tsStr + " ERROR Token sign failed with secret " + vaultSecret,
		tsStr + " ERROR Retry 1 failed with " + vaultSecret,
		tsStr + " ERROR Retry 2 failed with Bearer super-bearer-tok",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(env.workspaceDir, "demo", "service.log"), []byte(logContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Saved Queries CRUD + ID-immutable PATCH + operator GET
	createRec := h.doJSON(t, http.MethodPost, "/api/v2/logs/queries", map[string]any{
		"id":          "demo-errors",
		"name":        "Demo Service Errors",
		"source":      "workspace",
		"target":      "demo/service.log",
		"level":       "error",
		"limit_lines": 50,
	}, adminCookie, adminHeaders)
	if createRec.Code != http.StatusCreated || !strings.Contains(createRec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("POST /api/v2/logs/queries = %d %s", createRec.Code, createRec.Body.String())
	}
	// Duplicate returns 409
	if dupRec := h.doJSON(t, http.MethodPost, "/api/v2/logs/queries", map[string]any{
		"id": "demo-errors", "name": "Dup", "source": "workspace", "target": "demo/service.log",
	}, adminCookie, adminHeaders); dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate query = %d, want 409", dupRec.Code)
	}

	// Operator can list and get saved queries
	listRec := h.doJSON(t, http.MethodGet, "/api/v2/logs/queries", nil, opCookie, nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"module_available":true`) || !strings.Contains(listRec.Body.String(), `"demo-errors"`) {
		t.Fatalf("operator GET /api/v2/logs/queries = %d %s", listRec.Code, listRec.Body.String())
	}
	if getRec := h.doJSON(t, http.MethodGet, "/api/v2/logs/queries/demo-errors", nil, opCookie, nil); getRec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/v2/logs/queries/demo-errors = %d", getRec.Code)
	}
	if missRec := h.doJSON(t, http.MethodGet, "/api/v2/logs/queries/missing-q", nil, opCookie, nil); missRec.Code != http.StatusNotFound {
		t.Fatalf("GET missing query = %d, want 404", missRec.Code)
	}

	// PATCH rejects mismatched ID (400) and merges partial fields cleanly
	if badPatch := h.doJSON(t, http.MethodPatch, "/api/v2/logs/queries/demo-errors", map[string]any{
		"id": "other-id",
	}, adminCookie, adminHeaders); badPatch.Code != http.StatusBadRequest {
		t.Fatalf("PATCH mismatched id = %d, want 400", badPatch.Code)
	}
	patchRec := h.doJSON(t, http.MethodPatch, "/api/v2/logs/queries/demo-errors", map[string]any{
		"name":        "Patched Demo Errors",
		"source":      "workspace",
		"target":      "demo/service.log",
		"level":       "error",
		"contains":    "failed",
		"limit_lines": 75,
	}, adminCookie, adminHeaders)
	if patchRec.Code != http.StatusOK || !strings.Contains(patchRec.Body.String(), `"Patched Demo Errors"`) || !strings.Contains(patchRec.Body.String(), `"limit_lines":75`) {
		t.Fatalf("PATCH /api/v2/logs/queries/demo-errors = %d %s", patchRec.Code, patchRec.Body.String())
	}

	// Not-found workspace file returns 200 OK with ok:false and error_class:"not_found" on both query and detect-burst
	missQ := h.doJSON(t, http.MethodPost, "/api/v2/logs/query", map[string]any{
		"source": "workspace", "target": "demo/nonexistent.log",
	}, opCookie, opHeaders)
	if missQ.Code != http.StatusOK || !strings.Contains(missQ.Body.String(), `"ok":false`) || !strings.Contains(missQ.Body.String(), `"error_class":"not_found"`) {
		t.Fatalf("missing file query = %d %s", missQ.Code, missQ.Body.String())
	}
	missB := h.doJSON(t, http.MethodPost, "/api/v2/logs/detect-burst", map[string]any{
		"source": "workspace", "target": "demo/nonexistent.log",
	}, opCookie, opHeaders)
	if missB.Code != http.StatusOK || !strings.Contains(missB.Body.String(), `"ok":false`) || !strings.Contains(missB.Body.String(), `"error_class":"not_found"`) {
		t.Fatalf("missing file detect-burst = %d %s", missB.Code, missB.Body.String())
	}

	// 2. Bookmarks CRUD + operator GET
	bmCreate := h.doJSON(t, http.MethodPost, "/api/v2/logs/bookmarks", map[string]any{
		"id":        "spike-start",
		"name":      "Error Spike Anchor",
		"source":    "workspace",
		"target":    "demo/service.log",
		"anchor_ts": tsStr,
		"note":      "Investigating error burst",
	}, adminCookie, adminHeaders)
	if bmCreate.Code != http.StatusCreated || !strings.Contains(bmCreate.Body.String(), `"spike-start"`) {
		t.Fatalf("POST /api/v2/logs/bookmarks = %d %s", bmCreate.Code, bmCreate.Body.String())
	}
	bmList := h.doJSON(t, http.MethodGet, "/api/v2/logs/bookmarks", nil, opCookie, nil)
	if bmList.Code != http.StatusOK || !strings.Contains(bmList.Body.String(), `"spike-start"`) || !strings.Contains(bmList.Body.String(), `"module_available":true`) {
		t.Fatalf("operator GET /api/v2/logs/bookmarks = %d %s", bmList.Code, bmList.Body.String())
	}

	// 3. Public HTTP API MUST reject redact_secrets (400 Bad Request via DisallowUnknownFields)!
	if leakAttempt := h.doJSON(t, http.MethodPost, "/api/v2/logs/query", map[string]any{
		"source":         "workspace",
		"target":         "demo/service.log",
		"redact_secrets": []string{"caller-injected"},
	}, opCookie, opHeaders); leakAttempt.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/v2/logs/query with redact_secrets = %d %s, want 400", leakAttempt.Code, leakAttempt.Body.String())
	}
	if leakBurst := h.doJSON(t, http.MethodPost, "/api/v2/logs/detect-burst", map[string]any{
		"source":         "workspace",
		"target":         "demo/service.log",
		"redact_secrets": []string{"caller-injected"},
	}, opCookie, opHeaders); leakBurst.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/v2/logs/detect-burst with redact_secrets = %d %s, want 400", leakBurst.Code, leakBurst.Body.String())
	}

	// 4. Operator can execute live POST /api/v2/logs/query and POST /api/v2/logs/detect-burst; Vault secret is scrubbed.
	qRec := h.doJSON(t, http.MethodPost, "/api/v2/logs/query", map[string]any{
		"source": "workspace",
		"target": "demo/service.log",
		"limit":  20,
	}, opCookie, opHeaders)
	if qRec.Code != http.StatusOK || !strings.Contains(qRec.Body.String(), `"ok":true`) ||
		!strings.Contains(qRec.Body.String(), `"module_available":true`) ||
		!strings.Contains(qRec.Body.String(), "[REDACTED_SECRET]") ||
		strings.Contains(qRec.Body.String(), vaultSecret) ||
		strings.Contains(qRec.Body.String(), "super-bearer-tok") {
		t.Fatalf("POST /api/v2/logs/query = %d %s", qRec.Code, qRec.Body.String())
	}

	bRec := h.doJSON(t, http.MethodPost, "/api/v2/logs/detect-burst", map[string]any{
		"source":         "workspace",
		"target":         "demo/service.log",
		"window_seconds": 300,
		"threshold":      3,
	}, opCookie, opHeaders)
	if bRec.Code != http.StatusOK || !strings.Contains(bRec.Body.String(), `"burst_detected":true`) ||
		strings.Contains(bRec.Body.String(), vaultSecret) ||
		strings.Contains(bRec.Body.String(), "super-bearer-tok") {
		t.Fatalf("POST /api/v2/logs/detect-burst = %d %s", bRec.Code, bRec.Body.String())
	}

	// 5. Disable logs module: SQLite GET/DELETE stay 200 with module_available:false, while live query & detect-burst return 503 "logs module unavailable".
	env.caller.setAvailable(false)
	offList := h.doJSON(t, http.MethodGet, "/api/v2/logs/queries", nil, opCookie, nil)
	if offList.Code != http.StatusOK || !strings.Contains(offList.Body.String(), `"module_available":false`) {
		t.Fatalf("offline GET /api/v2/logs/queries = %d %s", offList.Code, offList.Body.String())
	}
	offQ := h.doJSON(t, http.MethodPost, "/api/v2/logs/query", map[string]any{
		"source": "workspace", "target": "demo/service.log",
	}, opCookie, opHeaders)
	if offQ.Code != http.StatusServiceUnavailable || !strings.Contains(offQ.Body.String(), `"logs module unavailable"`) {
		t.Fatalf("disabled POST /api/v2/logs/query = %d %s, want 503 logs module unavailable", offQ.Code, offQ.Body.String())
	}
	offB := h.doJSON(t, http.MethodPost, "/api/v2/logs/detect-burst", map[string]any{
		"source": "workspace", "target": "demo/service.log",
	}, opCookie, opHeaders)
	if offB.Code != http.StatusServiceUnavailable || !strings.Contains(offB.Body.String(), `"logs module unavailable"`) {
		t.Fatalf("disabled POST /api/v2/logs/detect-burst = %d %s, want 503 logs module unavailable", offB.Code, offB.Body.String())
	}

	if delBM := h.doJSON(t, http.MethodDelete, "/api/v2/logs/bookmarks/spike-start", nil, adminCookie, adminHeaders); delBM.Code != http.StatusOK {
		t.Fatalf("offline DELETE bookmark = %d %s", delBM.Code, delBM.Body.String())
	}
	if delQ := h.doJSON(t, http.MethodDelete, "/api/v2/logs/queries/demo-errors", nil, adminCookie, adminHeaders); delQ.Code != http.StatusOK {
		t.Fatalf("offline DELETE query = %d %s", delQ.Code, delQ.Body.String())
	}

	// Nil Logs dependency returns 503 cleanly, and writeLogsError maps capacity/secret/result errors deterministically.
	h.server.deps.Logs = nil
	if nilRec := h.doJSON(t, http.MethodGet, "/api/v2/logs/queries", nil, adminCookie, nil); nilRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil Logs service = %d, want 503", nilRec.Code)
	}
	for _, tc := range []struct {
		err      error
		wantCode int
	}{
		{logsvc.ErrCapacity, http.StatusConflict},
		{logsvc.ErrSecretsUnavailable, http.StatusServiceUnavailable},
		{logsvc.ErrInvalidResult, http.StatusBadGateway},
		{errors.New("unexpected"), http.StatusInternalServerError},
	} {
		rr := httptest.NewRecorder()
		writeLogsError(rr, tc.err)
		if rr.Code != tc.wantCode {
			t.Fatalf("writeLogsError(%v) = %d, want %d", tc.err, rr.Code, tc.wantCode)
		}
	}
}
