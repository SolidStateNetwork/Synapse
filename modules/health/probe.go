package health

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	KindHTTP               = "http"
	KindTCP                = "tcp"
	KindTLS                = "tls"
	StateUp                = "up"
	StateDown              = "down"
	StateDegraded          = "degraded"
	ErrClassDNS            = "dns"
	ErrClassConnect        = "connect"
	ErrClassTimeout        = "timeout"
	ErrClassTLS            = "tls"
	ErrClassStatusMismatch = "status_mismatch"
	ErrClassBlocked        = "blocked"
	ErrClassInvalid        = "invalid"
	ErrClassOther          = "other"
)

type Target struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Target         string `json:"target"`
	ExpectedStatus int    `json:"expected_status"`
	TimeoutMS      int    `json:"timeout_ms"`
	CertWarnDays   []int  `json:"cert_warn_days"`
}

type Result struct {
	ID           string `json:"id"`
	State        string `json:"state"`
	LatencyMS    int64  `json:"latency_ms"`
	HTTPStatus   int    `json:"http_status"`
	ErrorClass   string `json:"error_class"`
	CertDaysLeft *int   `json:"cert_days_left"`
	NotAfter     string `json:"not_after,omitempty"`
	CheckedAt    string `json:"checked_at"`
}

func clampTimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return 3 * time.Second
	case ms < 1000:
		return time.Second
	case ms > 10000:
		return 10 * time.Second
	}
	return time.Duration(ms) * time.Millisecond
}

// probeAll preserves input order and joins all workers before returning. Slots
// are shared across requests, so concurrent batches cannot bypass the limit.
func (m *Module) probeAll(ctx context.Context, targets []Target) []Result {
	results := make([]Result, len(targets))
	longest := time.Duration(0)
	for _, t := range targets {
		if d := clampTimeout(t.TimeoutMS); d > longest {
			longest = d
		}
	}
	ctx, cancel := context.WithTimeout(ctx, longest+2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, t := range targets {
		select {
		case m.slots <- struct{}{}:
			wg.Add(1)
			go func(i int, t Target) {
				defer wg.Done()
				defer func() { <-m.slots }()
				results[i] = m.probeOne(ctx, t)
			}(i, t)
		case <-ctx.Done():
			results[i] = m.failed(t.ID, classifyError(ctx.Err()))
		}
	}
	wg.Wait()
	return results
}

func (m *Module) failed(id, class string) Result {
	return Result{ID: id, State: StateDown, ErrorClass: class, CheckedAt: m.now().UTC().Format(time.RFC3339)}
}

func (m *Module) probeOne(ctx context.Context, t Target) Result {
	host, err := targetHost(t)
	if err != nil {
		return m.failed(t.ID, ErrClassInvalid)
	}
	if _, err := probeguard.CheckLiteral(host); err != nil {
		return m.failed(t.ID, ErrClassBlocked)
	}
	ctx, cancel := context.WithTimeout(ctx, clampTimeout(t.TimeoutMS))
	defer cancel()
	start := time.Now()
	res := Result{ID: t.ID, State: StateUp}
	switch t.Kind {
	case KindHTTP:
		res.HTTPStatus, err = m.probeHTTP(ctx, t)
	case KindTCP, KindTLS:
		var conn net.Conn
		conn, err = m.dial(ctx, "tcp", t.Target)
		if err == nil {
			defer conn.Close()
			if t.Kind == KindTLS {
				secure := tls.Client(conn, m.tlsConfig(host))
				defer secure.Close()
				err = secure.HandshakeContext(ctx)
				if err == nil {
					expiry := secure.ConnectionState().PeerCertificates[0].NotAfter
					res.NotAfter = expiry.UTC().Format(time.RFC3339)
					days := int(expiry.Sub(m.now()) / (24 * time.Hour))
					res.CertDaysLeft = &days
					if days <= warningThreshold(t.CertWarnDays) {
						res.State = StateDegraded
					}
				}
			}
		}
	}
	if err != nil {
		res.State = StateDown
		res.ErrorClass = classifyError(err)
	}
	res.LatencyMS = time.Since(start).Milliseconds()
	res.CheckedAt = m.now().UTC().Format(time.RFC3339)
	return res
}

func targetHost(t Target) (string, error) {
	if t.Kind == KindHTTP {
		if err := probeguard.ValidateTargetURL(t.Target); err != nil {
			return "", err
		}
		u, _ := url.Parse(t.Target)
		return u.Hostname(), nil
	}
	if t.Kind != KindTCP && t.Kind != KindTLS {
		return "", probeguard.ErrInvalidURL
	}
	if len(t.Target) > probeguard.MaxURLLength {
		return "", probeguard.ErrInvalidURL
	}
	host, port, err := net.SplitHostPort(t.Target)
	if err != nil || host == "" || strings.ContainsAny(host, "/@?# \\") {
		return "", probeguard.ErrInvalidURL
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", probeguard.ErrInvalidURL
	}
	return host, nil
}

func warningThreshold(days []int) int {
	if len(days) == 0 {
		return 1
	}
	smallest := days[0]
	for _, d := range days[1:] {
		if d < smallest {
			smallest = d
		}
	}
	return smallest
}

func (m *Module) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return probeguard.DialContext(ctx, network, addr, m.lookup, probeguard.NewDialer())
}
func (m *Module) tlsConfig(host string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: m.roots, Time: m.now}
}

var errStatusMismatch = errors.New("unexpected HTTP status")

func (m *Module) probeHTTP(ctx context.Context, t Target) (int, error) {
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            m.dial,
		TLSClientConfig:        m.tlsConfig(""),
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	fetch := func(method string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, method, t.Target, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("User-Agent", "synapse-health/"+m.version)
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		if method == http.MethodGet {
			_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		}
		return resp.StatusCode, err
	}
	status, err := fetch(http.MethodHead)
	if err == nil && (status == 405 || status == 501) {
		status, err = fetch(http.MethodGet)
	}
	expected := t.ExpectedStatus
	if expected == 0 {
		expected = 200
	}
	if err == nil && status != expected {
		err = errStatusMismatch
	}
	return status, err
}

func classifyError(err error) string {
	if err == nil {
		return ""
	}
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var ne net.Error
	var op *net.OpError
	switch {
	case errors.Is(err, probeguard.ErrBlocked):
		return ErrClassBlocked
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return ErrClassTimeout
	case errors.As(err, &dns):
		return ErrClassDNS
	case errors.As(err, &cert), errors.As(err, &record), errors.As(err, &alert), errors.As(err, &authority), errors.As(err, &hostname), errors.As(err, &invalid), errors.Is(err, http.ErrSchemeMismatch):
		return ErrClassTLS
	case errors.Is(err, errStatusMismatch):
		return ErrClassStatusMismatch
	case errors.As(err, &op) && op.Op == "dial":
		return ErrClassConnect
	default:
		return ErrClassOther
	}
}
