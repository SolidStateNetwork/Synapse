package securitysvc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestHardenedRedactionDerivedIDAndRecursiveAudit(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)
	if err := env.vlt.Set(ctx, VaultPurposeProjectSecrets, "proj-r", "K", []byte("CustomVaultSecret8899")); err != nil {
		t.Fatal(err)
	}

	// [H-01] Repeated auth scheme keywords, colon/equals sep, Digest multi-param.
	authCases := []struct {
		in   string
		leak []string
	}{
		{"basic Basic dXNlcjpwYXNz", []string{"dXNlcjpwYXNz"}},
		{"failed auth token Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc1234567", []string{"eyJhbGciOiJIUzI1NiJ9", "abc1234567"}},
		{"Bearer token mysecretvalue99", []string{"mysecretvalue99"}},
		{"Bearer: tok_colon_val_999", []string{"tok_colon_val_999"}},
		{`Authorization: Digest username="alice_secret", nonce="nonce_123", opaque="op_456", cnonce="cn_789", response="deadbeef1234"`, []string{"alice_secret", "nonce_123", "op_456", "cn_789", "deadbeef1234"}},
		{"https://mycolonlesssecret@example.test/api", []string{"mycolonlesssecret"}},
		{"sts ASIA0123456789ABCDEF", []string{"ASIA0123456789ABCDEF"}},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMTIzIn0.signature12345", []string{"signature12345"}},
		{"-----BEGIN PGP PRIVATE " + "KEY BLOCK-----\nsecretpgpdata\n-----END PGP PRIVATE " + "KEY BLOCK-----", []string{"secretpgpdata"}},
	}
	for _, tc := range authCases {
		got := scrubWithKnownSecrets(tc.in, nil)
		for _, bad := range tc.leak {
			if strings.Contains(got, bad) {
				t.Fatalf("leaked %q in %q -> %q", bad, tc.in, got)
			}
		}
	}

	// [M-01] Valid JSON preserved after kvSecretRe + escaped quote tail redacted.
	jIn := `{"api_key":"val\"tailsecret","ok":true}`
	jOut := redactKVSecrets(jIn)
	if !json.Valid([]byte(jOut)) || strings.Contains(jOut, "tailsecret") {
		t.Fatalf("expected valid JSON without tailsecret, got %q", jOut)
	}

	// [M-01] stripIPsAndURLs strips = and _ delimited IPs and residual "://".
	sIP := stripIPsAndURLs("src=2001:db8::1 ip_198.51.100.1 proto://bad")
	for _, bad := range []string{"2001:db8::1", "198.51.100.1", "://"} {
		if strings.Contains(sIP, bad) {
			t.Fatalf("expected %q stripped from %q", bad, sIP)
		}
	}
	// [H-01] Expanded safeAlertSummary markers.
	for _, m := range []string{"basic x", "token x", "digest x", "apikey x", "api_key x", "password: x", "secret: x"} {
		if got := safeAlertSummaryWithKnown(m, "fb", nil); got != "fb" {
			t.Fatalf("expected fallback for marker %q, got %q", m, got)
		}
	}

	// [L-07] Recursive appendAudit scrubbing.
	env.svc.appendAudit(ctx, "alice", "security.test.audit", "t", "success", "proj-r", "s CustomVaultSecret8899", map[string]any{
		"slice": []string{"ok", "CustomVaultSecret8899"},
		"any":   []any{map[string]any{"inner": "Bearer eyJtok123456"}},
	})
	var details string
	if err := env.st.ReaderDB().QueryRowContext(ctx, `SELECT details_json FROM audit_logs ORDER BY seq DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(details, "CustomVaultSecret8899") || strings.Contains(details, "eyJtok123456") {
		t.Fatalf("recursive audit leak: %s", details)
	}

	// [L-04] derivedID avoids truncation collisions and sanitizeSlug collapses "..".
	id1 := derivedID("score", strings.Repeat("a", 60), "node-one")
	id2 := derivedID("score", strings.Repeat("a", 60), "node-two")
	if len(id1) > 64 || len(id2) > 64 || id1 == id2 {
		t.Fatalf("derivedID collision or overflow: id1=%q id2=%q", id1, id2)
	}
	if got := sanitizeSlug("a..b..c", 64); strings.Contains(got, "..") {
		t.Fatalf("expected .. collapsed, got %q", got)
	}
	if _, err := validateTenantID(strings.Repeat("t", 65)); err != ErrInvalidInput {
		t.Fatalf("expected long tenant rejected, got %v", err)
	}
	if _, err := validateTenantID("bad\x00tenant"); err != ErrInvalidInput {
		t.Fatalf("expected control char tenant rejected, got %v", err)
	}
}
