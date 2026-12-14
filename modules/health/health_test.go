package health

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPAndTCPProbes(t *testing.T) {
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Method == http.MethodHead {
			w.WriteHeader(405)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	m := New(Config{Now: func() time.Time { return now }})
	results := m.probeAll(context.Background(), []Target{
		{ID: "http", Kind: KindHTTP, Target: server.URL, ExpectedStatus: 204},
		{ID: "tcp", Kind: KindTCP, Target: strings.TrimPrefix(server.URL, "http://")},
	})
	for _, r := range results {
		if r.State != StateUp || r.CheckedAt != now.Format(time.RFC3339) || r.NotAfter != "" {
			t.Fatalf("unexpected result: %+v", r)
		}
	}
	if results[0].HTTPStatus != 204 || strings.Join(methods, ",") != "HEAD,GET" {
		t.Fatalf("status/methods: %+v %v", results, methods)
	}
}

func TestProbePolicy(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://redirect.invalid/")
		w.WriteHeader(302)
	}))
	defer redirect.Close()
	m := New(Config{Lookup: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("169.254.169.254")}, nil }})
	for _, tc := range []struct{ name, kind, target, class string }{
		{"redirect", KindHTTP, redirect.URL, ErrClassStatusMismatch},
		{"credentials", KindHTTP, "http://user:pass@example.com", ErrClassInvalid},
		{"scheme", KindHTTP, "file:///tmp/test", ErrClassInvalid},
		{"literal", KindHTTP, "http://169.254.169.254", ErrClassBlocked},
		{"tcp metadata", KindTCP, "169.254.169.254:80", ErrClassBlocked},
		{"tcp mapped", KindTCP, "[::ffff:169.254.169.254]:80", ErrClassBlocked},
		{"tcp zone", KindTCP, "[fe80::1%eth0]:80", ErrClassBlocked},
		{"tcp dns", KindTCP, "blocked.invalid:80", ErrClassBlocked},
		{"http dns", KindHTTP, "http://blocked.invalid", ErrClassBlocked},
		{"tls dns", KindTLS, "blocked.invalid:443", ErrClassBlocked},
		{"missing port", KindTCP, "example.com", ErrClassInvalid},
		{"bad port", KindTLS, "example.com:0", ErrClassInvalid},
		{"bad host", KindTCP, "user@example.com:80", ErrClassInvalid},
		{"bad kind", "unknown", "example.com:80", ErrClassInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := m.probeOne(context.Background(), Target{ID: "safe-id", Kind: tc.kind, Target: tc.target})
			if r.State != StateDown || r.ErrorClass != tc.class {
				t.Fatalf("got %+v want %s", r, tc.class)
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), tc.target) {
				t.Fatal("target leaked")
			}
		})
	}
}

func TestHandlerValidation(t *testing.T) {
	m := New(Config{ModuleToken: "test-token"})
	for _, tc := range []struct {
		name, method, path, body, token string
		status                          int
	}{
		{"token", "GET", "/manifest", "", "", 401},
		{"manifest", "GET", "/manifest", "", "test-token", 200},
		{"healthz", "GET", "/healthz", "", "test-token", 200},
		{"method manifest", "POST", "/manifest", "", "test-token", 405},
		{"method health", "POST", "/healthz", "", "test-token", 405},
		{"method probe", "GET", "/v1/probe", "", "test-token", 405},
		{"empty", "POST", "/v1/probe", `{"targets":[]}`, "test-token", 200},
		{"json", "POST", "/v1/probe", `{`, "test-token", 400},
		{"unknown", "POST", "/v1/probe", `{"extra":true}`, "test-token", 400},
		{"trailing", "POST", "/v1/probe", `{"targets":[]} {}`, "test-token", 400},
		{"body", "POST", "/v1/probe", strings.Repeat(" ", 1<<20) + `{}`, "test-token", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("X-Synapse-Module-Token", tc.token)
			rec := httptest.NewRecorder()
			m.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("got %d %s", rec.Code, rec.Body.String())
			}
			if tc.name == "manifest" && !strings.Contains(rec.Body.String(), `"rights":[]`) {
				t.Fatal(rec.Body.String())
			}
			if tc.name == "empty" && strings.TrimSpace(rec.Body.String()) != `{"ok":true,"results":[]}` {
				t.Fatal(rec.Body.String())
			}
		})
	}
	cases := [][]Target{
		{{ID: "", Kind: KindHTTP}}, {{ID: strings.Repeat("a", 65), Kind: KindHTTP}},
		{{ID: "a", Kind: "unknown"}}, {{ID: "a", Kind: KindHTTP, ExpectedStatus: 99}},
		{{ID: "a", Kind: KindHTTP, ExpectedStatus: 600}}, {{ID: "a", Kind: KindHTTP}, {ID: "a", Kind: KindTCP}},
	}
	many := make([]Target, 51)
	for i := range many {
		many[i] = Target{ID: fmt.Sprint(i), Kind: KindTCP}
	}
	cases = append(cases, many)
	for i, targets := range cases {
		t.Run(fmt.Sprint("batch", i), func(t *testing.T) {
			raw, _ := json.Marshal(ProbeRequest{Targets: targets})
			req := httptest.NewRequest("POST", "/v1/probe", strings.NewReader(string(raw)))
			req.Header.Set("X-Synapse-Module-Token", "test-token")
			rec := httptest.NewRecorder()
			m.Handler().ServeHTTP(rec, req)
			if rec.Code != 400 {
				t.Fatalf("got %d", rec.Code)
			}
		})
	}
}
