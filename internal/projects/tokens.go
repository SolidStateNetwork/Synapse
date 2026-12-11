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
	"path/filepath"
	"strings"
	"time"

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

	defaultTokenTTLMinutes = 30
	maxTokenTTLMinutes     = 1440

	// HTTPSEnrollmentNotice reminds operators that enrollment commands remain strictly https:// + env-only (P1b/P1c).
	HTTPSEnrollmentNotice = "Enrollment installer commands require https:// and read SYNAPSE_JOIN_TOKEN from the environment (never CLI arguments)."
)

var (
	// ErrInvalidTokenTier indicates an unrecognized AutonomyTier value.
	ErrInvalidTokenTier = errors.New("tokens: invalid tier (expected TIER_1_UNLEASHED, TIER_2_WORKSPACE_JAIL, or TIER_3_SUPERVISED)")
	// ErrInvalidTokenTTL indicates ttl_minutes outside 1..1440.
	ErrInvalidTokenTTL = errors.New("tokens: ttl_minutes must be between 1 and 1440")
	// ErrGatewayTokenFailed indicates core-gateway is unreachable, misconfigured, or returned an error (never falls back to preview tokens).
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
	controlBaseURL string
	dataDir        string
	audit          *audit.Logger
	client         *http.Client
}

// NewTokenIssuer validates GatewayControlURL and constructs a TokenIssuer.
func NewTokenIssuer(cfg TokenIssuerConfig) (*TokenIssuer, error) {
	if cfg.Audit == nil {
		return nil, errors.New("tokens: Audit logger is required")
	}
	rawURL := strings.TrimSpace(cfg.GatewayControlURL)
	if rawURL == "" {
		rawURL = DefaultGatewayControlURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("tokens: invalid gateway control URL %q", rawURL)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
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
	projectID := strings.TrimSpace(req.ProjectID)
	if projectID == "" {
		projectID = "default"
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
		return IssuedJoinToken{}, fmt.Errorf("%w: build request: %v", ErrGatewayTokenFailed, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set(InternalTokenHeader, internalTok)

	resp, err := t.client.Do(httpReq)
	if err != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: gateway control listener unreachable", ErrGatewayTokenFailed)
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if readErr != nil {
		return IssuedJoinToken{}, fmt.Errorf("%w: read gateway response", ErrGatewayTokenFailed)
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
	tokenVal := strings.TrimSpace(gwPayload.Token)
	expiresAt := strings.TrimSpace(gwPayload.ExpiresAt)
	if tokenVal == "" || expiresAt == "" {
		return IssuedJoinToken{}, fmt.Errorf("%w: incomplete token response from core-gateway", ErrGatewayTokenFailed)
	}
	resolvedTier := strings.TrimSpace(gwPayload.Tier)
	if resolvedTier == "" {
		resolvedTier = string(tier)
	}
	resolvedProject := strings.TrimSpace(gwPayload.ProjectID)
	if resolvedProject == "" {
		resolvedProject = projectID
	}

	// Never record the token value itself in logs or audit entries.
	if _, audErr := t.audit.Append(ctx, audit.EntryInput{
		Actor:   normalizeActor(actor),
		Action:  "token.issue",
		Target:  resolvedProject,
		Status:  "ok",
		Summary: fmt.Sprintf("Issued one-time enrollment token (tier=%s, expires_at=%s)", resolvedTier, expiresAt),
	}); audErr != nil {
		return IssuedJoinToken{}, fmt.Errorf("tokens: append audit entry: %w", audErr)
	}

	return IssuedJoinToken{
		Token:            tokenVal,
		ProjectID:        resolvedProject,
		Tier:             resolvedTier,
		ExpiresAt:        expiresAt,
		EnrollmentNotice: HTTPSEnrollmentNotice,
	}, nil
}

func (t *TokenIssuer) readInternalTokenReadOnly() (string, error) {
	if envTok := strings.TrimSpace(os.Getenv(InternalTokenEnvVar)); envTok != "" {
		if len(envTok) < MinInternalTokenLength {
			return "", errors.New("SYNAPSE_INTERNAL_TOKEN is shorter than 32 characters")
		}
		return envTok, nil
	}
	if t.dataDir == "" {
		return "", errors.New("data directory is not configured for .synapse-internal.token")
	}
	raw, err := os.ReadFile(filepath.Join(t.dataDir, InternalTokenFilename))
	if err != nil {
		return "", errors.New(".synapse-internal.token is unavailable (start core-gateway first)")
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) < MinInternalTokenLength {
		return "", errors.New(".synapse-internal.token is shorter than 32 characters")
	}
	return trimmed, nil
}

func normalizeTier(raw string) (tunnelv1.AutonomyTier, error) {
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
