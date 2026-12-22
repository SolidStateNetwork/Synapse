package deploy

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeCanaryPassMethodsAndClamping(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("ready-marker"))
		}
	}))
	defer srv.Close()

	resp := ProbeCanary(context.Background(), ProbeCanaryRequest{
		URL:                  srv.URL,
		Method:               "GET",
		ExpectedStatus:       http.StatusCreated,
		ExpectedBodyContains: "ready-marker",
		TimeoutMS:            100,  // clamped to 500
		SampleCount:          99,   // clamped to 5
		MaxLatencyMS:         2000, // generous
	}, nil)
	if !resp.OK || !resp.Passed || resp.SamplesAttempted != 5 || resp.SamplesPassed != 5 || resp.LastStatusCode != http.StatusCreated || resp.ErrorClass != ProbeErrNone || resp.RecommendRollback {
		t.Fatalf("unexpected GET probe resp: %+v", resp)
	}
	if hits.Load() != 5 {
		t.Fatalf("hits = %d, want 5", hits.Load())
	}

	headResp := ProbeCanary(context.Background(), ProbeCanaryRequest{
		URL:            srv.URL,
		Method:         "HEAD",
		ExpectedStatus: http.StatusCreated,
		TimeoutMS:      999999, // clamped to 15000
	}, nil)
	if !headResp.OK || !headResp.Passed || headResp.SamplesAttempted != 1 || headResp.SamplesPassed != 1 {
		t.Fatalf("unexpected HEAD probe resp: %+v", headResp)
	}
}

func TestProbeCanaryBodyCapAndZeroEcho(t *testing.T) {
	t.Parallel()

	const secretBody = "internal-body-token-never-echo"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(secretBody))
		_, _ = w.Write([]byte(strings.Repeat("x", MaxProbeBodyBytes)))
		_, _ = w.Write([]byte("tail-after-cap"))
	}))
	defer srv.Close()

	// Marker inside first 64 KiB passes.
	okResp := ProbeCanary(context.Background(), ProbeCanaryRequest{
		URL:                  srv.URL,
		ExpectedBodyContains: secretBody,
	}, nil)
	if !okResp.Passed || okResp.ErrorClass != ProbeErrNone {
		t.Fatalf("expected match inside cap, got %+v", okResp)
	}

	// Marker placed beyond 64 KiB fails with body_mismatch without echoing URL/body/IP.
	missResp := ProbeCanary(context.Background(), ProbeCanaryRequest{
		URL:                  srv.URL,
		ExpectedBodyContains: "tail-after-cap",
	}, nil)
	if missResp.Passed || missResp.ErrorClass != ProbeErrBodyMismatch || !missResp.RecommendRollback {
		t.Fatalf("expected body_mismatch, got %+v", missResp)
	}
	raw, _ := json.Marshal(missResp)
	for _, forbidden := range []string{secretBody, srv.URL, "127.0.0.1", "tail-after-cap"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("probe response leaked %q: %s", forbidden, string(raw))
		}
	}
}

func TestProbeCanarySSRFAndDNSRebinding(t *testing.T) {
	t.Parallel()

	blockedCases := []struct {
		name string
		url  string
	}{
		{name: "unspecified v4", url: "http://0.0.0.0:8080/healthz"},
		{name: "link-local metadata", url: "http://169.254.169.254/latest/meta-data"},
		{name: "multicast v4", url: "http://224.0.0.1:8080/healthz"},
		{name: "link-local v6", url: "http://[fe80::1]:8080/healthz"},
		{name: "zoned v6", url: "http://[::1%25eth0]:8080/healthz"},
	}
	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: tc.url}, nil)
			if !resp.OK || resp.Passed || resp.ErrorClass != ProbeErrBlockedAddress || !resp.RecommendRollback {
				t.Fatalf("url %s: got %+v, want blocked_address", tc.url, resp)
			}
		})
	}

	// DNS rebinding: sample 1 resolves to 127.0.0.1, sample 2 rebinds to 169.254.169.254.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	parsed, _ := url.Parse(srv.URL)
	rebindURL := "http://canary.example.test:" + parsed.Port() + "/healthz"

	var calls atomic.Int32
	rebindLookup := func(ctx context.Context, host string) ([]net.IP, error) {
		if calls.Add(1) == 1 {
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		}
		return []net.IP{net.ParseIP("169.254.169.254")}, nil
	}
	resp := ProbeCanary(context.Background(), ProbeCanaryRequest{
		URL:         rebindURL,
		SampleCount: 2,
	}, rebindLookup)
	if !resp.OK || resp.Passed || resp.SamplesAttempted != 2 || resp.SamplesPassed != 1 || resp.ErrorClass != ProbeErrBlockedAddress || !resp.RecommendRollback {
		t.Fatalf("expected DNS rebind blocked on sample 2, got %+v", resp)
	}
}

func TestProbeCanaryRedirectTLSAndFailureClasses(t *testing.T) {
	t.Parallel()

	// Redirect blocked (301/302/307)
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect} {
		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", code)
		}))
		resp := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: redirSrv.URL}, nil)
		redirSrv.Close()
		if resp.Passed || resp.ErrorClass != ProbeErrRedirectBlocked || !resp.RecommendRollback || resp.LastStatusCode != code {
			t.Fatalf("redirect %d: got %+v", code, resp)
		}
	}

	// Untrusted self-signed TLS vs trusted root pool + plain HTTP over https://
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()

	untrusted := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: tlsSrv.URL}, nil)
	if untrusted.Passed || untrusted.ErrorClass != ProbeErrTLS || !untrusted.RecommendRollback {
		t.Fatalf("expected untrusted tls_error, got %+v", untrusted)
	}
	roots := x509.NewCertPool()
	roots.AddCert(tlsSrv.Certificate())
	trusted := probeCanaryWithRoots(context.Background(), ProbeCanaryRequest{URL: tlsSrv.URL}, nil, roots)
	if !trusted.Passed || trusted.ErrorClass != ProbeErrNone {
		t.Fatalf("expected trusted TLS pass, got %+v", trusted)
	}

	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer plainSrv.Close()
	parsedPlain, _ := url.Parse(plainSrv.URL)
	mismatch := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: "https://" + parsedPlain.Host}, nil)
	if mismatch.Passed || mismatch.ErrorClass != ProbeErrTLS {
		t.Fatalf("expected scheme mismatch tls_error, got %+v", mismatch)
	}

	// Invalid targets
	badTargets := []ProbeCanaryRequest{
		{URL: "ftp://example.test/health"},
		{URL: "http://example.test/ok\n"},
		{URL: "http://127.0.0.1:80", Method: "DELETE"},
		{URL: "http://127.0.0.1:80", ExpectedStatus: 99},
		{URL: "http://127.0.0.1:80", TimeoutMS: -1},
		{URL: "http://127.0.0.1:80", SampleCount: -1},
		{URL: "http://127.0.0.1:80", MaxLatencyMS: -1},
		{URL: "http://127.0.0.1:80", ExpectedBodyContains: strings.Repeat("a", 257)},
	}
	for _, req := range badTargets {
		r := ProbeCanary(context.Background(), req, nil)
		if !r.OK || r.Passed || r.ErrorClass != ProbeErrInvalidTarget || !r.RecommendRollback {
			t.Fatalf("req %+v: got %+v, want invalid_target", req, r)
		}
	}

	// Unexpected status
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer errSrv.Close()
	stResp := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: errSrv.URL}, nil)
	if stResp.Passed || stResp.ErrorClass != ProbeErrUnexpectedStatus || stResp.LastStatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected unexpected_status, got %+v", stResp)
	}

	// Latency exceeded
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(25 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()
	latResp := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: slowSrv.URL, MaxLatencyMS: 5}, nil)
	if latResp.Passed || latResp.ErrorClass != ProbeErrLatencyExceeded || !latResp.RecommendRollback {
		t.Fatalf("expected latency_exceeded, got %+v", latResp)
	}

	// Timeout
	timeoutSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer timeoutSrv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	toResp := ProbeCanary(ctx, ProbeCanaryRequest{URL: timeoutSrv.URL}, nil)
	if toResp.Passed || toResp.ErrorClass != ProbeErrTimeout || !toResp.RecommendRollback {
		t.Fatalf("expected timeout, got %+v", toResp)
	}

	// Network error via DNS lookup error
	netResp := ProbeCanary(context.Background(), ProbeCanaryRequest{URL: "http://missing.example.test/healthz"}, func(context.Context, string) ([]net.IP, error) {
		return nil, errors.New("dns failure")
	})
	if netResp.Passed || netResp.ErrorClass != ProbeErrNetwork || !netResp.RecommendRollback {
		t.Fatalf("expected network_error, got %+v", netResp)
	}
}
