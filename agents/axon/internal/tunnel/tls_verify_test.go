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
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "synapse-core-http"},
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

func startTLSBootstrapServer(t *testing.T, ca testCoreCA, srvCert tls.Certificate, returnCAPEM []byte, tunnelPort int, nodeOnline *atomic.Bool, hitCount *atomic.Int32) *httptest.Server {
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
			online := nodeOnline != nil && nodeOnline.Load()
			_ = json.NewEncoder(w).Encode(map[string]any{"nodes": []map[string]any{{"node_id": "tls-diag-node", "online": online}}})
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

func TestParseCASHA256AndReadRegularCAFile(t *testing.T) {
	ca := generateTestCA(t, "Unit CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	pin, err := ParseCASHA256("  " + strings.ToUpper(ca.sha256) + "\n")
	if err != nil || pin != ca.pin {
		t.Fatalf("ParseCASHA256 uppercase failed: err=%v", err)
	}
	for _, bad := range []string{"", "abcd", strings.Repeat("z", 64), strings.Repeat("a", 63)} {
		if _, err := ParseCASHA256(bad); !errors.Is(err, ErrInvalidBootstrapTLS) {
			t.Fatalf("expected ErrInvalidBootstrapTLS for %q, got %v", bad, err)
		}
	}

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
	for _, badURL := range []string{"", "https://bad\nurl", "ftp://127.0.0.1:8081", "https://user:pass@127.0.0.1:8443", "https://127.0.0.1:8443#frag"} {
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
	srv := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, nil, &hits)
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

func TestBootstrapCSRWithTLS_CAPinningAndTamperedPayload(t *testing.T) {
	ca := generateTestCA(t, "Pinned CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	otherCA := generateTestCA(t, "Evil Other CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	srvCert := generateServerTLSCert(t, ca, []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost"}, true)

	// 1. Valid pin with [leaf, rootCA] chain succeeds
	srvOK := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, nil, nil)
	okDir := t.TempDir()
	if _, err := BootstrapCSRWithTLS(okDir, srvOK.URL, "tok-pin-ok", "n-pin-ok", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: strings.ToUpper(ca.sha256)}); err != nil {
		t.Fatalf("expected valid --ca-sha256 bootstrap to succeed: %v", err)
	}
	if _, _, err := AddSecondaryCoreWithTLS(okDir, "sec-pin", srvOK.URL, "tok-pin-2", "n-pin-sec", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "127.0.0.1:9443", BootstrapTLSOptions{CASHA256: ca.sha256}); err != nil {
		t.Fatalf("expected AddSecondaryCoreWithTLS to succeed: %v", err)
	}

	// 2. Wrong pin rejected before HTTP handler runs
	var wrongHits atomic.Int32
	srvWrong := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, nil, &wrongHits)
	wrongDir := filepath.Join(t.TempDir(), "wrong")
	if _, err := BootstrapCSRWithTLS(wrongDir, srvWrong.URL, "tok-wrong", "n-wrong", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: otherCA.sha256}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch for wrong pin, got %v", err)
	}
	if wrongHits.Load() != 0 {
		t.Fatalf("expected zero HTTP requests when pin mismatches, got %d", wrongHits.Load())
	}
	assertDirEmptyOrMissing(t, wrongDir)

	// 3. Valid pin on outer TLS with tampered or poisoned CACertPEM rejected with zero files written
	poisonedBundle := append(append([]byte{}, ca.pem...), otherCA.pem...)
	for name, badCAPEM := range map[string][]byte{
		"other-ca":       otherCA.pem,
		"poisoned-extra": poisonedBundle,
		"corrupt-pem":    []byte("corrupt"),
		"expired-ca":     generateTestCA(t, "Expired", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)).pem,
	} {
		t.Run(name, func(t *testing.T) {
			srvBad := startTLSBootstrapServer(t, ca, srvCert, badCAPEM, 8443, nil, nil)
			badDir := filepath.Join(t.TempDir(), name)
			if _, err := BootstrapCSRWithTLS(badDir, srvBad.URL, "tok-bad-ca", "n-bad", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: ca.sha256}); !errors.Is(err, ErrCAPinMismatch) {
				t.Fatalf("expected ErrCAPinMismatch for %s, got %v", name, err)
			}
			assertDirEmptyOrMissing(t, badDir)
		})
	}
}

func TestBootstrapCSRWithTLS_SelfSignedLeafExpiredAndRedirect(t *testing.T) {
	// 1. Single self-signed server cert matching --ca-sha256 succeeds
	leafPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(7),
		Subject:               pkix.Name{CommonName: "self-signed-core"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, leafTmpl, &leafPriv.PublicKey, leafPriv)
	if err != nil {
		t.Fatal(err)
	}
	leafCert, _ := x509.ParseCertificate(leafDER)
	leafSum := sha256.Sum256(leafCert.Raw)
	leafPinHex := hex.EncodeToString(leafSum[:])
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	leafKeyDER, _ := x509.MarshalECPrivateKey(leafPriv)
	leafTLSCert, _ := tls.X509KeyPair(leafPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER}))
	selfCA := testCoreCA{priv: leafPriv, cert: leafCert, pem: leafPEM, sha256: leafPinHex, pin: leafSum}

	srvSelf := startTLSBootstrapServer(t, selfCA, leafTLSCert, leafPEM, 8443, nil, nil)
	if _, err := BootstrapCSRWithTLS(t.TempDir(), srvSelf.URL, "tok-ss", "n-ss", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: leafPinHex}); err != nil {
		t.Fatalf("expected single self-signed cert pin bootstrap to succeed: %v", err)
	}

	// 2. Expired pinned self-signed CA fails closed
	expiredCA := generateTestCA(t, "Expired CA", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Minute))
	expCert := generateServerTLSCert(t, expiredCA, []net.IP{net.ParseIP("127.0.0.1")}, nil, true)
	srvExp := startTLSBootstrapServer(t, expiredCA, expCert, expiredCA.pem, 8443, nil, nil)
	if _, err := BootstrapCSRWithTLS(t.TempDir(), srvExp.URL, "tok-exp", "n-exp", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: expiredCA.sha256}); err == nil {
		t.Fatal("expected expired pinned CA to fail closed")
	}

	// 3. Wrong SAN on leaf signed by pinned CA fails closed
	validCA := generateTestCA(t, "Valid CA Wrong SAN", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	wrongSANCert := generateServerTLSCert(t, validCA, nil, []string{"wrong.example.invalid"}, true)
	srvWrongSAN := startTLSBootstrapServer(t, validCA, wrongSANCert, validCA.pem, 8443, nil, nil)
	if _, err := BootstrapCSRWithTLS(t.TempDir(), srvWrongSAN.URL, "tok-san", "n-san", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: validCA.sha256}); err == nil {
		t.Fatal("expected wrong SAN certificate to fail closed")
	}

	// 4. Redirects are blocked even on HTTP
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/steal", http.StatusFound)
	}))
	defer redirSrv.Close()
	if _, err := BootstrapCSR(t.TempDir(), redirSrv.URL, "tok-redir", "n-redir", tunnelv1.Tier2WorkspaceJail, t.TempDir()); !errors.Is(err, ErrBootstrapRedirectBlocked) {
		t.Fatalf("expected ErrBootstrapRedirectBlocked, got %v", err)
	}

	// 5. Non-200 HTTP status with success:true rejected
	statusSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_ = json.NewEncoder(w).Encode(tunnelv1.CSRBootstrapResponse{Success: true, NodeID: "n"})
	}))
	defer statusSrv.Close()
	if _, err := BootstrapCSR(t.TempDir(), statusSrv.URL, "tok-st", "n-st", tunnelv1.Tier2WorkspaceJail, t.TempDir()); err == nil {
		t.Fatal("expected unexpected HTTP status to fail closed")
	}

	// 6. makePinnedVerifyPeerCertificate rejects empty or non-matching chains
	vp := makePinnedVerifyPeerCertificate(validCA.pin, time.Now)
	if err := vp(nil, nil); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on empty verifyPeer input, got %v", err)
	}
	if err := vp([][]byte{leafCert.Raw}, [][]*x509.Certificate{{leafCert}}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on non-matching verifyPeer chain, got %v", err)
	}
	if _, err := extractVerifiedPinnedCert(nil, validCA.pin, time.Now()); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on empty unverified chain, got %v", err)
	}
	nonSelfCert := &x509.Certificate{}
	nonSelfDER, _ := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(9),
		Subject:      pkix.Name{CommonName: "child"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}, validCA.cert, &leafPriv.PublicKey, validCA.priv)
	nonSelfCert, _ = x509.ParseCertificate(nonSelfDER)
	if _, err := extractVerifiedPinnedCert([]*x509.Certificate{nonSelfCert}, sha256.Sum256(nonSelfCert.Raw), time.Now()); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on non-self-issued pinned cert, got %v", err)
	}
}

func TestRunDiagnostics_HTTPSPerTargetCAPoolAndFailures(t *testing.T) {
	ca := generateTestCA(t, "Diag Core CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	otherCA := generateTestCA(t, "Other Untrusted CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	srvCert := generateServerTLSCert(t, ca, []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost"}, true)
	var online atomic.Bool
	online.Store(true)
	srv := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, &online, nil)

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
		t.Fatalf("expected HTTPS diagnostics to succeed with target ca.crt, got %+v", repOK)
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

func TestBootstrapTLS_EdgeCasesAndValidation(t *testing.T) {
	now := time.Now()
	ca := generateTestCA(t, "Edge CA", now.Add(-time.Hour), now.Add(time.Hour))
	otherCA := generateTestCA(t, "Edge Other CA", now.Add(-time.Hour), now.Add(time.Hour))
	expiredCA := generateTestCA(t, "Edge Expired CA", now.Add(-2*time.Hour), now.Add(-time.Minute))

	if err := ValidateBootstrapTLSOptions(BootstrapTLSOptions{CAFile: "/nonexistent/ca.crt"}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CAFile error, got %v", err)
	}
	if err := ValidateBootstrapTLSOptions(BootstrapTLSOptions{CASHA256: "short"}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CASHA256 error, got %v", err)
	}
	if _, _, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CAFile: "/nonexistent/ca.crt"}, 0); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CAFile error from newBootstrapHTTPClient, got %v", err)
	}
	if _, _, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CASHA256: "short"}, 0); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CASHA256 error from newBootstrapHTTPClient, got %v", err)
	}
	if _, _, err := newBootstrapHTTPClient("http://127.0.0.1:8081", BootstrapTLSOptions{}, 0); err != nil {
		t.Fatalf("expected plain http client with default timeout to succeed, got %v", err)
	}
	if _, cleanup, err := newDiagnosticsHTTPClient("", 0); err != nil {
		t.Fatalf("expected diagnostics client with default timeout to succeed, got %v", err)
	} else {
		cleanup()
	}
	if _, err := BootstrapCSRWithTLS(filepath.Join(t.TempDir(), "nope"), "https://127.0.0.1:8443", "tok", "n1", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: "bad"}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected BootstrapCSRWithTLS to reject invalid pin, got %v", err)
	}

	// Expired cert matching pin & broken parent-child signature in VerifyPeerCertificate must fail closed
	if err := makePinnedVerifyPeerCertificate(expiredCA.pin, time.Now)([][]byte{expiredCA.cert.Raw}, [][]*x509.Certificate{{expiredCA.cert}}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected expired matching chain to fail verifyPeer, got %v", err)
	}
	if err := makePinnedVerifyPeerCertificate(ca.pin, time.Now)([][]byte{otherCA.cert.Raw, ca.cert.Raw}, [][]*x509.Certificate{{otherCA.cert, ca.cert}}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected broken signature chain to fail verifyPeer, got %v", err)
	}
	var bigBundle []byte
	for i := 0; i < maxBootstrapChainCerts+1; i++ {
		bigBundle = append(bigBundle, ca.pem...)
	}
	if err := VerifyCACertPEMPin(bigBundle, ca.pin, now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected oversized CA bundle to fail closed, got %v", err)
	}
	if _, err := postCSRBootstrap("ftp://127.0.0.1:1", []byte("{}"), BootstrapTLSOptions{}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected bad URL rejection, got %v", err)
	}
	if _, err := postCSRBootstrap("https://127.0.0.1:1", []byte("{}"), BootstrapTLSOptions{CASHA256: ca.sha256}); err == nil {
		t.Fatal("expected unreachable pinned HTTPS endpoint to fail")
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
	if _, _, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CAFile: caFile, CASHA256: otherCA.sha256}, 0); err != nil {
		t.Fatalf("expected CAFile+CASHA256 client to build, got %v", err)
	}
	// M3: combining --ca-file (otherCA) with --ca-sha256 (ca) must fail closed on dial (AND semantics)
	srvCert := generateServerTLSCert(t, ca, []net.IP{net.ParseIP("127.0.0.1")}, nil, true)
	srvM3 := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, nil, nil)
	otherCAFile := filepath.Join(t.TempDir(), "other-ca.crt")
	_ = os.WriteFile(otherCAFile, otherCA.pem, 0o600)
	if _, err := BootstrapCSRWithTLS(filepath.Join(t.TempDir(), "m3"), srvM3.URL, "tok-m3", "n-m3", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CAFile: otherCAFile, CASHA256: ca.sha256}); err == nil {
		t.Fatal("expected mismatched --ca-file + --ca-sha256 to fail closed on dial")
	}
	if _, err := validateBootstrapURL("https://127.0.0.1:8443?x=1", BootstrapTLSOptions{}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected RawQuery rejection, got %v", err)
	}
	if got := sanitizeBootstrapError("bad\nerr\t" + strings.Repeat("a", 300)); strings.ContainsAny(got, "\n\t") || len(got) > 256 {
		t.Fatalf("sanitizeBootstrapError did not strip/bound error: len=%d", len(got))
	}
	_ = os.WriteFile(caFile, []byte("not-pem"), 0o600)
	if _, _, err := newDiagnosticsHTTPClient(caFile, 0); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected diagnostics client to reject corrupt CA file, got %v", err)
	}
}
