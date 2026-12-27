package gatewayembed

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func TestStartValidationAndPartialStartCleanup(t *testing.T) {
	t.Setenv(InternalTokenEnvVar, "")
	t.Setenv(MetricsTokenEnvVar, "")

	if _, err := Start(Config{}); err == nil {
		t.Fatal("expected error for empty DataDir")
	}
	if _, err := Start(Config{DataDir: t.TempDir(), ControlListenAddr: "0.0.0.0:0"}); err == nil {
		t.Fatal("expected non-loopback control refusal")
	}
	if _, err := Start(Config{DataDir: t.TempDir(), ControlListenAddr: "127.0.0.1:0", MetricsToken: strings.Repeat("m", MaxTokenBytes+1)}); err == nil {
		t.Fatal("expected oversized metrics token rejection")
	}
	for _, badMT := range []string{"   ", "short", "syn_mcp_" + strings.Repeat("m", 36)} {
		if _, err := Start(Config{DataDir: t.TempDir(), ControlListenAddr: "127.0.0.1:0", MetricsToken: badMT}); err == nil {
			t.Fatalf("expected metrics token %q rejection", badMT)
		}
	}
	t.Setenv(MetricsTokenEnvVar, "   ")
	if _, err := Start(Config{DataDir: t.TempDir(), ControlListenAddr: "127.0.0.1:0"}); err == nil {
		t.Fatal("expected whitespace-only SYNAPSE_METRICS_TOKEN env rejection")
	}
	t.Setenv(MetricsTokenEnvVar, "")

	// Occupied enrollment port fails Start cleanly after control port was already bound.
	occEnroll, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occEnroll.Close()
	if _, err := Start(Config{
		DataDir:           t.TempDir(),
		ControlListenAddr: "127.0.0.1:0",
		EnrollListenAddr:  occEnroll.Addr().String(),
		TunnelListenAddr:  "127.0.0.1:0",
	}); err == nil {
		t.Fatal("expected error when enrollment port is occupied")
	}

	// Occupied tunnel port fails Start cleanly after control + enroll ports were bound.
	occTunnel, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occTunnel.Close()
	if _, err := Start(Config{
		DataDir:           t.TempDir(),
		ControlListenAddr: "127.0.0.1:0",
		EnrollListenAddr:  "127.0.0.1:0",
		TunnelListenAddr:  occTunnel.Addr().String(),
	}); err == nil {
		t.Fatal("expected error when tunnel port is occupied")
	}

	// Nil receiver Shutdown is safe.
	var nilSrv *Server
	if err := nilSrv.Shutdown(context.Background()); err != nil {
		t.Fatalf("nil Shutdown error: %v", err)
	}
}

func TestServerFullMTLS13YamuxLifecycleRevokeAndLIFOShutdown(t *testing.T) {
	t.Setenv(InternalTokenEnvVar, "")
	mTok := strings.Repeat("r", 36)
	t.Setenv(MetricsTokenEnvVar, mTok)

	dataDir := t.TempDir()
	srv, err := Start(Config{
		DataDir:           dataDir,
		ControlListenAddr: "127.0.0.1:0",
		EnrollListenAddr:  "127.0.0.1:0",
		TunnelListenAddr:  "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	if srv.ControlAddr() == "" || srv.EnrollAddr() == "" || srv.TunnelAddr() == "" || srv.TunnelPort() <= 0 {
		t.Fatal("expected all listeners bound with non-empty addresses")
	}
	if !strings.HasPrefix(srv.ControlHTTPURL(), "http://127.0.0.1:") || !strings.HasPrefix(srv.LocalEnrollHTTPURL(), "http://127.0.0.1:") {
		t.Fatalf("unexpected URLs: control=%q enroll=%q", srv.ControlHTTPURL(), srv.LocalEnrollHTTPURL())
	}
	if srv.Hub() == nil || srv.Authority() == nil || len(srv.InternalToken()) < MinInternalTokenLength {
		t.Fatal("expected initialized Hub, Authority, and InternalToken")
	}
	if _, err := os.Stat(filepath.Join(dataDir, InternalTokenFilename)); err != nil {
		t.Fatalf("expected persisted internal token file: %v", err)
	}

	client := &http.Client{Timeout: 5 * time.Second}

	// 1. Issue join token over loopback control plane.
	tokReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/tokens", strings.NewReader(`{"project_id":"lab-proj","tier":"TIER_2_WORKSPACE_JAIL","ttl_minutes":10}`))
	tokReq.Header.Set(internalTokenHeader, srv.InternalToken())
	tokResp, err := client.Do(tokReq)
	if err != nil {
		t.Fatal(err)
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("issue token: %d", tokResp.StatusCode)
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&issued); err != nil {
		t.Fatal(err)
	}

	// 2. Exchange ECDSA P-256 CSR on enrollment listener.
	csrPEM, priv := generateTestCSR(t, "embed-node-01")
	csrPayload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: issued.Token,
		NodeID:    "embed-node-01",
		CSRPerm:   csrPEM,
	})
	csrResp, err := client.Post(srv.LocalEnrollHTTPURL()+"/api/v1/bootstrap/csr", "application/json", bytes.NewReader(csrPayload))
	if err != nil {
		t.Fatal(err)
	}
	defer csrResp.Body.Close()
	if csrResp.StatusCode != http.StatusOK {
		t.Fatalf("CSR bootstrap: %d", csrResp.StatusCode)
	}
	var boot tunnelv1.CSRBootstrapResponse
	if err := json.NewDecoder(csrResp.Body).Decode(&boot); err != nil || !boot.Success || boot.TunnelPort != srv.TunnelPort() {
		t.Fatalf("invalid CSR response: %+v err=%v", boot, err)
	}

	// 3. Dial real mTLS 1.3 + reverse Yamux server role (Hub runs yamux.Client per hub.go:215).
	tlsCfg := makeNodeClientTLSConfig(t, boot.CACertPEM, boot.CertPEM, priv)
	tlsConn, err := tls.Dial("tcp", srv.TunnelAddr(), tlsCfg)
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
		t.Fatalf("yamux.Server init failed: %v", err)
	}
	defer ymSrv.Close()

	stream, err := ymSrv.OpenStream()
	if err != nil {
		t.Fatalf("open telemetry stream: %v", err)
	}
	defer stream.Close()
	if err := tunnelv1.WriteFrame(stream, tunnelv1.StreamHeader{StreamType: tunnelv1.StreamTypeTelemetry}); err != nil {
		t.Fatalf("write stream header: %v", err)
	}
	if err := tunnelv1.WriteFrame(stream, tunnelv1.NodeHeartbeat{
		NodeID:        "embed-node-01",
		Hostname:      "embed-node-01.example.invalid",
		OSArch:        "linux/amd64",
		CPUPercent:    18.5,
		RAMPercent:    42.0,
		DiskPercent:   25.0,
		TimestampUnix: time.Now().UTC().Unix(),
	}); err != nil {
		t.Fatalf("write heartbeat: %v", err)
	}

	// Wait until Hub registers the node and heartbeat.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		nodes := srv.Hub().ListNodes()
		if len(nodes) == 1 && nodes[0].LastHeartbeat != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	nodes := srv.Hub().ListNodes()
	if len(nodes) != 1 || !nodes[0].Online || nodes[0].LastHeartbeat == nil {
		t.Fatalf("expected online node with heartbeat, got %+v", nodes)
	}

	// Verify /metrics renders active node gauges without hostname label.
	mReq, _ := http.NewRequest(http.MethodGet, srv.LocalEnrollHTTPURL()+"/metrics", nil)
	mReq.Header.Set(metricsTokenHeader, mTok)
	mResp, err := client.Do(mReq)
	if err != nil {
		t.Fatal(err)
	}
	var mBuf bytes.Buffer
	_, _ = mBuf.ReadFrom(mResp.Body)
	_ = mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK || !strings.Contains(mBuf.String(), `synapse_node_cpu_percent{node_id="embed-node-01"} 18.50`) || strings.Contains(mBuf.String(), "hostname=") {
		t.Fatalf("unexpected metrics with active node: %d %s", mResp.StatusCode, mBuf.String())
	}

	// 4. Revoke + evict over control plane, then verify reconnect fails CRL check.
	evReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/nodes/evict", strings.NewReader(`{"node_id":"embed-node-01","reason":"compromised"}`))
	evReq.Header.Set(internalTokenHeader, srv.InternalToken())
	evResp, err := client.Do(evReq)
	if err != nil {
		t.Fatal(err)
	}
	defer evResp.Body.Close()
	var evOut struct {
		OK             bool `json:"ok"`
		SessionEvicted bool `json:"session_evicted"`
	}
	if err := json.NewDecoder(evResp.Body).Decode(&evOut); err != nil || !evOut.OK || !evOut.SessionEvicted {
		t.Fatalf("evict failed: status=%d out=%+v err=%v", evResp.StatusCode, evOut, err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "pki", "CRL.json")); err != nil {
		t.Fatalf("expected CRL.json persisted: %v", err)
	}
	// In TLS 1.3, the server sends its rejection alert after client Finished; read to observe it.
	if conn, dialErr := tls.Dial("tcp", srv.TunnelAddr(), tlsCfg); dialErr == nil {
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var one [1]byte
		if _, readErr := conn.Read(one[:]); readErr == nil {
			t.Fatal("expected revoked client certificate connection to be rejected by server CRL check")
		} else if nErr, ok := readErr.(net.Error); ok && nErr.Timeout() {
			t.Fatalf("expected CRL TLS rejection alert or close, got timeout: %v", readErr)
		}
	}

	// 5. Idempotent LIFO Shutdown with nil ctx fallback and explicit ctx.
	if err := srv.Shutdown(nil); err != nil {
		t.Fatalf("Shutdown(nil) failed: %v", err)
	}
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown failed: %v", err)
	}
}

func makeNodeClientTLSConfig(t *testing.T, caPEM, certPEM []byte, priv *ecdsa.PrivateKey) *tls.Config {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to parse CA cert PEM")
	}
	cert, err := tls.X509KeyPair(certPEM, marshalECKeyPEM(t, priv))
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

func marshalECKeyPEM(t *testing.T, priv *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC " + "PRIVATE KEY", Bytes: der})
}

func TestPreviewWriteDeadlineClearedAndTokenRace(t *testing.T) {
	t.Setenv(InternalTokenEnvVar, "")
	t.Setenv(MetricsTokenEnvVar, "")

	srv, err := Start(Config{
		DataDir:           t.TempDir(),
		ControlListenAddr: "127.0.0.1:0",
		EnrollListenAddr:  "127.0.0.1:0",
		TunnelListenAddr:  "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	// 1. Verify buildControlMux clears WriteDeadline via ResponseController on /preview/.
	h := buildControlMux(srv.Authority(), srv.Hub(), &srv.tokenMu, srv.InternalToken(), "v2.5.1", time.Now().UTC(), srv.TunnelPort)
	spy := &deadlineSpyWriter{ResponseWriter: &nopResponseWriter{header: make(http.Header)}}
	req, _ := http.NewRequest(http.MethodGet, "/preview/node-1/8080/", nil)
	req.Header.Set(internalTokenHeader, srv.InternalToken())
	h.ServeHTTP(spy, req)
	if !spy.called || !spy.deadline.IsZero() {
		t.Fatalf("expected /preview/ to call SetWriteDeadline(zero), called=%v deadline=%v", spy.called, spy.deadline)
	}

	// 2. Concurrent GET /api/v1/tokens and POST /api/v1/bootstrap/csr under -race (M-1).
	client := &http.Client{Timeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 15 {
			req, _ := http.NewRequest(http.MethodGet, srv.ControlHTTPURL()+"/api/v1/tokens", nil)
			req.Header.Set(internalTokenHeader, srv.InternalToken())
			r, rErr := client.Do(req)
			if rErr == nil {
				_ = r.Body.Close()
			}
		}
	}()
	csrPEM, _ := generateTestCSR(t, "race-node")
	for range 5 {
		tokReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/tokens", strings.NewReader(`{"project_id":"race-proj","ttl_minutes":5}`))
		tokReq.Header.Set(internalTokenHeader, srv.InternalToken())
		r, rErr := client.Do(tokReq)
		if rErr != nil {
			t.Fatal(rErr)
		}
		var out struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		_ = r.Body.Close()
		payload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{JoinToken: out.Token, NodeID: "race-node", CSRPerm: csrPEM})
		cr, cErr := client.Post(srv.LocalEnrollHTTPURL()+"/api/v1/bootstrap/csr", "application/json", bytes.NewReader(payload))
		if cErr != nil {
			t.Fatal(cErr)
		}
		_ = cr.Body.Close()
	}
	<-done
}

type nopResponseWriter struct {
	header http.Header
}

func (n *nopResponseWriter) Header() http.Header         { return n.header }
func (n *nopResponseWriter) WriteHeader(int)             {}
func (n *nopResponseWriter) Write(p []byte) (int, error) { return len(p), nil }

type deadlineSpyWriter struct {
	http.ResponseWriter
	called   bool
	deadline time.Time
}

func (d *deadlineSpyWriter) SetWriteDeadline(t time.Time) error {
	d.called = true
	d.deadline = t
	return nil
}
