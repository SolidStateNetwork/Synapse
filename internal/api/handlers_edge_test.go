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
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/edge"
)

type inProcEdgeCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
}

func newInProcEdgeCaller(t *testing.T, nowFn func() time.Time) *inProcEdgeCaller {
	t.Helper()
	const tok = "inproc-edge-module-token"
	eng, err := edge.New(edge.Config{Version: edge.ModuleVersion, ModuleToken: tok, Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcEdgeCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcEdgeCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcEdgeCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcEdgeCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://edge.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type fakeAPIEdgeApplier struct {
	mu        sync.Mutex
	available bool
	failErr   error
	routes    []string
	dns       []string
}

func (a *fakeAPIEdgeApplier) ApplierAvailable(_ context.Context, _ string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.available
}
func (a *fakeAPIEdgeApplier) ApplyRoute(_ context.Context, nodeID string, r edgesvc.NormalizedRoute) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.routes = append(a.routes, "apply:"+nodeID+":"+r.RouteID)
	return a.failErr
}
func (a *fakeAPIEdgeApplier) RemoveRoute(_ context.Context, nodeID string, r edgesvc.NormalizedRoute) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.routes = append(a.routes, "remove:"+nodeID+":"+r.RouteID)
	return a.failErr
}
func (a *fakeAPIEdgeApplier) ApplyDNSRecord(_ context.Context, r edgesvc.NormalizedDNSRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dns = append(a.dns, "apply:"+r.RecordID)
	return a.failErr
}
func (a *fakeAPIEdgeApplier) RemoveDNSRecord(_ context.Context, r edgesvc.NormalizedDNSRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dns = append(a.dns, "remove:"+r.RecordID)
	return a.failErr
}

type apiEdgeCheckpoints struct {
	og      *opsguard.Service
	failErr error
}

func (a *apiEdgeCheckpoints) CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	if a.failErr != nil {
		return "", a.failErr
	}
	cp, err := a.og.CreateCheckpoint(ctx, "edgesvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID, NodeID: nodeID, Title: title, Kind: opsguard.KindManual, Summary: summary, Files: files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}

type edgeAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	caller *inProcEdgeCaller
	app    *fakeAPIEdgeApplier
	cp     *apiEdgeCheckpoints
	svc    *edgesvc.Service
}

func newEdgeAPITestEnv(t *testing.T) *edgeAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	og, err := opsguard.New(opsguard.Config{Store: h.store, Audit: h.audit, Outbox: ob, Secrets: v, DataDir: h.store.DataDir(), Clock: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	caller := newInProcEdgeCaller(t, func() time.Time { return h.now })
	app := &fakeAPIEdgeApplier{available: true}
	cp := &apiEdgeCheckpoints{og: og}
	svc, err := edgesvc.New(edgesvc.Config{
		Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller,
		Secrets: v, Checkpoints: cp, Applier: app,
		DataDir: h.store.DataDir(), AllowLoopbackAdapterHTTP: true,
		Now: func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Edge = svc
	h.server.deps.DataDir = h.store.DataDir()
	return &edgeAPITestEnv{h: h, vault: v, caller: caller, app: app, cp: cp, svc: svc}
}

func TestEdgeHandlersAuthRBACCSRFMethodsAndEmptyLists(t *testing.T) {
	env := newEdgeAPITestEnv(t)
	adminC, adminCSRF, opC, opCSRF := bootstrapAdminAndOperator(t, env.h)

	// Unauthenticated -> 401 with shadow marker and no-store.
	r := env.h.doJSON(t, http.MethodGet, "/api/v2/edge/status", nil, nil, nil)
	if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unauth GET status = %d %s cc=%q", r.Code, r.Body.String(), r.Header().Get("Cache-Control"))
	}

	// Exact /api/v2/edge GET works for operator; POST -> 405 with Allow.
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/edge", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("op GET /api/v2/edge = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge", map[string]any{}, adminC, map[string]string{auth.CSRFHeaderName: adminCSRF}); r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("POST /api/v2/edge = %d Allow=%q, want 405 GET", r.Code, r.Header().Get("Allow"))
	}

	// Empty lists return non-nil [] arrays.
	for _, tc := range []struct{ path, key string }{
		{"/api/v2/edge/adapters", `"adapters":[]`},
		{"/api/v2/edge/routes", `"routes":[]`},
		{"/api/v2/edge/dns", `"records":[]`},
		{"/api/v2/edge/certificates", `"certificates":[]`},
	} {
		r := env.h.doJSON(t, http.MethodGet, tc.path, nil, opC, nil)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), tc.key) {
			t.Fatalf("op GET %s = %d %s, want %s", tc.path, r.Code, r.Body.String(), tc.key)
		}
	}

	// Operator gets 403 on mutations.
	opHdrs := map[string]string{auth.CSRFHeaderName: opCSRF}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/edge/adapters"},
		{http.MethodPatch, "/api/v2/edge/adapters/a1"},
		{http.MethodDelete, "/api/v2/edge/adapters/a1"},
		{http.MethodPost, "/api/v2/edge/adapters/a1/probe"},
		{http.MethodPost, "/api/v2/edge/routes"},
		{http.MethodPut, "/api/v2/edge/routes/r1"},
		{http.MethodDelete, "/api/v2/edge/routes/r1"},
		{http.MethodPost, "/api/v2/edge/dns"},
		{http.MethodPut, "/api/v2/edge/dns/d1"},
		{http.MethodDelete, "/api/v2/edge/dns/d1"},
		{http.MethodPost, "/api/v2/edge/certificates"},
		{http.MethodPut, "/api/v2/edge/certificates/c1"},
		{http.MethodDelete, "/api/v2/edge/certificates/c1"},
		{http.MethodPost, "/api/v2/edge/certificates/evaluate"},
		{http.MethodPost, "/api/v2/edge/certificates/c1/renew"},
		{http.MethodPost, "/api/v2/edge/import-legacy"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, opC, opHdrs); r.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Missing CSRF / cross-origin Origin -> 403.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/routes", map[string]any{}, adminC, nil); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/routes", map[string]any{}, adminC, map[string]string{
		auth.CSRFHeaderName: adminCSRF, "Origin": "https://evil.example.test",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin mutation = %d, want 403", r.Code)
	}

	// Invalid/empty-segment/trailing-slash subpaths -> 404.
	for _, p := range []string{
		"/api/v2/edge/",
		"/api/v2/edge/unknown",
		"/api/v2/edge/adapters/",
		"/api/v2/edge/routes//r1",
		"/api/v2/edge/dns/d1/extra",
		"/api/v2/edge/certificates/c1/unknown",
	} {
		if r := env.h.doJSON(t, http.MethodGet, p, nil, opC, nil); r.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, r.Code)
		}
	}

	// 405 with Allow header on subpaths.
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPost, "/api/v2/edge/status", http.MethodGet},
		{http.MethodDelete, "/api/v2/edge/adapters", "GET, POST"},
		{http.MethodPost, "/api/v2/edge/adapters/a1", "GET, PATCH, DELETE"},
		{http.MethodGet, "/api/v2/edge/adapters/a1/probe", http.MethodPost},
		{http.MethodDelete, "/api/v2/edge/routes", "GET, POST"},
		{http.MethodPatch, "/api/v2/edge/routes/r1", "GET, PUT, DELETE"},
		{http.MethodGet, "/api/v2/edge/certificates/evaluate", http.MethodPost},
		{http.MethodGet, "/api/v2/edge/certificates/c1/renew", http.MethodPost},
		{http.MethodGet, "/api/v2/edge/import-legacy", http.MethodPost},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, adminHdrs)
		if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s %s = %d Allow=%q, want 405 %q", tc.method, tc.path, r.Code, r.Header().Get("Allow"), tc.allow)
		}
	}
}

func TestEdgeHandlersCRUDPatchPreserveAndImportLegacy(t *testing.T) {
	env := newEdgeAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Adapter create -> PATCH preserving enabled:false, omitted fields, and omitted Vault creds -> clear_credentials -> delete.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/adapters", map[string]any{
		"id": "tr-api", "name": "Traefik API", "kind": "traefik", "node_id": "node-1",
		"base_url": "https://traefik.example.test", "auth_scheme": "bearer",
		"auth_token": "tok-alpha-999", "enabled": true,
	}, adminC, hdrs); r.Code != http.StatusCreated || strings.Contains(r.Body.String(), "tok-alpha-999") || strings.Contains(r.Body.String(), "traefik.example.test") {
		t.Fatalf("create adapter = %d %s", r.Code, r.Body.String())
	}
	// PATCH sets enabled=false only; preserves name, node_id, auth_scheme, and Vault token.
	rPatch := env.h.doJSON(t, http.MethodPatch, "/api/v2/edge/adapters/tr-api", map[string]any{
		"enabled": false,
	}, adminC, hdrs)
	if rPatch.Code != http.StatusOK || !strings.Contains(rPatch.Body.String(), `"enabled":false`) ||
		!strings.Contains(rPatch.Body.String(), `"name":"Traefik API"`) ||
		!strings.Contains(rPatch.Body.String(), `"credentials_configured":true`) {
		t.Fatalf("patch enabled=false = %d %s", rPatch.Code, rPatch.Body.String())
	}
	// PATCH updates name only; omitted enabled stays false!
	rPatch2 := env.h.doJSON(t, http.MethodPatch, "/api/v2/edge/adapters/tr-api", map[string]any{
		"name": "Traefik Renamed",
	}, adminC, hdrs)
	if rPatch2.Code != http.StatusOK || !strings.Contains(rPatch2.Body.String(), `"enabled":false`) ||
		!strings.Contains(rPatch2.Body.String(), `"credentials_configured":true`) {
		t.Fatalf("patch name keeps enabled=false = %d %s", rPatch2.Code, rPatch2.Body.String())
	}
	// PATCH clear_credentials with auth_scheme=none clears credentials.
	rPatch3 := env.h.doJSON(t, http.MethodPatch, "/api/v2/edge/adapters/tr-api", map[string]any{
		"auth_scheme": "none", "clear_credentials": true,
	}, adminC, hdrs)
	if rPatch3.Code != http.StatusOK || !strings.Contains(rPatch3.Body.String(), `"credentials_configured":false`) {
		t.Fatalf("patch clear_credentials = %d %s", rPatch3.Code, rPatch3.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/edge/adapters/tr-api", nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("get adapter = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/edge/adapters?kind=traefik&limit=10", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "tr-api") {
		t.Fatalf("list adapters = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/edge/adapters/tr-api", map[string]any{}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete adapter = %d %s", r.Code, r.Body.String())
	}

	// Route CRUD (POST -> GET -> PUT -> DELETE with approval_id).
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/routes", map[string]any{
		"route_id": "rt-1", "project_id": "proj-1", "domain": "app.example.test",
		"path_prefix": "/", "upstream_service": "web", "upstream_port": 8080, "tls_mode": "internal_only",
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"current_status":"applied"`) {
		t.Fatalf("create route = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPut, "/api/v2/edge/routes/rt-1", map[string]any{
		"route_id": "rt-1", "project_id": "proj-1", "domain": "app.example.test",
		"path_prefix": "/v2", "upstream_service": "web", "upstream_port": 8081,
		"tls_mode": "internal_only", "approval_id": "apr-rt-upd",
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"/v2"`) {
		t.Fatalf("put route = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/edge/routes/rt-1", map[string]any{"approval_id": "apr-rt-del"}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete route = %d %s", r.Code, r.Body.String())
	}

	// DNS CRUD (POST -> GET -> PUT -> DELETE with approval_id).
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/dns", map[string]any{
		"record_id": "dns-1", "project_id": "proj-1", "zone": "example.test",
		"name": "app", "record_type": "A", "value": "192.0.2.10", "ttl_seconds": 300,
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("create dns = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPut, "/api/v2/edge/dns/dns-1", map[string]any{
		"project_id": "proj-1", "zone": "example.test", "name": "app",
		"record_type": "A", "value": "192.0.2.11", "ttl_seconds": 300, "approval_id": "apr-dns-upd",
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "192.0.2.11") {
		t.Fatalf("put dns = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/edge/dns/dns-1", map[string]any{"approval_id": "apr-dns-del"}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete dns = %d %s", r.Code, r.Body.String())
	}

	// Certificates CRUD + evaluate + renew.
	expSoon := env.h.now.Add(10 * 24 * time.Hour).Format(time.RFC3339)
	expNext := env.h.now.Add(90 * 24 * time.Hour).Format(time.RFC3339)
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/certificates", map[string]any{
		"id": "cert-1", "project_id": "proj-1", "domain": "app.example.test",
		"not_after": expSoon, "auto_renew": true,
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("create cert = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPut, "/api/v2/edge/certificates/cert-1", map[string]any{
		"project_id": "proj-1", "domain": "app.example.test", "not_after": expSoon, "auto_renew": false,
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"auto_renew":false`) {
		t.Fatalf("put cert = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/certificates/evaluate", nil, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"total":1`) {
		t.Fatalf("evaluate certs = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/certificates/cert-1/renew", map[string]any{"not_after": expNext}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"state":"healthy"`) {
		t.Fatalf("renew cert = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/edge/certificates/cert-1", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete cert = %d %s", r.Code, r.Body.String())
	}

	// import-legacy omits source_file from HTTP JSON response per R19.
	projDir := filepath.Join(env.h.store.DataDir(), "projects", "proj-imp")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Domains.json"), []byte(`[{"service_id":"web","port":8080,"domain":"imp.example.test","auto_tls":true}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	rImp := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/import-legacy", map[string]any{"project_id": "proj-imp"}, adminC, hdrs)
	if rImp.Code != http.StatusOK || !strings.Contains(rImp.Body.String(), `"imported":1`) || strings.Contains(rImp.Body.String(), "source_file") || strings.Contains(rImp.Body.String(), "Domains.json") {
		t.Fatalf("import-legacy = %d %s (must omit source_file)", rImp.Code, rImp.Body.String())
	}

	// Verify err sentinel used in tests.
	if !errors.Is(edgesvc.ErrNotFound, store.ErrNotFound) {
		t.Fatal("ErrNotFound mismatch")
	}
}
