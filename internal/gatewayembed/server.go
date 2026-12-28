package gatewayembed

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
)

// Server owns the embedded enrollment HTTP, loopback control HTTP, and mTLS 1.3 tunnel listeners.
type Server struct {
	authority     *pki.Authority
	nodeHub       *hub.Hub
	internalToken string

	controlLn  net.Listener
	enrollLn   net.Listener
	mtlsLn     net.Listener
	controlSrv *http.Server
	enrollSrv  *http.Server
	tunnelPort int

	wg       sync.WaitGroup
	tokenMu  sync.RWMutex
	shutOnce sync.Once
	shutErr  error
}

// Start validates cfg, initializes PKI/token/hub state, binds all three listeners
// synchronously (closing already-opened listeners on any failure), and starts serving.
func Start(cfg Config) (*Server, error) {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		return nil, fmt.Errorf("%w: DataDir is required", ErrInvalidConfig)
	}
	enrollAddr := strings.TrimSpace(cfg.EnrollListenAddr)
	if enrollAddr == "" {
		enrollAddr = DefaultEnrollListenAddr
	}
	controlAddr := strings.TrimSpace(cfg.ControlListenAddr)
	if controlAddr == "" {
		controlAddr = DefaultControlListenAddr
	}
	tunnelAddr := strings.TrimSpace(cfg.TunnelListenAddr)
	if tunnelAddr == "" {
		tunnelAddr = DefaultTunnelListenAddr
	}
	if !cfg.AllowNonLoopbackControl {
		if err := ValidateControlListenAddr(controlAddr); err != nil {
			return nil, err
		}
	}
	if cfg.CSRRateLimitPerMin < 0 {
		return nil, fmt.Errorf("%w: CSRRateLimitPerMin must be >= 0", ErrInvalidConfig)
	}
	if cfg.CSRMaxConcurrent < 0 {
		return nil, fmt.Errorf("%w: CSRMaxConcurrent must be >= 0", ErrInvalidConfig)
	}

	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = DefaultVersion
	}
	startedAt := cfg.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}

	var metricsToken string
	if cfg.MetricsToken != "" {
		tok, err := ValidateInternalToken(cfg.MetricsToken, "Config.MetricsToken")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		metricsToken = tok
	} else if envTok, ok := os.LookupEnv(MetricsTokenEnvVar); ok && envTok != "" {
		tok, err := ValidateInternalToken(envTok, MetricsTokenEnvVar)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		metricsToken = tok
	}

	internalToken, err := ResolveOrCreateInternalToken(dataDir)
	if err != nil {
		return nil, err
	}
	if err := validatePKIPaths(dataDir); err != nil {
		return nil, err
	}
	authority, err := pki.NewAuthority(dataDir)
	if err != nil {
		return nil, fmt.Errorf("gatewayembed: init PKI authority: %w", err)
	}

	nodeHub := cfg.Hub
	if nodeHub == nil {
		nodeHub = hub.NewHub(filepath.Join(dataDir, "projects"))
	}

	controlLn, err := net.Listen("tcp", controlAddr)
	if err != nil {
		return nil, fmt.Errorf("gatewayembed: listen control %s: %w", controlAddr, err)
	}
	enrollLn, err := net.Listen("tcp", enrollAddr)
	if err != nil {
		_ = controlLn.Close()
		return nil, fmt.Errorf("gatewayembed: listen enrollment %s: %w", enrollAddr, err)
	}
	rawTunnelLn, err := net.Listen("tcp", tunnelAddr)
	if err != nil {
		_ = enrollLn.Close()
		_ = controlLn.Close()
		return nil, fmt.Errorf("gatewayembed: listen mTLS tunnel %s: %w", tunnelAddr, err)
	}
	mtlsLn := tls.NewListener(rawTunnelLn, authority.ServerTLSConfig())
	nodeHub.SetCertRenewer(authority.CACertPEM, authority.RenewClientCert)

	tunnelPort := 0
	if tcpAddr, ok := rawTunnelLn.Addr().(*net.TCPAddr); ok {
		tunnelPort = tcpAddr.Port
	}

	s := &Server{
		authority:     authority,
		nodeHub:       nodeHub,
		internalToken: internalToken,
		controlLn:     controlLn,
		enrollLn:      enrollLn,
		mtlsLn:        mtlsLn,
		tunnelPort:    tunnelPort,
	}
	portFn := func() int { return s.tunnelPort }
	csrGuard := newCSRBootstrapGuard(cfg.CSRRateLimitPerMin, cfg.CSRMaxConcurrent, DefaultCSRMaxRateBuckets, cfg.Clock)

	s.controlSrv = &http.Server{
		Addr:              controlLn.Addr().String(),
		Handler:           buildControlMux(authority, nodeHub, &s.tokenMu, internalToken, version, startedAt, portFn),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	s.enrollSrv = &http.Server{
		Addr:              enrollLn.Addr().String(),
		Handler:           buildEnrollmentMuxWithGuard(authority, nodeHub, &s.tokenMu, metricsToken, version, startedAt, portFn, csrGuard),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	s.wg.Add(3)
	go func() {
		defer s.wg.Done()
		if err := s.controlSrv.Serve(s.controlLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.nodeHub.RecordEvent("http", "", "Embedded control server stopped unexpectedly", 0, nil)
		}
	}()
	go func() {
		defer s.wg.Done()
		if err := s.enrollSrv.Serve(s.enrollLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.nodeHub.RecordEvent("http", "", "Embedded enrollment server stopped unexpectedly", 0, nil)
		}
	}()
	go func() {
		defer s.wg.Done()
		_ = s.nodeHub.ServeMTLS(s.mtlsLn)
	}()

	return s, nil
}

// Shutdown performs deterministic, idempotent teardown across all listeners and the Hub.
// Closing mtlsLn and nodeHub before controlSrv.Shutdown prevents active /preview/ streams from stalling shutdown.
func (s *Server) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	s.shutOnce.Do(func() {
		var errs []error
		if s.enrollSrv != nil {
			if err := s.enrollSrv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs = append(errs, err)
			}
		}
		if s.mtlsLn != nil {
			if err := s.mtlsLn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				errs = append(errs, err)
			}
		}
		if s.nodeHub != nil {
			if err := s.nodeHub.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if s.controlSrv != nil {
			if err := s.controlSrv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs = append(errs, err)
			}
		}
		if s.nodeHub != nil {
			s.nodeHub.Wait()
		}
		s.wg.Wait()
		s.shutErr = errors.Join(errs...)
	})
	return s.shutErr
}

// ControlAddr returns the bound host:port of the control listener.
func (s *Server) ControlAddr() string {
	return s.controlLn.Addr().String()
}

// ControlHTTPURL returns the normalized http:// loopback URL for the control listener.
func (s *Server) ControlHTTPURL() string {
	return formatLocalHTTPURL(s.controlLn.Addr().String())
}

// EnrollAddr returns the bound host:port of the enrollment listener.
func (s *Server) EnrollAddr() string {
	return s.enrollLn.Addr().String()
}

// LocalEnrollHTTPURL returns a local http:// URL targeting the enrollment listener.
func (s *Server) LocalEnrollHTTPURL() string {
	return formatLocalHTTPURL(s.enrollLn.Addr().String())
}

// TunnelAddr returns the bound host:port of the mTLS 1.3 tunnel listener.
func (s *Server) TunnelAddr() string {
	return s.mtlsLn.Addr().String()
}

// TunnelPort returns the bound TCP port of the mTLS 1.3 tunnel listener.
func (s *Server) TunnelPort() int {
	return s.tunnelPort
}

// Hub returns the shared mTLS/Yamux Hub instance.
func (s *Server) Hub() *hub.Hub {
	return s.nodeHub
}

// Authority returns the shared PKI Authority instance.
func (s *Server) Authority() *pki.Authority {
	return s.authority
}

// InternalToken returns the resolved internal control-plane authentication token.
func (s *Server) InternalToken() string {
	return s.internalToken
}
