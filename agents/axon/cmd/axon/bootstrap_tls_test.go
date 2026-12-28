package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/tunnel"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func startTLSBootstrapCLIServer(t *testing.T) (*httptest.Server, []byte, string) {
	t.Helper()
	caPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Synapse CLI TLS Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caPriv.PublicKey, caPriv)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	sum := sha256.Sum256(caCert.Raw)
	caSHA := hex.EncodeToString(sum[:])

	srvPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "cli-tls-server"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, _ := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvPriv.PublicKey, caPriv)
	srvKeyDER, _ := x509.MarshalECPrivateKey(srvPriv)
	chainPEM := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), caPEM...)
	tlsCert, err := tls.X509KeyPair(chainPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: srvKeyDER}))
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bootstrap/csr":
			var req tunnelv1.CSRBootstrapRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			block, _ := pem.Decode(req.CSRPerm)
			csr, _ := x509.ParseCertificateRequest(block.Bytes)
			cliTmpl := &x509.Certificate{
				SerialNumber: big.NewInt(3),
				Subject:      pkix.Name{CommonName: req.NodeID},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(time.Hour),
				KeyUsage:     x509.KeyUsageDigitalSignature,
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}
			cliDER, _ := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, csr.PublicKey, caPriv)
			cliPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER})
			_ = json.NewEncoder(w).Encode(tunnelv1.CSRBootstrapResponse{
				Success:    true,
				NodeID:     req.NodeID,
				CertPEM:    cliPEM,
				CACertPEM:  caPEM,
				TunnelPort: 8443,
			})
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{tlsCert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, caPEM, caSHA
}

func TestResolveBootstrapTLSFlags(t *testing.T) {
	_, caPEM, caSHA := startTLSBootstrapCLIServer(t)
	tmpDir := t.TempDir()
	caFile := filepath.Join(tmpDir, "ca.crt")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkCA := filepath.Join(tmpDir, "ca-sym.crt")
	if err := os.Symlink(caFile, symlinkCA); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		envFile string
		envSHA  string
		args    []string
		want    tunnel.BootstrapTLSOptions
		wantErr bool
	}{
		{name: "empty defaults"},
		{name: "env fallback", envFile: caFile, envSHA: caSHA, want: tunnel.BootstrapTLSOptions{CAFile: caFile, CASHA256: caSHA}},
		{name: "cli overrides env", envFile: symlinkCA, envSHA: "bad-env-sha", args: []string{"--ca-file", caFile, "--ca-sha256", caSHA}, want: tunnel.BootstrapTLSOptions{CAFile: caFile, CASHA256: caSHA}},
		{name: "explicit empty ca-file rejected", args: []string{"--ca-file", ""}, wantErr: true},
		{name: "explicit empty ca-sha256 rejected", args: []string{"--ca-sha256", ""}, wantErr: true},
		{name: "whitespace env ca-file rejected", envFile: "   ", wantErr: true},
		{name: "whitespace env ca-sha256 rejected", envSHA: "  \t ", wantErr: true},
		{name: "symlink env ca-file rejected", envFile: symlinkCA, wantErr: true},
		{name: "invalid sha256 rejected", args: []string{"--ca-sha256", "not-hex"}, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SYNAPSE_CA_FILE", tc.envFile)
			t.Setenv("SYNAPSE_CA_SHA256", tc.envSHA)
			fs := flag.NewFlagSet(tc.name, flag.ContinueOnError)
			fFile, fSHA := bindBootstrapTLSFlags(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("parse args: %v", err)
			}
			got, err := resolveBootstrapTLSFlags(fs, fFile, fSHA)
			if tc.wantErr {
				if !errors.Is(err, tunnel.ErrInvalidBootstrapTLS) {
					t.Fatalf("expected ErrInvalidBootstrapTLS, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCLIBootstrapCommandsOverHTTPS(t *testing.T) {
	srv, caPEM, caSHA := startTLSBootstrapCLIServer(t)
	tmpDir := t.TempDir()
	wsDir := t.TempDir()
	caFile := filepath.Join(tmpDir, "ca.crt")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNAPSE_JOIN_TOKEN", "cli-https-token")
	t.Setenv("SYNAPSE_CA_FILE", "")
	t.Setenv("SYNAPSE_CA_SHA256", "")

	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", srv.URL,
		"--workspace-root", wsDir,
		"--node-id", "cli-https-1",
		"--profile", "https-a",
		"--ca-file", caFile,
	})
	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", srv.URL,
		"--workspace-root", wsDir,
		"--add",
		"--gateway", "127.0.0.1:9543",
		"--ca-sha256", caSHA,
	})
	runAddCore([]string{
		"--config-dir", tmpDir,
		"--core", srv.URL,
		"--workspace-root", wsDir,
		"--profile", "https-b",
		"--gateway", "127.0.0.1:9544",
		"--restart=false",
		"--ca-sha256", caSHA,
	})
	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--core", srv.URL,
		"--workspace-root", wsDir,
		"--gateway", "127.0.0.1:9545",
		"--restart=false",
		"--ca-file", caFile,
	})
	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--core", srv.URL,
		"--workspace-root", wsDir,
		"--multi",
		"--profile", "https-c",
		"--gateway", "127.0.0.1:9546",
		"--restart=false",
		"--ca-sha256", caSHA,
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	agentLoopTestCtx = ctx
	defer func() { agentLoopTestCtx = nil }()

	t.Setenv("SYNAPSE_CA_SHA256", caSHA)
	runDaemon([]string{
		"--config-dir", tmpDir,
		"--core", srv.URL,
		"--node-id", "cli-https-daemon",
		"--workspace-root", wsDir,
	})
	loaded, err := tunnel.LoadIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadIdentity after HTTPS CLI bootstrap failed: %v", err)
	}
	if loaded.NodeID != "cli-https-daemon" {
		t.Fatalf("expected NodeID cli-https-daemon, got %q", loaded.NodeID)
	}
	for _, fn := range []string{"node.crt", "node.key", "ca.crt", "config.json"} {
		st, statErr := os.Stat(filepath.Join(tmpDir, fn))
		if statErr != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 %s, err=%v mode=%v", fn, statErr, st.Mode().Perm())
		}
	}
	for _, prof := range []string{"https-a", "https-b", "https-c"} {
		if _, statErr := os.Stat(filepath.Join(tmpDir, "profiles", prof, "config.json")); statErr != nil {
			t.Fatalf("expected saved profile %s/config.json: %v", prof, statErr)
		}
	}
}
