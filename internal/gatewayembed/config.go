// Package gatewayembed provides opt-in in-process embedding of the Synapse
// mTLS 1.3 tunnel listener, split enrollment HTTP plane, and loopback-only
// authenticated control plane (ADR-042, R15).
package gatewayembed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	// DefaultEnrollListenAddr is the default public node-enrollment HTTP bind address.
	DefaultEnrollListenAddr = ":8081"
	// DefaultControlListenAddr is the default loopback-only control-plane HTTP bind address.
	DefaultControlListenAddr = "127.0.0.1:8082"
	// DefaultTunnelListenAddr is the default mTLS 1.3 + Yamux tunnel bind address.
	DefaultTunnelListenAddr = ":8443"

	// InternalTokenEnvVar matches SYNAPSE_INTERNAL_TOKEN used across Synapse components.
	InternalTokenEnvVar = "SYNAPSE_INTERNAL_TOKEN"
	// InternalTokenFilename is the 0600 shared internal control-plane token filename.
	InternalTokenFilename = ".synapse-internal.token"
	// MetricsTokenEnvVar gates GET /metrics on the enrollment listener (404 when unset).
	MetricsTokenEnvVar = "SYNAPSE_METRICS_TOKEN"

	// MinInternalTokenLength enforces the R15 32-character minimum for internal tokens.
	MinInternalTokenLength = 32
	// MaxTokenBytes caps accepted internal/metrics tokens before constant-time length comparison.
	MaxTokenBytes = 4096
	// MaxRequestBodyBytes caps JSON control and CSR request bodies at 64 KiB.
	MaxRequestBodyBytes = 64 << 10

	// DefaultCSRRateLimitPerMin caps POST /api/v1/bootstrap/csr per canonical client IP per minute.
	DefaultCSRRateLimitPerMin = 30
	// MaxCSRRateLimitPerMin bounds caller-supplied CSRRateLimitPerMin values.
	MaxCSRRateLimitPerMin = 600
	// DefaultCSRRateLimitWindow defines the sliding window for CSR bootstrap rate limiting.
	DefaultCSRRateLimitWindow = 60 * time.Second
	// DefaultCSRMaxRateBuckets caps in-memory IP bucket entries against memory DoS.
	DefaultCSRMaxRateBuckets = 1024
	// DefaultCSRMaxConcurrent caps simultaneous in-flight CSR bootstrap requests.
	DefaultCSRMaxConcurrent = 8
	// MaxCSRConcurrentCap bounds caller-supplied CSRMaxConcurrent values.
	MaxCSRConcurrentCap = 128

	// ServiceName identifies the embedded gateway runtime in /healthz and /metrics.
	ServiceName = "synapse-gatewayembed"
	// DefaultVersion is reported when Config.Version is empty.
	DefaultVersion = "v2.5.1"
	// RedactedTokenPrefix is returned on GET /api/v1/tokens without exposing secret bytes.
	RedactedTokenPrefix = "syn_join_..."

	defaultProjectID       = "default"
	defaultTokenTTLMinutes = 30
	maxTokenTTLMinutes     = 1440
	maxJoinTokenLen        = 256
	maxReasonLen           = 256
	internalTokenHeader    = "X-Synapse-Internal-Token"
	metricsTokenHeader     = "X-Synapse-Metrics-Token"
)

var (
	nodeIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	projectIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	serialHexPattern = regexp.MustCompile(`^[0-9a-fA-F]{1,64}$`)

	// ErrNonLoopbackControl indicates a non-loopback control bind address without opt-in override.
	ErrNonLoopbackControl = errors.New("gatewayembed: control listen address must bind to loopback (127.x.x.x or ::1)")
	// ErrInvalidConfig indicates missing or malformed Start configuration.
	ErrInvalidConfig = errors.New("gatewayembed: invalid configuration")
)

// Config configures Start for the embedded gateway listeners.
type Config struct {
	DataDir                 string
	EnrollListenAddr        string
	ControlListenAddr       string
	TunnelListenAddr        string
	MetricsToken            string
	Version                 string
	AllowNonLoopbackControl bool
	Hub                     *hub.Hub
	StartedAt               time.Time
	CSRRateLimitPerMin      int
	CSRMaxConcurrent        int
	Clock                   func() time.Time
}

// ValidateControlListenAddr enforces that addr binds strictly to a numeric loopback IP
// (rejecting wildcards, IPv4-mapped IPv6, DNS names, and non-loopback addresses).
func ValidateControlListenAddr(addr string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("%w: invalid address %q", ErrNonLoopbackControl, addr)
	}
	if port == "" {
		return fmt.Errorf("%w: missing port in %q", ErrNonLoopbackControl, addr)
	}
	if host == "" {
		return fmt.Errorf("%w: wildcard host forbidden", ErrNonLoopbackControl)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: host must be numeric loopback IP", ErrNonLoopbackControl)
	}
	if ip.Is4In6() || ip.Zone() != "" || !ip.IsLoopback() {
		return fmt.Errorf("%w: non-loopback, zoned, or IPv4-mapped address rejected", ErrNonLoopbackControl)
	}
	return nil
}

func formatLocalHTTPURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		if host == "" {
			return "http://" + net.JoinHostPort("127.0.0.1", port)
		}
		return "http://" + net.JoinHostPort(host, port)
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() {
		if ip.Is6() {
			return "http://" + net.JoinHostPort("::1", port)
		}
		return "http://" + net.JoinHostPort("127.0.0.1", port)
	}
	return "http://" + net.JoinHostPort(ip.String(), port)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func isPrintableNoWS(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func validNodeID(id string) bool {
	return nodeIDPattern.MatchString(id) && !strings.Contains(id, "..")
}

func validProjectID(id string) bool {
	return projectIDPattern.MatchString(id) && !strings.Contains(id, "..")
}

func validAutonomyTier(tier tunnelv1.AutonomyTier) bool {
	switch tier {
	case tunnelv1.Tier1Unleashed, tunnelv1.Tier2WorkspaceJail, tunnelv1.Tier3Supervised:
		return true
	default:
		return false
	}
}

func normalizeSerialHex(raw string) (string, error) {
	if hasControlChar(raw) {
		return "", errors.New("serial_hex must not contain control characters")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !serialHexPattern.MatchString(trimmed) {
		return "", errors.New("serial_hex must be 1..64 hexadecimal characters")
	}
	val, ok := new(big.Int).SetString(trimmed, 16)
	if !ok || val.Sign() <= 0 {
		return "", errors.New("serial_hex must be a positive hexadecimal value")
	}
	return strings.ToLower(val.Text(16)), nil
}

func validateReason(raw string) (string, error) {
	if len(raw) > maxReasonLen {
		return "", errors.New("reason exceeds maximum length")
	}
	if hasControlChar(raw) {
		return "", errors.New("reason must not contain control characters")
	}
	return strings.TrimSpace(raw), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeMethodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
		"ok":    false,
		"error": "method not allowed",
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) (int, error) {
	if r.Body == nil {
		return http.StatusBadRequest, errors.New("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return http.StatusRequestEntityTooLarge, errors.New("request body exceeds 64 KiB limit")
		}
		return http.StatusBadRequest, errors.New("failed to read request body")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return http.StatusBadRequest, errors.New("request body must not be empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return http.StatusBadRequest, errors.New("invalid JSON payload")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return http.StatusBadRequest, errors.New("request body must contain a single JSON object")
	}
	return 0, nil
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{
					"ok":    false,
					"error": "internal gateway error",
				})
			}
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
