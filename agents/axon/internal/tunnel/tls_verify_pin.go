package tunnel

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// ParseCASHA256 parses a 64-character hexadecimal SHA-256 certificate fingerprint.
func ParseCASHA256(raw string) ([32]byte, error) {
	var zero [32]byte
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 64 {
		return zero, fmt.Errorf("%w: --ca-sha256 must be exactly 64 hexadecimal characters", ErrInvalidBootstrapTLS)
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != sha256.Size {
		return zero, fmt.Errorf("%w: --ca-sha256 contains invalid hexadecimal characters", ErrInvalidBootstrapTLS)
	}
	var pin [32]byte
	copy(pin[:], decoded)
	return pin, nil
}

func makePinnedVerifyPeerCertificate(expectedPin [32]byte, clock func() time.Time) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
		if len(rawCerts) == 0 || len(verifiedChains) == 0 {
			return ErrCAPinMismatch
		}
		now := clock()
		for _, chain := range verifiedChains {
			if len(chain) == 0 || len(chain) > maxBootstrapChainCerts {
				continue
			}
			chainOK := true
			pinMatch := 0
			for i, cert := range chain {
				if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
					chainOK = false
				}
				if i+1 < len(chain) {
					if cert.CheckSignatureFrom(chain[i+1]) != nil {
						chainOK = false
					}
				} else if bytes.Equal(cert.RawIssuer, cert.RawSubject) {
					if cert.CheckSignatureFrom(cert) != nil {
						chainOK = false
					}
				}
				sum := sha256.Sum256(cert.Raw)
				pinMatch |= subtle.ConstantTimeCompare(sum[:], expectedPin[:])
			}
			if chainOK && pinMatch == 1 {
				return nil
			}
		}
		return ErrCAPinMismatch
	}
}

func extractVerifiedPinnedCert(unverified []*x509.Certificate, expectedPin [32]byte, now time.Time) (*x509.Certificate, error) {
	if len(unverified) == 0 || len(unverified) > maxBootstrapChainCerts {
		return nil, fmt.Errorf("%w: peer TLS chain size out of bounds", ErrCAPinMismatch)
	}
	var matched *x509.Certificate
	matchCount := 0
	for _, cert := range unverified {
		sum := sha256.Sum256(cert.Raw)
		if subtle.ConstantTimeCompare(sum[:], expectedPin[:]) == 1 {
			if matched == nil {
				matched = cert
			}
			matchCount |= 1
		}
	}
	if matchCount != 1 || matched == nil {
		return nil, fmt.Errorf("%w: peer TLS chain does not match --ca-sha256", ErrCAPinMismatch)
	}
	if now.Before(matched.NotBefore) || now.After(matched.NotAfter) {
		return nil, fmt.Errorf("%w: pinned certificate is not currently valid", ErrCAPinMismatch)
	}
	if !matched.BasicConstraintsValid || !matched.IsCA {
		return nil, fmt.Errorf("%w: pinned certificate is not a CA", ErrCAPinMismatch)
	}
	if !bytes.Equal(matched.RawIssuer, matched.RawSubject) {
		return nil, fmt.Errorf("%w: pinned certificate is not a self-signed root or certificate", ErrCAPinMismatch)
	}
	if err := matched.CheckSignatureFrom(matched); err != nil {
		return nil, fmt.Errorf("%w: pinned certificate self-signature verification failed: %w", ErrCAPinMismatch, err)
	}
	return matched, nil
}

// VerifyCACertPEMPin validates that caCertPEM contains only valid, unexpired X.509 CA certificates,
// matches expectedPin in constant time, and contains no unpinned root CAs.
func VerifyCACertPEMPin(caCertPEM []byte, expectedPin [32]byte, now time.Time) error {
	certs, err := parseCertificatePEMBundle(caCertPEM)
	if err != nil {
		return fmt.Errorf("%w: invalid bootstrap CACertPEM: %w", ErrCAPinMismatch, err)
	}
	if len(certs) > maxBootstrapChainCerts {
		return fmt.Errorf("%w: bootstrap CACertPEM contains too many certificates", ErrCAPinMismatch)
	}
	var pinnedRoots []*x509.Certificate
	pinMatched := 0
	for _, cert := range certs {
		if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
			return fmt.Errorf("%w: bootstrap CACertPEM certificate is not currently valid", ErrCAPinMismatch)
		}
		if !cert.BasicConstraintsValid || !cert.IsCA || (cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0) {
			return fmt.Errorf("%w: bootstrap CACertPEM certificate is not a CA", ErrCAPinMismatch)
		}
		sum := sha256.Sum256(cert.Raw)
		if subtle.ConstantTimeCompare(sum[:], expectedPin[:]) == 1 {
			pinnedRoots = append(pinnedRoots, cert)
			pinMatched |= 1
		}
	}
	if pinMatched != 1 || len(pinnedRoots) == 0 {
		return fmt.Errorf("%w: bootstrap response CACertPEM does not match --ca-sha256", ErrCAPinMismatch)
	}
	pinnedPool := x509.NewCertPool()
	for _, root := range pinnedRoots {
		if bytes.Equal(root.RawIssuer, root.RawSubject) {
			if err := root.CheckSignatureFrom(root); err != nil {
				return fmt.Errorf("%w: pinned CACertPEM self-signature invalid: %w", ErrCAPinMismatch, err)
			}
		}
		pinnedPool.AddCert(root)
	}
	verifyOpts := x509.VerifyOptions{
		Roots:       pinnedPool,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}
	for _, cert := range certs {
		if _, err := cert.Verify(verifyOpts); err != nil {
			return fmt.Errorf("%w: bootstrap CACertPEM contains unpinned certificate: %w", ErrCAPinMismatch, err)
		}
	}
	return nil
}
