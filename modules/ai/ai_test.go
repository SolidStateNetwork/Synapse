package ai

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestNewAndManifestDefaults(t *testing.T) {
	t.Parallel()

	if ModuleName != "ai" {
		t.Fatalf("ModuleName = %q, want ai", ModuleName)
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
	if _, err := New(Config{RetryBackoff: -time.Millisecond}); err == nil {
		t.Fatal("expected error for negative RetryBackoff")
	}

	customClient := &http.Client{Timeout: 5 * time.Second}
	fixedNow := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	customGuard := NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	customEng, err := New(Config{
		Version:      "0.2.0",
		Clock:        func() time.Time { return fixedNow },
		HTTPClient:   customClient,
		Guard:        customGuard,
		RetryBackoff: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("custom New failed: %v", err)
	}
	if customEng.Manifest().Version != "0.2.0" {
		t.Fatalf("custom manifest.Version = %q, want 0.2.0", customEng.Manifest().Version)
	}
}

func TestHandlerAuthMethodsAndStrictJSON(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{
		ModuleToken: "ai-test-token",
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
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong token healthz rejected",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "wrong-token",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "manifest ok",
			method:     http.MethodGet,
			path:       "/manifest",
			token:      "ai-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "healthz ok",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "ai-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "manifest wrong method",
			method:     http.MethodPost,
			path:       "/manifest",
			token:      "ai-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "healthz wrong method",
			method:     http.MethodPost,
			path:       "/healthz",
			token:      "ai-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "complete wrong method",
			method:     http.MethodGet,
			path:       "/v1/complete",
			token:      "ai-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "triage wrong method",
			method:     http.MethodGet,
			path:       "/v1/triage",
			token:      "ai-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "complete unknown field rejected without echoing secret",
			method:     http.MethodPost,
			path:       "/v1/complete",
			token:      "ai-test-token",
			body:       `{"unknown_secret_field":"top-secret-value-xyz"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "top-secret-value-xyz",
		},
		{
			name:       "triage trailing json token rejected",
			method:     http.MethodPost,
			path:       "/v1/triage",
			token:      "ai-test-token",
			body:       `{"topic":"logs.error_burst.detected"} {"extra":1}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "complete body over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/complete",
			token:      "ai-test-token",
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
