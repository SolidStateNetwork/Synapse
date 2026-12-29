package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gatewayembed"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func waitForCoreAddr(t *testing.T, errBuf *safeBuffer, exited <-chan struct{}) string {
	t.Helper()
	coreRx := regexp.MustCompile(`Go Core foundation listening on http://([^\s]+)`)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			t.Fatalf("synapse exited prematurely\nstderr:\n%s", errBuf.String())
		default:
		}
		if m := coreRx.FindStringSubmatch(errBuf.String()); len(m) == 2 {
			return m[1]
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for core listen address\nstderr:\n%s", errBuf.String())
	return ""
}

func TestGatewayStreams_DisabledGatewayControlURLReturns503(t *testing.T) {
	t.Setenv(gatewayembed.InternalTokenEnvVar, "")
	t.Setenv(EmbedGatewayEnvVar, "")
	t.Setenv("CORE_GATEWAY_URL", "")
	t.Setenv("SYNAPSE_GATEWAY_ENROLL_URL", "")
	t.Setenv("SYNAPSE_LEGACY_WEB_URL", "")

	dataDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf safeBuffer
	exited := make(chan struct{})
	var runErr error
	go func() {
		runErr = run(ctx, []string{
			"--listen", "127.0.0.1:0",
			"--modules", "none",
			"--gateway-control-url", "off",
			"--data-dir", dataDir,
		}, &outBuf, &errBuf)
		close(exited)
	}()
	defer func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out shutting down synapse")
		}
		if runErr != nil {
			t.Fatalf("unexpected run error: %v", runErr)
		}
	}()

	coreURL := "http://" + waitForCoreAddr(t, &errBuf, exited)
	setupRaw, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	code, setupHdr, setupBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupRaw)),
		"username":    "admin",
		"password":    "StrongStreamOffPass!2026",
	}, nil, "")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("auth setup: %d %s", code, string(setupBody))
	}
	adminC, adminCSRF := extractSessionAndCSRF(t, setupHdr, setupBody)

	c1, _, b1 := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/pty/stream?node_id=n1", nil, adminC, "")
	if c1 != http.StatusServiceUnavailable || !strings.Contains(string(b1), `"gateway stream unavailable"`) {
		t.Fatalf("disabled GET pty/stream = %d %s, want 503", c1, string(b1))
	}
	c2, _, b2 := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/pty/stream?node_id=n1", map[string]any{"type": "input", "data": []byte("ls\n")}, adminC, adminCSRF)
	if c2 != http.StatusServiceUnavailable || !strings.Contains(string(b2), `"gateway stream unavailable"`) {
		t.Fatalf("disabled POST pty/stream = %d %s, want 503", c2, string(b2))
	}
	c3, _, b3 := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/preview/proj1/n1/8080/", nil, adminC, "")
	if c3 != http.StatusServiceUnavailable || !strings.Contains(string(b3), `"live preview unavailable"`) {
		t.Fatalf("disabled GET preview = %d %s, want 503", c3, string(b3))
	}
}

func TestGatewayStreams_EmbeddedEndToEndPreviewAndPty(t *testing.T) {
	t.Setenv(gatewayembed.InternalTokenEnvVar, "")
	t.Setenv(EmbedGatewayEnvVar, "")
	t.Setenv("CORE_GATEWAY_URL", "")
	t.Setenv("SYNAPSE_GATEWAY_ENROLL_URL", "")
	t.Setenv("SYNAPSE_LEGACY_WEB_URL", "")

	dataDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf safeBuffer
	exited := make(chan struct{})
	var runErr error
	go func() {
		runErr = run(ctx, []string{
			"--listen", "127.0.0.1:0",
			"--embed-gateway",
			"--enroll-listen", "127.0.0.1:0",
			"--gateway-control-listen", "127.0.0.1:0",
			"--tunnel-listen", "127.0.0.1:0",
			"--modules", "none",
			"--data-dir", dataDir,
		}, &outBuf, &errBuf)
		close(exited)
	}()
	defer func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out shutting down embedded synapse")
		}
		if runErr != nil {
			t.Fatalf("unexpected run error: %v", runErr)
		}
	}()

	coreAddr, enrollAddr, _, tunnelAddr := waitForEmbedSmokeAddrs(t, &errBuf, exited)
	coreURL := "http://" + coreAddr
	enrollURL := "http://" + enrollAddr

	setupRaw, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	code, setupHdr, setupBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupRaw)),
		"username":    "admin",
		"password":    "StrongStreamLivePass!2026",
	}, nil, "")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("setup: %d %s", code, string(setupBody))
	}
	adminC, adminCSRF := extractSessionAndCSRF(t, setupHdr, setupBody)

	opCreateCode, _, opCreateBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/auth/users", map[string]string{
		"username": "viewer",
		"password": "StrongViewerPass!2026",
		"role":     auth.RoleOperator,
	}, adminC, adminCSRF)
	if opCreateCode != http.StatusCreated {
		t.Fatalf("create operator: %d %s", opCreateCode, string(opCreateBody))
	}
	opLoginCode, opHdr, opLoginBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/auth/login", map[string]string{
		"username": "viewer",
		"password": "StrongViewerPass!2026",
	}, nil, "")
	if opLoginCode != http.StatusOK {
		t.Fatalf("operator login: %d %s", opLoginCode, string(opLoginBody))
	}
	opC, opCSRF := extractSessionAndCSRF(t, opHdr, opLoginBody)

	// Issue join token through Go Core /api/v2/tokens.
	tokCode, _, tokBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/tokens", map[string]any{
		"project_id":  "stream-proj",
		"tier":        "TIER_2_WORKSPACE_JAIL",
		"ttl_minutes": 10,
	}, adminC, adminCSRF)
	if tokCode != http.StatusCreated {
		t.Fatalf("issue token: %d %s", tokCode, string(tokBody))
	}
	var tokOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(tokBody, &tokOut)

	// Bootstrap ECDSA P-256 node cert and connect reverse Yamux node.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "stream-node-01"},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	csrCode, _, csrRespBody := smokeRequest(t, client, http.MethodPost, enrollURL+"/api/v1/bootstrap/csr", tunnelv1.CSRBootstrapRequest{
		JoinToken: tokOut.Token,
		NodeID:    "stream-node-01",
		CSRPerm:   csrPEM,
	}, nil, "")
	if csrCode != http.StatusOK {
		t.Fatalf("bootstrap CSR: %d %s", csrCode, string(csrRespBody))
	}
	var boot tunnelv1.CSRBootstrapResponse
	_ = json.Unmarshal(csrRespBody, &boot)

	tlsConn, err := tls.Dial("tcp", tunnelAddr, buildSmokeNodeTLSConfig(t, boot.CACertPEM, boot.CertPEM, priv))
	if err != nil {
		t.Fatalf("mTLS dial: %v", err)
	}
	defer func() { _ = tlsConn.Close() }()
	ymSess, err := yamux.Server(tlsConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatalf("yamux server: %v", err)
	}
	defer func() { _ = ymSess.Close() }()

	var mu sync.Mutex
	var gotKeystrokes []byte
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			stream, aErr := ymSess.AcceptStream()
			if aErr != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = stream.Close() }()
				var hdr tunnelv1.StreamHeader
				if rErr := tunnelv1.ReadFrame(stream, &hdr); rErr != nil {
					return
				}
				switch hdr.StreamType {
				case tunnelv1.StreamTypePortForward:
					br := bufio.NewReader(stream)
					_, _ = http.ReadRequest(br)
					resp := "HTTP/1.1 200 OK\r\n" +
						"Content-Type: text/html; charset=utf-8\r\n" +
						"Set-Cookie: node=evil\r\n" +
						"Access-Control-Allow-Origin: *\r\n" +
						"Content-Security-Policy: default-src *\r\n" +
						"Connection: close\r\n" +
						"Content-Length: 14\r\n\r\n" +
						"<h1>wired</h1>"
					_, _ = io.WriteString(stream, resp)
				case tunnelv1.StreamTypePty:
					if strings.HasPrefix(hdr.SessionID, "input:") {
						var f tunnelv1.PtyLiveFrame
						if tunnelv1.ReadFrame(stream, &f) == nil {
							mu.Lock()
							gotKeystrokes = append(gotKeystrokes, f.Data...)
							mu.Unlock()
						}
						return
					}
					if strings.HasPrefix(hdr.SessionID, "live:") {
						_ = tunnelv1.WriteFrame(stream, tunnelv1.PtyLiveFrame{
							SessionID: strings.TrimPrefix(hdr.SessionID, "live:"),
							Type:      "data",
							Data:      []byte("wired-sse-ok\n"),
						})
						buf := make([]byte, 1)
						_, _ = stream.Read(buf)
					}
				}
			}()
		}
	}()

	waitForCondition(t, 5*time.Second, 25*time.Millisecond, "node registered", func() bool {
		c, _, b := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/nodes", nil, adminC, "")
		return c == http.StatusOK && strings.Contains(string(b), "stream-node-01")
	})

	// 1. Live preview through Go Core enforces XSS sandbox & strips cookies/CORS.
	prevCode, prevHdr, prevBody := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/preview/stream-proj/stream-node-01/8080/", nil, opC, "")
	if prevCode != http.StatusOK || string(prevBody) != "<h1>wired</h1>" {
		t.Fatalf("preview GET = %d %q", prevCode, string(prevBody))
	}
	if prevHdr.Get("Set-Cookie") != "" || prevHdr.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("preview failed to strip unsafe headers: %v", prevHdr)
	}
	if prevHdr.Get("Content-Security-Policy") != api.PreviewSandboxCSP {
		t.Fatalf("preview CSP = %q, want %q", prevHdr.Get("Content-Security-Policy"), api.PreviewSandboxCSP)
	}

	// 2. Live PTY SSE stream works for operator & admin.
	for _, roleCookie := range []*http.Cookie{opC, adminC} {
		sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
		sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, coreURL+"/api/v2/pty/stream?node_id=stream-node-01&project_id=stream-proj&session_id=s1", nil)
		sseReq.AddCookie(roleCookie)
		sseResp, err := (&http.Client{}).Do(sseReq)
		if err != nil {
			sseCancel()
			t.Fatalf("SSE GET failed: %v", err)
		}
		sc := bufio.NewScanner(sseResp.Body)
		var lines []string
		for sc.Scan() {
			if ln := sc.Text(); ln != "" {
				lines = append(lines, ln)
			}
			if len(lines) >= 2 {
				break
			}
		}
		sseCancel()
		_ = sseResp.Body.Close()
		if len(lines) < 2 || lines[0] != ": connected" || !strings.Contains(lines[1], "wired-sse-ok") {
			t.Fatalf("unexpected SSE output: %#v", lines)
		}
	}

	// 3. Operator rejected on POST PTY input (403); admin succeeds & audit is secret-free.
	opPostCode, _, _ := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/pty/stream?node_id=stream-node-01&project_id=stream-proj&session_id=s1", map[string]any{
		"session_id": "s1",
		"type":       "input",
		"data":       []byte("echo nope\n"),
	}, opC, opCSRF)
	if opPostCode != http.StatusForbidden {
		t.Fatalf("operator POST pty = %d, want 403", opPostCode)
	}

	secretInput := "export DB_PASS=UltraSecretWireKey99\n"
	admPostCode, _, admPostBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/pty/stream?node_id=stream-node-01&project_id=stream-proj&session_id=s1", map[string]any{
		"session_id": "s1",
		"type":       "input",
		"data":       []byte(secretInput),
	}, adminC, adminCSRF)
	if admPostCode != http.StatusOK {
		t.Fatalf("admin POST pty = %d %s, want 200", admPostCode, string(admPostBody))
	}
	waitForCondition(t, 3*time.Second, 15*time.Millisecond, "node received keystrokes", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return string(gotKeystrokes) == secretInput
	})

	audCode, _, audBody := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/audit", nil, adminC, "")
	if audCode != http.StatusOK || !strings.Contains(string(audBody), `"pty.stream.input"`) {
		t.Fatalf("audit missing pty.stream.input: %d %s", audCode, string(audBody))
	}
	if strings.Contains(string(audBody), "UltraSecretWireKey99") {
		t.Fatalf("audit leaked raw keystroke: %s", string(audBody))
	}
	_ = ymSess.Close()
	wg.Wait()
}
