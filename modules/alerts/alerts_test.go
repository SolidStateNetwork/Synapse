package alerts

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

	if ModuleName != "alerts" {
		t.Fatalf("ModuleName = %q, want alerts", ModuleName)
	}
	if ModuleVersion != "0.1.0" {
		t.Fatalf("ModuleVersion = %q, want 0.1.0", ModuleVersion)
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

	if _, err := New(Config{Version: "0.1.0\r\nbad"}); err == nil {
		t.Fatal("expected error for control characters in version")
	}

	customClient := &http.Client{Timeout: 5 * time.Second}
	customEng, err := New(Config{Version: "0.2.0", HTTPClient: customClient})
	if err != nil || customEng.Manifest().Version != "0.2.0" {
		t.Fatalf("custom New failed: %v", err)
	}
}

func TestHandlerAuthMethodsAndStrictJSON(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	eng, err := New(Config{
		ModuleToken: "alerts-test-token",
		Clock:       func() time.Time { return fixedNow },
	})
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
		forbidLeak string
	}{
		{
			name:       "unauthenticated manifest rejected",
			method:     http.MethodGet,
			path:       "/manifest",
			token:      "",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong token rejected",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "wrong-token",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "manifest ok",
			method:     http.MethodGet,
			path:       "/manifest",
			token:      "alerts-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "healthz ok",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "alerts-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "manifest wrong method",
			method:     http.MethodPost,
			path:       "/manifest",
			token:      "alerts-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "healthz wrong method",
			method:     http.MethodPost,
			path:       "/healthz",
			token:      "alerts-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "evaluate wrong method",
			method:     http.MethodGet,
			path:       "/v1/evaluate",
			token:      "alerts-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "briefing wrong method",
			method:     http.MethodGet,
			path:       "/v1/briefing",
			token:      "alerts-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "deliver wrong method",
			method:     http.MethodGet,
			path:       "/v1/deliver",
			token:      "alerts-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "evaluate unknown field rejected without echoing secret",
			method:     http.MethodPost,
			path:       "/v1/evaluate",
			token:      "alerts-test-token",
			body:       `{"unknown_secret_field":"top-secret-value-123"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "top-secret-value-123",
		},
		{
			name:       "briefing trailing json token rejected",
			method:     http.MethodPost,
			path:       "/v1/briefing",
			token:      "alerts-test-token",
			body:       `{"window_hours":24,"summary":{}} {"extra":1}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "deliver body over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/deliver",
			token:      "alerts-test-token",
			body:       strings.Repeat(" ", (1<<20)+64) + `{}`,
			wantStatus: http.StatusBadRequest,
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
			if tc.forbidLeak != "" && strings.Contains(rec.Body.String(), tc.forbidLeak) {
				t.Fatalf("response leaked secret substring %q: %s", tc.forbidLeak, rec.Body.String())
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
