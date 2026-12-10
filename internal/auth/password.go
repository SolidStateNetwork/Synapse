package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	// MinPasswordLength enforces a 12-byte minimum password length (ADR-022).
	MinPasswordLength = 12
	// MaxPasswordLength bounds maximum password input size to prevent memory abuse.
	MaxPasswordLength = 256
)

var (
	// ErrWeakPassword indicates a password outside [MinPasswordLength, MaxPasswordLength].
	ErrWeakPassword = errors.New("auth: password must be between 12 and 256 bytes")
	// ErrMalformedHash indicates an unparseable or unsupported PHC hash string.
	ErrMalformedHash = errors.New("auth: malformed argon2id PHC hash")
)

// Argon2Params defines the Argon2id hashing parameters (ADR-022).
type Argon2Params struct {
	Memory      uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// DefaultArgon2Params implements OWASP-aligned Argon2id defaults (64 MiB, t=3, p=4).
var DefaultArgon2Params = Argon2Params{
	Memory:      64 * 1024,
	Iterations:  3,
	Parallelism: 4,
	SaltLength:  16,
	KeyLength:   32,
}

// ValidatePasswordStrength enforces length bounds on candidate passwords.
func ValidatePasswordStrength(password string) error {
	n := len(password)
	if n < MinPasswordLength || n > MaxPasswordLength {
		return ErrWeakPassword
	}
	return nil
}

// HashPassword hashes password with DefaultArgon2Params into a standard PHC string.
func HashPassword(password string) (string, error) {
	return HashPasswordWithParams(password, DefaultArgon2Params)
}

// HashPasswordWithParams hashes password using explicit Argon2id parameters.
func HashPasswordWithParams(password string, p Argon2Params) (string, error) {
	if err := ValidatePasswordStrength(password); err != nil {
		return "", err
	}
	if p.Memory < 8*1024 || p.Iterations == 0 || p.Parallelism == 0 || p.SaltLength < 16 || p.KeyLength < 16 {
		return "", errors.New("auth: invalid Argon2id parameters")
	}
	salt := make([]byte, p.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate argon2id salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, p.Iterations, p.Memory, p.Parallelism, p.KeyLength)
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Key := base64.RawStdEncoding.EncodeToString(key)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		p.Memory,
		p.Iterations,
		p.Parallelism,
		b64Salt,
		b64Key,
	), nil
}

// VerifyPassword verifies password against a self-describing Argon2id PHC string in constant time.
func VerifyPassword(password, encodedHash string) (bool, error) {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, ErrMalformedHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, ErrMalformedHash
	}
	var memory, iterations uint32
	var parallelism uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &parallelism); err != nil {
		return false, ErrMalformedHash
	}
	if memory == 0 || iterations == 0 || parallelism == 0 || memory > 1024*1024 || iterations > 64 {
		return false, ErrMalformedHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, ErrMalformedHash
	}
	expectedKey, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedKey) < 16 {
		return false, ErrMalformedHash
	}

	derived := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, uint32(len(expectedKey)))
	match := subtle.ConstantTimeCompare(derived, expectedKey) == 1
	return match, nil
}
