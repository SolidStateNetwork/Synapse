package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	// DefaultGatewayControlURL is the default authenticated core-gateway control listener.
	DefaultGatewayControlURL = "http://127.0.0.1:8082"
	// CoreGatewayURLEnvVar matches CORE_GATEWAY_URL used by apps/core-web.
	CoreGatewayURLEnvVar = "CORE_GATEWAY_URL"
	// InternalTokenEnvVar matches SYNAPSE_INTERNAL_TOKEN used by core-gateway and core-web.
	InternalTokenEnvVar = "SYNAPSE_INTERNAL_TOKEN"
	// InternalTokenHeader is the control-plane authentication header expected by core-gateway.
	InternalTokenHeader = "X-Synapse-Internal-Token"
	// InternalTokenFilename is the shared 0600 internal token file inside SYNAPSE_DATA_DIR.
	InternalTokenFilename = ".synapse-internal.token"
	// MinInternalTokenLength matches the 32-character minimum enforced in P1c.
	MinInternalTokenLength = 32
	// MaxInternalTokenBytes caps accepted internal tokens matching gatewayembed/R15.
	MaxInternalTokenBytes = 4096

	defaultTokenTTLMinutes  = 30
	maxTokenTTLMinutes      = 1440
	maxGatewayResponseBytes = 64 * 1024
	maxIssuedJoinTokenBytes = 256

	// HTTPSEnrollmentNotice reminds operators that enrollment commands remain strictly https:// + env-only (P1b/P1c).
	HTTPSEnrollmentNotice = "Enrollment installer commands require https:// and read SYNAPSE_JOIN_TOKEN from the environment (never CLI arguments)."
)

var (
	tokenProjectIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

	// ErrInvalidTokenTier indicates an unrecognized AutonomyTier value.
	ErrInvalidTokenTier = errors.New("tokens: invalid tier (expected TIER_1_UNLEASHED, TIER_2_WORKSPACE_JAIL, or TIER_3_SUPERVISED)")
	// ErrInvalidTokenTTL indicates ttl_minutes outside 1..1440.
	ErrInvalidTokenTTL = errors.New("tokens: ttl_minutes must be between 1 and 1440")
	// ErrInvalidTokenProjectID indicates an invalid or traversal-bearing project_id.
	ErrInvalidTokenProjectID = errors.New("tokens: invalid project_id")
	// ErrGatewayTokenFailed indicates core-gateway is unreachable, disabled, misconfigured, or returned an error (never falls back to preview tokens).
	ErrGatewayTokenFailed = errors.New("tokens: core-gateway token issuance failed")
)

// TokenIssuerConfig configures delegation of POST /api/v2/tokens to core-gateway /api/v1/tokens.
type TokenIssuerConfig struct {
	GatewayControlURL string
	DataDir           string
	Audit             *audit.Logger
	HTTPClient        *http.Client
}

// IssueTokenRequest carries parameters for POST /api/v2/tokens.
type IssueTokenRequest struct {
	ProjectID  string `json:"project_id"`
	Tier       string `json:"tier"`
	TTLMinutes int    `json:"ttl_minutes"`
}

// IssuedJoinToken represents a one-time node enrollment token returned by core-gateway.
type IssuedJoinToken struct {
	Token            string `json:"token"`
	ProjectID        string `json:"project_id"`
	Tier             string `json:"tier"`
	ExpiresAt        string `json:"expires_at"`
	EnrollmentNotice string `json:"enrollment_notice"`
}

// TokenIssuer delegates join-token issuance to core-gateway 127.0.0.1:8082 without fallback tokens.
type TokenIssuer struct {
	disabled       bool
	controlBaseURL string
	dataDir        string
	audit          *audit.Logger
	client         *http.Client
}

// NewTokenIssuer validates GatewayControlURL and constructs a TokenIssuer.
// Values "off" and "none" (case-insensitive) explicitly disable delegation without fallback tokens.
func NewTokenIssuer(cfg TokenIssuerConfig) (*TokenIssuer, error) {
	if cfg.Audit == nil {
		return nil, errors.New("tokens: Audit logger is required")
	}
	rawURL := strings.TrimSpace(cfg.GatewayControlURL)
	if strings.EqualFold(rawURL, "off") || strings.EqualFold(rawURL, "none") {
		return &TokenIssuer{
			disabled: true,
			audit:    cfg.Audit,
		}, nil
	}
	if rawURL == "" {
		rawURL = DefaultGatewayControlURL
	}
	if hasTokenControlChar(cfg.GatewayControlURL) {
		return nil, errors.New("tokens: invalid gateway control URL")
	}
	parsed, err := url.Parse(rawURL)
	isHTTP := parsed != nil && (parsed.Scheme == "http" || parsed.Scheme == "https")
	hasCredsOrParams := parsed != nil && (parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "")
	if err != nil || !isHTTP || parsed.Host == "" || hasCredsOrParams {
		return nil, errors.New("tokens: invalid gateway control URL")
	}

	timeout := 5 * time.Second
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
	return &TokenIssuer{
		controlBaseURL: strings.TrimRight(parsed.String(), "/"),
		dataDir:        strings.TrimSpace(cfg.DataDir),
		audit:          cfg.Audit,
		client:         client,
	}, nil
}

// Issue calls POST /api/v1/tokens on core-gateway using read-only .synapse-internal.token,
// audits only non-secret metadata (tier, expires_at, actor), and fails closed with ErrGatewayTokenFailed on any upstream failure.
func (t *TokenIssuer) Issue(ctx context.Context, actor string, req IssueTokenRequest) (IssuedJoinToken, error) {
	tier, err := normalizeTier(req.Tier)
	if err != nil {
		return IssuedJoinToken{}, err
	}
	ttlMin := req.TTLMinutes
	if ttlMin == 0 {
		ttlMin = defaultTokenTTLMinutes
	}
	if ttlMin < 1 || ttlMin > maxTokenTTLMinutes {
		return IssuedJoinToken{}, ErrInvalidTokenTTL
	}
	projectID, err := normalizeTokenProjectID(req.ProjectID)
	if err != nil {
		return IssuedJoinToken{}, err
	}
	if t == nil || t.disabled || t.controlBaseURL == "" {
		return IssuedJoinToken{}, fmt.Errorf("%w: gateway control plane is disabled", ErrGatewayTokenFailed)
	}

	internalTok, tokErr := t.readInternalTokenReadOnly()
	if tokErr != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: %v", ErrGatewayTokenFailed, tokErr)
	}

	payloadBytes, _ := json.Marshal(map[string]any{
		"project_id":  projectID,
		"tier":        string(tier),
		"ttl_minutes": ttlMin,
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.controlBaseURL+"/api/v1/tokens", bytes.NewReader(payloadBytes))
	if err != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: build request", ErrGatewayTokenFailed)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set(InternalTokenHeader, internalTok)

	resp, err := t.client.Do(httpReq)
	if err != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: gateway control listener unreachable", ErrGatewayTokenFailed)
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxGatewayResponseBytes+1))
	if readErr != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: read gateway response", ErrGatewayTokenFailed)
	}
	if len(respBody) > maxGatewayResponseBytes {
		return IssuedJoinToken{}, fmt.Errorf("%w: gateway response exceeds size limit", ErrGatewayTokenFailed)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return IssuedJoinToken{}, fmt.Errorf("%w: core-gateway returned HTTP %d", ErrGatewayTokenFailed, resp.StatusCode)
	}

	var gwPayload struct {
		Token     string `json:"token"`
		ProjectID string `json:"project_id"`
		Tier      string `json:"tier"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(respBody, &gwPayload); err != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: invalid JSON from core-gateway", ErrGatewayTokenFailed)
	}
	if hasTokenControlChar(gwPayload.Token) || hasTokenControlChar(gwPayload.ExpiresAt) || hasTokenControlChar(gwPayload.ProjectID) || hasTokenControlChar(gwPayload.Tier) {
		return IssuedJoinToken{}, fmt.Errorf("%w: invalid control characters in gateway response", ErrGatewayTokenFailed)
	}
	tokenVal := strings.TrimSpace(gwPayload.Token)
	expiresAt := strings.TrimSpace(gwPayload.ExpiresAt)
	if tokenVal == "" || len(tokenVal) > maxIssuedJoinTokenBytes || !isPrintableNoWS(tokenVal) || expiresAt == "" {
		return IssuedJoinToken{}, fmt.Errorf("%w: incomplete or invalid token response from core-gateway", ErrGatewayTokenFailed)
	}
	if _, err := time.Parse(time.RFC3339Nano, expiresAt); err != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: invalid expires_at from core-gateway", ErrGatewayTokenFailed)
	}
	resolvedTier := tier
	if strings.TrimSpace(gwPayload.Tier) != "" {
		parsedTier, tierErr := normalizeTier(gwPayload.Tier)
		if tierErr != nil {
			return IssuedJoinToken{}, fmt.Errorf("%w: invalid tier from core-gateway", ErrGatewayTokenFailed)
		}
		resolvedTier = parsedTier
	}
	resolvedProject := projectID
	if strings.TrimSpace(gwPayload.ProjectID) != "" {
		parsedProj, projErr := normalizeTokenProjectID(gwPayload.ProjectID)
		if projErr != nil {
			return IssuedJoinToken{}, fmt.Errorf("%w: invalid project_id from core-gateway", ErrGatewayTokenFailed)
		}
		resolvedProject = parsedProj
	}

	// Never record the token value itself in logs or audit entries.
	if _, audErr := t.audit.Append(ctx, audit.EntryInput{
		Actor:   normalizeActor(actor),
		Action:  "token.issue",
		Target:  resolvedProject,
		Status:  "ok",
		Summary: fmt.Sprintf("Issued one-time enrollment token (tier=%s, expires_at=%s)", string(resolvedTier), expiresAt),
	}); audErr != nil {
		return IssuedJoinToken{}, fmt.Errorf("tokens: append audit entry: %w", audErr)
	}

	return IssuedJoinToken{
		Token:            tokenVal,
		ProjectID:        resolvedProject,
		Tier:             string(resolvedTier),
		ExpiresAt:        expiresAt,
		EnrollmentNotice: HTTPSEnrollmentNotice,
	}, nil
}

func (t *TokenIssuer) readInternalTokenReadOnly() (string, error) {
	if rawEnv, set := os.LookupEnv(InternalTokenEnvVar); set && rawEnv != "" {
		return validateInternalTokenValue(rawEnv, InternalTokenEnvVar)
	}
	if t.dataDir == "" {
		return "", errors.New("data directory is not configured for .synapse-internal.token")
	}
	dirInfo, err := os.Lstat(t.dataDir)
	if err != nil {
		return "", errors.New(".synapse-internal.token is unavailable (start core-gateway first)")
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return "", errors.New("data directory must be a non-symlink directory")
	}
	root, err := os.OpenRoot(t.dataDir)
	if err != nil {
		return "", errors.New(".synapse-internal.token is unavailable (start core-gateway first)")
	}
	defer root.Close()

	info, err := root.Lstat(InternalTokenFilename)
	if err != nil {
		return "", errors.New(".synapse-internal.token is unavailable (start core-gateway first)")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New(".synapse-internal.token must be a regular non-symlink file")
	}
	f, err := root.Open(InternalTokenFilename)
	if err != nil {
		return "", errors.New(".synapse-internal.token is unavailable (start core-gateway first)")
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) {
		return "", errors.New(".synapse-internal.token must be a regular non-symlink file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxInternalTokenBytes+2))
	if err != nil {
		return "", errors.New("failed to read .synapse-internal.token")
	}
	trimmed := strings.TrimRight(string(raw), "\r\n")
	return validateInternalTokenValue(trimmed, InternalTokenFilename)
}

func validateInternalTokenValue(raw, sourceLabel string) (string, error) {
	if len(raw) < MinInternalTokenLength {
		return "", fmt.Errorf("%s is shorter than %d characters", sourceLabel, MinInternalTokenLength)
	}
	if len(raw) > MaxInternalTokenBytes {
		return "", fmt.Errorf("%s exceeds %d bytes", sourceLabel, MaxInternalTokenBytes)
	}
	if !isPrintableNoWS(raw) {
		return "", fmt.Errorf("%s must contain only printable non-whitespace ASCII", sourceLabel)
	}
	for _, prefix := range []string{"syn_sess_", "syn_mcp_", "syn_join_", "syn_setup_"} {
		if strings.HasPrefix(raw, prefix) {
			return "", fmt.Errorf("%s uses a reserved token prefix", sourceLabel)
		}
	}
	return raw, nil
}

func normalizeTokenProjectID(raw string) (string, error) {
	if hasTokenControlChar(raw) {
		return "", ErrInvalidTokenProjectID
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "default", nil
	}
	if !tokenProjectIDPattern.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return "", ErrInvalidTokenProjectID
	}
	return trimmed, nil
}

func normalizeTier(raw string) (tunnelv1.AutonomyTier, error) {
	if hasTokenControlChar(raw) {
		return "", ErrInvalidTokenTier
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return tunnelv1.Tier2WorkspaceJail, nil
	}
	switch tunnelv1.AutonomyTier(trimmed) {
	case tunnelv1.Tier1Unleashed, tunnelv1.Tier2WorkspaceJail, tunnelv1.Tier3Supervised:
		return tunnelv1.AutonomyTier(trimmed), nil
	default:
		return "", ErrInvalidTokenTier
	}
}

func hasTokenControlChar(s string) bool {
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

func cloneNoProxyTransport() *http.Transport {
	if def, ok := http.DefaultTransport.(*http.Transport); ok && def != nil {
		tr := def.Clone()
		tr.Proxy = nil
		return tr
	}
	return &http.Transport{Proxy: nil}
}
