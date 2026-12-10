package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestAuthEdgeCasesNilSessionGuardsAndClosedStoreErrors(t *testing.T) {
	ctx := context.Background()

	// Nil AuthenticatedSession guardrails
	if err := RequireRole(nil, RoleAdmin); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for nil RequireRole, got %v", err)
	}
	svc, st, _, aud, dataDir := newTestAuthHarness(t, nil)

	if err := svc.Logout(ctx, nil); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for nil Logout, got %v", err)
	}
	if _, err := svc.EnrollTOTP(ctx, nil); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for nil EnrollTOTP, got %v", err)
	}
	if _, err := svc.ActivateTOTP(ctx, nil, "123456"); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for nil ActivateTOTP, got %v", err)
	}
	if err := svc.DisableTOTP(ctx, nil, "StrongAdminPassword!2026", "123456", ""); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid for nil DisableTOTP, got %v", err)
	}

	// Default NewService config branches (zero SessionTTL, zero Argon2, empty DataDir, nil Now)
	v2, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	defaultSvc, err := NewService(ctx, st, v2, aud, Config{})
	if err != nil || defaultSvc.SessionTTL() != DefaultSessionTTL {
		t.Fatalf("expected default SessionTTL, got %v (%v)", defaultSvc, err)
	}

	// Cookie short TTL clamping & RateLimitError message
	shortCookie := BuildSessionCookie("tok", 5*time.Second)
	if shortCookie.MaxAge != 60 {
		t.Fatalf("expected MaxAge clamped to 60, got %d", shortCookie.MaxAge)
	}
	rle := &RateLimitError{RetryAfterSec: 42}
	if !strings.Contains(rle.Error(), "42s") {
		t.Fatalf("unexpected RateLimitError string: %s", rle.Error())
	}

	// TOTP and RecoveryCode validation edge cases
	uri := BuildOTPAuthURI("", "alice", "JBSWY3DPEHPK3PXP")
	if !strings.Contains(uri, "issuer=Synapse") {
		t.Fatalf("expected default Synapse issuer in URI: %s", uri)
	}
	if _, _, err := ComputeTOTPCode("", time.Now()); err == nil {
		t.Fatal("expected error on empty TOTP secret")
	}
	if _, _, err := ComputeTOTPCode("!!!INVALID_BASE32!!!", time.Now()); err == nil {
		t.Fatal("expected error on invalid base32 TOTP secret")
	}
	if ok, _ := VerifyTOTPCode("JBSWY3DPEHPK3PXP", "12", time.Now(), 0); ok {
		t.Fatal("expected short TOTP candidate to fail")
	}
	if ok, _ := VerifyTOTPCode("!!!BAD!!!", "123456", time.Now(), 0); ok {
		t.Fatal("expected bad base32 in VerifyTOTPCode to fail")
	}
	if _, _, err := GenerateRecoveryCodes([]byte("short"), "u1", 8); err == nil {
		t.Fatal("expected error for short recovery HMAC key")
	}
	if ok, _ := ConsumeRecoveryCode([]byte("short"), "u1", []string{"abc"}, "CODE"); ok {
		t.Fatal("expected false for short recovery HMAC key")
	}
	if ok, _ := ConsumeRecoveryCode([]byte("0123456789abcdef0123456789abcdef"), "u1", nil, ""); ok {
		t.Fatal("expected false for empty recovery candidate")
	}

	// Setup edge cases: duplicate operator=admin username, weak operator password
	setupTok, _, _ := svc.EnsureSetupToken(ctx)
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:       setupTok,
		AdminUsername:    "admin",
		AdminPassword:    "StrongAdminPassword!2026",
		OperatorUsername: "admin",
		OperatorPassword: "ReadOnlyOperator!2026",
	}); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("expected ErrInvalidUsername when operator==admin, got %v", err)
	}
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:       setupTok,
		AdminPassword:    "StrongAdminPassword!2026",
		OperatorPassword: "short",
	}); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword on weak operator password, got %v", err)
	}

	// Complete setup with default operator username, test wrong password + wrong recovery code + CreateUser edge cases
	res, err := svc.SetupInitialAdmin(ctx, SetupRequest{
		SetupToken:       setupTok,
		AdminPassword:    "StrongAdminPassword!2026",
		OperatorPassword: "ReadOnlyOperator!2026",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, LoginRequest{
		Username:  "operator",
		Password:  "WrongOperatorPassword!2026",
		IPAddress: "127.0.0.9",
	}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for wrong password on existing user, got %v", err)
	}
	// EnsureSetupToken after setup returns setupRequired=false
	tokAfter, reqAfter, err := svc.EnsureSetupToken(ctx)
	if err != nil || reqAfter || tokAfter != "" {
		t.Fatalf("expected no setup token after bootstrap, got tok=%q req=%v err=%v", tokAfter, reqAfter, err)
	}

	adminSess, err := svc.AuthenticateSession(ctx, res.RawSessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, adminSess, "bad name!", "AnotherValidPass!2026", RoleOperator); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("expected ErrInvalidUsername, got %v", err)
	}
	if _, err := svc.CreateUser(ctx, adminSess, "valid-op", "short", RoleOperator); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("expected ErrWeakPassword, got %v", err)
	}
	if _, err := svc.CreateUser(ctx, adminSess, "admin", "AnotherValidPass!2026", RoleOperator); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected store.ErrConflict on duplicate username, got %v", err)
	}

	// Closed store error propagation
	_ = st.Close()
	if _, err := svc.IsSetupRequired(ctx); err == nil {
		t.Fatal("expected error on closed IsSetupRequired")
	}
	if _, _, err := svc.EnsureSetupToken(ctx); err == nil {
		t.Fatal("expected error on closed EnsureSetupToken")
	}
	if _, err := svc.SetupInitialAdmin(ctx, SetupRequest{SetupToken: "x", AdminPassword: "StrongAdminPassword!2026"}); err == nil {
		t.Fatal("expected error on closed SetupInitialAdmin")
	}
	if _, err := svc.Login(ctx, LoginRequest{Username: "admin", Password: "StrongAdminPassword!2026"}); err == nil {
		t.Fatal("expected error on closed Login")
	}
	if _, err := svc.AuthenticateSession(ctx, res.RawSessionToken); err == nil {
		t.Fatal("expected error on closed AuthenticateSession")
	}
	if err := svc.Logout(ctx, adminSess); err == nil {
		t.Fatal("expected error on closed Logout")
	}
}
