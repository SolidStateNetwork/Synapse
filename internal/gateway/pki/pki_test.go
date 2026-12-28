package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func createValidCSRPEM(t *testing.T, cn string) ([]byte, []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: cn},
		DNSNames: []string{cn, "localhost"},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	return csrPEM, csrDER
}

func TestCSRBootstrapFlow(t *testing.T) {
	dataDir := t.TempDir()
	auth, err := NewAuthority(dataDir)
	if err != nil {
		t.Fatalf("NewAuthority failed: %v", err)
	}

	tokEntry := auth.CreateJoinToken("proj-demo", tunnelv1.Tier2WorkspaceJail, 10*time.Minute)
	csrPEM, _ := createValidCSRPEM(t, "node-alpha")

	certPEM, tier, projID, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tokEntry.Token,
		NodeID:    "node-alpha",
		Hostname:  "alpha-host",
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatalf("SignNodeCSR failed: %v", err)
	}
	if len(certPEM) == 0 {
		t.Fatalf("expected non-empty signed client certificate")
	}
	if tier != tunnelv1.Tier2WorkspaceJail {
		t.Fatalf("expected Tier2WorkspaceJail, got %s", tier)
	}
	if projID != "proj-demo" {
		t.Fatalf("expected proj-demo, got %s", projID)
	}

	// Reusing the same one-time join token must fail
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tokEntry.Token,
		NodeID:    "node-replay",
		CSRPerm:   csrPEM,
	}); err == nil || !strings.Contains(err.Error(), "already been consumed") {
		t.Fatalf("expected replay of one-time join token to be rejected, got %v", err)
	}
}

func TestPKIAuthority_PersistenceReloadAndServerTLSConfig(t *testing.T) {
	dataDir := t.TempDir()
	auth1, err := NewAuthority(dataDir)
	if err != nil {
		t.Fatalf("first NewAuthority failed: %v", err)
	}

	// Reloading Authority from existing dataDir must preserve the Root CA
	auth2, err := NewAuthority(dataDir)
	if err != nil {
		t.Fatalf("reloaded NewAuthority failed: %v", err)
	}
	if !bytes.Equal(auth1.CACertPEM, auth2.CACertPEM) {
		t.Fatalf("expected Root CA PEM to persist across NewAuthority restarts")
	}

	tlsCfg := auth2.ServerTLSConfig()
	if tlsCfg == nil {
		t.Fatalf("expected non-nil ServerTLSConfig")
	}
	if tlsCfg.MinVersion != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3 minimum version, got %x", tlsCfg.MinVersion)
	}
	if tlsCfg.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatalf("expected RequireAndVerifyClientCert")
	}
	if len(tlsCfg.Certificates) != 1 || tlsCfg.ClientCAs == nil {
		t.Fatalf("expected server certificate and ClientCAs pool")
	}

	// Invalid dataDir where a file blocks directory creation must fail cleanly
	blockerFile := filepath.Join(t.TempDir(), "file-blocker")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuthority(blockerFile); err == nil {
		t.Fatalf("expected NewAuthority to fail when dataDir is a regular file")
	}
}

func TestPKIAuthority_EdgeCases_ExpiredTokenAndInvalidCSRs(t *testing.T) {
	auth, err := NewAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default TTL and Default Tier in CreateJoinToken + ListTokens verification
	defaultTok := auth.CreateJoinToken("proj-defaults", "", 0)
	if defaultTok.Tier != tunnelv1.Tier2WorkspaceJail {
		t.Fatalf("expected default Tier2WorkspaceJail, got %s", defaultTok.Tier)
	}
	if time.Until(defaultTok.ExpiresAt) < 25*time.Minute {
		t.Fatalf("expected default 30m TTL, got %v", time.Until(defaultTok.ExpiresAt))
	}
	if len(auth.ListTokens()) != 1 {
		t.Fatalf("expected ListTokens length 1, got %d", len(auth.ListTokens()))
	}

	csrPEM, csrDER := createValidCSRPEM(t, "node-edge")

	// 2. Unknown token
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: "syn_join_nonexistent",
		NodeID:    "node-edge",
		CSRPerm:   csrPEM,
	}); err == nil || !strings.Contains(err.Error(), "invalid or unknown join token") {
		t.Fatalf("expected unknown join token error, got %v", err)
	}

	// 3. Expired token
	expTok := auth.CreateJoinToken("proj-exp", tunnelv1.Tier3Supervised, time.Minute)
	expTok.ExpiresAt = time.Now().Add(-time.Second)
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: expTok.Token,
		NodeID:    "node-exp",
		CSRPerm:   csrPEM,
	}); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired token error, got %v", err)
	}

	// 4. Invalid PEM block, wrong PEM type, and trailing data must not consume the token
	tokBadPEM := auth.CreateJoinToken("proj-bad", tunnelv1.Tier2WorkspaceJail, time.Minute)
	for _, bad := range [][]byte{[]byte("not a valid PEM block"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: csrDER}), append(append([]byte{}, csrPEM...), []byte("trailing-junk")...)} {
		if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tokBadPEM.Token, NodeID: "node-bad-pem", CSRPerm: bad}); err == nil || !strings.Contains(err.Error(), "invalid CSR PEM") || tokBadPEM.Used {
			t.Fatalf("expected invalid CSR PEM error without consuming token, got err=%v used=%v", err, tokBadPEM.Used)
		}
	}
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tokBadPEM.Token, NodeID: "node-bad-pem-retry", CSRPerm: csrPEM}); err != nil {
		t.Fatalf("expected unburned tokBadPEM retry to succeed: %v", err)
	}
	// 5. Corrupted DER inside PEM block must not consume the token
	tokBadDER := auth.CreateJoinToken("proj-bad-der", tunnelv1.Tier2WorkspaceJail, time.Minute)
	corruptPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: []byte("corrupted-der-bytes")})
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tokBadDER.Token, NodeID: "node-bad-der", CSRPerm: corruptPEM}); err == nil || !strings.Contains(err.Error(), "parse CSR") || tokBadDER.Used {
		t.Fatalf("expected parse CSR error without consuming token, got err=%v used=%v", err, tokBadDER.Used)
	}
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tokBadDER.Token, NodeID: "node-bad-der-retry", CSRPerm: csrPEM}); err != nil {
		t.Fatalf("expected unburned tokBadDER retry to succeed: %v", err)
	}
	// 6. Tampered CSR signature must not consume the token
	tokTampered := auth.CreateJoinToken("proj-tampered", tunnelv1.Tier2WorkspaceJail, time.Minute)
	tamperedDER := append([]byte(nil), csrDER...)
	tamperedDER[len(tamperedDER)-2] ^= 0xFF
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tokTampered.Token, NodeID: "node-tampered", CSRPerm: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: tamperedDER})}); err == nil || tokTampered.Used {
		t.Fatalf("expected tampered CSR signature error without consuming token, got err=%v used=%v", err, tokTampered.Used)
	}
	if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tokTampered.Token, NodeID: "node-tampered-retry", CSRPerm: csrPEM}); err != nil {
		t.Fatalf("expected unburned tokTampered retry to succeed: %v", err)
	}

	// 7. Tier lock: mismatched explicit req.Tier fails closed with ErrTierMismatch without burning token or leaking tier on invalid tokens
	tokLock := auth.CreateJoinToken("proj-lock", tunnelv1.Tier2WorkspaceJail, time.Minute)
	for _, mismatchTier := range []tunnelv1.AutonomyTier{tunnelv1.Tier1Unleashed, tunnelv1.Tier3Supervised} {
		if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
			JoinToken: tokLock.Token, NodeID: "node-override", Tier: mismatchTier, CSRPerm: csrPEM,
		}); !errors.Is(err, ErrTierMismatch) {
			t.Fatalf("expected ErrTierMismatch for %s, got %v", mismatchTier, err)
		}
		if tokLock.Used {
			t.Fatalf("expected ErrTierMismatch not to consume join token")
		}
	}
	for _, nonActiveTok := range []string{"syn_join_nonexistent", expTok.Token, tokBadPEM.Token} {
		if _, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
			JoinToken: nonActiveTok, NodeID: "node-oracle", Tier: tunnelv1.Tier1Unleashed, CSRPerm: csrPEM,
		}); err == nil || errors.Is(err, ErrTierMismatch) {
			t.Fatalf("expected non-ErrTierMismatch error for non-active token %q, got %v", nonActiveTok, err)
		}
	}
	lockCertPEM, assignedTier, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tokLock.Token,
		NodeID:    "node-lock-ok",
		Tier:      tunnelv1.Tier2WorkspaceJail,
		CSRPerm:   csrPEM,
	})
	if err != nil || assignedTier != tunnelv1.Tier2WorkspaceJail || !tokLock.Used {
		t.Fatalf("expected matching explicit tier to succeed and consume token, got tier=%s used=%v err=%v", assignedTier, tokLock.Used, err)
	}
	lockBlk, _ := pem.Decode(lockCertPEM)
	lockCert, err := x509.ParseCertificate(lockBlk.Bytes)
	if err != nil {
		t.Fatalf("parse locked cert: %v", err)
	}
	if len(lockCert.Subject.OrganizationalUnit) != 1 || lockCert.Subject.OrganizationalUnit[0] != string(tunnelv1.Tier2WorkspaceJail) {
		t.Fatalf("expected certificate OU TIER_2_WORKSPACE_JAIL, got %+v", lockCert.Subject.OrganizationalUnit)
	}
}

func TestRenewClientCert(t *testing.T) {
	auth, err := NewAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	otherAuth, err := NewAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	tok := auth.CreateJoinToken("proj-renew", tunnelv1.Tier1Unleashed, time.Minute)
	csrPEM, csrDER := createValidCSRPEM(t, "node-renew-01")
	certPEM, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tok.Token,
		NodeID:    "node-renew-01",
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	existingCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Valid renewal preserves Subject and extends NotAfter
	newCSRPEM, _ := createValidCSRPEM(t, "node-renew-01")
	renewedPEM, notAfter, err := auth.RenewClientCert(existingCert, newCSRPEM)
	if err != nil || len(renewedPEM) == 0 || time.Until(notAfter) < 360*24*time.Hour {
		t.Fatalf("RenewClientCert failed: err=%v notAfter=%v", err, notAfter)
	}
	rBlock, _ := pem.Decode(renewedPEM)
	rCert, err := x509.ParseCertificate(rBlock.Bytes)
	if err != nil || rCert.Subject.CommonName != "node-renew-01" {
		t.Fatalf("unexpected renewed cert subject: %+v err=%v", rCert, err)
	}

	// 2. Nil cert
	if _, _, err := auth.RenewClientCert(nil, newCSRPEM); err == nil {
		t.Fatal("expected error for nil existingCert")
	}

	// 3. Untrusted CA signature
	if _, _, err := otherAuth.RenewClientCert(existingCert, newCSRPEM); err == nil {
		t.Fatal("expected error for cert signed by different CA")
	}

	// 4. Expired existing cert
	expiredCert := *existingCert
	expiredCert.NotAfter = time.Now().Add(-time.Hour)
	if _, _, err := auth.RenewClientCert(&expiredCert, newCSRPEM); err == nil {
		t.Fatal("expected error for expired existingCert")
	}

	// 5. Invalid CSR PEM, invalid DER, and tampered CSR signature
	if _, _, err := auth.RenewClientCert(existingCert, []byte("invalid-pem")); err == nil {
		t.Fatal("expected error for invalid CSR PEM")
	}
	badDER := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: []byte("bad")})
	if _, _, err := auth.RenewClientCert(existingCert, badDER); err == nil {
		t.Fatal("expected error for invalid CSR DER")
	}
	tamperedDER := append([]byte(nil), csrDER...)
	tamperedDER[len(tamperedDER)-2] ^= 0xFF
	tamperedPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: tamperedDER})
	if _, _, err := auth.RenewClientCert(existingCert, tamperedPEM); err == nil {
		t.Fatal("expected error for tampered CSR signature")
	}
}

func TestCRLRevocationAndPersistence(t *testing.T) {
	dataDir := t.TempDir()
	auth, err := NewAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := auth.RevokeCertSerial("", "", ""); err == nil {
		t.Fatal("expected error when both serial_hex and node_id are empty")
	}
	if !auth.IsCertRevoked(nil) {
		t.Fatal("expected nil cert to be treated as revoked")
	}

	tok := auth.CreateJoinToken("proj-crl", tunnelv1.Tier2WorkspaceJail, time.Minute)
	csrPEM, _ := createValidCSRPEM(t, "node-crl-01")
	certPEM, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tok.Token,
		NodeID:    "node-crl-01",
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	if auth.IsCertRevoked(cert) || auth.IsNodeRevoked("node-crl-01") {
		t.Fatal("expected newly issued cert not to be revoked")
	}

	serialHex := cert.SerialNumber.Text(16)
	entry, err := auth.RevokeCertSerial(serialHex, "node-crl-01", "")
	if err != nil || entry.Reason != "administrative_revocation" {
		t.Fatalf("RevokeCertSerial failed: err=%v entry=%+v", err, entry)
	}
	if _, err := auth.RevokeNode("node-crl-02", "decommissioned"); err != nil {
		t.Fatalf("RevokeNode failed: %v", err)
	}

	if !auth.IsCertRevoked(cert) || !auth.IsNodeRevoked("node-crl-01") || !auth.IsNodeRevoked("node-crl-02") {
		t.Fatal("expected cert and nodes to be marked revoked")
	}
	if len(auth.ListRevokedCerts()) < 2 {
		t.Fatalf("expected >= 2 CRL entries, got %d", len(auth.ListRevokedCerts()))
	}

	// Verify RenewClientCert rejects revoked cert
	if _, _, err := auth.RenewClientCert(cert, csrPEM); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("expected RenewClientCert to reject revoked cert, got %v", err)
	}

	// Verify ServerTLSConfig VerifyPeerCertificate rejects revoked cert
	tlsCfg := auth.ServerTLSConfig()
	if err := tlsCfg.VerifyPeerCertificate(nil, [][]*x509.Certificate{{cert}}); err == nil {
		t.Fatal("expected VerifyPeerCertificate to reject revoked cert")
	}

	// Reload Authority from disk and verify CRL.json persistence
	reloaded, err := NewAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.IsCertRevoked(cert) || !reloaded.IsNodeRevoked("node-crl-02") {
		t.Fatal("expected CRL entries to persist across Authority reload")
	}

	// Verify atomic 0600 regular files and zero leftover temp files
	for _, crlPath := range []string{filepath.Join(dataDir, "pki", "CRL.json"), filepath.Join(dataDir, "CRL.json")} {
		st, err := os.Lstat(crlPath)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 {
			t.Fatalf("expected regular 0600 CRL file %s, err=%v mode=%v", crlPath, err, st.Mode())
		}
		if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(crlPath), ".CRL.json.*.tmp")); len(matches) != 0 {
			t.Fatalf("unexpected leftover CRL temp files in %s: %v", filepath.Dir(crlPath), matches)
		}
	}

	// Replace root CRL.json with a symlink and verify refusal without truncating pki/CRL.json
	rootCRL := filepath.Join(dataDir, "CRL.json")
	if err := os.Remove(rootCRL); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dataDir, "symlink-target.json"), rootCRL); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RevokeNode("node-crl-03", "symlink-test"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal error, got %v", err)
	}
	rawPKICRL, err := os.ReadFile(filepath.Join(dataDir, "pki", "CRL.json"))
	if err != nil || strings.Contains(string(rawPKICRL), "node-crl-03") || !strings.Contains(string(rawPKICRL), "node-crl-02") {
		t.Fatalf("expected pki/CRL.json to remain untouched valid JSON, err=%v len=%d", err, len(rawPKICRL))
	}
	if matches, _ := filepath.Glob(filepath.Join(dataDir, ".CRL.json.*.tmp")); len(matches) != 0 {
		t.Fatalf("unexpected leftover temp files after symlink refusal: %v", matches)
	}

	// Verify CreateTemp and Rename failure paths clean up temp files cleanly
	if err := writeCRLAtomic0600(filepath.Join(dataDir, "missing-dir", "CRL.json"), []byte("{}")); err == nil {
		t.Fatal("expected error when CRL parent directory does not exist")
	}
	dirTarget := filepath.Join(dataDir, "crl-as-dir")
	if err := os.Mkdir(dirTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCRLAtomic0600(dirTarget, []byte("{}")); err == nil {
		t.Fatal("expected rename error when CRL target is a directory")
	}
	// Verify empty/corrupt pki/CRL.json cannot hide revocations in root CRL.json during loadCRL
	_ = os.Remove(rootCRL)
	_ = os.WriteFile(rootCRL, rawPKICRL, 0o600)
	_ = os.WriteFile(filepath.Join(dataDir, "pki", "CRL.json"), []byte(`{"entries":[]}`), 0o600)
	if fallbackAuth, err := NewAuthority(dataDir); err != nil || !fallbackAuth.IsNodeRevoked("node-crl-02") {
		t.Fatalf("expected loadCRL merge from valid root CRL.json, err=%v", err)
	}
	if err := checkCRLTargetRegular(dirTarget); err == nil || !strings.Contains(err.Error(), "non-regular") {
		t.Fatalf("expected non-regular error for directory CRL target, got %v", err)
	}
}

func TestValidateCSRAndKeyStrength(t *testing.T) {
	makeCSR := func(pub any, priv any) []byte {
		der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "k"}}, priv)
		if err != nil {
			t.Fatal(err)
		}
		_ = pub
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	}
	p224, _ := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	if _, err := validateCSRAndKey(makeCSR(p224.Public(), p224)); err == nil {
		t.Fatal("expected P-224 ECDSA CSR rejection")
	}
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := validateCSRAndKey(makeCSR(edPub, edPriv)); err != nil {
		t.Fatalf("expected Ed25519 CSR accepted, got %v", err)
	}
	rsa1024, _ := rsa.GenerateKey(rand.Reader, 1024)
	if _, err := validateCSRAndKey(makeCSR(rsa1024.Public(), rsa1024)); err == nil {
		t.Fatal("expected 1024-bit RSA CSR rejection")
	}
	rsa2048, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := validateCSRAndKey(makeCSR(rsa2048.Public(), rsa2048)); err != nil {
		t.Fatalf("expected 2048-bit RSA CSR accepted, got %v", err)
	}
	// Concurrent SignNodeCSR with same active token must succeed for exactly one caller
	auth, err := NewAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tok := auth.CreateJoinToken("proj-race", tunnelv1.Tier2WorkspaceJail, time.Minute)
	csrA, _ := createValidCSRPEM(t, "race-a")
	csrB, _ := createValidCSRPEM(t, "race-b")
	ch := make(chan error, 2)
	go func() {
		_, _, _, e := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tok.Token, NodeID: "race-a", CSRPerm: csrA})
		ch <- e
	}()
	go func() {
		_, _, _, e := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{JoinToken: tok.Token, NodeID: "race-b", CSRPerm: csrB})
		ch <- e
	}()
	e1, e2 := <-ch, <-ch
	if (e1 == nil) == (e2 == nil) {
		t.Fatalf("expected exactly one concurrent SignNodeCSR to succeed, got e1=%v e2=%v", e1, e2)
	}
}
