package widgets

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Target kinds accepted by POST /v1/probe.
const (
	KindHTTP = "http"
	KindAPI  = "api"
)

// Result states returned per target.
const (
	StateOnline   = "online"
	StateOffline  = "offline"
	StateDegraded = "degraded"
)

// Error classes: a fixed enum; raw error text, URLs, hosts, or IPs are never exposed.
const (
	ErrClassDNS            = "dns"
	ErrClassConnect        = "connect"
	ErrClassTimeout        = "timeout"
	ErrClassTLS            = "tls"
	ErrClassStatusMismatch = "status_mismatch"
	ErrClassBlocked        = "blocked"
	ErrClassInvalid        = "invalid"
	ErrClassOther          = "other"
)

const (
	minTimeout     = 1000 * time.Millisecond
	maxTimeout     = 10000 * time.Millisecond
	defaultTimeout = 3000 * time.Millisecond
	// overallSlack is added to the largest per-target timeout to form the per-request deadline.
	overallSlack = 2 * time.Second
	// maxParallel bounds concurrent probes per request.
	maxParallel = 8

	httpBodyLimit = 4 << 10
	apiBodyLimit  = 64 << 10
)

// healthyStatuses are the lowercase JSON "status" values treated as healthy for kind=api.
var healthyStatuses = map[string]bool{"ok": true, "up": true, "healthy": true, "pass": true, "passing": true}

// Target is one probe request entry.
type Target struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	URL            string `json:"url"`
	ExpectedStatus int    `json:"expected_status"`
	TimeoutMS      int    `json:"timeout_ms"`
}

// Result is one probe outcome; ErrorClass is "" for online and degraded results.
type Result struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int64  `json:"latency_ms"`
	ErrorClass string `json:"error_class"`
	CheckedAt  string `json:"checked_at"`
}

// clampTimeout maps timeout_ms onto [1000, 10000] ms, with 0 meaning the 3000 ms default.
func clampTimeout(ms int) time.Duration {
	if ms == 0 {
		return defaultTimeout
	}
	d := time.Duration(ms) * time.Millisecond
	if d < minTimeout {
		return minTimeout
	}
	if d > maxTimeout {
		return maxTimeout
	}
	return d
}

// probeAll probes targets with at most maxParallel in flight and returns results in input order.
func (m *Module) probeAll(ctx context.Context, targets []Target) []Result {
	results := make([]Result, len(targets))
	if len(targets) == 0 {
		return results
	}
	longest := time.Duration(0)
	for _, t := range targets {
		if d := clampTimeout(t.TimeoutMS); d > longest {
			longest = d
		}
	}
	ctx, cancel := context.WithTimeout(ctx, longest+overallSlack)
	defer cancel()

	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for i, t := range targets {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			results[i] = m.offline(t.ID, classifyError(ctx.Err()))
			continue
		}
		wg.Add(1)
		go func(i int, t Target) {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = m.probeOne(ctx, t)
		}(i, t)
	}
	wg.Wait()
	return results
}

func (m *Module) offline(id, class string) Result {
	return Result{ID: id, State: StateOffline, ErrorClass: class, CheckedAt: m.checkedAt()}
}

func (m *Module) checkedAt() string {
	return m.now().UTC().Format(time.RFC3339)
}

// probeOne runs a single target probe. It never returns response bodies or raw error text.
func (m *Module) probeOne(ctx context.Context, t Target) Result {
	if ValidateTargetURL(t.URL) != nil {
		return m.offline(t.ID, ErrClassInvalid)
	}
	u, err := url.Parse(t.URL)
	if err != nil {
		return m.offline(t.ID, ErrClassInvalid)
	}
	if _, litErr := checkLiteral(u.Hostname()); litErr != nil {
		return m.offline(t.ID, ErrClassBlocked)
	}
	expected := t.ExpectedStatus
	if expected == 0 {
		expected = http.StatusOK
	}
	pctx, cancel := context.WithTimeout(ctx, clampTimeout(t.TimeoutMS))
	defer cancel()

	start := time.Now()
	var status int
	var body []byte
	if t.Kind == KindAPI {
		status, body, err = m.fetch(pctx, http.MethodGet, u, apiBodyLimit)
	} else {
		status, _, err = m.fetch(pctx, http.MethodHead, u, 0)
		if err == nil && (status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented) {
			status, _, err = m.fetch(pctx, http.MethodGet, u, httpBodyLimit)
		}
	}
	res := Result{ID: t.ID, HTTPStatus: status, LatencyMS: time.Since(start).Milliseconds(), CheckedAt: m.checkedAt()}
	switch {
	case err != nil:
		res.State, res.ErrorClass = StateOffline, classifyError(err)
	case status != expected:
		res.State, res.ErrorClass = StateOffline, ErrClassStatusMismatch
	case t.Kind == KindAPI && reportsUnhealthy(body):
		res.State = StateDegraded
	default:
		res.State = StateOnline
	}
	return res
}

// fetch performs one request and reads at most limit body bytes (none when limit <= 0). For kind=api the
// bytes are returned for status inspection only; they never leave the module.
func (m *Module) fetch(ctx context.Context, method string, u *url.URL, limit int64) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "synapse-widgets/"+m.version)
	req.Header.Set("Accept", "application/json, */*;q=0.5")
	resp, err := m.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if limit <= 0 {
		return resp.StatusCode, nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// reportsUnhealthy reports whether body is a JSON object whose string "status" field is not a healthy value.
func reportsUnhealthy(body []byte) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return false
	}
	raw, ok := obj["status"]
	if !ok {
		return false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	return !healthyStatuses[strings.ToLower(strings.TrimSpace(s))]
}

// classifyError maps a probe error onto the fixed error-class enum.
func classifyError(err error) string {
	if err == nil {
		return ""
	}
	var dnsErr *net.DNSError
	var recErr tls.RecordHeaderError
	var certErr *tls.CertificateVerificationError
	var alertErr tls.AlertError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	var netErr net.Error
	var opErr *net.OpError
	switch {
	case errors.Is(err, errBlocked):
		return ErrClassBlocked
	case errors.As(err, &dnsErr):
		return ErrClassDNS
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrClassTimeout
	case errors.Is(err, http.ErrSchemeMismatch), errors.As(err, &recErr), errors.As(err, &certErr), errors.As(err, &alertErr),
		errors.As(err, &unknownAuth), errors.As(err, &hostErr), errors.As(err, &invalidErr):
		return ErrClassTLS
	case errors.Is(err, context.Canceled):
		return ErrClassOther
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return ErrClassConnect
	}
	return ErrClassOther
}
