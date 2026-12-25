package security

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

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestCheckLAPIStatusHappyPaths(t *testing.T) {
	t.Parallel()

	t.Run("both endpoints with api_key default scheme and no data leaks", func(t *testing.T) {
		t.Parallel()
		var gotDecKey, gotAlertKey string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/decisions":
				gotDecKey = r.Header.Get("X-Api-Key")
				_, _ = w.Write([]byte(`[{"type":"ban","value":"198.51.100.44"},{"type":"CAPTCHA","value":"203.0.113.9"},{"type":"throttle"}]`))
			case "/v1/alerts":
				gotAlertKey = r.Header.Get("X-Api-Key")
				_, _ = w.Write([]byte(`[{"remediation":true,"source":{"ip":"192.0.2.55"}},{"remediation":false}]`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		resp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:   srv.URL,
			AuthToken: "unit-lapi-key",
		}, nil)
		if !resp.OK || !resp.Reachable || resp.Endpoint != LAPIEndpointBoth || resp.HTTPStatus != http.StatusOK || resp.ErrorClass != LAPIErrNone {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if gotDecKey != "unit-lapi-key" || gotAlertKey != "unit-lapi-key" {
			t.Fatalf("unexpected X-Api-Key headers: %q / %q", gotDecKey, gotAlertKey)
		}
		if resp.Summary == nil || resp.Summary.ActiveDecisions != 3 || resp.Summary.BanDecisions != 1 || resp.Summary.CaptchaDecisions != 1 || resp.Summary.AlertCount != 2 || resp.Summary.RemediationAlerts != 1 {
			t.Fatalf("unexpected summary: %+v", resp.Summary)
		}
		raw, _ := json.Marshal(resp)
		for _, leaked := range []string{"198.51.100.44", "203.0.113.9", "192.0.2.55", "unit-lapi-key", srv.URL} {
			if strings.Contains(string(raw), leaked) {
				t.Fatalf("response leaked %q: %s", leaked, string(raw))
			}
		}
	})

	t.Run("decisions and alerts individually with null JSON", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`null`))
		}))
		defer srv.Close()

		decResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    srv.URL,
			AuthScheme: "bearer",
			AuthToken:  "unit-bearer",
			Endpoint:   LAPIEndpointDecisions,
		}, nil)
		if !decResp.Reachable || decResp.Summary == nil || decResp.Summary.ActiveDecisions != 0 {
			t.Fatalf("unexpected decisions null response: %+v", decResp)
		}

		alertResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    srv.URL,
			AuthScheme: "none",
			Endpoint:   LAPIEndpointAlerts,
		}, nil)
		if !alertResp.Reachable || alertResp.Summary == nil || alertResp.Summary.AlertCount != 0 {
			t.Fatalf("unexpected alerts null response: %+v", alertResp)
		}
	})

	t.Run("https tls server succeeds with trusted root pool", func(t *testing.T) {
		t.Parallel()
		var gotAuth string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		resp := checkLAPIStatusWithRoots(context.Background(), LAPIStatusRequest{
			BaseURL:    srv.URL,
			AuthScheme: "bearer",
			AuthToken:  "tls-tok",
			Endpoint:   LAPIEndpointDecisions,
		}, nil, pool)
		if !resp.Reachable || gotAuth != "Bearer tls-tok" {
			t.Fatalf("unexpected TLS response: %+v auth=%q", resp, gotAuth)
		}
	})

	t.Run("null elements inside decisions and alerts arrays are ignored", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/decisions" {
				_, _ = w.Write([]byte(`[null,{"type":"ban"},null]`))
				return
			}
			_, _ = w.Write([]byte(`[null,{"remediation":true}]`))
		}))
		defer srv.Close()

		resp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    srv.URL,
			AuthScheme: "none",
		}, nil)
		if !resp.Reachable || resp.Summary == nil || resp.Summary.ActiveDecisions != 1 || resp.Summary.BanDecisions != 1 || resp.Summary.AlertCount != 1 || resp.Summary.RemediationAlerts != 1 {
			t.Fatalf("unexpected null-element summary: %+v", resp)
		}
	})
}

func TestCheckLAPIStatusSecurityAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("validation and SSRF rejections", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			req  LAPIStatusRequest
			want string
		}{
			{name: "invalid endpoint", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", Endpoint: "metrics"}, want: LAPIErrInvalidTarget},
			{name: "invalid scheme", req: LAPIStatusRequest{BaseURL: "ftp://lapi.example.test"}, want: LAPIErrInvalidTarget},
			{name: "query string", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test?a=1", AuthScheme: "none"}, want: LAPIErrInvalidTarget},
			{name: "force query", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test?", AuthScheme: "none"}, want: LAPIErrInvalidTarget},
			{name: "fragment", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test#x", AuthScheme: "none"}, want: LAPIErrInvalidTarget},
			{name: "userinfo", req: LAPIStatusRequest{BaseURL: "https://u:p@lapi.example.test", AuthScheme: "none"}, want: LAPIErrInvalidTarget},
			{name: "base path", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test/v1", AuthScheme: "none"}, want: LAPIErrInvalidTarget},
			{name: "percent encoded host", req: LAPIStatusRequest{BaseURL: "http://[fe80::1%25eth0]:8080", AuthScheme: "none"}, want: LAPIErrInvalidTarget},
			{name: "unknown auth scheme", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "basic"}, want: LAPIErrInvalidTarget},
			{name: "missing api key", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "api_key"}, want: LAPIErrInvalidTarget},
			{name: "whitespace token", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "bearer", AuthToken: "a b"}, want: LAPIErrInvalidTarget},
			{name: "control char token", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "api_key", AuthToken: "a\nb"}, want: LAPIErrInvalidTarget},
			{name: "c1 control char token", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "api_key", AuthToken: "a\u0085b"}, want: LAPIErrInvalidTarget},
			{name: "none forbids token", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "none", AuthToken: "tok"}, want: LAPIErrInvalidTarget},
			{name: "http with creds non-loopback", req: LAPIStatusRequest{BaseURL: "http://lapi.example.test", AuthScheme: "api_key", AuthToken: "tok"}, want: LAPIErrInvalidTarget},
			{name: "negative timeout", req: LAPIStatusRequest{BaseURL: "https://lapi.example.test", AuthScheme: "none", TimeoutMS: -5}, want: LAPIErrInvalidTarget},
			{name: "link-local blocked", req: LAPIStatusRequest{BaseURL: "http://169.254.169.254", AuthScheme: "none"}, want: LAPIErrBlockedAddress},
			{name: "unspecified blocked", req: LAPIStatusRequest{BaseURL: "http://0.0.0.0:8080", AuthScheme: "none"}, want: LAPIErrBlockedAddress},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				resp := CheckLAPIStatus(context.Background(), tc.req, nil)
				if !resp.OK || resp.Reachable || resp.ErrorClass != tc.want {
					t.Fatalf("got %+v, want error_class=%q", resp, tc.want)
				}
			})
		}
	})

	t.Run("http with creds blocks non-loopback and ipv4-mapped DNS resolution", func(t *testing.T) {
		t.Parallel()
		for _, ipStr := range []string{"192.0.2.10", "::ffff:192.0.2.10"} {
			lookup := func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP(ipStr)}, nil
			}
			resp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
				BaseURL:    "http://localhost:8080",
				AuthScheme: "api_key",
				AuthToken:  "tok",
			}, lookup)
			if resp.Reachable || resp.ErrorClass != LAPIErrBlockedAddress {
				t.Fatalf("ip %s: got %+v, want blocked_address", ipStr, resp)
			}
		}
	})

	t.Run("http with auth_scheme none blocks non-loopback and ipv4-mapped DNS and permits 127.0.0.1", func(t *testing.T) {
		t.Parallel()
		for _, ipStr := range []string{"192.0.2.10", "::ffff:192.0.2.10"} {
			lookup := func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP(ipStr)}, nil
			}
			resp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
				BaseURL:    "http://localhost:8080",
				AuthScheme: "none",
			}, lookup)
			if resp.Reachable || resp.ErrorClass != LAPIErrBlockedAddress {
				t.Fatalf("auth=none ip %s: got %+v, want blocked_address", ipStr, resp)
			}
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()
		_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
		okResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    "http://localhost:" + port,
			AuthScheme: "none",
			Endpoint:   LAPIEndpointDecisions,
		}, func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		})
		if !okResp.Reachable || okResp.ErrorClass != LAPIErrNone {
			t.Fatalf("auth=none loopback 127.0.0.1: got %+v, want reachable", okResp)
		}
		for _, litURL := range []string{"http://192.0.2.5:8080", "http://127.0.0.2:8080", "http://[::ffff:127.0.0.1]:8080"} {
			r := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
				BaseURL:    litURL,
				AuthScheme: "none",
			}, nil)
			if r.Reachable || r.ErrorClass != LAPIErrBlockedAddress {
				t.Fatalf("literal %s auth=none: got %+v, want blocked_address", litURL, r)
			}
		}
	})

	t.Run("redirect, auth, upstream, bad json, and oversize responses", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			status int
			body   string
			want   string
		}{
			{name: "redirect", status: http.StatusFound, want: LAPIErrRedirectBlocked},
			{name: "unauthorized", status: http.StatusUnauthorized, want: LAPIErrAuth},
			{name: "forbidden", status: http.StatusForbidden, want: LAPIErrAuth},
			{name: "upstream 502", status: http.StatusBadGateway, want: LAPIErrUpstream},
			{name: "bad json", status: http.StatusOK, body: `{"not":"array"}`, want: LAPIErrBadResponse},
			{name: "oversized body", status: http.StatusOK, body: strings.Repeat(" ", MaxLAPIBodyBytes+10), want: LAPIErrBadResponse},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.status == http.StatusFound {
						w.Header().Set("Location", "http://169.254.169.254/latest")
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()

				resp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
					BaseURL:    srv.URL,
					AuthScheme: "none",
					Endpoint:   LAPIEndpointDecisions,
				}, nil)
				if resp.Reachable || resp.ErrorClass != tc.want || resp.HTTPStatus != tc.status {
					t.Fatalf("got %+v, want status=%d error_class=%q", resp, tc.status, tc.want)
				}
			})
		}
	})

	t.Run("both fails closed when alerts endpoint fails", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/decisions" {
				_, _ = w.Write([]byte(`[{"type":"ban"}]`))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		resp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    srv.URL,
			AuthScheme: "none",
		}, nil)
		if resp.Reachable || resp.Summary != nil || resp.HTTPStatus != http.StatusInternalServerError || resp.ErrorClass != LAPIErrUpstream {
			t.Fatalf("unexpected fail-closed response: %+v", resp)
		}
	})

	t.Run("dns, tls, and timeout error classification", func(t *testing.T) {
		t.Parallel()
		dnsResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    "https://missing.example.test",
			AuthScheme: "none",
		}, func(context.Context, string) ([]net.IP, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "missing.example.test", IsNotFound: true}
		})
		if dnsResp.ErrorClass != LAPIErrDNS {
			t.Fatalf("got %+v, want dns", dnsResp)
		}

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`[]`))
		}))
		defer tlsSrv.Close()
		tlsResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    tlsSrv.URL,
			AuthScheme: "none",
			Endpoint:   LAPIEndpointDecisions,
		}, nil)
		if tlsResp.ErrorClass != LAPIErrTLS {
			t.Fatalf("got %+v, want tls", tlsResp)
		}

		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
			}
		}))
		defer slowSrv.Close()
		toResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    slowSrv.URL,
			AuthScheme: "none",
			Endpoint:   LAPIEndpointDecisions,
			TimeoutMS:  1000,
		}, nil)
		if toResp.ErrorClass != LAPIErrTimeout {
			t.Fatalf("got %+v, want timeout", toResp)
		}

		sharedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(600 * time.Millisecond):
				_, _ = w.Write([]byte(`[]`))
			case <-r.Context().Done():
			}
		}))
		defer sharedSrv.Close()
		sharedResp := CheckLAPIStatus(context.Background(), LAPIStatusRequest{
			BaseURL:    sharedSrv.URL,
			AuthScheme: "none",
			Endpoint:   LAPIEndpointBoth,
			TimeoutMS:  1000,
		}, nil)
		if sharedResp.Reachable || sharedResp.ErrorClass != LAPIErrTimeout || sharedResp.Summary != nil {
			t.Fatalf("expected shared deadline timeout, got %+v", sharedResp)
		}
	})

	t.Run("HTTP handler returns 200 with endpoint field, sends version User-Agent, and rejects bad JSON", func(t *testing.T) {
		t.Parallel()
		var gotUA string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUA = r.Header.Get("User-Agent")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		eng, _ := New(Config{ModuleToken: "tok", Version: "0.9.1"})
		h := eng.Handler()
		req := httptest.NewRequest(http.MethodPost, "/v1/lapi-status", bytes.NewBufferString(`{"base_url":"https://lapi.example.test","auth_scheme":"none","endpoint":"invalid"}`))
		req.Header.Set(modulecontract.ModuleTokenHeader, "tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"endpoint":""`) {
			t.Fatalf("expected empty endpoint field in JSON: %s", rec.Body.String())
		}

		uaReq := httptest.NewRequest(http.MethodPost, "/v1/lapi-status", bytes.NewBufferString(`{"base_url":"`+srv.URL+`","auth_scheme":"none","endpoint":"decisions"}`))
		uaReq.Header.Set(modulecontract.ModuleTokenHeader, "tok")
		uaRec := httptest.NewRecorder()
		h.ServeHTTP(uaRec, uaReq)
		if uaRec.Code != http.StatusOK || gotUA != "synapse-security/0.9.1" {
			t.Fatalf("status=%d ua=%q, want 200 synapse-security/0.9.1", uaRec.Code, gotUA)
		}

		badReq := httptest.NewRequest(http.MethodPost, "/v1/lapi-status", bytes.NewBufferString(`{"unknown":1}`))
		badReq.Header.Set(modulecontract.ModuleTokenHeader, "tok")
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", badRec.Code)
		}
	})
}
