package edge

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCheckAdapterStatusHappyPaths(t *testing.T) {
	t.Parallel()

	t.Run("traefik overview parses router and service counts", func(t *testing.T) {
		t.Parallel()
		var gotPath, gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"routers":{"total":12},"services":{"total":7}}`))
		}))
		defer srv.Close()

		resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:       AdapterTraefik,
			BaseURL:    srv.URL,
			AuthScheme: "bearer",
			AuthToken:  "unit-test-token",
		}, nil)
		if !resp.OK || !resp.Reachable || resp.HTTPStatus != http.StatusOK || resp.ErrorClass != AdapterErrNone {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if gotPath != "/api/overview" || gotAuth != "Bearer unit-test-token" {
			t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
		}
		if resp.Summary == nil || resp.Summary.RouterCount == nil || *resp.Summary.RouterCount != 12 || resp.Summary.ServiceCount == nil || *resp.Summary.ServiceCount != 7 {
			t.Fatalf("unexpected traefik summary: %+v", resp.Summary)
		}
	})

	t.Run("netbird peers returns only counts and never leaks peer fields", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`[{"connected":true,"ip":"198.51.100.42","name":"secret-peer-host","key":"peer-key-xyz"},{"connected":false}]`))
		}))
		defer srv.Close()

		resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:    AdapterNetBird,
			BaseURL: srv.URL,
		}, nil)
		if !resp.Reachable || resp.Summary == nil || *resp.Summary.PeerTotal != 2 || *resp.Summary.PeerConnected != 1 {
			t.Fatalf("unexpected netbird response: %+v", resp)
		}
		raw, _ := json.Marshal(resp)
		for _, secret := range []string{"198.51.100.42", "secret-peer-host", "peer-key-xyz"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("netbird response leaked %q: %s", secret, string(raw))
			}
		}
	})

	t.Run("adguard control status with basic auth over loopback", func(t *testing.T) {
		t.Parallel()
		var gotUser, gotPass string
		var gotOK bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUser, gotPass, gotOK = r.BasicAuth()
			_, _ = w.Write([]byte(`{"protection_enabled":true,"running":true}`))
		}))
		defer srv.Close()

		resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:         AdapterAdGuard,
			BaseURL:      srv.URL,
			AuthScheme:   "basic",
			AuthUser:     "admin",
			AuthPassword: "unit-password",
		}, nil)
		if !gotOK || gotUser != "admin" || gotPass != "unit-password" {
			t.Fatalf("basic auth mismatch: ok=%v user=%q", gotOK, gotUser)
		}
		if !resp.Reachable || resp.Summary == nil || resp.Summary.ProtectionEnabled == nil || !*resp.Summary.ProtectionEnabled || !*resp.Summary.DNSRunning {
			t.Fatalf("unexpected adguard response: %+v", resp)
		}
	})

	t.Run("dns_api supports array and zones object", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{`[{"id":"z1"},{"id":"z2"}]`, `{"zones":[{"id":"z1"},{"id":"z2"}]}`} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
				Kind:    AdapterDNSAPI,
				BaseURL: srv.URL,
			}, nil)
			srv.Close()
			if !resp.Reachable || resp.Summary == nil || resp.Summary.ZoneCount == nil || *resp.Summary.ZoneCount != 2 {
				t.Fatalf("body %s: unexpected response %+v", body, resp)
			}
		}
	})

	t.Run("https tls server succeeds with trusted root pool", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"protection_enabled":false,"running":true}`))
		}))
		defer srv.Close()

		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		resp := checkAdapterStatusWithRoots(context.Background(), AdapterStatusRequest{
			Kind:       AdapterAdGuard,
			BaseURL:    srv.URL,
			AuthScheme: "bearer",
			AuthToken:  "tls-token",
		}, nil, pool)
		if !resp.Reachable || resp.ErrorClass != AdapterErrNone {
			t.Fatalf("unexpected TLS response: %+v", resp)
		}
	})
}

func TestCheckAdapterStatusSecurityAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("validation and SSRF rejections", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			req  AdapterStatusRequest
			want string
		}{
			{name: "invalid kind", req: AdapterStatusRequest{Kind: "nginx", BaseURL: "https://edge.example.test"}, want: AdapterErrInvalidTarget},
			{name: "invalid url", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "ftp://edge.example.test"}, want: AdapterErrInvalidTarget},
			{name: "query string rejected", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test?a=1"}, want: AdapterErrInvalidTarget},
			{name: "fragment rejected", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test#x"}, want: AdapterErrInvalidTarget},
			{name: "non-empty base path rejected", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test/sub"}, want: AdapterErrInvalidTarget},
			{name: "unknown auth scheme", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "digest"}, want: AdapterErrInvalidTarget},
			{name: "bearer missing token", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "bearer"}, want: AdapterErrInvalidTarget},
			{name: "bearer whitespace-only token", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "bearer", AuthToken: "   "}, want: AdapterErrInvalidTarget},
			{name: "bearer spaced token", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "bearer", AuthToken: "tok part"}, want: AdapterErrInvalidTarget},
			{name: "basic missing password", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "basic", AuthUser: "u"}, want: AdapterErrInvalidTarget},
			{name: "basic colon in username", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "basic", AuthUser: "a:b", AuthPassword: "pw"}, want: AdapterErrInvalidTarget},
			{name: "basic whitespace-only user", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "basic", AuthUser: "  ", AuthPassword: "pw"}, want: AdapterErrInvalidTarget},
			{name: "basic whitespace-only password", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "basic", AuthUser: "admin", AuthPassword: "  "}, want: AdapterErrInvalidTarget},
			{name: "credentials with none scheme", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", AuthScheme: "none", AuthToken: "tok"}, want: AdapterErrInvalidTarget},
			{name: "credentials over non-loopback http", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "http://edge.example.test", AuthScheme: "bearer", AuthToken: "tok"}, want: AdapterErrInvalidTarget},
			{name: "negative timeout", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "https://edge.example.test", TimeoutMS: -1}, want: AdapterErrInvalidTarget},
			{name: "blocked link-local metadata IP", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "http://169.254.169.254"}, want: AdapterErrBlockedAddress},
			{name: "blocked unspecified IP", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "http://0.0.0.0:8080"}, want: AdapterErrBlockedAddress},
			{name: "zoned IPv6 rejected", req: AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: "http://[fe80::1%25eth0]:8080"}, want: AdapterErrInvalidTarget},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				resp := CheckAdapterStatus(context.Background(), tc.req, nil)
				if !resp.OK || resp.Reachable || resp.ErrorClass != tc.want || resp.Summary != nil {
					t.Fatalf("got %+v, want error_class=%q", resp, tc.want)
				}
				if tc.name == "invalid kind" && resp.Kind != "" {
					t.Fatalf("invalid kind must not be echoed, got %q", resp.Kind)
				}
			})
		}
	})

	t.Run("http localhost resolving to non-loopback IP blocks credentials", func(t *testing.T) {
		t.Parallel()
		nonLoopbackLookup := func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("198.51.100.10")}, nil
		}
		resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:       AdapterTraefik,
			BaseURL:    "http://localhost:18080",
			AuthScheme: "bearer",
			AuthToken:  "never-send-me",
		}, nonLoopbackLookup)
		if !resp.OK || resp.Reachable || resp.ErrorClass != AdapterErrBlockedAddress || resp.HTTPStatus != 0 {
			t.Fatalf("expected blocked_address with zero HTTP status, got %+v", resp)
		}
		raw, _ := json.Marshal(resp)
		if strings.Contains(string(raw), "never-send-me") {
			t.Fatalf("response leaked credential: %s", string(raw))
		}
	})

	t.Run("DNS blocked and DNS error classification", func(t *testing.T) {
		t.Parallel()
		blockedLookup := func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("169.254.169.254")}, nil
		}
		rBlocked := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:    AdapterTraefik,
			BaseURL: "https://edge.example.test",
		}, blockedLookup)
		if rBlocked.ErrorClass != AdapterErrBlockedAddress {
			t.Fatalf("blocked DNS: got %+v", rBlocked)
		}

		errLookup := func(context.Context, string) ([]net.IP, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "edge.example.test", IsNotFound: true}
		}
		rDNS := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:    AdapterTraefik,
			BaseURL: "https://edge.example.test",
		}, errLookup)
		if rDNS.ErrorClass != AdapterErrDNS {
			t.Fatalf("DNS error: got %+v", rDNS)
		}
	})

	t.Run("redirect, auth error, upstream 5xx, non-2xx, bad json, and oversized body", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			status int
			loc    string
			body   []byte
			want   string
		}{
			{name: "302 redirect blocked", status: http.StatusFound, loc: "https://evil.example.test", want: AdapterErrRedirectBlocked},
			{name: "401 auth error", status: http.StatusUnauthorized, body: []byte(`{"error":"secret"}`), want: AdapterErrAuth},
			{name: "403 auth error", status: http.StatusForbidden, want: AdapterErrAuth},
			{name: "502 upstream error", status: http.StatusBadGateway, want: AdapterErrUpstream},
			{name: "404 bad response", status: http.StatusNotFound, want: AdapterErrBadResponse},
			{name: "malformed json", status: http.StatusOK, body: []byte(`{invalid`), want: AdapterErrBadResponse},
			{name: "oversized 2xx body", status: http.StatusOK, body: bytes.Repeat([]byte("a"), MaxAdapterBodyBytes+10), want: AdapterErrBadResponse},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if tc.loc != "" {
						w.Header().Set("Location", tc.loc)
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write(tc.body)
				}))
				defer srv.Close()

				resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
					Kind:    AdapterTraefik,
					BaseURL: srv.URL,
				}, nil)
				if !resp.OK || resp.Reachable || resp.ErrorClass != tc.want || resp.Summary != nil {
					t.Fatalf("got %+v, want error_class=%q", resp, tc.want)
				}
			})
		}
	})

	t.Run("untrusted TLS certificate returns tls error class", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"protection_enabled":true,"running":true}`))
		}))
		defer srv.Close()

		resp := CheckAdapterStatus(context.Background(), AdapterStatusRequest{
			Kind:    AdapterAdGuard,
			BaseURL: srv.URL,
		}, nil)
		if resp.Reachable || resp.ErrorClass != AdapterErrTLS {
			t.Fatalf("got %+v, want error_class=tls", resp)
		}
	})

	t.Run("timeout returns timeout error class", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * time.Second):
				_, _ = w.Write([]byte(`{}`))
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		resp := CheckAdapterStatus(ctx, AdapterStatusRequest{
			Kind:      AdapterTraefik,
			BaseURL:   srv.URL,
			TimeoutMS: 1000,
		}, nil)
		if resp.Reachable || resp.ErrorClass != AdapterErrTimeout {
			t.Fatalf("got %+v, want error_class=timeout", resp)
		}
	})
}

func TestHandleAdapterStatusHTTP(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"routers":{"total":3},"services":{"total":2}}`))
	}))
	defer srv.Close()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	payload, _ := json.Marshal(AdapterStatusRequest{Kind: AdapterTraefik, BaseURL: srv.URL})
	req := httptest.NewRequest(http.MethodPost, "/v1/adapter-status", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp AdapterStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || !resp.Reachable {
		t.Fatalf("unexpected HTTP response: %+v", resp)
	}
}
