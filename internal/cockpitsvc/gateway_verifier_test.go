package cockpitsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateGatewayBaseURLGuards(t *testing.T) {
	bad := []struct {
		raw      string
		loopback bool
	}{
		{"", true},
		{" http://127.0.0.1:4000", true},
		{"http://127.0.0.1:4000", false},
		{"http://127.0.0.2:4000", true},
		{"http://example.invalid:4000", true},
		{"https://user:pass@example.invalid", false},
		{"https://example.invalid#frag", false},
		{"https://example.invalid?key=abc", false},
		{"https://example.invalid?", false},
		{"https://localhost./v1", true},
		{"https://[::ffff:127.0.0.1]:4000", true},
		{"https://[::ffff:7f00:1]:4000", true},
		{"https://[fe80::1%eth0]:4000", true},
		{"ftp://example.invalid", true},
		{"https://example.invalid/\n", false},
	}
	for _, tc := range bad {
		if _, _, err := ValidateGatewayBaseURL(tc.raw, tc.loopback); err == nil {
			t.Errorf("expected %q (loopback=%v) rejected", tc.raw, tc.loopback)
		}
	}
	if _, reqLB, err := ValidateGatewayBaseURL("http://localhost:4000", true); err != nil || !reqLB {
		t.Fatalf("expected loopback localhost ok, got reqLB=%v err=%v", reqLB, err)
	}
	if _, reqLB, err := ValidateGatewayBaseURL("https://localhost:4000", false); err != nil || !reqLB {
		t.Fatalf("expected https localhost requireLoopback=true, got reqLB=%v err=%v", reqLB, err)
	}
	if _, reqLB, err := ValidateGatewayBaseURL("https://169.254.169.254/latest", false); err == nil || reqLB {
		t.Fatalf("expected link-local metadata IP blocked, got reqLB=%v err=%v", reqLB, err)
	}
	if _, reqLB, err := ValidateGatewayBaseURL("https://gateway.example.invalid", false); err != nil || reqLB {
		t.Fatalf("expected normal https ok, got reqLB=%v err=%v", reqLB, err)
	}
}

func TestProbeGatewaySuccessAndSecretClearing(t *testing.T) {
	const testKey = "sk-test-synthetic-value-0001"
	var sawAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+testKey {
			sawAuth = true
		}
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			w.WriteHeader(http.StatusOK)
			models := make([]map[string]string, 0, 20)
			for i := 19; i >= 0; i-- {
				models = append(models, map[string]string{"id": fmt.Sprintf("model-%02d", i)})
			}
			// Duplicates and unsafe/secret-like entries must be filtered out.
			models = append(models,
				map[string]string{"id": "model-01"},
				map[string]string{"id": "bad model id"},
				map[string]string{"id": testKey},
			)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": models})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	keyBytes := []byte(testKey)
	res := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind:              GatewayKindLiteLLM,
		BaseURL:           srv.URL,
		APIKey:            keyBytes,
		TimeoutMS:         500, // clamped to 1000
		AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{})
	if !res.OK || !res.Reachable || !sawAuth || res.ErrorClass != ErrClassNone {
		t.Fatalf("unexpected probe result: %+v sawAuth=%v", res, sawAuth)
	}
	if res.ModelCount != 20 || len(res.ModelIDs) != MaxModelIDs || res.ModelIDs[0] != "model-00" {
		t.Fatalf("unexpected model list: count=%d len=%d first=%v", res.ModelCount, len(res.ModelIDs), res.ModelIDs)
	}
	for _, b := range keyBytes {
		if b != 0 {
			t.Fatal("expected APIKey slice cleared via defer clear")
		}
	}
}

func TestProbeGatewayErrorClassesAndDNSLoopbackPin(t *testing.T) {
	// Invalid kind / target
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{Kind: "other", BaseURL: "https://example.invalid"}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassInvalidRequest {
		t.Fatalf("bad kind: %+v", r)
	}
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{Kind: GatewayKindBifrost, BaseURL: "http://example.invalid"}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassInvalidTarget {
		t.Fatalf("bad target: %+v", r)
	}

	// Redirect blocked
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer redirSrv.Close()
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind: GatewayKindBifrost, BaseURL: redirSrv.URL, AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassRedirectBlocked || r.OK {
		t.Fatalf("expected redirect_blocked: %+v", r)
	}

	// Auth error on /models (401 -> auth_error, reachable=true)
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer authSrv.Close()
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind: GatewayKindLiteLLM, BaseURL: authSrv.URL, AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassAuthError || !r.Reachable || r.OK {
		t.Fatalf("expected auth_error: %+v", r)
	}

	// Oversized /v1/models body -> response_too_large
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(strings.Repeat("x", MaxGatewayRespBytes+16)))
	}))
	defer bigSrv.Close()
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind: GatewayKindLiteLLM, BaseURL: bigSrv.URL, AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassResponseTooLarge {
		t.Fatalf("expected response_too_large: %+v", r)
	}

	// Bad JSON on /v1/models -> bad_response
	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(`{not-json`))
	}))
	defer badJSONSrv.Close()
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind: GatewayKindLiteLLM, BaseURL: badJSONSrv.URL, AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassBadResponse {
		t.Fatalf("expected bad_response: %+v", r)
	}

	// Rate limited on /health -> rate_limited
	rlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer rlSrv.Close()
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind: GatewayKindLiteLLM, BaseURL: rlSrv.URL, AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassRateLimited {
		t.Fatalf("expected rate_limited: %+v", r)
	}

	// Mixed DNS answer for localhost containing non-loopback IP is blocked.
	rBlocked := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind:              GatewayKindLiteLLM,
		BaseURL:           "http://localhost:4000",
		AllowLoopbackHTTP: true,
		TimeoutMS:         99999, // clamped to 15000
	}, GatewayVerifierConfig{
		Lookup: func(_ context.Context, _ string) ([]net.IP, error) {
			return []net.IP{net.IPv4(127, 0, 0, 1), net.ParseIP("93.184.216.34")}, nil
		},
	})
	if rBlocked.ErrorClass != ErrClassBlockedAddress || rBlocked.OK {
		t.Fatalf("expected mixed DNS blocked_address, got %+v", rBlocked)
	}

	// 16-byte IPv4-in-IPv6 loopback slice from net.IPv4 is unmapped and permitted.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini"}]}`))
	}))
	defer okSrv.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(okSrv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	rUnmapped := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind:              GatewayKindLiteLLM,
		BaseURL:           "http://localhost:" + port,
		AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{
		Lookup: func(_ context.Context, _ string) ([]net.IP, error) {
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		},
	})
	if !rUnmapped.OK || rUnmapped.ModelCount != 1 {
		t.Fatalf("expected unmapped 127.0.0.1 DNS loopback success, got %+v", rUnmapped)
	}

	// Control character in API key yields invalid_request.
	if r := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind:              GatewayKindLiteLLM,
		BaseURL:           okSrv.URL,
		APIKey:            []byte("bad\r\nheader"),
		AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{}); r.ErrorClass != ErrClassInvalidRequest {
		t.Fatalf("expected invalid_request on header control char, got %+v", r)
	}

	// Non-HTTP error classes and IP helpers.
	if classifyHTTPStatus(http.StatusFound) != ErrClassRedirectBlocked || classifyHTTPStatus(http.StatusInternalServerError) != ErrClassUpstreamError {
		t.Fatal("unexpected classifyHTTPStatus result")
	}
	if classifyTransportErr(context.DeadlineExceeded) != ErrClassTimeout {
		t.Fatal("expected timeout error class")
	}
	if classifyTransportErr(errGatewayRedirect) != ErrClassRedirectBlocked {
		t.Fatal("expected redirect_blocked error class")
	}
	if classifyTransportErr(errTLSFixture("x509: certificate signed by unknown authority")) != ErrClassTLSError {
		t.Fatal("expected tls_error class")
	}
	if classifyTransportErr(errTLSFixture("connection reset")) != ErrClassUpstreamError {
		t.Fatal("expected upstream_error class")
	}
	if !isStrictLoopbackIP(net.ParseIP("::1")) || isStrictLoopbackIP(net.ParseIP("127.0.0.2")) || isStrictLoopbackIP(net.ParseIP("10.0.0.1")) {
		t.Fatal("unexpected isStrictLoopbackIP result")
	}
	if isAllowedGatewayIP(net.ParseIP("169.254.169.254"), false) || !isAllowedGatewayIP(net.ParseIP("10.0.0.1"), false) || isAllowedGatewayIP(net.ParseIP("10.0.0.1"), true) {
		t.Fatal("unexpected isAllowedGatewayIP result")
	}
	if FormatMicroUSD(-1_234_567) != "-1.234567" {
		t.Fatal("unexpected negative FormatMicroUSD")
	}

	// Empty DNS answer returns non-nil DNSError (never nil, nil).
	rEmptyDNS := ProbeGateway(context.Background(), GatewayProbeRequest{
		Kind:              GatewayKindLiteLLM,
		BaseURL:           "http://localhost:4000",
		AllowLoopbackHTTP: true,
	}, GatewayVerifierConfig{
		Lookup: func(_ context.Context, _ string) ([]net.IP, error) {
			return nil, nil
		},
	})
	if rEmptyDNS.OK || rEmptyDNS.ErrorClass != ErrClassUpstreamError {
		t.Fatalf("expected upstream_error on empty DNS result, got %+v", rEmptyDNS)
	}

	// Missing or null "data" array in /v1/models yields bad_response.
	for _, body := range []string{`{}`, `{"data":null}`} {
		if _, _, ok := parseSanitizedModelIDs([]byte(body)); ok {
			t.Fatalf("expected parseSanitizedModelIDs(%s) to reject missing/null data", body)
		}
	}
}

type errTLSFixture string

func (e errTLSFixture) Error() string { return string(e) }
