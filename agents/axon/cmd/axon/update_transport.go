package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

const axonUpdateMaxReasonLen = 256

var (
	systemdUnitRe     = regexp.MustCompile(`^axon([a-zA-Z0-9_.-]*|@[a-zA-Z0-9_.-]+)\.service$`)
	secretTokenValRe  = regexp.MustCompile(`(?i)\b(?:syn_[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9]{12,}|github_pat_[a-z0-9_]{12,}|glpat-[a-z0-9_-]{12,}|xox[baprs]-[a-z0-9-]{10,}|sk-(?:proj-|ant-)?[a-z0-9_-]{12,}|(?:akia|asia)[0-9a-z]{16}|aiza[0-9a-z_-]{20,}|eyj[a-z0-9_-]{8,}\.eyj[a-z0-9_-]{8,}\.[a-z0-9_-]{8,})\b`)
	secretQueryParams = map[string]struct{}{
		"token": {}, "sig": {}, "signature": {}, "key": {}, "secret": {},
		"password": {}, "passwd": {}, "pass": {}, "pwd": {}, "auth": {},
		"authorization": {}, "bearer": {}, "jwt": {}, "session": {}, "session_id": {}, "sid": {},
		"access_token": {}, "id_token": {}, "refresh_token": {}, "oauth_token": {},
		"client_secret": {}, "private_key": {}, "api_key": {}, "api-key": {}, "apikey": {},
		"credential": {}, "x-amz-signature": {}, "x-amz-security-token": {},
		"x-amz-credential": {}, "x-goog-signature": {}, "x-goog-credential": {},
	}
)

type transportPlan struct {
	client       *http.Client
	effectiveURL string
}

type pinnedLoopbackRT struct {
	expectedHost string
	pinnedAddr   string
	base         *http.Transport
}

func (rt *pinnedLoopbackRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.EqualFold(req.URL.Host, rt.expectedHost) {
		return nil, fmt.Errorf("%w: unexpected target host", updater.ErrInsecureTransport)
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = rt.pinnedAddr
	clone.Host = rt.expectedHost
	return rt.base.RoundTrip(clone)
}

func prepareUpdateTransport(rawURL, caFile string, allowLoopbackHTTP bool, baseClient *http.Client, timeout time.Duration) (transportPlan, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return transportPlan{}, fmt.Errorf("%w: URL must not be empty", updater.ErrInsecureTransport)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return transportPlan{}, fmt.Errorf("%w: URL contains control characters", updater.ErrInsecureTransport)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return transportPlan{}, fmt.Errorf("%w: malformed or prohibited URL component", updater.ErrInsecureTransport)
	}
	if secretTokenValRe.MatchString(u.Path) {
		return transportPlan{}, fmt.Errorf("%w: secret token in URL path is prohibited", updater.ErrInsecureTransport)
	}
	parsedQuery, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return transportPlan{}, fmt.Errorf("%w: malformed URL query string", updater.ErrInsecureTransport)
	}
	for k, vals := range parsedQuery {
		if _, bad := secretQueryParams[strings.ToLower(k)]; bad {
			return transportPlan{}, fmt.Errorf("%w: secret query parameter is prohibited", updater.ErrInsecureTransport)
		}
		for _, val := range vals {
			if secretTokenValRe.MatchString(val) {
				return transportPlan{}, fmt.Errorf("%w: secret token in query is prohibited", updater.ErrInsecureTransport)
			}
		}
	}
	if timeout <= 0 {
		timeout = updater.DefaultDownloadTimeout
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if strings.TrimSpace(caFile) != "" {
		pemData, err := readBoundedRegular(strings.TrimSpace(caFile), 2*1024*1024)
		if err != nil {
			return transportPlan{}, fmt.Errorf("%w: reading CA file: %w", updater.ErrInvalidConfig, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemData) {
			return transportPlan{}, fmt.Errorf("%w: CA file contains no valid PEM certificates", updater.ErrInvalidConfig)
		}
		tlsCfg.RootCAs = pool
	}
	baseTr := &http.Transport{Proxy: nil, TLSClientConfig: tlsCfg, ForceAttemptHTTP2: true}
	var cli http.Client
	if baseClient != nil {
		// Test-only override hook; production CLI always passes nil.
		cli = *baseClient
	} else {
		cli = http.Client{Transport: baseTr}
	}
	cli.Timeout = timeout
	cli.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return fmt.Errorf("%w: HTTP redirects are blocked", updater.ErrInsecureTransport)
	}
	switch u.Scheme {
	case "https":
		return transportPlan{client: &cli, effectiveURL: u.String()}, nil
	case "http":
		if !allowLoopbackHTTP {
			return transportPlan{}, fmt.Errorf("%w: plain http requires --allow-loopback-http", updater.ErrInsecureTransport)
		}
		pinned, err := resolveStrictLoopback(u.Hostname(), u.Port())
		if err != nil {
			return transportPlan{}, err
		}
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		baseTr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, pinned)
		}
		cli.Transport = &pinnedLoopbackRT{expectedHost: u.Host, pinnedAddr: pinned, base: baseTr}
		rewritten := *u
		rewritten.Scheme = "https"
		return transportPlan{client: &cli, effectiveURL: rewritten.String()}, nil
	default:
		return transportPlan{}, fmt.Errorf("%w: unsupported URL scheme", updater.ErrInsecureTransport)
	}
}

func resolveStrictLoopback(hostname, port string) (string, error) {
	if port == "" {
		port = "80"
	}
	if addr, err := netip.ParseAddr(hostname); err == nil {
		if !addr.IsLoopback() || addr.Is4In6() {
			return "", fmt.Errorf("%w: non-loopback http host rejected", updater.ErrInsecureTransport)
		}
		return net.JoinHostPort(addr.String(), port), nil
	}
	if !strings.EqualFold(hostname, "localhost") {
		return "", fmt.Errorf("%w: non-loopback http host rejected", updater.ErrInsecureTransport)
	}
	lookupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", hostname)
	if err != nil || len(ips) == 0 {
		return "", fmt.Errorf("%w: unable to verify loopback hostname", updater.ErrInsecureTransport)
	}
	for _, raw := range ips {
		addr := raw.Unmap()
		if !addr.IsLoopback() {
			return "", fmt.Errorf("%w: hostname resolved to non-loopback IP", updater.ErrInsecureTransport)
		}
	}
	return net.JoinHostPort(ips[0].Unmap().String(), port), nil
}

func sanitizeUpdateErr(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	for errors.As(err, &ue) {
		if errors.Is(err, updater.ErrInsecureTransport) {
			return fmt.Errorf("%w: transport error", updater.ErrInsecureTransport)
		}
		err = fmt.Errorf("%s: %w", ue.Op, ue.Err)
		ue = nil
	}
	msg := secretTokenValRe.ReplaceAllString(err.Error(), "<redacted>")
	if msg != err.Error() {
		return errors.New(msg)
	}
	return err
}

func validateNoSymlinkDir(dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return fmt.Errorf("%w: directory must not be empty", updater.ErrInvalidConfig)
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: directory path must not be a symlink or non-directory", updater.ErrInvalidConfig)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: stat directory: %w", updater.ErrInvalidConfig, err)
	}
	return nil
}

func validateUpdaterSubdirs(rootDir string) error {
	for _, rel := range []string{"slots", filepath.Join("slots", "slot-a"), filepath.Join("slots", "slot-b"), "checkpoints"} {
		if err := validateNoSymlinkDir(filepath.Join(rootDir, rel)); err != nil {
			return err
		}
	}
	return nil
}

func validateReason(raw string) error {
	if len(raw) > axonUpdateMaxReasonLen || !utf8.ValidString(raw) {
		return fmt.Errorf("%w: reason must be valid UTF-8 <= %d bytes", updater.ErrInvalidConfig, axonUpdateMaxReasonLen)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: reason contains control characters", updater.ErrInvalidConfig)
		}
	}
	if strings.Contains(raw, "://") || strings.Contains(raw, "//") || secretTokenValRe.MatchString(raw) {
		return fmt.Errorf("%w: reason must not contain URLs or secrets", updater.ErrInvalidConfig)
	}
	return nil
}

func validateSystemdUnit(unit string) error {
	trimmed := strings.TrimSpace(unit)
	if !systemdUnitRe.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return fmt.Errorf("%w: invalid systemd unit name", updater.ErrInvalidConfig)
	}
	return nil
}
