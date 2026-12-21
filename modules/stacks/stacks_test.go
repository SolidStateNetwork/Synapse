package stacks

import (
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

	if ModuleName != "stacks" {
		t.Fatalf("ModuleName = %q, want stacks", ModuleName)
	}
	if ModuleVersion != "0.1.0" {
		t.Fatalf("ModuleVersion = %q, want 0.1.0", ModuleVersion)
	}
	if MaxRequestBytes != 1<<20 {
		t.Fatalf("MaxRequestBytes = %d, want 1048576", MaxRequestBytes)
	}
	if MaxComposeBytes != 256<<10 {
		t.Fatalf("MaxComposeBytes = %d, want 262144", MaxComposeBytes)
	}
	if MaxServicesPerStack != 32 {
		t.Fatalf("MaxServicesPerStack = %d, want 32", MaxServicesPerStack)
	}
	if MaxEnvVars != 128 {
		t.Fatalf("MaxEnvVars = %d, want 128", MaxEnvVars)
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
	if len(manifest.UIEntries) != 1 || manifest.UIEntries[0].ID != ModuleName || manifest.UIEntries[0].Title != "Stacks" || manifest.UIEntries[0].Route != "/modules/stacks" || manifest.UIEntries[0].Category != "operations" {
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

	fixedNow := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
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

	const tok = "stacks-module-test-token"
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
		{
			name:       "unauthenticated manifest rejected with no-store",
			method:     http.MethodGet,
			path:       "/manifest",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong token healthz rejected with no-store",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "wrong-token",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "unknown path returns 404 with no-store",
			method:     http.MethodGet,
			path:       "/v1/does-not-exist",
			token:      tok,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "manifest ok",
			method:     http.MethodGet,
			path:       "/manifest",
			token:      tok,
			wantStatus: http.StatusOK,
		},
		{
			name:       "healthz ok",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      tok,
			wantStatus: http.StatusOK,
		},
		{
			name:       "manifest wrong method",
			method:     http.MethodPost,
			path:       "/manifest",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodGet,
		},
		{
			name:       "healthz wrong method",
			method:     http.MethodPost,
			path:       "/healthz",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodGet,
		},
		{
			name:       "validate-compose wrong method",
			method:     http.MethodGet,
			path:       "/v1/validate-compose",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "render-env wrong method",
			method:     http.MethodGet,
			path:       "/v1/render-env",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "plan-revision wrong method",
			method:     http.MethodGet,
			path:       "/v1/plan-revision",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "evaluate-status wrong method",
			method:     http.MethodGet,
			path:       "/v1/evaluate-status",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "unknown field rejected without secret echo",
			method:     http.MethodPost,
			path:       "/v1/render-env",
			token:      tok,
			body:       `{"stack_id":"app-1","env":{"FOO":"bar"},"unknown_secret":"super-secret-leak"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "super-secret-leak",
		},
		{
			name:       "trailing json rejected",
			method:     http.MethodPost,
			path:       "/v1/evaluate-status",
			token:      tok,
			body:       `{"docker_available":false} {"extra":true}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "malformed json rejected",
			method:     http.MethodPost,
			path:       "/v1/validate-compose",
			token:      tok,
			body:       `{not-json`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "validate-compose over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/validate-compose",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "render-env over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/render-env",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "plan-revision over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/plan-revision",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "evaluate-status over 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/evaluate-status",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "trailing bytes past 1 MiB returns 413",
			method:     http.MethodPost,
			path:       "/v1/evaluate-status",
			token:      tok,
			body:       `{"docker_available":false}` + strings.Repeat(" ", MaxRequestBytes+64),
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

	const tok = "stacks-e2e-token"
	eng, err := New(Config{ModuleToken: tok})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	handler := eng.Handler()

	// validate-compose happy path
	valBody := `{"compose":"services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/validate-compose", strings.NewReader(valBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("validate-compose status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var valResp ValidateComposeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &valResp); err != nil {
		t.Fatalf("decode validate-compose: %v", err)
	}
	if !valResp.OK || !valResp.Valid || valResp.NormalizedSHA256 == "" {
		t.Fatalf("unexpected validate-compose resp: %+v", valResp)
	}

	// render-env happy & error paths
	envBody := `{"stack_id":"demo-app","env":{"APP_PORT":"8080","API_KEY":"super-val-99"}}`
	req = httptest.NewRequest(http.MethodPost, "/v1/render-env", strings.NewReader(envBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("render-env status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"scrubbed_preview":"SYNAPSE_STACK_ID=\"demo-app\"\nAPI_KEY=\"super-val-99\"`) {
		t.Fatalf("scrubbed preview leaked secret: %s", rec.Body.String())
	}

	badEnvBody := `{"stack_id":"demo-app","env":{"LD_PRELOAD":"/tmp/evil.so"}}`
	req = httptest.NewRequest(http.MethodPost, "/v1/render-env", strings.NewReader(badEnvBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad render-env status = %d, want 400", rec.Code)
	}

	// plan-revision happy path
	planBody := `{"stack_id":"demo-app","desired_compose":"services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n"}`
	req = httptest.NewRequest(http.MethodPost, "/v1/plan-revision", strings.NewReader(planBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("plan-revision status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var planResp PlanRevisionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &planResp); err != nil {
		t.Fatalf("decode plan-revision: %v", err)
	}
	if !planResp.OK || planResp.Action != "create" || !planResp.RequiresCheckpoint {
		t.Fatalf("unexpected plan-revision resp: %+v", planResp)
	}

	// evaluate-status disabled path
	statusBody := `{"stack_id":"demo-app","docker_available":false}`
	req = httptest.NewRequest(http.MethodPost, "/v1/evaluate-status", strings.NewReader(statusBody))
	req.Header.Set(modulecontract.ModuleTokenHeader, tok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("evaluate-status status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var statusResp EvaluateStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode evaluate-status: %v", err)
	}
	if !statusResp.OK || statusResp.Status != "disabled" || statusResp.Reason != "docker_engine_unavailable" || statusResp.Degraded {
		t.Fatalf("unexpected evaluate-status resp: %+v", statusResp)
	}
}
