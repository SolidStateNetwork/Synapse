package logs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidateSourceAndTarget(t *testing.T) {
	t.Parallel()

	if err := ValidateSource(SourceJournald); err != nil {
		t.Fatalf("ValidateSource(journald) = %v", err)
	}
	if err := ValidateSource(SourceKind("syslog")); !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("ValidateSource(syslog) = %v, want ErrInvalidSource", err)
	}

	cases := []struct {
		name    string
		source  SourceKind
		target  string
		wantErr bool
	}{
		{name: "valid journald unit", source: SourceJournald, target: "synapse.service", wantErr: false},
		{name: "valid journald template unit", source: SourceJournald, target: "synapse-worker@1.service", wantErr: false},
		{name: "journald leading dash flag injection", source: SourceJournald, target: "-u", wantErr: true},
		{name: "journald long flag injection", source: SourceJournald, target: "--output=cat", wantErr: true},
		{name: "journald shell semicolon", source: SourceJournald, target: "synapse;id", wantErr: true},
		{name: "journald shell pipe", source: SourceJournald, target: "synapse|cat", wantErr: true},
		{name: "journald command substitution", source: SourceJournald, target: "$(whoami)", wantErr: true},
		{name: "journald backtick", source: SourceJournald, target: "unit`id`", wantErr: true},
		{name: "journald slash forbidden", source: SourceJournald, target: "dir/synapse.service", wantErr: true},
		{name: "journald dotdot forbidden", source: SourceJournald, target: "synapse..service", wantErr: true},
		{name: "journald NUL byte", source: SourceJournald, target: "synapse\x00.service", wantErr: true},
		{name: "journald over 128 chars", source: SourceJournald, target: strings.Repeat("a", 129), wantErr: true},

		{name: "valid docker container", source: SourceDocker, target: "synapse-core_1.prod", wantErr: false},
		{name: "docker leading dash", source: SourceDocker, target: "--privileged", wantErr: true},
		{name: "docker leading dot", source: SourceDocker, target: ".hidden", wantErr: true},
		{name: "docker leading underscore", source: SourceDocker, target: "_container", wantErr: true},
		{name: "docker ampersand metachar", source: SourceDocker, target: "core&whoami", wantErr: true},
		{name: "docker dotdot forbidden", source: SourceDocker, target: "core..1", wantErr: true},
		{name: "docker over 128 chars", source: SourceDocker, target: strings.Repeat("c", 129), wantErr: true},

		{name: "valid workspace file", source: SourceWorkspace, target: "app.log", wantErr: false},
		{name: "valid workspace nested file", source: SourceWorkspace, target: "services/api/output.log", wantErr: false},
		{name: "workspace leading dash", source: SourceWorkspace, target: "-rf", wantErr: true},
		{name: "workspace parent traversal", source: SourceWorkspace, target: "../secrets.txt", wantErr: true},
		{name: "workspace nested parent traversal", source: SourceWorkspace, target: "logs/../../etc/passwd", wantErr: true},
		{name: "workspace absolute unix path", source: SourceWorkspace, target: "/var/log/syslog", wantErr: true},
		{name: "workspace windows drive path", source: SourceWorkspace, target: `C:\Windows\win.ini`, wantErr: true},
		{name: "workspace shell dollar", source: SourceWorkspace, target: "logs/$HOME.log", wantErr: true},
		{name: "workspace empty target", source: SourceWorkspace, target: "", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateTarget(tc.source, tc.target)
			if tc.wantErr && !errors.Is(err, ErrInvalidTarget) {
				t.Fatalf("ValidateTarget(%q, %q) = %v, want ErrInvalidTarget", tc.source, tc.target, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateTarget(%q, %q) unexpected error: %v", tc.source, tc.target, err)
			}
		})
	}
}

func TestWorkspaceFileSource_ContainmentSymlinkAndTail(t *testing.T) {
	t.Parallel()

	outerDir := t.TempDir()
	workspaceDir := filepath.Join(outerDir, "workspace")
	if err := os.MkdirAll(filepath.Join(workspaceDir, "nested"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	outsideFile := filepath.Join(outerDir, "outside-secret.log")
	if err := os.WriteFile(outsideFile, []byte("2026-12-18T08:00:00Z ERROR outside secret\n"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}

	validLog := filepath.Join(workspaceDir, "nested", "service.log")
	content := strings.Join([]string{
		"2026-12-18T08:00:01Z INFO boot sequence started",
		"2026-12-18T08:00:02Z WARN cache miss on startup",
		"2026-12-18T08:00:03Z ERROR upstream connection refused",
		"",
	}, "\n")
	if err := os.WriteFile(validLog, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile validLog: %v", err)
	}

	src := NewWorkspaceFileSource(workspaceDir)
	entries, truncated, err := src.Fetch(context.Background(), SourceRequest{
		Source: SourceWorkspace,
		Target: "nested/service.log",
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("WorkspaceFileSource.Fetch unexpected error: %v", err)
	}
	if truncated {
		t.Fatalf("expected truncated=false for small file")
	}
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3", len(entries))
	}
	if entries[2].Level != "error" || !strings.Contains(entries[2].Message, "upstream connection refused") {
		t.Fatalf("unexpected third entry: %+v", entries[2])
	}

	// Directory target rejected as invalid target.
	if _, _, err := src.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "nested"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("directory target err = %v, want ErrInvalidTarget", err)
	}

	// Missing file returns ErrTargetNotFound.
	if _, _, err := src.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "missing.log"}); !errors.Is(err, ErrTargetNotFound) {
		t.Fatalf("missing file err = %v, want ErrTargetNotFound", err)
	}

	// Missing workspace root returns ErrSourceUnavailable.
	unavailSrc := NewWorkspaceFileSource(filepath.Join(outerDir, "does-not-exist"))
	if _, _, err := unavailSrc.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "app.log"}); !errors.Is(err, ErrSourceUnavailable) {
		t.Fatalf("missing root err = %v, want ErrSourceUnavailable", err)
	}

	// Bounded tail read drops partial leading line and marks truncated=true.
	boundedSrc := &WorkspaceFileSource{
		Root:         workspaceDir,
		MaxTailBytes: 75,
	}
	tailEntries, tailTrunc, err := boundedSrc.Fetch(context.Background(), SourceRequest{
		Source: SourceWorkspace,
		Target: "nested/service.log",
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("bounded Fetch error: %v", err)
	}
	if !tailTrunc || len(tailEntries) != 1 || !strings.Contains(tailEntries[0].Message, "upstream connection refused") {
		t.Fatalf("bounded tail result = (%+v, %v), want 1 complete last line & truncated=true", tailEntries, tailTrunc)
	}

	// Symlink escape outside WorkspaceRoot rejected with ErrInvalidTarget.
	escapeLink := filepath.Join(workspaceDir, "escape.log")
	if symErr := os.Symlink(outsideFile, escapeLink); symErr == nil {
		if _, _, err := src.Fetch(context.Background(), SourceRequest{
			Source: SourceWorkspace,
			Target: "escape.log",
		}); !errors.Is(err, ErrInvalidTarget) {
			t.Fatalf("symlink escape err = %v, want ErrInvalidTarget", err)
		}
	}

	// Broken symlink rejected with ErrInvalidTarget.
	brokenLink := filepath.Join(workspaceDir, "broken.log")
	if symErr := os.Symlink(filepath.Join(outerDir, "missing-outside.log"), brokenLink); symErr == nil {
		if _, _, err := src.Fetch(context.Background(), SourceRequest{
			Source: SourceWorkspace,
			Target: "broken.log",
		}); !errors.Is(err, ErrInvalidTarget) {
			t.Fatalf("broken symlink err = %v, want ErrInvalidTarget", err)
		}
	}

	// Cancelled context, invalid direct target, empty root, file-as-root, and no-newline tail truncation.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := src.Fetch(cancelCtx, SourceRequest{Source: SourceWorkspace, Target: "nested/service.log"}); !errors.Is(err, ErrSourceTimeout) {
		t.Fatalf("cancelled ctx err = %v, want ErrSourceTimeout", err)
	}
	if _, _, err := src.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "../escape.log"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("direct invalid target err = %v, want ErrInvalidTarget", err)
	}
	emptyRootSrc := &WorkspaceFileSource{}
	if _, _, err := emptyRootSrc.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "app.log"}); !errors.Is(err, ErrSourceUnavailable) {
		t.Fatalf("empty root err = %v, want ErrSourceUnavailable", err)
	}
	fileAsRootSrc := NewWorkspaceFileSource(validLog)
	if _, _, err := fileAsRootSrc.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "app.log"}); !errors.Is(err, ErrSourceUnavailable) {
		t.Fatalf("file-as-root err = %v, want ErrSourceUnavailable", err)
	}

	noNewlineFile := filepath.Join(workspaceDir, "single.log")
	if err := os.WriteFile(noNewlineFile, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("WriteFile single.log: %v", err)
	}
	tinyTail := &WorkspaceFileSource{Root: workspaceDir, MaxTailBytes: 32}
	singleEntries, singleTrunc, err := tinyTail.Fetch(context.Background(), SourceRequest{Source: SourceWorkspace, Target: "single.log"})
	if err != nil || !singleTrunc || len(singleEntries) != 0 {
		t.Fatalf("no-newline tail = (%+v, %v, %v), want empty & truncated=true", singleEntries, singleTrunc, err)
	}
}

func TestDefaultCommandRunnerAndHelpers(t *testing.T) {
	t.Parallel()

	if err := ValidateTarget(SourceKind("invalid"), "target"); !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("ValidateTarget invalid source = %v, want ErrInvalidSource", err)
	}
	if err := ValidateTarget(SourceWorkspace, "a//b.log"); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("ValidateTarget empty segment = %v, want ErrInvalidTarget", err)
	}

	// Exercise limitedBuffer truncation beyond max.
	lb := &limitedBuffer{max: 8}
	n, err := lb.Write([]byte("0123456789abcdef"))
	if err != nil || n != 16 || lb.buf.String() != "01234567" {
		t.Fatalf("limitedBuffer = (%d, %v, %q)", n, err, lb.buf.String())
	}
	if n2, err2 := lb.Write([]byte("more")); err2 != nil || n2 != 4 || lb.buf.String() != "01234567" {
		t.Fatalf("limitedBuffer full write = (%d, %v, %q)", n2, err2, lb.buf.String())
	}

	// Exercise defaultCommandRunner against own test binary (-test.run=^$ exits 0 quickly without shell).
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	out, err := defaultCommandRunner(context.Background(), selfBin, "-test.run=^$")
	if err != nil || len(out) == 0 {
		t.Fatalf("defaultCommandRunner selfBin err=%v out=%q", err, string(out))
	}
	if _, err := defaultCommandRunner(context.Background(), "synapse-nonexistent-binary-xyz987"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("defaultCommandRunner missing binary err = %v, want exec.ErrNotFound", err)
	}

	// Exercise level token boundary scanning and direct docker flag rejection.
	dSrc := NewExecDockerSource(nil)
	if _, _, err := dSrc.Fetch(context.Background(), SourceRequest{Source: SourceDocker, Target: "-f"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("docker direct flag injection err = %v, want ErrInvalidTarget", err)
	}
	if got := sourceTailLines(SourceRequest{Cursor: 5000, Limit: 500}); got != DefaultMaxLines*4 {
		t.Fatalf("sourceTailLines capped = %d, want %d", got, DefaultMaxLines*4)
	}
	parsed := parseRawLogLines([]byte("plain line with TERROR word then real ERROR token\nno-space-line\n"))
	if len(parsed) != 2 || parsed[0].Level != "error" || parsed[1].Level != "info" {
		t.Fatalf("unexpected parsed lines: %+v", parsed)
	}
}

func TestExecJournaldAndDockerSources_ArgvSafety(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	var gotName string
	var gotArgs []string
	jSrc := NewExecJournaldSource(func(_ context.Context, name string, args ...string) ([]byte, error) {
		gotName = name
		gotArgs = slices.Clone(args)
		return []byte("2026-12-18T08:30:00+00:00 host synapse[123]: INFO service healthy\n"), nil
	})

	entries, _, err := jSrc.Fetch(context.Background(), SourceRequest{
		Source: SourceJournald,
		Target: "synapse.service",
		Limit:  25,
		Since:  &since,
		Until:  &until,
	})
	if err != nil {
		t.Fatalf("ExecJournaldSource.Fetch failed: %v", err)
	}
	if gotName != "journalctl" {
		t.Fatalf("journald binary = %q, want journalctl", gotName)
	}
	for _, arg := range gotArgs {
		if arg == "sh" || arg == "-c" || arg == "bash" {
			t.Fatalf("forbidden shell argument %q in %v", arg, gotArgs)
		}
	}
	if !slices.Contains(gotArgs, "--no-pager") || !slices.Contains(gotArgs, "--unit=synapse.service") {
		t.Fatalf("unexpected journalctl args: %v", gotArgs)
	}
	if len(entries) != 1 || entries[0].Level != "info" {
		t.Fatalf("unexpected journald entries: %+v", entries)
	}

	// Defense-in-depth flag rejection even if called directly.
	if _, _, err := jSrc.Fetch(context.Background(), SourceRequest{Source: SourceJournald, Target: "-u"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("direct flag injection err = %v, want ErrInvalidTarget", err)
	}

	dSrc := NewExecDockerSource(func(_ context.Context, name string, args ...string) ([]byte, error) {
		gotName = name
		gotArgs = slices.Clone(args)
		return []byte("2026-12-18T08:45:00.123456789Z ERROR container crash loop\n"), nil
	})
	dEntries, _, err := dSrc.Fetch(context.Background(), SourceRequest{
		Source: SourceDocker,
		Target: "synapse-core",
		Limit:  50,
		Since:  &since,
		Until:  &until,
	})
	if err != nil {
		t.Fatalf("ExecDockerSource.Fetch failed: %v", err)
	}
	if gotName != "docker" || len(gotArgs) < 2 || gotArgs[0] != "logs" || gotArgs[len(gotArgs)-2] != "--" || gotArgs[len(gotArgs)-1] != "synapse-core" {
		t.Fatalf("unexpected docker args: %s %v", gotName, gotArgs)
	}
	if len(dEntries) != 1 || dEntries[0].Level != "error" {
		t.Fatalf("unexpected docker entries: %+v", dEntries)
	}

	// Error classification checks on command runner failures.
	errCases := []struct {
		name    string
		runErr  error
		output  string
		wantErr error
	}{
		{name: "timeout", runErr: context.DeadlineExceeded, wantErr: ErrSourceTimeout},
		{name: "binary missing", runErr: exec.ErrNotFound, wantErr: ErrSourceUnavailable},
		{name: "no such container", runErr: errors.New("exit status 1"), output: "Error: No such container: synapse-core", wantErr: ErrTargetNotFound},
		{name: "generic exit", runErr: errors.New("exit status 1"), output: "permission denied", wantErr: ErrSourceRead},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			failing := NewExecDockerSource(func(_ context.Context, _ string, _ ...string) ([]byte, error) {
				return []byte(tc.output), tc.runErr
			})
			_, _, ferr := failing.Fetch(context.Background(), SourceRequest{Source: SourceDocker, Target: "synapse-core"})
			if !errors.Is(ferr, tc.wantErr) {
				t.Fatalf("err = %v, want %v", ferr, tc.wantErr)
			}
		})
	}
}
