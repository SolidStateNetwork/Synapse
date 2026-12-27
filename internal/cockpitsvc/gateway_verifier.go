package cockpitsvc

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

var (
	errGatewayRedirect = errors.New("redirects disabled")
	modelIDRe          = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,96}$`)
)

// GatewayVerifierConfig allows deterministic DNS/dial injection in unit tests.
type GatewayVerifierConfig struct {
	Lookup func(ctx context.Context, host string) ([]net.IP, error)
	Now    func() time.Time
}

// ValidateGatewayBaseURL validates an optional LiteLLM/Bifrost base URL without echoing it.
func ValidateGatewayBaseURL(raw string, allowLoopbackHTTP bool) (*url.URL, bool, error) {
	if hasControlOrInvalidUTF8(raw) {
		return nil, false, ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed != raw {
		return nil, false, ErrInvalidInput
	}
	if err := probeguard.ValidateTargetURL(trimmed); err != nil {
		return nil, false, ErrInvalidInput
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, false, ErrInvalidInput
	}
	if u.Fragment != "" || u.RawFragment != "" || u.RawQuery != "" || u.ForceQuery || u.User != nil {
		return nil, false, ErrInvalidInput
	}
	host := u.Hostname()
	if strings.Contains(host, "%") || strings.EqualFold(host, "localhost.") {
		return nil, false, ErrInvalidInput
	}
	if parsed, pErr := netip.ParseAddr(host); pErr == nil {
		if parsed.Is4In6() || parsed.Zone() != "" {
			return nil, false, ErrInvalidInput
		}
		if probeguard.IsBlockedIP(net.ParseIP(host)) {
			return nil, false, probeguard.ErrBlocked
		}
	}
	isLocalName := strings.EqualFold(host, "localhost")
	isStrictLoopbackLiteral := host == "127.0.0.1" || host == "::1"
	requireLoopback := isLocalName

	switch u.Scheme {
	case "https":
		// HTTPS allows private RFC1918/ULA per probeguard; localhost must still resolve to loopback only.
	case "http":
		if !allowLoopbackHTTP || (!isStrictLoopbackLiteral && !isLocalName) {
			return nil, false, ErrInvalidInput
		}
		requireLoopback = true
	default:
		return nil, false, ErrInvalidInput
	}
	return u, requireLoopback, nil
}

func isStrictLoopbackIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok || !addr.IsLoopback() {
		return false
	}
	if addr.Is4() {
		return addr == netip.AddrFrom4([4]byte{127, 0, 0, 1})
	}
	return addr == netip.IPv6Loopback()
}

func isAllowedGatewayIP(ip net.IP, requireLoopback bool) bool {
	if probeguard.IsBlockedIP(ip) {
		return false
	}
	if requireLoopback {
		return isStrictLoopbackIP(ip)
	}
	return true
}

func newGatewayHTTPClient(
	timeout time.Duration,
	requireLoopback bool,
	lookup func(context.Context, string) ([]net.IP, error),
) *http.Client {
	if lookup == nil {
		lookup = probeguard.DefaultLookup
	}
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return probeguard.ErrBlocked
			}
			parsed, pErr := netip.ParseAddr(host)
			if pErr != nil || parsed.Is4In6() || parsed.Zone() != "" {
				return probeguard.ErrBlocked
			}
			ip := net.IP(parsed.AsSlice())
			if !isAllowedGatewayIP(ip, requireLoopback) {
				return probeguard.ErrBlocked
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, probeguard.ErrBlocked
			}
			if parsedAddr, pErr := netip.ParseAddr(host); pErr == nil {
				if parsedAddr.Is4In6() || parsedAddr.Zone() != "" {
					return nil, probeguard.ErrBlocked
				}
				ip := net.IP(parsedAddr.AsSlice())
				if !isAllowedGatewayIP(ip, requireLoopback) {
					return nil, probeguard.ErrBlocked
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(parsedAddr.String(), port))
			}
			ips, err := lookup(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			for _, ip := range ips {
				// Unmap 16-byte v4-in-v6 slices returned by net.IPv4 / LookupIP before loopback checks.
				if !isAllowedGatewayIP(ip, requireLoopback) {
					return nil, probeguard.ErrBlocked
				}
			}
			var lastErr error
			for _, ip := range ips {
				target := ip
				if v4 := ip.To4(); v4 != nil {
					target = v4
				}
				conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(target.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
				if ctx.Err() != nil {
					break
				}
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errGatewayRedirect
		},
	}
}

// ProbeGateway performs read-only GET /health and GET /v1/models checks against an
// optional LiteLLM or Bifrost gateway. APIKey bytes are always cleared before return.
func ProbeGateway(ctx context.Context, req GatewayProbeRequest, cfg GatewayVerifierConfig) GatewayProbeResult {
	if req.APIKey != nil {
		defer clear(req.APIKey)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	start := nowFn()
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	res := GatewayProbeResult{
		Kind:     kind,
		ModelIDs: []string{},
	}
	if kind != GatewayKindLiteLLM && kind != GatewayKindBifrost {
		res.ErrorClass = ErrClassInvalidRequest
		return res
	}
	baseURL, requireLoopback, err := ValidateGatewayBaseURL(req.BaseURL, req.AllowLoopbackHTTP)
	if err != nil {
		if errors.Is(err, probeguard.ErrBlocked) {
			res.ErrorClass = ErrClassBlockedAddress
		} else {
			res.ErrorClass = ErrClassInvalidTarget
		}
		return res
	}
	timeoutMS := req.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = DefaultGatewayTimeout
	}
	if timeoutMS < MinGatewayTimeoutMS {
		timeoutMS = MinGatewayTimeoutMS
	}
	if timeoutMS > MaxGatewayTimeoutMS {
		timeoutMS = MaxGatewayTimeoutMS
	}
	client := newGatewayHTTPClient(time.Duration(timeoutMS)*time.Millisecond, requireLoopback, cfg.Lookup)
	baseStr := strings.TrimRight(baseURL.String(), "/")

	healthCode, _, hClass := doGatewayGET(ctx, client, baseStr+"/health", req.APIKey)
	res.HealthStatus = healthCode
	if hClass != "" {
		res.ErrorClass = hClass
		res.LatencyMS = max(0, nowFn().Sub(start).Milliseconds())
		return res
	}
	res.Reachable = true
	if healthCode < 200 || healthCode >= 300 {
		res.ErrorClass = classifyHTTPStatus(healthCode)
		res.LatencyMS = max(0, nowFn().Sub(start).Milliseconds())
		return res
	}

	modelsCode, body, mClass := doGatewayGET(ctx, client, baseStr+"/v1/models", req.APIKey)
	res.ModelsStatus = modelsCode
	res.LatencyMS = max(0, nowFn().Sub(start).Milliseconds())
	if mClass != "" {
		res.ErrorClass = mClass
		return res
	}
	if modelsCode < 200 || modelsCode >= 300 {
		res.ErrorClass = classifyHTTPStatus(modelsCode)
		return res
	}

	ids, count, ok := parseSanitizedModelIDs(body)
	if !ok {
		res.ErrorClass = ErrClassBadResponse
		return res
	}
	res.ModelCount = count
	res.ModelIDs = ids
	res.OK = true
	return res
}

func doGatewayGET(ctx context.Context, client *http.Client, target string, apiKey []byte) (int, []byte, string) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, ErrClassInvalidTarget
	}
	httpReq.Header.Set("Accept", "application/json")
	if len(apiKey) > 0 {
		trimmed := strings.TrimSpace(string(apiKey))
		if trimmed != "" {
			if hasControlOrInvalidUTF8(trimmed) {
				return 0, nil, ErrClassInvalidRequest
			}
			httpReq.Header.Set("Authorization", "Bearer "+trimmed)
		}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return 0, nil, classifyTransportErr(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, nil, ErrClassRedirectBlocked
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxGatewayRespBytes+1))
	if err != nil {
		return resp.StatusCode, nil, classifyTransportErr(err)
	}
	if len(data) > MaxGatewayRespBytes {
		return resp.StatusCode, nil, ErrClassResponseTooLarge
	}
	return resp.StatusCode, data, ""
}

func classifyHTTPStatus(code int) string {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrClassAuthError
	case code == http.StatusTooManyRequests:
		return ErrClassRateLimited
	case code >= 300 && code < 400:
		return ErrClassRedirectBlocked
	default:
		return ErrClassUpstreamError
	}
}

func classifyTransportErr(err error) string {
	if errors.Is(err, errGatewayRedirect) {
		return ErrClassRedirectBlocked
	}
	if errors.Is(err, probeguard.ErrBlocked) {
		return ErrClassBlockedAddress
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrClassTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrClassTimeout
	}
	var tlsErr *tls.RecordHeaderError
	if errors.As(err, &tlsErr) || strings.Contains(strings.ToLower(err.Error()), "x509:") || strings.Contains(strings.ToLower(err.Error()), "tls:") {
		return ErrClassTLSError
	}
	return ErrClassUpstreamError
}

func parseSanitizedModelIDs(body []byte) ([]string, int, bool) {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
		return nil, 0, false
	}
	seen := make(map[string]struct{}, len(payload.Data))
	ids := make([]string, 0, min(len(payload.Data), MaxModelIDs))
	for _, entry := range payload.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" || hasControlOrInvalidUTF8(id) || !modelIDRe.MatchString(id) || containsSecretPattern(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	total := len(ids)
	if len(ids) > MaxModelIDs {
		ids = ids[:MaxModelIDs]
	}
	return ids, total, true
}
