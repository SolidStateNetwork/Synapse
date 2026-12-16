// Package minisign implements pure-Go, fail-closed, zero-network cryptographic
// verification of minisign (Ed25519 / BLAKE2b-512) detached signatures and
// signed SHA256SUMS manifests per ADR-021.
package minisign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// AlgEd identifies legacy pure Ed25519 signatures (and all minisign public keys).
	AlgEd = "Ed"
	// AlgED identifies prehashed BLAKE2b-512 Ed25519 signatures (default in minisign >= 0.10).
	AlgED = "ED"

	// PublicKeyWireSize is the exact decoded byte length of a minisign public key:
	// 2-byte algorithm ("Ed") + 8-byte little-endian key ID + 32-byte Ed25519 public key.
	PublicKeyWireSize = 2 + 8 + ed25519.PublicKeySize

	// MaxPublicKeyFileBytes caps .pub file reads to reject oversized inputs fail-closed.
	MaxPublicKeyFileBytes = 4096

	untrustedCommentPrefix = "untrusted comment: "
)

var (
	// ErrInvalidPublicKey indicates malformed, truncated, or unsupported public key material.
	ErrInvalidPublicKey = errors.New("minisign: invalid public key")
	// ErrKeyIDMismatch indicates an empty key ring or no key matching the signature key ID.
	ErrKeyIDMismatch = errors.New("minisign: key ID mismatch")
	// ErrInvalidSignature indicates malformed signature syntax or failed cryptographic verification.
	ErrInvalidSignature = errors.New("minisign: invalid signature")
	// ErrPayloadTooLarge indicates an input exceeding the bounded memory ceiling.
	ErrPayloadTooLarge = errors.New("minisign: payload exceeds size limit")
	// ErrInvalidManifest indicates malformed or conflicting entries in a signed SHA256SUMS manifest.
	ErrInvalidManifest = errors.New("minisign: invalid checksum manifest")
	// ErrArtifactNotListed indicates a missing or unsafe artifact basename in SHA256SUMS.
	ErrArtifactNotListed = errors.New("minisign: artifact not listed in checksum manifest")
	// ErrChecksumMismatch indicates a SHA-256 digest mismatch for a verified manifest entry.
	ErrChecksumMismatch = errors.New("minisign: artifact SHA-256 checksum mismatch")
)

// PublicKey represents a parsed 42-byte minisign Ed25519 public key.
type PublicKey struct {
	Algorithm        string
	KeyID            uint64
	PublicKey        ed25519.PublicKey
	UntrustedComment string
}

// KeyIDHex formats the 64-bit key identifier as a 16-character uppercase hexadecimal string,
// matching the canonical minisign key ID display convention.
func (pk PublicKey) KeyIDHex() string {
	return fmt.Sprintf("%016X", pk.KeyID)
}

// Validate checks that a PublicKey carries the "Ed" header and a 32-byte Ed25519 key.
func (pk PublicKey) Validate() error {
	if pk.Algorithm != AlgEd {
		return fmt.Errorf("%w: unsupported public key algorithm %q", ErrInvalidPublicKey, pk.Algorithm)
	}
	if len(pk.PublicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid Ed25519 public key length %d", ErrInvalidPublicKey, len(pk.PublicKey))
	}
	return nil
}

// KeyRing holds one or more pinned public keys to support zero-downtime key-rotation overlap
// (for example, current + next release signing keys per ADR-021).
type KeyRing []PublicKey

// Validate checks that the key ring is non-empty and every member key is structurally valid.
func (kr KeyRing) Validate() error {
	if len(kr) == 0 {
		return fmt.Errorf("%w: empty key ring", ErrKeyIDMismatch)
	}
	for i, pk := range kr {
		if err := pk.Validate(); err != nil {
			return fmt.Errorf("key ring entry %d: %w", i, err)
		}
	}
	return nil
}

// ParsePublicKey parses either a single-line base64 minisign public key ("RW...")
// or a standard two-line .pub file ("untrusted comment: ...\n<base64>").
func ParsePublicKey(raw string) (PublicKey, error) {
	return ParsePublicKeyBytes([]byte(raw))
}

// ParsePublicKeyBytes parses a minisign public key from raw bytes.
func ParsePublicKeyBytes(b []byte) (PublicKey, error) {
	if len(b) > MaxPublicKeyFileBytes {
		return PublicKey{}, fmt.Errorf("%w: input exceeds %d bytes", ErrInvalidPublicKey, MaxPublicKeyFileBytes)
	}
	lines, err := normalizeLines(b, ErrInvalidPublicKey)
	if err != nil {
		return PublicKey{}, err
	}

	var comment string
	var b64Line string
	switch len(lines) {
	case 1:
		b64Line = lines[0]
	case 2:
		if !strings.HasPrefix(lines[0], untrustedCommentPrefix) {
			return PublicKey{}, fmt.Errorf("%w: missing %q header", ErrInvalidPublicKey, untrustedCommentPrefix)
		}
		comment = strings.TrimPrefix(lines[0], untrustedCommentPrefix)
		b64Line = lines[1]
	default:
		return PublicKey{}, fmt.Errorf("%w: expected 1 or 2 lines, got %d", ErrInvalidPublicKey, len(lines))
	}

	if b64Line == "" {
		return PublicKey{}, fmt.Errorf("%w: empty base64 payload", ErrInvalidPublicKey)
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(b64Line)
	if err != nil {
		return PublicKey{}, fmt.Errorf("%w: malformed base64: %v", ErrInvalidPublicKey, err)
	}
	if len(decoded) != PublicKeyWireSize {
		return PublicKey{}, fmt.Errorf("%w: expected %d decoded bytes, got %d", ErrInvalidPublicKey, PublicKeyWireSize, len(decoded))
	}

	alg := string(decoded[0:2])
	if alg != AlgEd {
		return PublicKey{}, fmt.Errorf("%w: expected %q algorithm header, got %q", ErrInvalidPublicKey, AlgEd, alg)
	}

	keyBytes := make([]byte, ed25519.PublicKeySize)
	copy(keyBytes, decoded[10:PublicKeyWireSize])

	return PublicKey{
		Algorithm:        alg,
		KeyID:            binary.LittleEndian.Uint64(decoded[2:10]),
		PublicKey:        ed25519.PublicKey(keyBytes),
		UntrustedComment: comment,
	}, nil
}

// LoadPublicKeyFile reads and parses a minisign .pub file from disk with a strict size cap.
func LoadPublicKeyFile(path string) (PublicKey, error) {
	data, err := readBoundedFile(path, MaxPublicKeyFileBytes, ErrInvalidPublicKey)
	if err != nil {
		return PublicKey{}, err
	}
	return ParsePublicKeyBytes(data)
}

func normalizeLines(b []byte, formatErr error) ([]string, error) {
	if len(b) == 0 {
		return nil, fmt.Errorf("%w: empty input", formatErr)
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return nil, fmt.Errorf("%w: embedded NUL byte", formatErr)
	}
	norm := strings.ReplaceAll(string(b), "\r\n", "\n")
	if strings.IndexByte(norm, '\r') >= 0 {
		return nil, fmt.Errorf("%w: bare CR line ending", formatErr)
	}
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil, fmt.Errorf("%w: empty lines", formatErr)
	}
	return strings.Split(norm, "\n"), nil
}

func readBoundedFile(path string, maxBytes int64, oversizeErr error) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("minisign: %q is not a regular file", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d-byte limit", oversizeErr, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d-byte limit", oversizeErr, maxBytes)
	}
	return data, nil
}
