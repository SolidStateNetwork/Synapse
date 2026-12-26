package coreupdate

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

func isAllowedLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Is4In6() || addr.Zone() != "" {
		return false
	}
	return host == "127.0.0.1" || host == "::1"
}

func isLoopbackIPAnswer(ip net.IP) bool {
	if ip == nil || probeguard.IsBlockedIP(ip) {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok || addr.Zone() != "" {
		return false
	}
	if addr.Is4In6() {
		// Go's net.IPv4() produces 16-byte v4-in-v6 slices; unmap before loopback check.
		return addr.Unmap().IsLoopback()
	}
	return addr.IsLoopback()
}

func makeFetchControlCheck(allowLoopbackHTTP bool, scheme string, requireLoopback bool) func(network, address string, c syscall.RawConn) error {
	enforceLoopback := requireLoopback || (scheme == "http" && allowLoopbackHTTP)
	return func(network, address string, c syscall.RawConn) error {
		if err := probeguard.ControlCheck(network, address, c); err != nil {
			return fmt.Errorf("%w: %v", ErrInsecureTransport, err)
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return ErrInsecureTransport
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Is4In6() || addr.Zone() != "" {
			return ErrInsecureTransport
		}
		if enforceLoopback && !addr.IsLoopback() {
			return ErrInsecureTransport
		}
		return nil
	}
}

func newFetchHTTPClient(
	timeout time.Duration,
	allowLoopbackHTTP bool,
	scheme string,
	requireLoopback bool,
	lookup func(context.Context, string) ([]net.IP, error),
) *http.Client {
	if timeout <= 0 {
		timeout = DefaultDownloadTimeout
	}
	if lookup == nil {
		lookup = probeguard.DefaultLookup
	}
	enforceLoopback := requireLoopback || (scheme == "http" && allowLoopbackHTTP)
	dialer := probeguard.NewDialer()
	dialer.Timeout = min(timeout, 10*time.Second)
	dialer.Control = makeFetchControlCheck(allowLoopbackHTTP, scheme, requireLoopback)
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if enforceLoopback {
				return dialPinnedLoopback(ctx, network, address, lookup, dialer)
			}
			return probeguard.DialContext(ctx, network, address, lookup, dialer)
		},
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return ErrRedirectBlocked },
	}
}

func dialPinnedLoopback(
	ctx context.Context,
	network, address string,
	lookup func(context.Context, string) ([]net.IP, error),
	dialer *net.Dialer,
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Is4In6() || addr.Zone() != "" || !addr.IsLoopback() {
			return nil, ErrInsecureTransport
		}
		return dialer.DialContext(ctx, network, address)
	}
	if !strings.EqualFold(host, "localhost") {
		return nil, ErrInsecureTransport
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%w: empty DNS result for loopback host", ErrInsecureTransport)
	}
	for _, ip := range ips {
		if !isLoopbackIPAnswer(ip) {
			return nil, fmt.Errorf("%w: non-loopback DNS answer rejected", ErrInsecureTransport)
		}
	}
	var lastErr error
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// sanitizeHTTPError unwraps *url.Error so request URLs, query tokens, and redirect
// Location targets never leak into returned errors or persisted state, while preserving
// coreupdate and context sentinel errors.
func sanitizeHTTPError(err, fallback error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	op, inner, hadURL := "", err, false
	for errors.As(inner, &urlErr) {
		hadURL = true
		if op == "" {
			op = urlErr.Op
		}
		if urlErr.Err == nil {
			break
		}
		inner = urlErr.Err
	}
	if !hadURL {
		if fallback != nil && !errors.Is(err, fallback) {
			return fmt.Errorf("%w: %w", fallback, err)
		}
		return err
	}
	if op == "" {
		op = "request"
	}
	for _, s := range []error{ErrRedirectBlocked, ErrInsecureTransport, context.DeadlineExceeded, context.Canceled} {
		if errors.Is(inner, s) {
			if fallback != nil {
				return fmt.Errorf("%w: %w", fallback, s)
			}
			return s
		}
	}
	if fallback != nil {
		return fmt.Errorf("%w: %s failed", fallback, op)
	}
	return fmt.Errorf("coreupdate: %s failed: %w", op, inner)
}
