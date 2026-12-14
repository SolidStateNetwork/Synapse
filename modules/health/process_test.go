package health

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

type readyWriter struct {
	once  sync.Once
	ready chan []byte
}

func (w *readyWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { w.ready <- bytes.Clone(p) })
	return len(p), nil
}

func TestRunProcessContractTransports(t *testing.T) {
	t.Setenv(modulecontract.ModuleTokenEnvVar, "health-contract-token")
	for _, transport := range []string{modulecontract.TransportUnix, modulecontract.TransportHTTP} {
		t.Run(transport, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "syn-health-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			args := []string{"--socket", filepath.Join(dir, "h.sock")}
			if transport == modulecontract.TransportHTTP {
				args = []string{"--listen", "127.0.0.1:0"}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			out := &readyWriter{ready: make(chan []byte, 1)}
			done := make(chan error, 1)
			go func() { done <- RunProcess(ctx, args, "", out, io.Discard) }()
			defer func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("process failed to stop")
				}
			}()
			var info struct {
				Endpoint string `json:"endpoint"`
				Module   string `json:"module"`
			}
			select {
			case raw := <-out.ready:
				if err := json.Unmarshal(raw, &info); err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no ready announcement")
			}
			if info.Module != ModuleName {
				t.Fatalf("wrong module: %+v", info)
			}
			rep := modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{ExpectedName: ModuleName, Transport: transport, Endpoint: info.Endpoint, ModuleToken: "health-contract-token", AllowedRights: DefaultRights()})
			if !rep.TokenEnforced || rep.Manifest.Rights == nil || rep.Manifest.Version != DefaultVersion {
				t.Fatalf("contract: %+v", rep)
			}
			client, base, err := modulecontract.NewHTTPClient(transport, info.Endpoint, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest("POST", base+"/v1/probe", bytes.NewBufferString(`{"targets":[]}`))
			req.Header.Set(modulecontract.ModuleTokenHeader, "health-contract-token")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != 200 || string(bytes.TrimSpace(raw)) != `{"ok":true,"results":[]}` {
				t.Fatalf("%d %s %v", resp.StatusCode, raw, err)
			}
		})
	}
}

func TestRunProcessInvalidArguments(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"unknown", []string{"--unknown"}}, {"missing", nil}, {"external", []string{"--listen", "192.0.2.1:0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := RunProcess(context.Background(), tc.args, "", io.Discard, io.Discard); err == nil {
				t.Fatal("expected failure")
			}
		})
	}
}
