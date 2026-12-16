package hub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func dialTestMTLSNode(t *testing.T, auth *pki.Authority, addr, projectID, nodeID string) (*yamux.Session, net.Conn) {
	t.Helper()
	tok := auth.CreateJoinToken(projectID, tunnelv1.Tier1Unleashed, time.Minute)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate client key: %v", err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: nodeID},
	}, priv)
	if err != nil {
		t.Fatalf("create CSR: %v", err)
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	certPEM, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tok.Token,
		NodeID:    nodeID,
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatalf("sign CSR: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal EC key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cliCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("load client keypair: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(auth.CACertPEM)
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		Certificates: []tls.Certificate{cliCert},
		RootCAs:      pool,
		MinVersion:   tls.VersionTLS13,
		ServerName:   "synapse-core-gateway",
	})
	if err != nil {
		t.Fatalf("dial mTLS: %v", err)
	}
	sess, err := yamux.Server(conn, yamux.DefaultConfig())
	if err != nil {
		_ = conn.Close()
		t.Fatalf("yamux server init: %v", err)
	}
	return sess, conn
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	if !fn() {
		t.Fatalf("timed out after %s waiting for %s", timeout, desc)
	}
}

func TestHubCloseDrainsActiveServeMTLSAndInFlightVaultWrites(t *testing.T) {
	vaultDir, err := os.MkdirTemp("", "hub-lifecycle-vault-*")
	if err != nil {
		t.Fatalf("mkdir temp vault: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(vaultDir) })

	h := NewHub(vaultDir)
	h.SetDebugEnabled(true)
	h.EnsureNodeAssignedToProject("proj-auto", "mtls-drain-node", tunnelv1.Tier1Unleashed)

	projDir := filepath.Join(vaultDir, "proj-mtls")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir proj-mtls: %v", err)
	}
	rawState, err := json.Marshal(map[string]any{
		"project_id":     "proj-mtls",
		"assigned_nodes": []any{},
		"registered_services": []map[string]any{
			{
				"service_id": "svc-web",
				"name":       "Web Portal",
				"node_id":    "mtls-drain-node",
				"port":       8080,
				"protocol":   "http",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal initial state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "State.json"), rawState, 0o644); err != nil {
		t.Fatalf("write State.json: %v", err)
	}

	auth, err := pki.NewAuthority(t.TempDir())
	if err != nil {
		t.Fatalf("new PKI authority: %v", err)
	}
	tlsLis, err := tls.Listen("tcp", "127.0.0.1:0", auth.ServerTLSConfig())
	if err != nil {
		t.Fatalf("listen mTLS: %v", err)
	}

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- h.ServeMTLS(tlsLis)
	}()

	sess1, conn1 := dialTestMTLSNode(t, auth, tlsLis.Addr().String(), "proj-mtls", "mtls-drain-node")
	defer conn1.Close()
	defer sess1.Close()
	waitForCondition(t, 3*time.Second, "first node registration", func() bool {
		return len(h.ListNodes()) == 1
	})

	sess2, conn2 := dialTestMTLSNode(t, auth, tlsLis.Addr().String(), "proj-mtls", "mtls-drain-node")
	defer conn2.Close()
	defer sess2.Close()
	select {
	case <-sess1.CloseChan():
	case <-time.After(3 * time.Second):
		t.Fatal("expected first Yamux session to be closed on live session replacement")
	}

	telStream, err := sess2.OpenStream()
	if err != nil {
		t.Fatalf("open telemetry stream: %v", err)
	}
	defer telStream.Close()
	if err := tunnelv1.WriteFrame(telStream, tunnelv1.StreamHeader{StreamType: tunnelv1.StreamTypeTelemetry}); err != nil {
		t.Fatalf("write telemetry stream header: %v", err)
	}

	// Drain initial target push while concurrently streaming heartbeats to stress teardown mid-write.
	go func() {
		var targets []tunnelv1.ServiceHealthTarget
		_ = tunnelv1.ReadFrame(telStream, &targets)
	}()
	for i := 0; i < 40; i++ {
		_ = tunnelv1.WriteFrame(telStream, tunnelv1.NodeHeartbeat{
			NodeID:        "mtls-drain-node",
			Hostname:      "drain-host",
			OSArch:        "linux/amd64",
			CPUPercent:    15.0 + float64(i),
			TimestampUnix: time.Now().Unix(),
			Services: []tunnelv1.ServiceHealthStatus{
				{ServiceID: "svc-web", Name: "Web Portal", Port: 8080, Healthy: true, LatencyMs: 3},
			},
		})
	}

	// Trigger Close immediately while telemetry heartbeats and vault writes may still be in flight.
	if err := h.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("idempotent second Close failed: %v", err)
	}

	select {
	case <-serveErrCh:
	case <-time.After(time.Second):
		t.Fatal("ServeMTLS did not return before Close completed")
	}

	if got := len(h.ListNodes()); got != 0 {
		t.Fatalf("expected 0 active nodes after Close, got %d", got)
	}

	// Immediate RemoveAll on vaultDir must succeed cleanly with zero racing background writers.
	if err := os.RemoveAll(vaultDir); err != nil {
		t.Fatalf("RemoveAll after Hub.Close failed (trailing writer race): %v", err)
	}
	if _, err := os.Stat(vaultDir); !os.IsNotExist(err) {
		t.Fatalf("expected vaultDir to remain absent after RemoveAll, stat err=%v", err)
	}

	// Verify closed Hub rejects new background operations without recreating vaultDir.
	postLis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("post-close listen: %v", err)
	}
	if err := h.ServeMTLS(postLis); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected net.ErrClosed from ServeMTLS after Close, got %v", err)
	}
	p1, p2 := net.Pipe()
	defer p1.Close()
	h.startConnection(p2)
	s1, s2 := net.Pipe()
	defer s1.Close()
	h.startNodeStream(&ConnectedNode{NodeID: "closed-node"}, s2)
	h.startVaultTargetSync("closed-node")
	h.Wait()

	if _, err := os.Stat(vaultDir); !os.IsNotExist(err) {
		t.Fatalf("closed Hub must not write to vaultDir, stat err=%v", err)
	}
}

func TestHubWaitDrainsNodeStreamAndTargetSyncWithoutClosingHub(t *testing.T) {
	vaultDir := t.TempDir()
	h := NewHub(vaultDir)
	t.Cleanup(func() { _ = h.Close() })

	// Calling Wait on an idle Hub must return immediately.
	h.Wait()

	h.EnsureNodeAssignedToProject("proj-wait", "node-wait", tunnelv1.Tier2WorkspaceJail)
	cNode := &ConnectedNode{
		NodeID:      "node-wait",
		Tier:        tunnelv1.Tier2WorkspaceJail,
		RemoteAddr:  "127.0.0.1:50500",
		ConnectedAt: time.Now().UTC(),
	}
	h.mu.Lock()
	h.nodes["node-wait"] = cNode
	h.mu.Unlock()

	for round := 1; round <= 2; round++ {
		beatClient, beatServer := net.Pipe()
		h.startNodeStream(cNode, beatServer)
		if err := tunnelv1.WriteFrame(beatClient, tunnelv1.StreamHeader{StreamType: tunnelv1.StreamTypeTelemetry}); err != nil {
			t.Fatalf("round %d write header: %v", round, err)
		}
		wantCPU := float64(round * 10)
		if err := tunnelv1.WriteFrame(beatClient, tunnelv1.NodeHeartbeat{
			NodeID:        "node-wait",
			Hostname:      "wait-host",
			CPUPercent:    wantCPU,
			TimestampUnix: time.Now().Unix(),
		}); err != nil {
			t.Fatalf("round %d write heartbeat: %v", round, err)
		}
		_ = beatClient.Close()
		h.Wait()

		cNode.mu.RLock()
		hb := cNode.LastHeartbeat
		cNode.mu.RUnlock()
		if hb == nil || hb.CPUPercent != wantCPU {
			t.Fatalf("round %d expected LastHeartbeat CPU=%.1f after Wait(), got %+v", round, wantCPU, hb)
		}
	}
}
