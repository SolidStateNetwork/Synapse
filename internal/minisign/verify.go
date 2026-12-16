package minisign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/blake2b"
)

const (
	// SignatureWireSize is the exact decoded byte length of line 2 in a .minisig file:
	// 2-byte algorithm ("Ed" or "ED") + 8-byte little-endian key ID + 64-byte Ed25519 signature.
	SignatureWireSize = 2 + 8 + ed25519.SignatureSize

	// MaxSignatureBytes caps .minisig inputs at 64 KiB to prevent memory-exhaustion attacks.
	MaxSignatureBytes = 64 * 1024

	// MaxLegacyEdBytes caps legacy non-prehashed "Ed" payloads at 64 MiB.
	// Prehashed "ED" (BLAKE2b-512) streams arbitrary file sizes in O(1) memory.
	MaxLegacyEdBytes int64 = 64 * 1024 * 1024

	trustedCommentPrefix = "trusted comment: "
)

// Signature represents a parsed 4-line minisign detached signature (.minisig).
type Signature struct {
	UntrustedComment string
	Algorithm        string
	KeyID            uint64
	Signature        []byte
	TrustedComment   string
	GlobalSignature  []byte
}

// KeyIDHex formats the 64-bit signature key identifier as a 16-character uppercase hex string.
func (s Signature) KeyIDHex() string {
	return fmt.Sprintf("%016X", s.KeyID)
}

// Validate checks structural invariants on a Signature value before cryptographic verification.
func (s Signature) Validate() error {
	if s.Algorithm != AlgEd && s.Algorithm != AlgED {
		return fmt.Errorf("%w: unsupported signature algorithm %q", ErrInvalidSignature, s.Algorithm)
	}
	if len(s.Signature) != ed25519.SignatureSize {
		return fmt.Errorf("%w: invalid primary signature length %d", ErrInvalidSignature, len(s.Signature))
	}
	if len(s.GlobalSignature) != ed25519.SignatureSize {
		return fmt.Errorf("%w: invalid global signature length %d", ErrInvalidSignature, len(s.GlobalSignature))
	}
	return nil
}

// Result reports the cryptographically verified key metadata and signed trusted comment.
type Result struct {
	KeyID          uint64
	KeyIDHex       string
	Algorithm      string
	TrustedComment string
}

// ParseSignature parses a 4-line .minisig payload (supporting LF and CRLF line endings).
func ParseSignature(b []byte) (Signature, error) {
	if len(b) > MaxSignatureBytes {
		return Signature{}, fmt.Errorf("%w: signature exceeds %d-byte limit", ErrInvalidSignature, MaxSignatureBytes)
	}
	lines, err := normalizeLines(b, ErrInvalidSignature)
	if err != nil {
		return Signature{}, err
	}
	if len(lines) != 4 {
		return Signature{}, fmt.Errorf("%w: expected 4 lines, got %d", ErrInvalidSignature, len(lines))
	}
	if !strings.HasPrefix(lines[0], untrustedCommentPrefix) {
		return Signature{}, fmt.Errorf("%w: line 1 missing %q prefix", ErrInvalidSignature, untrustedCommentPrefix)
	}
	if !strings.HasPrefix(lines[2], trustedCommentPrefix) {
		return Signature{}, fmt.Errorf("%w: line 3 missing %q prefix", ErrInvalidSignature, trustedCommentPrefix)
	}

	rawPrimary, err := base64.StdEncoding.Strict().DecodeString(lines[1])
	if err != nil {
		return Signature{}, fmt.Errorf("%w: line 2 malformed base64: %v", ErrInvalidSignature, err)
	}
	if len(rawPrimary) != SignatureWireSize {
		return Signature{}, fmt.Errorf("%w: line 2 expected %d bytes, got %d", ErrInvalidSignature, SignatureWireSize, len(rawPrimary))
	}

	alg := string(rawPrimary[0:2])
	if alg != AlgEd && alg != AlgED {
		return Signature{}, fmt.Errorf("%w: unsupported algorithm %q", ErrInvalidSignature, alg)
	}

	rawGlobal, err := base64.StdEncoding.Strict().DecodeString(lines[3])
	if err != nil {
		return Signature{}, fmt.Errorf("%w: line 4 malformed base64: %v", ErrInvalidSignature, err)
	}
	if len(rawGlobal) != ed25519.SignatureSize {
		return Signature{}, fmt.Errorf("%w: line 4 expected %d bytes, got %d", ErrInvalidSignature, ed25519.SignatureSize, len(rawGlobal))
	}

	primarySig := make([]byte, ed25519.SignatureSize)
	copy(primarySig, rawPrimary[10:SignatureWireSize])
	globalSig := make([]byte, ed25519.SignatureSize)
	copy(globalSig, rawGlobal)

	return Signature{
		UntrustedComment: strings.TrimPrefix(lines[0], untrustedCommentPrefix),
		Algorithm:        alg,
		KeyID:            binary.LittleEndian.Uint64(rawPrimary[2:10]),
		Signature:        primarySig,
		TrustedComment:   strings.TrimPrefix(lines[2], trustedCommentPrefix),
		GlobalSignature:  globalSig,
	}, nil
}

// LoadSignatureFile reads and parses a .minisig file from disk with a 64 KiB cap.
func LoadSignatureFile(path string) (Signature, error) {
	data, err := readBoundedFile(path, MaxSignatureBytes, ErrInvalidSignature)
	if err != nil {
		return Signature{}, err
	}
	return ParseSignature(data)
}

// VerifyReader verifies r against sig using a single pinned PublicKey.
func (pk PublicKey) VerifyReader(r io.Reader, sig Signature) (Result, error) {
	return KeyRing{pk}.VerifyReader(r, sig)
}

// VerifyBytes verifies data against sig using a single pinned PublicKey.
func (pk PublicKey) VerifyBytes(data []byte, sig Signature) (Result, error) {
	return KeyRing{pk}.VerifyBytes(data, sig)
}

// VerifyReader streams r and verifies both the payload signature and the trusted-comment
// global signature against all matching key IDs in the KeyRing.
func (kr KeyRing) VerifyReader(r io.Reader, sig Signature) (Result, error) {
	return verifyReaderWithLimit(r, sig, kr, MaxLegacyEdBytes)
}

// VerifyBytes verifies an in-memory byte slice against sig using the KeyRing.
func (kr KeyRing) VerifyBytes(data []byte, sig Signature) (Result, error) {
	return verifyBytesWithLimit(data, sig, kr, MaxLegacyEdBytes)
}

// VerifyReader streams r and verifies sig against keys.
func VerifyReader(r io.Reader, sig Signature, keys KeyRing) (Result, error) {
	return keys.VerifyReader(r, sig)
}

// VerifyBytes verifies data against sig using keys.
func VerifyBytes(data []byte, sig Signature, keys KeyRing) (Result, error) {
	return keys.VerifyBytes(data, sig)
}

// VerifyFile streams filePath and verifies it against sigPath using keys.
func VerifyFile(filePath, sigPath string, keys KeyRing) (Result, error) {
	sig, err := LoadSignatureFile(sigPath)
	if err != nil {
		return Result{}, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return Result{}, err
	}
	if !info.Mode().IsRegular() {
		return Result{}, fmt.Errorf("minisign: %q is not a regular file", filePath)
	}
	return keys.VerifyReader(f, sig)
}

func verifyBytesWithLimit(data []byte, sig Signature, keys KeyRing, maxLegacyBytes int64) (Result, error) {
	if sig.Algorithm == AlgEd && int64(len(data)) > maxLegacyBytes {
		return Result{}, fmt.Errorf("%w: legacy Ed payload exceeds %d bytes", ErrPayloadTooLarge, maxLegacyBytes)
	}
	return verifyReaderWithLimit(bytes.NewReader(data), sig, keys, maxLegacyBytes)
}

func verifyReaderWithLimit(r io.Reader, sig Signature, keys KeyRing, maxLegacyBytes int64) (Result, error) {
	if r == nil {
		return Result{}, fmt.Errorf("%w: nil payload reader", ErrInvalidSignature)
	}
	if err := sig.Validate(); err != nil {
		return Result{}, err
	}
	if err := keys.Validate(); err != nil {
		return Result{}, err
	}

	matchedByID := make([]PublicKey, 0, len(keys))
	for _, pk := range keys {
		if pk.KeyID == sig.KeyID {
			matchedByID = append(matchedByID, pk)
		}
	}
	if len(matchedByID) == 0 {
		return Result{}, fmt.Errorf("%w: signature key ID %s not present in key ring", ErrKeyIDMismatch, sig.KeyIDHex())
	}

	globalMsg := make([]byte, 0, len(sig.Signature)+len(sig.TrustedComment))
	globalMsg = append(globalMsg, sig.Signature...)
	globalMsg = append(globalMsg, []byte(sig.TrustedComment)...)

	validGlobal := make([]PublicKey, 0, len(matchedByID))
	for _, pk := range matchedByID {
		if ed25519.Verify(pk.PublicKey, globalMsg, sig.GlobalSignature) {
			validGlobal = append(validGlobal, pk)
		}
	}
	if len(validGlobal) == 0 {
		return Result{}, fmt.Errorf("%w: trusted comment global signature verification failed", ErrInvalidSignature)
	}

	var payloadInput []byte
	switch sig.Algorithm {
	case AlgED:
		hasher, _ := blake2b.New512(nil)
		if _, err := io.Copy(hasher, r); err != nil {
			return Result{}, err
		}
		payloadInput = hasher.Sum(nil)
	case AlgEd:
		buf, err := io.ReadAll(io.LimitReader(r, maxLegacyBytes+1))
		if err != nil {
			return Result{}, err
		}
		if int64(len(buf)) > maxLegacyBytes {
			return Result{}, fmt.Errorf("%w: legacy Ed payload exceeds %d bytes", ErrPayloadTooLarge, maxLegacyBytes)
		}
		payloadInput = buf
	}

	for _, pk := range validGlobal {
		if ed25519.Verify(pk.PublicKey, payloadInput, sig.Signature) {
			return Result{
				KeyID:          pk.KeyID,
				KeyIDHex:       pk.KeyIDHex(),
				Algorithm:      sig.Algorithm,
				TrustedComment: sig.TrustedComment,
			}, nil
		}
	}
	return Result{}, fmt.Errorf("%w: payload cryptographic verification failed", ErrInvalidSignature)
}
