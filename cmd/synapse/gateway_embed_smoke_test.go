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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gatewayembed"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func TestGatewayEmbedCompiledBinarySmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary smoke test in -short mode")
	}

	tmp := t.TempDir()
	binPath := filepath.Join(tmp, "synapse-embed-smoke")
	buildSynapseBinary(t, binPath, "v2.5.1")
	dataDir := t.TempDir()

	cmd := exec.Command(
		binPath,
		"--listen", "127.0.0.1:0",
		"--embed-gateway",
		"--enroll-listen", "127.0.0.1:0",
		"--gateway-control-listen", "127.0.0.1:0",
		"--tunnel-listen", "127.0.0.1:0",
		"--modules", "echo,health",
		"--data-dir", dataDir,
	)
	cleanEnv := filterOutEnv(os.Environ(),
		gatewayembed.InternalTokenEnvVar,
		gatewayembed.MetricsTokenEnvVar,
		"CORE_GATEWAY_URL",
		"SYNAPSE_GATEWAY_ENROLL_URL",
		"SYNAPSE_EMBED_GATEWAY",
		"SYNAPSE_LEGACY_WEB_URL",
		"SYNAPSE_CORE_HTTP_ADDR",
		"SYNAPSE_TLS_MODE",
		"SYNAPSE_INSECURE_HTTP",
		"SYNAPSE_ENROLL_HTTP_ADDR",
		"SYNAPSE_GATEWAY_CONTROL_ADDR",
		"SYNAPSE_GATEWAY_HTTP_ADDR",
		"SYNAPSE_TUNNEL_LISTEN_ADDR",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "all_proxy",
	)
	cmd.Env = append(cleanEnv, "SYNAPSE_DEBUG=1")
	var srvOut, srvErr safeBuffer
	cmd.Stdout = &srvOut
	cmd.Stderr = &srvErr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start synapse binary: %v", err)
	}
	exited := make(chan struct{})
	var exitErr error
	go func() {
		exitErr = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Kill()
			<-exited
		}
	})

	coreAddr, enrollAddr, controlAddr, tunnelAddr := waitForEmbedSmokeAddrs(t, &srvErr, exited)
	coreURL := "http://" + coreAddr
	enrollURL := "http://" + enrollAddr
	controlURL := "http://" + controlAddr

	setupRaw, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	setupTok := strings.TrimSpace(string(setupRaw))
	internalRaw, err := os.ReadFile(filepath.Join(dataDir, gatewayembed.InternalTokenFilename))
	if err != nil {
		t.Fatalf("read internal token: %v", err)
	}
	internalTok := strings.TrimSpace(string(internalRaw))

	client := &http.Client{Timeout: 5 * time.Second}
	var nonTokenBodies strings.Builder

	// 1. Setup + Login on Core.
	code, _, body := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/auth/setup", map[string]string{
		"setup_token": setupTok,
		"username":    "admin",
		"password":    "StrongEmbedSmokePass!2026",
	}, nil, "")
	nonTokenBodies.Write(body)
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("auth setup failed: %d %s", code, string(body))
	}
	code, loginHdr, loginBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/auth/login", map[string]string{
		"username": "admin",
		"password": "StrongEmbedSmokePass!2026",
	}, nil, "")
	nonTokenBodies.Write(loginBody)
	if code != http.StatusOK {
		t.Fatalf("auth login failed: %d %s", code, string(loginBody))
	}
	sessCookie, csrf := extractSessionAndCSRF(t, loginHdr, loginBody)

	// 2. Issue one-time join token over /api/v2/tokens (proves tokIssuer auto-wired).
	code, _, tokBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/tokens", map[string]any{
		"project_id":  "default",
		"tier":        "TIER_2_WORKSPACE_JAIL",
		"ttl_minutes": 10,
	}, sessCookie, csrf)
	if code != http.StatusCreated {
		t.Fatalf("POST /api/v2/tokens failed: %d %s", code, string(tokBody))
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(tokBody, &issued); err != nil || !strings.HasPrefix(issued.Token, "syn_join_") {
		t.Fatalf("invalid join token response: %s err=%v", string(tokBody), err)
	}
	joinTok := issued.Token

	// 3. Verify R15 split on embedded enrollment port (control & install.sh -> 404).
	for _, path := range []string{"/api/v1/nodes", "/install.sh"} {
		req, _ := http.NewRequest(http.MethodGet, enrollURL+path, nil)
		req.Header.Set("X-Synapse-Internal-Token", internalTok)
		resp, doErr := client.Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		nonTokenBodies.Write(b)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for %s on enroll port, got %d %s", path, resp.StatusCode, string(b))
		}
	}

	// 4. Generate real ECDSA P-256 CSR and exchange on embedded enrollment listener.
	nodePriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "smoke-node-01"},
	}, nodePriv)
	if err != nil {
		t.Fatal(err)
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	csrReqPayload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: joinTok,
		NodeID:    "smoke-node-01",
		CSRPerm:   csrPEM,
	})
	resp, err := client.Post(enrollURL+"/api/v1/bootstrap/csr", "application/json", bytes.NewReader(csrReqPayload))
	if err != nil {
		t.Fatal(err)
	}
	csrBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	nonTokenBodies.Write(csrBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap CSR failed: %d %s", resp.StatusCode, string(csrBody))
	}
	var boot tunnelv1.CSRBootstrapResponse
	if err := json.Unmarshal(csrBody, &boot); err != nil || !boot.Success || boot.TunnelPort <= 0 {
		t.Fatalf("invalid CSR response: %s err=%v", string(csrBody), err)
	}

	// 5. Replay consumed join token via Core Front-Door (proves Front-Door auto-wiring + replay guard).
	replayResp, err := client.Post(coreURL+"/api/v1/bootstrap/csr", "application/json", bytes.NewReader(csrReqPayload))
	if err != nil {
		t.Fatal(err)
	}
	replayBody, _ := io.ReadAll(replayResp.Body)
	_ = replayResp.Body.Close()
	nonTokenBodies.Write(replayBody)
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed join token via Front-Door, got %d %s", replayResp.StatusCode, string(replayBody))
	}

	// 6. Verify GET /api/v1/tokens redacts plaintext join token.
	listTokReq, _ := http.NewRequest(http.MethodGet, controlURL+"/api/v1/tokens", nil)
	listTokReq.Header.Set("X-Synapse-Internal-Token", internalTok)
	listTokResp, err := client.Do(listTokReq)
	if err != nil {
		t.Fatal(err)
	}
	listTokBody, _ := io.ReadAll(listTokResp.Body)
	_ = listTokResp.Body.Close()
	nonTokenBodies.Write(listTokBody)
	if listTokResp.StatusCode != http.StatusOK || !strings.Contains(string(listTokBody), "syn_join_...") {
		t.Fatalf("expected redacted GET /api/v1/tokens, got %d %s", listTokResp.StatusCode, string(listTokBody))
	}

	// 7. Dial real mTLS 1.3 + reverse Yamux server role and send heartbeat.
	tlsCfg := buildSmokeNodeTLSConfig(t, boot.CACertPEM, boot.CertPEM, nodePriv)
	tlsConn, err := tls.Dial("tcp", tunnelAddr, tlsCfg)
	if err != nil {
		t.Fatalf("mTLS 1.3 dial failed: %v", err)
	}
	if tlsConn.ConnectionState().Version != tls.VersionTLS13 {
		_ = tlsConn.Close()
		t.Fatalf("expected TLS 1.3, got 0x%x", tlsConn.ConnectionState().Version)
	}
	ymSrv, err := yamux.Server(tlsConn, yamux.DefaultConfig())
	if err != nil {
		_ = tlsConn.Close()
		t.Fatalf("yamux.Server failed: %v", err)
	}
	defer ymSrv.Close()
	stream, err := ymSrv.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream failed: %v", err)
	}
	defer stream.Close()
	if err := tunnelv1.WriteFrame(stream, tunnelv1.StreamHeader{StreamType: tunnelv1.StreamTypeTelemetry}); err != nil {
		t.Fatalf("WriteFrame header: %v", err)
	}
	if err := tunnelv1.WriteFrame(stream, tunnelv1.NodeHeartbeat{
		NodeID:        "smoke-node-01",
		Hostname:      "smoke-node-01.example.invalid",
		OSArch:        "linux/amd64",
		CPUPercent:    21.5,
		RAMPercent:    48.0,
		DiskPercent:   30.0,
		TimestampUnix: time.Now().UTC().Unix(),
	}); err != nil {
		t.Fatalf("WriteFrame heartbeat: %v", err)
	}

	// 8. Verify node visibility in /api/v2/nodes, /api/v2/mcp, /api/v2/debug, and /api/v2/health/hosts.
	waitForCondition(t, 5*time.Second, 50*time.Millisecond, "node visible in /api/v2/nodes", func() bool {
		c, _, b := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/nodes", nil, sessCookie, "")
		if c == http.StatusOK && strings.Contains(string(b), `"smoke-node-01"`) && strings.Contains(string(b), `"online":true`) {
			nonTokenBodies.Write(b)
			return true
		}
		return false
	})
	code, _, mcpBody := smokeRequest(t, client, http.MethodPost, coreURL+"/api/v2/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "core_manage_cluster_nodes",
			"arguments": map[string]any{"action": "list"},
		},
	}, sessCookie, csrf)
	nonTokenBodies.Write(mcpBody)
	if code != http.StatusOK || !strings.Contains(string(mcpBody), "smoke-node-01") {
		t.Fatalf("POST /api/v2/mcp failed to see live node: %d %s", code, string(mcpBody))
	}
	code, _, dbgBody := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/debug", nil, sessCookie, "")
	nonTokenBodies.Write(dbgBody)
	if code != http.StatusOK || !strings.Contains(string(dbgBody), `"configured":true`) || !strings.Contains(string(dbgBody), `"reachable":true`) || !strings.Contains(string(dbgBody), `"connected_nodes":1`) {
		t.Fatalf("GET /api/v2/debug unexpected: %d %s", code, string(dbgBody))
	}
	waitForCondition(t, 40*time.Second, 250*time.Millisecond, "node ingested in /api/v2/health/hosts", func() bool {
		c, _, b := smokeRequest(t, client, http.MethodGet, coreURL+"/api/v2/health/hosts", nil, sessCookie, "")
		if c == http.StatusOK && strings.Contains(string(b), `"smoke-node-01"`) {
			nonTokenBodies.Write(b)
			return true
		}
		return false
	})

	// 9. Revoke & evict node via loopback control plane; confirm CRL.json & reconnect failure.
	evReq, reqErr := http.NewRequest(http.MethodPost, controlURL+"/api/v1/nodes/evict", strings.NewReader(`{"node_id":"smoke-node-01","reason":"smoke-evict"}`))
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	evReq.Header.Set("X-Synapse-Internal-Token", internalTok)
	evResp, err := client.Do(evReq)
	if err != nil {
		t.Fatal(err)
	}
	evBody, _ := io.ReadAll(evResp.Body)
	_ = evResp.Body.Close()
	nonTokenBodies.Write(evBody)
	if evResp.StatusCode != http.StatusOK || !strings.Contains(string(evBody), `"session_evicted":true`) {
		t.Fatalf("evict failed: %d %s", evResp.StatusCode, string(evBody))
	}
	crlRaw, err := os.ReadFile(filepath.Join(dataDir, "pki", "CRL.json"))
	if err != nil || !strings.Contains(string(crlRaw), `"smoke-node-01"`) {
		t.Fatalf("expected CRL.json containing smoke-node-01: err=%v body=%s", err, string(crlRaw))
	}
	if rc, dialErr := tls.Dial("tcp", tunnelAddr, tlsCfg); dialErr == nil {
		defer rc.Close()
		_ = rc.SetReadDeadline(time.Now().Add(2 * time.Second))
		var one [1]byte
		if _, readErr := rc.Read(one[:]); readErr == nil {
			t.Fatal("expected revoked cert reconnect to fail CRL verification")
		} else if nErr, ok := readErr.(net.Error); ok && nErr.Timeout() {
			t.Fatalf("expected CRL TLS rejection alert or close, got timeout: %v", readErr)
		}
	}

	// 10. Graceful SIGINT exit 0 + --verify-audit valid:true + zero secret/key leaks.
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("send SIGINT: %v", err)
	}
	select {
	case <-exited:
		if exitErr != nil {
			t.Fatalf("expected clean exit 0 on SIGINT, got %v\nstderr:\n%s", exitErr, srvErr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for SIGINT graceful shutdown")
	}

	verOut, verErr, err := runBin(t, binPath, nil, "--verify-audit", "--data-dir", dataDir)
	if err != nil || !strings.Contains(verOut, `"valid":true`) {
		t.Fatalf("--verify-audit failed: err=%v out=%s err=%s", err, verOut, verErr)
	}

	assertNoSmokeLeaks(t, dataDir, srvOut.String(), srvErr.String(), nonTokenBodies.String(), verOut+"\n"+verErr+"\n"+string(crlRaw), setupTok, internalTok, joinTok)
}

func waitForEmbedSmokeAddrs(t *testing.T, errBuf *safeBuffer, exited <-chan struct{}) (string, string, string, string) {
	t.Helper()
	coreRx := regexp.MustCompile(`Go Core foundation listening on http://(127\.0\.0\.1:\d+)`)
	embedRx := regexp.MustCompile(`embedded gateway listening \(enroll=(127\.0\.0\.1:\d+) control=(127\.0\.0\.1:\d+) tunnel=(127\.0\.0\.1:\d+)\)`)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			t.Fatalf("synapse exited prematurely\nstderr:\n%s", errBuf.String())
		default:
		}
		txt := errBuf.String()
		cm := coreRx.FindStringSubmatch(txt)
		em := embedRx.FindStringSubmatch(txt)
		if len(cm) == 2 && len(em) == 4 {
			return cm[1], em[1], em[2], em[3]
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for listener addresses\nstderr:\n%s", errBuf.String())
	return "", "", "", ""
}

func extractSessionAndCSRF(t *testing.T, hdr http.Header, body []byte) (*http.Cookie, string) {
	t.Helper()
	var sessCookie *http.Cookie
	rawCookies := (&http.Response{Header: hdr}).Cookies()
	for _, c := range rawCookies {
		if strings.Contains(c.Name, "synapse_session") {
			sessCookie = c
			break
		}
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(body, &out)
	if sessCookie == nil || out.CSRFToken == "" {
		t.Fatalf("missing session cookie or csrf_token: cookies=%v body=%s", rawCookies, string(body))
	}
	return sessCookie, out.CSRFToken
}

func buildSmokeNodeTLSConfig(t *testing.T, caPEM, certPEM []byte, priv *ecdsa.PrivateKey) *tls.Config {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to parse CA PEM")
	}
	der, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC " + "PRIVATE KEY", Bytes: der})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   "synapse-core-gateway",
		MinVersion:   tls.VersionTLS13,
		MaxVersion:   tls.VersionTLS13,
	}
}

func waitForCondition(t *testing.T, timeout, step time.Duration, label string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(step)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, label)
}

func filterOutEnv(env []string, drop ...string) []string {
	deny := make(map[string]bool, len(drop))
	for _, k := range drop {
		deny[k] = true
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && deny[k] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func assertNoSmokeLeaks(t *testing.T, dataDir, stdout, stderr, httpBodies, auditOut, setupTok, internalTok, joinTok string) {
	t.Helper()
	keyMarker := "PRIVATE " + "KEY"
	targets := map[string]string{
		"stdout":     stdout,
		"stderr":     stderr,
		"httpBodies": httpBodies,
		"auditOut":   auditOut,
	}
	for _, name := range []string{"synapse.db", "synapse.db-wal", "synapse.db-shm"} {
		if raw, err := os.ReadFile(filepath.Join(dataDir, name)); err == nil {
			targets[name] = string(raw)
		}
	}
	for target, content := range targets {
		for label, secret := range map[string]string{
			"setup_token":    setupTok,
			"internal_token": internalTok,
			"join_token":     joinTok,
			"private_key":    keyMarker,
		} {
			if secret != "" && strings.Contains(content, secret) {
				t.Fatalf("secret leak (%s) detected in %s", label, target)
			}
		}
	}
}
