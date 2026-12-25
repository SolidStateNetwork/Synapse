package edge

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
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

// Supported Class (c) edge adapter kinds.
const (
	AdapterTraefik = "traefik"
	AdapterNetBird = "netbird"
	AdapterAdGuard = "adguard"
	AdapterDNSAPI  = "dns_api"
)

// Fixed error_class values returned by POST /v1/adapter-status.
const (
	AdapterErrNone            = ""
	AdapterErrInvalidTarget   = "invalid_target"
	AdapterErrBlockedAddress  = "blocked_address"
	AdapterErrAuth            = "auth_error"
	AdapterErrRedirectBlocked = "redirect_blocked"
	AdapterErrTimeout         = "timeout"
	AdapterErrDNS             = "dns"
	AdapterErrTLS             = "tls"
	AdapterErrUpstream        = "upstream_error"
	AdapterErrBadResponse     = "bad_response"

	defaultAdapterTimeoutMS = 5000
	minAdapterTimeoutMS     = 1000
	maxAdapterTimeoutMS     = 15000
	discardRedirectLimit    = 4 << 10
)

// AdapterStatusRequest is the JSON payload accepted by POST /v1/adapter-status.
type AdapterStatusRequest struct {
	Kind         string `json:"kind"`
	BaseURL      string `json:"base_url"`
	AuthScheme   string `json:"auth_scheme,omitempty"`
	AuthToken    string `json:"auth_token,omitempty"`
	AuthUser     string `json:"auth_user,omitempty"`
	AuthPassword string `json:"auth_password,omitempty"`
	TimeoutMS    int    `json:"timeout_ms,omitempty"`
}

// AdapterSummary holds strictly secret-free aggregate metrics from a reachable adapter.
type AdapterSummary struct {
	RouterCount       *int  `json:"router_count,omitempty"`
	ServiceCount      *int  `json:"service_count,omitempty"`
	PeerTotal         *int  `json:"peer_total,omitempty"`
	PeerConnected     *int  `json:"peer_connected,omitempty"`
	ProtectionEnabled *bool `json:"protection_enabled,omitempty"`
	DNSRunning        *bool `json:"dns_running,omitempty"`
	ZoneCount         *int  `json:"zone_count,omitempty"`
}

// AdapterStatusResponse is the sanitized result returned by POST /v1/adapter-status.
type AdapterStatusResponse struct {
	OK         bool            `json:"ok"`
	Kind       string          `json:"kind,omitempty"`
	Reachable  bool            `json:"reachable"`
	HTTPStatus int             `json:"http_status"`
	LatencyMS  int64           `json:"latency_ms"`
	ErrorClass string          `json:"error_class"`
	Summary    *AdapterSummary `json:"summary,omitempty"`
}

func (e *Engine) handleAdapterStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req AdapterStatusRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, CheckAdapterStatus(r.Context(), req, e.lookup))
}

// CheckAdapterStatus performs an SSRF-guarded read-only status check on a Class (c) adapter.
func CheckAdapterStatus(ctx context.Context, req AdapterStatusRequest, lookup LookupFunc) AdapterStatusResponse {
	return checkAdapterStatusWithRoots(ctx, req, lookup, nil)
}

func checkAdapterStatusWithRoots(ctx context.Context, req AdapterStatusRequest, lookup LookupFunc, rootCAs *x509.CertPool) AdapterStatusResponse {
	kind, endpointPath, ok := adapterPathForKind(req.Kind)
	if !ok {
		return failedAdapter("", 0, 0, AdapterErrInvalidTarget)
	}

	tokenBuf := []byte(req.AuthToken)
	userBuf := []byte(req.AuthUser)
	passBuf := []byte(req.AuthPassword)
	defer clear(tokenBuf)
	defer clear(userBuf)
	defer clear(passBuf)

	if hasControlOrInvalidUTF8(req.BaseURL) || probeguard.ValidateTargetURL(req.BaseURL) != nil {
		return failedAdapter(kind, 0, 0, AdapterErrInvalidTarget)
	}
	parsed, err := url.Parse(req.BaseURL)
	if err != nil {
		return failedAdapter(kind, 0, 0, AdapterErrInvalidTarget)
	}
	if !isStrictBaseURL(parsed) {
		return failedAdapter(kind, 0, 0, AdapterErrInvalidTarget)
	}

	authScheme := strings.ToLower(strings.TrimSpace(req.AuthScheme))
	if !validateAdapterAuth(authScheme, parsed, tokenBuf, userBuf, passBuf) {
		return failedAdapter(kind, 0, 0, AdapterErrInvalidTarget)
	}
	if req.TimeoutMS < 0 {
		return failedAdapter(kind, 0, 0, AdapterErrInvalidTarget)
	}
	if _, err := probeguard.CheckLiteral(parsed.Hostname()); err != nil {
		return failedAdapter(kind, 0, 0, AdapterErrBlockedAddress)
	}

	timeout := clampAdapterTimeout(req.TimeoutMS)
	resolvedLookup := lookup
	if resolvedLookup == nil {
		resolvedLookup = probeguard.DefaultLookup
	}
	if parsed.Scheme == "http" && (authScheme == "bearer" || authScheme == "basic") {
		baseLookup := resolvedLookup
		resolvedLookup = func(lCtx context.Context, host string) ([]net.IP, error) {
			ips, err := baseLookup(lCtx, host)
			if err != nil {
				return nil, err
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
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	targetURL := *parsed
	targetURL.Path = endpointPath
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return failedAdapter(kind, 0, 0, AdapterErrInvalidTarget)
	}
	httpReq.Header.Set("User-Agent", "synapse-edge/"+ModuleVersion)
	applyAdapterAuth(httpReq, authScheme, tokenBuf, userBuf, passBuf)

	start := time.Now()
	resp, err := client.Do(httpReq)
	if err != nil {
		return failedAdapter(kind, 0, time.Since(start).Milliseconds(), classifyAdapterError(err))
	}
	defer resp.Body.Close()

	status := resp.StatusCode
	if status < 200 || status >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardRedirectLimit))
		errClass := AdapterErrBadResponse
		switch {
		case status >= 300 && status < 400:
			errClass = AdapterErrRedirectBlocked
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			errClass = AdapterErrAuth
		case status >= 500:
			errClass = AdapterErrUpstream
		}
		return failedAdapter(kind, status, time.Since(start).Milliseconds(), errClass)
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxAdapterBodyBytes+1))
	latency := time.Since(start).Milliseconds()
	if readErr != nil {
		return failedAdapter(kind, status, latency, classifyAdapterError(readErr))
	}
	if len(body) > MaxAdapterBodyBytes {
		return failedAdapter(kind, status, latency, AdapterErrBadResponse)
	}

	summary, ok := parseAdapterSummary(kind, body)
	if !ok {
		return failedAdapter(kind, status, latency, AdapterErrBadResponse)
	}
	return AdapterStatusResponse{
		OK:         true,
		Kind:       kind,
		Reachable:  true,
		HTTPStatus: status,
		LatencyMS:  latency,
		ErrorClass: AdapterErrNone,
		Summary:    summary,
	}
}

func adapterPathForKind(raw string) (string, string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AdapterTraefik:
		return AdapterTraefik, "/api/overview", true
	case AdapterNetBird:
		return AdapterNetBird, "/api/peers", true
	case AdapterAdGuard:
		return AdapterAdGuard, "/control/status", true
	case AdapterDNSAPI:
		return AdapterDNSAPI, "/v1/zones", true
	default:
		return "", "", false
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

func isLoopbackIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	addr, ok := netip.AddrFromSlice(ip)
	return ok && !addr.Is4In6() && addr.IsLoopback()
}

func validateAdapterAuth(scheme string, u *url.URL, tokenBuf, userBuf, passBuf []byte) bool {
	if hasControlOrInvalidUTF8(string(tokenBuf)) || hasControlOrInvalidUTF8(string(userBuf)) || hasControlOrInvalidUTF8(string(passBuf)) {
		return false
	}
	hasCreds := len(tokenBuf) > 0 || len(userBuf) > 0 || len(passBuf) > 0
	switch scheme {
	case "", "none":
		return !hasCreds
	case "bearer":
		if len(bytes.TrimSpace(tokenBuf)) == 0 || bytes.IndexFunc(tokenBuf, unicode.IsSpace) >= 0 || len(userBuf) > 0 || len(passBuf) > 0 {
			return false
		}
	case "basic":
		if len(bytes.TrimSpace(userBuf)) == 0 || bytes.ContainsRune(userBuf, ':') || len(bytes.TrimSpace(passBuf)) == 0 || len(tokenBuf) > 0 {
			return false
		}
	default:
		return false
	}
	return u.Scheme != "http" || isLoopbackHost(u.Hostname())
}

func applyAdapterAuth(req *http.Request, scheme string, tokenBuf, userBuf, passBuf []byte) {
	switch scheme {
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+string(tokenBuf))
	case "basic":
		raw := make([]byte, 0, len(userBuf)+1+len(passBuf))
		raw = append(raw, userBuf...)
		raw = append(raw, ':')
		raw = append(raw, passBuf...)
		encoded := base64.StdEncoding.EncodeToString(raw)
		clear(raw)
		req.Header.Set("Authorization", "Basic "+encoded)
	}
}

func clampAdapterTimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return defaultAdapterTimeoutMS * time.Millisecond
	case ms < minAdapterTimeoutMS:
		return minAdapterTimeoutMS * time.Millisecond
	case ms > maxAdapterTimeoutMS:
		return maxAdapterTimeoutMS * time.Millisecond
	default:
		return time.Duration(ms) * time.Millisecond
	}
}

func parseAdapterSummary(kind string, body []byte) (*AdapterSummary, bool) {
	switch kind {
	case AdapterTraefik:
		var raw struct {
			Routers  json.RawMessage `json:"routers"`
			Services json.RawMessage `json:"services"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, false
		}
		routers, ok := parseTotalOrInt(raw.Routers)
		services, ok2 := parseTotalOrInt(raw.Services)
		if !ok || !ok2 {
			return nil, false
		}
		return &AdapterSummary{RouterCount: &routers, ServiceCount: &services}, true
	case AdapterNetBird:
		var peers []struct {
			Connected bool `json:"connected"`
		}
		if err := json.Unmarshal(body, &peers); err != nil || peers == nil {
			return nil, false
		}
		total, connected := len(peers), 0
		for _, p := range peers {
			if p.Connected {
				connected++
			}
		}
		return &AdapterSummary{PeerTotal: &total, PeerConnected: &connected}, true
	case AdapterAdGuard:
		var st struct {
			ProtectionEnabled *bool `json:"protection_enabled"`
			Running           *bool `json:"running"`
		}
		if err := json.Unmarshal(body, &st); err != nil || st.ProtectionEnabled == nil || st.Running == nil {
			return nil, false
		}
		return &AdapterSummary{ProtectionEnabled: st.ProtectionEnabled, DNSRunning: st.Running}, true
	case AdapterDNSAPI:
		var arr []json.RawMessage
		if err := json.Unmarshal(body, &arr); err == nil && arr != nil {
			n := len(arr)
			return &AdapterSummary{ZoneCount: &n}, true
		}
		var wrapped struct {
			Zones []json.RawMessage `json:"zones"`
		}
		if err := json.Unmarshal(body, &wrapped); err != nil || wrapped.Zones == nil {
			return nil, false
		}
		n := len(wrapped.Zones)
		return &AdapterSummary{ZoneCount: &n}, true
	default:
		return nil, false
	}
}

func parseTotalOrInt(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var direct int
	if err := json.Unmarshal(raw, &direct); err == nil && direct >= 0 {
		return direct, true
	}
	var obj struct {
		Total *int `json:"total"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil || obj.Total == nil || *obj.Total < 0 {
		return 0, false
	}
	return *obj.Total, true
}

func failedAdapter(kind string, status int, latency int64, errClass string) AdapterStatusResponse {
	return AdapterStatusResponse{
		OK:         true,
		Kind:       kind,
		Reachable:  false,
		HTTPStatus: status,
		LatencyMS:  latency,
		ErrorClass: errClass,
	}
}

func classifyAdapterError(err error) string {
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
		return AdapterErrInvalidTarget
	case errors.Is(err, probeguard.ErrBlocked):
		return AdapterErrBlockedAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return AdapterErrTimeout
	case errors.As(err, &dnsErr):
		return AdapterErrDNS
	case errors.As(err, &certErr), errors.As(err, &recordErr), errors.As(err, &alertErr), errors.As(err, &authErr), errors.As(err, &hostErr), errors.As(err, &invalidErr), errors.Is(err, http.ErrSchemeMismatch):
		return AdapterErrTLS
	default:
		return AdapterErrUpstream
	}
}
