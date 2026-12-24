package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/frontdoor"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestDeployHandlersSpoofValidationSecretsAndOffline(t *testing.T) {
	env := newDeployAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Create pipeline for edge checks.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
		"id": "edge-pipe", "project_id": "proj-1", "name": "Edge Pipe",
		"environment": "staging", "strategy": "canary",
		"target_nodes": []string{"node-1"}, "canary_nodes": []string{"node-1"},
		"canary_probe": map[string]any{"url": env.canary.URL, "method": "GET", "expected_status": 200},
	}, adminC, hdrs); r.Code != http.StatusCreated {
		t.Fatalf("create edge-pipe = %d %s", r.Code, r.Body.String())
	}

	// Spoofed actor / pipeline_id / signing_key_b64 rejected with 400.
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{"actor": "user:spoof", "artifact_ref": "oci://r/a:v1", "artifact_sha256": strings.Repeat("a", 64)}},
		{"/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{"pipeline_id": "other", "artifact_ref": "oci://r/a:v1", "artifact_sha256": strings.Repeat("a", 64)}},
		{"/api/v2/deploy/pipelines/edge-pipe/rollback", map[string]any{"actor": "user:spoof"}},
		{"/api/v2/deploy/pipelines/edge-pipe/rollback", map[string]any{"pipeline_id": "other"}},
		{"/api/v2/deploy/topology/verify-drift", map[string]any{"project_id": "proj-1", "signing_key_b64": "AAAA", "desired_bundle": sampleAPITopoBundle("proj-1")}},
	} {
		if r := env.h.doJSON(t, http.MethodPost, tc.path, tc.body, adminC, hdrs); r.Code != http.StatusBadRequest {
			t.Fatalf("spoofed %s %v = %d %s, want 400", tc.path, tc.body, r.Code, r.Body.String())
		}
	}

	// Control chars and invalid query params -> 400.
	for _, q := range []string{
		"/api/v2/deploy/status?node_id=bad%0anode",
		"/api/v2/deploy/pipelines?project_id=..bad",
		"/api/v2/deploy/pipelines?environment=invalid",
		"/api/v2/deploy/pipelines?environment=prod%0a",
		"/api/v2/deploy/pipelines?limit=0",
		"/api/v2/deploy/pipelines?limit=501",
		"/api/v2/deploy/pipelines?limit=abc",
		"/api/v2/deploy/pipelines?limit=1%0a",
		"/api/v2/deploy/pipelines/edge-pipe/releases?limit=999",
		"/api/v2/deploy/pipelines/edge-pipe/canary-checks?limit=-1",
		"/api/v2/deploy/pipelines/edge-pipe/rollbacks?limit=0",
	} {
		if r := env.h.doJSON(t, http.MethodGet, q, nil, opC, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", q, r.Code, r.Body.String())
		}
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/no-such-pipe", nil, opC, nil); r.Code != http.StatusNotFound {
		t.Fatalf("GET missing pipeline = %d, want 404", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/no-such-pipe/releases/rel-1", nil, opC, nil); r.Code != http.StatusNotFound {
		t.Fatalf("GET release on missing pipeline = %d, want 404", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines/edge-pipe/releases/missing-rel", nil, opC, nil); r.Code != http.StatusNotFound {
		t.Fatalf("GET missing release = %d, want 404", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{"bad_field": 1}, adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("create unknown field = %d, want 400", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
		"id": "edge-pipe", "project_id": "proj-1", "name": "Dup", "environment": "staging", "strategy": "canary",
		"target_nodes": []string{"node-1"}, "canary_probe": map[string]any{"url": env.canary.URL},
	}, adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("duplicate create = %d, want 409", r.Code)
	}
	// JSON literal "null" rejected by decodeOptionalStrictDeployJSON.
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/deploy/pipelines/edge-pipe", "null", adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("DELETE null body = %d, want 400", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollback", "   ", adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("rollback whitespace body = %d, want 409 (no baseline)", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/topology/sign", map[string]any{
		"project_id": "proj-1", "bundle": map[string]any{"project_id": "proj-other"},
	}, adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("sign mismatched bundle project = %d, want 400", r.Code)
	}
	// Verify nonNilStrings helper directly for nil vs populated slices.
	if got := nonNilStrings(nil); got == nil || len(got) != 0 {
		t.Fatalf("nonNilStrings(nil) = %#v, want empty non-nil slice", got)
	}
	if got := normalizeDeployTopologyBundle(deploysvc.TopologyBundle{}); got.Services == nil || got.ActiveCartridges == nil || got.Routes == nil {
		t.Fatalf("normalizeDeployTopologyBundle returned nil slices: %+v", got)
	}
	if got := normalizeDeployDriftResponse(deploysvc.VerifyTopologyDriftResponse{}); got.ServicesToAdd == nil || got.RoutesToRemove == nil {
		t.Fatalf("normalizeDeployDriftResponse returned nil slices: %+v", got)
	}

	// Floating :latest tag and inline secret rejected with 422 and zero secret echo.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:latest", "artifact_sha256": strings.Repeat("b", 64),
	}, adminC, hdrs); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf(":latest rollout = %d %s, want 422", r.Code, r.Body.String())
	}
	synthTok := "gh" + "p_SuperSecretDeployToken123456789"
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/" + synthTok + ":v1", "artifact_sha256": strings.Repeat("b", 64),
	}, adminC, hdrs); r.Code != http.StatusUnprocessableEntity || strings.Contains(r.Body.String(), synthTok) {
		t.Fatalf("inline secret rollout = %d %s, want 422 without echo", r.Code, r.Body.String())
	}

	// Bad JSON payloads and non-empty DELETE body -> 400.
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/deploy/pipelines/edge-pipe", map[string]any{"extra": true}, adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("DELETE with body = %d, want 400", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPatch, "/api/v2/deploy/pipelines/edge-pipe", map[string]any{"unknown_field": 1}, adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("PATCH unknown field = %d, want 400", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/topology/sign", map[string]any{"project_id": "../bad", "bundle": sampleAPITopoBundle("proj-1")}, adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("sign bad project = %d, want 400", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/topology/verify-drift", map[string]any{"project_id": "", "desired_bundle": sampleAPITopoBundle("proj-1")}, adminC, hdrs); r.Code != http.StatusBadRequest {
		t.Fatalf("verify-drift empty project = %d, want 400", r.Code)
	}

	// Deploying status returns 409 on PATCH / DELETE / rollout / rollback.
	if err := env.h.store.UpdateDeployPipelineStatus(context.Background(), "edge-pipe", "deploying", "canary_running", "2026-12-23T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/deploy/pipelines/edge-pipe", nil, adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("DELETE while deploying = %d, want 409", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPatch, "/api/v2/deploy/pipelines/edge-pipe", map[string]any{"name": "X"}, adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("PATCH while deploying = %d, want 409", r.Code)
	}
	if err := env.h.store.UpdateDeployPipelineStatus(context.Background(), "edge-pipe", "idle", "", "2026-12-23T00:00:01Z"); err != nil {
		t.Fatal(err)
	}

	// Offline module -> 503 on mutations while offline SQLite GET reads stay 200.
	env.caller.setAvailable(false)
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/status", nil, opC, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"module_available":false`) {
		t.Fatalf("offline GET status = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/deploy/pipelines", nil, opC, nil); r.Code != http.StatusOK {
		t.Fatalf("offline GET pipelines = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:v1", "artifact_sha256": strings.Repeat("c", 64),
	}, adminC, hdrs); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline rollout = %d %s, want 503", r.Code, r.Body.String())
	}
	env.caller.setAvailable(true)

	// Targets unavailable and checkpoint failure -> 503.
	env.app.available = false
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:v1", "artifact_sha256": strings.Repeat("c", 64),
	}, adminC, hdrs); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), "deploy target nodes unavailable") {
		t.Fatalf("targets unavailable rollout = %d %s, want 503", r.Code, r.Body.String())
	}
	env.app.available = true
	env.cp.failErr = errors.New("checkpoint boom")
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:v1", "artifact_sha256": strings.Repeat("c", 64),
	}, adminC, hdrs); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), "pre-flight checkpoint unavailable") {
		t.Fatalf("checkpoint fail rollout = %d %s, want 503", r.Code, r.Body.String())
	}
	env.cp.failErr = nil

	// Promote v1 then inject rollback apply failure -> 502.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollout", map[string]any{
		"artifact_ref": "oci://registry.example/app:v1", "artifact_sha256": strings.Repeat("d", 64),
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("promote edge-pipe v1 = %d %s", r.Code, r.Body.String())
	}
	env.app.failStage = "rollback"
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines/edge-pipe/rollback", nil, adminC, hdrs); r.Code != http.StatusBadGateway {
		t.Fatalf("rollback apply fail = %d %s, want 502", r.Code, r.Body.String())
	}

	// Nil Deploy service -> 503 across exact and subpath routes.
	env.h.server.deps.Deploy = nil
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/deploy"},
		{http.MethodGet, "/api/v2/deploy/status"},
		{http.MethodGet, "/api/v2/deploy/pipelines"},
		{http.MethodPost, "/api/v2/deploy/pipelines"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, hdrs); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil Deploy %s %s = %d, want 503", tc.method, tc.path, r.Code)
		}
	}

	// Exhaustive writeDeployError status checks.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{deploysvc.ErrInvalidInput, http.StatusBadRequest},
		{deploysvc.ErrNotFound, http.StatusNotFound},
		{deploysvc.ErrApprovalRequired, http.StatusConflict},
		{deploysvc.ErrConflict, http.StatusConflict},
		{deploysvc.ErrCapacity, http.StatusConflict},
		{deploysvc.ErrNoRollbackBaseline, http.StatusConflict},
		{deploysvc.ErrValidationFailed, http.StatusUnprocessableEntity},
		{deploysvc.ErrTopologySignatureInvalid, http.StatusUnprocessableEntity},
		{deploysvc.ErrModuleUnavailable, http.StatusServiceUnavailable},
		{deploysvc.ErrTargetsUnavailable, http.StatusServiceUnavailable},
		{deploysvc.ErrCheckpointFailed, http.StatusServiceUnavailable},
		{deploysvc.ErrSubkeyUnavailable, http.StatusServiceUnavailable},
		{deploysvc.ErrRollbackFailed, http.StatusBadGateway},
		{errors.New("raw internal"), http.StatusBadGateway},
	} {
		w := newSilentRecorder()
		writeDeployError(w, tc.err)
		if w.code != tc.want || strings.Contains(w.body.String(), "raw internal") {
			t.Fatalf("writeDeployError(%v) = %d %s, want %d", tc.err, w.code, w.body.String(), tc.want)
		}
	}
}

type silentRecorder struct {
	hdr  http.Header
	code int
	body strings.Builder
}

func newSilentRecorder() *silentRecorder       { return &silentRecorder{hdr: http.Header{}} }
func (r *silentRecorder) Header() http.Header  { return r.hdr }
func (r *silentRecorder) WriteHeader(code int) { r.code = code }
func (r *silentRecorder) Write(p []byte) (int, error) {
	return r.body.Write(p)
}

type delayingSubkeyDeriver struct {
	inner deploysvc.SubkeyDeriver
	delay time.Duration
}

func (d delayingSubkeyDeriver) DeriveSubkey(purpose string) ([]byte, error) {
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	return d.inner.DeriveSubkey(purpose)
}

type delayingDeployCaller struct {
	inner deploysvc.ModuleCaller
	delay time.Duration
}

func (c delayingDeployCaller) GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error) {
	return c.inner.GetModule(ctx, name)
}

func (c delayingDeployCaller) CallJSONWithTimeout(
	ctx context.Context,
	module, method, path string,
	reqBody, dst any,
	timeout time.Duration,
) error {
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
	return c.inner.CallJSONWithTimeout(ctx, module, method, path, reqBody, dst, timeout)
}

func TestDeployMutationsExtendServerDeadlinesBeyondShortServerTimeout(t *testing.T) {
	const simulatedDelay = 120 * time.Millisecond
	const serverTimeout = 50 * time.Millisecond

	for _, mode := range []string{"standalone", "frontdoor"} {
		t.Run(mode, func(t *testing.T) {
			env := newDeployAPITestEnv(t)
			ob, err := events.New(env.h.store, events.Config{Now: func() time.Time { return env.h.now }})
			if err != nil {
				t.Fatal(err)
			}
			svc, err := deploysvc.New(deploysvc.Config{
				Store:        env.h.store,
				Audit:        env.h.audit,
				Outbox:       ob,
				ModuleCaller: delayingDeployCaller{inner: env.caller, delay: simulatedDelay},
				Secrets:      env.vault,
				Subkeys:      delayingSubkeyDeriver{inner: env.vault, delay: simulatedDelay},
				Checkpoints:  env.cp,
				Applier:      env.app,
				Clock:        func() time.Time { return env.h.now },
			})
			if err != nil {
				t.Fatal(err)
			}
			env.h.server.deps.Deploy = svc
			env.h.server.deployMutationTimeoutOverride = 500 * time.Millisecond

			adminC, adminCSRF, _, _ := bootstrapAdminAndOperator(t, env.h)
			hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}
			if r := env.h.doJSON(t, http.MethodPost, "/api/v2/deploy/pipelines", map[string]any{
				"id": "slow-pipe", "project_id": "proj-1", "name": "Slow Pipe",
				"environment": "staging", "strategy": "canary",
				"target_nodes": []string{"node-1"}, "canary_nodes": []string{"node-1"},
				"canary_probe": map[string]any{"url": env.canary.URL, "method": "GET", "expected_status": 200},
			}, adminC, hdrs); r.Code != http.StatusCreated {
				t.Fatalf("create slow-pipe = %d %s", r.Code, r.Body.String())
			}

			var handler http.Handler = env.h.server.Handler()
			if mode == "frontdoor" {
				fd, fdErr := frontdoor.New(frontdoor.Config{
					CoreHandler: handler,
					Auth:        env.h.auth,
					DataDir:     env.h.store.DataDir(),
				})
				if fdErr != nil {
					t.Fatalf("frontdoor.New: %v", fdErr)
				}
				handler = fd
			}

			srv := httptest.NewUnstartedServer(handler)
			srv.Config.ReadTimeout = serverTimeout
			srv.Config.WriteTimeout = serverTimeout
			srv.Start()
			t.Cleanup(srv.Close)

			client := &http.Client{Timeout: 5 * time.Second}
			postJSON := func(path string, payload any) (int, []byte) {
				t.Helper()
				raw, mErr := json.Marshal(payload)
				if mErr != nil {
					t.Fatal(mErr)
				}
				req, rErr := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(raw))
				if rErr != nil {
					t.Fatal(rErr)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(auth.CSRFHeaderName, adminCSRF)
				req.AddCookie(adminC)
				resp, doErr := client.Do(req)
				if doErr != nil {
					t.Fatalf("POST %s failed: %v", path, doErr)
				}
				defer resp.Body.Close()
				body, readErr := io.ReadAll(resp.Body)
				if readErr != nil {
					t.Fatalf("POST %s read body failed: %v", path, readErr)
				}
				return resp.StatusCode, body
			}

			code, signBody := postJSON("/api/v2/deploy/topology/sign", map[string]any{
				"project_id": "proj-1",
				"bundle":     sampleAPITopoBundle("proj-1"),
			})
			if code != http.StatusOK || !strings.Contains(string(signBody), `"mode":"shadow"`) {
				t.Fatalf("topology/sign = %d %s, want 200 shadow", code, string(signBody))
			}
			var signOut struct {
				Bundle deploysvc.TopologyBundle `json:"bundle"`
			}
			if err := json.Unmarshal(signBody, &signOut); err != nil {
				t.Fatalf("decode sign response: %v", err)
			}

			code, driftBody := postJSON("/api/v2/deploy/topology/verify-drift", map[string]any{
				"project_id":     "proj-1",
				"desired_bundle": signOut.Bundle,
			})
			if code != http.StatusOK || !strings.Contains(string(driftBody), `"mode":"shadow"`) {
				t.Fatalf("topology/verify-drift = %d %s, want 200 shadow", code, string(driftBody))
			}

			code, v1Body := postJSON("/api/v2/deploy/pipelines/slow-pipe/rollout", map[string]any{
				"artifact_ref":    "oci://registry.example/app:v1",
				"artifact_sha256": strings.Repeat("1", 64),
			})
			if code != http.StatusOK || !strings.Contains(string(v1Body), `"mode":"shadow"`) {
				t.Fatalf("rollout v1 = %d %s, want 200 shadow", code, string(v1Body))
			}

			code, v2Body := postJSON("/api/v2/deploy/pipelines/slow-pipe/rollout", map[string]any{
				"artifact_ref":    "oci://registry.example/app:v2",
				"artifact_sha256": strings.Repeat("2", 64),
			})
			if code != http.StatusOK || !strings.Contains(string(v2Body), `"mode":"shadow"`) {
				t.Fatalf("rollout v2 = %d %s, want 200 shadow", code, string(v2Body))
			}

			code, rbBody := postJSON("/api/v2/deploy/pipelines/slow-pipe/rollback", map[string]any{
				"reason": "deadline test rollback",
			})
			if code != http.StatusOK || !strings.Contains(string(rbBody), `"mode":"shadow"`) {
				t.Fatalf("rollback = %d %s, want 200 shadow", code, string(rbBody))
			}
		})
	}
}
