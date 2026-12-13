package widgets

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// MaxURLLength is the maximum accepted length of a probe target URL.
const MaxURLLength = 2048

// errBlocked marks a target whose (resolved or connected) address falls into a blocked range.
var errBlocked = errors.New("widgets: target address is blocked")

// errInvalidURL is returned by ValidateTargetURL. It never contains the offending URL.
var errInvalidURL = errors.New("widgets: invalid target url")

// IsBlockedIP reports whether ip must never be probed: unspecified (0.0.0.0, ::), multicast, link-local
// unicast/multicast (169.254.0.0/16, fe80::/10, incl. cloud metadata endpoints), the IPv4 limited
// broadcast address, and IPv4-mapped IPv6 forms of all of these. Malformed (nil) IPs are blocked.
// Loopback and private ranges stay allowed because widgets targets are internal tools.
func IsBlockedIP(ip net.IP) bool {
	if len(ip) != net.IPv4len && len(ip) != net.IPv6len {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	switch {
	case ip.IsUnspecified(), ip.IsMulticast(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(),
		ip.IsInterfaceLocalMulticast(), ip.Equal(net.IPv4bcast):
		return true
	}
	return false
}

// ValidateTargetURL checks that raw is an absolute http(s) URL with a non-empty host, no userinfo, a valid
// optional port, and at most MaxURLLength bytes. It performs no network I/O and never echoes raw.
func ValidateTargetURL(raw string) error {
	if raw == "" || len(raw) > MaxURLLength {
		return errInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errInvalidURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errInvalidURL
	}
	if !u.IsAbs() || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return errInvalidURL
	}
	if p := u.Port(); p != "" {
		n, convErr := strconv.Atoi(p)
		if convErr != nil || n < 1 || n > 65535 {
			return errInvalidURL
		}
	}
	return nil
}

// checkLiteral reports whether host is an IP literal and, if so, whether it is blocked. Zoned IPv6
// literals (fe80::1%eth0) are always blocked because zones only make sense for link-local scopes.
func checkLiteral(host string) (bool, error) {
	if i := strings.IndexByte(host, '%'); i >= 0 {
		if net.ParseIP(host[:i]) != nil {
			return true, errBlocked
		}
		return false, nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false, nil
	}
	if IsBlockedIP(ip) {
		return true, errBlocked
	}
	return true, nil
}

// controlCheck is the net.Dialer Control hook: it re-validates the actual connect address right before
// connect(2), defending against DNS rebinding between resolution and dialing.
func controlCheck(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errBlocked
	}
	ip := net.ParseIP(host)
	if ip == nil || IsBlockedIP(ip) {
		return errBlocked
	}
	return nil
}

func defaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// dialGuard resolves and dials probe targets while enforcing the blocked-range policy.
type dialGuard struct {
	lookup func(ctx context.Context, host string) ([]net.IP, error)
	dialer *net.Dialer
}

func newDialGuard(lookup func(ctx context.Context, host string) ([]net.IP, error)) *dialGuard {
	if lookup == nil {
		lookup = defaultLookup
	}
	return &dialGuard{
		lookup: lookup,
		dialer: &net.Dialer{Timeout: maxTimeout, Control: controlCheck},
	}
}

// DialContext dials addr after rejecting blocked IP literals and hostnames where ANY resolved address is
// blocked (strict policy: a mixed answer is treated as a rebinding/smuggling attempt).
func (g *dialGuard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if isLiteral, litErr := checkLiteral(host); isLiteral {
		if litErr != nil {
			return nil, litErr
		}
		return g.dialer.DialContext(ctx, network, addr)
	}
	ips, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			return nil, errBlocked
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := g.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

// newProbeClient builds the hardened probe client: no env proxies, no keep-alives, strict TLS
// verification, no redirects, no cookie jar, and bounded response headers.
func newProbeClient(g *dialGuard) *http.Client {
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            g.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    maxTimeout,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
		ResponseHeaderTimeout:  maxTimeout,
		ExpectContinueTimeout:  time.Second,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
