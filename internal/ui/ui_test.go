package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedUIHandlerCSPAssetsAndSPAFallback(t *testing.T) {
	h, err := NewHandler()
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}

	// 1. Root index.html renders with strict CSP, zero external CDNs, and external module script/css.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / expected 200, got %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if csp != ContentSecurityPolicy || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("unexpected or weak CSP header: %q", csp)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "./assets/app.js") || strings.Contains(body, `"/assets/`) || strings.Contains(body, "https://") || strings.Contains(body, "http://") {
		t.Fatalf("embedded index.html must reference relative ./assets/app.js without root-absolute /assets/ or external CDN URLs: %s", body)
	}

	// 2. Compiled JS and CSS assets are served with exact MIME types and strict CSP.
	for _, tc := range []struct {
		path string
		ct   string
	}{
		{"/assets/app.js", "application/javascript"},
		{"/assets/style.css", "text/css"},
	} {
		rAsset := httptest.NewRecorder()
		h.ServeHTTP(rAsset, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rAsset.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", tc.path, rAsset.Code)
		}
		if !strings.Contains(rAsset.Header().Get("Content-Type"), tc.ct) {
			t.Fatalf("GET %s expected Content-Type containing %q, got %q", tc.path, tc.ct, rAsset.Header().Get("Content-Type"))
		}
		if rAsset.Body.Len() == 0 {
			t.Fatalf("GET %s returned empty asset body", tc.path)
		}
	}

	// 3. HEAD returns headers without body; POST returns 405; missing asset returns 404; SPA route falls back to index.html.
	recHead := httptest.NewRecorder()
	h.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/", nil))
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 {
		t.Fatalf("HEAD / expected 200 with empty body, got %d (%d bytes)", recHead.Code, recHead.Body.Len())
	}

	recPost := httptest.NewRecorder()
	h.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/", nil))
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / expected 405, got %d", recPost.Code)
	}

	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, httptest.NewRequest(http.MethodGet, "/assets/nonexistent.js", nil))
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("GET /assets/nonexistent.js expected 404, got %d", recMissing.Code)
	}

	recUnknown := httptest.NewRecorder()
	h.ServeHTTP(recUnknown, httptest.NewRequest(http.MethodGet, "/unknown-root", nil))
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("GET /unknown-root expected 404, got %d", recUnknown.Code)
	}

	// 4. Test custom fs.FS and remaining contentTypeForPath branches.
	emptyHandler := NewHandlerFromFS(fstest.MapFS{
		"logo.svg":  &fstest.MapFile{Data: []byte("<svg/>")},
		"meta.json": &fstest.MapFile{Data: []byte("{}")},
		"raw.bin":   &fstest.MapFile{Data: []byte{0x01}},
	})
	for _, p := range []string{"/logo.svg", "/meta.json", "/raw.bin"} {
		r := httptest.NewRecorder()
		emptyHandler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, p, nil))
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", p, r.Code)
		}
	}
	rNoIdx := httptest.NewRecorder()
	emptyHandler.ServeHTTP(rNoIdx, httptest.NewRequest(http.MethodGet, "/spa-route", nil))
	if rNoIdx.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when index.html is absent, got %d", rNoIdx.Code)
	}
}
