package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

var fastTestArgon2 = Argon2Params{
	Memory:      8 * 1024,
	Iterations:  1,
	Parallelism: 1,
	SaltLength:  16,
	KeyLength:   32,
}

func newTestAuthHarness(t *testing.T, nowFn func() time.Time) (*Service, *store.Store, *vault.Vault, *audit.Logger, string) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv(vault.MasterKeyEnvVar, "")

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ctx, st, v, aud, Config{
		DataDir:              dataDir,
		SessionTTL:           12 * time.Hour,
		Argon2:               fastTestArgon2,
		RateLimitMaxFailures: 3,
		RateLimitWindow:      time.Minute,
		Now:                  nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, v, aud, dataDir
}

func TestArgon2idDefaultAndMalformedPHCHashes(t *testing.T) {
	if err := ValidatePasswordStrength("short-11chr"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword for <12 chars, got %v", err)
	}
	if err := ValidatePasswordStrength(strings.Repeat("x", 257)); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword for >256 chars, got %v", err)
	}
	if _, err := HashPasswordWithParams("ValidPassword!2026", Argon2Params{Memory: 1024}); err == nil {
		t.Fatal("expected error for weak Argon2Params")
	}

	hash, err := HashPassword("StrongAdminPassword!2026")
	if err != nil {
		t.Fatalf("HashPassword default params failed: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("unexpected PHC format: %s", hash)
	}
	ok, err := VerifyPassword("StrongAdminPassword!2026", hash)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword valid failed: ok=%v err=%v", ok, err)
	}
	okWrong, err := VerifyPassword("WrongPasswordAttempt!2026", hash)
	if err != nil || okWrong {
		t.Fatalf("VerifyPassword wrong should return false, nil; got %v, %v", okWrong, err)
	}

	malformed := []string{
		"not-a-phc-string",
		"$bcrypt$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=99$m=65536,t=3,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=19$badparams$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=0,t=3,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=8192,t=1,p=1$***$aGFzaA",
		"$argon2id$v=19$m=8192,t=1,p=1$c2FsdA$short",
	}
	for _, m := range malformed {
		if _, err := VerifyPassword("StrongAdminPassword!2026", m); !errors.Is(err, ErrMalformedHash) {
			t.Fatalf("expected ErrMalformedHash for %q, got %v", m, err)
		}
	}
}

func TestSetupBootstrapSessionExpiryCSRFLogoutAndRBAC(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	svc, _, _, aud, _ := newTestAuthHarness(t, func() time.Time { return now })

	if _, err := NewService(ctx, nil, nil, nil, Config{}); err == nil {
		t.Fatal("expected error for nil dependencies")
	}

	// Setup token file exists with 0600 permissions before initial bootstrap
	setupTok, needed, err := svc.EnsureSetupToken(ctx)
	if err != nil || !needed || !strings.HasPrefix(setupTok, "syn_setup_") {
		t.Fatalf("EnsureSetupToken: tok=%q needed=%v err=%v", setupTok, needed, err)
	}
	stInfo, err := os.Stat(svc.SetupTokenPath())
	if err != nil {
		t.Fatalf("stat setup token file: %v", err)
	}
	if runtime.GOOS != "windows" && stInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 setup token file, got %o", stInfo.Mode().Perm())
	}

	// Login before setup must fail with ErrSetupRequired
	if _, err := svc.Login(ctx, LoginRequest{Username: "admin", Password: "StrongAdminPassword!2026"}); !errors.Is(err, ErrSetupRequired) {
		t.Fatalf("expected ErrSetupRequired before setup, got %v", err)
	}

	// Missing setup token -> ErrSetupTokenMissing; wrong setup token -> ErrSetupForbidden
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{AdminPassword: "StrongAdminPassword!2026"}); !errors.Is(err, ErrSetupTokenMissing) {
		t.Fatalf("expected ErrSetupTokenMissing, got %v", err)
	}
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:    "syn_setup_wrong_token_value",
		AdminPassword: "StrongAdminPassword!2026",
	}); !errors.Is(err, ErrSetupForbidden) {
		t.Fatalf("expected ErrSetupForbidden for wrong setup token, got %v", err)
	}

	// Invalid username / weak password during setup rejected without consuming setup token
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:    setupTok,
		AdminUsername: "bad user!",
		AdminPassword: "StrongAdminPassword!2026",
	}); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("expected ErrInvalidUsername, got %v", err)
	}
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:    setupTok,
		AdminPassword: "short",
	}); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword, got %v", err)
	}

	// Valid one-time setup creates admin + optional operator, deletes token file, and returns 12h session
	setupRes, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:       setupTok,
		AdminPassword:    "StrongAdminPassword!2026",
		OperatorUsername: "ops-reader",
		OperatorPassword: "ReadOnlyOperator!2026",
		IPAddress:        "127.0.0.1",
		UserAgent:        "SynapseTest/1.0",
	})
	if err != nil {
		t.Fatalf("SetupInitialAdmin failed: %v", err)
	}
	if setupRes.User.Role != RoleAdmin || setupRes.CSRFToken == "" || !setupRes.ExpiresAt.Equal(now.Add(12*time.Hour)) {
		t.Fatalf("unexpected setup AuthResult: %+v", setupRes)
	}
	if _, err := os.Stat(svc.SetupTokenPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected setup token file unlinked after bootstrap, got %v", err)
	}

	// Replaying the consumed setup token MUST return ErrSetupForbidden (maps to 403!)
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:    setupTok,
		AdminPassword: "AttackerPassword!2026",
	}); !errors.Is(err, ErrSetupForbidden) {
		t.Fatalf("expected ErrSetupForbidden on setup replay, got %v", err)
	}

	// Verify __Host- cookie attributes
	cookie := BuildSessionCookie(setupRes.RawSessionToken, svc.SessionTTL())
	if cookie.Name != "__Host-synapse_session" || cookie.Path != "/" || cookie.Domain != "" || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie violates ADR-022 __Host- requirements: %+v", cookie)
	}
	clearCookie := BuildClearSessionCookie()
	if clearCookie.Name != SessionCookieName || clearCookie.MaxAge != -1 || !clearCookie.Secure || !clearCookie.HttpOnly {
		t.Fatalf("unexpected clear cookie: %+v", clearCookie)
	}

	// Session authentication & CSRF enforcement
	if _, err := svc.AuthenticateSession(ctx, ""); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for empty token, got %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, "syn_sess_unknown"); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for unknown token, got %v", err)
	}
	adminSess, err := svc.AuthenticateSession(ctx, setupRes.RawSessionToken)
	if err != nil || adminSess.CSRFToken != setupRes.CSRFToken {
		t.Fatalf("AuthenticateSession failed: %+v (%v)", adminSess, err)
	}
	if err := svc.VerifyCSRF(adminSess, ""); !errors.Is(err, ErrCSRFInvalid) {
		t.Fatalf("expected ErrCSRFInvalid for empty CSRF, got %v", err)
	}
	if err := svc.VerifyCSRF(adminSess, "forged-csrf"); !errors.Is(err, ErrCSRFInvalid) {
		t.Fatalf("expected ErrCSRFInvalid for wrong CSRF, got %v", err)
	}
	if err := svc.VerifyCSRF(adminSess, adminSess.CSRFToken); err != nil {
		t.Fatalf("expected valid CSRF, got %v", err)
	}

	// RBAC: operator cannot RequireRole(admin) or CreateUser
	opLogin, err := svc.Login(ctx, LoginRequest{
		Username:  "ops-reader",
		Password:  "ReadOnlyOperator!2026",
		IPAddress: "127.0.0.1",
	})
	if err != nil || opLogin.User.Role != RoleOperator {
		t.Fatalf("operator login failed: %+v (%v)", opLogin, err)
	}
	opSess, err := svc.AuthenticateSession(ctx, opLogin.RawSessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequireRole(opSess, RoleOperator); err != nil {
		t.Fatalf("operator should satisfy RoleOperator: %v", err)
	}
	if err := RequireRole(opSess, RoleAdmin); !errors.Is(err, ErrForbiddenRole) {
		t.Fatalf("expected ErrForbiddenRole for operator on admin check, got %v", err)
	}
	if _, err := svc.CreateUser(ctx, opSess, "new-op", "AnotherValidPass!2026", RoleOperator); !errors.Is(err, ErrForbiddenRole) {
		t.Fatalf("expected ErrForbiddenRole when operator tries CreateUser, got %v", err)
	}
	if _, err := svc.CreateUser(ctx, adminSess, "ops-2", "AnotherValidPass!2026", "invalid-role"); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("expected ErrInvalidRole, got %v", err)
	}
	createdOp, err := svc.CreateUser(ctx, adminSess, "ops-2", "AnotherValidPass!2026", RoleOperator)
	if err != nil || createdOp.Role != RoleOperator {
		t.Fatalf("admin CreateUser failed: %+v (%v)", createdOp, err)
	}

	// Advance clock past 12h TTL -> opSess expires automatically
	now = now.Add(12*time.Hour + time.Second)
	if _, err := svc.AuthenticateSession(ctx, opLogin.RawSessionToken); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected expired session ErrSessionInvalid, got %v", err)
	}

	// Fresh login & explicit logout revokes session immediately
	freshAdmin, err := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		IPAddress: "127.0.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	freshSess, err := svc.AuthenticateSession(ctx, freshAdmin.RawSessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Logout(ctx, freshSess); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, freshAdmin.RawSessionToken); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid after Logout, got %v", err)
	}

	// Audit chain must remain 100% valid across all auth mutations
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid || rep.TotalEntries < 5 {
		t.Fatalf("expected valid audit chain after auth lifecycle, got %+v (%v)", rep, err)
	}
}

func TestVaultTOTPReplayGuardSingleUseRecoveryCodesAndRateLimiting(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	svc, st, _, _, _ := newTestAuthHarness(t, func() time.Time { return now })

	tok, _, _ := svc.EnsureSetupToken(ctx)
	setupRes, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:    tok,
		AdminPassword: "StrongAdminPassword!2026",
		IPAddress:     "127.0.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	adminSess, err := svc.AuthenticateSession(ctx, setupRes.RawSessionToken)
	if err != nil {
		t.Fatal(err)
	}

	// Activate before enroll fails with ErrTOTPNotPending; Disable before enable fails with ErrTOTPNotEnabled
	if _, err := svc.ActivateTOTP(ctx, adminSess, "123456"); !errors.Is(err, ErrTOTPNotPending) {
		t.Fatalf("expected ErrTOTPNotPending, got %v", err)
	}
	if err := svc.DisableTOTP(ctx, adminSess, "StrongAdminPassword!2026", "123456", ""); !errors.Is(err, ErrTOTPNotEnabled) {
		t.Fatalf("expected ErrTOTPNotEnabled, got %v", err)
	}

	// Enroll TOTP -> encrypted in Vault, NOT plaintext in users table!
	enrollment, err := svc.EnrollTOTP(ctx, adminSess)
	if err != nil || enrollment.Secret == "" || !strings.HasPrefix(enrollment.OTPAuthURI, "otpauth://totp/") {
		t.Fatalf("EnrollTOTP failed: %+v (%v)", enrollment, err)
	}
	if _, err := svc.ActivateTOTP(ctx, adminSess, "000000"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials on wrong TOTP code, got %v", err)
	}

	code1, _, err := ComputeTOTPCode(enrollment.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	recoveryCodes, err := svc.ActivateTOTP(ctx, adminSess, code1)
	if err != nil || len(recoveryCodes) != RecoveryCodeCount {
		t.Fatalf("ActivateTOTP failed: codes=%d err=%v", len(recoveryCodes), err)
	}

	// Verify SQLite users table stores zero plaintext recovery codes or TOTP secrets
	dbUser, err := st.GetUserByID(ctx, adminSess.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rc := range recoveryCodes {
		for _, storedHash := range dbUser.RecoveryCodeHashs {
			if storedHash == rc || strings.Contains(storedHash, enrollment.Secret) {
				t.Fatal("plaintext recovery code or TOTP secret leaked into users table")
			}
		}
	}

	// Login without second factor fails with ErrTOTPRequired
	if _, err := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		IPAddress: "127.0.0.2",
	}); !errors.Is(err, ErrTOTPRequired) {
		t.Fatalf("expected ErrTOTPRequired when TOTP enabled, got %v", err)
	}

	// Replaying the SAME time-step code1 (already consumed by ActivateTOTP at `now`) MUST fail!
	if _, err := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		TOTPCode:  code1,
		IPAddress: "127.0.0.2",
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected TOTP replay rejection in same 30s window, got %v", err)
	}

	// Advance 60 seconds -> new TOTP step succeeds
	now = now.Add(60 * time.Second)
	code2, _, _ := ComputeTOTPCode(enrollment.Secret, now)
	if _, err := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		TOTPCode:  code2,
		IPAddress: "127.0.0.2",
	}); err != nil {
		t.Fatalf("expected valid TOTP login at new step, got %v", err)
	}

	// Single-use recovery code works ONCE and fails on replay!
	if _, err := svc.Login(ctx, LoginRequest{
		Username:     "admin",
		Password:     "StrongAdminPassword!2026",
		RecoveryCode: recoveryCodes[0],
		IPAddress:    "127.0.0.3",
	}); err != nil {
		t.Fatalf("expected valid single-use recovery code login, got %v", err)
	}
	if _, err := svc.Login(ctx, LoginRequest{
		Username:     "admin",
		Password:     "StrongAdminPassword!2026",
		RecoveryCode: recoveryCodes[0],
		IPAddress:    "127.0.0.3",
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected consumed recovery code replay to fail, got %v", err)
	}

	// Disable TOTP using second recovery code, then password-only login works again
	if err := svc.DisableTOTP(ctx, adminSess, "WrongPass!2026", "", recoveryCodes[1]); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials on wrong password during DisableTOTP, got %v", err)
	}
	if err := svc.DisableTOTP(ctx, adminSess, "StrongAdminPassword!2026", "", recoveryCodes[1]); err != nil {
		t.Fatalf("DisableTOTP failed: %v", err)
	}
	if _, err := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		IPAddress: "127.0.0.4",
	}); err != nil {
		t.Fatalf("expected password-only login after DisableTOTP, got %v", err)
	}

	// Rate limit brute-force check (maxFailures=3 in test harness)
	for i := 0; i < 3; i++ {
		_, err := svc.Login(ctx, LoginRequest{
			Username:  fmt.Sprintf("unknown-%d", i),
			Password:  "WrongPasswordAttempt!2026",
			IPAddress: "198.51.100.44",
		})
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: expected ErrInvalidCredentials, got %v", i, err)
		}
	}
	_, rlErr := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		IPAddress: "198.51.100.44",
	})
	var rateErr *RateLimitError
	if !errors.Is(rlErr, ErrRateLimited) || !errors.As(rlErr, &rateErr) || rateErr.RetryAfterSec < 1 {
		t.Fatalf("expected RateLimitError with RetryAfterSec >= 1, got %v", rlErr)
	}

	// Advancing past window clears rate limit
	now = now.Add(2 * time.Minute)
	if _, err := svc.Login(ctx, LoginRequest{
		Username:  "admin",
		Password:  "StrongAdminPassword!2026",
		IPAddress: "198.51.100.44",
	}); err != nil {
		t.Fatalf("expected login allowed after rate-limit window elapsed, got %v", err)
	}

	// Exercise rate limiter bucket cap eviction
	lim := NewLoginRateLimiter(0, 0, nil)
	lim.maxBuckets = 4
	for i := 0; i < 8; i++ {
		lim.RecordFailure(fmt.Sprintf("192.0.2.%d", i), "")
	}
	if len(lim.buckets) > 4 {
		t.Fatalf("expected bounded limiter buckets <= 4, got %d", len(lim.buckets))
	}
}
