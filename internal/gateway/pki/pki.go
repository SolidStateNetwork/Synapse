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
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

// ErrTierMismatch indicates the CSR bootstrap request asked for an autonomy tier different from the join token's bound tier.
var ErrTierMismatch = errors.New("requested autonomy tier does not match join token tier")

// JoinTokenEntry represents a one-time CSR bootstrap token.
type JoinTokenEntry struct {
	Token     string                `json:"token"`
	ProjectID string                `json:"project_id"`
	Tier      tunnelv1.AutonomyTier `json:"tier"`
	ExpiresAt time.Time             `json:"expires_at"`
	Used      bool                  `json:"used"`
	UsedBy    string                `json:"used_by,omitempty"`
}

// Authority manages the Synapse Root CA, Server TLS certificate, and One-Time CSR Join Tokens.
type Authority struct {
	DataDir       string
	CACert        *x509.Certificate
	CAKey         *ecdsa.PrivateKey
	CACertPEM     []byte
	ServerCert    tls.Certificate
	ServerCertPEM []byte

	mu             sync.Mutex
	tokens         map[string]*JoinTokenEntry
	revokedSerials map[string]*RevokedCertEntry
	revokedNodes   map[string]*RevokedCertEntry
}

// NewAuthority loads or initializes the Root CA and Core Gateway server certificate inside dataDir.
func NewAuthority(dataDir string) (*Authority, error) {
	pkiDir := filepath.Join(dataDir, "pki")
	if err := os.MkdirAll(pkiDir, 0o700); err != nil {
		return nil, fmt.Errorf("create pki dir: %w", err)
	}

	caCertPath := filepath.Join(pkiDir, "ca.crt")
	caKeyPath := filepath.Join(pkiDir, "ca.key")

	var caCert *x509.Certificate
	var caKey *ecdsa.PrivateKey
	var caCertPEM []byte

	if certBytes, err := os.ReadFile(caCertPath); err == nil {
		if keyBytes, errKey := os.ReadFile(caKeyPath); errKey == nil {
			block, _ := pem.Decode(certBytes)
			kblock, _ := pem.Decode(keyBytes)
			if block != nil && kblock != nil {
				caCert, _ = x509.ParseCertificate(block.Bytes)
				caKey, _ = x509.ParseECPrivateKey(kblock.Bytes)
				caCertPEM = certBytes
			}
		}
	}

	if caCert == nil || caKey == nil {
		var err error
		caCert, caKey, caCertPEM, err = generateRootCA(caCertPath, caKeyPath)
		if err != nil {
			return nil, err
		}
	}

	srvCert, srvPEM, err := generateServerCert(caCert, caKey)
	if err != nil {
		return nil, err
	}

	auth := &Authority{
		DataDir:        dataDir,
		CACert:         caCert,
		CAKey:          caKey,
		CACertPEM:      caCertPEM,
		ServerCert:     srvCert,
		ServerCertPEM:  srvPEM,
		tokens:         make(map[string]*JoinTokenEntry),
		revokedSerials: make(map[string]*RevokedCertEntry),
		revokedNodes:   make(map[string]*RevokedCertEntry),
	}
	auth.loadCRL()
	return auth, nil
}

func generateRootCA(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Synapse Root CA",
			Organization: []string{"Synapse Control Plane"},
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	_ = os.WriteFile(certPath, certPEM, 0o600)
	_ = os.WriteFile(keyPath, keyPEM, 0o600)
	return cert, priv, certPEM, nil
}

func generateServerCert(caCert *x509.Certificate, caKey *ecdsa.PrivateKey) (tls.Certificate, []byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "synapse-core-gateway",
			Organization: []string{"Synapse Core Gateway"},
		},
		DNSNames:    []string{"synapse-core-gateway", "core-gateway", "localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		NotBefore:   time.Now().Add(-1 * time.Hour),
		NotAfter:    time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &priv.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	return tlsCert, certPEM, err
}

// CreateJoinToken issues a cryptographically random one-time CSR join token.
func (a *Authority) CreateJoinToken(projectID string, tier tunnelv1.AutonomyTier, ttl time.Duration) *JoinTokenEntry {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if tier == "" || tier == tunnelv1.AutonomyTierUnspecified {
		tier = tunnelv1.Tier2WorkspaceJail
	}
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	tok := "syn_join_" + hex.EncodeToString(raw)

	entry := &JoinTokenEntry{
		Token:     tok,
		ProjectID: projectID,
		Tier:      tier,
		ExpiresAt: time.Now().Add(ttl),
	}

	a.mu.Lock()
	a.tokens[tok] = entry
	a.mu.Unlock()
	return entry
}

// ListTokens returns shallow copies of all issued tokens so callers cannot race SignNodeCSR.
func (a *Authority) ListTokens() []*JoinTokenEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*JoinTokenEntry, 0, len(a.tokens))
	for _, t := range a.tokens {
		if t == nil {
			continue
		}
		cp := *t
		out = append(out, &cp)
	}
	return out
}

const (
	maxClientCSRDNSNames   = 8
	maxClientCSRDNSNameLen = 253
)

// ValidateClientCSRDNSNames enforces strict client CSR DNS SAN limits while
// allowing OS hostnames (uppercase/underscore) and localhost.
func ValidateClientCSRDNSNames(dnsNames []string) error {
	if len(dnsNames) > maxClientCSRDNSNames {
		return fmt.Errorf("parse CSR: too many DNS SANs (%d > %d)", len(dnsNames), maxClientCSRDNSNames)
	}
	for _, raw := range dnsNames {
		if raw == "" || len(raw) > maxClientCSRDNSNameLen {
			return fmt.Errorf("parse CSR: invalid DNS SAN length")
		}
		if strings.Contains(raw, "*") {
			return fmt.Errorf("parse CSR: wildcard DNS SAN is forbidden")
		}
		for i := 0; i < len(raw); i++ {
			b := raw[i]
			if b <= 0x20 || b >= 0x7f {
				return fmt.Errorf("parse CSR: DNS SAN contains invalid whitespace or control character")
			}
			isAlphaNum := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
			if !isAlphaNum && b != '.' && b != '-' && b != '_' {
				return fmt.Errorf("parse CSR: DNS SAN contains invalid hostname character")
			}
		}
		trimmed := strings.TrimRight(raw, ".")
		if trimmed == "" || strings.HasPrefix(raw, ".") || strings.Contains(raw, "..") {
			return fmt.Errorf("parse CSR: malformed DNS SAN")
		}
		for _, label := range strings.Split(trimmed, ".") {
			if len(label) == 0 || strings.HasPrefix(label, "-") {
				return fmt.Errorf("parse CSR: malformed DNS SAN label")
			}
		}
		lower := strings.ToLower(trimmed)
		if lower == "synapse-core-gateway" || lower == "core-gateway" {
			return fmt.Errorf("parse CSR: reserved gateway DNS SAN %q is forbidden", raw)
		}
	}
	return nil
}

func validateClientCSRDNSNames(dnsNames []string) error {
	return ValidateClientCSRDNSNames(dnsNames)
}

func validateCSRAndKey(csrPEM []byte) (*x509.CertificateRequest, error) {
	block, rest := pem.Decode(csrPEM)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("invalid CSR PEM payload")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse CSR: %w", err)
	}
	switch pub := csr.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if pub.Curve == nil || pub.Curve.Params().BitSize < 256 {
			return nil, fmt.Errorf("parse CSR: ECDSA key must be at least 256 bits")
		}
	case ed25519.PublicKey:
	case *rsa.PublicKey:
		if pub.N == nil || pub.N.BitLen() < 2048 || pub.N.BitLen() > 4096 {
			return nil, fmt.Errorf("parse CSR: RSA key must be between 2048 and 4096 bits")
		}
	default:
		return nil, fmt.Errorf("parse CSR: unsupported public key algorithm")
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("CSR signature verification failed: %w", err)
	}
	if err := validateClientCSRDNSNames(csr.DNSNames); err != nil {
		return nil, err
	}
	return csr, nil
}

func (a *Authority) checkActiveTokenLocked(token string, reqTier tunnelv1.AutonomyTier) (*JoinTokenEntry, error) {
	entry, ok := a.tokens[token]
	if !ok {
		return nil, fmt.Errorf("invalid or unknown join token")
	}
	if entry.Used {
		return nil, fmt.Errorf("join token has already been consumed by node %q", entry.UsedBy)
	}
	if time.Now().After(entry.ExpiresAt) {
		return nil, fmt.Errorf("join token expired at %s", entry.ExpiresAt.Format(time.RFC3339))
	}
	if reqTier != "" && reqTier != tunnelv1.AutonomyTierUnspecified && reqTier != entry.Tier {
		return nil, ErrTierMismatch
	}
	return entry, nil
}

// SignNodeCSR validates the one-time join token and signs the Axon node's X.509 CSR.
func (a *Authority) SignNodeCSR(req tunnelv1.CSRBootstrapRequest) (certPEM []byte, assignedTier tunnelv1.AutonomyTier, projectID string, err error) {
	a.mu.Lock()
	entry, err := a.checkActiveTokenLocked(req.JoinToken, req.Tier)
	if err != nil {
		a.mu.Unlock()
		return nil, "", "", err
	}
	assignedTier = entry.Tier
	projectID = entry.ProjectID
	a.mu.Unlock()

	// Perform CPU-intensive CSR validation and cert signing outside a.mu (CACert/CAKey are immutable).
	csr, err := validateCSRAndKey(req.CSRPerm)
	if err != nil {
		return nil, "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, "", "", fmt.Errorf("generate certificate serial: %w", err)
	}
	var localities []string
	if projectID != "" {
		localities = []string{projectID}
	}
	clientTmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:         req.NodeID,
			Organization:       []string{"Synapse Muscle Node"},
			OrganizationalUnit: []string{string(assignedTier)},
			Locality:           localities,
		},
		DNSNames:    csr.DNSNames,
		NotBefore:   time.Now().Add(-5 * time.Minute),
		NotAfter:    time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, clientTmpl, a.CACert, csr.PublicKey, a.CAKey)
	if err != nil {
		return nil, "", "", fmt.Errorf("sign client certificate: %w", err)
	}

	// Re-acquire a.mu to atomically consume the token; reject if consumed concurrently during signing.
	a.mu.Lock()
	entry, err = a.checkActiveTokenLocked(req.JoinToken, req.Tier)
	if err != nil {
		a.mu.Unlock()
		return nil, "", "", err
	}
	entry.Used = true
	entry.UsedBy = req.NodeID
	assignedTier = entry.Tier
	projectID = entry.ProjectID
	a.mu.Unlock()

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), assignedTier, projectID, nil
}

// ServerTLSConfig returns the strict mTLS configuration requiring a valid client certificate signed by the Synapse Root CA
// and not present on the Certificate Revocation List (CRL.json).
func (a *Authority) ServerTLSConfig() *tls.Config {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(a.CACertPEM)
	return &tls.Config{
		Certificates:     []tls.Certificate{a.ServerCert},
		ClientCAs:        pool,
		ClientAuth:       tls.RequireAndVerifyClientCert,
		MinVersion:       tls.VersionTLS13,
		MaxVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256},
		VerifyPeerCertificate: func(_ [][]byte, verifiedChains [][]*x509.Certificate) error {
			for _, chain := range verifiedChains {
				if len(chain) > 0 && a.IsCertRevoked(chain[0]) {
					return fmt.Errorf("client certificate for node %q (serial %x) is revoked", chain[0].Subject.CommonName, chain[0].SerialNumber)
				}
			}
			return nil
		},
	}
}

// RenewClientCert signs a fresh 365-day client certificate for an already-authenticated Muscle node
// preserving its existing Subject (NodeID, AutonomyTier, ProjectID) without requiring a join token.
func (a *Authority) RenewClientCert(existingCert *x509.Certificate, csrPEM []byte) ([]byte, time.Time, error) {
	if existingCert == nil {
		return nil, time.Time{}, fmt.Errorf("missing existing client certificate")
	}
	if a.IsCertRevoked(existingCert) {
		return nil, time.Time{}, fmt.Errorf("certificate for node %q has been revoked", existingCert.Subject.CommonName)
	}
	if err := existingCert.CheckSignatureFrom(a.CACert); err != nil {
		return nil, time.Time{}, fmt.Errorf("existing certificate not signed by Synapse CA: %w", err)
	}
	if time.Now().After(existingCert.NotAfter) {
		return nil, time.Time{}, fmt.Errorf("existing certificate has already expired")
	}
	csr, err := validateCSRAndKey(csrPEM)
	if err != nil {
		return nil, time.Time{}, err
	}

	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	notAfter := time.Now().Add(365 * 24 * time.Hour)
	clientTmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:         existingCert.Subject.CommonName,
			Organization:       existingCert.Subject.Organization,
			OrganizationalUnit: existingCert.Subject.OrganizationalUnit,
			Locality:           existingCert.Subject.Locality,
		},
		DNSNames:    csr.DNSNames,
		NotBefore:   time.Now().Add(-5 * time.Minute),
		NotAfter:    notAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, clientTmpl, a.CACert, csr.PublicKey, a.CAKey)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("sign renewed client certificate: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), notAfter, nil
}
