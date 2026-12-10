package modulecontract

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// CurrentContractMajor is the active module contract generation N (module.v1).
	CurrentContractMajor = 1
	// ContractV1 is the canonical string identifier for module contract v1.
	ContractV1 = "module.v1"

	// ModuleTokenHeader authenticates supervisor-to-module local requests (Section 8).
	ModuleTokenHeader = "X-Synapse-Module-Token"
	// IdempotencyKeyHeader carries the durable outbox idempotency key on event pushes (Section 5).
	IdempotencyKeyHeader = "X-Synapse-Idempotency-Key"

	// ModuleTokenEnvVar passes the per-process handshake token from supervisor to child process.
	ModuleTokenEnvVar = "SYNAPSE_MODULE_TOKEN"
	// ModuleVaultSubkeyEnvVar passes only the module's own derived HKDF subkey (hex) when granted.
	ModuleVaultSubkeyEnvVar = "SYNAPSE_MODULE_VAULT_SUBKEY"

	// TransportUnix indicates HTTP/1.1+JSON over a local 0600 Unix domain socket.
	TransportUnix = "unix"
	// TransportHTTP indicates HTTP/1.1+JSON over a 127.0.0.1 loopback TCP socket.
	TransportHTTP = "http"

	// RightEventsConsume grants permission to receive domain events from the Core outbox.
	RightEventsConsume = "events:consume"
	// RightNodesRead grants read-only access to node snapshots via Core routing.
	RightNodesRead = "nodes:read"
	// VaultSubkeyRightPrefix scopes HKDF Vault subkeys strictly to "vault:subkey:<module>".
	VaultSubkeyRightPrefix = "vault:subkey:"
	// StoreNamespaceRightPrefix scopes Store namespaces strictly to "store:namespace:<module>".
	StoreNamespaceRightPrefix = "store:namespace:"
)

var (
	moduleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

	// ErrInvalidContractVersion indicates a malformed contract_version string.
	ErrInvalidContractVersion = errors.New("modulecontract: invalid contract_version format")
	// ErrIncompatibleContract indicates a contract version outside Core's supported N / N-1 window.
	ErrIncompatibleContract = errors.New("modulecontract: incompatible contract_version (requires N or N-1)")
	// ErrInvalidManifest indicates missing or malformed required manifest fields.
	ErrInvalidManifest = errors.New("modulecontract: invalid module manifest")
	// ErrUnauthorizedRight indicates a module requested an unapproved or cross-module capability right.
	ErrUnauthorizedRight = errors.New("modulecontract: unauthorized or cross-module capability right")
)

// UIEntry describes a navigation or status-tile entry surfaced by a module in the embedded UI.
type UIEntry struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Route    string `json:"route"`
	Category string `json:"category,omitempty"`
}

// Manifest is the declarative payload returned by GET /manifest.
type Manifest struct {
	Name            string    `json:"name"`
	Version         string    `json:"version"`
	ContractVersion string    `json:"contract_version"`
	Rights          []string  `json:"rights"`
	UIEntries       []UIEntry `json:"ui_entries"`
}

// HealthResponse is returned by GET /healthz.
type HealthResponse struct {
	Status          string `json:"status"`
	Name            string `json:"name"`
	Version         string `json:"version"`
	ContractVersion string `json:"contract_version"`
	AckedEvents     int64  `json:"acked_events,omitempty"`
	HasVaultSubkey  bool   `json:"has_vault_subkey,omitempty"`
}

// EventEnvelope is the canonical JSON payload pushed by the Core outbox to POST /v1/events.
type EventEnvelope struct {
	EventID        int64           `json:"event_id"`
	TenantID       string          `json:"tenant_id"`
	Topic          string          `json:"topic"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        json.RawMessage `json:"payload"`
	CreatedAt      string          `json:"created_at"`
}

// EventAckResponse is returned by POST /v1/events when a module acknowledges an outbox event.
type EventAckResponse struct {
	OK             bool   `json:"ok"`
	Acked          bool   `json:"acked"`
	Deduplicated   bool   `json:"deduplicated"`
	EventID        int64  `json:"event_id"`
	IdempotencyKey string `json:"idempotency_key"`
	TotalUnique    int64  `json:"total_unique"`
}

// ParseContractVersion parses "module.v<N>" and returns N (>= 1).
func ParseContractVersion(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "module.v") {
		return 0, fmt.Errorf("%w: %q", ErrInvalidContractVersion, raw)
	}
	numStr := strings.TrimPrefix(trimmed, "module.v")
	if numStr == "" {
		return 0, fmt.Errorf("%w: %q", ErrInvalidContractVersion, raw)
	}
	ver, err := strconv.Atoi(numStr)
	if err != nil || ver < 1 {
		return 0, fmt.Errorf("%w: %q", ErrInvalidContractVersion, raw)
	}
	return ver, nil
}

// IsCompatibleVersion reports whether raw ("module.v<M>") matches Core's N or N-1 contract version.
func IsCompatibleVersion(coreMajor int, raw string) bool {
	if coreMajor < 1 {
		return false
	}
	ver, err := ParseContractVersion(raw)
	if err != nil {
		return false
	}
	if ver == coreMajor {
		return true
	}
	return coreMajor > 1 && ver == coreMajor-1
}

// ValidateManifest checks manifest structure, canonical name match, UI entries, and N/N-1 contract compatibility.
func ValidateManifest(m Manifest, expectedName string, coreMajor int) error {
	cleanName := strings.TrimSpace(m.Name)
	if !moduleNamePattern.MatchString(cleanName) {
		return fmt.Errorf("%w: invalid module name %q", ErrInvalidManifest, m.Name)
	}
	if exp := strings.TrimSpace(expectedName); exp != "" && cleanName != exp {
		return fmt.Errorf("%w: manifest name %q does not match expected %q", ErrInvalidManifest, cleanName, exp)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("%w: version is required", ErrInvalidManifest)
	}
	ver, err := ParseContractVersion(m.ContractVersion)
	if err != nil {
		return err
	}
	if ver != coreMajor && !(coreMajor > 1 && ver == coreMajor-1) {
		return fmt.Errorf("%w: module=%s core=module.v%d", ErrIncompatibleContract, m.ContractVersion, coreMajor)
	}
	for _, entry := range m.UIEntries {
		if strings.TrimSpace(entry.ID) == "" || strings.TrimSpace(entry.Title) == "" || !strings.HasPrefix(strings.TrimSpace(entry.Route), "/") {
			return fmt.Errorf("%w: malformed ui_entry %+v", ErrInvalidManifest, entry)
		}
	}
	return nil
}

// ValidateGrantedRights enforces Section 8 least-privilege rules: every declared right must be in allowed
// and any vault:subkey:<mod> or store:namespace:<mod> right must strictly match moduleName.
func ValidateGrantedRights(moduleName string, requested, allowed []string) error {
	cleanMod := strings.TrimSpace(moduleName)
	allowSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			allowSet[trimmed] = true
		}
	}
	for _, r := range requested {
		cleanRight := strings.TrimSpace(r)
		if cleanRight == "" {
			return fmt.Errorf("%w: empty right entry", ErrUnauthorizedRight)
		}
		if strings.HasPrefix(cleanRight, VaultSubkeyRightPrefix) {
			target := strings.TrimPrefix(cleanRight, VaultSubkeyRightPrefix)
			if target != cleanMod {
				return fmt.Errorf("%w: module %q cannot request vault subkey for %q", ErrUnauthorizedRight, cleanMod, target)
			}
		}
		if strings.HasPrefix(cleanRight, StoreNamespaceRightPrefix) {
			target := strings.TrimPrefix(cleanRight, StoreNamespaceRightPrefix)
			if target != cleanMod {
				return fmt.Errorf("%w: module %q cannot request store namespace for %q", ErrUnauthorizedRight, cleanMod, target)
			}
		}
		if !allowSet[cleanRight] {
			return fmt.Errorf("%w: right %q is not granted to module %q", ErrUnauthorizedRight, cleanRight, cleanMod)
		}
	}
	return nil
}

// ListenEndpoint binds a 0600 Unix domain socket (falling back to 127.0.0.1 loopback TCP if Unix bind fails
// and listenAddr is provided) or binds a loopback TCP address directly.
func ListenEndpoint(socketPath, listenAddr string) (net.Listener, string, string, func(), error) {
	cleanSock := strings.TrimSpace(socketPath)
	cleanHTTP := strings.TrimSpace(listenAddr)

	if cleanSock != "" {
		if err := os.MkdirAll(filepath.Dir(cleanSock), 0o700); err == nil {
			_ = os.Remove(cleanSock)
			ln, err := net.Listen("unix", cleanSock)
			if err == nil {
				_ = os.Chmod(cleanSock, 0o600)
				cleanup := func() {
					_ = ln.Close()
					_ = os.Remove(cleanSock)
				}
				return ln, TransportUnix, cleanSock, cleanup, nil
			}
			if cleanHTTP == "" {
				return nil, "", "", nil, fmt.Errorf("listen unix %s: %w", cleanSock, err)
			}
		} else if cleanHTTP == "" {
			return nil, "", "", nil, fmt.Errorf("mkdir unix socket dir: %w", err)
		}
	}

	if cleanHTTP == "" {
		return nil, "", "", nil, errors.New("modulecontract: either socketPath or loopback listenAddr is required")
	}
	host, _, err := net.SplitHostPort(cleanHTTP)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("invalid listenAddr %q: %w", cleanHTTP, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, "", "", nil, fmt.Errorf("modulecontract: HTTP fallback must bind loopback IP, got %q", host)
	}
	ln, err := net.Listen("tcp", cleanHTTP)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("listen tcp %s: %w", cleanHTTP, err)
	}
	cleanup := func() { _ = ln.Close() }
	return ln, TransportHTTP, ln.Addr().String(), cleanup, nil
}

// RequireModuleToken enforces constant-time X-Synapse-Module-Token verification when expectedToken is non-empty.
func RequireModuleToken(expectedToken string, next http.Handler) http.Handler {
	cleanExpected := strings.TrimSpace(expectedToken)
	if cleanExpected == "" {
		return next
	}
	expSum := sha256.Sum256([]byte(cleanExpected))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cand := strings.TrimSpace(r.Header.Get(ModuleTokenHeader))
		candSum := sha256.Sum256([]byte(cand))
		eqHash := subtle.ConstantTimeCompare(expSum[:], candSum[:])
		eqLen := subtle.ConstantTimeEq(int32(len(cleanExpected)), int32(len(cand)))
		if (eqHash & eqLen) != 1 {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"error":"missing or invalid module capability token"}` + "\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// NewHTTPClient returns a local-only HTTP client and base URL for either "unix" or loopback "http" transport.
func NewHTTPClient(transport, endpoint string, timeout time.Duration) (*http.Client, string, error) {
	cleanEndpoint := strings.TrimSpace(endpoint)
	if cleanEndpoint == "" {
		return nil, "", errors.New("modulecontract: endpoint must not be empty")
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	switch strings.TrimSpace(transport) {
	case TransportUnix:
		tr := &http.Transport{
			DisableKeepAlives: false,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", cleanEndpoint)
			},
		}
		return &http.Client{Transport: tr, Timeout: timeout}, "http://unix", nil
	case TransportHTTP:
		host, _, err := net.SplitHostPort(cleanEndpoint)
		if err != nil {
			return nil, "", fmt.Errorf("invalid http endpoint %q: %w", cleanEndpoint, err)
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, "", fmt.Errorf("modulecontract: refusing non-loopback module endpoint %q", cleanEndpoint)
		}
		return &http.Client{Timeout: timeout}, "http://" + cleanEndpoint, nil
	default:
		return nil, "", fmt.Errorf("modulecontract: unsupported transport %q", transport)
	}
}
