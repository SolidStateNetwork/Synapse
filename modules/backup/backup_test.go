package backup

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

	if ModuleName != "backup" {
		t.Fatalf("ModuleName = %q, want backup", ModuleName)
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
	if _, err := New(Config{MaxArchiveBytes: -1}); err == nil {
		t.Fatal("expected error for negative MaxArchiveBytes")
	}
	if _, err := New(Config{MaxArchiveBytes: MaxDecompressedArchiveBytes + 1}); err == nil {
		t.Fatal("expected error for MaxArchiveBytes above MaxDecompressedArchiveBytes")
	}

	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	customGuard := NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	if err := customGuard.ValidateURL("https://example.invalid:8007"); err != nil {
		t.Fatalf("ValidateURL unexpected error: %v", err)
	}
	if err := customGuard.CheckHost(context.Background(), "example.invalid"); err != nil {
		t.Fatalf("CheckHost unexpected error: %v", err)
	}
	if err := customGuard.CheckHost(context.Background(), "169.254.169.254"); err == nil {
		t.Fatal("expected CheckHost to block link-local metadata IP")
	}

	customEng, err := New(Config{
		Version:         "0.2.0",
		Clock:           func() time.Time { return fixedNow },
		HTTPClient:      &http.Client{Timeout: 5 * time.Second},
		Guard:           customGuard,
		MaxArchiveBytes: 4 << 20,
	})
	if err != nil {
		t.Fatalf("custom New failed: %v", err)
	}
	if customEng.Manifest().Version != "0.2.0" {
		t.Fatalf("custom manifest.Version = %q, want 0.2.0", customEng.Manifest().Version)
	}
}

func TestProbeGuardEdgeCases(t *testing.T) {
	t.Parallel()

	emptyGuard := NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
		return nil, nil
	})
	if err := emptyGuard.CheckHost(context.Background(), "empty.invalid"); err == nil {
		t.Fatal("expected DNS error for empty IP result")
	}

	blockedDNS := NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("169.254.169.254")}, nil
	})
	if err := blockedDNS.CheckHost(context.Background(), "meta.invalid"); err == nil {
		t.Fatal("expected blocked error when DNS returns link-local IP")
	}
	if _, err := blockedDNS.DialContext(context.Background(), "tcp", "169.254.169.254:443"); err == nil {
		t.Fatal("expected DialContext to block link-local literal")
	}
	if _, err := parseStrictUTCRFC3339("not-a-dateZ"); err == nil {
		t.Fatal("expected error for malformed timestamp ending in Z")
	}
	if _, err := parseStrictUTCRFC3339(" 2026-12-19T12:00:00Z"); err == nil {
		t.Fatal("expected error for leading whitespace in timestamp")
	}
	errGuard := NewProbeGuard(func(_ context.Context, _ string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "lookup failed", Name: "err.invalid"}
	})
	if err := errGuard.CheckHost(context.Background(), "err.invalid"); err == nil {
		t.Fatal("expected CheckHost to return lookup error")
	}
}

func TestHandlerAuthMethodsAndStrictJSON(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "backup-test-token"})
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
			token:      "backup-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "healthz ok",
			method:     http.MethodGet,
			path:       "/healthz",
			token:      "backup-test-token",
			wantStatus: http.StatusOK,
		},
		{
			name:       "manifest wrong method",
			method:     http.MethodPost,
			path:       "/manifest",
			token:      "backup-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "healthz wrong method",
			method:     http.MethodPost,
			path:       "/healthz",
			token:      "backup-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "schedule-due wrong method",
			method:     http.MethodGet,
			path:       "/v1/schedule-due",
			token:      "backup-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "pbs-status wrong method",
			method:     http.MethodGet,
			path:       "/v1/pbs-status",
			token:      "backup-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "archive-seal wrong method",
			method:     http.MethodGet,
			path:       "/v1/archive-seal",
			token:      "backup-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "archive-verify wrong method",
			method:     http.MethodGet,
			path:       "/v1/archive-verify",
			token:      "backup-test-token",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "pbs-status unknown field rejected without echoing secret",
			method:     http.MethodPost,
			path:       "/v1/pbs-status",
			token:      "backup-test-token",
			body:       `{"extra_secret":"pbs-secret-leak-check"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "pbs-secret-leak-check",
		},
		{
			name:       "schedule-due trailing json rejected",
			method:     http.MethodPost,
			path:       "/v1/schedule-due",
			token:      "backup-test-token",
			body:       `{"now":"2026-12-19T12:00:00Z","policies":[]} {"extra":1}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "schedule-due over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/schedule-due",
			token:      "backup-test-token",
			body:       strings.Repeat(" ", MaxControlRequestBytes+64) + `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "pbs-status over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/pbs-status",
			token:      "backup-test-token",
			body:       strings.Repeat(" ", MaxControlRequestBytes+64) + `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "archive-seal over 8 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/archive-seal",
			token:      "backup-test-token",
			body:       strings.Repeat(" ", MaxArchiveRequestBytes+64) + `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "archive-verify over 8 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/archive-verify",
			token:      "backup-test-token",
			body:       strings.Repeat(" ", MaxArchiveRequestBytes+64) + `{}`,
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
