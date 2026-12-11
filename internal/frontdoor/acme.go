package frontdoor

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

var (
	// ErrACMEDomainRequired indicates --tls-mode=acme was selected without any --acme-domain whitelist entry.
	ErrACMEDomainRequired = errors.New("frontdoor: at least one --acme-domain host whitelist entry is required for --tls-mode=acme")
	// ErrACMEHostNotAllowed indicates a TLS SNI or HTTP-01 host is not in the configured --acme-domain whitelist.
	ErrACMEHostNotAllowed = errors.New("frontdoor: host is not in the ACME domain whitelist")

	dnsDomainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

// ACMEConfig configures the built-in RFC 8555 ACME certificate manager.
type ACMEConfig struct {
	Domains      []string
	Email        string
	CacheDir     string
	DataDir      string
	DirectoryURL string
	RenewBefore  time.Duration
}

// ACMEManager manages automatic X.509 issuance, 0700 disk caching, TLS-ALPN-01, and HTTP-01 challenges
// using golang.org/x/crypto/acme without pulling unpinned transitive modules into go.mod.
type ACMEManager struct {
	allowedHosts map[string]bool
	email        string
	cacheDir     string
	directoryURL string
	renewBefore  time.Duration

	mu          sync.Mutex
	client      *acme.Client
	httpTokens  map[string]string
	alpnCerts   map[string]*tls.Certificate
	memoryCerts map[string]*tls.Certificate
}

// NormalizeACMEDomains validates and deduplicates a mandatory list of FQDN hostnames.
func NormalizeACMEDomains(raw []string) ([]string, error) {
	seen := make(map[string]bool)
	var out []string
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			d := strings.ToLower(strings.TrimSpace(part))
			if d == "" {
				continue
			}
			if net.ParseIP(d) != nil || strings.Contains(d, "*") || !dnsDomainPattern.MatchString(d) {
				return nil, fmt.Errorf("frontdoor: invalid --acme-domain %q (must be an explicit FQDN without wildcards or ports)", part)
			}
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	if len(out) == 0 {
		return nil, ErrACMEDomainRequired
	}
	return out, nil
}

// NewACMEManager validates the host whitelist and initializes the 0700 ACME certificate cache directory.
func NewACMEManager(cfg ACMEConfig) (*ACMEManager, error) {
	domains, err := NormalizeACMEDomains(cfg.Domains)
	if err != nil {
		return nil, err
	}
	cacheDir := strings.TrimSpace(cfg.CacheDir)
	if cacheDir == "" {
		base := strings.TrimSpace(cfg.DataDir)
		if base == "" {
			return nil, errors.New("frontdoor: DataDir or ACMECacheDir is required for --tls-mode=acme")
		}
		cacheDir = filepath.Join(base, "acme")
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("frontdoor: create ACME cache dir %s: %w", cacheDir, err)
	}
	if err := os.Chmod(cacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("frontdoor: chmod 0700 ACME cache dir %s: %w", cacheDir, err)
	}

	renewBefore := cfg.RenewBefore
	if renewBefore <= 0 {
		renewBefore = 30 * 24 * time.Hour
	}
	allowed := make(map[string]bool, len(domains))
	for _, d := range domains {
		allowed[d] = true
	}
	return &ACMEManager{
		allowedHosts: allowed,
		email:        strings.TrimSpace(cfg.Email),
		cacheDir:     cacheDir,
		directoryURL: strings.TrimSpace(cfg.DirectoryURL),
		renewBefore:  renewBefore,
		httpTokens:   make(map[string]string),
		alpnCerts:    make(map[string]*tls.Certificate),
		memoryCerts:  make(map[string]*tls.Certificate),
	}, nil
}

// CacheDir returns the 0700 filesystem directory used to persist account keys and certificates.
func (m *ACMEManager) CacheDir() string { return m.cacheDir }

// IsHostAllowed checks whether host is explicitly whitelisted.
func (m *ACMEManager) IsHostAllowed(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	}
	return m.allowedHosts[h]
}

// TLSConfig returns a hardened *tls.Config (TLS >= 1.2) supporting TLS-ALPN-01 and SNI host whitelisting.
func (m *ACMEManager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		NextProtos:     []string{"h2", "http/1.1", acme.ALPNProto},
		GetCertificate: m.GetCertificate,
	}
}

// HTTPHandler serves RFC 8555 HTTP-01 challenge responses under /.well-known/acme-challenge/
// and redirects all other requests for whitelisted hosts to HTTPS (rejecting unwhitelisted hosts with 403).
func (m *ACMEManager) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Del("Server")
		if !m.IsHostAllowed(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		const prefix = "/.well-known/acme-challenge/"
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, prefix) {
			tok := strings.TrimPrefix(r.URL.Path, prefix)
			m.mu.Lock()
			resp, ok := m.httpTokens[tok]
			m.mu.Unlock()
			if ok && tok != "" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write([]byte(resp))
				}
				return
			}
			http.NotFound(w, r)
			return
		}
		host := r.Host
		if parsedHost, _, err := net.SplitHostPort(host); err == nil {
			host = parsedHost
		}
		target := "https://" + host + r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

// GetCertificate resolves a valid cached certificate or performs RFC 8555 issuance for whitelisted SNI hosts.
func (m *ACMEManager) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello == nil {
		return nil, ErrACMEHostNotAllowed
	}
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hello.ServerName), "."))
	if !m.allowedHosts[domain] {
		return nil, fmt.Errorf("%w: %q", ErrACMEHostNotAllowed, domain)
	}

	m.mu.Lock()
	if slices.Contains(hello.SupportedProtos, acme.ALPNProto) {
		if alpnCert, ok := m.alpnCerts[domain]; ok {
			m.mu.Unlock()
			return alpnCert, nil
		}
	}
	if mem, ok := m.memoryCerts[domain]; ok && m.isCertFresh(mem) {
		m.mu.Unlock()
		return mem, nil
	}
	m.mu.Unlock()

	if diskCert, err := m.loadCachedCert(domain); err == nil && m.isCertFresh(diskCert) {
		m.mu.Lock()
		m.memoryCerts[domain] = diskCert
		m.mu.Unlock()
		return diskCert, nil
	}

	ctx := hello.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	issueCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return m.issueCertificate(issueCtx, domain)
}

func (m *ACMEManager) isCertFresh(cert *tls.Certificate) bool {
	if cert == nil || len(cert.Certificate) == 0 {
		return false
	}
	leaf := cert.Leaf
	if leaf == nil {
		parsed, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return false
		}
		leaf = parsed
	}
	now := time.Now().UTC()
	return now.After(leaf.NotBefore.Add(-5*time.Minute)) && now.Add(m.renewBefore).Before(leaf.NotAfter)
}

func (m *ACMEManager) loadCachedCert(domain string) (*tls.Certificate, error) {
	pemBytes, err := os.ReadFile(filepath.Join(m.cacheDir, domain+".pem"))
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(pemBytes, pemBytes)
	if err != nil {
		return nil, err
	}
	if len(pair.Certificate) > 0 {
		if leaf, parseErr := x509.ParseCertificate(pair.Certificate[0]); parseErr == nil {
			pair.Leaf = leaf
		}
	}
	return &pair, nil
}

func (m *ACMEManager) storeCachedCert(domain string, certDER [][]byte, priv *ecdsa.PrivateKey) (*tls.Certificate, error) {
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := pem.Encode(&buf, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}); err != nil {
		return nil, err
	}
	for _, der := range certDER {
		if err := pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, err
		}
	}
	tmpPath := filepath.Join(m.cacheDir, "."+domain+".pem.tmp")
	finalPath := filepath.Join(m.cacheDir, domain+".pem")
	if err := os.WriteFile(tmpPath, buf.Bytes(), 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return m.loadCachedCert(domain)
}

func (m *ACMEManager) ensureClientLocked() (*acme.Client, error) {
	if m.client != nil {
		return m.client, nil
	}
	acctPath := filepath.Join(m.cacheDir, "account.key")
	var acctKey *ecdsa.PrivateKey
	if raw, err := os.ReadFile(acctPath); err == nil {
		if blk, _ := pem.Decode(raw); blk != nil {
			acctKey, _ = x509.ParseECPrivateKey(blk.Bytes)
		}
	}
	if acctKey == nil {
		generated, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalECPrivateKey(generated)
		if err != nil {
			return nil, err
		}
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
		if err := os.WriteFile(acctPath, pemBytes, 0o600); err != nil {
			return nil, err
		}
		acctKey = generated
	}
	m.client = &acme.Client{
		Key:          acctKey,
		DirectoryURL: m.directoryURL,
	}
	return m.client, nil
}

func (m *ACMEManager) issueCertificate(ctx context.Context, domain string) (*tls.Certificate, error) {
	m.mu.Lock()
	client, err := m.ensureClientLocked()
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}

	var contact []string
	if m.email != "" {
		contact = []string{"mailto:" + m.email}
	}
	if _, regErr := client.Register(ctx, &acme.Account{Contact: contact}, acme.AcceptTOS); regErr != nil && !errors.Is(regErr, acme.ErrAccountAlreadyExists) {
		return nil, fmt.Errorf("frontdoor: ACME register account: %w", regErr)
	}

	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(domain))
	if err != nil {
		return nil, fmt.Errorf("frontdoor: ACME authorize order for %s: %w", domain, err)
	}

	var cleanupTokens []string
	defer func() {
		m.mu.Lock()
		delete(m.alpnCerts, domain)
		for _, tok := range cleanupTokens {
			delete(m.httpTokens, tok)
		}
		m.mu.Unlock()
	}()

	for _, authzURL := range order.AuthzURLs {
		az, err := client.GetAuthorization(ctx, authzURL)
		if err != nil {
			return nil, err
		}
		if az.Status == acme.StatusValid {
			continue
		}
		var chosen *acme.Challenge
		for _, ch := range az.Challenges {
			if ch.Type == "tls-alpn-01" || ch.Type == "http-01" {
				chosen = ch
				if ch.Type == "tls-alpn-01" {
					break
				}
			}
		}
		if chosen == nil {
			return nil, fmt.Errorf("frontdoor: no supported ACME challenge for %s", domain)
		}
		if chosen.Type == "tls-alpn-01" {
			alpnCert, cErr := client.TLSALPN01ChallengeCert(chosen.Token, domain)
			if cErr != nil {
				return nil, cErr
			}
			m.mu.Lock()
			m.alpnCerts[domain] = &alpnCert
			m.mu.Unlock()
		} else {
			resp, rErr := client.HTTP01ChallengeResponse(chosen.Token)
			if rErr != nil {
				return nil, rErr
			}
			m.mu.Lock()
			m.httpTokens[chosen.Token] = resp
			cleanupTokens = append(cleanupTokens, chosen.Token)
			m.mu.Unlock()
		}
		if _, err := client.Accept(ctx, chosen); err != nil {
			return nil, err
		}
		if _, err := client.WaitAuthorization(ctx, az.URI); err != nil {
			return nil, err
		}
	}

	readyOrder, err := client.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: domain},
		DNSNames: []string{domain},
	}, leafKey)
	if err != nil {
		return nil, err
	}
	derChain, _, err := client.CreateOrderCert(ctx, readyOrder.FinalizeURL, csrDER, true)
	if err != nil {
		return nil, err
	}
	stored, err := m.storeCachedCert(domain, derChain, leafKey)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.memoryCerts[domain] = stored
	m.mu.Unlock()
	return stored, nil
}
