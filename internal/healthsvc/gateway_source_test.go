package healthsvc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

func TestNewGatewayHostSourceValidation(t *testing.T) {
	tokFn := func() (string, error) { return strings.Repeat("t", 32), nil }

	badURLs := []string{
		"",
		"   ",
		"ftp://127.0.0.1:8082",
		"http://",
		"http://user:pass@127.0.0.1:8082",
		"http://127.0.0.1:8082?token=secret",
		"http://127.0.0.1:8082#frag",
	}
	for _, u := range badURLs {
		if _, err := NewGatewayHostSource(GatewayHostSourceConfig{BaseURL: u, TokenGetter: tokFn}); err == nil {
			t.Fatalf("expected error for BaseURL %q", u)
		}
	}
	if _, err := NewGatewayHostSource(GatewayHostSourceConfig{BaseURL: "http://127.0.0.1:8082", TokenGetter: nil}); err == nil {
		t.Fatal("expected error for nil TokenGetter")
	}
}

func TestGatewayHostSourceParsesNodesServicesContainersClampingAndClockFallback(t *testing.T) {
	const expectedToken = "0123456789abcdef0123456789abcdef"
	fixedNow := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/nodes" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get(projects.InternalTokenHeader) != expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"nodes": [
				{
					"node_id": "",
					"online": true,
					"last_heartbeat": {"cpu_percent": 10, "timestamp_unix": 1765890000}
				},
				{
					"node_id": "no-heartbeat-node",
					"hostname": "booting",
					"os_arch": "linux/amd64",
					"online": true,
					"last_heartbeat": null
				},
				{
					"node_id": "../bad-id",
					"online": true,
					"last_heartbeat": {"cpu_percent": 10, "timestamp_unix": 1765890000}
				},
				{
					"node_id": "edge-node-01",
					"remote_addr": "198.51.100.42:54321",
					"online": true,
					"last_heartbeat": {
						"hostname": "edge-01\r\n",
						"os_arch": "linux/amd64",
						"cpu_percent": 33.5,
						"ram_percent": 105.4,
						"ram_used_bytes": 2147483648,
						"ram_total_bytes": 4294967296,
						"disk_percent": -2.5,
						"disk_used_bytes": -10,
						"disk_total_bytes": 80000000000,
						"timestamp_unix": 1765890000,
						"services": [
							{"service_id": "s1", "name": "traefik", "port": 443, "healthy": true, "latency_ms": 2, "container_name": "edge-traefik"},
							{"service_id": "s2", "name": "api", "port": 8080, "healthy": false, "latency_ms": 0, "container_name": "edge-api"},
							{"service_id": "s3", "name": "sshd", "port": 22, "healthy": true, "latency_ms": 1, "process_name": "sshd"}
						]
					}
				},
				{
					"node_id": "clock-fallback-node",
					"hostname": "top-level-host",
					"os_arch": "linux/arm64",
					"online": false,
					"last_heartbeat": {
						"cpu_percent": 12.0,
						"ram_percent": 40.0,
						"disk_percent": 50.0,
						"timestamp_unix": 0,
						"services": []
					}
				}
			]
		}`))
	}))
	defer srv.Close()

	src, err := NewGatewayHostSource(GatewayHostSourceConfig{
		BaseURL:     srv.URL + "/",
		TokenGetter: func() (string, error) { return expectedToken, nil },
		Clock:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewGatewayHostSource: %v", err)
	}

	snaps, err := src.FetchHostSnapshots(context.Background())
	if err != nil {
		t.Fatalf("FetchHostSnapshots: %v", err)
	}
	if len(snaps) != 2 {
		t.Fatalf("expected 2 valid snapshots (skipping empty, nil-heartbeat, and invalid ID), got %d: %+v", len(snaps), snaps)
	}

	edge := snaps[0]
	wantTS := time.Unix(1765890000, 0).UTC().Format(time.RFC3339)
	if edge.NodeID != "edge-node-01" || edge.TS != wantTS || !edge.Online {
		t.Fatalf("unexpected edge identity/ts: %+v (wantTS=%s)", edge, wantTS)
	}
	if edge.CPUPercent != 33.5 || edge.RAMPercent != 100.0 || edge.DiskPercent != 0.0 || edge.DiskUsedBytes != 0 {
		t.Fatalf("clamping failed on edge snapshot: %+v", edge)
	}
	if edge.ServicesTotal != 3 || edge.ServicesHealthy != 2 || edge.ContainersTotal != 2 || edge.ContainersHealthy != 1 {
		t.Fatalf("service/container counts mismatch: %+v", edge)
	}
	if edge.Hostname != "edge-01" || edge.OSArch != "linux/amd64" {
		t.Fatalf("unexpected hostname/os_arch sanitization: %+v", edge)
	}

	fb := snaps[1]
	if fb.NodeID != "clock-fallback-node" || fb.TS != fixedNow.Format(time.RFC3339) || fb.Online {
		t.Fatalf("clock fallback mismatch: %+v", fb)
	}
	if fb.Hostname != "top-level-host" || fb.OSArch != "linux/arm64" {
		t.Fatalf("top-level hostname/os_arch fallback mismatch: %+v", fb)
	}
}

func TestGatewayHostSourceResilienceStatusRedirectTimeoutSizeAndMalformedJSON(t *testing.T) {
	var mode atomic.Int32
	var redirectFollowed atomic.Bool

	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectFollowed.Store(true)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"nodes":[]}`))
	}))
	defer redirectTarget.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1: // 401 Unauthorized
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case 2: // 500 Internal Server Error
			http.Error(w, "boom", http.StatusInternalServerError)
		case 3: // 302 Redirect (must NOT be followed)
			http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
		case 4: // Malformed JSON
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"nodes":[broken`))
		case 5: // Top-level null
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`null`))
		case 6: // Oversized > 2 MiB body
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"nodes":[{"node_id":"x","pad":"`))
			_, _ = w.Write(bytes.Repeat([]byte("a"), MaxGatewayBodyBytes+32))
			_, _ = w.Write([]byte(`"}]}`))
		case 7: // Slow response exceeding client timeout
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
			}
		default: // Empty valid list
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"nodes":[]}`))
		}
	}))
	defer srv.Close()

	src, err := NewGatewayHostSource(GatewayHostSourceConfig{
		BaseURL:     srv.URL,
		TokenGetter: func() (string, error) { return strings.Repeat("k", 32), nil },
		HTTPClient:  &http.Client{Timeout: 80 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("NewGatewayHostSource: %v", err)
	}

	// Mode 0: empty valid list returns non-nil empty slice.
	snaps, err := src.FetchHostSnapshots(context.Background())
	if err != nil || snaps == nil || len(snaps) != 0 {
		t.Fatalf("empty nodes = %#v, %v", snaps, err)
	}

	for _, m := range []int32{1, 2, 3, 4, 5, 6, 7} {
		mode.Store(m)
		if _, err := src.FetchHostSnapshots(context.Background()); err == nil {
			t.Fatalf("mode %d: expected error, got nil", m)
		}
	}
	if redirectFollowed.Load() {
		t.Fatal("GatewayHostSource must never follow HTTP redirects")
	}

	// TokenGetter error surfaces cleanly without issuing HTTP requests.
	badTokSrc, err := NewGatewayHostSource(GatewayHostSourceConfig{
		BaseURL:     srv.URL,
		TokenGetter: func() (string, error) { return "", errors.New("token file missing") },
	})
	if err != nil {
		t.Fatalf("NewGatewayHostSource badTok: %v", err)
	}
	if _, err := badTokSrc.FetchHostSnapshots(context.Background()); err == nil {
		t.Fatal("expected error when TokenGetter fails")
	}
}

type gwRTFunc func(*http.Request) (*http.Response, error)

func (f gwRTFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestGatewayHostSourceDisablesProxyAndHonorsCustomTransport(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef"
	callerClient := &http.Client{Timeout: 80 * time.Millisecond}

	for _, tc := range []struct {
		name string
		cli  *http.Client
	}{
		{"nil_client", nil},
		{"client_without_transport", callerClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := NewGatewayHostSource(GatewayHostSourceConfig{
				BaseURL:     "http://core-gateway.invalid:8082",
				TokenGetter: func() (string, error) { return tok, nil },
				HTTPClient:  tc.cli,
			})
			if err != nil {
				t.Fatalf("NewGatewayHostSource: %v", err)
			}
			tr, ok := src.client.Transport.(*http.Transport)
			if !ok || tr == nil || tr.Proxy != nil {
				t.Fatalf("expected *http.Transport with Proxy==nil, got %T (%v)", src.client.Transport, tr)
			}
			if tc.cli != nil && tc.cli.Transport != nil {
				t.Fatal("NewGatewayHostSource mutated caller HTTPClient.Transport")
			}

			var proxyHits atomic.Int32
			spyProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				proxyHits.Add(1)
				w.WriteHeader(http.StatusTeapot)
			}))
			t.Cleanup(spyProxy.Close)
			t.Setenv("HTTP_PROXY", spyProxy.URL)
			t.Setenv("http_proxy", spyProxy.URL)

			if _, err := src.FetchHostSnapshots(context.Background()); err == nil {
				t.Fatal("expected error for unreachable host")
			}
			if proxyHits.Load() != 0 {
				t.Fatalf("spy HTTP_PROXY received %d request(s); expected 0", proxyHits.Load())
			}
		})
	}

	var customHits atomic.Int32
	srcCustom, err := NewGatewayHostSource(GatewayHostSourceConfig{
		BaseURL:     "http://core-gateway.invalid:8082",
		TokenGetter: func() (string, error) { return tok, nil },
		HTTPClient: &http.Client{
			Transport: gwRTFunc(func(r *http.Request) (*http.Response, error) {
				customHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"nodes":[]}`)),
					Request:    r,
				}, nil
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcCustom.FetchHostSnapshots(context.Background()); err != nil || customHits.Load() != 1 {
		t.Fatalf("expected custom transport hit (err=%v hits=%d)", err, customHits.Load())
	}
}
