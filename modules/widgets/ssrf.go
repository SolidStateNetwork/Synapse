package widgets

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

// MaxURLLength is the maximum accepted length of a probe target URL.
const MaxURLLength = probeguard.MaxURLLength

var errBlocked = probeguard.ErrBlocked
var errInvalidURL = probeguard.ErrInvalidURL

// IsBlockedIP preserves the widgets policy through the shared stdlib guard.
func IsBlockedIP(ip net.IP) bool { return probeguard.IsBlockedIP(ip) }

// ValidateTargetURL validates syntax without network I/O or input disclosure.
func ValidateTargetURL(raw string) error { return probeguard.ValidateTargetURL(raw) }

func checkLiteral(host string) (bool, error) { return probeguard.CheckLiteral(host) }

func controlCheck(network, address string, conn syscall.RawConn) error {
	return probeguard.ControlCheck(network, address, conn)
}

func defaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	return probeguard.DefaultLookup(ctx, host)
}

// dialGuard retains the existing test seams while sharing the complete dial policy.
type dialGuard struct {
	lookup func(context.Context, string) ([]net.IP, error)
	dialer *net.Dialer
}

func newDialGuard(lookup func(context.Context, string) ([]net.IP, error)) *dialGuard {
	if lookup == nil {
		lookup = defaultLookup
	}
	return &dialGuard{lookup: lookup, dialer: probeguard.NewDialer()}
}

func (g *dialGuard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return probeguard.DialContext(ctx, network, addr, g.lookup, g.dialer)
}

// newProbeClient preserves the hardened widgets transport behavior.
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
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
