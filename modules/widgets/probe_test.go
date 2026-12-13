package widgets

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// runProbe posts targets to the module handler and returns decoded results plus the raw JSON body.
func runProbe(t *testing.T, mod *Module, targets ...Target) ([]Result, string) {
	t.Helper()
	body, err := json.Marshal(ProbeRequest{Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mod.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/probe", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp ProbeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || len(resp.Results) != len(targets) {
		t.Fatalf("unexpected response %s", rec.Body.String())
	}
	for i, r := range resp.Results {
		if r.ID != targets[i].ID {
			t.Fatalf("result order mismatch at %d: %q vs %q", i, r.ID, targets[i].ID)
		}
	}
	return resp.Results, rec.Body.String()
}

func assertResult(t *testing.T, r Result, state, class string, status int) {
	t.Helper()
	if r.State != state || r.ErrorClass != class || r.HTTPStatus != status {
		t.Fatalf("result %q: want state=%s class=%q status=%d, got %+v", r.ID, state, class, status, r)
	}
	if _, err := time.Parse(time.RFC3339, r.CheckedAt); err != nil || !strings.HasSuffix(r.CheckedAt, "Z") {
		t.Fatalf("result %q: checked_at %q is not RFC3339 UTC", r.ID, r.CheckedAt)
	}
}

func newTargetServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/teapot", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	mux.HandleFunc("/no-head", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte("hello"))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ok", http.StatusFound)
	})
	mux.HandleFunc("/api/down", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"DOWN","detail":"secret-internal-detail"}`))
	})
	mux.HandleFunc("/api/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"OK"}`))
	})
	mux.HandleFunc("/api/plain", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	})
	mux.HandleFunc("/api/numeric", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":1}`))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestProbeStatesAndClasses(t *testing.T) {
	srv := newTargetServer(t)
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedURL := "http://" + closed.Addr().String() + "/"
	_ = closed.Close()

	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	mod := New(Config{Now: func() time.Time { return fixed }})
	results, raw := runProbe(t, mod,
		Target{ID: "online", Kind: KindHTTP, URL: srv.URL + "/ok"},
		Target{ID: "refused", Kind: KindHTTP, URL: refusedURL},
		Target{ID: "degraded", Kind: KindAPI, URL: srv.URL + "/api/down"},
		Target{ID: "api-ok", Kind: KindAPI, URL: srv.URL + "/api/ok"},
		Target{ID: "api-plain", Kind: KindAPI, URL: srv.URL + "/api/plain"},
		Target{ID: "api-numeric", Kind: KindAPI, URL: srv.URL + "/api/numeric"},
		Target{ID: "api-missing", Kind: KindAPI, URL: srv.URL + "/ok"},
		Target{ID: "mismatch", Kind: KindHTTP, URL: srv.URL + "/teapot"},
		Target{ID: "expected-teapot", Kind: KindHTTP, URL: srv.URL + "/teapot", ExpectedStatus: 418},
		Target{ID: "api-mismatch", Kind: KindAPI, URL: srv.URL + "/api/down", ExpectedStatus: 204},
		Target{ID: "head-fallback", Kind: KindHTTP, URL: srv.URL + "/no-head"},
		Target{ID: "redirect", Kind: KindHTTP, URL: srv.URL + "/redirect"},
		Target{ID: "redirect-expected", Kind: KindHTTP, URL: srv.URL + "/redirect", ExpectedStatus: 302},
	)
	assertResult(t, results[0], StateOnline, "", 200)
	assertResult(t, results[1], StateOffline, ErrClassConnect, 0)
	assertResult(t, results[2], StateDegraded, "", 200)
	assertResult(t, results[3], StateOnline, "", 200)
	assertResult(t, results[4], StateOnline, "", 200)
	assertResult(t, results[5], StateOnline, "", 200)
	assertResult(t, results[6], StateOnline, "", 200)
	assertResult(t, results[7], StateOffline, ErrClassStatusMismatch, 418)
	assertResult(t, results[8], StateOnline, "", 418)
	assertResult(t, results[9], StateOffline, ErrClassStatusMismatch, 200)
	assertResult(t, results[10], StateOnline, "", 200)
	assertResult(t, results[11], StateOffline, ErrClassStatusMismatch, 302)
	assertResult(t, results[12], StateOnline, "", 302)
	if results[0].CheckedAt != "2026-01-02T02:04:05Z" {
		t.Fatalf("checked_at must use injected clock in UTC, got %q", results[0].CheckedAt)
	}
	for _, leak := range []string{"127.0.0.1", "http://", "secret-internal-detail", "/api/"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("probe output leaks %q: %s", leak, raw)
		}
	}
}

func TestProbeTimeoutIsClassified(t *testing.T) {
	srv := newTargetServer(t)
	start := time.Now()
	results, _ := runProbe(t, New(Config{}),
		Target{ID: "slow-http", Kind: KindHTTP, URL: srv.URL + "/slow", TimeoutMS: 1000},
		Target{ID: "slow-api", Kind: KindAPI, URL: srv.URL + "/slow", TimeoutMS: 1},
	)
	assertResult(t, results[0], StateOffline, ErrClassTimeout, 0)
	assertResult(t, results[1], StateOffline, ErrClassTimeout, 0)
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("timeouts must run in parallel and be clamped to 1 s, took %s", elapsed)
	}
	if results[0].LatencyMS < 900 {
		t.Fatalf("expected latency near the 1000 ms timeout, got %d", results[0].LatencyMS)
	}
}

func TestProbeURLValidationAndBlockedLiterals(t *testing.T) {
	var lookups atomic.Int32
	mod := New(Config{Lookup: func(context.Context, string) ([]net.IP, error) {
		lookups.Add(1)
		return nil, &net.DNSError{Err: "unexpected", Name: "x"}
	}})
	results, raw := runProbe(t, mod,
		Target{ID: "userinfo", Kind: KindHTTP, URL: "http://user:pass@app.example.com/"},
		Target{ID: "scheme", Kind: KindHTTP, URL: "ftp://app.example.com/"},
		Target{ID: "too-long", Kind: KindHTTP, URL: "http://app.example.com/" + strings.Repeat("a", MaxURLLength)},
		Target{ID: "empty", Kind: KindAPI, URL: ""},
		Target{ID: "metadata", Kind: KindHTTP, URL: "http://169.254.169.254/latest/meta-data/"},
		Target{ID: "v6-unspec", Kind: KindHTTP, URL: "http://[::]:8080/"},
		Target{ID: "v4-unspec", Kind: KindAPI, URL: "http://0.0.0.0/"},
		Target{ID: "v6-linklocal", Kind: KindHTTP, URL: "http://[fe80::1]/"},
		Target{ID: "multicast", Kind: KindHTTP, URL: "http://224.0.0.1/"},
		Target{ID: "mapped", Kind: KindHTTP, URL: "http://[::ffff:169.254.169.254]/"},
		Target{ID: "zoned", Kind: KindHTTP, URL: "http://[fe80::1%25eth0]/"},
	)
	for i := 0; i < 4; i++ {
		assertResult(t, results[i], StateOffline, ErrClassInvalid, 0)
	}
	for i := 4; i < len(results); i++ {
		assertResult(t, results[i], StateOffline, ErrClassBlocked, 0)
	}
	if lookups.Load() != 0 {
		t.Fatalf("invalid/blocked literals must not trigger resolution, got %d lookups", lookups.Load())
	}
	for _, leak := range []string{"example.com", "169.254", "user:", "pass@", "fe80", "224.0"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("probe output leaks %q: %s", leak, raw)
		}
	}
}

func TestProbeHostnameResolutionPolicy(t *testing.T) {
	srv := newTargetServer(t)
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "app.example.com":
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		case "meta.example.com":
			return []net.IP{net.ParseIP("169.254.169.254")}, nil
		case "mixed.example.com":
			return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("fe80::1")}, nil
		case "empty.example.com":
			return nil, nil
		default:
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
	}
	results, raw := runProbe(t, New(Config{Lookup: lookup}),
		Target{ID: "resolved", Kind: KindHTTP, URL: "http://app.example.com:" + port + "/ok"},
		Target{ID: "meta", Kind: KindHTTP, URL: "http://meta.example.com:" + port + "/ok"},
		Target{ID: "mixed", Kind: KindAPI, URL: "http://mixed.example.com:" + port + "/ok"},
		Target{ID: "empty", Kind: KindHTTP, URL: "http://empty.example.com:" + port + "/ok"},
		Target{ID: "nxdomain", Kind: KindHTTP, URL: "http://missing.invalid/"},
	)
	assertResult(t, results[0], StateOnline, "", 200)
	assertResult(t, results[1], StateOffline, ErrClassBlocked, 0)
	assertResult(t, results[2], StateOffline, ErrClassBlocked, 0)
	assertResult(t, results[3], StateOffline, ErrClassDNS, 0)
	assertResult(t, results[4], StateOffline, ErrClassDNS, 0)
	for _, leak := range []string{"example.com", "invalid", "127.0.0.1", port} {
		if strings.Contains(raw, leak) {
			t.Fatalf("probe output leaks %q: %s", leak, raw)
		}
	}
}

func TestProbeTLSFailuresAreClassified(t *testing.T) {
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsSrv.StartTLS()
	defer tlsSrv.Close()
	plainSrv := newTargetServer(t)
	results, _ := runProbe(t, New(Config{}),
		Target{ID: "untrusted", Kind: KindHTTP, URL: tlsSrv.URL + "/"},
		Target{ID: "plain-as-tls", Kind: KindHTTP, URL: strings.Replace(plainSrv.URL, "http://", "https://", 1) + "/ok"},
	)
	assertResult(t, results[0], StateOffline, ErrClassTLS, 0)
	assertResult(t, results[1], StateOffline, ErrClassTLS, 0)
}

func TestProbeConcurrencyIsBounded(t *testing.T) {
	var inFlight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cur := inFlight.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		inFlight.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	targets := make([]Target, 24)
	for i := range targets {
		targets[i] = Target{ID: "t" + itoa(i), Kind: KindHTTP, URL: srv.URL + "/"}
	}
	results, _ := runProbe(t, New(Config{}), targets...)
	for _, r := range results {
		assertResult(t, r, StateOnline, "", 200)
	}
	if p := peak.Load(); p > maxParallel || p < 2 {
		t.Fatalf("expected parallel probes bounded by %d, peak was %d", maxParallel, p)
	}
}

func TestProbeAllRespectsCancelledContext(t *testing.T) {
	srv := newTargetServer(t)
	mod := New(Config{})
	targets := make([]Target, maxParallel+4)
	for i := range targets {
		targets[i] = Target{ID: "c" + itoa(i), Kind: KindHTTP, URL: srv.URL + "/slow", TimeoutMS: 1000}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	results := mod.probeAll(ctx, targets)
	if time.Since(start) > time.Second {
		t.Fatal("cancelled context must short-circuit probes")
	}
	for _, r := range results {
		if r.State != StateOffline || r.ErrorClass != ErrClassOther || r.HTTPStatus != 0 {
			t.Fatalf("expected offline result on cancelled context, got %+v", r)
		}
	}
	if got := mod.probeAll(context.Background(), nil); got == nil || len(got) != 0 {
		t.Fatalf("expected empty non-nil results, got %#v", got)
	}
}

func TestClampTimeout(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want time.Duration
	}{
		{0, 3 * time.Second},
		{-5, time.Second},
		{1, time.Second},
		{1000, time.Second},
		{2500, 2500 * time.Millisecond},
		{10000, 10 * time.Second},
		{60000, 10 * time.Second},
	} {
		if got := clampTimeout(tc.in); got != tc.want {
			t.Fatalf("clampTimeout(%d) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestReportsUnhealthy(t *testing.T) {
	for body, want := range map[string]bool{
		`{"status":"ok"}`:       false,
		`{"status":" Up "}`:     false,
		`{"status":"healthy"}`:  false,
		`{"status":"pass"}`:     false,
		`{"status":"passing"}`:  false,
		`{"status":"down"}`:     true,
		`{"status":"degraded"}`: true,
		`{"status":""}`:         true,
		`{"status":true}`:       false,
		`{"health":"down"}`:     false,
		`["status","down"]`:     false,
		`{"status":"down"`:      false,
		``:                      false,
	} {
		if got := reportsUnhealthy([]byte(body)); got != want {
			t.Fatalf("reportsUnhealthy(%q) = %v, want %v", body, got, want)
		}
	}
}
