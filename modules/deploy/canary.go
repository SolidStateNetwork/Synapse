package deploy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

// Fixed error_class values returned by POST /v1/probe-canary.
const (
	ProbeErrNone             = ""
	ProbeErrInvalidTarget    = "invalid_target"
	ProbeErrBlockedAddress   = "blocked_address"
	ProbeErrRedirectBlocked  = "redirect_blocked"
	ProbeErrTimeout          = "timeout"
	ProbeErrTLS              = "tls_error"
	ProbeErrNetwork          = "network_error"
	ProbeErrUnexpectedStatus = "unexpected_status"
	ProbeErrBodyMismatch     = "body_mismatch"
	ProbeErrLatencyExceeded  = "latency_exceeded"

	discardRedirectLimit = 4 << 10
)

// ProbeCanaryRequest is the JSON payload accepted by POST /v1/probe-canary.
type ProbeCanaryRequest struct {
	URL                  string `json:"url"`
	Method               string `json:"method,omitempty"`
	ExpectedStatus       int    `json:"expected_status,omitempty"`
	ExpectedBodyContains string `json:"expected_body_contains,omitempty"`
	TimeoutMS            int    `json:"timeout_ms,omitempty"`
	MaxLatencyMS         int64  `json:"max_latency_ms,omitempty"`
	SampleCount          int    `json:"sample_count,omitempty"`
}

// ProbeCanaryResponse is the sanitized result returned by POST /v1/probe-canary.
type ProbeCanaryResponse struct {
	OK                   bool   `json:"ok"`
	Passed               bool   `json:"passed"`
	SamplesAttempted     int    `json:"samples_attempted"`
	SamplesPassed        int    `json:"samples_passed"`
	LastStatusCode       int    `json:"last_status_code"`
	MaxObservedLatencyMS int64  `json:"max_observed_latency_ms"`
	ErrorClass           string `json:"error_class"`
	RecommendRollback    bool   `json:"recommend_rollback"`
}

func (e *Engine) handleProbeCanary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req ProbeCanaryRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, ProbeCanary(r.Context(), req, e.lookup))
}

// ProbeCanary executes an SSRF-guarded HTTP(S) canary probe using internal/probeguard.
func ProbeCanary(ctx context.Context, req ProbeCanaryRequest, lookup LookupFunc) ProbeCanaryResponse {
	return probeCanaryWithRoots(ctx, req, lookup, nil)
}

func probeCanaryWithRoots(ctx context.Context, req ProbeCanaryRequest, lookup LookupFunc, rootCAs *x509.CertPool) ProbeCanaryResponse {
	if hasControlOrInvalidUTF8(req.URL) || probeguard.ValidateTargetURL(req.URL) != nil {
		return failedProbe(0, 0, 0, 0, ProbeErrInvalidTarget)
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	} else if method != http.MethodGet && method != http.MethodHead {
		return failedProbe(0, 0, 0, 0, ProbeErrInvalidTarget)
	}
	expectedStatus := req.ExpectedStatus
	if expectedStatus == 0 {
		expectedStatus = defaultExpectedStatus
	} else if expectedStatus < 100 || expectedStatus > 599 {
		return failedProbe(0, 0, 0, 0, ProbeErrInvalidTarget)
	}
	if req.TimeoutMS < 0 || req.SampleCount < 0 || req.MaxLatencyMS < 0 {
		return failedProbe(0, 0, 0, 0, ProbeErrInvalidTarget)
	}
	if req.ExpectedBodyContains != "" {
		if !utf8.ValidString(req.ExpectedBodyContains) || strings.ContainsRune(req.ExpectedBodyContains, 0) || utf8.RuneCountInString(req.ExpectedBodyContains) > maxExpectedBodyRunes {
			return failedProbe(0, 0, 0, 0, ProbeErrInvalidTarget)
		}
	}

	parsed, err := url.Parse(req.URL)
	if err != nil {
		return failedProbe(0, 0, 0, 0, ProbeErrInvalidTarget)
	}
	if _, err := probeguard.CheckLiteral(parsed.Hostname()); err != nil {
		return failedProbe(0, 0, 0, 0, ProbeErrBlockedAddress)
	}

	timeout := clampProbeTimeout(req.TimeoutMS)
	samples := clampSampleCount(req.SampleCount)
	resolvedLookup := lookup
	if resolvedLookup == nil {
		resolvedLookup = probeguard.DefaultLookup
	}
	dialer := probeguard.NewDialer()

	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(dCtx context.Context, network, addr string) (net.Conn, error) {
			return probeguard.DialContext(dCtx, network, addr, resolvedLookup, dialer)
		},
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
			RootCAs:            rootCAs,
		},
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	attempted := 0
	passed := 0
	lastStatus := 0
	var maxLatency int64

	for range samples {
		attempted++
		sampleCtx, cancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		httpReq, reqErr := http.NewRequestWithContext(sampleCtx, method, req.URL, nil)
		if reqErr != nil {
			cancel()
			return failedProbe(attempted, passed, lastStatus, maxLatency, ProbeErrInvalidTarget)
		}
		httpReq.Header.Set("User-Agent", "synapse-deploy/"+ModuleVersion)

		resp, doErr := client.Do(httpReq)
		if doErr != nil {
			cancel()
			return failedProbe(attempted, passed, lastStatus, maxLatency, classifyProbeError(doErr))
		}

		lastStatus = resp.StatusCode
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardRedirectLimit))
			_ = resp.Body.Close()
			cancel()
			return failedProbe(attempted, passed, lastStatus, maxLatency, ProbeErrRedirectBlocked)
		}

		var body []byte
		var readErr error
		if method == http.MethodGet {
			body, readErr = io.ReadAll(io.LimitReader(resp.Body, MaxProbeBodyBytes))
		} else {
			_, readErr = io.Copy(io.Discard, io.LimitReader(resp.Body, discardRedirectLimit))
		}
		_ = resp.Body.Close()
		elapsed := time.Since(start).Milliseconds()
		cancel()

		if elapsed > maxLatency {
			maxLatency = elapsed
		}
		if readErr != nil {
			return failedProbe(attempted, passed, lastStatus, maxLatency, classifyProbeError(readErr))
		}
		if resp.StatusCode != expectedStatus {
			return failedProbe(attempted, passed, lastStatus, maxLatency, ProbeErrUnexpectedStatus)
		}
		if req.ExpectedBodyContains != "" && !strings.Contains(string(body), req.ExpectedBodyContains) {
			return failedProbe(attempted, passed, lastStatus, maxLatency, ProbeErrBodyMismatch)
		}
		if req.MaxLatencyMS > 0 && elapsed > req.MaxLatencyMS {
			return failedProbe(attempted, passed, lastStatus, maxLatency, ProbeErrLatencyExceeded)
		}
		passed++
	}

	return ProbeCanaryResponse{
		OK:                   true,
		Passed:               true,
		SamplesAttempted:     attempted,
		SamplesPassed:        passed,
		LastStatusCode:       lastStatus,
		MaxObservedLatencyMS: maxLatency,
		ErrorClass:           ProbeErrNone,
		RecommendRollback:    false,
	}
}

func clampProbeTimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return defaultProbeTimeoutMS * time.Millisecond
	case ms < minProbeTimeoutMS:
		return minProbeTimeoutMS * time.Millisecond
	case ms > maxProbeTimeoutMS:
		return maxProbeTimeoutMS * time.Millisecond
	default:
		return time.Duration(ms) * time.Millisecond
	}
}

func clampSampleCount(count int) int {
	switch {
	case count == 0:
		return defaultSampleCount
	case count > maxSampleCount:
		return maxSampleCount
	default:
		return count
	}
}

func failedProbe(attempted, passed, status int, maxLatency int64, errClass string) ProbeCanaryResponse {
	return ProbeCanaryResponse{
		OK:                   true,
		Passed:               false,
		SamplesAttempted:     attempted,
		SamplesPassed:        passed,
		LastStatusCode:       status,
		MaxObservedLatencyMS: maxLatency,
		ErrorClass:           errClass,
		RecommendRollback:    true,
	}
}

func classifyProbeError(err error) string {
	var netErr net.Error
	var certErr *tls.CertificateVerificationError
	var recordErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var authErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	switch {
	case errors.Is(err, probeguard.ErrInvalidURL):
		return ProbeErrInvalidTarget
	case errors.Is(err, probeguard.ErrBlocked):
		return ProbeErrBlockedAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ProbeErrTimeout
	case errors.As(err, &certErr), errors.As(err, &recordErr), errors.As(err, &alertErr), errors.As(err, &authErr), errors.As(err, &hostErr), errors.As(err, &invalidErr), errors.Is(err, http.ErrSchemeMismatch):
		return ProbeErrTLS
	default:
		return ProbeErrNetwork
	}
}
