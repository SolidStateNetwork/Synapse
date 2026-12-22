package deploy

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

func TestRunProcessContractSuiteUnixAndHTTP(t *testing.T) {
	const token = "deploy-contract-suite-token"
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
			dir, err := os.MkdirTemp("", "syn-deploy-")
			if err != nil {
				t.Fatalf("MkdirTemp: %v", err)
			}
			defer os.RemoveAll(dir)

			sockPath := filepath.Join(dir, "deploy.sock")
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

			var announced struct {
				Module    string `json:"module"`
				Transport string `json:"transport"`
				Endpoint  string `json:"endpoint"`
				Status    string `json:"status"`
			}
			select {
			case raw := <-out.ready:
				if err := json.Unmarshal(raw, &announced); err != nil {
					t.Fatalf("unmarshal ready line: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for RunProcess ready announcement")
			}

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

func TestRunProcessRejectsInvalidArgsAndVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		args    []string
		version string
	}{
		{name: "unknown flag", args: []string{"--unknown-flag"}},
		{name: "missing socket and listen", args: nil},
		{name: "non-loopback listen-tcp rejected", args: []string{"--listen-tcp", "192.0.2.1:0"}},
		{name: "non-loopback listen alias rejected", args: []string{"--listen", "0.0.0.0:0"}},
		{name: "control char in version rejected", args: []string{"--listen-tcp", "127.0.0.1:0"}, version: "0.1.0\nbad"},
		{name: "version flag with control char rejected", args: []string{"--listen-tcp", "127.0.0.1:0", "--version", "0.1.0\nbad"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := RunProcessWithVersion(context.Background(), tc.args, tc.version, io.Discard, io.Discard); err == nil {
				t.Fatal("expected RunProcessWithVersion error, got nil")
			}
		})
	}
}
