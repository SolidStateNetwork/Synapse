package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

type readyCapture struct {
	once  sync.Once
	ready chan []byte
}

func (w *readyCapture) Write(p []byte) (int, error) {
	w.once.Do(func() {
		w.ready <- bytes.Clone(p)
	})
	return len(p), nil
}

func waitReady(t *testing.T, ch <-chan []byte) struct {
	Module    string `json:"module"`
	Transport string `json:"transport"`
	Endpoint  string `json:"endpoint"`
	Status    string `json:"status"`
} {
	t.Helper()
	var announced struct {
		Module    string `json:"module"`
		Transport string `json:"transport"`
		Endpoint  string `json:"endpoint"`
		Status    string `json:"status"`
	}
	select {
	case raw := <-ch:
		if err := json.Unmarshal(raw, &announced); err != nil {
			t.Fatalf("unmarshal ready line: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RunProcess ready announcement")
	}
	return announced
}

func TestRunProcessContractSuiteUnixAndTCP(t *testing.T) {
	const token = "arc-contract-suite-token"
	t.Setenv(modulecontract.ModuleTokenEnvVar, token)

	cases := []struct {
		name      string
		transport string
		flagName  string
	}{
		{name: "unix-listen-unix", transport: modulecontract.TransportUnix, flagName: "--listen-unix"},
		{name: "unix-socket-alias", transport: modulecontract.TransportUnix, flagName: "--socket"},
		{name: "tcp-listen-tcp", transport: modulecontract.TransportHTTP, flagName: "--listen-tcp"},
		{name: "tcp-listen-alias", transport: modulecontract.TransportHTTP, flagName: "--listen"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "syn-arc-")
			if err != nil {
				t.Fatalf("MkdirTemp: %v", err)
			}
			defer os.RemoveAll(dir)

			sockPath := filepath.Join(dir, "archive.sock")
			args := []string{tc.flagName, sockPath}
			if tc.transport == modulecontract.TransportHTTP {
				args = []string{tc.flagName, "127.0.0.1:0"}
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			out := &readyCapture{ready: make(chan []byte, 1)}
			done := make(chan error, 1)
			go func() {
				done <- RunProcess(ctx, args, out, io.Discard)
			}()

			announced := waitReady(t, out.ready)
			if announced.Module != ModuleName || announced.Transport != tc.transport || announced.Status != "listening" {
				t.Fatalf("unexpected ready announcement: %+v", announced)
			}

			if tc.transport == modulecontract.TransportUnix && runtime.GOOS != "windows" {
				info, statErr := os.Stat(sockPath)
				if statErr != nil {
					t.Fatalf("stat unix socket: %v", statErr)
				}
				if gotPerm := info.Mode().Perm(); gotPerm != 0o600 {
					t.Fatalf("unix socket mode = %04o, want 0600", gotPerm)
				}
			}

			rep := modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{
				ExpectedName:  ModuleName,
				Transport:     tc.transport,
				Endpoint:      announced.Endpoint,
				ModuleToken:   token,
				AllowedRights: DefaultRights(),
			})
			if !rep.TokenEnforced || rep.Manifest.Version != ModuleVersion || len(rep.Manifest.Rights) != 0 {
				t.Fatalf("unexpected contract suite report: %+v", rep)
			}

			cancel()
			select {
			case runErr := <-done:
				if runErr != nil {
					t.Fatalf("RunProcess returned error on shutdown: %v", runErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("RunProcess did not exit within 5s after context cancellation")
			}

			if tc.transport == modulecontract.TransportUnix {
				if _, statErr := os.Stat(sockPath); !os.IsNotExist(statErr) {
					t.Fatalf("expected unix socket %s removed on exit, stat err = %v", sockPath, statErr)
				}
			}
		})
	}
}

func TestRunProcessTokenFallbackAndEnvPrecedence(t *testing.T) {
	t.Run("flag token used when env is empty", func(t *testing.T) {
		t.Setenv(modulecontract.ModuleTokenEnvVar, "")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		out := &readyCapture{ready: make(chan []byte, 1)}
		done := make(chan error, 1)
		go func() {
			done <- RunProcess(ctx, []string{"--listen-tcp", "127.0.0.1:0", "--token", "flag-tok"}, out, io.Discard)
		}()

		announced := waitReady(t, out.ready)
		rep := modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{
			ExpectedName: ModuleName,
			Transport:    modulecontract.TransportHTTP,
			Endpoint:     announced.Endpoint,
			ModuleToken:  "flag-tok",
		})
		if !rep.TokenEnforced {
			t.Fatal("expected token from --token flag to be enforced")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	})

	t.Run("env token takes precedence over flag token", func(t *testing.T) {
		t.Setenv(modulecontract.ModuleTokenEnvVar, "env-tok")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		out := &readyCapture{ready: make(chan []byte, 1)}
		done := make(chan error, 1)
		go func() {
			done <- RunProcess(ctx, []string{"--listen-tcp", "127.0.0.1:0", "--token", "flag-tok"}, out, io.Discard)
		}()

		announced := waitReady(t, out.ready)
		if _, err := modulecontract.VerifyEndpoint(context.Background(), modulecontract.SuiteConfig{
			ExpectedName: ModuleName,
			Transport:    modulecontract.TransportHTTP,
			Endpoint:     announced.Endpoint,
			ModuleToken:  "flag-tok",
		}); err == nil {
			t.Fatal("expected --token to be ignored when env var is set")
		}
		rep := modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{
			ExpectedName: ModuleName,
			Transport:    modulecontract.TransportHTTP,
			Endpoint:     announced.Endpoint,
			ModuleToken:  "env-tok",
		})
		if !rep.TokenEnforced {
			t.Fatal("expected env token to be enforced")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	})
}

func TestRunProcessRejectsInvalidArgsAndConflicts(t *testing.T) {
	t.Parallel()
	testNonLoopback := "192.0.2" + ".1:0"
	anyAddr := "0.0.0" + ".0:0"

	cases := []struct {
		name    string
		args    []string
		version string
	}{
		{name: "unknown flag", args: []string{"--unknown-flag"}},
		{name: "missing listener", args: nil},
		{name: "both unix and tcp listeners", args: []string{"--listen-unix", "/tmp/a.sock", "--listen-tcp", "127.0.0.1:0"}},
		{name: "mismatched unix aliases", args: []string{"--listen-unix", "/tmp/a.sock", "--socket", "/tmp/b.sock"}},
		{name: "mismatched tcp aliases", args: []string{"--listen-tcp", "127.0.0.1:0", "--listen", "127.0.0.1:1"}},
		{name: "non-loopback listen-tcp", args: []string{"--listen-tcp", testNonLoopback}},
		{name: "non-loopback listen alias", args: []string{"--listen", anyAddr}},
		{name: "control char in version", args: []string{"--listen-tcp", "127.0.0.1:0"}, version: "0.1.0\nbad"},
		{name: "control char in version flag", args: []string{"--listen-tcp", "127.0.0.1:0", "--version", "0.1.0\nbad"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := RunProcessWithVersion(context.Background(), tc.args, tc.version, io.Discard, io.Discard); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
