package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/security"
)

type inProcSecurityCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
}

func newInProcSecurityCaller(t *testing.T, nowFn func() time.Time) *inProcSecurityCaller {
	t.Helper()
	const tok = "inproc-security-module-token"
	eng, err := security.New(security.Config{Version: security.ModuleVersion, ModuleToken: tok, Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcSecurityCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcSecurityCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcSecurityCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcSecurityCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://security.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type fakeAPISecurityApplier struct {
	mu        sync.Mutex
	available bool
	failErr   error
	ops       []string
}

func (a *fakeAPISecurityApplier) ApplierAvailable(_ context.Context, _ string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.available
}
func (a *fakeAPISecurityApplier) ApplyBlocklistEntry(_ context.Context, nodeID string, e securitysvc.NormalizedBlocklistEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ops = append(a.ops, "apply:"+nodeID+":"+e.EntryID)
	return a.failErr
}
func (a *fakeAPISecurityApplier) RemoveBlocklistEntry(_ context.Context, nodeID string, e securitysvc.NormalizedBlocklistEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ops = append(a.ops, "remove:"+nodeID+":"+e.EntryID)
	return a.failErr
}

type apiSecurityCheckpoints struct {
	og      *opsguard.Service
	failErr error
}

func (a *apiSecurityCheckpoints) CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	if a.failErr != nil {
		return "", a.failErr
	}
	cp, err := a.og.CreateCheckpoint(ctx, "securitysvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID, NodeID: nodeID, Title: title, Kind: opsguard.KindManual, Summary: summary, Files: files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}

type securityAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	caller *inProcSecurityCaller
	app    *fakeAPISecurityApplier
	cp     *apiSecurityCheckpoints
	svc    *securitysvc.Service
}

func newSecurityAPITestEnv(t *testing.T) *securityAPITestEnv {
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
	caller := newInProcSecurityCaller(t, func() time.Time { return h.now })
	app := &fakeAPISecurityApplier{available: true}
	cp := &apiSecurityCheckpoints{og: og}
	svc, err := securitysvc.New(securitysvc.Config{
		Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller,
		Secrets: v, Checkpoints: cp, Applier: app,
		AllowLoopbackLAPIHTTP: true,
		Now:                   func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Security = svc
	h.server.deps.DataDir = h.store.DataDir()
	return &securityAPITestEnv{h: h, vault: v, caller: caller, app: app, cp: cp, svc: svc}
}

func TestSecurityHandlersAuthRBACCSRFMethodsAndEmptyLists(t *testing.T) {
	env := newSecurityAPITestEnv(t)
	adminC, adminCSRF, opC, opCSRF := bootstrapAdminAndOperator(t, env.h)

	// Unauthenticated -> 401 with shadow marker and no-store.
	r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/status", nil, nil, nil)
	if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unauth GET status = %d %s cc=%q", r.Code, r.Body.String(), r.Header().Get("Cache-Control"))
	}

	// Exact /api/v2/security GET works for operator; POST -> 405 Allow: GET.
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("op GET /api/v2/security = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security", map[string]any{}, adminC, map[string]string{auth.CSRFHeaderName: adminCSRF}); r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("POST /api/v2/security = %d Allow=%q, want 405 GET", r.Code, r.Header().Get("Allow"))
	}

	// Empty lists return non-nil [] arrays.
	for _, tc := range []struct{ path, key string }{
		{"/api/v2/security/lapi", `"targets":[]`},
		{"/api/v2/security/fim", `"baselines":[]`},
		{"/api/v2/security/blocklist", `"entries":[]`},
		{"/api/v2/security/findings", `"findings":[]`},
		{"/api/v2/security/scores", `"scores":[]`},
	} {
		r := env.h.doJSON(t, http.MethodGet, tc.path, nil, opC, nil)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), tc.key) {
			t.Fatalf("op GET %s = %d %s, want %s", tc.path, r.Code, r.Body.String(), tc.key)
		}
	}

	// Operator gets 403 on all mutations.
	opHdrs := map[string]string{auth.CSRFHeaderName: opCSRF}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/security/lapi"},
		{http.MethodPatch, "/api/v2/security/lapi/l1"},
		{http.MethodDelete, "/api/v2/security/lapi/l1"},
		{http.MethodPost, "/api/v2/security/lapi/l1/probe"},
		{http.MethodPost, "/api/v2/security/fim"},
		{http.MethodPut, "/api/v2/security/fim/f1"},
		{http.MethodDelete, "/api/v2/security/fim/f1"},
		{http.MethodPost, "/api/v2/security/fim/f1/evaluate"},
		{http.MethodPost, "/api/v2/security/blocklist"},
		{http.MethodPut, "/api/v2/security/blocklist/b1"},
		{http.MethodDelete, "/api/v2/security/blocklist/b1"},
		{http.MethodPost, "/api/v2/security/findings/x1/resolve"},
		{http.MethodDelete, "/api/v2/security/findings/x1"},
		{http.MethodPost, "/api/v2/security/intrusion/evaluate"},
		{http.MethodPost, "/api/v2/security/anomalies"},
		{http.MethodPost, "/api/v2/security/scores/evaluate"},
		{http.MethodDelete, "/api/v2/security/scores/s1"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, opC, opHdrs); r.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Missing CSRF / cross-origin Origin -> 403.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/blocklist", map[string]any{}, adminC, nil); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/blocklist", map[string]any{}, adminC, map[string]string{
		auth.CSRFHeaderName: adminCSRF, "Origin": "https://evil.example.test",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin mutation = %d, want 403", r.Code)
	}

	// Invalid/empty-segment subpaths -> 404.
	for _, p := range []string{
		"/api/v2/security/",
		"/api/v2/security/unknown",
		"/api/v2/security/lapi/",
		"/api/v2/security/blocklist//b1",
		"/api/v2/security/fim/f1/extra",
		"/api/v2/security/findings/x1/extra",
	} {
		if r := env.h.doJSON(t, http.MethodGet, p, nil, opC, nil); r.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, r.Code)
		}
	}

	// 405 with Allow header on subpaths.
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodPost, "/api/v2/security/status", http.MethodGet},
		{http.MethodDelete, "/api/v2/security/lapi", "GET, POST"},
		{http.MethodPost, "/api/v2/security/lapi/l1", "GET, PATCH, DELETE"},
		{http.MethodGet, "/api/v2/security/lapi/l1/probe", http.MethodPost},
		{http.MethodPatch, "/api/v2/security/fim/f1", "GET, PUT, DELETE"},
		{http.MethodGet, "/api/v2/security/fim/f1/evaluate", http.MethodPost},
		{http.MethodPatch, "/api/v2/security/blocklist/b1", "GET, PUT, DELETE"},
		{http.MethodPost, "/api/v2/security/findings", http.MethodGet},
		{http.MethodGet, "/api/v2/security/findings/f1", http.MethodDelete},
		{http.MethodGet, "/api/v2/security/findings/f1/resolve", http.MethodPost},
		{http.MethodGet, "/api/v2/security/intrusion/evaluate", http.MethodPost},
		{http.MethodGet, "/api/v2/security/anomalies", http.MethodPost},
		{http.MethodPost, "/api/v2/security/scores", http.MethodGet},
		{http.MethodDelete, "/api/v2/security/scores/evaluate", http.MethodPost},
		{http.MethodGet, "/api/v2/security/scores/s1", http.MethodDelete},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, adminHdrs)
		if r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != tc.allow {
			t.Fatalf("%s %s = %d Allow=%q, want 405 %q", tc.method, tc.path, r.Code, r.Header().Get("Allow"), tc.allow)
		}
	}
}

func TestSecurityHandlersCRUDAndWorkflows(t *testing.T) {
	env := newSecurityAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	lapiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "lapi-secret-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer lapiSrv.Close()

	// LAPI create -> patch -> probe -> get -> list -> delete.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/lapi", map[string]any{
		"id": "lapi-a", "name": "LAPI A", "node_id": "node-1", "endpoint_mode": "both",
		"auth_scheme": "api_key", "base_url": lapiSrv.URL, "auth_token": "lapi-secret-tok", "enabled": true,
	}, adminC, hdrs); r.Code != http.StatusCreated || strings.Contains(r.Body.String(), "lapi-secret-tok") || strings.Contains(r.Body.String(), lapiSrv.URL) {
		t.Fatalf("create lapi = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPatch, "/api/v2/security/lapi/lapi-a", map[string]any{"name": "LAPI Renamed"}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"credentials_configured":true`) {
		t.Fatalf("patch lapi = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/lapi/lapi-a/probe", map[string]any{}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"last_reachable":true`) {
		t.Fatalf("probe lapi = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/lapi/lapi-a", nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("get lapi = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/lapi?node_id=node-1&limit=10", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "lapi-a") {
		t.Fatalf("list lapi = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/lapi/lapi-a", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete lapi = %d %s", r.Code, r.Body.String())
	}

	// FIM create -> put -> get -> list -> evaluate -> delete.
	hA := strings.Repeat("a", 64)
	hB := strings.Repeat("b", 64)
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/fim", map[string]any{
		"id": "fim-a", "project_id": "proj-1", "node_id": "node-1", "name": "Base",
		"files": []map[string]string{{"path": "/etc/hosts", "sha256": hA, "mode": "0644"}},
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("create fim = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPut, "/api/v2/security/fim/fim-a", map[string]any{
		"project_id": "proj-1", "node_id": "node-1", "name": "Base v2",
		"files": []map[string]string{{"path": "/etc/hosts", "sha256": hA, "mode": "0644"}},
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("put fim = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/fim/fim-a", nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("get fim = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/fim/fim-a/evaluate", map[string]any{
		"observed": []map[string]string{{"path": "/etc/hosts", "sha256": hB, "mode": "0644"}},
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"modified":1`) {
		t.Fatalf("eval fim = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/fim/fim-a", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete fim = %d %s", r.Code, r.Body.String())
	}

	// Blocklist upsert -> get -> put -> list -> DELETE via query param and via body.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/blocklist", map[string]any{
		"entry_id": "bl-q", "project_id": "proj-1", "node_id": "node-1",
		"cidr_or_ip": "203.0.113.10", "protocol": "tcp", "port": 443, "approval_id": "apr-1",
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"current_status":"applied"`) {
		t.Fatalf("create blocklist bl-q = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/blocklist/bl-q", nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("get blocklist = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPut, "/api/v2/security/blocklist/bl-q", map[string]any{
		"project_id": "proj-1", "node_id": "node-1",
		"cidr_or_ip": "203.0.113.10", "protocol": "tcp", "port": 9443, "approval_id": "apr-2",
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("put blocklist = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/blocklist/bl-q?approval_id=apr-del-q", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete blocklist via query = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/blocklist", map[string]any{
		"id": "bl-b", "project_id": "proj-1", "node_id": "node-1",
		"cidr_or_ip": "203.0.113.11", "protocol": "tcp", "port": 443, "approval_id": "apr-3",
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("create blocklist bl-b = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/blocklist/bl-b", map[string]any{"approval_id": "apr-del-b"}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete blocklist via body = %d %s", r.Code, r.Body.String())
	}

	// Intrusion evaluate -> findings list -> resolve -> delete.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/intrusion/evaluate", map[string]any{
		"project_id": "proj-1", "node_id": "node-1",
		"events": []map[string]any{
			{"kind": "ssh_auth_failure", "username": "root", "message": "failed", "occurred_at": env.h.now.Format(time.RFC3339)},
			{"kind": "ssh_auth_failure", "username": "root", "message": "failed", "occurred_at": env.h.now.Format(time.RFC3339)},
		},
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"intrusion_detected":true`) {
		t.Fatalf("intrusion evaluate = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/findings?project_id=proj-1", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "intr-node-1-high") {
		t.Fatalf("list findings = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/findings/intr-node-1-high/resolve", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("resolve finding = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/findings/intr-node-1-high", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete finding = %d %s", r.Code, r.Body.String())
	}

	// Publish anomaly (202), evaluate score -> list -> delete.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/anomalies", map[string]any{
		"project_id": "proj-1", "node_id": "node-1", "code": "mem_high", "severity": "warning", "message": "spike",
	}, adminC, hdrs); r.Code != http.StatusAccepted || !strings.Contains(r.Body.String(), `"published":true`) {
		t.Fatalf("publish anomaly = %d %s, want 202", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/scores/evaluate", map[string]any{
		"project_id": "proj-1", "node_id": "node-1",
	}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"score":`) {
		t.Fatalf("evaluate score = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/scores/score-proj-1-node-1", nil, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("delete score = %d %s", r.Code, r.Body.String())
	}

	if !errors.Is(securitysvc.ErrNotFound, store.ErrNotFound) {
		t.Fatal("ErrNotFound mismatch")
	}
}
