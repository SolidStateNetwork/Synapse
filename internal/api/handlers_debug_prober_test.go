package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type apiRTFunc func(*http.Request) (*http.Response, error)

func (f apiRTFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHTTPGatewayDebugProberDisablesProxyAndHonorsCustomTransport(t *testing.T) {
	const tok = "syn_internal_prober_noproxy_32chars_ok"
	callerClient := &http.Client{Timeout: 40 * time.Millisecond}

	for _, tc := range []struct {
		name string
		cli  *http.Client
	}{
		{"nil_client", nil},
		{"client_without_transport", callerClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prober := NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{
				BaseURL:     "http://core-gateway.invalid:8082",
				TokenGetter: func() (string, error) { return tok, nil },
				HTTPClient:  tc.cli,
			})
			tr, ok := prober.client.Transport.(*http.Transport)
			if !ok || tr == nil || tr.Proxy != nil {
				t.Fatalf("expected *http.Transport with Proxy==nil, got %T (%v)", prober.client.Transport, tr)
			}
			if tc.cli != nil && tc.cli.Transport != nil {
				t.Fatal("NewHTTPGatewayDebugProber mutated caller HTTPClient.Transport")
			}

			var proxyHits atomic.Int32
			spyProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				proxyHits.Add(1)
				w.WriteHeader(http.StatusTeapot)
			}))
			t.Cleanup(spyProxy.Close)
			t.Setenv("HTTP_PROXY", spyProxy.URL)
			t.Setenv("http_proxy", spyProxy.URL)

			st := prober.ProbeDebug(context.Background())
			if st.Reachable || st.ErrorClass != "unreachable" {
				t.Fatalf("expected unreachable, got %+v", st)
			}
			if proxyHits.Load() != 0 {
				t.Fatalf("spy HTTP_PROXY received %d request(s); expected 0", proxyHits.Load())
			}
		})
	}

	var customHits atomic.Int32
	customProber := NewHTTPGatewayDebugProber(HTTPGatewayDebugProberConfig{
		BaseURL:     "http://core-gateway.invalid:8082",
		TokenGetter: func() (string, error) { return tok, nil },
		HTTPClient: &http.Client{
			Transport: apiRTFunc(func(r *http.Request) (*http.Response, error) {
				customHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"nodes":[{"online":true}]}`)),
					Request:    r,
				}, nil
			}),
		},
	})
	st := customProber.ProbeDebug(context.Background())
	if !st.Reachable || st.ConnectedNodes != 1 || customHits.Load() != 1 {
		t.Fatalf("expected custom transport hit (st=%+v hits=%d)", st, customHits.Load())
	}
}
