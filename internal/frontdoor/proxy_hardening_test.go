package frontdoor

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDefaultTransportDisablesProxyAndHonorsInjectedTransport(t *testing.T) {
	tr := newDefaultTransport()
	if tr.Proxy != nil {
		t.Fatal("newDefaultTransport().Proxy must be nil to prevent HTTP_PROXY leakage")
	}

	var proxyHits atomic.Int32
	spyProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(spyProxy.Close)
	t.Setenv("HTTP_PROXY", spyProxy.URL)
	t.Setenv("http_proxy", spyProxy.URL)

	h := newTestHarness(t, false)
	fd, err := New(Config{
		CoreHandler:      h.coreSrv.Handler(),
		Auth:             h.authSvc,
		DataDir:          h.dataDir,
		GatewayEnrollURL: "http://enroll-upstream.invalid:8081",
	})
	if err != nil {
		t.Fatalf("frontdoor.New: %v", err)
	}
	rec := httptest.NewRecorder()
	fd.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unreachable enroll upstream expected 502, got %d", rec.Code)
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("spy HTTP_PROXY received %d request(s); expected 0", proxyHits.Load())
	}

	var customHits atomic.Int32
	fdInjected, err := New(Config{
		CoreHandler:      h.coreSrv.Handler(),
		Auth:             h.authSvc,
		DataDir:          h.dataDir,
		GatewayEnrollURL: "http://enroll-upstream.invalid:8081",
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			customHits.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Request:    r,
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("frontdoor.New injected transport: %v", err)
	}
	recInj := httptest.NewRecorder()
	fdInjected.ServeHTTP(recInj, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader(`{}`)))
	if recInj.Code != http.StatusOK || customHits.Load() != 1 {
		t.Fatalf("expected injected transport hit (code=%d hits=%d)", recInj.Code, customHits.Load())
	}
}

func TestEnrollmentForwardingStripsSensitiveCallerHeaders(t *testing.T) {
	sensitiveKeys := []string{
		"Authorization",
		"Proxy-Authorization",
		"Cookie",
		"X-CSRF-Token",
		"X-Synapse-Internal-Token",
		"X-Synapse-Metrics-Token",
		"X-Synapse-FD-User",
		"X-Synapse-FD-Role",
		"X-Synapse-FD-Ts",
		"X-Synapse-FD-Sig",
		"X-Synapse-FD-Custom",
		"X-Synapse-Module-Token",
	}

	var captured http.Header
	fakeEnroll := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK:" + r.URL.Path))
	}))
	t.Cleanup(fakeEnroll.Close)

	fakeNext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(fakeNext.Close)

	for _, mode := range []struct {
		name     string
		nextURL  string
		withAuth bool
	}{
		{name: "standalone_mode", nextURL: "", withAuth: false},
		{name: "stage1_legacy_web_mode", nextURL: fakeNext.URL, withAuth: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			h := newTestHarness(t, mode.withAuth)
			fd, err := New(Config{
				CoreHandler:      h.coreSrv.Handler(),
				Auth:             h.authSvc,
				DataDir:          h.dataDir,
				LegacyWebURL:     mode.nextURL,
				GatewayEnrollURL: fakeEnroll.URL,
			})
			if err != nil {
				t.Fatalf("frontdoor.New: %v", err)
			}
			fdSrv := httptest.NewServer(fd)
			t.Cleanup(fdSrv.Close)

			for _, path := range []string{"/api/v1/bootstrap/csr", "/install.sh", "/dl/axon-linux-amd64"} {
				captured = nil
				method := http.MethodGet
				if path == "/api/v1/bootstrap/csr" {
					method = http.MethodPost
				}
				req, _ := http.NewRequest(method, fdSrv.URL+path, nil)
				req.Header.Set("Authorization", "Bearer syn_mcp_secret")
				req.Header.Set("Proxy-Authorization", "Basic cHJveHk6c2VjcmV0")
				req.Header.Set("Cookie", "__Host-synapse_session=sess1; extra_cookie=secret2")
				req.Header.Set("X-CSRF-Token", "csrf-secret")
				req.Header.Set("X-Synapse-Internal-Token", "internal-secret")
				req.Header.Set("X-Synapse-Metrics-Token", "metrics-secret")
				req.Header.Set(HeaderFDUser, "admin")
				req.Header.Set(HeaderFDRole, "admin")
				req.Header.Set(HeaderFDTs, "12345")
				req.Header.Set(HeaderFDSig, "deadbeef")
				req.Header.Set("X-Synapse-FD-Custom", "spoof")
				req.Header.Set("X-Synapse-Module-Token", "mod-secret")
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "axon-bootstrap/2.5.1")

				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("%s %s: %v", method, path, err)
				}
				_ = res.Body.Close()
				if res.StatusCode != http.StatusOK {
					t.Fatalf("%s %s: got %d, want 200", method, path, res.StatusCode)
				}
				for _, k := range sensitiveKeys {
					if v := captured.Get(k); v != "" {
						t.Fatalf("%s %s leaked sensitive header %s=%q", method, path, k, v)
					}
				}
				for k := range captured {
					lk := strings.ToLower(k)
					if strings.HasPrefix(lk, "x-synapse-fd-") {
						t.Fatalf("%s %s leaked FD header %s", method, path, k)
					}
				}
				if captured.Get("Content-Type") != "application/json" || captured.Get("User-Agent") != "axon-bootstrap/2.5.1" {
					t.Fatalf("%s %s dropped benign headers: %v", method, path, captured)
				}
				if captured.Get("X-Forwarded-For") == "" {
					t.Fatalf("%s %s missing X-Forwarded-For", method, path)
				}
			}
		})
	}

	// Direct unit check for nil and non-canonical header map keys.
	StripEnrollmentCallerHeaders(nil)
	raw := http.Header{
		"authorization":            {"Bearer x"},
		"cookie":                   {"a=b"},
		"x-csrf-token":             {"c"},
		"x-synapse-internal-token": {"i"},
		"x-synapse-module-token":   {"m"},
		"x-synapse-fd-extra":       {"f"},
		"Content-Type":             {"application/json"},
	}
	StripEnrollmentCallerHeaders(raw)
	if len(raw) != 1 || raw.Get("Content-Type") != "application/json" {
		t.Fatalf("StripEnrollmentCallerHeaders left unexpected headers: %v", raw)
	}
}

func TestFrontDoorNewTreatsOffAndNoneAsDisabled(t *testing.T) {
	h := newTestHarness(t, false)
	for _, val := range []string{"off", "OFF", "  none\t", "NONE"} {
		fd, err := New(Config{
			CoreHandler:      h.coreSrv.Handler(),
			Auth:             h.authSvc,
			DataDir:          h.dataDir,
			LegacyWebURL:     val,
			GatewayEnrollURL: val,
		})
		if err != nil {
			t.Fatalf("frontdoor.New(%q) failed: %v", val, err)
		}
		if fd.nextProxy != nil || fd.gatewayProxy != nil {
			t.Fatalf("expected nil proxies for %q, got next=%v gw=%v", val, fd.nextProxy, fd.gatewayProxy)
		}
	}
}
