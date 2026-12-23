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
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/deploy"
)

type inProcDeployCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
	lastDL    atomic.Int64
}

func newInProcDeployCaller(t *testing.T, nowFn func() time.Time) *inProcDeployCaller {
	t.Helper()
	const tok = "inproc-deploy-module-token"
	eng, err := deploy.New(deploy.Config{Version: deploy.ModuleVersion, ModuleToken: tok, Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcDeployCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcDeployCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcDeployCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcDeployCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	if dl, ok := ctx.Deadline(); ok {
		c.lastDL.Store(dl.UnixNano())
	} else {
		c.lastDL.Store(0)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://deploy.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type fakeAPIDeployApplier struct {
	mu        sync.Mutex
	available bool
	failStage string
	calls     []deploysvc.TargetApplyRequest
}

func (a *fakeAPIDeployApplier) TargetsAvailable(_ context.Context, _ []string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.available
}

func (a *fakeAPIDeployApplier) ApplyRelease(_ context.Context, req deploysvc.TargetApplyRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, req)
	if a.failStage != "" && (req.Stage == a.failStage || (req.IsRollback && a.failStage == "rollback")) {
		return errors.New("injected apply error")
	}
	return nil
}

type apiDeployCheckpoints struct {
	og      *opsguard.Service
	failErr error
}

func (a *apiDeployCheckpoints) CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	if a.failErr != nil {
		return "", a.failErr
	}
	cp, err := a.og.CreateCheckpoint(ctx, "deploysvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID, NodeID: nodeID, Title: title, Kind: opsguard.KindManual, Summary: summary, Files: files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}

type deployAPITestEnv struct {
	h      *apiTestHarness
	vault  *vault.Vault
	caller *inProcDeployCaller
	app    *fakeAPIDeployApplier
	cp     *apiDeployCheckpoints
	svc    *deploysvc.Service
	canary *httptest.Server
	code   *atomic.Int32
}

func newDeployAPITestEnv(t *testing.T) *deployAPITestEnv {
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
	caller := newInProcDeployCaller(t, func() time.Time { return h.now })
	app := &fakeAPIDeployApplier{available: true}
	cp := &apiDeployCheckpoints{og: og}
	svc, err := deploysvc.New(deploysvc.Config{
		Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller,
		Secrets: v, Subkeys: v, Checkpoints: cp, Applier: app,
		Clock: func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	var statusCode atomic.Int32
	statusCode.Store(http.StatusOK)
	canary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := int(statusCode.Load())
		w.WriteHeader(c)
		if c == http.StatusOK {
			_, _ = w.Write([]byte("ok"))
		} else {
			_, _ = w.Write([]byte("boom"))
		}
	}))
	t.Cleanup(canary.Close)

	h.server.deps.Deploy = svc
	h.server.deps.DataDir = h.store.DataDir()
	return &deployAPITestEnv{h: h, vault: v, caller: caller, app: app, cp: cp, svc: svc, canary: canary, code: &statusCode}
}

func sampleAPITopoBundle(projectID string) map[string]any {
	return map[string]any{
		"project_id":        projectID,
		"services":          []map[string]any{{"service_id": "svc-web", "name": "web", "port": 8080, "protocol": "http"}},
		"active_cartridges": []string{"docker-first"},
		"routes":            []map[string]any{{"route_id": "rt-web", "service_id": "svc-web", "path": "/"}},
	}
}

func TestDeployHandlersAuthRBACCSRFAndMethods(t *testing.T) {
	env := newDeployAPITestEnv(t)
	adminC, adminCSRF, opC, opCSRF := bootstrapAdminAndOperator(t, env.h)

	// Unauthenticated -> 401 with shadow marker and no-store.
	r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/status", nil, nil, nil)
	if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unauth GET status = %d %s cc=%q", r.Code, r.Body.String(), r.Header().Get("Cache-Control"))
	}

	// Exact /api/v2/deploy GET works for operator; POST -> 405.
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("op GET /api/v2/deploy = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy", map[string]any{}, adminC, map[string]string{auth.CSRFHeaderName: adminCSRF}); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v2/deploy = %d, want 405", r.Code)
	}

	// Empty lists return non-nil [] arrays.
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"pipelines":[]`) {
		t.Fatalf("op GET pipelines = %d %s", r.Code, r.Body.String())
	}

	// Operator gets 403 on every mutating endpoint.
	opHdrs := map[string]string{auth.CSRFHeaderName: opCSRF}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/deploy/pipelines"},
		{http.MethodPatch, "/api/v2/deploy/pipelines/p1"},
		{http.MethodDelete, "/api/v2/deploy/pipelines/p1"},
		{http.MethodPost, "/api/v2/deploy/pipelines/p1/rollout"},
		{http.MethodPost, "/api/v2/deploy/pipelines/p1/rollback"},
		{http.MethodPost, "/api/v2/deploy/topology/sign"},
		{http.MethodPost, "/api/v2/deploy/topology/verify-drift"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, opC, opHdrs); r.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Missing CSRF and cross-origin Origin blocked 403.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{}, adminC, nil); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{}, adminC, map[string]string{
		auth.CSRFHeaderName: adminCSRF, "Origin": "https://evil.example",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", r.Code)
	}

	// Invalid paths -> 404, wrong methods -> 405.
	adminHdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}
	for _, p := range []string{"/api/v2/deploy/", "/api/v2/deploy/pipelines//releases", "/api/v2/deploy/unknown", "/api/v2/deploy/topology/extra"} {
		if r := env.h.doJSON(t, http.MethodGet, p, nil, adminC, nil); r.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, r.Code)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/deploy/status"},
		{http.MethodPut, "/api/v2/deploy/pipelines"},
		{http.MethodPost, "/api/v2/deploy/pipelines/p1"},
		{http.MethodPost, "/api/v2/deploy/pipelines/p1/releases"},
		{http.MethodGet, "/api/v2/deploy/pipelines/p1/rollout"},
		{http.MethodGet, "/api/v2/deploy/topology/sign"},
		{http.MethodGet, "/api/v2/deploy/topology/verify-drift"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, nil, adminC, adminHdrs); r.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 405", tc.method, tc.path, r.Code)
		}
	}
}

func TestDeployHandlersLifecycleRolloutRollbackAndTopology(t *testing.T) {
	env := newDeployAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Create prod multi-node canary pipeline.
	r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
		"id": "web-prod", "project_id": "proj-1", "name": "Web Prod",
		"environment": "prod", "strategy": "canary",
		"target_nodes": []string{"node-1", "node-2", "node-3"}, "canary_nodes": []string{"node-1"},
		"canary_probe":            map[string]any{"url": env.canary.URL, "method": "GET", "expected_status": 200, "expected_body_contains": "ok"},
		"auto_rollback":           true,
		"require_topology_verify": true,
	}, adminC, hdrs)
	if r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("create pipeline = %d %s", r.Code, r.Body.String())
	}

	// Operator can read pipeline and empty sub-collections.
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/web-prod", nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("op GET pipeline = %d %s", r.Code, r.Body.String())
	}
	for _, sub := range []string{"releases", "canary-checks", "rollbacks"} {
		if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/web-prod/"+sub, nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "[]") {
			t.Fatalf("op GET %s = %d %s", sub, r.Code, r.Body.String())
		}
		if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/missing/"+sub, nil, opC, nil); r.Code != http.StatusNotFound {
			t.Fatalf("missing pipeline %s = %d, want 404", sub, r.Code)
		}
	}

	// Sign topology bundle & verify drift (and confirm INFO-02 <= 60s deadline).
	signResp := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/topology/sign", map[string]any{
		"project_id": "proj-1", "bundle": sampleAPITopoBundle("proj-1"),
	}, adminC, hdrs)
	var signedOut struct {
		Bundle deploysvc.TopologyBundle `json:"bundle"`
	}
	if signResp.Code != http.StatusOK || json.Unmarshal(signResp.Body.Bytes(), &signedOut) != nil || len(signedOut.Bundle.BundleSignature) != 64 {
		t.Fatalf("topology/sign = %d %s", signResp.Code, signResp.Body.String())
	}
	driftResp := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/topology/verify-drift", map[string]any{
		"project_id":     "proj-1",
		"desired_bundle": signedOut.Bundle,
		"current_services": []map[string]any{
			{"service_id": "svc-web", "name": "web", "port": 8080, "protocol": "http"},
		},
		"current_cartridges": []string{"docker-first"},
		"current_routes":     []map[string]any{{"route_id": "rt-web", "service_id": "svc-web", "path": "/"}},
	}, adminC, hdrs)
	if driftResp.Code != http.StatusOK || !strings.Contains(driftResp.Body.String(), `"signature_valid":true`) || !strings.Contains(driftResp.Body.String(), `"drift_detected":false`) {
		t.Fatalf("verify-drift = %d %s", driftResp.Code, driftResp.Body.String())
	}
	if dl := env.caller.lastDL.Load(); dl == 0 || time.Until(time.Unix(0, dl)) > 61*time.Second {
		t.Fatalf("expected <= 60s INFO-02 deadline on verify-drift, got %d", dl)
	}

	// Tampered topology signature -> 422 (never 401!) with zero key/drift/fingerprint leak.
	tampered := signedOut.Bundle
	tampered.BundleSignature = strings.Repeat("0", 64)
	tampResp := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/topology/verify-drift", map[string]any{
		"project_id": "proj-1", "desired_bundle": tampered,
	}, adminC, hdrs)
	if tampResp.Code != http.StatusUnprocessableEntity || strings.Contains(tampResp.Body.String(), "svc-web") || strings.Contains(tampResp.Body.String(), signedOut.Bundle.SignerFingerprint) {
		t.Fatalf("tampered verify-drift = %d %s (want 422 without leaks)", tampResp.Code, tampResp.Body.String())
	}

	// TIER_3 rollout without approval_id -> 409.
	sha1, sha2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/web:v1.0.0", "artifact_sha256": sha1, "desired_topology": signedOut.Bundle,
	}, adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("missing approval rollout = %d %s, want 409", r.Code, r.Body.String())
	}

	// Missing rollback baseline -> 409.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollback", map[string]any{
		"approval_id": "apr-rb-none",
	}, adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("rollback without baseline = %d %s, want 409", r.Code, r.Body.String())
	}

	// Rollout v1 with approval + INFO-03 current inventory -> 200 promoted.
	v1Resp := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"approval_id": "apr-v1", "artifact_ref": "oci://registry.example/web:v1.0.0", "artifact_sha256": sha1,
		"desired_topology": signedOut.Bundle, "current_services": []map[string]any{{"service_id": "svc-web", "name": "web", "port": 8080, "protocol": "http"}},
		"current_cartridges": []string{"docker-first"},
		"current_routes":     []map[string]any{{"route_id": "rt-web", "service_id": "svc-web", "path": "/"}},
	}, adminC, hdrs)
	var v1Out struct {
		Release store.DeployReleaseRecord `json:"release"`
	}
	if v1Resp.Code != http.StatusOK || json.Unmarshal(v1Resp.Body.Bytes(), &v1Out) != nil || v1Out.Release.Status != "promoted" {
		t.Fatalf("rollout v1 = %d %s", v1Resp.Code, v1Resp.Body.String())
	}
	if dl := env.caller.lastDL.Load(); dl == 0 || time.Until(time.Unix(0, dl)) > 61*time.Second {
		t.Fatalf("expected <= 60s INFO-02 deadline on rollout, got %d", dl)
	}

	// GET single release.
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/web-prod/releases/"+v1Out.Release.ID, nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("GET single release = %d %s", r.Code, r.Body.String())
	}

	// Canary 500 -> v2 auto-rollback -> 200 with trigger_kind=auto_canary.
	env.code.Store(http.StatusInternalServerError)
	v2Resp := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollout", map[string]any{
		"approval_id": "apr-v2", "artifact_ref": "oci://registry.example/web:v2.0.0", "artifact_sha256": sha2,
		"desired_topology": signedOut.Bundle,
	}, adminC, hdrs)
	if v2Resp.Code != http.StatusOK || !strings.Contains(v2Resp.Body.String(), `"status":"rolled_back"`) || !strings.Contains(v2Resp.Body.String(), `"trigger_kind":"auto_canary"`) {
		t.Fatalf("rollout v2 auto-rollback = %d %s", v2Resp.Code, v2Resp.Body.String())
	}

	// Manual rollback (empty optional target) -> 200 with INFO-02 timeout.
	env.code.Store(http.StatusOK)
	rbResp := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/web-prod/rollback", map[string]any{
		"target_release_id": v1Out.Release.ID, "approval_id": "apr-rb-1", "reason": "revert", "verify_canary": true,
	}, adminC, hdrs)
	if rbResp.Code != http.StatusOK || !strings.Contains(rbResp.Body.String(), `"trigger_kind":"manual"`) {
		t.Fatalf("manual rollback = %d %s", rbResp.Code, rbResp.Body.String())
	}

	// PATCH & DELETE pipeline.
	newName := "Web Prod Renamed"
	if r := env.h.doJSON(t, http.MethodPatch, "/api/v2/deploy/pipelines/web-prod", map[string]any{"name": newName}, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), newName) {
		t.Fatalf("PATCH pipeline = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/deploy/pipelines/web-prod", nil, adminC, hdrs); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"deleted":"web-prod"`) {
		t.Fatalf("DELETE pipeline = %d %s", r.Code, r.Body.String())
	}
}
