package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func setupDualTestGateway(t *testing.T) (http.Handler, http.Handler, string, *pki.Authority, *hub.Hub) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("SYNAPSE_DATA_DIR", tmpDir)
	t.Setenv("SYNAPSE_TUNNEL_PORT", "invalid-port-fallback")
	rt, err := initGatewayRuntimeConfig(true)
	if err != nil {
		t.Fatalf("initGatewayRuntimeConfig: %v", err)
	}
	ctrl := buildGatewayMux(rt.authority, rt.nodeHub, rt.dataDir, rt.vaultRoot, rt.controlAddr, rt.tunnelPort, rt.internalToken)
	enroll := buildEnrollmentMux(rt.authority, rt.nodeHub, rt.tunnelPort, time.Now())
	return ctrl, enroll, rt.internalToken, rt.authority, rt.nodeHub
}

func setupTestGateway(t *testing.T) (http.Handler, *pki.Authority, *hub.Hub, string) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("SYNAPSE_DATA_DIR", tmpDir)
	t.Setenv("SYNAPSE_TUNNEL_PORT", "invalid-port-fallback")
	rt, err := initGatewayRuntimeConfig(true)
	if err != nil {
		t.Fatalf("initGatewayRuntimeConfig: %v", err)
	}
	t.Setenv("TEST_INTERNAL_TOKEN", rt.internalToken)
	return buildGatewayMux(rt.authority, rt.nodeHub, rt.dataDir, rt.vaultRoot, rt.controlAddr, rt.tunnelPort, rt.internalToken), rt.authority, rt.nodeHub, tmpDir
}

func authReq(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	if tok := os.Getenv("TEST_INTERNAL_TOKEN"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return req
}

func TestGatewayHealthzAndDebugRoutes(t *testing.T) {
	handler, _, nodeHub, _ := setupTestGateway(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected /healthz status/headers: %d", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil || health["version"] != gatewayVersion || health["status"] != "ok" {
		t.Fatalf("unexpected /healthz response: %+v (%v)", health, err)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/debug", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on authenticated GET /api/v1/debug, got %d", rec.Code)
	}
	for _, action := range []string{"clear_events", "ping_nodes", "toggle", "toggle"} {
		body, _ := json.Marshal(map[string]any{"action": action})
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/debug", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on POST /api/v1/debug (%s), got %d", action, rec.Code)
		}
	}
	if !nodeHub.IsDebugEnabled() {
		t.Fatalf("expected debug to be enabled after toggle")
	}
}

func TestGatewayTokensAndCSRBootstrap(t *testing.T) {
	handler, _, _, _ := setupTestGateway(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodDelete, "/api/v1/tokens", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on DELETE /api/v1/tokens, got %d", rec.Code)
	}
	tokReqBody, _ := json.Marshal(map[string]any{"project_id": "proj-alpha", "tier": tunnelv1.Tier2WorkspaceJail, "ttl_minutes": 15})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/tokens", bytes.NewReader(tokReqBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on POST /api/v1/tokens, got %d", rec.Code)
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil || issued.Token == "" {
		t.Fatalf("failed to parse issued token: %v", err)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/tokens", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), issued.Token) {
		t.Fatalf("expected issued token in GET /api/v1/tokens: %s", rec.Body.String())
	}

	// Public CSR bootstrap requires no internal token (authenticates via one-time JoinToken)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bootstrap/csr", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /api/v1/bootstrap/csr, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader("{bad-json")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed CSR JSON, got %d", rec.Code)
	}

	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csrDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "muscle-test-01"},
	}, priv)
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})

	csrReqBody, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{JoinToken: issued.Token, NodeID: "muscle-test-01", Hostname: "test-host", CSRPerm: csrPEM})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(csrReqBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid CSR bootstrap, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(csrReqBody)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused join token, got %d", rec.Code)
	}
}

func TestEnrollmentMux_TierMismatch403AndTokenPreservation(t *testing.T) {
	_, enroll, _, authority, _ := setupDualTestGateway(t)
	tok := authority.CreateJoinToken("proj-tier", tunnelv1.Tier2WorkspaceJail, 10*time.Minute)
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csrDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "enroll-node"}}, priv)
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	for _, tc := range []struct {
		name string
		req  tunnelv1.CSRBootstrapRequest
		want int
	}{
		{"tier-mismatch", tunnelv1.CSRBootstrapRequest{JoinToken: tok.Token, NodeID: "enroll-node", Tier: tunnelv1.Tier1Unleashed, CSRPerm: csrPEM}, http.StatusForbidden},
		{"bad-csr", tunnelv1.CSRBootstrapRequest{JoinToken: tok.Token, NodeID: "enroll-node", CSRPerm: []byte("bad-pem")}, http.StatusUnauthorized},
		{"ctrl-char", tunnelv1.CSRBootstrapRequest{JoinToken: tok.Token, NodeID: "bad\nnode", CSRPerm: csrPEM}, http.StatusBadRequest},
		{"valid-retry", tunnelv1.CSRBootstrapRequest{JoinToken: tok.Token, NodeID: "enroll-node", CSRPerm: csrPEM}, http.StatusOK},
	} {
		body, _ := json.Marshal(tc.req)
		rec := httptest.NewRecorder()
		enroll.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", bytes.NewReader(body)))
		if rec.Code != tc.want {
			t.Fatalf("%s: got %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	bigJSON := `{"node_id":"` + strings.Repeat("a", (1<<20)+16) + `"}`
	enroll.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/bootstrap/csr", strings.NewReader(bigJSON)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: got %d, want 413", rec.Code)
	}
}

func TestGatewayNodeAndRPCEndpoints(t *testing.T) {
	handler, _, _, _ := setupTestGateway(t)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/nodes", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/nodes, got %d", rec.Code)
	}

	for _, ep := range []string{"/api/v1/rpc/fs", "/api/v1/rpc/pty", "/api/v1/nodes/health-targets"} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, authReq(http.MethodGet, ep, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 on GET %s, got %d", ep, rec.Code)
		}
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, authReq(http.MethodPost, ep, strings.NewReader("{bad")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on bad JSON %s, got %d", ep, rec.Code)
		}
	}

	fsBody, _ := json.Marshal(map[string]any{"node_id": "offline-node", "operation": "READ_FILE", "path": "README.md", "is_base64": true, "content": "aGVsbG8="})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/rpc/fs", bytes.NewReader(fsBody)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on offline node /api/v1/rpc/fs, got %d", rec.Code)
	}

	ptyBody, _ := json.Marshal(map[string]any{"node_id": "offline-node", "command": "whoami"})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/rpc/pty", bytes.NewReader(ptyBody)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on offline node /api/v1/rpc/pty, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/pty/stream?node_id=offline-node", strings.NewReader("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad JSON POST /api/v1/pty/stream, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/pty/stream?node_id=offline-node", strings.NewReader(`{"type":"input"}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on offline POST /api/v1/pty/stream, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/pty/stream?node_id=offline-node&project_id=p1", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on offline node /api/v1/pty/stream, got %d", rec.Code)
	}

	htBody, _ := json.Marshal(map[string]any{"node_id": "offline-node", "targets": []any{}})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/nodes/health-targets", bytes.NewReader(htBody)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on offline node /api/v1/nodes/health-targets, got %d", rec.Code)
	}
}

func TestInstallerBinaryDownloadAndSecurityPanicRecovery(t *testing.T) {
	handler, _, nodeHub, tmpDir := setupTestGateway(t)

	req := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Host = "synapse.example.org"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /install.sh, got %d", rec.Code)
	}
	script := rec.Body.String()
	for _, needle := range []string{"https://synapse.example.org", "download_url()", "sha256=1", "/etc/init.d/axon", "systemctl enable"} {
		if !strings.Contains(script, needle) {
			t.Fatalf("expected /install.sh to contain %q", needle)
		}
	}

	fakeBin := filepath.Join(tmpDir, "fake-axon-bin")
	if err := os.WriteFile(fakeBin, []byte("FAKE_AXON_ELF_BINARY"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	t.Setenv("SYNAPSE_AXON_BINARY_PATH", fakeBin)

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/axon-linux-amd64?sha256=1", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Synapse-SHA256") == "" {
		t.Fatalf("expected 200 and X-Synapse-SHA256 header on ?sha256=1, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/axon-linux-amd64", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "FAKE_AXON_ELF_BINARY" {
		t.Fatalf("expected binary payload on /dl/axon-linux-amd64, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "/healthz", nil))
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("expected 204 without wildcard CORS on OPTIONS, got %d", rec.Code)
	}

	panicHandler := securityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("simulated handler panic")
	}))
	rec = httptest.NewRecorder()
	panicHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "internal gateway panic recovered") {
		t.Fatalf("expected 500 JSON on panic recovery, got %d: %s", rec.Code, rec.Body.String())
	}

	t.Setenv("SYNAPSE_AUTO_SSH_TUNNEL", "0")
	startSelfHealingMuscleTunnel(nodeHub, 8443)
	t.Setenv("SYNAPSE_AUTO_SSH_TUNNEL", "1")
	t.Setenv("SYNAPSE_SSH_REVERSE_HOST", "")
	startSelfHealingMuscleTunnel(nodeHub, 8443)
	t.Setenv("SYNAPSE_SSH_REVERSE_HOST", "test@127.0.0.1")
	t.Setenv("HOME", tmpDir)
	t.Setenv("SYNAPSE_SSH_KEY_PATH", filepath.Join(tmpDir, "no-such-key"))
	startSelfHealingMuscleTunnel(nodeHub, 8443)
	t.Setenv("SYNAPSE_SSH_REVERSE_HOST", "127.0.0.1")
	if getEnv("SYNAPSE_SSH_REVERSE_HOST", "fallback-val") != "127.0.0.1" || getEnv("NON_EXISTENT_SYNAPSE_ENV", "fallback-val") != "fallback-val" {
		t.Fatalf("unexpected getEnv behavior")
	}

	origWd, _ := os.Getwd()
	_ = os.Chdir(tmpDir)
	defer func() { _ = os.Chdir(origWd) }()
	t.Setenv("SYNAPSE_AXON_BINARY_PATH", filepath.Join(tmpDir, "missing-axon"))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/axon-linux-arm64?sha256=1", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing binary ?sha256=1, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dl/axon-linux-arm64", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect on missing binary download, got %d", rec.Code)
	}
}

func TestGatewayConnectedNodeLiveDispatchAndStreaming(t *testing.T) {
	handler, authority, nodeHub, _ := setupTestGateway(t)

	tlsLis, err := tls.Listen("tcp", "127.0.0.1:0", authority.ServerTLSConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer tlsLis.Close()
	go func() {
		_ = nodeHub.ServeMTLS(tlsLis)
	}()

	tok := authority.CreateJoinToken("proj-live", tunnelv1.Tier1Unleashed, time.Minute)
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csrDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "live-node"},
	}, priv)
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	certPEM, _, _, err := authority.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tok.Token,
		NodeID:    "live-node",
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cliCert, _ := tls.X509KeyPair(certPEM, keyPEM)
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(authority.CACertPEM)

	cliConn, err := tls.Dial("tcp", tlsLis.Addr().String(), &tls.Config{
		Certificates: []tls.Certificate{cliCert},
		RootCAs:      caPool,
		MinVersion:   tls.VersionTLS13,
		ServerName:   "synapse-core-gateway",
	})
	if err != nil {
		t.Fatalf("tls.Dial failed: %v", err)
	}
	defer cliConn.Close()

	ymSrv, err := yamux.Server(cliConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ymSrv.Close()

	telStream, err := ymSrv.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	_ = tunnelv1.WriteFrame(telStream, tunnelv1.StreamHeader{StreamType: tunnelv1.StreamTypeTelemetry})
	_ = tunnelv1.WriteFrame(telStream, tunnelv1.NodeHeartbeat{NodeID: "live-node", CPUPercent: 11.2, TimestampUnix: time.Now().Unix()})
	go func() {
		for {
			var pushed []tunnelv1.ServiceHealthTarget
			if err := tunnelv1.ReadFrame(telStream, &pushed); err != nil {
				return
			}
		}
	}()

	go func() {
		for {
			s, err := ymSrv.AcceptStream()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var hdr tunnelv1.StreamHeader
				if err := tunnelv1.ReadFrame(conn, &hdr); err != nil {
					return
				}
				switch hdr.StreamType {
				case tunnelv1.StreamTypeRpcFs:
					var req tunnelv1.FsRequest
					if err := tunnelv1.ReadFrame(conn, &req); err == nil {
						_ = tunnelv1.WriteFrame(conn, tunnelv1.FsResponse{
							RequestID: req.RequestID,
							Success:   true,
							Content:   []byte("live-fs-ok"),
						})
					}
				case tunnelv1.StreamTypePty:
					if strings.HasPrefix(hdr.SessionID, "input:") {
						var f tunnelv1.PtyLiveFrame
						_ = tunnelv1.ReadFrame(conn, &f)
						return
					}
					if strings.HasPrefix(hdr.SessionID, "live:") {
						_ = tunnelv1.WriteFrame(conn, tunnelv1.PtyLiveFrame{
							SessionID: "sess-1",
							Type:      "data",
							Data:      []byte("hello-sse\r\n"),
						})
						return
					}
					var req tunnelv1.PtyExecRequest
					if err := tunnelv1.ReadFrame(conn, &req); err == nil {
						_ = tunnelv1.WriteFrame(conn, tunnelv1.PtyExecResponse{
							CmdID:    req.CmdID,
							ExitCode: 0,
							Output:   "SYNAPSE_DEBUG_PING_OK",
							Cwd:      "/workspace",
						})
					}
				}
			}(s)
		}
	}()

	for i := 0; i < 30 && len(nodeHub.ListNodes()) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}

	f := false
	dbgBody, _ := json.Marshal(map[string]any{"action": "set_debug", "enabled": &f})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/debug", bytes.NewReader(dbgBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("set_debug failed: %d", rec.Code)
	}
	pingBody, _ := json.Marshal(map[string]any{"action": "ping_nodes"})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/debug", bytes.NewReader(pingBody)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SYNAPSE_DEBUG_PING_OK") {
		t.Fatalf("ping_nodes failed: %d %s", rec.Code, rec.Body.String())
	}

	fsReq, _ := json.Marshal(map[string]any{"node_id": "live-node", "operation": "READ_FILE", "path": "a.txt"})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/rpc/fs", bytes.NewReader(fsReq)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "live-fs-ok") {
		t.Fatalf("live /api/v1/rpc/fs failed: %d %s", rec.Code, rec.Body.String())
	}

	ptyReq, _ := json.Marshal(map[string]any{"node_id": "live-node", "command": "uname -a"})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/rpc/pty", bytes.NewReader(ptyReq)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SYNAPSE_DEBUG_PING_OK") {
		t.Fatalf("live /api/v1/rpc/pty failed: %d %s", rec.Code, rec.Body.String())
	}

	inBody, _ := json.Marshal(tunnelv1.PtyLiveFrame{Type: "input", Data: []byte("ls\n")})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/pty/stream?node_id=live-node&project_id=proj-live", bytes.NewReader(inBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("live POST /api/v1/pty/stream failed: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/pty/stream?node_id=live-node&project_id=proj-live", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello-sse") {
		t.Fatalf("live GET /api/v1/pty/stream SSE failed: %d %s", rec.Code, rec.Body.String())
	}

	htBody, _ := json.Marshal(map[string]any{
		"node_id": "live-node",
		"targets": []tunnelv1.ServiceHealthTarget{{ServiceID: "svc-1", Port: 3000}},
	})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/nodes/health-targets", bytes.NewReader(htBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("live POST /api/v1/nodes/health-targets failed: %d %s", rec.Code, rec.Body.String())
	}
}
