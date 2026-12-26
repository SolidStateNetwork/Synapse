package coreupdate

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// MaxDownloadBytes caps candidate Core binary downloads at 64 MiB.
	MaxDownloadBytes int64 = 64 * 1024 * 1024
	// MaxSumsBytes caps SHA256SUMS.txt payloads at minisign.MaxManifestBytes (4 MiB).
	MaxSumsBytes int64 = minisign.MaxManifestBytes
	// MaxSigBytes caps .minisig payloads at minisign.MaxSignatureBytes (64 KiB).
	MaxSigBytes int64 = minisign.MaxSignatureBytes
	// DefaultDownloadTimeout is applied when FetchOptions.Timeout <= 0.
	DefaultDownloadTimeout = 60 * time.Second
)

// FetchOptions configures remote manifest and release artifact fetching.
type FetchOptions struct {
	AllowLoopbackHTTP    bool
	RequireSignedComment bool
	Channel              string
	Timeout              time.Duration
	MaxDownloadBytes     int64
	LookupIP             func(context.Context, string) ([]net.IP, error)
}

// ValidateFetchURL validates scheme, host, userinfo, fragment, zoned IPv6, IPv4-mapped IPv6,
// and loopback HTTP constraints using probeguard.ValidateTargetURL as the baseline.
func ValidateFetchURL(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	if err := probeguard.ValidateTargetURL(raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidManifest)
	}
	if u.Fragment != "" || u.RawFragment != "" || strings.Contains(raw, "#") {
		return nil, fmt.Errorf("%w: URL fragment is forbidden", ErrInvalidManifest)
	}

	host := u.Hostname()
	if strings.Contains(host, "%") {
		return nil, fmt.Errorf("%w: zoned IPv6 host is forbidden", ErrInsecureTransport)
	}
	if strings.EqualFold(host, "localhost.") {
		return nil, fmt.Errorf("%w: trailing-dot localhost is forbidden", ErrInsecureTransport)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Is4In6() || addr.Zone() != "" {
			return nil, fmt.Errorf("%w: mapped or zoned IP literal is forbidden", ErrInsecureTransport)
		}
	}
	if _, err := probeguard.CheckLiteral(host); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInsecureTransport, err)
	}

	if u.Scheme == "https" {
		return u, nil
	}
	if !allowLoopbackHTTP {
		return nil, fmt.Errorf("%w: plain HTTP requires AllowLoopbackHTTP", ErrInsecureTransport)
	}
	if !isAllowedLoopbackHost(host) {
		return nil, fmt.Errorf("%w: plain HTTP restricted to 127.0.0.1, ::1, or localhost", ErrInsecureTransport)
	}
	return u, nil
}

// FetchChannelManifest downloads and strictly validates a channel manifest (<= 256 KiB).
func FetchChannelManifest(ctx context.Context, manifestURL string, opts FetchOptions) (ChannelManifest, error) {
	u, err := ValidateFetchURL(manifestURL, opts.AllowLoopbackHTTP)
	if err != nil {
		return ChannelManifest{}, err
	}
	client := newFetchHTTPClient(opts.Timeout, opts.AllowLoopbackHTTP, u.Scheme, false, opts.LookupIP)
	raw, err := fetchBoundedBytes(ctx, client, u.String(), MaxChannelManifestBytes)
	if err != nil {
		return ChannelManifest{}, err
	}
	return ParseChannelManifest(raw)
}

func fetchBoundedBytes(ctx context.Context, client *http.Client, targetURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, sanitizeHTTPError(err, ErrUpstreamHTTP)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, sanitizeHTTPError(err, ErrUpstreamHTTP)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: unexpected HTTP status %d", ErrUpstreamHTTP, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, sanitizeHTTPError(err, ErrUpstreamHTTP)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: response exceeds %d bytes", ErrDownloadTooLarge, maxBytes)
	}
	return data, nil
}

func verifyTrustedComment(comment, expectedVersion, expectedChannel string, requireSignedComment bool) error {
	tokens := strings.FieldsFunc(comment, func(r rune) bool {
		return unicode.IsSpace(r) || r == ';' || r == ','
	})
	var seenVersion, seenChannel bool
	var gotVersion, gotChannel string
	for _, tok := range tokens {
		if val, ok := strings.CutPrefix(tok, "version="); ok {
			if seenVersion && gotVersion != val {
				return fmt.Errorf("%w: conflicting version tokens in trusted comment", ErrSignatureInvalid)
			}
			seenVersion, gotVersion = true, val
		}
		if val, ok := strings.CutPrefix(tok, "channel="); ok {
			if seenChannel && gotChannel != val {
				return fmt.Errorf("%w: conflicting channel tokens in trusted comment", ErrSignatureInvalid)
			}
			seenChannel, gotChannel = true, val
		}
	}
	if requireSignedComment {
		if !seenVersion {
			return fmt.Errorf("%w: missing required version= token in trusted comment", ErrSignatureInvalid)
		}
		if expectedChannel != "" && !seenChannel {
			return fmt.Errorf("%w: missing required channel= token in trusted comment", ErrSignatureInvalid)
		}
		if expectedChannel == "" && seenChannel {
			return fmt.Errorf("%w: unexpected channel= token in trusted comment", ErrSignatureInvalid)
		}
	}
	if seenVersion && gotVersion != expectedVersion {
		return fmt.Errorf("%w: trusted comment version %q does not match %q", ErrSignatureInvalid, gotVersion, expectedVersion)
	}
	if seenChannel && expectedChannel != "" && gotChannel != expectedChannel {
		return fmt.Errorf("%w: trusted comment channel %q does not match %q", ErrSignatureInvalid, gotChannel, expectedChannel)
	}
	return nil
}

// DownloadAndVerifyToTemp fetches SHA256SUMS.txt and its detached minisign signature FIRST,
// verifies signature and trusted comment binding before requesting the artifact URL, streams
// the candidate into a jailed 0600 temp file inside root, runs minisign.VerifyChecksumManifest,
// and compares the normalized SHA-256 digest in constant time. On any error, the temp file is
// closed and removed immediately.
func DownloadAndVerifyToTemp(
	ctx context.Context,
	root *os.Root,
	release ChannelRelease,
	artifact ChannelArtifact,
	keys minisign.KeyRing,
	opts FetchOptions,
) (tmpName, verifiedSHA256, keyIDHex string, err error) {
	if root == nil {
		return "", "", "", ErrInvalidConfig
	}
	if err := keys.Validate(); err != nil {
		return "", "", "", fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}
	sumsU, err := ValidateFetchURL(release.SumsURL, opts.AllowLoopbackHTTP)
	if err != nil {
		return "", "", "", err
	}
	sigU, err := ValidateFetchURL(release.SumsSigURL, opts.AllowLoopbackHTTP)
	if err != nil {
		return "", "", "", err
	}
	artU, err := ValidateFetchURL(artifact.URL, opts.AllowLoopbackHTTP)
	if err != nil {
		return "", "", "", err
	}

	sumsClient := newFetchHTTPClient(opts.Timeout, opts.AllowLoopbackHTTP, sumsU.Scheme, false, opts.LookupIP)
	sumsBytes, err := fetchBoundedBytes(ctx, sumsClient, sumsU.String(), MaxSumsBytes)
	if err != nil {
		return "", "", "", err
	}
	sigClient := newFetchHTTPClient(opts.Timeout, opts.AllowLoopbackHTTP, sigU.Scheme, false, opts.LookupIP)
	sigBytes, err := fetchBoundedBytes(ctx, sigClient, sigU.String(), MaxSigBytes)
	if err != nil {
		return "", "", "", err
	}

	sig, err := minisign.ParseSignature(sigBytes)
	if err != nil {
		return "", "", "", fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}
	sigRes, err := keys.VerifyBytes(sumsBytes, sig)
	if err != nil {
		return "", "", "", fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}
	if err := verifyTrustedComment(sigRes.TrustedComment, release.Version, opts.Channel, opts.RequireSignedComment); err != nil {
		return "", "", "", err
	}

	maxDownload := opts.MaxDownloadBytes
	if maxDownload <= 0 || maxDownload > MaxDownloadBytes {
		maxDownload = MaxDownloadBytes
	}

	randPart, err := randomHex(6)
	if err != nil {
		return "", "", "", err
	}
	localTmp := ".candidate-" + randPart + ".tmp"
	f, err := root.OpenFile(localTmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = f.Close()
			_ = root.Remove(localTmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return "", "", "", err
	}

	artClient := newFetchHTTPClient(opts.Timeout, opts.AllowLoopbackHTTP, artU.Scheme, false, opts.LookupIP)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artU.String(), nil)
	if err != nil {
		return "", "", "", sanitizeHTTPError(err, ErrUpstreamHTTP)
	}
	resp, err := artClient.Do(req)
	if err != nil {
		return "", "", "", sanitizeHTTPError(err, ErrUpstreamHTTP)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("%w: artifact HTTP status %d", ErrUpstreamHTTP, resp.StatusCode)
	}

	written, err := io.Copy(f, io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return "", "", "", sanitizeHTTPError(err, ErrUpstreamHTTP)
	}
	if written > maxDownload {
		return "", "", "", fmt.Errorf("%w: candidate exceeds %d bytes", ErrDownloadTooLarge, maxDownload)
	}
	if err := f.Sync(); err != nil {
		return "", "", "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", "", err
	}

	res, err := minisign.VerifyChecksumManifest(sumsBytes, sigBytes, keys, artifact.Name, f)
	if err != nil {
		if errors.Is(err, minisign.ErrChecksumMismatch) {
			return "", "", "", fmt.Errorf("%w: %v", ErrChecksumMismatch, err)
		}
		return "", "", "", fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}
	if artifact.SizeBytes > 0 && written != artifact.SizeBytes {
		return "", "", "", fmt.Errorf("%w: downloaded %d bytes, expected %d", ErrChecksumMismatch, written, artifact.SizeBytes)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(artifact.SHA256))
	gotSHA := strings.ToLower(res.SHA256Hex)
	if subtle.ConstantTimeCompare([]byte(wantSHA), []byte(gotSHA)) != 1 {
		return "", "", "", fmt.Errorf("%w: manifest digest mismatch", ErrChecksumMismatch)
	}
	if err := f.Close(); err != nil {
		return "", "", "", err
	}
	keep = true
	return localTmp, gotSHA, res.KeyIDHex, nil
}
