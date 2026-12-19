package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

type stubGatewayDebugProber struct{}

func (stubGatewayDebugProber) ProbeDebug(context.Context) GatewayDebugStatus {
	return GatewayDebugStatus{Configured: true, Reachable: true, ConnectedNodes: 2}
}

func setupMCPTestServer(t *testing.T) (*apiTestHarness, *aisvc.Service, *http.Cookie, string, *http.Cookie, string) {
	t.Helper()
	h := newAPITestHarness(t)
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	aiSvc, err := aisvc.New(aisvc.Config{
		Store:   h.store,
		Audit:   h.audit,
		Outbox:  ob,
		Secrets: v,
		Clock:   func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.AI = aiSvc
	h.server.deps.Secrets = v
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	return h, aiSvc, adminCookie, adminCSRF, opCookie, opCSRF
}

func TestMCPHTTPAuthMatrixAndRateLimit(t *testing.T) {
	h, aiSvc, adminCookie, adminCSRF, opCookie, opCSRF := setupMCPTestServer(t)
	handler := h.server.Handler()
	ctx := context.Background()

	// Exercise apiGatewayMCPProber nil and non-nil branches.
	if conf, _, _, errClass := (apiGatewayMCPProber{}).ProbeCoreGateway(ctx); conf || errClass != "unconfigured" {
		t.Fatalf("unexpected nil prober result: conf=%v errClass=%q", conf, errClass)
	}
	if conf, reach, n, _ := (apiGatewayMCPProber{prober: stubGatewayDebugProber{}}).ProbeCoreGateway(ctx); !conf || !reach || n != 2 {
		t.Fatalf("unexpected active prober result: conf=%v reach=%v n=%d", conf, reach, n)
	}

	// 1. Unauthenticated POST and GET -> 401
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		req := httptest.NewRequest(method, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s unauth: got %d, want 401 (%s)", method, rr.Code, rr.Body.String())
		}
		if rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected Cache-Control: no-store")
		}
	}

	// 2. Create read-only, execute-only, revoked, and expired keys using harness clock.
	readKey, err := aiSvc.CreateMCPKey(ctx, "admin", "Reader", []string{"read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	execOnlyKey, err := aiSvc.CreateMCPKey(ctx, "admin", "ExecOnly", []string{"execute"}, "")
	if err != nil {
		t.Fatal(err)
	}
	revokedKey, err := aiSvc.CreateMCPKey(ctx, "admin", "Revoked", []string{"read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := aiSvc.RevokeMCPKey(ctx, "admin", revokedKey.Key.ID); err != nil {
		t.Fatal(err)
	}
	expStr := h.now.Add(1 * time.Second).Format(time.RFC3339Nano)
	expiredKey, err := aiSvc.CreateMCPKey(ctx, "admin", "Expired", []string{"read"}, expStr)
	if err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(2 * time.Second)

	// 3. Invalid, non-Bearer, empty bearer, revoked, expired, conflicting headers -> 401 (no session fallback bypass!)
	badHeaders := []struct {
		name   string
		auth   string
		custom string
		cookie *http.Cookie
	}{
		{"non-bearer auth", "Basic dXNlcjpwYXNz", "", nil},
		{"empty bearer", "Bearer    ", "", nil},
		{"malformed bearer", "Bearer not-a-key", "", nil},
		{"invalid key with valid admin cookie", "Bearer syn_mcp_" + strings.Repeat("0", 64), "", adminCookie},
		{"revoked key", "Bearer " + revokedKey.PlaintextKey, "", nil},
		{"expired key", "Bearer " + expiredKey.PlaintextKey, "", nil},
		{"conflicting auth and custom header", "Bearer " + readKey.PlaintextKey, execOnlyKey.PlaintextKey, nil},
	}
	for _, tc := range badHeaders {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if tc.custom != "" {
				req.Header.Set("X-Synapse-MCP-Key", tc.custom)
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("got %d, want 401: %s", rr.Code, rr.Body.String())
			}
		})
	}

	// 4. AI service nil -> 401 fail-closed when API key header is sent.
	origAI := h.server.deps.AI
	h.server.deps.AI = nil
	nilAIReq := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	nilAIReq.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	nilAIRR := httptest.NewRecorder()
	handler.ServeHTTP(nilAIRR, nilAIReq)
	h.server.deps.AI = origAI
	if nilAIRR.Code != http.StatusUnauthorized {
		t.Fatalf("nil AI with key header: got %d, want 401", nilAIRR.Code)
	}

	// 5. Valid Bearer key -> tools/list (8 read-only tools)
	req := httptest.NewRequest(http.MethodPost, "/api/v2/mcp?project_id=default-project", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+readKey.PlaintextKey)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "synapse_get_project_state") {
		t.Fatalf("valid bearer failed: %d %s", rr.Code, rr.Body.String())
	}

	// 6. Valid X-Synapse-MCP-Key without read scope -> -32001 forbidden
	reqExec := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	reqExec.Header.Set("X-Synapse-MCP-Key", execOnlyKey.PlaintextKey)
	rrExec := httptest.NewRecorder()
	handler.ServeHTTP(rrExec, reqExec)
	if rrExec.Code != http.StatusOK || !strings.Contains(rrExec.Body.String(), "-32001") {
		t.Fatalf("expected -32001 for execute-only key on tools/list, got %d %s", rrExec.Code, rrExec.Body.String())
	}

	// 7. Authenticated GET -> 405 Allow: POST
	getReq := httptest.NewRequest(http.MethodGet, "/api/v2/mcp", nil)
	getReq.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	getRR := httptest.NewRecorder()
	handler.ServeHTTP(getRR, getReq)
	if getRR.Code != http.StatusMethodNotAllowed || getRR.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("auth GET: got %d Allow=%q, want 405 POST", getRR.Code, getRR.Header().Get("Allow"))
	}

	// 8. Invalid query project_id, empty body, and oversized body -> 400
	badProj := httptest.NewRequest(http.MethodPost, "/api/v2/mcp?project_id=../etc", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	badProj.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	badProjRR := httptest.NewRecorder()
	handler.ServeHTTP(badProjRR, badProj)
	if badProjRR.Code != http.StatusBadRequest {
		t.Fatalf("invalid project_id: got %d, want 400", badProjRR.Code)
	}

	nilBody := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", nil)
	nilBody.Body = nil
	nilBody.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	nilBodyRR := httptest.NewRecorder()
	handler.ServeHTTP(nilBodyRR, nilBody)
	if nilBodyRR.Code != http.StatusBadRequest {
		t.Fatalf("nil body: got %d, want 400", nilBodyRR.Code)
	}

	hugePayload := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", mcp.MaxRequestBytes+32) + `"}}`
	hugeReq := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(hugePayload))
	hugeReq.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	hugeRR := httptest.NewRecorder()
	handler.ServeHTTP(hugeRR, hugeReq)
	if hugeRR.Code != http.StatusBadRequest {
		t.Fatalf("oversized body: got %d, want 400", hugeRR.Code)
	}

	// 9. Browser session CSRF & role matrix
	noCSRF := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	noCSRF.AddCookie(adminCookie)
	noCSRFRR := httptest.NewRecorder()
	handler.ServeHTTP(noCSRFRR, noCSRF)
	if noCSRFRR.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF: got %d, want 403", noCSRFRR.Code)
	}

	crossOrigin := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	crossOrigin.Host = "127.0.0.1:8090"
	crossOrigin.Header.Set("Origin", "https://evil.example.invalid")
	crossOrigin.Header.Set(auth.CSRFHeaderName, adminCSRF)
	crossOrigin.AddCookie(adminCookie)
	coRR := httptest.NewRecorder()
	handler.ServeHTTP(coRR, crossOrigin)
	if coRR.Code != http.StatusForbidden {
		t.Fatalf("cross origin: got %d, want 403", coRR.Code)
	}

	for _, s := range []struct {
		name   string
		cookie *http.Cookie
		csrf   string
	}{
		{"admin session", adminCookie, adminCSRF},
		{"operator session", opCookie, opCSRF},
	} {
		sReq := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`))
		sReq.AddCookie(s.cookie)
		sReq.Header.Set(auth.CSRFHeaderName, s.csrf)
		sRR := httptest.NewRecorder()
		handler.ServeHTTP(sRR, sReq)
		if sRR.Code != http.StatusOK || !strings.Contains(sRR.Body.String(), "Architecture.md") {
			t.Fatalf("%s failed: %d %s", s.name, sRR.Code, sRR.Body.String())
		}
	}

	// 10. Rate limit -> 429 with Retry-After and -32002
	var got429 bool
	for i := 0; i < mcp.DefaultRateLimitPerMin+5; i++ {
		rlReq := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)))
		rlReq.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
		rlRR := httptest.NewRecorder()
		handler.ServeHTTP(rlRR, rlReq)
		if rlRR.Code == http.StatusTooManyRequests {
			var body map[string]any
			_ = json.Unmarshal(rlRR.Body.Bytes(), &body)
			errObj, _ := body["error"].(map[string]any)
			if errObj["code"] != float64(mcp.CodeRateLimited) || rlRR.Header().Get("Retry-After") == "" {
				t.Fatalf("unexpected 429 payload/headers: %s headers=%v", rlRR.Body.String(), rlRR.Header())
			}
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatalf("expected HTTP 429 after exceeding per-key rate limit")
	}
}

func TestMCPHTTPHMACSigningAndReplayProtection(t *testing.T) {
	h := newAPITestHarness(t)
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	aiSvc, err := aisvc.New(aisvc.Config{
		Store:   h.store,
		Audit:   h.audit,
		Outbox:  ob,
		Secrets: v,
		Clock:   func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	readKey, err := aiSvc.CreateMCPKey(context.Background(), "admin", "HMACKey", []string{"read"}, "")
	if err != nil {
		t.Fatal(err)
	}

	// Empty secret when explicitly required MUST fail closed in NewServer.
	if _, cfgErr := NewServer(Dependencies{
		Store:   h.store,
		Audit:   h.audit,
		Auth:    h.auth,
		NodeHub: h.nodeHub,
		Config:  ServerConfig{MCPHMACSecret: "   ", MCPHMACRequired: true},
	}); cfgErr == nil {
		t.Fatal("expected NewServer to fail when MCPHMACRequired is true with whitespace secret")
	}

	const hmacSecret = "synapse-http-hmac-test-secret-999"
	srv, err := NewServer(Dependencies{
		Store:   h.store,
		Audit:   h.audit,
		Auth:    h.auth,
		NodeHub: h.nodeHub,
		AI:      aiSvc,
		Secrets: v,
		Config:  ServerConfig{MCPHMACSecret: hmacSecret},
	})
	if err != nil {
		t.Fatalf("NewServer with HMAC failed: %v", err)
	}
	handler := srv.Handler()
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	nowSec := time.Now().UTC().Unix()
	ts := json.Number(strings.TrimSpace(time.Unix(nowSec, 0).UTC().Format("2006")))
	_ = ts
	tsStr := time.Now().UTC().Unix()
	tsHeader := json.Number(string(bytes.TrimSpace([]byte(
		func() string {
			b, _ := json.Marshal(tsStr)
			return string(b)
		}(),
	)))).String()

	// 1. Missing HMAC headers -> 401 with Cache-Control: no-store.
	reqMissing := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", bytes.NewReader(body))
	reqMissing.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	rrMissing := httptest.NewRecorder()
	handler.ServeHTTP(rrMissing, reqMissing)
	if rrMissing.Code != http.StatusUnauthorized || rrMissing.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing HMAC headers: got %d cc=%q", rrMissing.Code, rrMissing.Header().Get("Cache-Control"))
	}

	// 2. Valid HMAC signature -> 200 OK.
	nonce := "http-nonce-1"
	sig := mcp.SignRequest(hmacSecret, tsHeader, nonce, body)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", bytes.NewReader(body))
	reqOK.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	reqOK.Header.Set(mcp.HeaderMCPTimestamp, tsHeader)
	reqOK.Header.Set(mcp.HeaderMCPNonce, nonce)
	reqOK.Header.Set(mcp.HeaderMCPSignature, sig)
	rrOK := httptest.NewRecorder()
	handler.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK {
		t.Fatalf("valid HMAC request failed: %d %s", rrOK.Code, rrOK.Body.String())
	}

	// 3. Replayed nonce -> 401.
	reqReplay := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", bytes.NewReader(body))
	reqReplay.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	reqReplay.Header.Set(mcp.HeaderMCPTimestamp, tsHeader)
	reqReplay.Header.Set(mcp.HeaderMCPNonce, nonce)
	reqReplay.Header.Set(mcp.HeaderMCPSignature, sig)
	rrReplay := httptest.NewRecorder()
	handler.ServeHTTP(rrReplay, reqReplay)
	if rrReplay.Code != http.StatusUnauthorized {
		t.Fatalf("replayed nonce: got %d, want 401", rrReplay.Code)
	}

	// 4. Tampered body -> 401.
	nonce2 := "http-nonce-2"
	sig2 := mcp.SignRequest(hmacSecret, tsHeader, nonce2, body)
	reqTamper := httptest.NewRequest(http.MethodPost, "/api/v2/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`))
	reqTamper.Header.Set("X-Synapse-MCP-Key", readKey.PlaintextKey)
	reqTamper.Header.Set(mcp.HeaderMCPTimestamp, tsHeader)
	reqTamper.Header.Set(mcp.HeaderMCPNonce, nonce2)
	reqTamper.Header.Set(mcp.HeaderMCPSignature, sig2)
	rrTamper := httptest.NewRecorder()
	handler.ServeHTTP(rrTamper, reqTamper)
	if rrTamper.Code != http.StatusUnauthorized {
		t.Fatalf("tampered body: got %d, want 401", rrTamper.Code)
	}
}
