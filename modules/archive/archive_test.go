package archive

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func fixedClock() time.Time {
	return time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
}

func newTestEngine(t *testing.T, token string) *Engine {
	t.Helper()
	eng, err := New(Config{
		ModuleToken: token,
		Clock:       fixedClock,
	})
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	return eng
}

func doJSONReq(t *testing.T, h http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		switch v := body.(type) {
		case string:
			buf.WriteString(v)
		case []byte:
			buf.Write(v)
		default:
			if err := json.NewEncoder(&buf).Encode(v); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set(modulecontract.ModuleTokenHeader, token)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func assertNoStore(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want %q", got, "no-store")
	}
}

func assertErrorClass(t *testing.T, rr *httptest.ResponseRecorder, wantStatus int, wantClass string) {
	t.Helper()
	assertNoStore(t, rr)
	if rr.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body = %s", rr.Code, wantStatus, rr.Body.String())
	}
	var resp struct {
		OK         bool   `json:"ok"`
		Error      string `json:"error"`
		ErrorClass string `json:"error_class"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error body: %v (%s)", err, rr.Body.String())
	}
	if resp.OK {
		t.Fatalf("expected ok=false, got body %s", rr.Body.String())
	}
	if wantClass != "" && resp.ErrorClass != wantClass {
		t.Fatalf("error_class = %q, want %q; body = %s", resp.ErrorClass, wantClass, rr.Body.String())
	}
}

func TestNewAndManifest(t *testing.T) {
	t.Parallel()
	if _, err := New(Config{Version: "0.1.0\nbad"}); err == nil {
		t.Fatal("expected error for control char in version")
	}
	eng := newTestEngine(t, "")
	m := eng.Manifest()
	if m.Name != ModuleName || m.Version != ModuleVersion || m.ContractVersion != modulecontract.ContractV1 {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if len(m.Rights) != 0 {
		t.Fatalf("expected zero rights, got %v", m.Rights)
	}
	if len(m.UIEntries) != 1 {
		t.Fatalf("expected 1 UIEntry, got %+v", m.UIEntries)
	}
	ue := m.UIEntries[0]
	if ue.ID != "archive" || ue.Title != "Archive" || ue.Route != "/modules/archive" || ue.Category != "compliance" {
		t.Fatalf("unexpected UIEntry: %+v", ue)
	}
}

func TestHTTPCommonContract(t *testing.T) {
	t.Parallel()
	const tok = "archive-test-token"
	h := newTestEngine(t, tok).Handler()

	// 401 when token missing or wrong.
	for _, tc := range []struct {
		name string
		tok  string
	}{
		{"missing token", ""},
		{"wrong token", "wrong-token"},
	} {
		rr := doJSONReq(t, h, http.MethodGet, "/healthz", tc.tok, nil)
		assertNoStore(t, rr)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", tc.name, rr.Code)
		}
	}

	// GET /manifest and /healthz succeed with valid token.
	rr := doJSONReq(t, h, http.MethodGet, "/manifest", tok, nil)
	assertNoStore(t, rr)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /manifest status = %d", rr.Code)
	}
	rr = doJSONReq(t, h, http.MethodGet, "/healthz", tok, nil)
	assertNoStore(t, rr)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d", rr.Code)
	}

	// 404 on unknown paths including /v1/events.
	for _, p := range []string{"/unknown", "/v1/events", "/v1/does-not-exist"} {
		rr = doJSONReq(t, h, http.MethodPost, p, tok, `{}`)
		assertNoStore(t, rr)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("%s: status = %d, want 404", p, rr.Code)
		}
	}

	// 405 with Allow header.
	for _, tc := range []struct {
		method string
		path   string
		allow  string
	}{
		{http.MethodPost, "/manifest", http.MethodGet},
		{http.MethodPost, "/healthz", http.MethodGet},
		{http.MethodGet, "/v1/compact-rollup", http.MethodPost},
		{http.MethodGet, "/v1/seal-audit-snapshot", http.MethodPost},
		{http.MethodGet, "/v1/verify-audit-snapshot", http.MethodPost},
		{http.MethodGet, "/v1/render-compliance-report", http.MethodPost},
	} {
		rr = doJSONReq(t, h, tc.method, tc.path, tok, nil)
		assertNoStore(t, rr)
		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s: status = %d, want 405", tc.method, tc.path, rr.Code)
		}
		if got := rr.Header().Get("Allow"); got != tc.allow {
			t.Fatalf("%s %s: Allow = %q, want %q", tc.method, tc.path, got, tc.allow)
		}
	}

	// 413 over 1 MiB.
	oversized := `{"pad":"` + strings.Repeat("a", MaxRequestBytes+64) + `"}`
	rr = doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", tok, oversized)
	assertNoStore(t, rr)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", rr.Code)
	}

	// 400 unknown fields and trailing tokens.
	rr = doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", tok, `{"project_id":"p","unknown":1}`)
	assertNoStore(t, rr)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", rr.Code)
	}
	rr = doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", tok, `{"project_id":"p"}{"extra":true}`)
	assertNoStore(t, rr)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("trailing token status = %d, want 400", rr.Code)
	}
	// Trailing oversized bytes after a valid JSON object must return 413.
	trailingBig := `{}` + strings.Repeat(" ", MaxRequestBytes+32)
	rr = doJSONReq(t, h, http.MethodPost, "/v1/compact-rollup", tok, trailingBig)
	assertNoStore(t, rr)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("trailing oversized status = %d, want 413", rr.Code)
	}
}

func TestSlugAndHashHelpers(t *testing.T) {
	t.Parallel()
	if !isValidSlugID("proj-01.alpha_v1") {
		t.Fatal("expected valid slug")
	}
	for _, bad := range []string{"", "-bad", "a..b", "a/b", "a b", strings.Repeat("a", 65)} {
		if isValidSlugID(bad) {
			t.Fatalf("expected invalid slug for %q", bad)
		}
	}
	if !isLowerHex64(strings.Repeat("0a", 32)) {
		t.Fatal("expected valid lowercase 64-hex")
	}
	for _, bad := range []string{"", strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("g", 64)} {
		if isLowerHex64(bad) {
			t.Fatalf("expected invalid lower hex64 for %q", bad)
		}
	}
	if got := canonicalSHA256(make(chan int)); got != "" {
		t.Fatalf("expected empty digest for unmarshalable input, got %q", got)
	}
	if !hasControlOrInvalidUTF8(string([]byte{0xff, 0xfe})) {
		t.Fatal("expected invalid UTF-8 to be detected")
	}
	if !hasControlOrInvalidUTF8("a\x85b") {
		t.Fatal("expected C1 control char to be detected")
	}
}
