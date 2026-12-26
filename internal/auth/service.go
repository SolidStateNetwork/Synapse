package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const (
	// RoleAdmin grants full administrative control including /api/v2/audit and user management.
	RoleAdmin = "admin"
	// RoleOperator grants authenticated read-only inspection and self-service session/TOTP actions.
	RoleOperator = "operator"

	// SessionCookieName uses the strict __Host- prefix (Secure, Path=/, no Domain) per ADR-022.
	SessionCookieName = "__Host-synapse_session"
	// CSRFHeaderName is required on every authenticated mutating HTTP request.
	CSRFHeaderName = "X-CSRF-Token"
	// SetupTokenFilename matches v2.5.1 first-start one-time bootstrap semantics (mode 0600).
	SetupTokenFilename = ".synapse-setup.token"
	// DefaultSessionTTL is the 12-hour default session lifetime (ADR-022).
	DefaultSessionTTL = 12 * time.Hour

	totpVaultScope = "auth.totp"
)

var (
	usernamePattern       = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)
	ErrSetupRequired      = errors.New("auth: initial admin setup required")
	ErrSetupTokenMissing  = errors.New("auth: one-time setup token required")
	ErrSetupForbidden     = errors.New("auth: setup token invalid or setup already completed")
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrTOTPRequired       = errors.New("auth: valid TOTP or recovery code required")
	ErrRateLimited        = errors.New("auth: too many failed login attempts")
	ErrSessionInvalid     = errors.New("auth: missing, invalid, or expired session")
	ErrCSRFInvalid        = errors.New("auth: missing or invalid CSRF token")
	ErrForbiddenRole      = errors.New("auth: insufficient role privileges")
	ErrInvalidUsername    = errors.New("auth: username must match [a-zA-Z0-9._-]{3,64}")
	ErrInvalidRole        = errors.New("auth: role must be admin or operator")
	ErrTOTPNotPending     = errors.New("auth: no pending TOTP enrollment found")
	ErrTOTPNotEnabled     = errors.New("auth: TOTP is not enabled on this account")
)

// RateLimitError wraps ErrRateLimited with the computed Retry-After seconds.
type RateLimitError struct {
	RetryAfterSec int
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%s (retry after %ds)", ErrRateLimited.Error(), e.RetryAfterSec)
}

func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

// Config parameterizes the Go authentication service.
type Config struct {
	DataDir              string
	SessionTTL           time.Duration
	Argon2               Argon2Params
	RateLimitMaxFailures int
	RateLimitWindow      time.Duration
	Now                  func() time.Time
}

// PublicUser exposes non-sensitive account metadata in API responses.
type PublicUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Role        string `json:"role"`
	TOTPEnabled bool   `json:"totp_enabled"`
}

// AuthResult is returned on successful setup or login.
type AuthResult struct {
	User            PublicUser
	RawSessionToken string
	CSRFToken       string
	ExpiresAt       time.Time
}

// AuthenticatedSession represents a validated active request session.
type AuthenticatedSession struct {
	User      PublicUser
	Session   store.Session
	CSRFToken string
}

// SetupRequest carries first-start bootstrap parameters for POST /api/v2/auth/setup.
type SetupRequest struct {
	SetupToken       string
	AdminUsername    string
	AdminPassword    string
	OperatorUsername string
	OperatorPassword string
	IPAddress        string
	UserAgent        string
}

// LoginRequest carries credentials for POST /api/v2/auth/login.
type LoginRequest struct {
	Username     string
	Password     string
	TOTPCode     string
	RecoveryCode string
	IPAddress    string
	UserAgent    string
}

// TOTPEnrollment holds the secret and otpauth URI generated during enrollment.
type TOTPEnrollment struct {
	Secret     string `json:"secret"`
	OTPAuthURI string `json:"otpauth_uri"`
}

// Service implements Argon2id auth, one-time setup bootstrap, sessions, CSRF, Vault TOTP, and RBAC.
type Service struct {
	store             *store.Store
	vault             *vault.Vault
	audit             *audit.Logger
	limiter           *LoginRateLimiter
	cfg               Config
	dummyPasswordHash string
	setupMu           sync.Mutex
}

// NewService initializes Service and ensures the first-start 0600 setup token when zero users exist.
func NewService(ctx context.Context, st *store.Store, v *vault.Vault, aud *audit.Logger, cfg Config) (*Service, error) {
	if st == nil || v == nil || aud == nil {
		return nil, errors.New("auth: store, vault, and audit logger are required")
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = st.DataDir()
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = DefaultSessionTTL
	}
	if cfg.Argon2.Memory == 0 {
		cfg.Argon2 = DefaultArgon2Params
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	dummyHash, err := HashPasswordWithParams("dummy-password-for-constant-timing-2026", cfg.Argon2)
	if err != nil {
		return nil, fmt.Errorf("init dummy argon2id hash: %w", err)
	}
	svc := &Service{
		store:             st,
		vault:             v,
		audit:             aud,
		limiter:           NewLoginRateLimiter(cfg.RateLimitMaxFailures, cfg.RateLimitWindow, cfg.Now),
		cfg:               cfg,
		dummyPasswordHash: dummyHash,
	}
	if _, _, err := svc.EnsureSetupToken(ctx); err != nil {
		return nil, err
	}
	return svc, nil
}

// SessionTTL returns the configured session lifetime.
func (s *Service) SessionTTL() time.Duration { return s.cfg.SessionTTL }

// SetupTokenPath returns <DataDir>/.synapse-setup.token.
func (s *Service) SetupTokenPath() string {
	return filepath.Join(s.cfg.DataDir, SetupTokenFilename)
}

// IsSetupRequired reports whether initial admin bootstrap is still pending (zero users).
func (s *Service) IsSetupRequired(ctx context.Context) (bool, error) {
	count, err := s.store.CountUsers(ctx)
	if err != nil {
		return false, err
	}
	return count == 0, nil
}

// EnsureSetupToken creates or reads <DataDir>/.synapse-setup.token (0600) if zero users exist,
// or removes any lingering setup token file once at least one user exists.
func (s *Service) EnsureSetupToken(ctx context.Context) (string, bool, error) {
	req, err := s.IsSetupRequired(ctx)
	if err != nil {
		return "", false, err
	}
	tokenPath := s.SetupTokenPath()
	if !req {
		_ = os.Remove(tokenPath)
		return "", false, nil
	}
	if err := os.MkdirAll(s.cfg.DataDir, 0o700); err != nil {
		return "", true, fmt.Errorf("mkdir dataDir for setup token: %w", err)
	}
	if raw, readErr := os.ReadFile(tokenPath); readErr == nil {
		if existing := strings.TrimSpace(string(raw)); existing != "" {
			_ = os.Chmod(tokenPath, 0o600)
			return existing, true, nil
		}
	}
	generated, err := randomPrefixedHex("syn_setup_", 24)
	if err != nil {
		return "", true, err
	}
	f, err := os.OpenFile(tokenPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			raw, readErr := os.ReadFile(tokenPath)
			if readErr != nil {
				return "", true, readErr
			}
			return strings.TrimSpace(string(raw)), true, nil
		}
		return "", true, fmt.Errorf("create setup token file: %w", err)
	}
	_, writeErr := f.WriteString(generated + "\n")
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		return "", true, fmt.Errorf("persist setup token file: %v / %v", writeErr, closeErr)
	}
	_ = os.Chmod(tokenPath, 0o600)
	return generated, true, nil
}

// SetupInitialAdmin consumes the one-time 0600 setup token, creates the initial admin (and optional operator),
// issues a 12h session, and permanently blocks replays with ErrSetupForbidden (HTTP 403).
func (s *Service) SetupInitialAdmin(ctx context.Context, req SetupRequest) (*AuthResult, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()

	setupNeeded, err := s.IsSetupRequired(ctx)
	if err != nil {
		return nil, err
	}
	if !setupNeeded {
		_, _ = s.audit.Append(ctx, audit.EntryInput{
			Actor:   "anonymous",
			Action:  "auth.setup",
			Status:  "denied",
			Summary: "Rejected setup replay after initial bootstrap",
			Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress)},
		})
		return nil, ErrSetupForbidden
	}

	candidate := strings.TrimSpace(req.SetupToken)
	if candidate == "" {
		return nil, ErrSetupTokenMissing
	}
	expected, _, err := s.EnsureSetupToken(ctx)
	if err != nil {
		return nil, err
	}
	if !constantTimeStringEqual(expected, candidate) {
		_, _ = s.audit.Append(ctx, audit.EntryInput{
			Actor:   "anonymous",
			Action:  "auth.setup",
			Status:  "denied",
			Summary: "Rejected setup attempt with invalid token",
			Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress)},
		})
		return nil, ErrSetupForbidden
	}

	adminUser := strings.TrimSpace(req.AdminUsername)
	if adminUser == "" {
		adminUser = "admin"
	}
	if !usernamePattern.MatchString(adminUser) {
		return nil, ErrInvalidUsername
	}
	adminHash, err := HashPasswordWithParams(req.AdminPassword, s.cfg.Argon2)
	if err != nil {
		return nil, err
	}

	var opUser, opHash string
	if strings.TrimSpace(req.OperatorPassword) != "" || strings.TrimSpace(req.OperatorUsername) != "" {
		opUser = strings.TrimSpace(req.OperatorUsername)
		if opUser == "" {
			opUser = "operator"
		}
		if !usernamePattern.MatchString(opUser) || strings.EqualFold(opUser, adminUser) {
			return nil, ErrInvalidUsername
		}
		opHash, err = HashPasswordWithParams(req.OperatorPassword, s.cfg.Argon2)
		if err != nil {
			return nil, err
		}
	}

	now := s.cfg.Now()
	adminID, err := randomPrefixedHex("usr_", 16)
	if err != nil {
		return nil, err
	}
	createdAdmin := store.User{
		ID:           adminID,
		Username:     adminUser,
		PasswordHash: adminHash,
		Role:         RoleAdmin,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateUser(ctx, createdAdmin); err != nil {
		return nil, err
	}

	if opHash != "" {
		opID, idErr := randomPrefixedHex("usr_", 16)
		if idErr != nil {
			return nil, idErr
		}
		if err := s.store.CreateUser(ctx, store.User{
			ID:           opID,
			Username:     opUser,
			PasswordHash: opHash,
			Role:         RoleOperator,
			CreatedAt:    now,
			UpdatedAt:    now,
		}); err != nil {
			return nil, err
		}
	}

	_ = os.Remove(s.SetupTokenPath())

	res, err := s.issueSession(ctx, &createdAdmin, req.IPAddress, req.UserAgent)
	if err != nil {
		return nil, err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + createdAdmin.Username,
		Action:  "auth.setup",
		Target:  "users/" + createdAdmin.Username,
		Status:  "ok",
		Summary: "Completed one-time initial admin setup",
		Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress), "operator_created": opHash != ""},
	})
	return res, nil
}
