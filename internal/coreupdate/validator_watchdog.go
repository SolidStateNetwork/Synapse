package coreupdate

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultValidatorTimeout = 10 * time.Second
	defaultValidatorWait    = 2 * time.Second
	defaultMaxCommandOutput = 64 * 1024
	defaultMaxHealthBytes   = 64 * 1024
	defaultHealthTimeout    = 5 * time.Second
)

// BinaryValidator verifies a promoted candidate binary before recording it as staged.
type BinaryValidator interface {
	Validate(ctx context.Context, binPath, expectedVersion string) error
}

// BinaryValidatorFunc adapts a function to BinaryValidator.
type BinaryValidatorFunc func(ctx context.Context, binPath, expectedVersion string) error

// Validate calls f.
func (f BinaryValidatorFunc) Validate(ctx context.Context, binPath, expectedVersion string) error {
	return f(ctx, binPath, expectedVersion)
}

// ExecBinaryValidator executes fixed-argv zero-shell --version and --verify-audit
// checks against a candidate binary inside an ephemeral 0700 directory outside <DataDir>.
type ExecBinaryValidator struct {
	Timeout        time.Duration
	WaitDelay      time.Duration
	MaxOutputBytes int
	DataDir        string
}

// Validate checks that binPath reports expectedVersion on --version and returns
// strict JSON with valid:true on --verify-audit against an ephemeral empty data directory.
func (v *ExecBinaryValidator) Validate(ctx context.Context, binPath, expectedVersion string) error {
	if strings.TrimSpace(binPath) == "" || strings.TrimSpace(expectedVersion) == "" {
		return fmt.Errorf("%w: empty binary path or expected version", ErrCandidateValidation)
	}
	timeout := v.Timeout
	if timeout <= 0 {
		timeout = defaultValidatorTimeout
	}
	waitDelay := v.WaitDelay
	if waitDelay <= 0 {
		waitDelay = defaultValidatorWait
	}
	maxOut := v.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = defaultMaxCommandOutput
	}

	tmpDir, err := os.MkdirTemp("", "synapse-coreupdate-verify-*")
	if err != nil {
		return fmt.Errorf("%w: create ephemeral dir: %v", ErrCandidateValidation, err)
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return fmt.Errorf("%w: chmod ephemeral dir: %v", ErrCandidateValidation, err)
	}
	if v.DataDir != "" && isPathWithin(tmpDir, v.DataDir) {
		return fmt.Errorf("%w: ephemeral verification dir overlaps data dir", ErrCandidateValidation)
	}

	env := scrubbedValidatorEnv(tmpDir)

	verOut, err := runCappedCommand(ctx, timeout, waitDelay, maxOut, env, binPath, "--version")
	if err != nil {
		return fmt.Errorf("%w: --version failed: %v", ErrCandidateValidation, err)
	}
	if !containsVersionToken(string(verOut), expectedVersion) {
		return fmt.Errorf("%w: --version output did not contain %q", ErrCandidateValidation, expectedVersion)
	}

	auditOut, err := runCappedCommand(ctx, timeout, waitDelay, maxOut, env, binPath, "--data-dir", tmpDir, "--verify-audit")
	if err != nil {
		return fmt.Errorf("%w: --verify-audit failed: %v", ErrCandidateValidation, err)
	}
	var report struct {
		Valid *bool `json:"valid"`
	}
	if err := decodeStrictJSON(auditOut, &report, false); err != nil {
		return fmt.Errorf("%w: invalid --verify-audit JSON: %v", ErrCandidateValidation, err)
	}
	if report.Valid == nil || !*report.Valid {
		return fmt.Errorf("%w: --verify-audit returned valid=false", ErrCandidateValidation)
	}
	return nil
}

func isPathWithin(target, base string) bool {
	if strings.TrimSpace(base) == "" {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return true
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return true
	}
	if evalTarget, err := filepath.EvalSymlinks(absTarget); err == nil {
		absTarget = evalTarget
	}
	if evalBase, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = evalBase
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return true
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func scrubbedValidatorEnv(tmpDir string) []string {
	var cleanParts []string
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" || !filepath.IsAbs(entry) {
			continue
		}
		cleanParts = append(cleanParts, entry)
	}
	pathVal := strings.Join(cleanParts, string(filepath.ListSeparator))
	if pathVal == "" {
		pathVal = "/usr/bin:/bin"
	}
	return []string{
		"PATH=" + pathVal,
		"TMPDIR=" + tmpDir,
		"HOME=" + tmpDir,
	}
}

func runCappedCommand(
	ctx context.Context,
	timeout, waitDelay time.Duration,
	maxBytes int,
	env []string,
	binPath string,
	args ...string,
) ([]byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, binPath, args...)
	cmd.Env = env
	cmd.WaitDelay = waitDelay
	out := &cappedBuffer{limit: maxBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	data, overflow := out.snapshot()
	if err != nil {
		return data, err
	}
	if overflow {
		return nil, fmt.Errorf("output exceeded %d bytes", maxBytes)
	}
	return data, nil
}

type cappedBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.limit - c.buf.Len()
	if rem <= 0 {
		c.overflow = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = c.buf.Write(p[:rem])
		c.overflow = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *cappedBuffer) snapshot() ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes()), c.overflow
}

func containsVersionToken(output, expected string) bool {
	trimmed := strings.TrimPrefix(expected, "v")
	for _, tok := range strings.FieldsFunc(output, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '(' || r == ')' || r == ',' || r == ';'
	}) {
		if tok == expected || strings.TrimPrefix(tok, "v") == trimmed {
			return true
		}
	}
	return false
}

// HealthProber checks a running Synapse Core /healthz endpoint for the expected version.
type HealthProber interface {
	Probe(ctx context.Context, healthzURL, expectedVersion string) error
}

// HealthProberFunc adapts a function to HealthProber.
type HealthProberFunc func(ctx context.Context, healthzURL, expectedVersion string) error

// Probe calls f.
func (f HealthProberFunc) Probe(ctx context.Context, healthzURL, expectedVersion string) error {
	return f(ctx, healthzURL, expectedVersion)
}

// LoopbackHealthProber probes only loopback /healthz endpoints and verifies HTTP 200,
// status=="ok", service=="synapse-core", and version==expectedVersion.
type LoopbackHealthProber struct {
	Timeout           time.Duration
	AllowLoopbackHTTP bool
	MaxResponseBytes  int64
	LookupIP          func(context.Context, string) ([]net.IP, error)
}

// Probe performs a single bounded healthz request against a strictly loopback URL.
func (p *LoopbackHealthProber) Probe(ctx context.Context, healthzURL, expectedVersion string) error {
	u, err := ValidateFetchURL(healthzURL, p.AllowLoopbackHTTP)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrHealthCheckFailed, err)
	}
	host := u.Hostname()
	if !isAllowedLoopbackHost(host) {
		return fmt.Errorf("%w: healthz probe restricted to loopback host", ErrHealthCheckFailed)
	}
	if addr, err := netip.ParseAddr(host); err == nil && (addr.Is4In6() || addr.Zone() != "" || !addr.IsLoopback()) {
		return fmt.Errorf("%w: invalid loopback healthz address", ErrHealthCheckFailed)
	}

	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultHealthTimeout
	}
	maxBytes := p.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxHealthBytes
	}

	client := newFetchHTTPClient(timeout, p.AllowLoopbackHTTP, u.Scheme, true, p.LookupIP)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return sanitizeHTTPError(err, ErrHealthCheckFailed)
	}
	resp, err := client.Do(req)
	if err != nil {
		return sanitizeHTTPError(err, ErrHealthCheckFailed)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: HTTP status %d", ErrHealthCheckFailed, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return sanitizeHTTPError(err, ErrHealthCheckFailed)
	}
	if int64(len(body)) > maxBytes {
		return fmt.Errorf("%w: response exceeds %d bytes", ErrHealthCheckFailed, maxBytes)
	}
	var payload struct {
		Status  string `json:"status"`
		Service string `json:"service"`
		Version string `json:"version"`
	}
	if err := decodeStrictJSON(body, &payload, false); err != nil {
		return fmt.Errorf("%w: invalid JSON: %v", ErrHealthCheckFailed, err)
	}
	if payload.Status != "ok" {
		return fmt.Errorf("%w: status %q != ok", ErrHealthCheckFailed, payload.Status)
	}
	if payload.Service != "synapse-core" {
		return fmt.Errorf("%w: service %q != synapse-core", ErrHealthCheckFailed, payload.Service)
	}
	if strings.TrimPrefix(payload.Version, "v") != strings.TrimPrefix(expectedVersion, "v") {
		return fmt.Errorf("%w: version %q != %q", ErrHealthCheckFailed, payload.Version, expectedVersion)
	}
	return nil
}
