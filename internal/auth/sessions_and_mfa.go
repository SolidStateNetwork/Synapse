package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

// Login authenticates a user with Argon2id, enforces sliding-window rate limits, verifies RFC 6238 TOTP
// or consumes a single-use recovery code when 2FA is enabled, and creates a 12h session.
func (s *Service) Login(ctx context.Context, req LoginRequest) (*AuthResult, error) {
	setupNeeded, err := s.IsSetupRequired(ctx)
	if err != nil {
		return nil, err
	}
	if setupNeeded {
		return nil, ErrSetupRequired
	}

	username := strings.TrimSpace(req.Username)
	allowed, retrySec := s.limiter.Allow(req.IPAddress, username)
	if !allowed {
		_, _ = s.audit.Append(ctx, audit.EntryInput{
			Actor:   "anonymous",
			Action:  "auth.login_rate_limited",
			Target:  auditUserTarget(username),
			Status:  "denied",
			Summary: "Throttled excessive failed login attempts",
			Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress), "retry_after_sec": retrySec},
		})
		return nil, &RateLimitError{RetryAfterSec: retrySec}
	}

	user, err := s.store.GetUserByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			_, _ = VerifyPassword(req.Password, s.dummyPasswordHash)
			s.limiter.RecordFailure(req.IPAddress, username)
			_, _ = s.audit.Append(ctx, audit.EntryInput{
				Actor:   "anonymous",
				Action:  "auth.login",
				Target:  auditUserTarget(username),
				Status:  "denied",
				Summary: "Login failed (unknown username)",
				Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress)},
			})
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}

	pwOK, pwErr := VerifyPassword(req.Password, user.PasswordHash)
	if pwErr != nil || !pwOK {
		s.limiter.RecordFailure(req.IPAddress, username)
		_, _ = s.audit.Append(ctx, audit.EntryInput{
			Actor:   "user:" + user.Username,
			Action:  "auth.login",
			Target:  "users/" + user.Username,
			Status:  "denied",
			Summary: "Login failed (invalid password)",
			Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress)},
		})
		return nil, ErrInvalidCredentials
	}

	if user.TOTPEnabled {
		if err := s.verifySecondFactorOnLogin(ctx, user, req.TOTPCode, req.RecoveryCode); err != nil {
			s.limiter.RecordFailure(req.IPAddress, username)
			_, _ = s.audit.Append(ctx, audit.EntryInput{
				Actor:   "user:" + user.Username,
				Action:  "auth.login_mfa",
				Target:  "users/" + user.Username,
				Status:  "denied",
				Summary: "Login failed (invalid or missing second factor)",
				Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress)},
			})
			return nil, err
		}
	}

	s.limiter.Reset(req.IPAddress, username)
	res, err := s.issueSession(ctx, user, req.IPAddress, req.UserAgent)
	if err != nil {
		return nil, err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + user.Username,
		Action:  "auth.login",
		Target:  "users/" + user.Username,
		Status:  "ok",
		Summary: "User authenticated",
		Details: map[string]any{"ip_tag": s.redactAuditIP(req.IPAddress), "role": user.Role, "mfa": user.TOTPEnabled},
	})
	return res, nil
}

func (s *Service) verifySecondFactorOnLogin(ctx context.Context, user *store.User, totpCode, recoveryCode string) error {
	cleanTOTP := strings.TrimSpace(totpCode)
	cleanRecovery := strings.TrimSpace(recoveryCode)
	if cleanTOTP == "" && cleanRecovery == "" {
		return ErrTOTPRequired
	}

	if cleanTOTP != "" {
		secretBytes, err := s.vault.Get(ctx, vault.PurposeAuthTOTP, totpVaultScope, "active:"+user.ID)
		if err != nil {
			return ErrInvalidCredentials
		}
		matched, step := VerifyTOTPCode(string(secretBytes), cleanTOTP, s.cfg.Now(), user.TOTPLastStep)
		if matched {
			return s.store.UpdateUserTOTP(ctx, user.ID, true, step, user.RecoveryCodeHashs)
		}
		return ErrInvalidCredentials
	}

	recKey, err := s.vault.DeriveSubkey(vault.PurposeAuthRecovery)
	if err != nil {
		return err
	}
	matched, remaining := ConsumeRecoveryCode(recKey, user.ID, user.RecoveryCodeHashs, cleanRecovery)
	if !matched {
		return ErrInvalidCredentials
	}
	return s.store.UpdateUserTOTP(ctx, user.ID, true, user.TOTPLastStep, remaining)
}

// AuthenticateSession validates a raw __Host-synapse_session token against SQLite and enforces TTL expiry.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (*AuthenticatedSession, error) {
	clean := strings.TrimSpace(rawToken)
	if clean == "" {
		return nil, ErrSessionInvalid
	}
	tokHash := hashTokenSHA256(clean)
	sess, err := s.store.GetSessionByTokenHash(ctx, tokHash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrSessionInvalid
		}
		return nil, err
	}
	now := s.cfg.Now()
	if !now.Before(sess.ExpiresAt) {
		_ = s.store.DeleteSessionByTokenHash(ctx, tokHash)
		return nil, ErrSessionInvalid
	}
	user, err := s.store.GetUserByID(ctx, sess.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			_ = s.store.DeleteSessionByTokenHash(ctx, tokHash)
			return nil, ErrSessionInvalid
		}
		return nil, err
	}

	csrfToken, err := s.deriveSessionCSRF(sess.ID, sess.TokenHash)
	if err != nil {
		return nil, err
	}
	if !constantTimeStringEqual(sess.CSRFTokenHash, hashTokenSHA256(csrfToken)) {
		return nil, ErrSessionInvalid
	}
	_ = s.store.TouchSession(ctx, tokHash, now)
	sess.LastActiveAt = now

	return &AuthenticatedSession{
		User:      toPublicUser(user),
		Session:   *sess,
		CSRFToken: csrfToken,
	}, nil
}

// VerifyCSRF validates candidateCSRF against the authenticated session's CSRF token in constant time.
func (s *Service) VerifyCSRF(authSess *AuthenticatedSession, candidateCSRF string) error {
	if authSess == nil || !constantTimeStringEqual(authSess.CSRFToken, strings.TrimSpace(candidateCSRF)) {
		return ErrCSRFInvalid
	}
	return nil
}

// RequireRole verifies that authSess holds requiredRole (or admin, which is a superset of operator).
func RequireRole(authSess *AuthenticatedSession, requiredRole string) error {
	if authSess == nil {
		return ErrSessionInvalid
	}
	if authSess.User.Role == RoleAdmin {
		return nil
	}
	if authSess.User.Role != requiredRole {
		return ErrForbiddenRole
	}
	return nil
}

// Logout revokes the active session in SQLite and appends an audit record.
func (s *Service) Logout(ctx context.Context, authSess *AuthenticatedSession) error {
	if authSess == nil {
		return ErrSessionInvalid
	}
	if err := s.store.DeleteSessionByTokenHash(ctx, authSess.Session.TokenHash); err != nil {
		return err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + authSess.User.Username,
		Action:  "auth.logout",
		Target:  "sessions/" + authSess.Session.ID,
		Status:  "ok",
		Summary: "User logged out and revoked session",
	})
	return nil
}

// EnrollTOTP generates a Vault-encrypted pending RFC 6238 TOTP secret for authSess.User.
func (s *Service) EnrollTOTP(ctx context.Context, authSess *AuthenticatedSession) (*TOTPEnrollment, error) {
	if authSess == nil {
		return nil, ErrSessionInvalid
	}
	secret, err := GenerateTOTPSecret()
	if err != nil {
		return nil, err
	}
	if err := s.vault.Set(ctx, vault.PurposeAuthTOTP, totpVaultScope, "pending:"+authSess.User.ID, []byte(secret)); err != nil {
		return nil, err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + authSess.User.Username,
		Action:  "auth.totp.enroll",
		Target:  "users/" + authSess.User.Username,
		Status:  "ok",
		Summary: "Generated pending TOTP secret in Vault",
	})
	return &TOTPEnrollment{
		Secret:     secret,
		OTPAuthURI: BuildOTPAuthURI("Synapse", authSess.User.Username, secret),
	}, nil
}

// ActivateTOTP verifies a 6-digit code against the pending TOTP secret, promotes it to active in Vault,
// and returns 8 single-use recovery codes (storing only Vault-keyed HMAC digests in SQLite).
func (s *Service) ActivateTOTP(ctx context.Context, authSess *AuthenticatedSession, code string) ([]string, error) {
	if authSess == nil {
		return nil, ErrSessionInvalid
	}
	pendingBytes, err := s.vault.Get(ctx, vault.PurposeAuthTOTP, totpVaultScope, "pending:"+authSess.User.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrTOTPNotPending
		}
		return nil, err
	}
	matched, step := VerifyTOTPCode(string(pendingBytes), code, s.cfg.Now(), 0)
	if !matched {
		return nil, ErrInvalidCredentials
	}
	if err := s.vault.Set(ctx, vault.PurposeAuthTOTP, totpVaultScope, "active:"+authSess.User.ID, pendingBytes); err != nil {
		return nil, err
	}
	_ = s.vault.Delete(ctx, totpVaultScope, "pending:"+authSess.User.ID)

	recKey, err := s.vault.DeriveSubkey(vault.PurposeAuthRecovery)
	if err != nil {
		return nil, err
	}
	plainCodes, digests, err := GenerateRecoveryCodes(recKey, authSess.User.ID, RecoveryCodeCount)
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateUserTOTP(ctx, authSess.User.ID, true, step, digests); err != nil {
		return nil, err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + authSess.User.Username,
		Action:  "auth.totp.activate",
		Target:  "users/" + authSess.User.Username,
		Status:  "ok",
		Summary: "Activated RFC 6238 TOTP and generated 8 single-use recovery codes",
	})
	return plainCodes, nil
}

// DisableTOTP verifies current password and second factor, then disables TOTP and wipes Vault TOTP secrets.
func (s *Service) DisableTOTP(ctx context.Context, authSess *AuthenticatedSession, password, totpCode, recoveryCode string) error {
	if authSess == nil {
		return ErrSessionInvalid
	}
	user, err := s.store.GetUserByID(ctx, authSess.User.ID)
	if err != nil {
		return err
	}
	if !user.TOTPEnabled {
		return ErrTOTPNotEnabled
	}
	pwOK, pwErr := VerifyPassword(password, user.PasswordHash)
	if pwErr != nil || !pwOK {
		return ErrInvalidCredentials
	}
	if err := s.verifySecondFactorOnLogin(ctx, user, totpCode, recoveryCode); err != nil {
		return err
	}
	_ = s.vault.Delete(ctx, totpVaultScope, "active:"+user.ID)
	_ = s.vault.Delete(ctx, totpVaultScope, "pending:"+user.ID)
	if err := s.store.UpdateUserTOTP(ctx, user.ID, false, 0, []string{}); err != nil {
		return err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + user.Username,
		Action:  "auth.totp.disable",
		Target:  "users/" + user.Username,
		Status:  "ok",
		Summary: "Disabled TOTP and purged encrypted seed from Vault",
	})
	return nil
}

// CreateUser allows an authenticated admin to provision an admin or operator user account.
func (s *Service) CreateUser(ctx context.Context, actor *AuthenticatedSession, username, password, role string) (*PublicUser, error) {
	if err := RequireRole(actor, RoleAdmin); err != nil {
		return nil, err
	}
	cleanUser := strings.TrimSpace(username)
	if !usernamePattern.MatchString(cleanUser) {
		return nil, ErrInvalidUsername
	}
	cleanRole := strings.TrimSpace(role)
	if cleanRole != RoleAdmin && cleanRole != RoleOperator {
		return nil, ErrInvalidRole
	}
	pwHash, err := HashPasswordWithParams(password, s.cfg.Argon2)
	if err != nil {
		return nil, err
	}
	id, err := randomPrefixedHex("usr_", 16)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Now()
	u := store.User{
		ID:           id,
		Username:     cleanUser,
		PasswordHash: pwHash,
		Role:         cleanRole,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateUser(ctx, u); err != nil {
		return nil, err
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   "user:" + actor.User.Username,
		Action:  "auth.user.create",
		Target:  "users/" + cleanUser,
		Status:  "ok",
		Summary: fmt.Sprintf("Created %s user %s", cleanRole, cleanUser),
		Details: map[string]any{"role": cleanRole},
	})
	pub := toPublicUser(&u)
	return &pub, nil
}

// BuildSessionCookie builds the ADR-022 __Host-synapse_session cookie (Secure, HttpOnly, SameSite=Lax, Path=/).
func BuildSessionCookie(rawToken string, ttl time.Duration) *http.Cookie {
	maxAge := int(ttl.Seconds())
	if maxAge < 60 {
		maxAge = 60
	}
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

// BuildClearSessionCookie builds an expired __Host-synapse_session cookie for logout.
func BuildClearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	}
}

func (s *Service) issueSession(ctx context.Context, user *store.User, ipAddr, userAgent string) (*AuthResult, error) {
	_, _ = s.store.PruneExpiredSessions(ctx, s.cfg.Now())

	sessID, err := randomPrefixedHex("sess_", 16)
	if err != nil {
		return nil, err
	}
	rawToken, err := randomPrefixedHex("syn_sess_", 32)
	if err != nil {
		return nil, err
	}
	tokHash := hashTokenSHA256(rawToken)
	csrfToken, err := s.deriveSessionCSRF(sessID, tokHash)
	if err != nil {
		return nil, err
	}

	now := s.cfg.Now()
	exp := now.Add(s.cfg.SessionTTL)
	sess := store.Session{
		ID:            sessID,
		TokenHash:     tokHash,
		CSRFTokenHash: hashTokenSHA256(csrfToken),
		UserID:        user.ID,
		Role:          user.Role,
		IPAddress:     strings.TrimSpace(ipAddr),
		UserAgent:     strings.TrimSpace(userAgent),
		CreatedAt:     now,
		LastActiveAt:  now,
		ExpiresAt:     exp,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return nil, err
	}
	return &AuthResult{
		User:            toPublicUser(user),
		RawSessionToken: rawToken,
		CSRFToken:       csrfToken,
		ExpiresAt:       exp,
	}, nil
}

func (s *Service) deriveSessionCSRF(sessionID, tokenHash string) (string, error) {
	subkey, err := s.vault.DeriveSubkey(vault.PurposeAuthCSRF)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, subkey)
	_, _ = mac.Write([]byte(sessionID + ":" + tokenHash))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func hashTokenSHA256(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomPrefixedHex(prefix string, numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func constantTimeStringEqual(expected, candidate string) bool {
	if expected == "" || candidate == "" {
		return false
	}
	expHash := sha256.Sum256([]byte(expected))
	candHash := sha256.Sum256([]byte(candidate))
	hashEq := subtle.ConstantTimeCompare(expHash[:], candHash[:])
	lenEq := subtle.ConstantTimeEq(int32(len(expected)), int32(len(candidate)))
	return (hashEq & lenEq) == 1
}

func toPublicUser(u *store.User) PublicUser {
	return PublicUser{
		ID:          u.ID,
		Username:    u.Username,
		Role:        u.Role,
		TOTPEnabled: u.TOTPEnabled,
	}
}
