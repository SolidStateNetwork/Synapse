package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

const (
	// DefaultGatewayDebugTimeout bounds read-only core-gateway /api/v1/nodes probes on /api/v2/debug.
	DefaultGatewayDebugTimeout = 2500 * time.Millisecond
	// MaxGatewayDebugBodyBytes caps core-gateway /api/v1/nodes probe payloads at 256 KiB.
	MaxGatewayDebugBodyBytes = 256 << 10

	stage3RedactedSecret = "[REDACTED_SECRET]"
	stage3RedactedPath   = "[REDACTED_PATH]"
	stage3RedactedURL    = "[REDACTED_URL]"
	stage3RedactedIP     = "[REDACTED_IP]"
)

var (
	stage3PEMBlockPattern = regexp.MustCompile(`(?s)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----.*?-----[E]ND (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	stage3PEMLinePattern  = regexp.MustCompile(`-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	stage3BearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	stage3SynTokPattern   = regexp.MustCompile(`\bsyn_[A-Za-z0-9._~+/=-]{6,}`)
	stage3GHTokPattern    = regexp.MustCompile(`\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)
	stage3SKTokPattern    = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b`)
	stage3KVSecretPattern = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|([^\s&"',;}\]]+))`)
	stage3URLPattern      = regexp.MustCompile(`(?i)\b(?:https?|ssh|file|wss?)://[^\s"'<>]+`)
	stage3WinPathPattern  = regexp.MustCompile(`[A-Za-z]:[\\/][^\s"'),;<>]*`)
	stage3UnixPathPattern = regexp.MustCompile(`(^|[\s"'=(])(/(?:var|etc|opt|home|root|tmp|usr|srv|mnt|run|proc|sys|dev|data|Users|private)(?:/[^\s"'),;<>]*)?)`)
)

// GatewayDebugStatus reports sanitized core-gateway reachability without URLs, tokens, paths, or node IPs.
type GatewayDebugStatus struct {
	Configured     bool   `json:"configured"`
	Reachable      bool   `json:"reachable"`
	ConnectedNodes int    `json:"connected_nodes"`
	ErrorClass     string `json:"error_class,omitempty"`
}

// GatewayDebugProber inspects optional core-gateway reachability read-only.
type GatewayDebugProber interface {
	ProbeDebug(ctx context.Context) GatewayDebugStatus
}

// HTTPGatewayDebugProberConfig configures read-only GET <BaseURL>/api/v1/nodes diagnostics probing.
type HTTPGatewayDebugProberConfig struct {
	BaseURL     string
	TokenGetter func() (string, error)
	HTTPClient  *http.Client
}

// HTTPGatewayDebugProber queries core-gateway GET /api/v1/nodes with redirects disabled and a 2.5s/256KiB cap.
type HTTPGatewayDebugProber struct {
	configured  bool
	endpointURL string
	tokenGetter func() (string, error)
	client      *http.Client
}

// NewHTTPGatewayDebugProber constructs a redirect-disabled, timeout-bounded HTTPGatewayDebugProber.
func NewHTTPGatewayDebugProber(cfg HTTPGatewayDebugProberConfig) *HTTPGatewayDebugProber {
	rawURL := strings.TrimSpace(cfg.BaseURL)
	if rawURL == "" || strings.EqualFold(rawURL, "off") || strings.EqualFold(rawURL, "none") {
		return &HTTPGatewayDebugProber{configured: false}
	}
	parsed, err := url.Parse(rawURL)
	isHTTP := parsed != nil && (parsed.Scheme == "http" || parsed.Scheme == "https")
	hasCredsOrParams := parsed != nil && (parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "")
	if err != nil || !isHTTP || parsed.Host == "" || hasCredsOrParams {
		return &HTTPGatewayDebugProber{configured: false}
	}

	timeout := DefaultGatewayDebugTimeout
	var transport http.RoundTripper
	if cfg.HTTPClient != nil {
		transport = cfg.HTTPClient.Transport
		if cfg.HTTPClient.Timeout > 0 && cfg.HTTPClient.Timeout < timeout {
			timeout = cfg.HTTPClient.Timeout
		}
	}
	if transport == nil {
		transport = cloneNoProxyTransport()
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &HTTPGatewayDebugProber{
		configured:  true,
		endpointURL: strings.TrimRight(parsed.String(), "/") + "/api/v1/nodes",
		tokenGetter: cfg.TokenGetter,
		client:      client,
	}
}

// ProbeDebug executes a read-only GET /api/v1/nodes probe and returns only node count and sanitized error_class.
func (p *HTTPGatewayDebugProber) ProbeDebug(ctx context.Context) GatewayDebugStatus {
	if p == nil || !p.configured || p.endpointURL == "" {
		return GatewayDebugStatus{Configured: false, Reachable: false, ErrorClass: "unconfigured"}
	}
	if p.tokenGetter == nil {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "token_unavailable"}
	}
	tok, err := p.tokenGetter()
	tok = strings.TrimSpace(tok)
	if err != nil || tok == "" {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "token_unavailable"}
	}

	reqCtx, cancel := context.WithTimeout(ctx, DefaultGatewayDebugTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.endpointURL, nil)
	if err != nil {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "unconfigured"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(projects.InternalTokenHeader, tok)

	resp, err := p.client.Do(req)
	if err != nil {
		if isTimeoutErr(err) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "timeout"}
		}
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "unreachable"}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "unauthorized"}
	}
	if resp.StatusCode != http.StatusOK {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "http_error"}
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxGatewayDebugBodyBytes+1))
	if err != nil {
		if isTimeoutErr(err) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "timeout"}
		}
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "decode_error"}
	}
	if len(raw) > MaxGatewayDebugBodyBytes {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "decode_error"}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "decode_error"}
	}

	var env struct {
		Nodes *[]struct {
			Online *bool `json:"online"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil || env.Nodes == nil {
		return GatewayDebugStatus{Configured: true, Reachable: false, ErrorClass: "decode_error"}
	}
	connected := 0
	for _, n := range *env.Nodes {
		if n.Online == nil || *n.Online {
			connected++
		}
	}
	return GatewayDebugStatus{Configured: true, Reachable: true, ConnectedNodes: connected}
}

func isTimeoutErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func scrubStage3Secrets(raw string) string {
	if raw == "" {
		return ""
	}
	valid := strings.ToValidUTF8(raw, "\uFFFD")
	valid = stage3PEMBlockPattern.ReplaceAllString(valid, stage3RedactedSecret)
	valid = stage3PEMLinePattern.ReplaceAllString(valid, stage3RedactedSecret)
	valid = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(valid)
	valid = stage3BearerPattern.ReplaceAllString(valid, "Bearer "+stage3RedactedSecret)
	valid = stage3SynTokPattern.ReplaceAllString(valid, stage3RedactedSecret)
	valid = stage3GHTokPattern.ReplaceAllString(valid, stage3RedactedSecret)
	valid = stage3SKTokPattern.ReplaceAllString(valid, stage3RedactedSecret)
	return replaceStage3KVSecrets(valid)
}

func replaceStage3KVSecrets(text string) string {
	var out strings.Builder
	rem := text
	for len(rem) > 0 {
		loc := stage3KVSecretPattern.FindStringSubmatchIndex(rem)
		if loc == nil {
			out.WriteString(rem)
			break
		}
		prefix, delim, key, sep := rem[:loc[0]], rem[loc[2]:loc[3]], rem[loc[4]:loc[5]], rem[loc[6]:loc[7]]
		switch {
		case loc[8] >= 0:
			out.WriteString(prefix + delim + key + sep + `"` + stage3RedactedSecret + `"`)
		case loc[10] >= 0:
			out.WriteString(prefix + delim + key + sep + `'` + stage3RedactedSecret + `'`)
		default:
			val := rem[loc[12]:loc[13]]
			if strings.EqualFold(val, "true") || strings.EqualFold(val, "false") || strings.EqualFold(val, "null") || strings.EqualFold(val, "none") || val == stage3RedactedSecret {
				out.WriteString(rem[:loc[1]])
			} else {
				out.WriteString(prefix + delim + key + sep + stage3RedactedSecret)
			}
		}
		rem = rem[loc[1]:]
	}
	return out.String()
}

func scrubDebugText(raw string, knownPaths []string) string {
	if raw == "" {
		return ""
	}
	out := raw
	if len(knownPaths) > 0 {
		sorted := make([]string, 0, len(knownPaths))
		seen := make(map[string]bool, len(knownPaths))
		for _, p := range knownPaths {
			if p != "" && !seen[p] {
				seen[p] = true
				sorted = append(sorted, p)
			}
		}
		sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
		for _, p := range sorted {
			out = strings.ReplaceAll(out, p, stage3RedactedPath)
		}
	}
	out = scrubStage3Secrets(out)
	out = stage3URLPattern.ReplaceAllString(out, stage3RedactedURL)
	out = stage3WinPathPattern.ReplaceAllString(out, stage3RedactedPath)
	out = stage3UnixPathPattern.ReplaceAllString(out, "${1}"+stage3RedactedPath)
	return redactIPLiterals(out)
}

func redactIPLiterals(s string) string {
	parts := strings.Fields(s)
	if len(parts) == 0 {
		return strings.TrimSpace(s)
	}
	for i, tok := range parts {
		lead := 0
		for lead < len(tok) && strings.ContainsRune(`"'<(,;`, rune(tok[lead])) {
			lead++
		}
		trail := len(tok)
		for trail > lead && strings.ContainsRune(`"'>),;.`, rune(tok[trail-1])) {
			trail--
		}
		core := tok[lead:trail]
		if isIPOrHostPortLiteral(core) {
			parts[i] = tok[:lead] + stage3RedactedIP + tok[trail:]
		}
	}
	return strings.Join(parts, " ")
}

func isIPOrHostPortLiteral(candidate string) bool {
	if candidate == "" {
		return false
	}
	if net.ParseIP(candidate) != nil {
		return true
	}
	if host, _, err := net.SplitHostPort(candidate); err == nil && net.ParseIP(host) != nil {
		return true
	}
	if host, _, ok := strings.Cut(candidate, "/"); ok && net.ParseIP(host) != nil {
		return true
	}
	return false
}

func cloneNoProxyTransport() *http.Transport {
	if def, ok := http.DefaultTransport.(*http.Transport); ok && def != nil {
		tr := def.Clone()
		tr.Proxy = nil
		return tr
	}
	return &http.Transport{Proxy: nil}
}
