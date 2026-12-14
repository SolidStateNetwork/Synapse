// Package probeguard provides shared, stdlib-only probe network policy, not module wire types.
package probeguard

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const MaxURLLength = 2048

// Error strings retain the original widgets behavior; callers expose only fixed classes.
var ErrBlocked = errors.New("widgets: target address is blocked")
var ErrInvalidURL = errors.New("widgets: invalid target url")

// IsBlockedIP rejects unspecified, multicast, link-local, broadcast and malformed IPs.
// Loopback and private destinations remain allowed for internal monitoring.
func IsBlockedIP(ip net.IP) bool {
	if len(ip) != net.IPv4len && len(ip) != net.IPv6len {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	switch {
	case ip.IsUnspecified(), ip.IsMulticast(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsInterfaceLocalMulticast(), ip.Equal(net.IPv4bcast):
		return true
	}
	return false
}

// ValidateTargetURL checks HTTP(S) syntax without network I/O or echoing input.
func ValidateTargetURL(raw string) error {
	if raw == "" || len(raw) > MaxURLLength {
		return ErrInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ErrInvalidURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrInvalidURL
	}
	if !u.IsAbs() || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return ErrInvalidURL
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return ErrInvalidURL
		}
	}
	return nil
}

// CheckLiteral rejects blocked literals and all zoned IPv6 literals.
func CheckLiteral(host string) (bool, error) {
	if i := strings.IndexByte(host, '%'); i >= 0 {
		if net.ParseIP(host[:i]) != nil {
			return true, ErrBlocked
		}
		return false, nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false, nil
	}
	if IsBlockedIP(ip) {
		return true, ErrBlocked
	}
	return true, nil
}

// ControlCheck rechecks the actual address immediately before connect(2).
func ControlCheck(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrBlocked
	}
	ip := net.ParseIP(host)
	if ip == nil || IsBlockedIP(ip) {
		return ErrBlocked
	}
	return nil
}

func DefaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

func NewDialer() *net.Dialer {
	return &net.Dialer{Timeout: 10 * time.Second, Control: ControlCheck}
}

// DialContext rejects a DNS answer if any address is blocked, then dials the
// checked literal addresses, retaining the dial-time Control check.
func DialContext(
	ctx context.Context,
	network, addr string,
	lookup func(context.Context, string) ([]net.IP, error),
	dialer *net.Dialer,
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if literal, err := CheckLiteral(host); literal {
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, addr)
	}
	if lookup == nil {
		lookup = DefaultLookup
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			return nil, ErrBlocked
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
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
