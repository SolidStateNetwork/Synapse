package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	// DefaultMaxDownloadBytes caps candidate binary downloads at 64 MiB.
	DefaultMaxDownloadBytes int64 = 64 * 1024 * 1024
	// DefaultDownloadTimeout bounds candidate download requests when unspecified.
	DefaultDownloadTimeout = 2 * time.Minute

	defaultValidatorTimeout = 10 * time.Second
	maxDownloadRedirects    = 5
	maxValidatorOutputBytes = 16 * 1024
)

// SignatureVerifier verifies detached cryptographic signatures (e.g. minisign Ed25519)
// over a staged candidate artifact before slot promotion.
type SignatureVerifier interface {
	Verify(ctx context.Context, artifactPath string, expectedSHA256 string) error
}

// SignatureVerifierFunc adapts an ordinary function to SignatureVerifier.
type SignatureVerifierFunc func(ctx context.Context, artifactPath string, expectedSHA256 string) error

// Verify calls f(ctx, artifactPath, expectedSHA256).
func (f SignatureVerifierFunc) Verify(ctx context.Context, artifactPath string, expectedSHA256 string) error {
	return f(ctx, artifactPath, expectedSHA256)
}

// BinaryValidator executes a pre-switch candidate self-test (e.g. "<staged> version").
type BinaryValidator interface {
	Validate(ctx context.Context, binaryPath string, expectedVersion string) error
}

// BinaryValidatorFunc adapts an ordinary function to BinaryValidator.
type BinaryValidatorFunc func(ctx context.Context, binaryPath string, expectedVersion string) error

// Validate calls f(ctx, binaryPath, expectedVersion).
func (f BinaryValidatorFunc) Validate(ctx context.Context, binaryPath string, expectedVersion string) error {
	return f(ctx, binaryPath, expectedVersion)
}

type execBinaryValidator struct {
	timeout time.Duration
}

// NewExecBinaryValidator returns a BinaryValidator that executes "<binaryPath> version",
// requires exit status 0, and verifies expectedVersion appears in stdout when non-empty.
func NewExecBinaryValidator(timeout time.Duration) BinaryValidator {
	if timeout <= 0 {
		timeout = defaultValidatorTimeout
	}
	return &execBinaryValidator{timeout: timeout}
}

func (v *execBinaryValidator) Validate(ctx context.Context, binaryPath string, expectedVersion string) error {
	runCtx, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binaryPath, "version")
	var outBuf, errBuf limitedBuffer
	outBuf.limit = maxValidatorOutputBytes
	errBuf.limit = maxValidatorOutputBytes
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	if err := cmd.Run(); err != nil {
		return fmt.Errorf(
			"%w: executing %q version failed: %w (stderr: %s)",
			ErrCandidateValidation,
			binaryPath,
			err,
			strings.TrimSpace(errBuf.String()),
		)
	}

	wantVer := strings.TrimSpace(expectedVersion)
	gotOut := outBuf.String()
	if wantVer != "" && !strings.Contains(gotOut, wantVer) {
		return fmt.Errorf(
			"%w: candidate version output %q does not contain expected version %q",
			ErrCandidateValidation,
			strings.TrimSpace(gotOut),
			wantVer,
		)
	}
	return nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	total := len(p)
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return total, nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

// ValidateDownloadURL strictly enforces https:// URLs with a non-empty hostname and zero userinfo.
func ValidateDownloadURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: download URL must not be empty", ErrInsecureTransport)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return nil, fmt.Errorf("%w: download URL contains control characters", ErrInsecureTransport)
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed download URL: %w", ErrInsecureTransport, err)
	}
	if parsed.Scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q is prohibited (https required)", ErrInsecureTransport, parsed.Scheme)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: URL userinfo credentials are prohibited", ErrInsecureTransport)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("%w: download URL hostname must not be empty", ErrInsecureTransport)
	}
	return parsed, nil
}

func buildDownloadClient(base *http.Client, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultDownloadTimeout
	}
	var client http.Client
	if base != nil {
		client = *base
	} else {
		client = http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS12,
				},
				ForceAttemptHTTP2: true,
			},
		}
	}
	if client.Timeout <= 0 {
		client.Timeout = timeout
	}

	prevCheck := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxDownloadRedirects {
			return fmt.Errorf("%w: stopped after %d redirects", ErrInsecureTransport, maxDownloadRedirects)
		}
		if _, err := ValidateDownloadURL(req.URL.String()); err != nil {
			return err
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return &client
}

type stageParams struct {
	client         *http.Client
	timeout        time.Duration
	downloadURL    string
	expectedSHA256 string
	targetVersion  string
	slotDir        string
	destPath       string
	maxBytes       int64
	sigVerifier    SignatureVerifier
	validator      BinaryValidator
}

func stageCandidate(ctx context.Context, p stageParams) error {
	parsedURL, err := ValidateDownloadURL(p.downloadURL)
	if err != nil {
		return err
	}
	expectedNorm, err := NormalizeSHA256Hex(p.expectedSHA256)
	if err != nil {
		return err
	}
	if p.validator == nil {
		return fmt.Errorf("%w: candidate BinaryValidator must not be nil", ErrInvalidConfig)
	}

	maxBytes := p.maxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDownloadBytes
	}
	if err := os.MkdirAll(p.slotDir, slotDirPerm); err != nil {
		return fmt.Errorf("ensuring inactive slot directory %q: %w", p.slotDir, err)
	}

	client := buildDownloadClient(p.client, p.timeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return fmt.Errorf("creating candidate download request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("downloading candidate binary: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading candidate binary: unexpected HTTP status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return fmt.Errorf("%w: Content-Length %d exceeds limit %d", ErrDownloadTooLarge, resp.ContentLength, maxBytes)
	}

	tmpFile, err := os.CreateTemp(p.slotDir, ".axon-stage-*.tmp")
	if err != nil {
		return fmt.Errorf("creating staged temp file in %q: %w", p.slotDir, err)
	}
	tmpPath := tmpFile.Name()
	promoted := false
	defer func() {
		if !promoted {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(resp.Body, maxBytes+1))
	syncErr := tmpFile.Sync()
	closeErr := tmpFile.Close()

	if copyErr != nil {
		return fmt.Errorf("streaming candidate binary: %w", copyErr)
	}
	if syncErr != nil {
		return fmt.Errorf("fsync staged candidate %q: %w", tmpPath, syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("closing staged candidate %q: %w", tmpPath, closeErr)
	}
	if written > maxBytes {
		return fmt.Errorf("%w: downloaded more than %d bytes", ErrDownloadTooLarge, maxBytes)
	}
	if written <= 0 {
		return fmt.Errorf("%w: candidate binary response body is empty", ErrChecksumMismatch)
	}

	actualHex := hex.EncodeToString(hasher.Sum(nil))
	if !EqualSHA256Hex(actualHex, expectedNorm) {
		return fmt.Errorf("%w: expected %s, got %s", ErrChecksumMismatch, expectedNorm, actualHex)
	}

	if p.sigVerifier != nil {
		if err := p.sigVerifier.Verify(ctx, tmpPath, expectedNorm); err != nil {
			return fmt.Errorf("%w: %w", ErrSignatureInvalid, err)
		}
	}

	if err := os.Chmod(tmpPath, binaryFilePerm); err != nil {
		return fmt.Errorf("setting executable permissions on %q: %w", tmpPath, err)
	}

	if err := p.validator.Validate(ctx, tmpPath, p.targetVersion); err != nil {
		return fmt.Errorf("%w: %w", ErrCandidateValidation, err)
	}

	if err := os.Rename(tmpPath, p.destPath); err != nil {
		return fmt.Errorf("promoting verified candidate to %q: %w", p.destPath, err)
	}
	promoted = true
	return nil
}
