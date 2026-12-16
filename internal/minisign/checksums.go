package minisign

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// MaxManifestBytes caps signed SHA256SUMS.txt manifests at 4 MiB.
	MaxManifestBytes = 4 * 1024 * 1024

	sha256HexLen = sha256.Size * 2
)

// ChecksumResult reports a verified SHA256SUMS manifest signature together with
// the constant-time-matched artifact SHA-256 digest.
type ChecksumResult struct {
	Result
	Artifact  string
	SHA256Hex string
}

// VerifyChecksumManifest first cryptographically verifies sumsBytes against sigBytes
// using keys, parses GNU/BSD sha256sum entries, requires an exact path-traversal-safe
// basename match for artifactName, and streams artifact through SHA-256 with a
// constant-time digest comparison.
func VerifyChecksumManifest(
	sumsBytes, sigBytes []byte,
	keys KeyRing,
	artifactName string,
	artifact io.Reader,
) (ChecksumResult, error) {
	if len(sumsBytes) > MaxManifestBytes {
		return ChecksumResult{}, fmt.Errorf("%w: checksum manifest exceeds %d bytes", ErrPayloadTooLarge, MaxManifestBytes)
	}

	sig, err := ParseSignature(sigBytes)
	if err != nil {
		return ChecksumResult{}, err
	}
	sigRes, err := keys.VerifyBytes(sumsBytes, sig)
	if err != nil {
		return ChecksumResult{}, err
	}

	if !isSafeArtifactBasename(artifactName) {
		return ChecksumResult{}, fmt.Errorf("%w: invalid artifact basename %q", ErrArtifactNotListed, artifactName)
	}

	entries, err := parseSHA256Manifest(sumsBytes)
	if err != nil {
		return ChecksumResult{}, err
	}

	expectedDigest, ok := entries[artifactName]
	if !ok {
		return ChecksumResult{}, fmt.Errorf("%w: %q", ErrArtifactNotListed, artifactName)
	}
	if artifact == nil {
		return ChecksumResult{}, errors.New("minisign: nil artifact reader")
	}

	hasher := sha256.New()
	if _, err := io.Copy(hasher, artifact); err != nil {
		return ChecksumResult{}, err
	}
	actualDigest := hasher.Sum(nil)

	if subtle.ConstantTimeCompare(actualDigest, expectedDigest) != 1 {
		return ChecksumResult{}, fmt.Errorf("%w: artifact %q", ErrChecksumMismatch, artifactName)
	}

	return ChecksumResult{
		Result:    sigRes,
		Artifact:  artifactName,
		SHA256Hex: hex.EncodeToString(actualDigest),
	}, nil
}

// VerifyArtifactWithSums verifies sumsPath against sigPath using keys and then
// streams artifactPath to verify its SHA-256 entry. When artifactName is empty,
// filepath.Base(artifactPath) is used as the manifest lookup key.
func VerifyArtifactWithSums(
	sumsPath, sigPath, artifactPath, artifactName string,
	keys KeyRing,
) (ChecksumResult, error) {
	sigBytes, err := readBoundedFile(sigPath, MaxSignatureBytes, ErrInvalidSignature)
	if err != nil {
		return ChecksumResult{}, err
	}
	sumsBytes, err := readBoundedFile(sumsPath, MaxManifestBytes, ErrPayloadTooLarge)
	if err != nil {
		return ChecksumResult{}, err
	}

	targetName := artifactName
	if targetName == "" && strings.TrimSpace(artifactPath) != "" {
		targetName = filepath.Base(artifactPath)
	}

	f, err := os.Open(artifactPath)
	if err != nil {
		return ChecksumResult{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return ChecksumResult{}, err
	}
	if !info.Mode().IsRegular() {
		return ChecksumResult{}, fmt.Errorf("minisign: %q is not a regular file", artifactPath)
	}

	return VerifyChecksumManifest(sumsBytes, sigBytes, keys, targetName, f)
}

func parseSHA256Manifest(sumsBytes []byte) (map[string][]byte, error) {
	if bytes.IndexByte(sumsBytes, 0) >= 0 {
		return nil, fmt.Errorf("%w: embedded NUL byte", ErrInvalidManifest)
	}
	norm := strings.ReplaceAll(string(sumsBytes), "\r\n", "\n")
	if strings.IndexByte(norm, '\r') >= 0 {
		return nil, fmt.Errorf("%w: bare CR line ending", ErrInvalidManifest)
	}

	lines := strings.Split(norm, "\n")
	entries := make(map[string][]byte, len(lines))

	for lineIdx, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(line) < sha256HexLen+3 {
			return nil, fmt.Errorf("%w: malformed line %d", ErrInvalidManifest, lineIdx+1)
		}
		hexPart := line[:sha256HexLen]
		sep := line[sha256HexLen : sha256HexLen+2]
		if sep != "  " && sep != " *" {
			return nil, fmt.Errorf("%w: invalid separator on line %d", ErrInvalidManifest, lineIdx+1)
		}
		namePart := line[sha256HexLen+2:]
		if !isSafeArtifactBasename(namePart) {
			return nil, fmt.Errorf("%w: unsafe filename %q on line %d", ErrInvalidManifest, namePart, lineIdx+1)
		}
		digest, err := hex.DecodeString(hexPart)
		if err != nil || len(digest) != sha256.Size {
			return nil, fmt.Errorf("%w: invalid SHA-256 hex on line %d", ErrInvalidManifest, lineIdx+1)
		}
		if _, exists := entries[namePart]; exists {
			return nil, fmt.Errorf("%w: duplicate entry for %q on line %d", ErrInvalidManifest, namePart, lineIdx+1)
		}
		entries[namePart] = digest
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: manifest contains zero checksum entries", ErrInvalidManifest)
	}
	return entries, nil
}

func isSafeArtifactBasename(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.TrimSpace(name) != name {
		return false
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if b < 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}
