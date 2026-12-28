package gatewayembed

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func generateTestCSR(t *testing.T, cn string) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: cn},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER}), priv
}

func newTestMuxPair(t *testing.T, metricsToken string) (*pki.Authority, *hub.Hub, http.Handler, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	auth, err := pki.NewAuthority(dir)
	if err != nil {
		t.Fatal(err)
	}
	nh := hub.NewHub(dir + "/projects")
	t.Cleanup(func() { _ = nh.Close() })
	tok := strings.Repeat("k", 40)
	started := time.Now().UTC().Add(-5 * time.Second)
	portFn := func() int { return 18443 }
	var tokenMu sync.RWMutex
	enrollH := buildEnrollmentMux(auth, nh, &tokenMu, metricsToken, "v2.5.1", started, portFn)
	controlH := buildControlMux(auth, nh, &tokenMu, tok, "v2.5.1", started, portFn)
	return auth, nh, enrollH, controlH, tok
}

func TestEnrollmentMuxStrictR15SplitAndHealthz(t *testing.T) {
	_, _, enrollH, _, tok := newTestMuxPair(t, "")

	// /healthz GET/HEAD/405
	rec := httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tunnel_port":18443`) {
		t.Fatalf("GET /healthz: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", rec.Header())
	}
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /healthz: %d len=%d", rec.Code, rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST /healthz: %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}

	// All control, install, dl, and /api/v1/metrics routes MUST return 404 on enrollment mux even with valid internal token.
	for _, p := range []string{
		"/api/v1/nodes",
		"/api/v1/tokens",
		"/api/v1/nodes/evict",
		"/api/v1/nodes/revoke",
		"/api/v1/crl",
		"/api/v1/metrics",
		"/api/v1/debug",
		"/api/v1/rpc/fs",
		"/api/v1/rpc/pty",
		"/preview/proj/node/8080",
		"/install.sh",
		"/dl/axon-linux-amd64",
		"/metrics",
	} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set(internalTokenHeader, tok)
		rec := httptest.NewRecorder()
		enrollH.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("enrollment mux %s returned %d, want 404", p, rec.Code)
		}
	}
}

func TestBootstrapCSRValidationNoBurnAndTierGuard(t *testing.T) {
	auth, _, enrollH, _, _ := newTestMuxPair(t, "")
	csrPEM, _ := generateTestCSR(t, "node-a")
	entry := auth.CreateJoinToken("proj-one", tunnelv1.Tier3Supervised, 15*time.Minute)

	// Method guard
	rec := httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap/csr", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET csr: got %d, want 405", rec.Code)
	}

	// Unknown field, empty body, trailing JSON, oversized body
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{name: "empty", body: "", want: http.StatusBadRequest},
		{name: "unknown field", body: `{"join_token":"x","node_id":"n1","extra":1}`, want: http.StatusBadRequest},
		{name: "trailing json", body: `{"join_token":"x","node_id":"n1"}{}`, want: http.StatusBadRequest},
		{name: "oversized", body: `{"join_token":"` + strings.Repeat("a", MaxRequestBodyBytes+10) + `"}`, want: http.StatusRequestEntityTooLarge},
		{name: "bad node_id", body: `{"join_token":"` + entry.Token + `","node_id":"../bad"}`, want: http.StatusBadRequest},
		{name: "bad join_token", body: `{"join_token":"bad space","node_id":"node-a"}`, want: http.StatusBadRequest},
		{name: "invalid tier", body: `{"join_token":"` + entry.Token + `","node_id":"node-a","tier":"TIER_1"}`, want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader(tc.body)))
			if rec.Code != tc.want {
				t.Fatalf("got %d (%s), want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}

	// Malformed CSR MUST fail 400 WITHOUT burning the valid token.
	badCSR, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: entry.Token,
		NodeID:    "node-a",
		CSRPerm:   []byte("not-pem"),
	})
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(badCSR)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad CSR: got %d, want 400", rec.Code)
	}

	// Tier escalation attempt (TIER_3 token requesting TIER_1) MUST return 403 WITHOUT burning the token.
	escReq, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: entry.Token,
		NodeID:    "node-a",
		Tier:      tunnelv1.Tier1Unleashed,
		CSRPerm:   csrPEM,
	})
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(escReq)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tier escalation: got %d (%s), want 403", rec.Code, rec.Body.String())
	}

	// Valid CSR bootstrap with the STILL UNBURNED token succeeds and enforces TIER_3_SUPERVISED.
	okReq, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: entry.Token,
		NodeID:    "node-a",
		Tier:      tunnelv1.Tier3Supervised,
		CSRPerm:   csrPEM,
	})
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(okReq)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid CSR: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var resp tunnelv1.CSRBootstrapResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.Success || resp.TunnelPort != 18443 {
		t.Fatalf("unexpected CSR response: %+v err=%v", resp, err)
	}
	block, _ := pem.Decode(resp.CertPEM)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || len(cert.Subject.OrganizationalUnit) != 1 || cert.Subject.OrganizationalUnit[0] != string(tunnelv1.Tier3Supervised) {
		t.Fatalf("expected signed cert OU=%s, got %+v err=%v", tunnelv1.Tier3Supervised, cert, err)
	}

	// Replay with consumed token (even with mismatched tier) returns uniform 401 without echoing token.
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(okReq)))
	if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), entry.Token) {
		t.Fatalf("token replay: got %d (%s), want 401 without echo", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(escReq)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("consumed token tier mismatch oracle: got %d, want uniform 401", rec.Code)
	}
	weakKey, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	weakDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "weak"}}, weakKey)
	if err != nil {
		t.Fatal(err)
	}
	weakPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: weakDER})
	if err := preValidateCSRPEM(weakPEM); err == nil {
		t.Fatal("expected P-224 CSR rejection")
	}
	wrongTypePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: weakDER})
	if err := preValidateCSRPEM(wrongTypePEM); err == nil {
		t.Fatal("expected non-CSR PEM type rejection")
	}
}

func generateTestCSRWithSANs(t *testing.T, cn string, dnsNames []string) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: cn},
		DNSNames: dnsNames,
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
}

func TestBootstrapCSR_TrailingPEM_SANValidation_AndTierMismatchDelegation(t *testing.T) {
	auth, _, enrollH, _, _ := newTestMuxPair(t, "")
	validCSR := generateTestCSRWithSANs(t, "node-san", []string{"PROD_HOST_01", "localhost"})
	trailingPEM := append(append([]byte(nil), validCSR...), []byte("TRAILING-BYTES")...)
	max253 := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	nineSANs := []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8", "n9"}

	entry := auth.CreateJoinToken("proj-san", tunnelv1.Tier2WorkspaceJail, 15*time.Minute)

	rejectedCSRs := []struct {
		name    string
		csrPEM  []byte
		wantMsg string
	}{
		{name: "trailing PEM bytes", csrPEM: trailingPEM, wantMsg: "invalid CSR PEM payload"},
		{name: "bare wildcard", csrPEM: generateTestCSRWithSANs(t, "n", []string{"*"}), wantMsg: "wildcard"},
		{name: "prefix wildcard", csrPEM: generateTestCSRWithSANs(t, "n", []string{"*.example.org"}), wantMsg: "wildcard"},
		{name: "reserved SYNAPSE-CORE-GATEWAY", csrPEM: generateTestCSRWithSANs(t, "n", []string{"SYNAPSE-CORE-GATEWAY"}), wantMsg: "reserved"},
		{name: "reserved Core-Gateway", csrPEM: generateTestCSRWithSANs(t, "n", []string{"Core-Gateway"}), wantMsg: "reserved"},
		{name: "reserved core-gateway trailing dot", csrPEM: generateTestCSRWithSANs(t, "n", []string{"core-gateway."}), wantMsg: "reserved"},
		{name: "more than 8 SANs", csrPEM: generateTestCSRWithSANs(t, "n", nineSANs), wantMsg: "too many"},
		{name: "empty SAN", csrPEM: generateTestCSRWithSANs(t, "n", []string{""}), wantMsg: "length"},
		{name: "whitespace SAN", csrPEM: generateTestCSRWithSANs(t, "n", []string{"bad host"}), wantMsg: "character"},
		{name: "control char SAN", csrPEM: generateTestCSRWithSANs(t, "n", []string{"bad\x07host"}), wantMsg: "character"},
		{name: "over 253 bytes SAN", csrPEM: generateTestCSRWithSANs(t, "n", []string{max253 + "x"}), wantMsg: "length"},
		{name: "leading dot SAN", csrPEM: generateTestCSRWithSANs(t, "n", []string{".bad"}), wantMsg: "malformed"},
		{name: "double dot SAN", csrPEM: generateTestCSRWithSANs(t, "n", []string{"a..b"}), wantMsg: "malformed"},
	}

	for _, tc := range rejectedCSRs {
		t.Run(tc.name, func(t *testing.T) {
			payload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
				JoinToken: entry.Token,
				NodeID:    "node-san",
				CSRPerm:   tc.csrPEM,
			})
			rec := httptest.NewRecorder()
			enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(payload)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("got HTTP %d (%s), want 400", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantMsg) {
				t.Fatalf("got body %s, expected substring %q", rec.Body.String(), tc.wantMsg)
			}
		})
	}

	// Tier mismatch must be delegated to SignNodeCSR and return 403 WITHOUT burning the token.
	mismatchPayload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: entry.Token,
		NodeID:    "node-san",
		Tier:      tunnelv1.Tier1Unleashed,
		CSRPerm:   validCSR,
	})
	rec := httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(mismatchPayload)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tier mismatch: got %d (%s), want 403", rec.Code, rec.Body.String())
	}
	var mismatchResp tunnelv1.CSRBootstrapResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mismatchResp); err != nil || mismatchResp.Error != "requested tier does not match join token tier" {
		t.Fatalf("unexpected tier mismatch response: %+v err=%v", mismatchResp, err)
	}

	// Still-unburned token succeeds with valid OS hostname + localhost SANs and empty requested tier.
	okPayload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: entry.Token,
		NodeID:    "node-san",
		CSRPerm:   validCSR,
	})
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(okPayload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid CSR after rejected attempts: got %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// Consumed token with mismatched tier must return uniform 401 (no tier oracle).
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(mismatchPayload)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("consumed token with mismatched tier: got %d (%s), want 401", rec.Code, rec.Body.String())
	}
}

func TestMetricsTokenAuthAndIPFreeSchemas(t *testing.T) {
	mTok := strings.Repeat("m", 36)
	_, _, enrollH, _, _ := newTestMuxPair(t, mTok)

	// Method guard
	rec := httptest.NewRecorder()
	enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics: got %d, want 405", rec.Code)
	}

	// ?token= query param MUST fail 401 even if a valid header is also present.
	req := httptest.NewRequest(http.MethodGet, "/metrics?token="+mTok, nil)
	req.Header.Set(metricsTokenHeader, mTok)
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("query token must be rejected 401, got %d", rec.Code)
	}

	// Wrong header token fails 401; foreign prefix fails 401.
	for _, bad := range []string{"wrong-token", "syn_mcp_" + mTok} {
		req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set(metricsTokenHeader, bad)
		rec = httptest.NewRecorder()
		enrollH.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad metrics token %q: got %d, want 401", bad, rec.Code)
		}
	}
	if esc := escapeOpenMetricsLabel("a\"b\\c\nd"); esc != `a\"b\\c\nd` {
		t.Fatalf("escapeOpenMetricsLabel = %q", esc)
	}

	// Valid header returns OpenMetrics 0.0.4 text without hostname/IPs.
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set(metricsTokenHeader, mTok)
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "synapse_connected_nodes_total 0") || strings.Contains(body, "hostname=") {
		t.Fatalf("unexpected OpenMetrics output: %d %s", rec.Code, body)
	}

	// Valid Accept: application/json returns IP-free JSON without nodes array.
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+mTok)
	req.Header.Set("Accept", "application/json")
	rec = httptest.NewRecorder()
	enrollH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"service":"synapse-gatewayembed"`) || strings.Contains(rec.Body.String(), `"nodes"`) {
		t.Fatalf("unexpected JSON metrics: %d %s", rec.Code, rec.Body.String())
	}
}

func TestControlMuxAuthTokensEvictAndPreview(t *testing.T) {
	auth, _, _, controlH, tok := newTestMuxPair(t, "")
	authed := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(internalTokenHeader, tok)
		rec := httptest.NewRecorder()
		controlH.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated 401 and unknown 404
	rec := httptest.NewRecorder()
	controlH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth control nodes, got %d", rec.Code)
	}
	if got := authed(http.MethodGet, "/does-not-exist", ""); got.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown control path, got %d", got.Code)
	}
	if got := authed(http.MethodPost, "/api/v1/nodes", `{}`); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 POST /api/v1/nodes, got %d", got.Code)
	}
	if got := authed(http.MethodGet, "/api/v1/nodes", ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"nodes":[]`) {
		t.Fatalf("expected non-nil empty nodes array: %d %s", got.Code, got.Body.String())
	}

	// POST /api/v1/tokens validation and issuance + redacted GET /api/v1/tokens
	for _, bad := range []string{
		`{"project_id":"../bad"}`,
		`{"tier":"TIER_1"}`,
		`{"ttl_minutes":-5}`,
		`{"ttl_minutes":9999}`,
		`{"unknown":true}`,
	} {
		if got := authed(http.MethodPost, "/api/v1/tokens", bad); got.Code != http.StatusBadRequest {
			t.Fatalf("POST /api/v1/tokens %s: got %d, want 400", bad, got.Code)
		}
	}
	if got := authed(http.MethodDelete, "/api/v1/tokens", ""); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 DELETE /api/v1/tokens, got %d", got.Code)
	}
	created := authed(http.MethodPost, "/api/v1/tokens", `{"project_id":"proj-1","tier":"TIER_2_WORKSPACE_JAIL","ttl_minutes":0}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/tokens: got %d %s", created.Code, created.Body.String())
	}
	var issued map[string]any
	_ = json.Unmarshal(created.Body.Bytes(), &issued)
	plainTok, _ := issued["token"].(string)
	if !strings.HasPrefix(plainTok, "syn_join_") {
		t.Fatalf("expected syn_join_ token, got %q", plainTok)
	}
	listed := authed(http.MethodGet, "/api/v1/tokens", "")
	if listed.Code != http.StatusOK || strings.Contains(listed.Body.String(), plainTok) || !strings.Contains(listed.Body.String(), RedactedTokenPrefix) {
		t.Fatalf("GET /api/v1/tokens leaked secret or missed redaction: %d %s", listed.Code, listed.Body.String())
	}

	// POST /api/v1/nodes/evict validation & offline CN revocation
	if got := authed(http.MethodGet, "/api/v1/nodes/evict", ""); got.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 GET evict, got %d", got.Code)
	}
	for _, bad := range []string{`{}`, `{"node_id":"../bad"}`, `{"serial_hex":"0x123"}`, `{"node_id":"n1","reason":"bad\n"}`, `{"bad_field":1}`} {
		if got := authed(http.MethodPost, "/api/v1/nodes/evict", bad); got.Code != http.StatusBadRequest {
			t.Fatalf("POST /api/v1/nodes/evict %s: got %d, want 400", bad, got.Code)
		}
	}
	ev := authed(http.MethodPost, "/api/v1/nodes/evict", `{"node_id":"offline-node","serial_hex":"00AbCd","reason":"rotation"}`)
	if ev.Code != http.StatusOK || !strings.Contains(ev.Body.String(), `"session_evicted":false`) || !strings.Contains(ev.Body.String(), `"serial_hex":"abcd"`) {
		t.Fatalf("evict offline node: %d %s", ev.Code, ev.Body.String())
	}
	if !auth.IsNodeRevoked("offline-node") {
		t.Fatal("expected offline-node to be revoked in CRL")
	}

	// /api/v1/tokens empty list, GET /api/v1/nodes/evict with serial only, and invalid token header cases
	if got := authed(http.MethodPost, "/api/v1/nodes/evict", `{"serial_hex":"feedface"}`); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"session_evicted":false`) {
		t.Fatalf("serial-only evict failed: %d %s", got.Code, got.Body.String())
	}
	if got := authed(http.MethodGet, "/api/v1/tokens", ""); got.Code != http.StatusOK {
		t.Fatalf("GET tokens failed: %d", got.Code)
	}
	// /preview/ requires internal token and reaches proxy handler (400 on malformed preview path)
	if got := httptest.NewRecorder(); func() int {
		controlH.ServeHTTP(got, httptest.NewRequest(http.MethodGet, "/preview/bad", nil))
		return got.Code
	}() != http.StatusUnauthorized {
		t.Fatal("expected 401 on unauthenticated /preview/")
	}
	if got := authed(http.MethodGet, "/preview/bad", ""); got.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 from proxy handler on /preview/bad, got %d", got.Code)
	}
}

func TestBootstrapCSR_NilAuthorityFailsClosed503(t *testing.T) {
	nh := hub.NewHub(t.TempDir())
	t.Cleanup(func() { _ = nh.Close() })
	var tokenMu sync.RWMutex
	tokenMu.Lock()
	defer tokenMu.Unlock()
	csrPEM, _ := generateTestCSR(t, "node-nil-ca")
	tok := "syn_join_" + strings.Repeat("z", 32)
	payload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{JoinToken: tok, NodeID: "node-nil-ca", CSRPerm: csrPEM})
	enrollH := buildEnrollmentMux(nil, nh, &tokenMu, "", "v2.5.1", time.Now().UTC(), func() int { return 18443 })
	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("panic on nil authority: %v", r)
			}
		}()
		rec := httptest.NewRecorder()
		enrollH.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(payload)))
		recCh <- rec
	}()
	select {
	case rec := <-recCh:
		var resp tunnelv1.CSRBootstrapResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusServiceUnavailable || resp.Success || resp.Error != "certificate authority unavailable" || strings.Contains(rec.Body.String(), tok) {
			t.Fatalf("got HTTP %d (%s) err=%v, want 503 without token leak", rec.Code, rec.Body.String(), err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("handler blocked on tokenMu or panicked before checking authority == nil")
	}
}
