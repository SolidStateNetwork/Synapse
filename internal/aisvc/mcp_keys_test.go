package aisvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMCPKeysCreateVerifyExpireRevokeAndNoHashLeak(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	expFuture := fx.now.Add(1 * time.Hour).UTC().Format(time.RFC3339)
	expPast := fx.now.Add(-1 * time.Hour).UTC().Format(time.RFC3339)

	badCalls := []struct {
		label     string
		scopes    []string
		expiresAt string
	}{
		{label: "", scopes: []string{"read"}},
		{label: "Empty Scopes", scopes: nil},
		{label: "Bad Scope", scopes: []string{"root"}},
		{label: "Bad Expiry", scopes: []string{"read"}, expiresAt: "not-a-date"},
		{label: "Past Expiry", scopes: []string{"read"}, expiresAt: expPast},
	}
	for _, in := range badCalls {
		if _, err := fx.svc.CreateMCPKey(ctx, "user:admin", in.label, in.scopes, in.expiresAt); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("CreateMCPKey(%+v) = %v, want ErrInvalidInput", in, err)
		}
	}

	created, err := fx.svc.CreateMCPKey(ctx, "user:admin", "Cursor Local Read", []string{"read", "read", "execute"}, expFuture)
	if err != nil {
		t.Fatalf("CreateMCPKey: %v", err)
	}
	if !strings.HasPrefix(created.PlaintextKey, MCPKeyPrefix) || len(created.PlaintextKey) != len(MCPKeyPrefix)+64 {
		t.Fatalf("unexpected plaintext key format: len=%d", len(created.PlaintextKey))
	}
	if len(created.Key.Scopes) != 2 {
		t.Fatalf("expected deduplicated scopes, got %+v", created.Key.Scopes)
	}

	// Verify DB holds ONLY SHA-256 hash, never plaintext key.
	var storedHash string
	if err := fx.store.ReaderDB().QueryRowContext(
		ctx,
		`SELECT key_hash_sha256 FROM ai_mcp_keys WHERE id=?`,
		created.Key.ID,
	).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if storedHash == created.PlaintextKey || len(storedHash) != 64 {
		t.Fatalf("invalid stored hash %q", storedHash)
	}

	// List/Get JSON must contain neither plaintext key nor SHA-256 hash.
	listed, err := fx.svc.ListMCPKeys(ctx)
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListMCPKeys = %+v (%v)", listed, err)
	}
	rawJSON, _ := json.Marshal(listed)
	if strings.Contains(string(rawJSON), created.PlaintextKey) || strings.Contains(string(rawJSON), storedHash) {
		t.Fatalf("ListMCPKeys leaked secret or hash: %s", string(rawJSON))
	}

	// Valid verification succeeds and touches last_used_at.
	verified, err := fx.svc.VerifyMCPKey(ctx, created.PlaintextKey)
	if err != nil || verified.ID != created.Key.ID || verified.LastUsedAt == nil {
		t.Fatalf("VerifyMCPKey valid failed: %+v (%v)", verified, err)
	}

	// Invalid formats & unknown key fail with ErrInvalidMCPKey.
	for _, bad := range []string{"", "wrong_prefix_123", MCPKeyPrefix + "zzz", MCPKeyPrefix + strings.Repeat("0", 64)} {
		if _, err := fx.svc.VerifyMCPKey(ctx, bad); !errors.Is(err, ErrInvalidMCPKey) {
			t.Fatalf("VerifyMCPKey(%q) = %v, want ErrInvalidMCPKey", bad, err)
		}
	}

	// Expiry check.
	fx.now = fx.now.Add(2 * time.Hour)
	if _, err := fx.svc.VerifyMCPKey(ctx, created.PlaintextKey); !errors.Is(err, ErrInvalidMCPKey) {
		t.Fatalf("expired VerifyMCPKey = %v, want ErrInvalidMCPKey", err)
	}

	// Non-expiring key + revocation check.
	perm, err := fx.svc.CreateMCPKey(ctx, "user:admin", "Permanent Admin", []string{"read", "execute", "admin"}, "")
	if err != nil {
		t.Fatalf("CreateMCPKey permanent: %v", err)
	}
	if _, err := fx.svc.VerifyMCPKey(ctx, perm.PlaintextKey); err != nil {
		t.Fatalf("VerifyMCPKey permanent failed: %v", err)
	}
	if err := fx.svc.RevokeMCPKey(ctx, "user:admin", perm.Key.ID); err != nil {
		t.Fatalf("RevokeMCPKey: %v", err)
	}
	if _, err := fx.svc.VerifyMCPKey(ctx, perm.PlaintextKey); !errors.Is(err, ErrInvalidMCPKey) {
		t.Fatalf("revoked VerifyMCPKey = %v, want ErrInvalidMCPKey", err)
	}
	if err := fx.svc.RevokeMCPKey(ctx, "user:admin", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing RevokeMCPKey = %v, want ErrNotFound", err)
	}
	if gotMeta, err := fx.svc.GetMCPKey(ctx, perm.Key.ID); err != nil || gotMeta.RevokedAt == nil {
		t.Fatalf("GetMCPKey after revoke = %+v (%v)", gotMeta, err)
	}
	if _, err := fx.svc.GetMCPKey(ctx, "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetMCPKey bad id = %v, want ErrInvalidInput", err)
	}
	if _, err := fx.svc.CreateMCPKey(ctx, "", "x", []string{"read"}, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CreateMCPKey bad actor = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.RevokeMCPKey(ctx, "", perm.Key.ID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RevokeMCPKey bad actor = %v, want ErrInvalidInput", err)
	}
	if err := fx.svc.RevokeMCPKey(ctx, "user:admin", "BAD_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RevokeMCPKey bad id = %v, want ErrInvalidInput", err)
	}
	// Non-hex character in body fails VerifyMCPKey.
	if _, err := fx.svc.VerifyMCPKey(ctx, MCPKeyPrefix+strings.Repeat("g", 64)); !errors.Is(err, ErrInvalidMCPKey) {
		t.Fatalf("VerifyMCPKey non-hex 64 = %v, want ErrInvalidMCPKey", err)
	}
}
