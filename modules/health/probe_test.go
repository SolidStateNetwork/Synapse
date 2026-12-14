package health

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTLSVerificationAndExpiry(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	expiry := server.Certificate().NotAfter
	for _, tc := range []struct {
		name         string
		remaining    time.Duration
		thresholds   []int
		state, class string
		trust        bool
	}{
		{"healthy", 48 * time.Hour, []int{14, 7, 3, 1}, StateUp, "", true},
		{"smallest threshold", 24 * time.Hour, []int{7, 1, 14, 3}, StateDegraded, "", true},
		{"default threshold", 12 * time.Hour, nil, StateDegraded, "", true},
		{"expired", -time.Hour, nil, StateDown, ErrClassTLS, true},
		{"untrusted", 48 * time.Hour, nil, StateDown, ErrClassTLS, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := expiry.Add(-tc.remaining)
			cfg := Config{Now: func() time.Time { return now }}
			if tc.trust {
				cfg.RootCAs = roots
			}
			m := New(cfg)
			for _, kind := range []string{KindTLS, KindHTTP} {
				target := strings.TrimPrefix(server.URL, "https://")
				if kind == KindHTTP {
					target = server.URL
				}
				r := m.probeOne(context.Background(), Target{ID: "cert", Kind: kind, Target: target, CertWarnDays: tc.thresholds})
				state := tc.state
				if kind == KindHTTP && state == StateDegraded {
					state = StateUp
				}
				if r.State != state || r.ErrorClass != tc.class {
					t.Fatalf("%s: %+v", kind, r)
				}
				if kind == KindTLS && tc.class == "" && (r.CertDaysLeft == nil || *r.CertDaysLeft != int(tc.remaining/(24*time.Hour))) {
					t.Fatalf("days: %+v", r)
				}
				body, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				var wire map[string]json.RawMessage
				if err := json.Unmarshal(body, &wire); err != nil {
					t.Fatal(err)
				}
				if kind == KindTLS && tc.class == "" {
					var notAfter string
					if err := json.Unmarshal(wire["not_after"], &notAfter); err != nil {
						t.Fatalf("missing leaf expiry: %s (%v)", body, err)
					}
					parsed, err := time.Parse(time.RFC3339, notAfter)
					if err != nil || !parsed.Equal(expiry) || notAfter != expiry.UTC().Format(time.RFC3339) {
						t.Fatalf("not_after=%q, want actual leaf expiry %s", notAfter, expiry)
					}
				} else if _, present := wire["not_after"]; present {
					t.Fatalf("unexpected expiry without verified TLS probe: %s", body)
				}
			}
		})
	}
}

func TestConcurrencyCancellationAndDeadline(t *testing.T) {
	// A controlled resolver exposes actual probe context deadlines without real
	// sockets or wall-clock sleeps; synthetic time proves every worker exits.
	synctest.Test(t, func(t *testing.T) {
		var active, peak atomic.Int32
		var latest atomic.Int64
		m := New(Config{Lookup: func(ctx context.Context, _ string) ([]net.IP, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for p := peak.Load(); n > p; p = peak.Load() {
				if peak.CompareAndSwap(p, n) {
					break
				}
			}
			deadline, _ := ctx.Deadline()
			latest.Store(deadline.UnixNano())
			<-ctx.Done()
			return nil, ctx.Err()
		}})
		targets := make([]Target, 50)
		for i := range targets {
			targets[i] = Target{ID: fmt.Sprint(i), Kind: KindTCP, Target: "wait.invalid:80", TimeoutMS: 1000}
		}
		start := time.Now()
		done := make(chan []Result, 1)
		go func() { done <- m.probeAll(context.Background(), targets) }()
		synctest.Wait()
		if active.Load() != 8 {
			t.Fatalf("active=%d", active.Load())
		}
		results := <-done
		if peak.Load() != 8 || active.Load() != 0 || time.Since(start) != 3*time.Second {
			t.Fatalf("peak=%d active=%d duration=%v", peak.Load(), active.Load(), time.Since(start))
		}
		if latest.Load() > start.Add(3*time.Second).UnixNano() {
			t.Fatal("probe exceeded batch deadline")
		}
		for i, r := range results {
			if r.ID != targets[i].ID || r.ErrorClass != ErrClassTimeout {
				t.Fatalf("%d: %+v", i, r)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		for _, r := range m.probeAll(ctx, targets) {
			if r.ErrorClass != ErrClassOther {
				t.Fatalf("cancelled: %+v", r)
			}
		}
	})
}

func TestSharedConcurrencyAcrossBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active atomic.Int32
		m := New(Config{Lookup: func(ctx context.Context, _ string) ([]net.IP, error) {
			active.Add(1)
			defer active.Add(-1)
			<-ctx.Done()
			return nil, ctx.Err()
		}})
		targets := make([]Target, 8)
		for i := range targets {
			targets[i] = Target{ID: fmt.Sprint(i), Kind: KindTCP, Target: "wait.invalid:80"}
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{}, 2)
		for range 2 {
			go func() { m.probeAll(ctx, targets); done <- struct{}{} }()
		}
		synctest.Wait()
		if active.Load() != 8 {
			t.Fatalf("active=%d", active.Load())
		}
		cancel()
		<-done
		<-done
		if active.Load() != 0 {
			t.Fatal("workers not joined")
		}
	})
}

func TestTimeoutClampingAndErrorClasses(t *testing.T) {
	for _, tc := range []struct {
		name string
		ms   int
		want time.Duration
	}{
		{"default", 0, 3 * time.Second}, {"minimum", -1, time.Second}, {"in range", 1234, 1234 * time.Millisecond}, {"maximum", 10001, 10 * time.Second}, {"overflow", int(^uint(0) >> 1), 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clampTimeout(tc.ms); got != tc.want {
				t.Fatalf("%v", got)
			}
		})
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""}, {"dns", &net.DNSError{Err: "failed"}, ErrClassDNS},
		{"dns timeout", &net.DNSError{IsTimeout: true}, ErrClassTimeout},
		{"dial", &net.OpError{Op: "dial", Err: errors.New("refused")}, ErrClassConnect},
		{"tls record", tls.RecordHeaderError{}, ErrClassTLS},
		{"tls alert", tls.AlertError(40), ErrClassTLS},
		{"tls authority", x509.UnknownAuthorityError{}, ErrClassTLS},
		{"tls hostname", x509.HostnameError{}, ErrClassTLS},
		{"tls invalid", x509.CertificateInvalidError{}, ErrClassTLS},
		{"scheme", http.ErrSchemeMismatch, ErrClassTLS},
		{"other", io.EOF, ErrClassOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyError(tc.err); got != tc.want {
				t.Fatalf("%s", got)
			}
		})
	}
}

func TestHTTPBodyBoundAndNoProxy(t *testing.T) {
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxyCalls.Add(1); w.WriteHeader(502) }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	// This handler never finishes its body. Returning after 4 KiB demonstrates
	// that the engine does not wait for EOF or consume the remaining stream.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(501)
			return
		}
		w.WriteHeader(200)
		_, _ = io.WriteString(w, strings.Repeat("a", 4096))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	m := New(Config{Lookup: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }})
	r := m.probeOne(context.Background(), Target{ID: "bounded", Kind: KindHTTP, Target: "http://probe.invalid:" + port})
	if r.State != StateUp || proxyCalls.Load() != 0 {
		t.Fatalf("%+v proxy=%d", r, proxyCalls.Load())
	}
}

func TestConnectDNSAndHandshakeFailures(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	m := New(Config{})
	if r := m.probeOne(context.Background(), Target{ID: "closed", Kind: KindTCP, Target: addr}); r.ErrorClass != ErrClassConnect {
		t.Fatalf("%+v", r)
	}
	m = New(Config{Lookup: func(context.Context, string) ([]net.IP, error) { return nil, &net.DNSError{IsNotFound: true} }})
	if r := m.probeOne(context.Background(), Target{ID: "dns", Kind: KindTLS, Target: "missing.invalid:443"}); r.ErrorClass != ErrClassDNS {
		t.Fatalf("%+v", r)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer server.Close()
	if r := New(Config{}).probeOne(context.Background(), Target{ID: "plain", Kind: KindTLS, Target: strings.TrimPrefix(server.URL, "http://")}); r.State != StateDown {
		t.Fatalf("%+v", r)
	}
}
