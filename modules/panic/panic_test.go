package panicmod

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

	if ModuleName != "panic" {
		t.Fatalf("ModuleName = %q, want panic", ModuleName)
	}
	if ModuleVersion != "0.1.0" {
		t.Fatalf("ModuleVersion = %q, want 0.1.0", ModuleVersion)
	}
	if MaxRequestBytes != 1<<20 {
		t.Fatalf("MaxRequestBytes = %d, want 1048576", MaxRequestBytes)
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
	if len(manifest.UIEntries) != 1 || manifest.UIEntries[0].Route != "/modules/panic" {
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

	fixedNow := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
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

	const tok = "panic-module-test-token"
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
			name:       "verify-totp wrong method",
			method:     http.MethodGet,
			path:       "/v1/verify-totp",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "evaluate-transition wrong method",
			method:     http.MethodGet,
			path:       "/v1/evaluate-transition",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "seal-breakglass-bundle wrong method",
			method:     http.MethodGet,
			path:       "/v1/seal-breakglass-bundle",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "verify-breakglass-drill wrong method",
			method:     http.MethodGet,
			path:       "/v1/verify-breakglass-drill",
			token:      tok,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
		},
		{
			name:       "unknown field rejected without secret echo",
			method:     http.MethodPost,
			path:       "/v1/verify-totp",
			token:      tok,
			body:       `{"secret_base32":"GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ","unknown_secret":"super-secret-leak"}`,
			wantStatus: http.StatusBadRequest,
			forbidLeak: "super-secret-leak",
		},
		{
			name:       "trailing json rejected",
			method:     http.MethodPost,
			path:       "/v1/evaluate-transition",
			token:      tok,
			body:       `{"target_level":"DEFCON_5","reason":"test","actor":"ops"} {"extra":true}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "verify-totp over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/verify-totp",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "evaluate-transition over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/evaluate-transition",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "seal-breakglass-bundle over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/seal-breakglass-bundle",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "verify-breakglass-drill over 1 MiB rejected",
			method:     http.MethodPost,
			path:       "/v1/verify-breakglass-drill",
			token:      tok,
			body:       strings.Repeat(" ", MaxRequestBytes+64) + `{}`,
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

func TestSharedValidationHelpers(t *testing.T) {
	t.Parallel()

	if !isValidSlugID("node-alpha_1.prod") {
		t.Fatal("expected valid slug ID")
	}
	for _, bad := range []string{"", "..", "node..1", "-lead", "bad/id", "bad space"} {
		if isValidSlugID(bad) {
			t.Fatalf("expected invalid slug ID for %q", bad)
		}
	}
	if _, err := parseStrictUTCRFC3339("2026-12-20T12:00:00+01:00"); err == nil {
		t.Fatal("expected error for non-Z timestamp")
	}
	if _, err := parseStrictUTCRFC3339(" 2026-12-20T12:00:00Z"); err == nil {
		t.Fatal("expected error for padded timestamp")
	}
	if _, err := parseStrictUTCRFC3339("invalidZ"); err == nil {
		t.Fatal("expected error for invalid timestamp")
	}
	if _, err := decodeStrictBase64Exact("", 32); err == nil {
		t.Fatal("expected error for empty base64")
	}
	if _, err := decodeStrictBase64Exact("YWJj", 32); err == nil {
		t.Fatal("expected error for short base64")
	}
	if _, err := decodeSHA256Hex("abc"); err == nil {
		t.Fatal("expected error for short sha256 hex")
	}
	if _, err := decodeSHA256Hex(strings.Repeat("z", 64)); err == nil {
		t.Fatal("expected error for non-hex sha256")
	}
	if _, err := decodeSHA256Hex(strings.Repeat("A", 64)); err == nil {
		t.Fatal("expected error for uppercase sha256 hex")
	}
	if _, err := decodeTOTPSecret("   \t  "); err == nil {
		t.Fatal("expected error for whitespace-only TOTP secret")
	}
	if now, err := resolveNowWithClock("", nil); err != nil || now.IsZero() {
		t.Fatalf("resolveNowWithClock(empty, nil) = (%v, %v)", now, err)
	}
}
