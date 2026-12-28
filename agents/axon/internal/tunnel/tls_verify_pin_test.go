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
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func generateSelfSignedCert(t *testing.T, cn string, bcValid, isCA bool, ips []net.IP) (testCoreCA, tls.Certificate) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyUsage := x509.KeyUsageDigitalSignature
	if isCA {
		keyUsage |= x509.KeyUsageCertSign
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(7),
		Subject:               pkix.Name{CommonName: cn},
		IPAddresses:           ips,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              keyUsage,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: bcValid,
		IsCA:                  isCA,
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
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	tlsCert, err := tls.X509KeyPair(pemBytes, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	return testCoreCA{priv: priv, cert: cert, pem: pemBytes, sha256: hex.EncodeToString(sum[:]), pin: sum}, tlsCert
}

func TestParseCASHA256(t *testing.T) {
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
}

func TestVerifyCACertPEMPin_RejectsSingleCertLeafAndNonCA(t *testing.T) {
	now := time.Now()
	validCA := generateTestCA(t, "Valid Root CA", now.Add(-time.Hour), now.Add(time.Hour))
	if err := VerifyCACertPEMPin(validCA.pem, validCA.pin, now); err != nil {
		t.Fatalf("expected valid single CA cert to pass, got %v", err)
	}

	leafSelf, leafTLSCert := generateSelfSignedCert(t, "leaf-non-ca", true, false, []net.IP{net.ParseIP("127.0.0.1")})
	noBCLeaf, _ := generateSelfSignedCert(t, "leaf-no-bc", false, false, nil)
	noBCCAFlag, _ := generateSelfSignedCert(t, "ca-no-bc", false, true, nil)
	for _, tc := range []struct {
		name string
		cert testCoreCA
	}{
		{"single-cert-bc-true-isCA-false", leafSelf},
		{"single-cert-bc-false-isCA-false", noBCLeaf},
		{"single-cert-bc-false-isCA-true", noBCCAFlag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := VerifyCACertPEMPin(tc.cert.pem, tc.cert.pin, now); !errors.Is(err, ErrCAPinMismatch) {
				t.Fatalf("expected ErrCAPinMismatch for %s, got %v", tc.name, err)
			}
		})
	}

	// Multi-cert bundle containing valid pinned CA plus signed non-CA leaf must fail closed
	signedLeafPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	signedLeafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(15), Subject: pkix.Name{CommonName: "signed-leaf"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: false,
	}, validCA.cert, &signedLeafPriv.PublicKey, validCA.priv)
	if err != nil {
		t.Fatal(err)
	}
	multiWithLeaf := append(append([]byte{}, validCA.pem...), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signedLeafDER})...)
	if err := VerifyCACertPEMPin(multiWithLeaf, validCA.pin, now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch for multi-cert bundle containing leaf cert, got %v", err)
	}
	// CA with BasicConstraintsValid+IsCA but KeyUsage lacking KeyUsageCertSign must fail closed
	noCertSignPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	noCertSignTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(16), Subject: pkix.Name{CommonName: "no-cert-sign"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: true,
	}
	noCertSignDER, _ := x509.CreateCertificate(rand.Reader, noCertSignTmpl, noCertSignTmpl, &noCertSignPriv.PublicKey, noCertSignPriv)
	noCertSignPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: noCertSignDER})
	if err := VerifyCACertPEMPin(noCertSignPEM, sha256.Sum256(noCertSignDER), now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch for IsCA cert lacking KeyUsageCertSign, got %v", err)
	}
	// Expired cert in extractVerifiedPinnedCert must return ErrCAPinMismatch consistently
	expCA := generateTestCA(t, "Exp Extract", now.Add(-2*time.Hour), now.Add(-time.Minute))
	if _, err := extractVerifiedPinnedCert([]*x509.Certificate{expCA.cert}, expCA.pin, now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on expired pinned cert, got %v", err)
	}
	// Non-CA self-signed cert in extractVerifiedPinnedCert must return ErrCAPinMismatch
	if _, err := extractVerifiedPinnedCert([]*x509.Certificate{leafSelf.cert}, leafSelf.pin, now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on non-CA pinned cert, got %v", err)
	}
	// Tampered self-signature on CA cert must fail closed in both helpers
	tamperedCADER := append([]byte(nil), validCA.cert.Raw...)
	tamperedCADER[len(tamperedCADER)-2] ^= 0xFF
	if badSigCA, pErr := x509.ParseCertificate(tamperedCADER); pErr == nil {
		badSigPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tamperedCADER})
		if err := VerifyCACertPEMPin(badSigPEM, sha256.Sum256(badSigCA.Raw), now); !errors.Is(err, ErrCAPinMismatch) {
			t.Fatalf("expected ErrCAPinMismatch on tampered CA self-sig in VerifyCACertPEMPin, got %v", err)
		}
		if _, err := extractVerifiedPinnedCert([]*x509.Certificate{badSigCA}, sha256.Sum256(badSigCA.Raw), now); !errors.Is(err, ErrCAPinMismatch) {
			t.Fatalf("expected ErrCAPinMismatch on tampered CA self-sig in extractVerifiedPinnedCert, got %v", err)
		}
	}

	// End-to-end BootstrapCSRWithTLS with non-CA self-signed cert matching --ca-sha256 must fail closed during TLS handshake with zero HTTP requests
	var leafHits atomic.Int32
	srvLeaf := startTLSBootstrapServer(t, leafSelf, leafTLSCert, leafSelf.pem, 8443, &leafHits)
	cfgDir := filepath.Join(t.TempDir(), "leaf-rejected")
	if _, err := BootstrapCSRWithTLS(cfgDir, srvLeaf.URL, "tok-leaf", "n-leaf", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: leafSelf.sha256}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected BootstrapCSRWithTLS to reject non-CA cert with ErrCAPinMismatch, got %v", err)
	}
	if leafHits.Load() != 0 {
		t.Fatalf("expected zero HTTP requests to non-CA leaf server, got %d", leafHits.Load())
	}
	assertDirEmptyOrMissing(t, cfgDir)
}

func TestBootstrapCSRWithTLS_CAPinningAndTamperedPayload(t *testing.T) {
	ca := generateTestCA(t, "Pinned CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	otherCA := generateTestCA(t, "Evil Other CA", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	srvCert := generateServerTLSCert(t, ca, []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost"}, true)

	srvOK := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, nil)
	okDir := t.TempDir()
	if _, err := BootstrapCSRWithTLS(okDir, srvOK.URL, "tok-pin-ok", "n-pin-ok", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: strings.ToUpper(ca.sha256)}); err != nil {
		t.Fatalf("expected valid --ca-sha256 bootstrap to succeed: %v", err)
	}
	if _, _, err := AddSecondaryCoreWithTLS(okDir, "sec-pin", srvOK.URL, "tok-pin-2", "n-pin-sec", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "127.0.0.1:9443", BootstrapTLSOptions{CASHA256: ca.sha256}); err != nil {
		t.Fatalf("expected AddSecondaryCoreWithTLS to succeed: %v", err)
	}

	var wrongHits atomic.Int32
	srvWrong := startTLSBootstrapServer(t, ca, srvCert, ca.pem, 8443, &wrongHits)
	wrongDir := filepath.Join(t.TempDir(), "wrong")
	if _, err := BootstrapCSRWithTLS(wrongDir, srvWrong.URL, "tok-wrong", "n-wrong", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: otherCA.sha256}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch for wrong pin, got %v", err)
	}
	if wrongHits.Load() != 0 {
		t.Fatalf("expected zero HTTP requests when pin mismatches, got %d", wrongHits.Load())
	}
	assertDirEmptyOrMissing(t, wrongDir)

	poisonedBundle := append(append([]byte{}, ca.pem...), otherCA.pem...)
	for name, badCAPEM := range map[string][]byte{
		"other-ca":       otherCA.pem,
		"poisoned-extra": poisonedBundle,
		"corrupt-pem":    []byte("corrupt"),
		"expired-ca":     generateTestCA(t, "Expired", time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)).pem,
	} {
		t.Run(name, func(t *testing.T) {
			srvBad := startTLSBootstrapServer(t, ca, srvCert, badCAPEM, 8443, nil)
			badDir := filepath.Join(t.TempDir(), name)
			if _, err := BootstrapCSRWithTLS(badDir, srvBad.URL, "tok-bad-ca", "n-bad", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: ca.sha256}); !errors.Is(err, ErrCAPinMismatch) {
				t.Fatalf("expected ErrCAPinMismatch for %s, got %v", name, err)
			}
			assertDirEmptyOrMissing(t, badDir)
		})
	}
}

func TestBootstrapCSRWithTLS_SelfSignedCAExpiredSANAndAndSemantics(t *testing.T) {
	now := time.Now()
	selfCA, leafTLSCert := generateSelfSignedCert(t, "self-signed-core-ca", true, true, []net.IP{net.ParseIP("127.0.0.1")})
	srvSelf := startTLSBootstrapServer(t, selfCA, leafTLSCert, selfCA.pem, 8443, nil)
	if _, err := BootstrapCSRWithTLS(t.TempDir(), srvSelf.URL, "tok-ss", "n-ss", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: selfCA.sha256}); err != nil {
		t.Fatalf("expected single self-signed CA pin bootstrap to succeed: %v", err)
	}

	expiredCA := generateTestCA(t, "Expired CA", now.Add(-2*time.Hour), now.Add(-time.Minute))
	expCert := generateServerTLSCert(t, expiredCA, []net.IP{net.ParseIP("127.0.0.1")}, nil, true)
	srvExp := startTLSBootstrapServer(t, expiredCA, expCert, expiredCA.pem, 8443, nil)
	if _, err := BootstrapCSRWithTLS(t.TempDir(), srvExp.URL, "tok-exp", "n-exp", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: expiredCA.sha256}); err == nil {
		t.Fatal("expected expired pinned CA to fail closed")
	}

	validCA := generateTestCA(t, "Valid CA Wrong SAN", now.Add(-time.Hour), now.Add(time.Hour))
	otherCA := generateTestCA(t, "Edge Other CA", now.Add(-time.Hour), now.Add(time.Hour))
	wrongSANCert := generateServerTLSCert(t, validCA, nil, []string{"wrong.example.invalid"}, true)
	srvWrongSAN := startTLSBootstrapServer(t, validCA, wrongSANCert, validCA.pem, 8443, nil)
	if _, err := BootstrapCSRWithTLS(t.TempDir(), srvWrongSAN.URL, "tok-san", "n-san", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: validCA.sha256}); err == nil {
		t.Fatal("expected wrong SAN certificate to fail closed")
	}

	// VerifyPeerCertificate and extractVerifiedPinnedCert edge rejections
	vp := makePinnedVerifyPeerCertificate(validCA.pin, time.Now)
	if err := vp(nil, nil); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on empty verifyPeer input, got %v", err)
	}
	if err := vp([][]byte{selfCA.cert.Raw}, [][]*x509.Certificate{{selfCA.cert}}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on non-matching verifyPeer chain, got %v", err)
	}
	if err := makePinnedVerifyPeerCertificate(expiredCA.pin, time.Now)([][]byte{expiredCA.cert.Raw}, [][]*x509.Certificate{{expiredCA.cert}}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected expired matching chain to fail verifyPeer, got %v", err)
	}
	if err := makePinnedVerifyPeerCertificate(validCA.pin, time.Now)([][]byte{otherCA.cert.Raw, validCA.cert.Raw}, [][]*x509.Certificate{{otherCA.cert, validCA.cert}}); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected broken signature chain to fail verifyPeer, got %v", err)
	}
	if _, err := extractVerifiedPinnedCert(nil, validCA.pin, now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on empty unverified chain, got %v", err)
	}
	nonSelfDER, _ := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "child"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
	}, validCA.cert, &selfCA.priv.PublicKey, validCA.priv)
	nonSelfCert, _ := x509.ParseCertificate(nonSelfDER)
	if _, err := extractVerifiedPinnedCert([]*x509.Certificate{nonSelfCert}, sha256.Sum256(nonSelfCert.Raw), now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected ErrCAPinMismatch on non-self-issued pinned cert, got %v", err)
	}

	var bigBundle []byte
	for i := 0; i < maxBootstrapChainCerts+1; i++ {
		bigBundle = append(bigBundle, validCA.pem...)
	}
	if err := VerifyCACertPEMPin(bigBundle, validCA.pin, now); !errors.Is(err, ErrCAPinMismatch) {
		t.Fatalf("expected oversized CA bundle to fail closed, got %v", err)
	}
	if err := ValidateBootstrapTLSOptions(BootstrapTLSOptions{CASHA256: "short"}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CASHA256 error, got %v", err)
	}
	if _, _, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CASHA256: "short"}, 0); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected invalid CASHA256 error from newBootstrapHTTPClient, got %v", err)
	}
	if _, err := BootstrapCSRWithTLS(filepath.Join(t.TempDir(), "nope"), "https://127.0.0.1:8443", "tok", "n1", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CASHA256: "bad"}); !errors.Is(err, ErrInvalidBootstrapTLS) {
		t.Fatalf("expected BootstrapCSRWithTLS to reject invalid pin, got %v", err)
	}
	if _, err := postCSRBootstrap("https://127.0.0.1:1", []byte("{}"), BootstrapTLSOptions{CASHA256: validCA.sha256}); err == nil {
		t.Fatal("expected unreachable pinned HTTPS endpoint to fail")
	}

	// Strict intersection AND semantics: --ca-file (otherCA) + --ca-sha256 (validCA) must fail closed on dial
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	otherCAFile := filepath.Join(t.TempDir(), "other-ca.crt")
	_ = os.WriteFile(caFile, validCA.pem, 0o600)
	_ = os.WriteFile(otherCAFile, otherCA.pem, 0o600)
	if _, _, err := newBootstrapHTTPClient("https://127.0.0.1:8443", BootstrapTLSOptions{CAFile: caFile, CASHA256: otherCA.sha256}, 0); err != nil {
		t.Fatalf("expected CAFile+CASHA256 client to build, got %v", err)
	}
	srvCert := generateServerTLSCert(t, validCA, []net.IP{net.ParseIP("127.0.0.1")}, nil, true)
	srvM3 := startTLSBootstrapServer(t, validCA, srvCert, validCA.pem, 8443, nil)
	if _, err := BootstrapCSRWithTLS(filepath.Join(t.TempDir(), "m3"), srvM3.URL, "tok-m3", "n-m3", tunnelv1.Tier2WorkspaceJail, t.TempDir(), "", true, BootstrapTLSOptions{CAFile: otherCAFile, CASHA256: validCA.sha256}); err == nil {
		t.Fatal("expected mismatched --ca-file + --ca-sha256 to fail closed on dial")
	}
}
