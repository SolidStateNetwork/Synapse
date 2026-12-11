package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/frontdoor"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

const (
	LegacyWebURLEnvVar     = "SYNAPSE_LEGACY_WEB_URL"
	GatewayEnrollURLEnvVar = "SYNAPSE_GATEWAY_ENROLL_URL"
	TLSModeEnvVar          = "SYNAPSE_TLS_MODE"
	TLSCertEnvVar          = "SYNAPSE_TLS_CERT"
	TLSKeyEnvVar           = "SYNAPSE_TLS_KEY"
	ACMEDomainsEnvVar      = "SYNAPSE_ACME_DOMAINS"
	ACMEEmailEnvVar        = "SYNAPSE_ACME_EMAIL"
	ACMECacheDirEnvVar     = "SYNAPSE_ACME_CACHE_DIR"
	ACMEHTTPAddrEnvVar     = "SYNAPSE_ACME_HTTP_ADDR"
	InsecureHTTPEnvVar     = "SYNAPSE_INSECURE_HTTP"

	defaultGatewayEnrollURL = "http://127.0.0.1:8081"
)

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, ",") }

func (m *multiStringFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			*m = append(*m, trimmed)
		}
	}
	return nil
}

type frontDoorCLIFlags struct {
	legacyWebURL      string
	gatewayEnrollURL  string
	gatewayControlURL string
	tlsMode           string
	tlsCert           string
	tlsKey            string
	acmeDomains       multiStringFlag
	acmeEmail         string
	acmeCacheDir      string
	acmeHTTPAddr      string
	insecureHTTP      bool
}

func registerFrontDoorFlags(fs *flag.FlagSet) *frontDoorCLIFlags {
	cfg := &frontDoorCLIFlags{}
	if rawDomains := strings.TrimSpace(os.Getenv(ACMEDomainsEnvVar)); rawDomains != "" {
		_ = cfg.acmeDomains.Set(rawDomains)
	}
	defaultTLS := strings.TrimSpace(os.Getenv(TLSModeEnvVar))
	if defaultTLS == "" {
		defaultTLS = frontdoor.TLSModeOff
	}
	defaultInsecure := strings.EqualFold(strings.TrimSpace(os.Getenv(InsecureHTTPEnvVar)), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv(InsecureHTTPEnvVar)), "true")

	defaultControl := strings.TrimSpace(os.Getenv(projects.CoreGatewayURLEnvVar))
	if defaultControl == "" {
		defaultControl = projects.DefaultGatewayControlURL
	}

	fs.StringVar(&cfg.legacyWebURL, "legacy-web-url", strings.TrimSpace(os.Getenv(LegacyWebURLEnvVar)), "Optional transitional Next.js upstream URL (e.g. http://127.0.0.1:3000)")
	fs.StringVar(&cfg.gatewayEnrollURL, "gateway-enroll-url", strings.TrimSpace(os.Getenv(GatewayEnrollURLEnvVar)), "Optional core-gateway :8081 enrollment upstream URL")
	fs.StringVar(&cfg.gatewayControlURL, "gateway-control-url", defaultControl, "core-gateway control-plane URL for /api/v2/tokens (env CORE_GATEWAY_URL)")
	fs.StringVar(&cfg.tlsMode, "tls-mode", defaultTLS, "TLS mode: off | file | acme")
	fs.StringVar(&cfg.tlsCert, "tls-cert", strings.TrimSpace(os.Getenv(TLSCertEnvVar)), "Path to TLS server certificate PEM (for --tls-mode=file)")
	fs.StringVar(&cfg.tlsKey, "tls-key", strings.TrimSpace(os.Getenv(TLSKeyEnvVar)), "Path to TLS private key PEM (for --tls-mode=file)")
	fs.Var(&cfg.acmeDomains, "acme-domain", "Whitelisted FQDN for --tls-mode=acme (repeatable)")
	fs.StringVar(&cfg.acmeEmail, "acme-email", strings.TrimSpace(os.Getenv(ACMEEmailEnvVar)), "Contact email for ACME account registration")
	fs.StringVar(&cfg.acmeCacheDir, "acme-cache-dir", strings.TrimSpace(os.Getenv(ACMECacheDirEnvVar)), "0700 ACME certificate cache directory (default <data-dir>/acme)")
	fs.StringVar(&cfg.acmeHTTPAddr, "acme-http-addr", strings.TrimSpace(os.Getenv(ACMEHTTPAddrEnvVar)), "Optional HTTP-01 challenge listen address (e.g. :80)")
	fs.BoolVar(&cfg.insecureHTTP, "insecure-http", defaultInsecure, "Allow plain HTTP on a non-loopback --listen address")
	return cfg
}

func (f *frontDoorCLIFlags) resolvedGatewayEnrollURL() string {
	raw := strings.TrimSpace(f.gatewayEnrollURL)
	if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return ""
	}
	if raw != "" {
		return raw
	}
	if strings.TrimSpace(f.legacyWebURL) != "" {
		return defaultGatewayEnrollURL
	}
	return ""
}

func prepareFrontDoorAndTLS(
	ctx context.Context,
	listenAddr string,
	dataDir string,
	flags *frontDoorCLIFlags,
	coreHandler http.Handler,
	authSvc *auth.Service,
	stderr io.Writer,
) (http.Handler, *frontdoor.RuntimeTLS, func(), error) {
	if err := frontdoor.ValidateListenSecurity(listenAddr, flags.tlsMode, flags.insecureHTTP); err != nil {
		return nil, nil, nil, err
	}
	rtTLS, err := frontdoor.BuildRuntimeTLS(frontdoor.TLSOptions{
		Mode:         flags.tlsMode,
		CertFile:     flags.tlsCert,
		KeyFile:      flags.tlsKey,
		ACMEDomains:  flags.acmeDomains,
		ACMEEmail:    flags.acmeEmail,
		ACMECacheDir: flags.acmeCacheDir,
		ACMEHTTPAddr: flags.acmeHTTPAddr,
		DataDir:      dataDir,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	tlsActive := rtTLS.TLSConfig != nil
	gwURL := flags.resolvedGatewayEnrollURL()
	handler := coreHandler
	if strings.TrimSpace(flags.legacyWebURL) != "" || gwURL != "" || tlsActive {
		fd, fdErr := frontdoor.New(frontdoor.Config{
			CoreHandler:      coreHandler,
			Auth:             authSvc,
			DataDir:          dataDir,
			LegacyWebURL:     flags.legacyWebURL,
			GatewayEnrollURL: gwURL,
			TLSEnabled:       tlsActive,
		})
		if fdErr != nil {
			return nil, nil, nil, fdErr
		}
		handler = fd
	}

	var cleanups []func()
	if rtTLS.CertStore != nil {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGHUP)
		go rtTLS.CertStore.WatchSignals(ctx, sigCh, func(reloadErr error) {
			if reloadErr != nil {
				_, _ = fmt.Fprintf(stderr, "[synapse] SIGHUP TLS reload failed: %v\n", reloadErr)
				return
			}
			_, _ = fmt.Fprintf(stderr, "[synapse] reloaded TLS certificate on SIGHUP\n")
		})
		cleanups = append(cleanups, func() { signal.Stop(sigCh) })
	}

	if rtTLS.ACMEHTTPHandler != nil && rtTLS.ACMEHTTPAddr != "" {
		acmeLn, lnErr := net.Listen("tcp", rtTLS.ACMEHTTPAddr)
		if lnErr != nil {
			for _, fn := range cleanups {
				fn()
			}
			return nil, nil, nil, fmt.Errorf("listen ACME HTTP-01 %s: %w", rtTLS.ACMEHTTPAddr, lnErr)
		}
		acmeSrv := &http.Server{
			Addr:              acmeLn.Addr().String(),
			Handler:           rtTLS.ACMEHTTPHandler,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		go func() {
			if sErr := acmeSrv.Serve(acmeLn); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
				_, _ = fmt.Fprintf(stderr, "[synapse] ACME HTTP-01 server stopped: %v\n", sErr)
			}
		}()
		cleanups = append(cleanups, func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = acmeSrv.Shutdown(shutCtx)
		})
	}

	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	return handler, rtTLS, cleanup, nil
}

func wrapListenerForTLS(ln net.Listener, rtTLS *frontdoor.RuntimeTLS) (net.Listener, string) {
	if rtTLS != nil && rtTLS.TLSConfig != nil {
		return tls.NewListener(ln, rtTLS.TLSConfig), "https"
	}
	return ln, "http"
}
