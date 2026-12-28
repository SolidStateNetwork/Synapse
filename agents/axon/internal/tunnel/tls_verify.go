package tunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	maxBootstrapCAFileBytes = 2 * 1024 * 1024
	maxBootstrapRespBytes   = 2 * 1024 * 1024
	maxBootstrapChainCerts  = 16
)

var (
	// ErrInvalidBootstrapTLS indicates malformed or unsafe bootstrap TLS options.
	ErrInvalidBootstrapTLS = errors.New("invalid bootstrap TLS configuration")
	// ErrBootstrapRedirectBlocked indicates an HTTP redirect was refused during bootstrap or diagnostics.
	ErrBootstrapRedirectBlocked = errors.New("HTTP redirects are disabled for bootstrap and diagnostics")
	// ErrCAPinMismatch indicates the peer certificate chain or bootstrap CA payload failed SHA-256 pinning.
	ErrCAPinMismatch = errors.New("CA SHA-256 fingerprint mismatch")
)

// BootstrapTLSOptions configures optional CA bundle or SHA-256 CA fingerprint pinning for HTTPS bootstrap.
type BootstrapTLSOptions struct {
	CAFile   string
	CASHA256 string
}

// ParseCASHA256 parses a 64-character hexadecimal SHA-256 certificate fingerprint.
func ParseCASHA256(raw string) ([32]byte, error) {
	var zero [32]byte
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 64 {
		return zero, fmt.Errorf("%w: --ca-sha256 must be exactly 64 hexadecimal characters", ErrInvalidBootstrapTLS)
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != sha256.Size {
		return zero, fmt.Errorf("%w: --ca-sha256 contains invalid hexadecimal characters", ErrInvalidBootstrapTLS)
	}
	var pin [32]byte
	copy(pin[:], decoded)
	return pin, nil
}

// ReadRegularCAFile reads a bounded, non-symlink regular file containing at least one valid X.509 certificate PEM block.
func ReadRegularCAFile(path string) ([]byte, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: CA file path must not be empty", ErrInvalidBootstrapTLS)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return nil, fmt.Errorf("%w: CA file path contains control characters", ErrInvalidBootstrapTLS)
		}
	}
	clean := filepath.Clean(trimmed)
	linfo, err := os.Lstat(clean)
	if err != nil {
		return nil, fmt.Errorf("%w: stat CA file %s: %w", ErrInvalidBootstrapTLS, clean, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: CA file %s must be a regular non-symlink file", ErrInvalidBootstrapTLS, clean)
	}
	if linfo.Size() <= 0 || linfo.Size() > maxBootstrapCAFileBytes {
		return nil, fmt.Errorf("%w: CA file %s size out of bounds", ErrInvalidBootstrapTLS, clean)
	}
	f, err := os.Open(clean)
	if err != nil {
		return nil, fmt.Errorf("%w: open CA file %s: %w", ErrInvalidBootstrapTLS, clean, err)
	}
	defer f.Close()

	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) || finfo.Size() <= 0 || finfo.Size() > maxBootstrapCAFileBytes {
		return nil, fmt.Errorf("%w: CA file %s changed during open", ErrInvalidBootstrapTLS, clean)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBootstrapCAFileBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxBootstrapCAFileBytes {
		return nil, fmt.Errorf("%w: read CA file %s failed or exceeded size limit", ErrInvalidBootstrapTLS, clean)
	}
	if _, err := parseCertificatePEMBundle(data); err != nil {
		return nil, fmt.Errorf("%w: CA file %s: %w", ErrInvalidBootstrapTLS, clean, err)
	}
	return data, nil
}

// ValidateBootstrapTLSOptions verifies that optional CAFile and CASHA256 settings are well-formed.
func ValidateBootstrapTLSOptions(opts BootstrapTLSOptions) error {
	if strings.TrimSpace(opts.CAFile) != "" {
		if _, err := ReadRegularCAFile(opts.CAFile); err != nil {
			return err
		}
	}
	if strings.TrimSpace(opts.CASHA256) != "" {
		if _, err := ParseCASHA256(opts.CASHA256); err != nil {
			return err
		}
	}
	return nil
}

func validateBootstrapURL(rawURL string, opts BootstrapTLSOptions) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: Core URL must not be empty", ErrInvalidBootstrapTLS)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return nil, fmt.Errorf("%w: Core URL contains control characters", ErrInvalidBootstrapTLS)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, fmt.Errorf("%w: malformed or prohibited Core URL component", ErrInvalidBootstrapTLS)
	}
	switch u.Scheme {
	case "https":
		return u, nil
	case "http":
		if strings.TrimSpace(opts.CAFile) != "" || strings.TrimSpace(opts.CASHA256) != "" {
			return nil, fmt.Errorf("%w: plain http bootstrap URL is not permitted when --ca-file or --ca-sha256 is set", ErrInvalidBootstrapTLS)
		}
		return u, nil
	default:
		return nil, fmt.Errorf("%w: unsupported Core URL scheme %q", ErrInvalidBootstrapTLS, u.Scheme)
	}
}

func parseCertificatePEMBundle(pemBytes []byte) ([]*x509.Certificate, error) {
	rest := bytes.TrimSpace(pemBytes)
	if len(rest) == 0 {
		return nil, errors.New("empty certificate PEM bundle")
	}
	var certs []*x509.Certificate
	for len(rest) > 0 {
		block, next := pem.Decode(rest)
		if block == nil {
			return nil, errors.New("trailing non-PEM data in certificate bundle")
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("unexpected PEM block type %q", block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse X.509 certificate: %w", err)
		}
		certs = append(certs, cert)
		rest = bytes.TrimSpace(next)
	}
	return certs, nil
}

func makePinnedVerifyPeerCertificate(expectedPin [32]byte, clock func() time.Time) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
		if len(rawCerts) == 0 || len(verifiedChains) == 0 {
			return ErrCAPinMismatch
		}
		now := clock()
		for _, chain := range verifiedChains {
			if len(chain) == 0 || len(chain) > maxBootstrapChainCerts {
				continue
			}
			chainOK := true
			pinMatch := 0
			for i, cert := range chain {
				if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
					chainOK = false
				}
				if i+1 < len(chain) {
					if cert.CheckSignatureFrom(chain[i+1]) != nil {
						chainOK = false
					}
				} else if bytes.Equal(cert.RawIssuer, cert.RawSubject) {
					if cert.CheckSignatureFrom(cert) != nil {
						chainOK = false
					}
				}
				sum := sha256.Sum256(cert.Raw)
				pinMatch |= subtle.ConstantTimeCompare(sum[:], expectedPin[:])
			}
			if chainOK && pinMatch == 1 {
				return nil
			}
		}
		return ErrCAPinMismatch
	}
}

func extractVerifiedPinnedCert(unverified []*x509.Certificate, expectedPin [32]byte, now time.Time) (*x509.Certificate, error) {
	if len(unverified) == 0 || len(unverified) > maxBootstrapChainCerts {
		return nil, fmt.Errorf("%w: peer TLS chain size out of bounds", ErrCAPinMismatch)
	}
	var matched *x509.Certificate
	matchCount := 0
	for _, cert := range unverified {
		sum := sha256.Sum256(cert.Raw)
		if subtle.ConstantTimeCompare(sum[:], expectedPin[:]) == 1 {
			if matched == nil {
				matched = cert
			}
			matchCount |= 1
		}
	}
	if matchCount != 1 || matched == nil {
		return nil, fmt.Errorf("%w: peer TLS chain does not match --ca-sha256", ErrCAPinMismatch)
	}
	if now.Before(matched.NotBefore) || now.After(matched.NotAfter) {
		return nil, fmt.Errorf("%w: pinned certificate is not currently valid", ErrInvalidBootstrapTLS)
	}
	if !bytes.Equal(matched.RawIssuer, matched.RawSubject) {
		return nil, fmt.Errorf("%w: pinned certificate is not a self-signed root or certificate", ErrCAPinMismatch)
	}
	if err := matched.CheckSignatureFrom(matched); err != nil {
		return nil, fmt.Errorf("%w: pinned certificate self-signature verification failed: %w", ErrCAPinMismatch, err)
	}
	return matched, nil
}

// VerifyCACertPEMPin validates that caCertPEM contains only valid, unexpired X.509 certificates,
// matches expectedPin in constant time, and contains no unpinned root CAs.
func VerifyCACertPEMPin(caCertPEM []byte, expectedPin [32]byte, now time.Time) error {
	certs, err := parseCertificatePEMBundle(caCertPEM)
	if err != nil {
		return fmt.Errorf("%w: invalid bootstrap CACertPEM: %w", ErrCAPinMismatch, err)
	}
	if len(certs) > maxBootstrapChainCerts {
		return fmt.Errorf("%w: bootstrap CACertPEM contains too many certificates", ErrCAPinMismatch)
	}
	var pinnedRoots []*x509.Certificate
	pinMatched := 0
	for _, cert := range certs {
		if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
			return fmt.Errorf("%w: bootstrap CACertPEM certificate is not currently valid", ErrCAPinMismatch)
		}
		sum := sha256.Sum256(cert.Raw)
		if subtle.ConstantTimeCompare(sum[:], expectedPin[:]) == 1 {
			pinnedRoots = append(pinnedRoots, cert)
			pinMatched |= 1
		}
	}
	if pinMatched != 1 || len(pinnedRoots) == 0 {
		return fmt.Errorf("%w: bootstrap response CACertPEM does not match --ca-sha256", ErrCAPinMismatch)
	}
	pinnedPool := x509.NewCertPool()
	for _, root := range pinnedRoots {
		if bytes.Equal(root.RawIssuer, root.RawSubject) {
			if err := root.CheckSignatureFrom(root); err != nil {
				return fmt.Errorf("%w: pinned CACertPEM self-signature invalid: %w", ErrCAPinMismatch, err)
			}
		}
		pinnedPool.AddCert(root)
	}
	verifyOpts := x509.VerifyOptions{
		Roots:       pinnedPool,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}
	for _, cert := range certs {
		if len(certs) > 1 && (!cert.BasicConstraintsValid || !cert.IsCA) {
			return fmt.Errorf("%w: bootstrap CACertPEM multi-cert bundle contains non-CA certificate", ErrCAPinMismatch)
		}
		if _, err := cert.Verify(verifyOpts); err != nil {
			return fmt.Errorf("%w: bootstrap CACertPEM contains unpinned certificate: %w", ErrCAPinMismatch, err)
		}
	}
	return nil
}

func blockBootstrapRedirect(_ *http.Request, _ []*http.Request) error {
	return ErrBootstrapRedirectBlocked
}

func newBootstrapHTTPClient(coreHTTPURL string, opts BootstrapTLSOptions, timeout time.Duration) (*http.Client, func(), error) {
	u, err := validateBootstrapURL(coreHTTPURL, opts)
	if err != nil {
		return nil, nil, err
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if u.Scheme == "http" {
		tr := &http.Transport{Proxy: nil}
		return &http.Client{
			Timeout:       timeout,
			Transport:     tr,
			CheckRedirect: blockBootstrapRedirect,
		}, tr.CloseIdleConnections, nil
	}

	hasCAFile := strings.TrimSpace(opts.CAFile) != ""
	var pool *x509.CertPool
	if hasCAFile {
		pemBytes, err := ReadRegularCAFile(opts.CAFile)
		if err != nil {
			return nil, nil, err
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, nil, fmt.Errorf("%w: append CA file certificates failed", ErrInvalidBootstrapTLS)
		}
	} else {
		pool, err = x509.SystemCertPool()
		if err != nil || pool == nil {
			return nil, nil, fmt.Errorf("%w: load system cert pool: %w", ErrInvalidBootstrapTLS, err)
		}
	}

	if strings.TrimSpace(opts.CASHA256) == "" {
		tr := &http.Transport{
			Proxy:             nil,
			ForceAttemptHTTP2: true,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: false,
				RootCAs:            pool,
			},
		}
		return &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: blockBootstrapRedirect}, tr.CloseIdleConnections, nil
	}

	expectedPin, err := ParseCASHA256(opts.CASHA256)
	if err != nil {
		return nil, nil, err
	}
	verifyPeer := makePinnedVerifyPeerCertificate(expectedPin, time.Now)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		Proxy:             nil,
		ForceAttemptHTTP2: false,
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			serverHost, _, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				return nil, splitErr
			}
			rawConn1, dialErr := dialer.DialContext(ctx, network, addr)
			if dialErr != nil {
				return nil, dialErr
			}
			tlsConn1 := tls.Client(rawConn1, &tls.Config{
				MinVersion:            tls.VersionTLS12,
				InsecureSkipVerify:    false,
				ServerName:            serverHost,
				RootCAs:               pool,
				NextProtos:            []string{"http/1.1"},
				VerifyPeerCertificate: verifyPeer,
			})
			hsErr := tlsConn1.HandshakeContext(ctx)
			if hsErr == nil {
				return tlsConn1, nil
			}
			_ = tlsConn1.Close()

			var certVerErr *tls.CertificateVerificationError
			if hasCAFile || !errors.As(hsErr, &certVerErr) {
				return nil, hsErr
			}
			matched, pinErr := extractVerifiedPinnedCert(certVerErr.UnverifiedCertificates, expectedPin, time.Now())
			if pinErr != nil {
				return nil, pinErr
			}
			pinnedPool := x509.NewCertPool()
			pinnedPool.AddCert(matched)

			rawConn2, dialErr2 := dialer.DialContext(ctx, network, addr)
			if dialErr2 != nil {
				return nil, dialErr2
			}
			tlsConn2 := tls.Client(rawConn2, &tls.Config{
				MinVersion:            tls.VersionTLS12,
				InsecureSkipVerify:    false,
				ServerName:            serverHost,
				RootCAs:               pinnedPool,
				NextProtos:            []string{"http/1.1"},
				VerifyPeerCertificate: verifyPeer,
			})
			if hsErr2 := tlsConn2.HandshakeContext(ctx); hsErr2 != nil {
				_ = tlsConn2.Close()
				return nil, hsErr2
			}
			return tlsConn2, nil
		},
	}
	return &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: blockBootstrapRedirect}, tr.CloseIdleConnections, nil
}

func sanitizeBootstrapError(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		if b.Len() >= 256 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func postCSRBootstrap(coreHTTPURL string, rawReq []byte, opts BootstrapTLSOptions) (*tunnelv1.CSRBootstrapResponse, error) {
	u, err := validateBootstrapURL(coreHTTPURL, opts)
	if err != nil {
		return nil, err
	}
	httpCli, cleanup, err := newBootstrapHTTPClient(u.String(), opts, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	endpoint := strings.TrimRight(u.String(), "/") + "/api/v1/bootstrap/csr"
	resp, err := httpCli.Post(endpoint, "application/json", bytes.NewReader(rawReq))
	if err != nil {
		return nil, fmt.Errorf("CSR bootstrap request to %s failed: %w", endpoint, err)
	}
	defer resp.Body.Close()

	var bootResp tunnelv1.CSRBootstrapResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBootstrapRespBytes)).Decode(&bootResp); err != nil {
		return nil, fmt.Errorf("decode CSR bootstrap response: %w", err)
	}
	if !bootResp.Success {
		return nil, fmt.Errorf("CSR bootstrap rejected by Core Gateway: %s", sanitizeBootstrapError(bootResp.Error))
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("CSR bootstrap returned unexpected HTTP status %d", resp.StatusCode)
	}
	if strings.TrimSpace(opts.CASHA256) != "" {
		expectedPin, err := ParseCASHA256(opts.CASHA256)
		if err != nil {
			return nil, err
		}
		if err := VerifyCACertPEMPin(bootResp.CACertPEM, expectedPin, time.Now()); err != nil {
			return nil, err
		}
	}
	return &bootResp, nil
}

func newDiagnosticsHTTPClient(caCertFile string, timeout time.Duration) (*http.Client, func(), error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if trimmed := strings.TrimSpace(caCertFile); trimmed != "" {
		if _, statErr := os.Lstat(trimmed); !errors.Is(statErr, os.ErrNotExist) {
			pemBytes, readErr := ReadRegularCAFile(trimmed)
			if readErr != nil {
				return nil, nil, readErr
			}
			if !pool.AppendCertsFromPEM(pemBytes) {
				return nil, nil, fmt.Errorf("%w: append diagnostics CA file %s failed", ErrInvalidBootstrapTLS, trimmed)
			}
		}
	}
	tr := &http.Transport{
		Proxy:             nil,
		ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
			RootCAs:            pool,
		},
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: blockBootstrapRedirect,
	}, tr.CloseIdleConnections, nil
}
