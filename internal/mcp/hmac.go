package mcp

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// HeaderMCPTimestamp carries Unix seconds for optional HMAC-SHA256 MCP request signing.
	HeaderMCPTimestamp = "X-Synapse-MCP-Timestamp"
	// HeaderMCPNonce carries a single-use nonce for replay protection.
	HeaderMCPNonce = "X-Synapse-MCP-Nonce"
	// HeaderMCPSignature carries hex HMAC-SHA256(secret, timestamp+"."+nonce+"."+rawBody).
	HeaderMCPSignature = "X-Synapse-MCP-Signature"

	// HMACMaxSkew is the maximum permitted clock skew (±60s) for signed MCP requests.
	HMACMaxSkew = 60 * time.Second
	// MaxReplayNonces bounds the in-memory nonce replay cache.
	MaxReplayNonces = 2048
	maxNonceLength  = 128
)

var (
	// ErrInvalidHMACConfig signals an empty/whitespace secret when HMAC signing is required.
	ErrInvalidHMACConfig = errors.New("mcp: HMAC secret is required and must not be empty")
	// ErrHMACMissingHeaders signals missing timestamp, nonce, or signature headers.
	ErrHMACMissingHeaders = errors.New("mcp: missing required HMAC signing headers")
	// ErrHMACExpired signals a timestamp outside the ±60s skew window.
	ErrHMACExpired = errors.New("mcp: HMAC timestamp outside allowed 60s window")
	// ErrHMACInvalidSignature signals a malformed or mismatched HMAC-SHA256 signature.
	ErrHMACInvalidSignature = errors.New("mcp: invalid HMAC-SHA256 signature")
	// ErrHMACReplay signals a previously seen single-use nonce.
	ErrHMACReplay = errors.New("mcp: replayed HMAC nonce")
)

// HMACVerifier verifies optional HMAC-SHA256 MCP request signatures with bounded nonce replay protection.
type HMACVerifier struct {
	secret []byte
	clock  func() time.Time

	mu     sync.Mutex
	nonces map[string]time.Time
}

// NewHMACVerifier constructs an HMACVerifier. When required is false and secret is empty/whitespace,
// it returns (nil, nil) so signing remains disabled. When required is true and secret is empty/whitespace,
// it fails closed with ErrInvalidHMACConfig.
func NewHMACVerifier(secret string, required bool, clock func() time.Time) (*HMACVerifier, error) {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		if required {
			return nil, ErrInvalidHMACConfig
		}
		return nil, nil
	}
	if clock == nil {
		clock = time.Now
	}
	return &HMACVerifier{
		secret: []byte(trimmed),
		clock:  clock,
		nonces: map[string]time.Time{},
	}, nil
}

// SignRequest computes hex HMAC-SHA256(secret, timestamp + "." + nonce + "." + rawBody).
func SignRequest(secret, timestamp, nonce string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(strings.TrimSpace(secret)))
	_, _ = mac.Write([]byte(strings.TrimSpace(timestamp)))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write([]byte(strings.TrimSpace(nonce)))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify validates timestamp skew (±60s), constant-time HMAC-SHA256 signature, and single-use nonce.
func (v *HMACVerifier) Verify(timestampHeader, nonceHeader, signatureHeader string, rawBody []byte) error {
	tsStr := strings.TrimSpace(timestampHeader)
	nonce := strings.TrimSpace(nonceHeader)
	sigStr := strings.TrimSpace(signatureHeader)
	if tsStr == "" || nonce == "" || sigStr == "" {
		return ErrHMACMissingHeaders
	}
	if len(nonce) > maxNonceLength || hasControlChar(nonce) || hasControlChar(tsStr) {
		return ErrHMACInvalidSignature
	}

	tsSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return ErrHMACExpired
	}
	now := v.clock().UTC()
	skew := now.Sub(time.Unix(tsSec, 0).UTC())
	if skew < 0 {
		skew = -skew
	}
	if skew > HMACMaxSkew {
		return ErrHMACExpired
	}

	cleanSig := sigStr
	if len(cleanSig) >= 7 && strings.EqualFold(cleanSig[:7], "sha256=") {
		cleanSig = cleanSig[7:]
	}
	providedMAC, err := hex.DecodeString(cleanSig)
	if err != nil || len(providedMAC) != sha256.Size {
		return ErrHMACInvalidSignature
	}

	mac := hmac.New(sha256.New, v.secret)
	_, _ = mac.Write([]byte(tsStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write([]byte(nonce))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(rawBody)
	expectedMAC := mac.Sum(nil)

	if subtle.ConstantTimeCompare(providedMAC, expectedMAC) != 1 {
		return ErrHMACInvalidSignature
	}

	// Only insert into the replay cache after cryptographic verification succeeds.
	v.mu.Lock()
	defer v.mu.Unlock()
	cutoff := now.Add(-HMACMaxSkew)
	if prev, exists := v.nonces[nonce]; exists && prev.After(cutoff) {
		return ErrHMACReplay
	}
	if len(v.nonces) >= MaxReplayNonces {
		v.evictLocked(cutoff)
	}
	v.nonces[nonce] = now
	return nil
}

func (v *HMACVerifier) evictLocked(cutoff time.Time) {
	for k, ts := range v.nonces {
		if !ts.After(cutoff) {
			delete(v.nonces, k)
		}
	}
	if len(v.nonces) < MaxReplayNonces {
		return
	}
	var oldestKey string
	var oldestTS time.Time
	for k, ts := range v.nonces {
		if oldestKey == "" || ts.Before(oldestTS) {
			oldestKey = k
			oldestTS = ts
		}
	}
	if oldestKey != "" {
		delete(v.nonces, oldestKey)
	}
}
