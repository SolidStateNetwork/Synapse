package frontdoor

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
)

const (
	// TLSModeOff disables HTTPS termination (permitted only on loopback unless --insecure-http is set).
	TLSModeOff = "off"
	// TLSModeFile loads X.509 certificate and private key files from disk and reloads on SIGHUP.
	TLSModeFile = "file"
	// TLSModeACME obtains and caches certificates automatically via RFC 8555 ACME (golang.org/x/crypto/acme).
	TLSModeACME = "acme"

	// HSTSHeaderValue enforces 2-year HTTPS transport security when TLS is active.
	HSTSHeaderValue = "max-age=63072000; includeSubDomains"
)

var (
	// ErrInsecureNonLoopback indicates plain HTTP was requested on a non-loopback address without --insecure-http.
	ErrInsecureNonLoopback = errors.New("frontdoor: refusing plain HTTP listener on non-loopback address without TLS or --insecure-http")
	// ErrInvalidTLSMode indicates an unsupported --tls-mode value.
	ErrInvalidTLSMode = errors.New("frontdoor: unsupported tls-mode (expected off, file, or acme)")
)

// TLSOptions configures Front-Door TLS termination.
type TLSOptions struct {
	Mode         string
	CertFile     string
	KeyFile      string
	ACMEDomains  []string
	ACMEEmail    string
	ACMECacheDir string
	ACMEHTTPAddr string
	ACMEDirURL   string
	DataDir      string
}

// RuntimeTLS bundles the constructed *tls.Config and optional reload/HTTP-01 helpers.
type RuntimeTLS struct {
	Mode            string
	TLSConfig       *tls.Config
	CertStore       *ReloadableCertStore
	ACME            *ACMEManager
	ACMEHTTPAddr    string
	ACMEHTTPHandler http.Handler
}

// NormalizeTLSMode normalizes raw --tls-mode strings (defaulting empty to "off").
func NormalizeTLSMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return TLSModeOff, nil
	}
	switch mode {
	case TLSModeOff, TLSModeFile, TLSModeACME:
		return mode, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidTLSMode, raw)
	}
}

// IsLoopbackHost reports whether host is localhost or a loopback IP (127.0.0.0/8, ::1).
func IsLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

// ValidateListenSecurity enforces TLS on non-loopback bind addresses unless insecureHTTP is explicitly enabled.
func ValidateListenSecurity(listenAddr, rawTLSMode string, insecureHTTP bool) error {
	mode, err := NormalizeTLSMode(rawTLSMode)
	if err != nil {
		return err
	}
	host, _, splitErr := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if splitErr != nil {
		return fmt.Errorf("frontdoor: invalid listen address %q: %w", listenAddr, splitErr)
	}
	if mode == TLSModeOff && !IsLoopbackHost(host) && !insecureHTTP {
		return fmt.Errorf("%w (%s)", ErrInsecureNonLoopback, listenAddr)
	}
	return nil
}

// ReloadableCertStore holds a hot-reloadable X.509 server certificate pair for tls-mode=file.
type ReloadableCertStore struct {
	certFile string
	keyFile  string
	mu       sync.RWMutex
	cert     *tls.Certificate
}

// NewReloadableCertStore loads certFile and keyFile immediately so missing or invalid files fail startup.
func NewReloadableCertStore(certFile, keyFile string) (*ReloadableCertStore, error) {
	cf := strings.TrimSpace(certFile)
	kf := strings.TrimSpace(keyFile)
	if cf == "" || kf == "" {
		return nil, errors.New("frontdoor: --tls-cert and --tls-key are required for --tls-mode=file")
	}
	store := &ReloadableCertStore{certFile: cf, keyFile: kf}
	if err := store.Reload(); err != nil {
		return nil, err
	}
	return store, nil
}

// Reload re-reads the certificate and private key from disk and swaps the active pair atomically.
func (s *ReloadableCertStore) Reload() error {
	pair, err := tls.LoadX509KeyPair(s.certFile, s.keyFile)
	if err != nil {
		return fmt.Errorf("frontdoor: load TLS keypair (%s, %s): %w", s.certFile, s.keyFile, err)
	}
	s.mu.Lock()
	s.cert = &pair
	s.mu.Unlock()
	return nil
}

// GetCertificate satisfies tls.Config.GetCertificate safely across concurrent handshakes.
func (s *ReloadableCertStore) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.RLock()
	cur := s.cert
	s.mu.RUnlock()
	if cur == nil {
		return nil, errors.New("frontdoor: no TLS certificate loaded")
	}
	return cur, nil
}

// WatchSignals reloads the certificate store whenever sigCh fires until ctx is canceled.
func (s *ReloadableCertStore) WatchSignals(ctx context.Context, sigCh <-chan os.Signal, onReload func(error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-sigCh:
			if !ok {
				return
			}
			err := s.Reload()
			if onReload != nil {
				onReload(err)
			}
		}
	}
}

// BuildRuntimeTLS constructs the TLS runtime configuration for off, file, or acme mode.
func BuildRuntimeTLS(opts TLSOptions) (*RuntimeTLS, error) {
	mode, err := NormalizeTLSMode(opts.Mode)
	if err != nil {
		return nil, err
	}
	switch mode {
	case TLSModeOff:
		return &RuntimeTLS{Mode: TLSModeOff}, nil
	case TLSModeFile:
		store, err := NewReloadableCertStore(opts.CertFile, opts.KeyFile)
		if err != nil {
			return nil, err
		}
		return &RuntimeTLS{
			Mode:      TLSModeFile,
			CertStore: store,
			TLSConfig: &tls.Config{
				MinVersion:     tls.VersionTLS12,
				GetCertificate: store.GetCertificate,
			},
		}, nil
	case TLSModeACME:
		mgr, err := NewACMEManager(ACMEConfig{
			Domains:      opts.ACMEDomains,
			Email:        opts.ACMEEmail,
			CacheDir:     opts.ACMECacheDir,
			DataDir:      opts.DataDir,
			DirectoryURL: opts.ACMEDirURL,
		})
		if err != nil {
			return nil, err
		}
		rt := &RuntimeTLS{
			Mode:      TLSModeACME,
			ACME:      mgr,
			TLSConfig: mgr.TLSConfig(),
		}
		if httpAddr := strings.TrimSpace(opts.ACMEHTTPAddr); httpAddr != "" {
			if _, _, splitErr := net.SplitHostPort(httpAddr); splitErr != nil {
				return nil, fmt.Errorf("frontdoor: invalid --acme-http-addr %q: %w", httpAddr, splitErr)
			}
			rt.ACMEHTTPAddr = httpAddr
			rt.ACMEHTTPHandler = mgr.HTTPHandler()
		}
		return rt, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidTLSMode, opts.Mode)
	}
}
