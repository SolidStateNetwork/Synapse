package tunnel

import (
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
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

type testCoreCA struct {
	priv   *ecdsa.PrivateKey
	cert   *x509.Certificate
	pem    []byte
	sha256 string
	pin    [32]byte
}

func generateTestCA(t *testing.T, cn string, notBefore, notAfter time.Time) testCoreCA {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cert.Raw)
	return testCoreCA{priv: priv, cert: cert, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), sha256: hex.EncodeToString(sum[:]), pin: sum}
}

func generateServerTLSCert(t *testing.T, ca testCoreCA, ips []net.IP, dnsNames []string, includeCA bool) tls.Certificate {
	t.Helper()
	srvPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "synapse-core-gateway"},
		IPAddresses: ips, DNSNames: dnsNames, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &srvPriv.PublicKey, ca.priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(srvPriv)
	if err != nil {
		t.Fatal(err)
	}
	chainPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	if includeCA {
		chainPEM = append(chainPEM, ca.pem...)
	}
	tlsCert, err := tls.X509KeyPair(chainPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	return tlsCert
}

func startTLSBootstrapServer(t *testing.T, ca testCoreCA, srvCert tls.Certificate, returnCAPEM []byte, tunnelPort int, hitCount *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hitCount != nil {
			hitCount.Add(1)
		}
		switch r.URL.Path {
		case "/api/v1/bootstrap/csr":
			var req tunnelv1.CSRBootstrapRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			block, _ := pem.Decode(req.CSRPerm)
			csr, err := x509.ParseCertificateRequest(block.Bytes)
			if err != nil {
				http.Error(w, "bad csr", http.StatusBadRequest)
				return
			}
			cliTmpl := &x509.Certificate{
				SerialNumber: big.NewInt(11), Subject: pkix.Name{CommonName: req.NodeID},
				NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
				KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}
			cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, ca.cert, csr.PublicKey, ca.priv)
			if err != nil {
				http.Error(w, "sign error", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(tunnelv1.CSRBootstrapResponse{
				Success: true, NodeID: req.NodeID,
				CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER}), CACertPEM: returnCAPEM, TunnelPort: tunnelPort,
			})
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/v1/nodes":
			t.Errorf("RunDiagnostics must not probe /api/v1/nodes on split-plane enrollment port")
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{srvCert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func assertDirEmptyOrMissing(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	if len(entries) > 0 {
		t.Fatalf("expected zero persisted files in %s, got %d", dir, len(entries))
	}
}

func TestReadRegularCAFileAndValidateURL(t *testing.T) {
	ca := generateTestCA(t, "Unit CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	tmpDir := t.TempDir()
	validFile := filepath.Join(tmpDir, "ca.crt")
	if err := os.WriteFile(validFile, ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRegularCAFile(validFile); err != nil {
		t.Fatalf("expected valid CA file to load: %v", err)
	}
	symlinkFile := filepath.Join(tmpDir, "ca-link.crt")
	if err := os.Symlink(validFile, symlinkFile); err != nil {
		t.Fatal(err)
	}
	emptyFile, badPEMFile := filepath.Join(tmpDir, "empty.crt"), filepath.Join(tmpDir, "bad.crt")
	wrongTypeFile, badDERFile := filepath.Join(tmpDir, "wrong-type.pem"), filepath.Join(tmpDir, "bad-der.pem")
	_ = os.WriteFile(emptyFile, nil, 0o600)
	_ = os.WriteFile(badPEMFile, []byte("not-pem"), 0o600)
	_ = os.WriteFile(wrongTypeFile, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("abc")}), 0o600)
	_ = os.WriteFile(badDERFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("bad")}), 0o600)
	for _, badPath := range []string{"", "bad\npath", tmpDir, filepath.Join(tmpDir, "missing.crt"), symlinkFile, emptyFile, badPEMFile, wrongTypeFile, badDERFile} {
		if _, err := ReadRegularCAFile(badPath); !errors.Is(err, ErrInvalidBootstrapTLS) {
			t.Fatalf("expected ErrInvalidBootstrapTLS for CA path %q, got %v", badPath, err)
		}
	}
	for _, badURL := range []string{"", "https://bad\nurl", "ftp://127.0.0.1:8081", "https://user:pass@127.0.0.1:8443", "https://127.0.0.1:8443#frag", "https://127.0.0.1:8443?x=1"} {
		if _, err := validateBootstrapURL(badURL, BootstrapTLSOptions{}); !errors.Is(err, ErrInvalidBootstrapTLS) {
			t.Fatalf("expected ErrInvalidBootstrapTLS for URL %q, got %v", badURL, err)
		}
	}
	for _, opts := range []BootstrapTLSOptions{{CAFile: validFile}, {CASHA256: ca.sha256}} {
		if _, err := validateBootstrapURL("http://127.0.0.1:8081", opts); !errors.Is(err, ErrInvalidBootstrapTLS) {
			t.Fatalf("expected downgrade rejection over http:// for %+v, got %v", opts, err)
		}
	}
}

func TestBootstrapCSRWithTLS_UntrustedRejectedAndCAFileAccepted(t *testing.T) {
	ca := generateTestCA(t, "Bootstrap CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	srvCert := generateServerTLSCert(t, ca, []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost"}, true)
	var hits atomic.Int32
	srv := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, &hits)
	untrustedDir := filepath.Join(t.TempDir(), "untrusted")
	if _, err := BootstrapCSRWithTLS(untrustedDir, srv.URL, "tok-1", "n-untrusted", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{}); err == nil {
		t.Fatal("expected untrusted self-signed HTTPS bootstrap to fail closed")
	}
	assertDirEmptyOrMissing(t, untrustedDir)
	if hits.Load() != 0 {
		t.Fatalf("expected zero HTTP requests to untrusted TLS server, got %d", hits.Load())
	}
	caFile := filepath.Join(t.TempDir(), "core-ca.crt")
	if err := os.WriteFile(caFile, ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	trustedDir := t.TempDir()
	cfg, err := BootstrapCSRWithTLS(trustedDir, srv.URL, "tok-2", "n-trusted", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CAFile: caFile})
	if err != nil || cfg.NodeID != "n-trusted" {
		t.Fatalf("expected --ca-file bootstrap to succeed: cfg=%+v err=%v", cfg, err)
	}
	for _, fn := range []string{"node.crt", "node.key", "ca.crt", "config.json"} {
		if st, err := os.Stat(filepath.Join(trustedDir, fn)); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 file %s, err=%v mode=%v", fn, err, st.Mode().Perm())
		}
	}
}

func TestRunDiagnostics_HTTPSPerTargetCAPoolAndFailures(t *testing.T) {
	ca := generateTestCA(t, "Diag Core CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	otherCA := generateTestCA(t, "Other Untrusted CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	srvCert := generateServerTLSCert(t, ca, []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost", "synapse-core-gateway"}, true)

	// Start real ephemeral mTLS 1.3 listener because RunDiagnostics always dials CoreGateway directly
	clientCAs := x509.NewCertPool()
	clientCAs.AppendCertsFromPEM(ca.pem)
	tlsLis, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{srvCert},
		ClientCAs:    clientCAs,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS13,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tlsLis.Close()
	go func() {
		for {
			conn, aErr := tlsLis.Accept()
			if aErr != nil {
				return
			}
			if tc, ok := conn.(interface{ Handshake() error }); ok {
				_ = tc.Handshake()
			}
			_ = conn.Close()
		}
	}()
	tunnelPort := tlsLis.Addr().(*net.TCPAddr).Port
	srv := startTLSBootstrapServer(t, ca, srvCert, ca.pem, tunnelPort, nil)

	caFile := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caFile, ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	if _, err := BootstrapCSRWithTLS(cfgDir, srv.URL, "tok-diag-https", "tls-diag-node", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CAFile: caFile}); err != nil {
		t.Fatalf("BootstrapCSRWithTLS for diagnostics failed: %v", err)
	}
	repOK := RunDiagnostics(cfgDir)
	if !repOK.CoreHTTPReach || !repOK.MTLSHandshakeOK {
		t.Fatalf("expected HTTPS + direct mTLS 1.3 diagnostics to succeed, got %+v", repOK)
	}

	// Replace ca.crt with a different CA -> HTTPS diagnostics MUST fail closed
	if err := os.WriteFile(filepath.Join(cfgDir, "ca.crt"), otherCA.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	repWrong := RunDiagnostics(cfgDir)
	if repWrong.CoreHTTPReach {
		t.Fatalf("expected HTTPS diagnostics to fail closed with wrong ca.crt, got %+v", repWrong)
	}

	// Replace ca.crt with a symlink -> HTTPS diagnostics MUST fail closed
	symlinkCA := filepath.Join(t.TempDir(), "diag-link-ca.crt")
	if err := os.Symlink(caFile, symlinkCA); err != nil {
		t.Fatal(err)
	}
	badLinkDir := t.TempDir()
	_ = writeConfigWithBackup(filepath.Join(badLinkDir, "config.json"), &IdentityConfig{
		NodeID:        "tls-diag-node",
		CoreHTTP:      srv.URL,
		CoreGateway:   "127.0.0.1:1",
		CertFile:      filepath.Join(cfgDir, "node.crt"),
		KeyFile:       filepath.Join(cfgDir, "node.key"),
		CACertFile:    symlinkCA,
		WorkspaceRoot: t.TempDir(),
	})
	repLink := RunDiagnostics(badLinkDir)
	if repLink.CoreHTTPReach || len(repLink.Errors) == 0 {
		t.Fatalf("expected HTTPS diagnostics to reject symlink ca.crt, got %+v", repLink)
	}
}

func TestBootstrapTLS_ClientAndURLValidation(t *testing.T) {
	ca := generateTestCA(t, "Edge CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/steal", http.StatusFound)
	}))
	defer redirSrv.Close()
	if _, err := BootstrapCSR(t.TempDir(), redirSrv.URL, "tok-redir", "n-redir", tunnelv1.Tier2WorkspaceJail, t.TempDir()); !errors.Is(err, ErrBootstrapRedirectBlocked) {
		t.Fatalf("expected ErrBootstrapRedirectBlocked, got %v", err)
	}
	statusSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_ = json.NewEncoder(w).Encode(tunnelv1.CSRBootstrapResponse{Success: true, NodeID: "n"})
	}))
	defer statusSrv.Close()
	if _, err := BootstrapCSR(t.TempDir(), statusSrv.URL, "tok-st", "n-st", tunnelv1.Tier2WorkspaceJail, t.TempDir()); err == nil {
		t.Fatal("expected unexpected HTTP status to fail closed")
	}
	if err := ValidateBootstrapTLSOptions(BootstrapTLSOptions{CAFile: "/nonexistent/ca.crt"}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CAFile error, got %v", err)
	}
	if _, _, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CAFile: "/nonexistent/ca.crt"}, 0); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CAFile error from newBootstrapHTTPClient, got %v", err)
	}
	if _, _, err := newBootstrapHTTPClient("http://127.0.0.1:8081", BootstrapTLSOptions{}, 0); err != nil {
		t.Fatalf("expected plain http client with default timeout to succeed, got %v", err)
	}
	if _, cleanup, err := newDiagnosticsHTTPClient("", 0); err != nil {
		t.Fatalf("expected diagnostics client with default timeout to succeed, got %v", err)
	} else {
		cleanup()
	}
	if _, err := postCSRBootstrap("ftp://127.0.0.1:1", []byte("{}"), BootstrapTLSOptions{}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected bad URL rejection, got %v", err)
	}
	if got := sanitizeBootstrapError("bad\nerr\t" + strings.Repeat("a", 300)); strings.ContainsAny(got, "\n\t") || len(got) > 256 {
		t.Fatalf("sanitizeBootstrapError did not strip/bound error: len=%d", len(got))
	}
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caFile, ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, cleanup, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CAFile: caFile}, 0); err != nil {
		t.Fatalf("expected CAFile client to build, got %v", err)
	} else {
		cleanup()
	}
	_ = os.WriteFile(caFile, []byte("not-pem"), 0o600)
	if _, _, err := newDiagnosticsHTTPClient(caFile, 0); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected diagnostics client to reject corrupt CA file, got %v", err)
	}
}

func TestRotateTargetCertificate_SecurityGuardsAndRollback(t *testing.T) {
	ca := generateTestCA(t, "Rot Guard CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	otherCA := generateTestCA(t, "Wrong Key CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	srvSess, _ := yamux.Server(c1, yamux.DefaultConfig())
	cliSess, _ := yamux.Client(c2, yamux.DefaultConfig())
	defer srvSess.Close()
	defer cliSess.Close()

	go func() {
		for idx := 0; idx < 7; idx++ {
			st, err := cliSess.AcceptStream()
			if err != nil {
				return
			}
			var hdr tunnelv1.StreamHeader
			_ = tunnelv1.ReadFrame(st, &hdr)
			var req tunnelv1.CertRenewRequest
			_ = tunnelv1.ReadFrame(st, &req)
			var certPEM []byte
			switch idx {
			case 0:
				certPEM = []byte("not-pem")
			case 1:
				certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("bad-der")})
			case 2:
				certPEM = otherCA.pem
			default:
				blk, _ := pem.Decode(req.CSRPEM)
				csr, _ := x509.ParseCertificateRequest(blk.Bytes)
				rDER, _ := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(int64(20 + idx)), Subject: csr.Subject, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}, ca.cert, csr.PublicKey, ca.priv)
				certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rDER})
			}
			_ = tunnelv1.WriteFrame(st, tunnelv1.CertRenewResponse{Success: true, CertPEM: certPEM, NotAfterUnix: time.Now().Add(time.Hour).Unix()})
			_ = st.Close()
		}
	}()

	dir := t.TempDir()
	keyPath, certPath := filepath.Join(dir, "node.key"), filepath.Join(dir, "node.crt")
	origKey := []byte("ORIG-KEY-BYTES")
	_ = os.WriteFile(keyPath, origKey, 0o600)
	_ = os.WriteFile(certPath, ca.pem, 0o600)
	symKey, symCert := filepath.Join(dir, "sym.key"), filepath.Join(dir, "sym.crt")
	_ = os.Symlink(keyPath, symKey)
	_ = os.Symlink(certPath, symCert)
	dirCert, dirKey := filepath.Join(dir, "cert-is-dir"), filepath.Join(dir, "key-is-dir")
	_ = os.Mkdir(dirCert, 0o700)
	_ = os.Mkdir(dirKey, 0o700)

	for _, tc := range []struct {
		name string
		tgt  CoreTarget
	}{
		{"invalid-pem", CoreTarget{NodeID: "n", KeyFile: keyPath, CertFile: certPath}},
		{"bad-der", CoreTarget{NodeID: "n", KeyFile: keyPath, CertFile: certPath}},
		{"mismatched-pubkey", CoreTarget{NodeID: "n", KeyFile: keyPath, CertFile: certPath}},
		{"symlink-key", CoreTarget{NodeID: "n", KeyFile: symKey, CertFile: certPath}},
		{"symlink-cert", CoreTarget{NodeID: "n", KeyFile: keyPath, CertFile: symCert}},
		{"key-dir-rename-fail", CoreTarget{NodeID: "n", KeyFile: dirKey, CertFile: certPath}},
		{"rollback-on-cert-dir", CoreTarget{NodeID: "n", KeyFile: keyPath, CertFile: dirCert}},
	} {
		if _, err := RotateTargetCertificate(srvSess, tc.tgt); err == nil {
			t.Fatalf("%s: expected error from RotateTargetCertificate", tc.name)
		}
	}
	if got, err := os.ReadFile(keyPath); err != nil || string(got) != string(origKey) {
		t.Fatalf("expected original key preserved after rollback, got %q err=%v", string(got), err)
	}
	if _, err := NewAgent(&IdentityConfig{}).buildTLSConfigForTarget(CoreTarget{KeyFile: keyPath, CertFile: certPath, CACertFile: symCert}); err == nil {
		t.Fatal("expected buildTLSConfigForTarget to reject symlink ca.crt")
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.der.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("bad")}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAgent(&IdentityConfig{}).buildTLSConfigForTarget(CoreTarget{KeyFile: keyPath, CertFile: certPath, CACertFile: filepath.Join(dir, "bad.der.crt")}); err == nil {
		t.Fatal("expected buildTLSConfigForTarget to reject corrupt ca.crt")
	}
}
