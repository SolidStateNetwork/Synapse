package logs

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

	if ModuleName != "logs" {
		t.Fatalf("ModuleName = %q, want logs", ModuleName)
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

	invalidCfgs := []struct {
		name string
		cfg  Config
	}{
		{
			name: "control characters in version",
			cfg:  Config{Version: "0.1.0\r\nbad"},
		},
		{
			name: "negative MaxLines",
			cfg:  Config{MaxLines: -1},
		},
		{
			name: "negative MaxBytes",
			cfg:  Config{MaxBytes: -10},
		},
	}
	for _, tc := range invalidCfgs {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(tc.cfg); err == nil {
				t.Fatalf("New(%+v) expected error, got nil", tc.cfg)
			}
		})
	}

	customEng, err := New(Config{
		Version:  "0.2.0",
		MaxLines: 1000,
		MaxBytes: 1 << 20,
	})
	if err != nil || customEng.Manifest().Version != "0.2.0" {
		t.Fatalf("custom New failed: %v", err)
	}
}

func TestHandlerAuthMethodsAndStrictJSON(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	eng, err := New(Config{
		ModuleToken: "logs-test-token",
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
			name:       "wrong token rejected on query",
			method:     http.MethodPost,
			path:       "/v1/query",
			token:      "wrong-token",
			body:       `{"source":"journald","target":"synapse.service"}`,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "manifest ok",
			method:     http.MethodGet,
			path:       "/manifest",
			token:      "logs-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "healthz ok",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "logs-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "manifest wrong method",
			method:     http.MethodPost,
			path:       "/manifest",
			token:      "logs-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "healthz wrong method",
			method:     http.MethodPost,
			path:       "/healthz",
			token:      "logs-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "query wrong method",
			method:     http.MethodGet,
			path:       "/v1/query",
			token:      "logs-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "detect-burst wrong method",
			method:     http.MethodGet,
			path:       "/v1/detect-burst",
			token:      "logs-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "query unknown field rejected without echoing secret",
			method:     http.MethodPost,
			path:       "/v1/query",
			token:      "logs-test-token",
			body:       `{"source":"journald","target":"synapse.service","unknown_secret":"vault-secret-998877"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "vault-secret-998877",
		},
		{
			name:       "detect-burst trailing json token rejected",
			method:     http.MethodPost,
			path:       "/v1/detect-burst",
			token:      "logs-test-token",
			body:       `{"source":"journald","target":"synapse.service"} {"extra":1}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "query body over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/query",
			token:      "logs-test-token",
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
