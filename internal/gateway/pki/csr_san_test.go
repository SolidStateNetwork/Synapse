package pki

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func buildCSRPEMWithSANs(t *testing.T, cn string, dnsNames []string, signer crypto.Signer) []byte {
	t.Helper()
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: cn},
		DNSNames: dnsNames,
	}, signer)
	if err != nil {
		t.Fatalf("CreateCertificateRequest failed: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
}

func newP256Key(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(P-256) failed: %v", err)
	}
	return key
}

func issueExistingClientCert(t *testing.T, auth *Authority, nodeID string) *x509.Certificate {
	t.Helper()
	tok := auth.CreateJoinToken("proj-san", tunnelv1.Tier2WorkspaceJail, 10*time.Minute)
	csrPEM := buildCSRPEMWithSANs(t, nodeID, []string{nodeID, "localhost"}, newP256Key(t))
	certPEM, _, _, err := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tok.Token,
		NodeID:    nodeID,
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatalf("issueExistingClientCert SignNodeCSR failed: %v", err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("failed to decode issued client cert PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("ParseCertificate failed: %v", err)
	}
	return cert
}

func TestClientCSRSANValidation_SignAndRenew(t *testing.T) {
	max253DNS := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(max253DNS) != 253 {
		t.Fatalf("expected max253DNS length 253, got %d", len(max253DNS))
	}
	eightValidSANs := []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8"}
	nineSANs := append(append([]string(nil), eightValidSANs...), "n9")

	tests := []struct {
		name     string
		dnsNames []string
		wantErr  bool
	}{
		{name: "empty dns names", dnsNames: nil, wantErr: false},
		{name: "node and localhost", dnsNames: []string{"node-alpha", "localhost"}, wantErr: false},
		{name: "uppercase and underscore OS hostnames", dnsNames: []string{"PROD_NODE_01", "axon_muscle_1.local", "host.example.org."}, wantErr: false},
		{name: "exact max 8 SANs", dnsNames: eightValidSANs, wantErr: false},
		{name: "exact max 253-byte DNS name", dnsNames: []string{max253DNS}, wantErr: false},
		{name: "too many SANs (9)", dnsNames: nineSANs, wantErr: true},
		{name: "empty SAN entry", dnsNames: []string{""}, wantErr: true},
		{name: "space inside SAN", dnsNames: []string{"node 1"}, wantErr: true},
		{name: "leading space SAN", dnsNames: []string{" node"}, wantErr: true},
		{name: "tab inside SAN", dnsNames: []string{"node\t1"}, wantErr: true},
		{name: "bell control char SAN", dnsNames: []string{"node\x07bad"}, wantErr: true},
		{name: "nul control char SAN", dnsNames: []string{"node\x00bad"}, wantErr: true},
		{name: "del control char SAN", dnsNames: []string{"node\x7fbad"}, wantErr: true},
		{name: "over max 254-byte DNS name", dnsNames: []string{max253DNS + "z"}, wantErr: true},
		{name: "bare wildcard", dnsNames: []string{"*"}, wantErr: true},
		{name: "prefix wildcard", dnsNames: []string{"*.example.org"}, wantErr: true},
		{name: "embedded wildcard", dnsNames: []string{"node-*.local"}, wantErr: true},
		{name: "dot only SAN", dnsNames: []string{"."}, wantErr: true},
		{name: "leading dot SAN", dnsNames: []string{".local"}, wantErr: true},
		{name: "consecutive dots SAN", dnsNames: []string{"a..b"}, wantErr: true},
		{name: "invalid hostname char colon", dnsNames: []string{"node:8443"}, wantErr: true},
		{name: "invalid hostname char slash", dnsNames: []string{"node/path"}, wantErr: true},
		{name: "invalid hostname char shell meta", dnsNames: []string{"$(id)"}, wantErr: true},
		{name: "80-char valid nodeID SAN", dnsNames: []string{strings.Repeat("n", 80)}, wantErr: false},
		{name: "leading hyphen label", dnsNames: []string{"-bad.local"}, wantErr: true},
		{name: "reserved synapse-core-gateway lowercase", dnsNames: []string{"synapse-core-gateway"}, wantErr: true},
		{name: "reserved SYNAPSE-CORE-GATEWAY uppercase", dnsNames: []string{"SYNAPSE-CORE-GATEWAY"}, wantErr: true},
		{name: "reserved synapse-core-gateway trailing dot", dnsNames: []string{"synapse-core-gateway."}, wantErr: true},
		{name: "reserved core-gateway lowercase", dnsNames: []string{"core-gateway"}, wantErr: true},
		{name: "reserved Core-Gateway mixed case", dnsNames: []string{"Core-Gateway"}, wantErr: true},
		{name: "reserved core-gateway trailing dot", dnsNames: []string{"core-gateway."}, wantErr: true},
	}

	auth, err := NewAuthority(t.TempDir())
	if err != nil {
		t.Fatalf("NewAuthority failed: %v", err)
	}
	existingCert := issueExistingClientCert(t, auth, "node-existing")
	key := newP256Key(t)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			csrPEM := buildCSRPEMWithSANs(t, "node-san", tt.dnsNames, key)
			tok := auth.CreateJoinToken("proj-san", tunnelv1.Tier2WorkspaceJail, 10*time.Minute)

			_, _, _, signErr := auth.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
				JoinToken: tok.Token,
				NodeID:    "node-san",
				CSRPerm:   csrPEM,
			})
			if tt.wantErr && signErr == nil {
				t.Fatalf("SignNodeCSR: expected error for DNSNames=%q, got nil", tt.dnsNames)
			}
			if !tt.wantErr && signErr != nil {
				t.Fatalf("SignNodeCSR: unexpected error for DNSNames=%q: %v", tt.dnsNames, signErr)
			}
			if tt.wantErr {
				// Invalid CSR must NOT burn the one-time join token.
				for _, entry := range auth.ListTokens() {
					if entry.Token == tok.Token && entry.Used {
						t.Fatalf("SignNodeCSR burned token %s on rejected DNSNames=%q", tok.Token, tt.dnsNames)
					}
				}
			}

			_, _, renewErr := auth.RenewClientCert(existingCert, csrPEM)
			if tt.wantErr && renewErr == nil {
				t.Fatalf("RenewClientCert: expected error for DNSNames=%q, got nil", tt.dnsNames)
			}
			if !tt.wantErr && renewErr != nil {
				t.Fatalf("RenewClientCert: unexpected error for DNSNames=%q: %v", tt.dnsNames, renewErr)
			}
		})
	}
}

func TestClientCSRSANValidation_RenewPEMAndKeyStrength(t *testing.T) {
	auth, err := NewAuthority(t.TempDir())
	if err != nil {
		t.Fatalf("NewAuthority failed: %v", err)
	}
	existingCert := issueExistingClientCert(t, auth, "node-keycheck")
	validCSR := buildCSRPEMWithSANs(t, "node-keycheck", []string{"node-keycheck"}, newP256Key(t))

	p224, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsa1024, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	validBlock, _ := pem.Decode(validCSR)
	wrongTypePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: validBlock.Bytes})
	trailingPEM := append(append([]byte(nil), validCSR...), []byte("EXTRA-TRAILING-BYTES")...)

	tests := []struct {
		name    string
		csrPEM  []byte
		wantErr bool
	}{
		{name: "wrong PEM block type", csrPEM: wrongTypePEM, wantErr: true},
		{name: "trailing PEM bytes", csrPEM: trailingPEM, wantErr: true},
		{name: "weak ECDSA P-224 key", csrPEM: buildCSRPEMWithSANs(t, "node-keycheck", []string{"node-keycheck"}, p224), wantErr: true},
		{name: "weak RSA 1024 key", csrPEM: buildCSRPEMWithSANs(t, "node-keycheck", []string{"node-keycheck"}, rsa1024), wantErr: true},
		{name: "valid Ed25519 key", csrPEM: buildCSRPEMWithSANs(t, "node-keycheck", []string{"node-keycheck"}, edPriv), wantErr: false},
		{name: "valid RSA 2048 key", csrPEM: buildCSRPEMWithSANs(t, "node-keycheck", []string{"node-keycheck"}, rsa2048), wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := auth.RenewClientCert(existingCert, tt.csrPEM)
			if tt.wantErr && err == nil {
				t.Fatalf("RenewClientCert(%s): expected error, got nil", tt.name)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("RenewClientCert(%s): unexpected error: %v", tt.name, err)
			}
		})
	}
}
