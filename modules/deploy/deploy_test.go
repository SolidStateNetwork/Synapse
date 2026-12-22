package deploy

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestNewAndManifestDefaults(t *testing.T) {
	t.Parallel()

	if ModuleName != "deploy" {
		t.Fatalf("ModuleName = %q, want deploy", ModuleName)
	}
	if ModuleVersion != "0.1.0" {
		t.Fatalf("ModuleVersion = %q, want 0.1.0", ModuleVersion)
	}
	if MaxRequestBytes != 1<<20 {
		t.Fatalf("MaxRequestBytes = %d, want 1048576", MaxRequestBytes)
	}
	if MaxProbeBodyBytes != 64<<10 {
		t.Fatalf("MaxProbeBodyBytes = %d, want 65536", MaxProbeBodyBytes)
	}
	if MaxPipelineNodes != 32 {
		t.Fatalf("MaxPipelineNodes = %d, want 32", MaxPipelineNodes)
	}
	if MaxTopologyServices != 128 {
		t.Fatalf("MaxTopologyServices = %d, want 128", MaxTopologyServices)
	}
	rights := DefaultRights()
	if rights == nil || len(rights) != 0 {
		t.Fatalf("DefaultRights() = %#v, want empty non-nil slice", rights)
	}

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New(Config{}) unexpected error: %v", err)
	}
	manifest := eng.Manifest()
	if err := modulecontract.ValidateManifest(manifest, ModuleName, modulecontract.CurrentContractMajor); err != nil {
		t.Fatalf("ValidateManifest failed: %v", err)
	}
	if manifest.Version != ModuleVersion {
		t.Fatalf("manifest.Version = %q, want %q", manifest.Version, ModuleVersion)
	}
	if err := modulecontract.ValidateGrantedRights(ModuleName, manifest.Rights, DefaultRights()); err != nil {
		t.Fatalf("ValidateGrantedRights failed: %v", err)
	}
	if len(manifest.UIEntries) != 1 || manifest.UIEntries[0].ID != ModuleName || manifest.UIEntries[0].Title != "Deploy" || manifest.UIEntries[0].Route != "/modules/deploy" || manifest.UIEntries[0].Category != "operations" {
		t.Fatalf("unexpected UIEntries: %+v", manifest.UIEntries)
	}

	badVersions := []struct {
		name    string
		version string
	}{
		{name: "newline control char", version: "0.1.0\nbad"},
		{name: "nul byte", version: "0.1.0\x00bad"},
		{name: "invalid utf8", version: "0.1.0\xff"},
	}
	for _, tc := range badVersions {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(Config{Version: tc.version}); err == nil {
				t.Fatalf("expected error for version %q", tc.version)
			}
		})
	}

	fixedNow := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	customEng, err := New(Config{
		Version: "0.2.0",
		Clock:   func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("custom New failed: %v", err)
	}
	if customEng.Manifest().Version != "0.2.0" {
		t.Fatalf("custom manifest.Version = %q, want 0.2.0", customEng.Manifest().Version)
	}
}

func TestHandlerAuthMethodsNoStoreAndStrictJSON(t *testing.T) {
	t.Parallel()

	const tok = "deploy-module-test-token"
	eng, err := New(Config{ModuleToken: tok})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	handler := eng.Handler()

	cases := []struct {
		name       string
		method     string
		path       string
		token      string
		body       string
		wantStatus int
		wantAllow  string
		forbidLeak string
	}{
		{name: "unauthenticated manifest rejected", method: http.MethodGet, path: "/manifest", wantStatus: http.StatusUnauthorized},
		{name: "wrong token healthz rejected", method: http.MethodGet, path: "/healthz", token: "wrong-token", wantStatus: http.StatusUnauthorized},
		{name: "unknown path returns 404", method: http.MethodGet, path: "/v1/does-not-exist", token: tok, wantStatus: http.StatusNotFound},
		{name: "manifest ok", method: http.MethodGet, path: "/manifest", token: tok, wantStatus: http.StatusOK},
		{name: "healthz ok", method: http.MethodGet, path: "/healthz", token: tok, wantStatus: http.StatusOK},
		{name: "manifest wrong method", method: http.MethodPost, path: "/manifest", token: tok, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{name: "healthz wrong method", method: http.MethodPost, path: "/healthz", token: tok, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{name: "plan-rollout wrong method", method: http.MethodGet, path: "/v1/plan-rollout", token: tok, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodPost},
		{name: "probe-canary wrong method", method: http.MethodGet, path: "/v1/probe-canary", token: tok, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodPost},
		{name: "verify-topology-drift wrong method", method: http.MethodGet, path: "/v1/verify-topology-drift", token: tok, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodPost},
		{name: "evaluate-rollback wrong method", method: http.MethodGet, path: "/v1/evaluate-rollback", token: tok, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodPost},
		{
			name:       "unknown field rejected without secret echo",
			method:     http.MethodPost,
			path:       "/v1/evaluate-rollback",
			token:      tok,
			body:       `{"pipeline_id":"app","release_id":"r1","unknown_secret":"super-secret-value-99"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "super-secret-value-99",
		},
		{
			name:       "trailing json rejected",
			method:     http.MethodPost,
			path:       "/v1/evaluate-rollback",
			token:      tok,
			body:       `{"pipeline_id":"app","release_id":"r1","canary_passed":true} {"extra":true}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed json rejected",
			method:     http.MethodPost,
			path:       "/v1/plan-rollout",
			token:      tok,
			body:       `{not-json`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "plan-rollout over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/plan-rollout",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "probe-canary over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/probe-canary",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "verify-topology-drift over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/verify-topology-drift",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "evaluate-rollback over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/evaluate-rollback",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "trailing bytes past 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/evaluate-rollback",
			token:      tok,
			body:       `{"pipeline_id":"app","release_id":"r1","canary_passed":true}` + strings.Repeat(" ", MaxRequestBytes+64),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.token != "" {
				req.Header.Set(modulecontract.ModuleTokenHeader, tc.token)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cc)
			}
			if tc.wantAllow != "" && rec.Header().Get("Allow") != tc.wantAllow {
				t.Fatalf("Allow = %q, want %q", rec.Header().Get("Allow"), tc.wantAllow)
			}
			if tc.forbidLeak != "" && strings.Contains(rec.Body.String(), tc.forbidLeak) {
				t.Fatalf("response leaked secret %q: %s", tc.forbidLeak, rec.Body.String())
			}
			if tc.name == "manifest ok" && !strings.Contains(rec.Body.String(), `"rights":[]`) {
				t.Fatalf("expected empty rights array in manifest: %s", rec.Body.String())
			}
			if tc.name == "healthz ok" {
				var hr modulecontract.HealthResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &hr); err != nil {
					t.Fatalf("unmarshal healthz: %v", err)
				}
				if hr.Status != "ok" || hr.Name != ModuleName || hr.Version != ModuleVersion || hr.ContractVersion != modulecontract.ContractV1 {
					t.Fatalf("unexpected healthz payload: %+v", hr)
				}
			}
		})
	}
}

func TestHandlerEndpointsEndToEnd(t *testing.T) {
	t.Parallel()

	const tok = "deploy-e2e-token"
	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("canary-ready"))
	}))
	defer canarySrv.Close()

	eng, err := New(Config{ModuleToken: tok})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	handler := eng.Handler()

	// 1. plan-rollout
	planReq := validPlanRequest()
	planReq.CanaryProbe.URL = canarySrv.URL
	rawPlan, _ := json.Marshal(planReq)
	req := httptest.NewRequest(http.MethodPost, "/v1/plan-rollout", strings.NewReader(string(rawPlan)))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("plan-rollout status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var planResp PlanRolloutResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &planResp); err != nil {
		t.Fatalf("decode plan-rollout: %v", err)
	}
	if !planResp.OK || !planResp.Valid || !planResp.RequiresCheckpoint || planResp.PlanSHA256 == "" {
		t.Fatalf("unexpected plan-rollout response: %+v", planResp)
	}

	// 2. probe-canary
	probeBody := `{"url":"` + canarySrv.URL + `","expected_status":200,"expected_body_contains":"canary-ready"}`
	req = httptest.NewRequest(http.MethodPost, "/v1/probe-canary", strings.NewReader(probeBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("probe-canary status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var probeResp ProbeCanaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &probeResp); err != nil {
		t.Fatalf("decode probe-canary: %v", err)
	}
	if !probeResp.OK || !probeResp.Passed || probeResp.RecommendRollback {
		t.Fatalf("unexpected probe-canary response: %+v", probeResp)
	}

	// 3. verify-topology-drift happy & 400 error paths
	keyB64 := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	bundle := TopologyBundle{
		SchemaVersion: "synapse-topology/v1",
		ProjectID:     "demo-proj",
		Services:      []TopologyService{{ServiceID: "web", Name: "web", Port: 8080, Protocol: "http"}},
	}
	signed, err := SignTopologyBundle(bundle, keyB64)
	if err != nil {
		t.Fatalf("SignTopologyBundle: %v", err)
	}
	driftBody, _ := json.Marshal(VerifyTopologyDriftRequest{
		SigningKeyB64:   keyB64,
		DesiredBundle:   signed,
		CurrentServices: []TopologyService{},
	})
	req = httptest.NewRequest(http.MethodPost, "/v1/verify-topology-drift", strings.NewReader(string(driftBody)))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify-topology-drift status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), keyB64) {
		t.Fatalf("verify-topology-drift leaked signing key")
	}

	badDriftBody := `{"signing_key_b64":"c2hvcnQ=","desired_bundle":{"schema_version":"v1","project_id":"demo"}}`
	req = httptest.NewRequest(http.MethodPost, "/v1/verify-topology-drift", strings.NewReader(badDriftBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad verify-topology-drift status = %d, want 400", rec.Code)
	}

	// 4. evaluate-rollback happy & 400 error paths
	rbBody := `{"pipeline_id":"web-app","release_id":"rel-2","canary_passed":true}`
	req = httptest.NewRequest(http.MethodPost, "/v1/evaluate-rollback", strings.NewReader(rbBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("evaluate-rollback status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var rbResp EvaluateRollbackResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rbResp); err != nil {
		t.Fatalf("decode evaluate-rollback: %v", err)
	}
	if !rbResp.OK || rbResp.Decision != "promote" || rbResp.EmitEvent != "deploy.canary.passed" {
		t.Fatalf("unexpected evaluate-rollback response: %+v", rbResp)
	}

	badRBBody := `{"pipeline_id":"../bad","release_id":"rel-2","canary_passed":true}`
	req = httptest.NewRequest(http.MethodPost, "/v1/evaluate-rollback", strings.NewReader(badRBBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad evaluate-rollback status = %d, want 400", rec.Code)
	}
}
