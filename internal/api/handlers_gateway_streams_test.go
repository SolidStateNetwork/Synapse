package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func setupStreamUsers(t *testing.T, h *apiTestHarness) (*http.Cookie, string, *http.Cookie, string) {
	t.Helper()
	token, needed, err := h.auth.EnsureSetupToken(context.Background())
	if err != nil || !needed {
		t.Fatalf("EnsureSetupToken: needed=%v err=%v", needed, err)
	}
	setupRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": token, "username": "admin", "password": "StrongAdminPass!2026",
	}, nil, nil)
	if setupRec.Code != http.StatusCreated && setupRec.Code != http.StatusOK {
		t.Fatalf("admin setup: %d %s", setupRec.Code, setupRec.Body.String())
	}
	adminC := extractSessionCookie(t, setupRec)
	adminCSRF, _ := decodeMap(t, setupRec)["csrf_token"].(string)

	opCreate := h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{
		"username": "operator", "password": "StrongOperatorPass!2026", "role": auth.RoleOperator,
	}, adminC, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if opCreate.Code != http.StatusCreated {
		t.Fatalf("create operator: %d %s", opCreate.Code, opCreate.Body.String())
	}
	opLogin := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "operator", "password": "StrongOperatorPass!2026",
	}, nil, nil)
	if opLogin.Code != http.StatusOK {
		t.Fatalf("operator login: %d %s", opLogin.Code, opLogin.Body.String())
	}
	opC := extractSessionCookie(t, opLogin)
	opCSRF, _ := decodeMap(t, opLogin)["csrf_token"].(string)
	return adminC, adminCSRF, opC, opCSRF
}

func TestGatewayStreams_AuthRBACCSRFAndMethods(t *testing.T) {
	const internalTok = "internal-stream-token-0123456789abcdef"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(projects.InternalTokenHeader) != internalTok {
			http.Error(w, "missing internal token", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v1/pty/stream" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			_, _ = io.WriteString(w, ": connected\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	h := newAPITestHarness(t)
	h.server.deps.Config.GatewayStreams = NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{
		BaseURL: upstream.URL, TokenGetter: func() (string, error) { return internalTok, nil },
	})
	adminC, adminCSRF, opC, opCSRF := setupStreamUsers(t, h)
	admH, opH := map[string]string{auth.CSRFHeaderName: adminCSRF}, map[string]string{auth.CSRFHeaderName: opCSRF}

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/pty/stream?node_id=n1"},
		{http.MethodPost, "/api/v2/pty/stream?node_id=n1"},
		{http.MethodGet, "/api/v2/preview/proj1/n1/8080/index.html"},
		{http.MethodPost, "/api/v2/preview/proj1/n1/8080/api"},
	} {
		if rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
	for _, hdrs := range []map[string]string{
		{"Authorization": "Bearer syn_mcp_" + strings.Repeat("a", 32)},
		{"Authorization": "Bearer\tsyn_mcp_" + strings.Repeat("a", 32)},
		{"Authorization": "Basic dXNlcjpwYXNz"},
		{"X-Synapse-MCP-Key": "syn_mcp_" + strings.Repeat("b", 32)},
	} {
		for _, path := range []string{"/api/v2/pty/stream?node_id=n1", "/api/v2/preview/proj1/n1/8080/"} {
			if rec := h.doJSON(t, http.MethodGet, path, nil, nil, hdrs); rec.Code != http.StatusUnauthorized {
				t.Fatalf("mcp no cookie %s = %d, want 401", path, rec.Code)
			}
			if rec := h.doJSON(t, http.MethodGet, path, nil, adminC, hdrs); rec.Code != http.StatusUnauthorized {
				t.Fatalf("mcp with cookie %s = %d, want 401", path, rec.Code)
			}
		}
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/pty/stream?node_id=n1", nil, opC, nil); rec.Code != http.StatusOK {
		t.Fatalf("op GET pty/stream = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/", nil, opC, nil); rec.Code != http.StatusOK {
		t.Fatalf("op GET preview = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodHead, "/api/v2/preview/proj1/n1/8080/", nil, opC, nil); rec.Code != http.StatusOK {
		t.Fatalf("op HEAD preview = %d", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=n1", `{"type":"input","data":[97]}`, opC, opH); rec.Code != http.StatusForbidden {
		t.Fatalf("op POST pty/stream = %d, want 403", rec.Code)
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if rec := h.doJSON(t, m, "/api/v2/preview/proj1/n1/8080/item", `{"a":1}`, opC, opH); rec.Code != http.StatusForbidden {
			t.Fatalf("op %s preview = %d, want 403", m, rec.Code)
		}
		if rec := h.doJSON(t, m, "/api/v2/preview/proj1/n1/8080/item", `{"a":1}`, adminC, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("admin no CSRF %s preview = %d, want 403", m, rec.Code)
		}
		if rec := h.doJSON(t, m, "/api/v2/preview/proj1/n1/8080/item", `{"a":1}`, adminC, admH); rec.Code != http.StatusOK {
			t.Fatalf("admin %s preview = %d %s", m, rec.Code, rec.Body.String())
		}
	}
	for _, hdrs := range []map[string]string{nil, {auth.CSRFHeaderName: "bad"}, {auth.CSRFHeaderName: adminCSRF, "Origin": "https://evil.example"}} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=n1", `{"type":"input","data":[97]}`, adminC, hdrs); rec.Code != http.StatusForbidden {
			t.Fatalf("admin bad CSRF/origin POST pty = %d, want 403", rec.Code)
		}
	}
	// Unsupported methods return 405 for authenticated callers even WITHOUT CSRF, and 401 when unauthenticated.
	for _, m := range []string{http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := h.doJSON(t, m, "/api/v2/pty/stream?node_id=n1", nil, opC, nil)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, POST" {
			t.Fatalf("pty %s = %d Allow=%q, want 405 GET, POST", m, rec.Code, rec.Header().Get("Allow"))
		}
	}
	recPatch := h.doJSON(t, http.MethodPatch, "/api/v2/preview/proj1/n1/8080/x", `{}`, opC, nil)
	if recPatch.Code != http.StatusMethodNotAllowed || recPatch.Header().Get("Allow") != "GET, HEAD, POST, PUT, DELETE" {
		t.Fatalf("preview PATCH = %d Allow=%q, want 405", recPatch.Code, recPatch.Header().Get("Allow"))
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/pty/stream?node_id=n1", nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PATCH pty = %d, want 401", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPatch, "/api/v2/preview/proj1/n1/8080/x", nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PATCH preview = %d, want 401", rec.Code)
	}
}

func TestGatewayStreams_PreviewValidationAndSandboxIsolation(t *testing.T) {
	const internalTok = "internal-preview-token-0123456789abcdef"
	var trapHits atomic.Int32
	trapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		trapHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer trapSrv.Close()

	var mu sync.Mutex
	var gotHdr http.Header
	var gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotHdr, gotPath, gotQuery = r.Header.Clone(), r.URL.Path, r.URL.RawQuery
		mu.Unlock()
		switch r.URL.Path {
		case "/preview/proj1/n1/8080/redirect":
			http.Redirect(w, r, trapSrv.URL+"/stolen", http.StatusFound)
		case "/preview/proj1/n1/8080/bad502":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "<html>127.0.0.1:8082 /var/lib/synapse "+internalTok+"</html>")
		case "/preview/proj1/n1/8080/down503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, internalTok)
		default:
			w.Header().Set("Set-Cookie", "session=steal; Path=/")
			w.Header().Set("Set-Cookie2", "s2=steal")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Expose-Headers", "X-Secret")
			w.Header().Set("X-Synapse-Internal-Leak", "nope")
			w.Header().Set("Content-Security-Policy", "default-src * 'unsafe-inline'")
			w.Header().Set("Content-Security-Policy-Report-Only", "default-src *")
			w.Header().Set("Clear-Site-Data", `"cookies", "storage"`)
			w.Header().Set("WWW-Authenticate", `Basic realm="phish"`)
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
			w.Header().Set("Referrer-Policy", "unsafe-url")
			w.Header().Set("Permissions-Policy", "camera=*")
			w.Header().Set("Connection", "X-Hop-Drop")
			w.Header().Set("X-Hop-Drop", "secret")
			w.Header().Set("Vary", "Accept-Encoding")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<h1>preview-ok</h1>")
		}
	}))
	defer upstream.Close()

	h := newAPITestHarness(t)
	h.server.deps.Config.GatewayStreams = NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{
		BaseURL: upstream.URL, TokenGetter: func() (string, error) { return internalTok, nil },
	})
	adminC, adminCSRF, _, _ := setupStreamUsers(t, h)
	admH := map[string]string{auth.CSRFHeaderName: adminCSRF}

	badPaths := []string{
		"/api/v2/preview", "/api/v2/preview/", "/api/v2/preview/proj1/n1",
		"/api/v2/preview/-bad/n1/8080/", "/api/v2/preview/a..b/n1/8080/",
		"/api/v2/preview/proj1/-bad/8080/", "/api/v2/preview/proj1/n..1/8080/",
		"/api/v2/preview/proj1/n1/0/", "/api/v2/preview/proj1/n1/65536/",
		"/api/v2/preview/proj1/n1/-1/", "/api/v2/preview/proj1/n1/abc/",
		"/api/v2/preview/proj1/n1/080/", "/api/v2/preview/proj1/n1/+80/",
		"/api/v2/preview/proj1/n1/8080/../secret", "/api/v2/preview/proj1/n1/8080/a..b/c",
		"/api/v2/preview/proj1/n1/8080/a%2e%2e/b", "/api/v2/preview/proj1/n1/8080/a%2E%2e/b",
		"/api/v2/preview/proj1/n1/8080/a%5cb", "/api/v2/preview/proj1/n1/8080/a%2fb",
		"/api/v2/preview/proj1/n1/8080/a%00b", "/api/v2/preview/proj1/n1/8080/ok?x=%00",
		"/api/v2/preview/proj1/n1/8080/ok?x=%0a", "/api/v2/preview/proj1/n1/8080/ok?bad=%ZZ",
	}
	for _, p := range badPaths {
		t.Run("bad_"+p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090"+p, nil)
			req.AddCookie(adminC)
			rec := httptest.NewRecorder()
			h.server.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("GET %s = %d (%s), want 400", p, rec.Code, rec.Body.String())
			}
		})
	}
	// Raw backslash and decoded %3f/? delimiter escaping.
	bsReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/api/v2/preview/proj1/n1/8080/ok", nil)
	bsReq.URL.RawPath = "/api/v2/preview/proj1/n1/8080/a\\b"
	bsReq.AddCookie(adminC)
	bsRec := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(bsRec, bsReq)
	if bsRec.Code != http.StatusBadRequest {
		t.Fatalf("raw backslash = %d, want 400", bsRec.Code)
	}
	if escRec := h.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/file%3Fname", nil, adminC, nil); escRec.Code != http.StatusOK {
		t.Fatalf("escaped segment = %d", escRec.Code)
	} else {
		mu.Lock()
		if gotQuery != "" {
			t.Fatalf("decoded %%3f injected upstream query: %q", gotQuery)
		}
		mu.Unlock()
	}

	rec := h.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/app/index.html?tab=1", nil, adminC, map[string]string{
		"Proxy-Authorization": "Basic secret", "X-CSRF-Token": adminCSRF,
		"X-Synapse-Internal-Token": "spoof", "X-Synapse-FD-User": "spoof", "X-Synapse-Custom": "spoof",
	})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != PreviewSandboxCSP {
		t.Fatalf("preview GET = %d CSP=%q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
	for _, stripped := range []string{
		"Set-Cookie", "Set-Cookie2", "Access-Control-Allow-Origin", "Access-Control-Allow-Credentials",
		"Access-Control-Expose-Headers", "X-Synapse-Internal-Leak", "Content-Security-Policy-Report-Only",
		"Clear-Site-Data", "WWW-Authenticate", "Strict-Transport-Security", "X-Hop-Drop",
	} {
		if v := rec.Header().Get(stripped); v != "" {
			t.Fatalf("upstream header %s leaked: %q", stripped, v)
		}
	}
	if rp := rec.Header().Values("Referrer-Policy"); len(rp) != 1 || rp[0] != "strict-origin-when-cross-origin" {
		t.Fatalf("Referrer-Policy mutated: %v", rp)
	}
	if pp := rec.Header().Values("Permissions-Policy"); len(pp) != 1 || pp[0] != "camera=(), microphone=(), geolocation=()" {
		t.Fatalf("Permissions-Policy mutated: %v", pp)
	}
	if rec.Header().Get("Vary") != "Accept-Encoding" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected security/allowed headers: %v", rec.Header())
	}
	mu.Lock()
	if gotPath != "/preview/proj1/n1/8080/app/index.html" || gotQuery != "tab=1" || gotHdr.Get(projects.InternalTokenHeader) != internalTok {
		t.Fatalf("unexpected upstream request: path=%q query=%q hdr=%v", gotPath, gotQuery, gotHdr)
	}
	for _, f := range []string{"Cookie", "Authorization", "Proxy-Authorization", "X-CSRF-Token", "X-Synapse-FD-User", "X-Synapse-Custom"} {
		if v := gotHdr.Get(f); v != "" {
			t.Fatalf("caller header %s leaked upstream: %q", f, v)
		}
	}
	mu.Unlock()

	if r := h.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/redirect", nil, adminC, nil); r.Code != http.StatusBadGateway || trapHits.Load() != 0 {
		t.Fatalf("redirect leaked: code=%d trapHits=%d", r.Code, trapHits.Load())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/bad502", nil, adminC, nil); r.Code != http.StatusBadGateway ||
		strings.Contains(r.Body.String(), internalTok) || strings.Contains(r.Body.String(), "127.0.0.1") || !strings.Contains(r.Body.String(), `"live preview unavailable"`) {
		t.Fatalf("bad502 sanitization failed: %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/down503", nil, adminC, nil); r.Code != http.StatusServiceUnavailable ||
		strings.Contains(r.Body.String(), internalTok) || !strings.Contains(r.Body.String(), `"live preview unavailable"`) {
		t.Fatalf("down503 sanitization failed: %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/preview/proj1/n1/8080/upload", strings.Repeat("x", maxJSONBytes+64), adminC, admH); r.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized preview POST = %d, want 413", r.Code)
	}
}

func TestGatewayStreams_DisabledUnreachableSSEAndSecretFreeAudit(t *testing.T) {
	const internalTok = "internal-pty-token-0123456789abcdef12"
	hDisabled := newAPITestHarness(t)
	adminCD, adminCSRFD, _, _ := setupStreamUsers(t, hDisabled)
	admHD := map[string]string{auth.CSRFHeaderName: adminCSRFD}
	for _, p := range []*HTTPGatewayStreamProxy{
		nil,
		NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{BaseURL: ""}),
		NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{BaseURL: "off"}),
		NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{BaseURL: "none"}),
		NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{BaseURL: "ftp://127.0.0.1:8082"}),
		NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{BaseURL: "http://user:pass@127.0.0.1:8082"}),
		NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{BaseURL: "http://127.0.0.1:8082", TokenGetter: func() (string, error) { return "", errors.New("missing") }}),
	} {
		hDisabled.server.deps.Config.GatewayStreams, hDisabled.server.deps.GatewayStreams = p, p
		if r := hDisabled.doJSON(t, http.MethodGet, "/api/v2/pty/stream?node_id=n1", nil, adminCD, nil); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), `"gateway stream unavailable"`) {
			t.Fatalf("disabled GET pty = %d %s", r.Code, r.Body.String())
		}
		if r := hDisabled.doJSON(t, http.MethodGet, "/api/v2/preview/proj1/n1/8080/", nil, adminCD, nil); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), `"live preview unavailable"`) {
			t.Fatalf("disabled GET preview = %d %s", r.Code, r.Body.String())
		}
		if r := hDisabled.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=n1", `{"type":"input","data":[97]}`, adminCD, admHD); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), `"gateway stream unavailable"`) {
			t.Fatalf("disabled POST pty = %d %s", r.Code, r.Body.String())
		}
	}

	var mu sync.Mutex
	var gotBody []byte
	var gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/pty/stream" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			f := w.(http.Flusher)
			_, _ = io.WriteString(w, ": connected\n\n")
			f.Flush()
			_, _ = io.WriteString(w, "data: {\"session_id\":\"s1\",\"data\":\"chunk-1\"}\n\n")
			f.Flush()
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody, gotQuery = b, r.URL.RawQuery
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	h := newAPITestHarness(t)
	h.server.deps.Config.GatewayStreams = NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{
		BaseURL: upstream.URL, TokenGetter: func() (string, error) { return internalTok, nil },
	})
	adminC, adminCSRF, _, _ := setupStreamUsers(t, h)
	admH := map[string]string{auth.CSRFHeaderName: adminCSRF}

	for _, q := range []string{"", "node_id=a..b", "node_id=n1&project_id=p..1", "node_id=n1&session_id=a/b", "node_id=n1&node_id=n2", "node_id=n1&bad=%ZZ"} {
		if rec := h.doJSON(t, http.MethodGet, "/api/v2/pty/stream?"+q, nil, adminC, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad pty query %q = %d, want 400", q, rec.Code)
		}
	}
	for _, body := range []string{"", "{", `{"unknown":1}`, `{"type":"input"}{}`, `{"session_id":"bad/id","type":"input"}`, `{"session_id":"a..b","type":"input"}`} {
		if rec := h.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=n1", body, adminC, admH); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad pty body %q = %d, want 400", body, rec.Code)
		}
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=n1&session_id=sess-a", `{"session_id":"sess-b","type":"input"}`, adminC, admH); rec.Code != http.StatusBadRequest {
		t.Fatalf("session mismatch = %d, want 400", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=n1&session_id=s1", `{"session_id":"s1","type":"input","data":"`+strings.Repeat("Z", MaxGatewayPtyInputBodyBytes+64)+`"}`, adminC, admH); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized pty input = %d, want 413", rec.Code)
	}

	sseInner := &streamDeadlineSpy{ResponseWriter: httptest.NewRecorder()}
	sseWrap := &unwrapOnlyWriter{ResponseWriter: sseInner}
	sseReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/api/v2/pty/stream?node_id=n1&project_id=proj-1", nil)
	sseReq.AddCookie(adminC)
	h.server.Handler().ServeHTTP(sseWrap, sseReq)
	if !sseInner.called || !sseInner.deadline.IsZero() || sseInner.flushed == 0 {
		t.Fatalf("expected SSE write deadline cleared & flushed via Unwrap, called=%v deadline=%v flushed=%d", sseInner.called, sseInner.deadline, sseInner.flushed)
	}
	sc := bufio.NewScanner(bytes.NewReader(sseInner.ResponseWriter.(*httptest.ResponseRecorder).Body.Bytes()))
	var lines []string
	for sc.Scan() {
		if ln := sc.Text(); ln != "" {
			lines = append(lines, ln)
		}
	}
	if len(lines) != 2 || lines[0] != ": connected" || lines[1] != `data: {"session_id":"s1","data":"chunk-1"}` {
		t.Fatalf("unexpected SSE lines: %#v", lines)
	}

	// Whitespace-padded body session_id trimmed & adopted when query omits it; secret keystrokes never audited.
	secretKeystroke := []byte("mysql -pSuperSecretKeystroke42!\n")
	payload, _ := json.Marshal(tunnelv1.PtyLiveFrame{SessionID: " sess-body ", Type: "input", Data: secretKeystroke})
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/pty/stream?node_id=node-1&project_id=proj-1", string(payload), adminC, admH); rec.Code != http.StatusOK {
		t.Fatalf("POST pty input = %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	if !strings.Contains(gotQuery, "session_id=sess-body") || !bytes.Contains(gotBody, []byte(`"session_id":"sess-body"`)) {
		t.Fatalf("expected trimmed body session_id forwarded: query=%q body=%s", gotQuery, string(gotBody))
	}
	mu.Unlock()
	if rep, err := h.audit.Verify(context.Background()); err != nil || !rep.Valid {
		t.Fatalf("audit verify failed: %+v err=%v", rep, err)
	}
	entries, err := h.audit.List(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	found, secretB64 := false, base64.StdEncoding.EncodeToString(secretKeystroke)
	for _, e := range entries {
		if strings.Contains(e.Summary, "SuperSecretKeystroke42") || strings.Contains(e.DetailsJSON, "SuperSecretKeystroke42") || strings.Contains(e.DetailsJSON, secretB64) {
			t.Fatalf("audit leaked raw PTY keystroke: %+v", e)
		}
		if e.Action == "pty.stream.input" {
			found = true
			if e.Details["project_id"] != "proj-1" || e.Details["session_id"] != "sess-body" || int(e.Details["data_bytes"].(float64)) != len(secretKeystroke) {
				t.Fatalf("unexpected pty.stream.input details: %+v", e.Details)
			}
		}
	}
	if !found {
		t.Fatal("expected pty.stream.input audit entry")
	}

	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()
	h.server.deps.Config.GatewayStreams = NewHTTPGatewayStreamProxy(HTTPGatewayStreamProxyConfig{
		BaseURL: closedURL, TokenGetter: func() (string, error) { return internalTok, nil },
	})
	if r := h.doJSON(t, http.MethodGet, "/api/v2/pty/stream?node_id=n1", nil, adminC, nil); r.Code != http.StatusBadGateway ||
		!strings.Contains(r.Body.String(), `"gateway stream unavailable"`) || strings.Contains(r.Body.String(), "127.0.0.1") {
		t.Fatalf("closed upstream GET pty = %d %s", r.Code, r.Body.String())
	}
}

type unwrapOnlyWriter struct {
	http.ResponseWriter
}

func (u *unwrapOnlyWriter) Unwrap() http.ResponseWriter { return u.ResponseWriter }

type streamDeadlineSpy struct {
	http.ResponseWriter
	called   bool
	flushed  int
	deadline time.Time
}

func (d *streamDeadlineSpy) SetWriteDeadline(t time.Time) error {
	d.called, d.deadline = true, t
	return nil
}

func (d *streamDeadlineSpy) Flush() {
	d.flushed++
	if f, ok := d.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
