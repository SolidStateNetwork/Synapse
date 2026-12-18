package logs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// SourceKind identifies a read-only log backend adapter.
type SourceKind string

const (
	// SourceJournald reads systemd unit logs via argv-only journalctl.
	SourceJournald SourceKind = "journald"
	// SourceDocker reads Docker container logs via argv-only docker logs.
	SourceDocker SourceKind = "docker"
	// SourceWorkspace reads regular log files strictly confined inside WorkspaceRoot.
	SourceWorkspace SourceKind = "workspace"
)

const (
	defaultWorkspaceTailBytes = 2 << 20
	maxCommandOutputBytes     = 2 << 20
)

var (
	// ErrInvalidSource indicates an unsupported log source kind.
	ErrInvalidSource = errors.New("logs: invalid source")
	// ErrInvalidTarget indicates a target failed allowlist or symlink-jail validation.
	ErrInvalidTarget = errors.New("logs: invalid target")
	// ErrTargetNotFound indicates the requested unit, container, or log file does not exist.
	ErrTargetNotFound = errors.New("logs: target not found")
	// ErrSourceUnavailable indicates the log backend binary or workspace root is unavailable.
	ErrSourceUnavailable = errors.New("logs: source unavailable")
	// ErrSourceTimeout indicates the log read timed out.
	ErrSourceTimeout = errors.New("logs: source timeout")
	// ErrSourceRead indicates a non-zero backend exit or filesystem read failure.
	ErrSourceRead = errors.New("logs: source read failed")

	journaldUnitPattern    = regexp.MustCompile(`^[a-zA-Z0-9@_.:-]{1,128}$`)
	dockerContainerPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	workspacePathPattern   = regexp.MustCompile(`^[a-zA-Z0-9_./-]{1,256}$`)
)

// SourceRequest carries validated parameters to a LogSource adapter.
type SourceRequest struct {
	Source   SourceKind
	Target   string
	Limit    int
	Since    *time.Time
	Until    *time.Time
	Level    string
	Contains string
	Cursor   int
}

// RawEntry represents one unredacted log entry returned by a LogSource prior to Engine scrubbing.
type RawEntry struct {
	Timestamp time.Time
	RawTS     string
	Level     string
	Message   string
}

// LogSource fetches bounded raw log entries in read-only mode.
type LogSource interface {
	Fetch(ctx context.Context, req SourceRequest) ([]RawEntry, bool, error)
}

// CommandRunner executes an external binary directly by argv without a shell.
type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ValidateSource verifies kind is one of journald, docker, or workspace.
func ValidateSource(kind SourceKind) error {
	switch kind {
	case SourceJournald, SourceDocker, SourceWorkspace:
		return nil
	default:
		return ErrInvalidSource
	}
}

// ValidateTarget enforces strict per-source allowlists preventing flag, command, and path injection.
func ValidateTarget(kind SourceKind, target string) error {
	if target == "" || hasControlChars(target) || strings.Contains(target, "..") {
		return ErrInvalidTarget
	}
	switch kind {
	case SourceJournald:
		if strings.HasPrefix(target, "-") || !journaldUnitPattern.MatchString(target) {
			return ErrInvalidTarget
		}
		return nil
	case SourceDocker:
		if !dockerContainerPattern.MatchString(target) {
			return ErrInvalidTarget
		}
		return nil
	case SourceWorkspace:
		if strings.HasPrefix(target, "-") || strings.HasPrefix(target, "/") || strings.Contains(target, `\`) || strings.Contains(target, ":") {
			return ErrInvalidTarget
		}
		if filepath.IsAbs(target) || filepath.VolumeName(target) != "" || !workspacePathPattern.MatchString(target) {
			return ErrInvalidTarget
		}
		for _, seg := range strings.Split(target, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return ErrInvalidTarget
			}
		}
		return nil
	default:
		return ErrInvalidSource
	}
}

// WorkspaceFileSource reads bounded tail lines from regular files confined under Root.
type WorkspaceFileSource struct {
	Root         string
	MaxTailBytes int64
}

// NewWorkspaceFileSource creates a symlink-jailed read-only workspace file log source.
func NewWorkspaceFileSource(root string) *WorkspaceFileSource {
	return &WorkspaceFileSource{
		Root:         strings.TrimSpace(root),
		MaxTailBytes: defaultWorkspaceTailBytes,
	}
}

// Fetch reads tail lines from req.Target strictly confined under s.Root.
func (s *WorkspaceFileSource) Fetch(ctx context.Context, req SourceRequest) ([]RawEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, ErrSourceTimeout
	}
	if err := ValidateTarget(SourceWorkspace, req.Target); err != nil {
		return nil, false, ErrInvalidTarget
	}
	if strings.TrimSpace(s.Root) == "" {
		return nil, false, ErrSourceUnavailable
	}

	absRoot, err := filepath.Abs(s.Root)
	if err != nil {
		return nil, false, ErrSourceUnavailable
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, false, ErrSourceUnavailable
	}
	rootInfo, err := os.Stat(realRoot)
	if err != nil || !rootInfo.IsDir() {
		return nil, false, ErrSourceUnavailable
	}

	resolvedPath, err := resolveConfinedRegularFile(realRoot, req.Target)
	if err != nil {
		return nil, false, err
	}

	f, err := os.Open(resolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, ErrTargetNotFound
		}
		return nil, false, ErrSourceRead
	}
	defer f.Close()

	fInfo, err := f.Stat()
	if err != nil {
		return nil, false, ErrSourceRead
	}
	if !fInfo.Mode().IsRegular() {
		return nil, false, ErrInvalidTarget
	}

	maxTail := s.MaxTailBytes
	if maxTail <= 0 {
		maxTail = defaultWorkspaceTailBytes
	}

	size := fInfo.Size()
	var offset int64
	truncated := false
	if size > maxTail {
		offset = size - maxTail
		truncated = true
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, false, ErrSourceRead
		}
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxTail))
	if err != nil {
		return nil, false, ErrSourceRead
	}
	if offset > 0 {
		if nl := bytes.IndexByte(raw, '\n'); nl >= 0 {
			raw = raw[nl+1:]
		} else {
			raw = nil
		}
	}
	return parseRawLogLines(raw), truncated, nil
}

func resolveConfinedRegularFile(realRoot, relTarget string) (string, error) {
	parts := strings.Split(relTarget, "/")
	cur := realRoot
	var finalPath string
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		if !isWithinRoot(realRoot, cur) {
			return "", ErrInvalidTarget
		}
		linfo, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", ErrTargetNotFound
			}
			return "", ErrSourceRead
		}
		evalCur, err := filepath.EvalSymlinks(cur)
		if err != nil {
			if linfo.Mode()&os.ModeSymlink != 0 {
				return "", ErrInvalidTarget
			}
			if errors.Is(err, os.ErrNotExist) {
				return "", ErrTargetNotFound
			}
			return "", ErrSourceRead
		}
		if !isWithinRoot(realRoot, evalCur) {
			return "", ErrInvalidTarget
		}
		finalPath = evalCur
	}

	st, err := os.Stat(finalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrTargetNotFound
		}
		return "", ErrSourceRead
	}
	if !st.Mode().IsRegular() {
		return "", ErrInvalidTarget
	}
	return finalPath, nil
}

func isWithinRoot(realRoot, candidate string) bool {
	cleanRoot := filepath.Clean(realRoot)
	cleanCand := filepath.Clean(candidate)
	if runtime.GOOS == "windows" {
		cleanRoot = strings.ToLower(cleanRoot)
		cleanCand = strings.ToLower(cleanCand)
	}
	if cleanCand == cleanRoot {
		return true
	}
	prefix := cleanRoot
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(cleanCand, prefix)
}

// ExecJournaldSource reads systemd unit logs via direct argv execution of journalctl.
type ExecJournaldSource struct {
	runner CommandRunner
}

// NewExecJournaldSource returns an argv-only journalctl LogSource.
func NewExecJournaldSource(runner CommandRunner) *ExecJournaldSource {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &ExecJournaldSource{runner: runner}
}

// Fetch invokes journalctl directly without a shell and parses short-iso output lines.
func (s *ExecJournaldSource) Fetch(ctx context.Context, req SourceRequest) ([]RawEntry, bool, error) {
	if err := ValidateTarget(SourceJournald, req.Target); err != nil {
		return nil, false, ErrInvalidTarget
	}
	tailCount := sourceTailLines(req)
	args := []string{
		"--no-pager",
		"-o", "short-iso",
		"-n", strconv.Itoa(tailCount),
		"--unit=" + req.Target,
	}
	if req.Since != nil {
		args = append(args, "--since="+req.Since.UTC().Format(time.RFC3339))
	}
	if req.Until != nil {
		args = append(args, "--until="+req.Until.UTC().Format(time.RFC3339))
	}
	out, err := s.runner(ctx, "journalctl", args...)
	if err != nil {
		return nil, false, classifyCommandError(ctx, out, err)
	}
	entries := parseRawLogLines(out)
	return entries, len(entries) >= tailCount, nil
}

// ExecDockerSource reads Docker container logs via direct argv execution of docker logs.
type ExecDockerSource struct {
	runner CommandRunner
}

// NewExecDockerSource returns an argv-only docker logs LogSource.
func NewExecDockerSource(runner CommandRunner) *ExecDockerSource {
	if runner == nil {
		runner = defaultCommandRunner
	}
	return &ExecDockerSource{runner: runner}
}

// Fetch invokes docker logs directly without a shell and parses timestamped lines.
func (s *ExecDockerSource) Fetch(ctx context.Context, req SourceRequest) ([]RawEntry, bool, error) {
	if err := ValidateTarget(SourceDocker, req.Target); err != nil {
		return nil, false, ErrInvalidTarget
	}
	tailCount := sourceTailLines(req)
	args := []string{
		"logs",
		"--timestamps",
		"--tail", strconv.Itoa(tailCount),
	}
	if req.Since != nil {
		args = append(args, "--since", req.Since.UTC().Format(time.RFC3339))
	}
	if req.Until != nil {
		args = append(args, "--until", req.Until.UTC().Format(time.RFC3339))
	}
	args = append(args, "--", req.Target)

	out, err := s.runner(ctx, "docker", args...)
	if err != nil {
		return nil, false, classifyCommandError(ctx, out, err)
	}
	entries := parseRawLogLines(out)
	return entries, len(entries) >= tailCount, nil
}

func sourceTailLines(req SourceRequest) int {
	want := req.Cursor + req.Limit + 1
	if want < DefaultQueryLimit {
		want = DefaultQueryLimit
	}
	maxFetch := DefaultMaxLines * 4
	if want > maxFetch {
		return maxFetch
	}
	return want
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = l.buf.Write(p)
	}
	return origLen, nil
}

func defaultCommandRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out := &limitedBuffer{max: maxCommandOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	return out.buf.Bytes(), err
}

func classifyCommandError(ctx context.Context, out []byte, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ErrSourceTimeout
	}
	if errors.Is(err, exec.ErrNotFound) {
		return ErrSourceUnavailable
	}
	lower := strings.ToLower(string(out))
	if strings.Contains(lower, "no such container") || strings.Contains(lower, "unit not found") || strings.Contains(lower, "could not be found") {
		return ErrTargetNotFound
	}
	return ErrSourceRead
}

func parseRawLogLines(raw []byte) []RawEntry {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	entries := make([]RawEntry, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		ts, body := extractLeadingTimestamp(line)
		entries = append(entries, RawEntry{
			Timestamp: ts,
			Level:     detectLogLevel(body),
			Message:   body,
		})
	}
	return entries
}

var leadingTSLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.999999-0700",
	"2006-01-02T15:04:05-0700",
}

func extractLeadingTimestamp(line string) (time.Time, string) {
	trimmed := strings.TrimLeft(line, " ")
	sep := strings.IndexByte(trimmed, ' ')
	if sep <= 0 {
		return time.Time{}, line
	}
	cand := trimmed[:sep]
	for _, layout := range leadingTSLayouts {
		if ts, err := time.Parse(layout, cand); err == nil {
			return ts.UTC(), strings.TrimLeft(trimmed[sep+1:], " ")
		}
	}
	return time.Time{}, line
}

func detectLogLevel(text string) string {
	upper := strings.ToUpper(text)
	switch {
	case hasLevelToken(upper, "ERROR", "ERR", "FATAL", "CRIT", "CRITICAL", "PANIC", "ALERT", "EMERG"):
		return "error"
	case hasLevelToken(upper, "WARN", "WARNING"):
		return "warn"
	default:
		return "info"
	}
}

func hasLevelToken(upper string, tokens ...string) bool {
	for _, tok := range tokens {
		if strings.Contains(upper, "LEVEL="+tok) || strings.Contains(upper, `"LEVEL":"`+tok+`"`) || strings.Contains(upper, "["+tok+"]") {
			return true
		}
		idx := strings.Index(upper, tok)
		for idx >= 0 {
			leftOK := idx == 0 || !isAlphaNum(upper[idx-1])
			end := idx + len(tok)
			rightOK := end == len(upper) || !isAlphaNum(upper[end])
			if leftOK && rightOK {
				return true
			}
			next := strings.Index(upper[end:], tok)
			if next < 0 {
				break
			}
			idx = end + next
		}
	}
	return false
}

func isAlphaNum(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}
