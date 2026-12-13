package widgets

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestIsBlockedIP(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"169.254.169.254", true},
		{"169.254.0.1", true},
		{"0.0.0.0", true},
		{"::", true},
		{"fe80::1", true},
		{"febf::1", true},
		{"224.0.0.1", true},
		{"239.255.255.250", true},
		{"ff02::1", true},
		{"ff01::1", true},
		{"ff0e::1", true},
		{"255.255.255.255", true},
		{"::ffff:169.254.169.254", true},
		{"::ffff:0.0.0.0", true},
		{"::ffff:224.0.0.1", true},
		{"127.0.0.1", false},
		{"::1", false},
		{"192.0.2.10", false},
		{"198.51.100.7", false},
		{"203.0.113.200", false},
		{"::ffff:127.0.0.1", false},
		{"fec0::1", false},
	}
	for _, tc := range cases {
		t.Run(tc.ip, func(t *testing.T) {
			ip := net.ParseIP(tc.ip)
			if ip == nil {
				t.Fatalf("bad fixture %q", tc.ip)
			}
			if got := IsBlockedIP(ip); got != tc.blocked {
				t.Fatalf("IsBlockedIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
			}
			if v4 := ip.To4(); v4 != nil && IsBlockedIP(v4) != tc.blocked {
				t.Fatalf("IsBlockedIP(4-byte %s) disagrees", tc.ip)
			}
		})
	}
	for _, bad := range []net.IP{nil, {}, {1, 2, 3}, make(net.IP, 5)} {
		if !IsBlockedIP(bad) {
			t.Fatalf("malformed IP %v must be blocked", []byte(bad))
		}
	}
}

func TestValidateTargetURL(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		valid bool
	}{
		{"http", "http://app.example.com/health", true},
		{"https with port", "https://app.example.com:8443/", true},
		{"uppercase scheme", "HTTPS://app.example.com/", true},
		{"ipv4 literal", "http://127.0.0.1:8080/", true},
		{"ipv6 literal", "http://[::1]:8080/", true},
		{"query and fragment", "http://app.example.com/x?y=1#z", true},
		{"max length", "http://app.example.com/" + strings.Repeat("a", MaxURLLength-len("http://app.example.com/")), true},
		{"too long", "http://app.example.com/" + strings.Repeat("a", MaxURLLength), false},
		{"empty", "", false},
		{"userinfo", "http://user:pass@app.example.com/", false},
		{"user only", "http://user@app.example.com/", false},
		{"empty userinfo", "http://@app.example.com/", false},
		{"ftp", "ftp://app.example.com/", false},
		{"file", "file:///etc/passwd", false},
		{"javascript", "javascript:alert(1)", false},
		{"gopher", "gopher://app.example.com/", false},
		{"relative", "/health", false},
		{"scheme relative", "//app.example.com/", false},
		{"opaque", "http:app.example.com", false},
		{"no host", "http:///path", false},
		{"port only", "http://:8080/", false},
		{"port zero", "http://app.example.com:0/", false},
		{"port too high", "http://app.example.com:65536/", false},
		{"port non numeric", "http://app.example.com:abc/", false},
		{"control char", "http://app.example.com/\x7f\n", false},
		{"space in host", "http://app example.com/", false},
		{"bad escape", "http://app.example.com/%zz", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTargetURL(tc.raw)
			if (err == nil) != tc.valid {
				t.Fatalf("ValidateTargetURL(%q) err=%v, want valid=%v", tc.raw, err, tc.valid)
			}
			if err != nil && tc.raw != "" && strings.Contains(err.Error(), tc.raw) {
				t.Fatal("validation error must not echo the URL")
			}
		})
	}
}

func TestCheckLiteral(t *testing.T) {
	cases := []struct {
		host    string
		literal bool
		blocked bool
	}{
		{"127.0.0.1", true, false},
		{"::1", true, false},
		{"169.254.169.254", true, true},
		{"fe80::1%eth0", true, true},
		{"::1%lo", true, true},
		{"app.example.com", false, false},
		{"weird%zone", false, false},
	}
	for _, tc := range cases {
		lit, err := checkLiteral(tc.host)
		if lit != tc.literal || (err != nil) != tc.blocked {
			t.Fatalf("checkLiteral(%q) = %v, %v", tc.host, lit, err)
		}
	}
}

func TestControlCheckRechecksConnectAddress(t *testing.T) {
	for addr, wantBlocked := range map[string]bool{
		"127.0.0.1:80":                false,
		"[::1]:443":                   false,
		"203.0.113.5:80":              false,
		"169.254.169.254:80":          true,
		"[fe80::1%eth0]:80":           true,
		"[::ffff:169.254.169.254]:80": true,
		"0.0.0.0:80":                  true,
		"no-port":                     true,
		"app.example.com:80":          true,
	} {
		err := controlCheck("tcp", addr, nil)
		if (err != nil) != wantBlocked {
			t.Fatalf("controlCheck(%q) = %v, want blocked=%v", addr, err, wantBlocked)
		}
		if err != nil && !errors.Is(err, errBlocked) {
			t.Fatalf("controlCheck(%q) must return errBlocked, got %v", addr, err)
		}
	}
}

func TestDialGuardDirectPaths(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, closedPort, _ := net.SplitHostPort(closed.Addr().String())
	_ = closed.Close()

	g := newDialGuard(func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "multi.example.com":
			// The first address cannot be dialed over tcp4, the second accepts: the guard must fall through.
			return []net.IP{net.ParseIP("::1"), net.ParseIP("127.0.0.1")}, nil
		case "fail.example.com":
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		}
		return nil, errors.New("lookup failure")
	})
	ctx := context.Background()

	if _, err := g.DialContext(ctx, "tcp", "missing-port"); err == nil {
		t.Fatal("expected split error")
	}
	if _, err := g.DialContext(ctx, "tcp", "[fe80::1]:80"); !errors.Is(err, errBlocked) {
		t.Fatalf("expected blocked literal, got %v", err)
	}
	conn, err := g.DialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("expected literal dial success, got %v", err)
	}
	_ = conn.Close()
	conn, err = g.DialContext(ctx, "tcp4", net.JoinHostPort("multi.example.com", port))
	if err != nil {
		t.Fatalf("expected resolved dial success, got %v", err)
	}
	_ = conn.Close()
	if _, err := g.DialContext(ctx, "tcp", net.JoinHostPort("fail.example.com", closedPort)); classifyError(err) != ErrClassConnect {
		t.Fatalf("expected connect error, got %v", err)
	}
	if _, err := g.DialContext(ctx, "tcp", "other.example.com:80"); classifyError(err) != ErrClassOther {
		t.Fatalf("expected generic lookup error to classify as other, got %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.DialContext(cancelled, "tcp", net.JoinHostPort("fail.example.com", closedPort)); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}

func TestDefaultLookupHandlesLiteralWithoutNetwork(t *testing.T) {
	ips, err := defaultLookup(context.Background(), "127.0.0.1")
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("defaultLookup literal = %v, %v", ips, err)
	}
	if g := newDialGuard(nil); g.lookup == nil || g.dialer.Control == nil {
		t.Fatal("dial guard must default lookup and install the Control hook")
	}
}

func TestProbeClientHardening(t *testing.T) {
	c := newProbeClient(newDialGuard(nil))
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport")
	}
	if tr.Proxy != nil || !tr.DisableKeepAlives || tr.TLSClientConfig == nil || tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("transport not hardened: %+v", tr)
	}
	if c.Jar != nil || c.CheckRedirect == nil || !errors.Is(c.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
		t.Fatal("client must not follow redirects or keep cookies")
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestClassifyError(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("wrapped: %w", errBlocked), ErrClassBlocked},
		{&net.OpError{Op: "dial", Err: errBlocked}, ErrClassBlocked},
		{&net.DNSError{Err: "no such host", Name: "app.example.com"}, ErrClassDNS},
		{context.DeadlineExceeded, ErrClassTimeout},
		{timeoutErr{}, ErrClassTimeout},
		{tls.RecordHeaderError{Msg: "bad"}, ErrClassTLS},
		{&tls.CertificateVerificationError{Err: errors.New("x")}, ErrClassTLS},
		{tls.AlertError(42), ErrClassTLS},
		{fmt.Errorf("get: %w", http.ErrSchemeMismatch), ErrClassTLS},
		{x509.UnknownAuthorityError{}, ErrClassTLS},
		{x509.HostnameError{Host: "app.example.com"}, ErrClassTLS},
		{x509.CertificateInvalidError{}, ErrClassTLS},
		{&net.OpError{Op: "dial", Err: errors.New("refused")}, ErrClassConnect},
		{&net.OpError{Op: "read", Err: errors.New("reset")}, ErrClassOther},
		{context.Canceled, ErrClassOther},
		{errors.New("anything"), ErrClassOther},
	}
	for _, tc := range cases {
		if got := classifyError(tc.err); got != tc.want {
			t.Fatalf("classifyError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
