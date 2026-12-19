package mcp

import (
	"strconv"
	"testing"
	"time"
)

func TestHMACVerifierValidExpiredReplayedAndTampered(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 2, 30, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// Required with empty/whitespace secret MUST fail.
	if _, err := NewHMACVerifier("   ", true, clock); err == nil {
		t.Fatal("expected error for empty secret when HMAC signing is required")
	}

	// Optional with empty secret returns disabled verifier (nil).
	disabled, err := NewHMACVerifier("", false, clock)
	if err != nil || disabled != nil {
		t.Fatalf("expected nil verifier when disabled, got %v, err=%v", disabled, err)
	}

	secret := "test-hmac-secret-key-0123456789"
	v, err := NewHMACVerifier(secret, true, clock)
	if err != nil {
		t.Fatalf("NewHMACVerifier failed: %v", err)
	}

	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	nonce := "nonce-abc-123"
	sig := SignRequest(secret, ts, nonce, body)

	// 1. Valid signature succeeds.
	if err := v.Verify(ts, nonce, sig, body); err != nil {
		t.Fatalf("valid HMAC signature failed: %v", err)
	}

	// 2. Replayed nonce MUST fail.
	if err := v.Verify(ts, nonce, sig, body); err == nil {
		t.Fatal("expected replayed nonce to fail")
	}

	// 3. Valid signature with sha256= prefix and fresh nonce succeeds.
	nonce2 := "nonce-abc-124"
	sig2 := "sha256=" + SignRequest(secret, ts, nonce2, body)
	if err := v.Verify(ts, nonce2, sig2, body); err != nil {
		t.Fatalf("valid sha256= prefixed signature failed: %v", err)
	}

	// 4. Tampered body MUST fail.
	nonce3 := "nonce-abc-125"
	sig3 := SignRequest(secret, ts, nonce3, body)
	if err := v.Verify(ts, nonce3, sig3, []byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)); err == nil {
		t.Fatal("expected tampered body to fail")
	}

	// 5. Expired timestamp (> 60s skew) MUST fail.
	expiredTS := strconv.FormatInt(now.Add(-61*time.Second).Unix(), 10)
	nonce4 := "nonce-abc-126"
	sig4 := SignRequest(secret, expiredTS, nonce4, body)
	if err := v.Verify(expiredTS, nonce4, sig4, body); err == nil {
		t.Fatal("expected expired timestamp (> 60s) to fail")
	}

	// 6. Future timestamp (> 60s skew) MUST fail.
	futureTS := strconv.FormatInt(now.Add(61*time.Second).Unix(), 10)
	nonce5 := "nonce-abc-127"
	sig5 := SignRequest(secret, futureTS, nonce5, body)
	if err := v.Verify(futureTS, nonce5, sig5, body); err == nil {
		t.Fatal("expected future timestamp (> 60s) to fail")
	}

	// 7. Missing headers or bad hex MUST fail.
	if err := v.Verify("", nonce, sig, body); err == nil {
		t.Fatal("expected missing timestamp to fail")
	}
	if err := v.Verify(ts, "", sig, body); err == nil {
		t.Fatal("expected missing nonce to fail")
	}
	if err := v.Verify(ts, "nonce-bad-sig", "not-valid-hex!!", body); err == nil {
		t.Fatal("expected invalid hex signature to fail")
	}
	if err := v.Verify("not-a-timestamp", "nonce-bad-ts", sig, body); err == nil {
		t.Fatal("expected non-numeric timestamp to fail")
	}
	if err := v.Verify(ts, "nonce\x00ctrl", sig, body); err == nil {
		t.Fatal("expected control char nonce to fail")
	}

	// 8. Replay cache eviction when full.
	v.mu.Lock()
	for i := 0; i < MaxReplayNonces; i++ {
		v.nonces["old-"+strconv.Itoa(i)] = now.Add(-2 * time.Minute)
	}
	v.mu.Unlock()
	freshNonce := "nonce-after-evict"
	freshSig := SignRequest(secret, ts, freshNonce, body)
	if err := v.Verify(ts, freshNonce, freshSig, body); err != nil {
		t.Fatalf("expected eviction + verification to succeed: %v", err)
	}

	// Evict oldest when all nonces are still active.
	v.mu.Lock()
	for i := 0; i < MaxReplayNonces; i++ {
		v.nonces["active-"+strconv.Itoa(i)] = now
	}
	v.mu.Unlock()
	freshNonce2 := "nonce-after-active-evict"
	freshSig2 := SignRequest(secret, ts, freshNonce2, body)
	if err := v.Verify(ts, freshNonce2, freshSig2, body); err != nil {
		t.Fatalf("expected active-oldest eviction to succeed: %v", err)
	}
}
