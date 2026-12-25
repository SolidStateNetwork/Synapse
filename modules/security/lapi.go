package security

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

// Supported CrowdSec LAPI endpoint selectors.
const (
	LAPIEndpointBoth      = "both"
	LAPIEndpointDecisions = "decisions"
	LAPIEndpointAlerts    = "alerts"
)

// Fixed 10-value error_class enum returned by POST /v1/lapi-status.
const (
	LAPIErrNone            = ""
	LAPIErrInvalidTarget   = "invalid_target"
	LAPIErrBlockedAddress  = "blocked_address"
	LAPIErrAuth            = "auth_error"
	LAPIErrRedirectBlocked = "redirect_blocked"
	LAPIErrTimeout         = "timeout"
	LAPIErrDNS             = "dns"
	LAPIErrTLS             = "tls"
	LAPIErrUpstream        = "upstream_error"
	LAPIErrBadResponse     = "bad_response"

	defaultLAPITimeoutMS = 5000
	minLAPITimeoutMS     = 1000
	maxLAPITimeoutMS     = 15000
	discardErrorBodyCap  = 4 << 10
)

// LAPIStatusRequest is the JSON payload accepted by POST /v1/lapi-status.
type LAPIStatusRequest struct {
	BaseURL    string `json:"base_url"`
	AuthScheme string `json:"auth_scheme,omitempty"`
	AuthToken  string `json:"auth_token,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	TimeoutMS  int    `json:"timeout_ms,omitempty"`
}

// LAPISummary holds strictly aggregate, IP-free metrics from a reachable CrowdSec LAPI.
type LAPISummary struct {
	ActiveDecisions   int `json:"active_decisions"`
	BanDecisions      int `json:"ban_decisions"`
	CaptchaDecisions  int `json:"captcha_decisions"`
	AlertCount        int `json:"alert_count"`
	RemediationAlerts int `json:"remediation_alerts"`
}

// LAPIStatusResponse is the sanitized result returned by POST /v1/lapi-status.
type LAPIStatusResponse struct {
	OK         bool         `json:"ok"`
	Endpoint   string       `json:"endpoint"`
	Reachable  bool         `json:"reachable"`
	HTTPStatus int          `json:"http_status"`
	LatencyMS  int64        `json:"latency_ms"`
	ErrorClass string       `json:"error_class"`
	Summary    *LAPISummary `json:"summary,omitempty"`
}

func (e *Engine) handleLAPIStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req LAPIStatusRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, checkLAPIStatusWithVersion(r.Context(), req, e.lookup, e.version, nil))
}

// CheckLAPIStatus performs an SSRF-guarded read-only GET inspection of CrowdSec LAPI.
func CheckLAPIStatus(ctx context.Context, req LAPIStatusRequest, lookup LookupFunc) LAPIStatusResponse {
	return checkLAPIStatusWithVersion(ctx, req, lookup, ModuleVersion, nil)
}

func checkLAPIStatusWithRoots(ctx context.Context, req LAPIStatusRequest, lookup LookupFunc, rootCAs *x509.CertPool) LAPIStatusResponse {
	return checkLAPIStatusWithVersion(ctx, req, lookup, ModuleVersion, rootCAs)
}

func checkLAPIStatusWithVersion(ctx context.Context, req LAPIStatusRequest, lookup LookupFunc, version string, rootCAs *x509.CertPool) LAPIStatusResponse {
	endpoint, paths, ok := resolveLAPIEndpoint(req.Endpoint)
	if !ok {
		return failedLAPI("", 0, 0, LAPIErrInvalidTarget)
	}

	// Copy token to mutable byte slice and clear on exit (note: Go encoding/json strings remain GC-managed).
	tokenBuf := []byte(req.AuthToken)
	defer clear(tokenBuf)

	if hasControlOrInvalidUTF8(req.BaseURL) || probeguard.ValidateTargetURL(req.BaseURL) != nil {
		return failedLAPI(endpoint, 0, 0, LAPIErrInvalidTarget)
	}
	parsed, err := url.Parse(req.BaseURL)
	if err != nil || !isStrictBaseURL(parsed) {
		return failedLAPI(endpoint, 0, 0, LAPIErrInvalidTarget)
	}

	authScheme := strings.ToLower(strings.TrimSpace(req.AuthScheme))
	if authScheme == "" {
		authScheme = "api_key"
	}
	if !validateLAPIAuth(authScheme, parsed, tokenBuf) {
		return failedLAPI(endpoint, 0, 0, LAPIErrInvalidTarget)
	}
	if req.TimeoutMS < 0 {
		return failedLAPI(endpoint, 0, 0, LAPIErrInvalidTarget)
	}
	if _, err := probeguard.CheckLiteral(parsed.Hostname()); err != nil {
		return failedLAPI(endpoint, 0, 0, LAPIErrBlockedAddress)
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return failedLAPI(endpoint, 0, 0, LAPIErrBlockedAddress)
	}

	timeout := clampLAPITimeout(req.TimeoutMS)
	resolvedLookup := lookup
	if resolvedLookup == nil {
		resolvedLookup = probeguard.DefaultLookup
	}
	if parsed.Scheme == "http" {
		baseLookup := resolvedLookup
		resolvedLookup = func(lCtx context.Context, host string) ([]net.IP, error) {
			ips, lErr := baseLookup(lCtx, host)
			if lErr != nil {
				return nil, lErr
			}
			for _, ip := range ips {
				if !isLoopbackIP(ip) {
					return nil, probeguard.ErrBlocked
				}
			}
			return ips, nil
		}
	}

	dialer := probeguard.NewDialer()
	dialer.Timeout = timeout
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
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
		DisableCompression:     true,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Single shared total deadline across all probed LAPI endpoints.
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	summary := &LAPISummary{}
	lastStatus := http.StatusOK
	start := time.Now()
	for _, p := range paths {
		status, errClass := fetchLAPIEndpoint(reqCtx, client, parsed, p, authScheme, tokenBuf, version, summary)
		if errClass != LAPIErrNone {
			return failedLAPI(endpoint, status, time.Since(start).Milliseconds(), errClass)
		}
		lastStatus = status
	}

	return LAPIStatusResponse{
		OK:         true,
		Endpoint:   endpoint,
		Reachable:  true,
		HTTPStatus: lastStatus,
		LatencyMS:  time.Since(start).Milliseconds(),
		ErrorClass: LAPIErrNone,
		Summary:    summary,
	}
}

func fetchLAPIEndpoint(ctx context.Context, client *http.Client, base *url.URL, path, authScheme string, tokenBuf []byte, version string, summary *LAPISummary) (int, string) {
	target := *base
	target.Path = path
	target.RawPath = ""
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return 0, LAPIErrInvalidTarget
	}
	httpReq.Header.Set("User-Agent", "synapse-security/"+version)
	switch authScheme {
	case "api_key":
		httpReq.Header.Set("X-Api-Key", string(tokenBuf))
	case "bearer":
		httpReq.Header.Set("Authorization", "Bearer "+string(tokenBuf))
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return 0, classifyLAPIError(err)
	}
	defer resp.Body.Close()

	status := resp.StatusCode
	if status < 200 || status >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardErrorBodyCap))
		switch {
		case status >= 300 && status < 400:
			return status, LAPIErrRedirectBlocked
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return status, LAPIErrAuth
		case status >= 500:
			return status, LAPIErrUpstream
		default:
			return status, LAPIErrBadResponse
		}
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxLAPIBodyBytes+1))
	if readErr != nil {
		return status, classifyLAPIError(readErr)
	}
	if len(body) > MaxLAPIBodyBytes {
		return status, LAPIErrBadResponse
	}
	if !parseLAPIPayload(path, body, summary) {
		return status, LAPIErrBadResponse
	}
	return status, LAPIErrNone
}

func parseLAPIPayload(path string, body []byte, summary *LAPISummary) bool {
	switch path {
	case "/v1/decisions":
		var decisions []*struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(body, &decisions); err != nil {
			return false
		}
		for _, d := range decisions {
			if d == nil {
				continue
			}
			summary.ActiveDecisions++
			switch strings.ToLower(strings.TrimSpace(d.Type)) {
			case "ban":
				summary.BanDecisions++
			case "captcha":
				summary.CaptchaDecisions++
			}
		}
		return true
	case "/v1/alerts":
		var alerts []*struct {
			Remediation bool `json:"remediation"`
		}
		if err := json.Unmarshal(body, &alerts); err != nil {
			return false
		}
		for _, a := range alerts {
			if a == nil {
				continue
			}
			summary.AlertCount++
			if a.Remediation {
				summary.RemediationAlerts++
			}
		}
		return true
	default:
		return false
	}
}

func resolveLAPIEndpoint(raw string) (string, []string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", LAPIEndpointBoth:
		return LAPIEndpointBoth, []string{"/v1/decisions", "/v1/alerts"}, true
	case LAPIEndpointDecisions:
		return LAPIEndpointDecisions, []string{"/v1/decisions"}, true
	case LAPIEndpointAlerts:
		return LAPIEndpointAlerts, []string{"/v1/alerts"}, true
	default:
		return "", nil, false
	}
}

func isStrictBaseURL(u *url.URL) bool {
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return false
	}
	if strings.Contains(u.Hostname(), "%") {
		return false
	}
	return u.Path == "" || u.Path == "/"
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Is4In6() || addr.Zone() != "" {
		return false
	}
	return addr == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || addr == netip.IPv6Loopback()
}

// isLoopbackIP accepts IPv4/IPv6 loopback addresses (including Go's 16-byte
// representation of 127.0.0.1 returned by net.ParseIP and pure-Go DNS).
func isLoopbackIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	addr, ok := netip.AddrFromSlice(ip)
	return ok && addr.IsLoopback()
}

func validateLAPIAuth(scheme string, u *url.URL, tokenBuf []byte) bool {
	if hasControlOrInvalidUTF8Bytes(tokenBuf) {
		return false
	}
	switch scheme {
	case "none":
		return len(tokenBuf) == 0
	case "api_key", "bearer":
		if len(bytes.TrimSpace(tokenBuf)) == 0 || bytes.IndexFunc(tokenBuf, unicode.IsSpace) >= 0 {
			return false
		}
		return u.Scheme != "http" || isLoopbackHost(u.Hostname())
	default:
		return false
	}
}

func clampLAPITimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return defaultLAPITimeoutMS * time.Millisecond
	case ms < minLAPITimeoutMS:
		return minLAPITimeoutMS * time.Millisecond
	case ms > maxLAPITimeoutMS:
		return maxLAPITimeoutMS * time.Millisecond
	default:
		return time.Duration(ms) * time.Millisecond
	}
}

func failedLAPI(endpoint string, status int, latency int64, errClass string) LAPIStatusResponse {
	return LAPIStatusResponse{
		OK:         true,
		Endpoint:   endpoint,
		Reachable:  false,
		HTTPStatus: status,
		LatencyMS:  latency,
		ErrorClass: errClass,
	}
}

func classifyLAPIError(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var recordErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var authErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	switch {
	case errors.Is(err, probeguard.ErrInvalidURL):
		return LAPIErrInvalidTarget
	case errors.Is(err, probeguard.ErrBlocked):
		return LAPIErrBlockedAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return LAPIErrTimeout
	case errors.As(err, &dnsErr):
		return LAPIErrDNS
	case errors.As(err, &certErr), errors.As(err, &recordErr), errors.As(err, &alertErr), errors.As(err, &authErr), errors.As(err, &hostErr), errors.As(err, &invalidErr), errors.Is(err, http.ErrSchemeMismatch):
		return LAPIErrTLS
	default:
		return LAPIErrUpstream
	}
}
