package probeguard

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		blocked   bool
	}{
		{"metadata", "169.254.169.254", true}, {"mapped", "::ffff:169.254.169.254", true},
		{"unspecified", "::", true}, {"multicast", "224.0.0.1", true},
		{"link-local", "fe80::1", true}, {"broadcast", "255.255.255.255", true},
		{"loopback", "127.0.0.1", false}, {"documentation", "192.0.2.1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if IsBlockedIP(net.ParseIP(tc.raw)) != tc.blocked {
				t.Fatal("policy mismatch")
			}
		})
	}
	if !IsBlockedIP(nil) {
		t.Fatal("nil must fail closed")
	}
	for _, raw := range []string{"", "ftp://example.com", "http://user@example.com", "http:///x", "http://example.com:0", "http://example.com:65536", "http://example.com:abc", "http://example.com/%zz", strings.Repeat("x", MaxURLLength+1)} {
		if ValidateTargetURL(raw) == nil {
			t.Fatalf("accepted invalid URL %q", raw)
		}
	}
	if ValidateTargetURL("https://example.com:443/x") != nil {
		t.Fatal("valid URL rejected")
	}
	for _, host := range []string{"::1%lo", "169.254.169.254"} {
		if _, err := CheckLiteral(host); !errors.Is(err, ErrBlocked) {
			t.Fatal("literal not blocked")
		}
	}
	if literal, err := CheckLiteral("example.com"); literal || err != nil {
		t.Fatal("hostname treated as literal")
	}
	if literal, err := CheckLiteral("name%zone"); literal || err != nil {
		t.Fatal("nonliteral zone mismatch")
	}
	for _, address := range []string{"missing-port", "example.com:80", "0.0.0.0:80"} {
		if ControlCheck("tcp", address, nil) == nil {
			t.Fatal("unsafe connect address")
		}
	}
	if ControlCheck("tcp", "127.0.0.1:80", nil) != nil {
		t.Fatal("loopback blocked")
	}
}

func TestDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	dialer := NewDialer()
	for _, host := range []string{"127.0.0.1", "example.com"} {
		conn, err := DialContext(t.Context(), "tcp", net.JoinHostPort(host, port), func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }, dialer)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	for _, tc := range []struct {
		name string
		ips  []net.IP
		err  error
	}{
		{name: "empty"}, {name: "lookup", err: errors.New("lookup")},
		{name: "mixed", ips: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("169.254.0.1")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DialContext(t.Context(), "tcp", "example.com:80", func(context.Context, string) ([]net.IP, error) { return tc.ips, tc.err }, dialer); err == nil {
				t.Fatal("unsafe dial accepted")
			}
		})
	}
	if _, err := DialContext(t.Context(), "tcp", "missing-port", nil, dialer); err == nil {
		t.Fatal("missing port accepted")
	}
	if _, err := DialContext(t.Context(), "tcp", "[fe80::1]:80", nil, dialer); !errors.Is(err, ErrBlocked) {
		t.Fatal("blocked literal dialed")
	}
	ips, err := DefaultLookup(t.Context(), "127.0.0.1")
	if err != nil || len(ips) != 1 {
		t.Fatal("literal lookup failed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := DialContext(ctx, "tcp", "example.com:80", func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }, dialer); err == nil {
		t.Fatal("cancelled dial succeeded")
	}
}
