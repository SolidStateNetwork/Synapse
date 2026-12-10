package echo

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestEchoPassesModuleV1ContractSuiteUnixAndHTTP(t *testing.T) {
	// 1. Run full module.v1 contract verification over a local 0600 Unix domain socket.
	shortDir, err := os.MkdirTemp("", "syn-echo-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(shortDir)
	sockPath := filepath.Join(shortDir, "echo.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Setenv(modulecontract.ModuleTokenEnvVar, "tok-echo-unix-secret")
	t.Setenv(modulecontract.ModuleVaultSubkeyEnvVar, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	var stdout, stderr syncBuffer
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunProcess(ctx, []string{"--socket", sockPath}, "v2.5.1", &stdout, &stderr)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(sockPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	rep := modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{
		ExpectedName:  ModuleName,
		Transport:     modulecontract.TransportUnix,
		Endpoint:      sockPath,
		ModuleToken:   "tok-echo-unix-secret",
		AllowedRights: DefaultRights(),
	})
	if !rep.Health.HasVaultSubkey || !rep.TokenEnforced {
		t.Fatalf("expected HasVaultSubkey=true and TokenEnforced=true, got %+v", rep)
	}

	// Verify /v1/echo RPC over the Unix socket client.
	client, baseURL, err := modulecontract.NewHTTPClient(modulecontract.TransportUnix, sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/echo", strings.NewReader(`{"hello":"synapse"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, "tok-echo-unix-secret")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/echo failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /v1/echo, got %d", resp.StatusCode)
	}

	cancel()
	if runErr := <-doneCh; runErr != nil {
		t.Fatalf("RunProcess unix exited with error: %v", runErr)
	}

	// 2. Run full module.v1 contract verification over 127.0.0.1 loopback HTTP fallback.
	ctxHTTP, cancelHTTP := context.WithCancel(context.Background())
	defer cancelHTTP()
	var outHTTP syncBuffer
	doneHTTP := make(chan error, 1)
	go func() {
		doneHTTP <- RunProcess(ctxHTTP, []string{"--listen", "127.0.0.1:0"}, "", &outHTTP, &stderr)
	}()

	var boundEndpoint string
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if line := strings.TrimSpace(outHTTP.String()); line != "" {
			var info map[string]string
			if json.Unmarshal([]byte(line), &info) == nil && info["endpoint"] != "" {
				boundEndpoint = info["endpoint"]
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if boundEndpoint == "" {
		t.Fatal("timed out waiting for loopback HTTP endpoint announcement")
	}

	modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{
		ExpectedName:  ModuleName,
		Transport:     modulecontract.TransportHTTP,
		Endpoint:      boundEndpoint,
		ModuleToken:   "tok-echo-unix-secret",
		AllowedRights: DefaultRights(),
	})

	cancelHTTP()
	if runErr := <-doneHTTP; runErr != nil {
		t.Fatalf("RunProcess HTTP exited with error: %v", runErr)
	}
}

func TestEchoNegativeHandlerPathsAndFlagErrors(t *testing.T) {
	mod := New(Config{})
	h := mod.Handler()

	// Wrong HTTP methods -> 405
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/manifest"},
		{http.MethodPost, "/healthz"},
		{http.MethodGet, "/v1/events"},
		{http.MethodGet, "/v1/echo"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s expected 405, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Malformed JSON and missing idempotency key / topic on /v1/events and /v1/echo -> 400
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/events", "{invalid"},
		{"/v1/events", `{"topic":"","idempotency_key":""}`},
		{"/v1/echo", "{invalid"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s (%s) expected 400, got %d", tc.path, tc.body, rec.Code)
		}
	}

	// Event envelope supplying idempotency_key in JSON body without header succeeds
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/events", strings.NewReader(`{"event_id":9,"topic":"body.key","idempotency_key":"ik-body-1","payload":{}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for body idempotency_key, got %d", rec.Code)
	}

	// Invalid CLI flags and missing bind addresses return clean errors
	var out, errBuf bytes.Buffer
	if err := RunProcess(context.Background(), []string{"--unknown-flag"}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error for unknown flag")
	}
	if err := RunProcess(context.Background(), []string{}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error when neither --socket nor --listen is provided")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
