package api

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/stacks"
)

type inProcStacksCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
}

func newInProcStacksCaller(t *testing.T, nowFn func() time.Time) *inProcStacksCaller {
	t.Helper()
	const tok = "inproc-stacks-module-token"
	eng, err := stacks.New(stacks.Config{Version: stacks.ModuleVersion, ModuleToken: tok, Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcStacksCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcStacksCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcStacksCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcStacksCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://stacks.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type fakeAPIStacksRuntime struct {
	mu         sync.Mutex
	dockerOK   bool
	containers map[string][]stackssvc.ContainerStatus
}

func (r *fakeAPIStacksRuntime) DockerAvailable(_ context.Context, _ string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dockerOK
}

func (r *fakeAPIStacksRuntime) InspectContainers(_ context.Context, _, stackID string) ([]stackssvc.ContainerStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]stackssvc.ContainerStatus, len(r.containers[stackID]))
	copy(out, r.containers[stackID])
	return out, nil
}

func (r *fakeAPIStacksRuntime) ApplyStack(_ context.Context, _ stackssvc.StackApplyRequest) error {
	return nil
}

func (r *fakeAPIStacksRuntime) RemoveStack(_ context.Context, _, _ string) error {
	return nil
}

type apiStacksCheckpoints struct {
	og *opsguard.Service
}

func (a apiStacksCheckpoints) CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	cp, err := a.og.CreateCheckpoint(ctx, "stackssvc", opsguard.CreateCheckpointInput{
		ProjectID: projectID, NodeID: nodeID, Title: title, Kind: opsguard.KindManual, Summary: summary, Files: files,
	})
	if err != nil {
		return "", err
	}
	return cp.ID, nil
}

type stacksAPITestEnv struct {
	h      *apiTestHarness
	caller *inProcStacksCaller
	rt     *fakeAPIStacksRuntime
	svc    *stackssvc.Service
}

func newStacksAPITestEnv(t *testing.T) *stacksAPITestEnv {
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
	caller := newInProcStacksCaller(t, func() time.Time { return h.now })
	rt := &fakeAPIStacksRuntime{dockerOK: true, containers: map[string][]stackssvc.ContainerStatus{}}
	svc, err := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller,
		Secrets: v, Checkpoints: apiStacksCheckpoints{og: og}, Runtime: rt,
		DataDir: h.store.DataDir(), Clock: func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Stacks = svc
	h.server.deps.DataDir = h.store.DataDir()
	return &stacksAPITestEnv{h: h, caller: caller, rt: rt, svc: svc}
}

const (
	apiSafeCompose = "services:\n  worker:\n    image: alpine:3.20.3\n    restart: unless-stopped\n    environment:\n      APP_ENV: \"${APP_ENV}\"\n      DB_PASSWORD: \"${DB_PASSWORD}\"\n"
	apiPortCompose = "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    ports:\n      - \"8080:80\"\n    environment:\n      APP_ENV: \"${APP_ENV}\"\n      DB_PASSWORD: \"${DB_PASSWORD}\"\n"
)

func TestStacksHandlersAuthRBACCSRFAndMethods(t *testing.T) {
	env := newStacksAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHdr := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHdr := map[string]string{auth.CSRFHeaderName: opCSRF}

	// Create a stack for GET/mutating checks.
	rec := h.doJSON(t, http.MethodPost, "/api/v2/stacks", map[string]any{
		"id": "demo-app", "project_id": "proj-1", "node_id": "local-node", "name": "Demo App",
		"non_secret_env": map[string]string{"APP_ENV": "prod"},
	}, adminCookie, adminHdr)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
		t.Fatalf("POST /api/v2/stacks = %d %s", rec.Code, rec.Body.String())
	}

	// Unauthenticated 401 + Cache-Control: no-store + mode=shadow on all session endpoints.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/stacks"},
		{http.MethodPost, "/api/v2/stacks"},
		{http.MethodGet, "/api/v2/stacks/status"},
		{http.MethodGet, "/api/v2/stacks/demo-app"},
		{http.MethodPatch, "/api/v2/stacks/demo-app"},
		{http.MethodDelete, "/api/v2/stacks/demo-app"},
		{http.MethodGet, "/api/v2/stacks/demo-app/revisions"},
		{http.MethodGet, "/api/v2/stacks/demo-app/deployments"},
		{http.MethodPut, "/api/v2/stacks/demo-app/secrets"},
		{http.MethodDelete, "/api/v2/stacks/demo-app/secrets/DB_PASSWORD"},
		{http.MethodPost, "/api/v2/stacks/demo-app/deploy"},
		{http.MethodPost, "/api/v2/stacks/demo-app/redeploy"},
		{http.MethodPost, "/api/v2/stacks/demo-app/rollback"},
		{http.MethodPost, "/api/v2/stacks/demo-app/remove"},
		{http.MethodPost, "/api/v2/stacks/demo-app/refresh-status"},
		{http.MethodPost, "/api/v2/stacks/demo-app/webhook/rotate"},
		{http.MethodDelete, "/api/v2/stacks/demo-app/webhook"},
		{http.MethodPost, "/api/v2/stacks/import-legacy"},
	} {
		r := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unauth %s %s = %d cc=%q body=%s", tc.method, tc.path, r.Code, r.Header().Get("Cache-Control"), r.Body.String())
		}
	}

	// Operator gets 200 with non-nil [] arrays on all GET endpoints.
	for _, tc := range []struct{ path, want string }{
		{"/api/v2/stacks/status", `"docker_available":true`},
		{"/api/v2/stacks", `"demo-app"`},
		{"/api/v2/stacks/demo-app", `"demo-app"`},
		{"/api/v2/stacks/demo-app/revisions", `"revisions":[]`},
		{"/api/v2/stacks/demo-app/deployments", `"deployments":[]`},
	} {
		r := h.doJSON(t, http.MethodGet, tc.path, nil, opCookie, nil)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"shadow"`) || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("operator GET %s = %d %s, want 200 with %s", tc.path, r.Code, r.Body.String(), tc.want)
		}
	}

	// Operator forbidden (403) + Admin CSRF/Origin checks (403) on every mutating route.
	mutRoutes := []struct{ method, path string }{
		{http.MethodPost, "/api/v2/stacks"},
		{http.MethodPatch, "/api/v2/stacks/demo-app"},
		{http.MethodDelete, "/api/v2/stacks/demo-app"},
		{http.MethodPut, "/api/v2/stacks/demo-app/secrets"},
		{http.MethodDelete, "/api/v2/stacks/demo-app/secrets/DB_PASSWORD"},
		{http.MethodPost, "/api/v2/stacks/demo-app/deploy"},
		{http.MethodPost, "/api/v2/stacks/demo-app/redeploy"},
		{http.MethodPost, "/api/v2/stacks/demo-app/rollback"},
		{http.MethodPost, "/api/v2/stacks/demo-app/remove"},
		{http.MethodPost, "/api/v2/stacks/demo-app/refresh-status"},
		{http.MethodPost, "/api/v2/stacks/demo-app/webhook/rotate"},
		{http.MethodDelete, "/api/v2/stacks/demo-app/webhook"},
		{http.MethodPost, "/api/v2/stacks/import-legacy"},
	}
	for _, tc := range mutRoutes {
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, opCookie, opHdr); r.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, nil); r.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, map[string]string{
			auth.CSRFHeaderName: adminCSRF, "Origin": "https://evil.example.invalid",
		}); r.Code != http.StatusForbidden {
			t.Fatalf("cross-origin %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}

	// Wrong methods -> 405; unknown subpaths / empty segments -> 404.
	for _, tc := range []struct{ method, path string }{
		{http.MethodDelete, "/api/v2/stacks"},
		{http.MethodPost, "/api/v2/stacks/status"},
		{http.MethodGet, "/api/v2/stacks/import-legacy"},
		{http.MethodPost, "/api/v2/stacks/demo-app"},
		{http.MethodPost, "/api/v2/stacks/demo-app/revisions"},
		{http.MethodPost, "/api/v2/stacks/demo-app/deployments"},
		{http.MethodGet, "/api/v2/stacks/demo-app/secrets"},
		{http.MethodPost, "/api/v2/stacks/demo-app/secrets/DB_PASSWORD"},
		{http.MethodGet, "/api/v2/stacks/demo-app/deploy"},
		{http.MethodGet, "/api/v2/stacks/demo-app/webhook/rotate"},
		{http.MethodPost, "/api/v2/stacks/demo-app/webhook"},
	} {
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, adminHdr); r.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 405", tc.method, tc.path, r.Code)
		}
	}
	for _, p := range []string{"/api/v2/stacks/demo-app/", "/api/v2/stacks/a/b/c/d"} {
		if r := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil); r.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, r.Code)
		}
	}
	// Missing stack ID on revisions/deployments returns 404 (not empty 200).
	for _, p := range []string{"/api/v2/stacks/missing-stack/revisions", "/api/v2/stacks/missing-stack/deployments"} {
		if r := h.doJSON(t, http.MethodGet, p, nil, opCookie, nil); r.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, r.Code)
		}
	}
	// Query param validation (control chars, bad limit).
	for _, q := range []string{"?limit=0", "?limit=501", "?project_id=BAD", "?node_id=../x"} {
		if r := h.doJSON(t, http.MethodGet, "/api/v2/stacks"+q, nil, opCookie, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET /api/v2/stacks%s = %d, want 400", q, r.Code)
		}
	}
}

func TestStacksHandlersLifecycleSecretsSpoofGuardsAndWebhook(t *testing.T) {
	env := newStacksAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, _, _ := bootstrapAdminAndOperator(t, h)
	adminHdr := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Create TIER_2 worker stack and TIER_3 port-bound stack.
	for _, s := range []map[string]any{
		{"id": "worker-api", "project_id": "proj-1", "node_id": "local-node", "name": "Worker", "non_secret_env": map[string]string{"APP_ENV": "prod"}},
		{"id": "edge-api", "project_id": "proj-1", "node_id": "local-node", "name": "Edge", "non_secret_env": map[string]string{"APP_ENV": "prod"}},
	} {
		if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks", s, adminCookie, adminHdr); r.Code != http.StatusCreated {
			t.Fatalf("create %s = %d %s", s["id"], r.Code, r.Body.String())
		}
	}

	// PATCH pointer-field preserves omitted non_secret_env and branch.
	if r := h.doJSON(t, http.MethodPatch, "/api/v2/stacks/worker-api", map[string]any{"name": "Worker v2"}, adminCookie, adminHdr); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"Worker v2"`) || !strings.Contains(r.Body.String(), `"APP_ENV":"prod"`) {
		t.Fatalf("PATCH worker-api = %d %s", r.Code, r.Body.String())
	}

	// Spoofed actor / stack_id / legacy_path rejected with 400 via DisallowUnknownFields.
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v2/stacks/worker-api/deploy", map[string]any{"compose": apiSafeCompose, "actor": "spoof"}},
		{"/api/v2/stacks/worker-api/deploy", map[string]any{"compose": apiSafeCompose, "stack_id": "other"}},
		{"/api/v2/stacks/worker-api/redeploy", map[string]any{"actor": "spoof"}},
		{"/api/v2/stacks/worker-api/rollback", map[string]any{"revision_id": "rev-1", "actor": "spoof"}},
		{"/api/v2/stacks/worker-api/remove", map[string]any{"stack_id": "other"}},
		{"/api/v2/stacks/import-legacy", map[string]any{"project_id": "proj-1", "legacy_path": "/etc/passwd"}},
	} {
		if r := h.doJSON(t, http.MethodPost, tc.path, tc.body, adminCookie, adminHdr); r.Code != http.StatusBadRequest {
			t.Fatalf("spoof POST %s = %d %s, want 400", tc.path, r.Code, r.Body.String())
		}
	}

	// Invalid Compose with inline secret returns 422 without echoing secret.
	inlineSecret := "ghp_" + "inlineSecretNeverEchoedIn422Body99"
	badCompose := "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      API_TOKEN: \"" + inlineSecret + "\"\n"
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/deploy", map[string]any{"compose": badCompose}, adminCookie, adminHdr); r.Code != http.StatusUnprocessableEntity || strings.Contains(r.Body.String(), inlineSecret) {
		t.Fatalf("inline secret deploy = %d %s, want 422 without echo", r.Code, r.Body.String())
	}

	// Missing env var returns 422.
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/deploy", map[string]any{"compose": apiSafeCompose}, adminCookie, adminHdr); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing env deploy = %d %s, want 422", r.Code, r.Body.String())
	}

	// PUT secrets stores in Vault with zero secret echo; DELETE secret works.
	const dbSecret = "VaultSecretAPI-NeverEcho-2026!"
	for _, id := range []string{"worker-api", "edge-api"} {
		r := h.doJSON(t, http.MethodPut, "/api/v2/stacks/"+id+"/secrets", map[string]any{"key": "DB_PASSWORD", "value": dbSecret}, adminCookie, adminHdr)
		if r.Code != http.StatusOK || strings.Contains(r.Body.String(), dbSecret) {
			t.Fatalf("PUT secret %s = %d %s", id, r.Code, r.Body.String())
		}
	}
	if r := h.doJSON(t, http.MethodPut, "/api/v2/stacks/worker-api/secrets", map[string]any{"key": "TEMP_KEY", "value": "temp-val-123"}, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("PUT TEMP_KEY = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/stacks/worker-api/secrets/TEMP_KEY", nil, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("DELETE TEMP_KEY = %d %s", r.Code, r.Body.String())
	}

	// TIER_3 deploy without approval_id -> 409; with approval_id -> 200.
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/edge-api/deploy", map[string]any{"compose": apiPortCompose}, adminCookie, adminHdr); r.Code != http.StatusConflict {
		t.Fatalf("TIER_3 deploy no approval = %d %s, want 409", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/edge-api/deploy", map[string]any{"compose": apiPortCompose, "approval_id": "apr-edge-1"}, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("TIER_3 deploy with approval = %d %s", r.Code, r.Body.String())
	}

	// Active stack DELETE -> 409.
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/stacks/edge-api", nil, adminCookie, adminHdr); r.Code != http.StatusConflict {
		t.Fatalf("DELETE active edge-api = %d %s, want 409", r.Code, r.Body.String())
	}

	// Deploy TIER_2 worker-api, rotate webhooks, test Bearer + custom header + TIER_3 409 + disable 401.
	wDep := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/deploy", map[string]any{"compose": apiSafeCompose}, adminCookie, adminHdr)
	if wDep.Code != http.StatusOK {
		t.Fatalf("deploy worker-api = %d %s", wDep.Code, wDep.Body.String())
	}
	var wRot, eRot struct {
		Token string `json:"plaintext_token"`
	}
	rr := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/webhook/rotate", nil, adminCookie, adminHdr)
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &wRot) != nil || !strings.HasPrefix(wRot.Token, stackssvc.WebhookTokenPrefix) {
		t.Fatalf("rotate worker-api = %d %s", rr.Code, rr.Body.String())
	}
	er := h.doJSON(t, http.MethodPost, "/api/v2/stacks/edge-api/webhook/rotate", nil, adminCookie, adminHdr)
	if er.Code != http.StatusOK || json.Unmarshal(er.Body.Bytes(), &eRot) != nil {
		t.Fatalf("rotate edge-api = %d %s", er.Code, er.Body.String())
	}

	// Webhook method/query/header guards.
	if r := h.doJSON(t, http.MethodGet, "/api/v2/stacks/webhook", nil, nil, nil); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET webhook = %d, want 405", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook?token="+wRot.Token, nil, nil, nil); r.Code != http.StatusBadRequest || strings.Contains(r.Body.String(), wRot.Token) {
		t.Fatalf("query webhook = %d %s, want 400 without echo", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("missing token webhook = %d, want 401", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{"Authorization": "Basic abc"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("non-Bearer webhook = %d, want 401", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{
		"Authorization": "Bearer " + wRot.Token, webhookTokenHeader: eRot.Token,
	}); r.Code != http.StatusUnauthorized {
		t.Fatalf("conflicting dual webhook headers = %d, want 401", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{"Authorization": "Bearer " + wRot.Token}); r.Code != http.StatusOK {
		t.Fatalf("Bearer webhook worker-api = %d %s, want 200", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{webhookTokenHeader: wRot.Token}); r.Code != http.StatusOK {
		t.Fatalf("header webhook worker-api = %d %s, want 200", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{webhookTokenHeader: eRot.Token}); r.Code != http.StatusConflict {
		t.Fatalf("TIER_3 webhook edge-api = %d %s, want 409", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodDelete, "/api/v2/stacks/worker-api/webhook", nil, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("disable webhook = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{webhookTokenHeader: wRot.Token}); r.Code != http.StatusUnauthorized {
		t.Fatalf("disabled webhook = %d, want 401", r.Code)
	}

	// Redeploy, refresh-status, rollback, import-legacy (missing -> 404, valid -> 200), and remove.
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/redeploy", map[string]any{}, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("redeploy = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/refresh-status", nil, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("refresh-status = %d %s", r.Code, r.Body.String())
	}
	revsRec := h.doJSON(t, http.MethodGet, "/api/v2/stacks/worker-api/revisions", nil, adminCookie, nil)
	var revsResp struct {
		Revisions []store.StackRevisionRecord `json:"revisions"`
	}
	_ = json.Unmarshal(revsRec.Body.Bytes(), &revsResp)
	if len(revsResp.Revisions) == 0 {
		t.Fatalf("expected revision recorded: %s", revsRec.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/rollback", map[string]any{"revision_id": revsResp.Revisions[0].ID}, adminCookie, adminHdr); r.Code != http.StatusOK {
		t.Fatalf("rollback = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/import-legacy", map[string]any{"project_id": "proj-1"}, adminCookie, adminHdr); r.Code != http.StatusNotFound {
		t.Fatalf("missing GitStacks.json = %d %s, want 404", r.Code, r.Body.String())
	}
	projDir := filepath.Join(h.store.DataDir(), "projects", "proj-1")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "GitStacks.json"), []byte(`[{"stack_id":"legacy-one","name":"Legacy One","node_id":"local-node","compose_path":"compose.yaml","start_command":"rm -rf /"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/import-legacy", map[string]any{"project_id": "proj-1"}, adminCookie, adminHdr); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"imported":1`) {
		t.Fatalf("valid import-legacy = %d %s", r.Code, r.Body.String())
	}

	// Offline module (503) & Docker unavailable (503) while SQLite GET reads remain 200.
	env.rt.mu.Lock()
	env.rt.dockerOK = false
	env.rt.mu.Unlock()
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/redeploy", nil, adminCookie, adminHdr); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("docker absent redeploy = %d, want 503", r.Code)
	}
	env.caller.setAvailable(false)
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/worker-api/refresh-status", nil, adminCookie, adminHdr); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("module offline refresh-status = %d, want 503", r.Code)
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/stacks", nil, adminCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"module_available":false`) {
		t.Fatalf("offline GET stacks = %d %s", r.Code, r.Body.String())
	}
	// Nil service returns 503 on session routes and 401 on malformed webhook, 503 on valid webhook syntax.
	h.server.deps.Stacks = nil
	if r := h.doJSON(t, http.MethodGet, "/api/v2/stacks", nil, adminCookie, nil); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil Stacks GET = %d, want 503", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{webhookTokenHeader: "bad"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("nil Stacks malformed webhook = %d, want 401", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/stacks/webhook", nil, nil, map[string]string{webhookTokenHeader: stackssvc.WebhookTokenPrefix + strings.Repeat("a", 48)}); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil Stacks valid-syntax webhook = %d, want 503", r.Code)
	}
}
