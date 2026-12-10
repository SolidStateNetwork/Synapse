package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// TOTPSecretBytes is 20 bytes (160 bits) per RFC 6238 / RFC 4226 recommendations.
	TOTPSecretBytes = 20
	// TOTPPeriodSeconds is the standard 30-second time step.
	TOTPPeriodSeconds = 30
	// TOTPDigits is 6 decimal digits.
	TOTPDigits = 6
	// RecoveryCodeCount is the number of single-use recovery codes issued on TOTP activation.
	RecoveryCodeCount = 8
	recoveryAlphabet  = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var totpBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret generates a fresh 160-bit Base32 TOTP secret.
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, TOTPSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate totp secret: %w", err)
	}
	return totpBase32.EncodeToString(buf), nil
}

// BuildOTPAuthURI formats a standard otpauth://totp URI for authenticator apps.
func BuildOTPAuthURI(issuer, username, base32Secret string) string {
	cleanIssuer := strings.TrimSpace(issuer)
	if cleanIssuer == "" {
		cleanIssuer = "Synapse"
	}
	label := url.PathEscape(cleanIssuer + ":" + strings.TrimSpace(username))
	q := url.Values{}
	q.Set("secret", strings.ToUpper(strings.TrimSpace(base32Secret)))
	q.Set("issuer", cleanIssuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return fmt.Sprintf("otpauth://totp/%s?%s", label, q.Encode())
}

// ComputeTOTPCode computes the 6-digit RFC 6238 code and time-step counter at timestamp at.
func ComputeTOTPCode(base32Secret string, at time.Time) (string, int64, error) {
	step := at.UTC().Unix() / TOTPPeriodSeconds
	code, err := computeHOTP(base32Secret, step)
	if err != nil {
		return "", 0, err
	}
	return code, step, nil
}

// VerifyTOTPCode validates candidate within [-1, 0, +1] 30-second steps and rejects replayed steps (<= lastAcceptedStep).
func VerifyTOTPCode(base32Secret, candidate string, at time.Time, lastAcceptedStep int64) (bool, int64) {
	cleanCode := strings.TrimSpace(candidate)
	if len(cleanCode) != TOTPDigits {
		return false, 0
	}
	baseStep := at.UTC().Unix() / TOTPPeriodSeconds
	var matched bool
	var matchedStep int64
	for offset := int64(-1); offset <= 1; offset++ {
		step := baseStep + offset
		if step <= 0 || step <= lastAcceptedStep {
			continue
		}
		expected, err := computeHOTP(base32Secret, step)
		if err != nil {
			return false, 0
		}
		if subtle.ConstantTimeCompare([]byte(expected), []byte(cleanCode)) == 1 {
			matched = true
			matchedStep = step
		}
	}
	return matched, matchedStep
}

func computeHOTP(base32Secret string, counter int64) (string, error) {
	cleanSecret := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(base32Secret), " ", ""))
	if cleanSecret == "" || counter < 0 {
		return "", errors.New("auth: invalid totp secret or counter")
	}
	key, err := totpBase32.DecodeString(cleanSecret)
	if err != nil || len(key) == 0 {
		return "", fmt.Errorf("decode totp secret: %w", err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	otp := binCode % 1_000_000
	return fmt.Sprintf("%06d", otp), nil
}

// GenerateRecoveryCodes generates count human-readable XXXX-XXXX-XXXX recovery codes
// alongside their Vault-keyed HMAC-SHA256 digests for persistence.
func GenerateRecoveryCodes(hmacSubkey []byte, userID string, count int) ([]string, []string, error) {
	if len(hmacSubkey) < 16 || strings.TrimSpace(userID) == "" || count <= 0 {
		return nil, nil, errors.New("auth: invalid recovery code generation inputs")
	}
	plain := make([]string, 0, count)
	digests := make([]string, 0, count)
	raw := make([]byte, 12)
	for i := 0; i < count; i++ {
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, fmt.Errorf("generate recovery code: %w", err)
		}
		var b strings.Builder
		for idx, val := range raw {
			if idx == 4 || idx == 8 {
				b.WriteByte('-')
			}
			b.WriteByte(recoveryAlphabet[int(val)%len(recoveryAlphabet)])
		}
		code := b.String()
		plain = append(plain, code)
		digests = append(digests, computeRecoveryDigest(hmacSubkey, userID, code))
	}
	return plain, digests, nil
}

// ConsumeRecoveryCode checks candidate in constant time against all remaining digests and removes the consumed code.
func ConsumeRecoveryCode(hmacSubkey []byte, userID string, existingDigests []string, candidate string) (bool, []string) {
	norm := normalizeRecoveryCode(candidate)
	if len(hmacSubkey) < 16 || norm == "" || len(existingDigests) == 0 {
		return false, existingDigests
	}
	candDigest := computeRecoveryDigest(hmacSubkey, userID, norm)
	matched := false
	remaining := make([]string, 0, len(existingDigests))
	for _, d := range existingDigests {
		eq := subtle.ConstantTimeCompare([]byte(d), []byte(candDigest)) == 1
		if eq && !matched {
			matched = true
			continue
		}
		remaining = append(remaining, d)
	}
	return matched, remaining
}

func normalizeRecoveryCode(code string) string {
	upper := strings.ToUpper(strings.TrimSpace(code))
	upper = strings.ReplaceAll(upper, "-", "")
	upper = strings.ReplaceAll(upper, " ", "")
	return upper
}

func computeRecoveryDigest(hmacSubkey []byte, userID, code string) string {
	norm := normalizeRecoveryCode(code)
	mac := hmac.New(sha256.New, hmacSubkey)
	_, _ = mac.Write([]byte(strings.TrimSpace(userID) + ":" + norm))
	return hex.EncodeToString(mac.Sum(nil))
}
