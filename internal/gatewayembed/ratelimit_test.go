package gatewayembed

import (
	"bytes"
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

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

type spyBodyReader struct {
	reads atomic.Int64
	data  []byte
	pos   int
}

func (s *spyBodyReader) Read(p []byte) (int, error) {
	s.reads.Add(1)
	if s.pos >= len(s.data) {
		return 0, io.EOF
	}
	n := copy(p, s.data[s.pos:])
	s.pos += n
	return n, nil
}

type blockingBodyReader struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingBodyReader) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return 0, io.EOF
}

func newTestEnrollMuxWithGuard(t *testing.T, guard *csrBootstrapGuard) (*pki.Authority, *hub.Hub, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	auth, err := pki.NewAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	nh := hub.NewHub(dir + "/projects")
	t.Cleanup(func() { _ = nh.Close() })
	started := time.Now().UTC().Add(-5 * time.Second)
	var tokenMu sync.RWMutex
	enrollH := buildEnrollmentMuxWithGuard(auth, nh, &tokenMu, "", "v2.5.1", started, func() int { return 18443 }, guard)
	return auth, nh, enrollH
}

func TestCSRBootstrapGuardSlidingWindowSpoofAndNoIPInErrors(t *testing.T) {
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	guard := newCSRBootstrapGuard(3, 4, 8, clock)
	_, nh, enrollH := newTestEnrollMuxWithGuard(t, guard)

	// 1. GET returns 405 without consuming rate-limit budget.
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap/csr", nil)
		req.RemoteAddr = "198.51.100.10:40000"
		rec := httptest.NewRecorder()
		enrollH.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET csr iter %d: got %d, want 405", i, rec.Code)
		}
	}

	// 2. First 3 POST requests from same IP across varying source ports & spoofed XFF/X-Real-IP reach decoder (400).
	for i, port := range []string{"40001", "40002", "40003"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader(`{}`))
		req.RemoteAddr = "198.51.100.10:" + port
		req.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('1'+i)))
		req.Header.Set("X-Real-IP", "203.0.113.99")
		rec := httptest.NewRecorder()
		enrollH.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("request %d: got %d, want 400", i, rec.Code)
		}
	}

	// 3. 4th request (even with spoofed headers and IPv4-mapped IPv6 RemoteAddr) is rejected 429 BEFORE reading body.
	spy := &spyBodyReader{data: []byte(`{"join_token":"x","node_id":"n1"}`)}
	req4 := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", spy)
	req4.RemoteAddr = "[::ffff:198.51.100.10]:40004"
	req4.Header.Set("X-Forwarded-For", "192.0.2.77")
	req4.Header.Set("X-Real-IP", "192.0.2.78")
	rec4 := httptest.NewRecorder()
	enrollH.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusTooManyRequests {
		t.Fatalf("4th request: got %d (%s), want 429", rec4.Code, rec4.Body.String())
	}
	if spy.reads.Load() != 0 {
		t.Fatalf("rate-limited request read %d chunks from body; expected 0 pre-verification reads", spy.reads.Load())
	}
	if ra := rec4.Header().Get("Retry-After"); ra != "60" {
		t.Fatalf("Retry-After = %q, want 60", ra)
	}
	if cc := rec4.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var resp tunnelv1.CSRBootstrapResponse
	if err := json.Unmarshal(rec4.Body.Bytes(), &resp); err != nil || resp.Success || resp.Error != "too many bootstrap requests" {
		t.Fatalf("unexpected 429 body: %s (err=%v)", rec4.Body.String(), err)
	}
	if strings.Contains(rec4.Body.String(), "198.51.100.10") || strings.Contains(rec4.Body.String(), "203.0.113.") {
		t.Fatalf("429 response leaked IP literal: %s", rec4.Body.String())
	}
	for _, ev := range nh.GetDebugEvents() {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), "198.51.100.10") {
			t.Fatalf("hub event leaked client IP literal: %s", string(raw))
		}
	}

	// 4. Advance clock past window -> same client IP is allowed again.
	advance(DefaultCSRRateLimitWindow + time.Second)
	reqAfter := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader(`{}`))
	reqAfter.RemoteAddr = "198.51.100.10:40005"
	recAfter := httptest.NewRecorder()
	enrollH.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusBadRequest {
		t.Fatalf("post-window request: got %d, want 400", recAfter.Code)
	}
}

func TestCSRClientKeyCanonicalizationAndBoundedEviction(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		want       string
	}{
		{"ipv4_with_port", "198.51.100.10:54321", "198.51.100.10"},
		{"ipv4_bare", "198.51.100.10", "198.51.100.10"},
		{"ipv4_mapped_ipv6", "[::ffff:198.51.100.10]:5555", "198.51.100.10"},
		{"ipv6_global_a", "[2001:db8:abcd:12::1]:1000", "2001:db8:abcd:12::/64"},
		{"ipv6_global_b", "[2001:db8:abcd:12::9999]:2000", "2001:db8:abcd:12::/64"},
		{"ipv6_loopback", "[::1]:1000", "::1"},
		{"malformed", "not-an-ip-address:9999", "unknown"},
		{"empty", "", "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", nil)
			req.RemoteAddr = tc.remoteAddr
			req.Header.Set("X-Forwarded-For", "192.0.2.1")
			if got := extractCSRClientKey(req); got != tc.want {
				t.Fatalf("extractCSRClientKey(%q) = %q, want %q", tc.remoteAddr, got, tc.want)
			}
		})
	}

	// Bounded map eviction: expired entries pruned first, then oldest-lastSeen active entry evicted.
	now := time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	g := newCSRBootstrapGuard(2, 4, 4, clock)

	if ok, _ := g.allowIP("198.51.100.1"); !ok {
		t.Fatal("expected ip1 allowed")
	}
	now = now.Add(2 * time.Second)
	if ok, _ := g.allowIP("198.51.100.2"); !ok {
		t.Fatal("expected ip2 allowed")
	}
	now = now.Add(2 * time.Second)
	if ok, _ := g.allowIP("198.51.100.3"); !ok {
		t.Fatal("expected ip3 allowed")
	}
	now = now.Add(2 * time.Second)
	if ok, _ := g.allowIP("198.51.100.4"); !ok {
		t.Fatal("expected ip4 allowed")
	}
	// All 4 buckets are active; inserting ip5 must evict ip1 (oldest lastSeen) and stay <= 4.
	now = now.Add(2 * time.Second)
	if ok, _ := g.allowIP("198.51.100.5"); !ok {
		t.Fatal("expected ip5 allowed")
	}
	g.mu.Lock()
	if len(g.buckets) != 4 {
		g.mu.Unlock()
		t.Fatalf("bucket count = %d, want <= 4", len(g.buckets))
	}
	if _, stillHasOldest := g.buckets["198.51.100.1"]; stillHasOldest {
		g.mu.Unlock()
		t.Fatal("expected oldest bucket 198.51.100.1 to be evicted")
	}
	g.mu.Unlock()

	// Expire ip2..ip5 and insert ip6 -> expired entries pruned first.
	now = now.Add(DefaultCSRRateLimitWindow + 10*time.Second)
	if ok, _ := g.allowIP("198.51.100.6"); !ok {
		t.Fatal("expected ip6 allowed after expiry")
	}
	g.mu.Lock()
	if len(g.buckets) != 1 {
		g.mu.Unlock()
		t.Fatalf("expected expired buckets pruned down to 1, got %d", len(g.buckets))
	}
	g.mu.Unlock()
}

func TestCSRBootstrapConcurrencyCapAndStartValidation(t *testing.T) {
	guard := newCSRBootstrapGuard(20, 2, 16, nil)
	_, _, enrollH := newTestEnrollMuxWithGuard(t, guard)

	b1 := &blockingBodyReader{started: make(chan struct{}), release: make(chan struct{})}
	b2 := &blockingBodyReader{started: make(chan struct{}), release: make(chan struct{})}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", b1)
		req.RemoteAddr = "198.51.100.21:1001"
		rec := httptest.NewRecorder()
		enrollH.ServeHTTP(rec, req)
	}()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", b2)
		req.RemoteAddr = "198.51.100.22:1002"
		rec := httptest.NewRecorder()
		enrollH.ServeHTTP(rec, req)
	}()
	<-b1.started
	<-b2.started

	// 3rd concurrent request from a distinct IP must immediately receive 429 with Retry-After: 1 without reading body.
	spy := &spyBodyReader{data: []byte(`{"join_token":"x"}`)}
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", spy)
	req3.RemoteAddr = "198.51.100.23:1003"
	rec3 := httptest.NewRecorder()
	enrollH.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests || rec3.Header().Get("Retry-After") != "1" {
		close(b1.release)
		close(b2.release)
		wg.Wait()
		t.Fatalf("3rd concurrent CSR: got %d Retry-After=%q, want 429 Retry-After=1", rec3.Code, rec3.Header().Get("Retry-After"))
	}
	if spy.reads.Load() != 0 {
		t.Fatalf("concurrency-capped request read body %d times", spy.reads.Load())
	}
	if strings.Contains(rec3.Body.String(), "198.51.100.23") {
		t.Fatalf("concurrency-capped 429 leaked IP: %s", rec3.Body.String())
	}

	close(b1.release)
	close(b2.release)
	wg.Wait()

	// After slots are released, a subsequent request reaches JSON decoder (400).
	reqAfter := httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader([]byte(`{}`)))
	reqAfter.RemoteAddr = "198.51.100.23:1004"
	recAfter := httptest.NewRecorder()
	enrollH.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusBadRequest {
		t.Fatalf("post-release request: got %d, want 400", recAfter.Code)
	}

	// Start() rejects negative limits cleanly with ErrInvalidConfig.
	for _, cfg := range []Config{
		{DataDir: t.TempDir(), CSRRateLimitPerMin: -1},
		{DataDir: t.TempDir(), CSRMaxConcurrent: -1},
	} {
		if _, err := Start(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Start(%+v): got err=%v, want ErrInvalidConfig", cfg, err)
		}
	}
}
