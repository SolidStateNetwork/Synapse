package status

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

const testToken = "tok-status-unix-secret"

func TestStatusPassesModuleV1ContractSuiteUnixAndHTTP(t *testing.T) {
	// 1. Run full module.v1 contract verification over a local 0600 Unix domain socket.
	shortDir, err := os.MkdirTemp("", "syn-sts-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(shortDir)
	sockPath := filepath.Join(shortDir, "status.sock")
	if len(sockPath) > 92 {
		t.Fatalf("socket path too long: %d", len(sockPath))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Setenv(modulecontract.ModuleTokenEnvVar, testToken)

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
		ModuleToken:   testToken,
		AllowedRights: DefaultRights(),
	})
	if !rep.TokenEnforced || rep.Health.HasVaultSubkey || rep.EventAckFirst.TotalUnique != 1 || !rep.EventAckDuplicate.Deduplicated {
		t.Fatalf("unexpected suite report: %+v", rep)
	}
	if len(rep.Manifest.UIEntries) != 1 || rep.Manifest.UIEntries[0].Route != "/modules/status" ||
		rep.Manifest.UIEntries[0].Category != "operations" {
		t.Fatalf("unexpected ui entries: %+v", rep.Manifest.UIEntries)
	}

	// Verify /v1/snapshot RPC over the Unix socket client.
	client, baseURL, err := modulecontract.NewHTTPClient(modulecontract.TransportUnix, sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/snapshot", strings.NewReader(`{"page":{"slug":"public","title":"Public"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, testToken)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/snapshot failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /v1/snapshot, got %d", resp.StatusCode)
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

	repHTTP := modulecontract.RunTestSuite(t, modulecontract.SuiteConfig{
		ExpectedName:  ModuleName,
		Transport:     modulecontract.TransportHTTP,
		Endpoint:      boundEndpoint,
		ModuleToken:   testToken,
		AllowedRights: DefaultRights(),
	})
	if repHTTP.Manifest.Version != DefaultVersion {
		t.Fatalf("expected default version %q, got %q", DefaultVersion, repHTTP.Manifest.Version)
	}

	cancelHTTP()
	if runErr := <-doneHTTP; runErr != nil {
		t.Fatalf("RunProcess HTTP exited with error: %v", runErr)
	}
}

func postEvent(t *testing.T, h http.Handler, topic, key string, viaHeader bool) modulecontract.EventAckResponse {
	t.Helper()
	env := modulecontract.EventEnvelope{EventID: 7, TenantID: "default", Topic: topic, Payload: json.RawMessage(`{}`)}
	if !viaHeader {
		env.IdempotencyKey = key
	}
	raw, _ := json.Marshal(env)
	req := httptest.NewRequest(http.MethodPost, "/v1/events", bytes.NewReader(raw))
	if viaHeader {
		req.Header.Set(modulecontract.IdempotencyKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/events %s expected 200, got %d: %s", topic, rec.Code, rec.Body.String())
	}
	var ack modulecontract.EventAckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil {
		t.Fatal(err)
	}
	return ack
}

func TestStatusEventsCountRecognizedTopicsOnce(t *testing.T) {
	mod := New(Config{})
	h := mod.Handler()

	if ack := postEvent(t, h, TopicHealthCheckDown, "k-down", true); ack.Deduplicated || ack.TotalUnique != 1 {
		t.Fatalf("unexpected first ack: %+v", ack)
	}
	if ack := postEvent(t, h, TopicHealthCheckDown, "k-down", true); !ack.Deduplicated || ack.TotalUnique != 1 {
		t.Fatalf("expected deduplicated replay: %+v", ack)
	}
	if ack := postEvent(t, h, TopicHealthCheckRecovered, "k-rec", false); ack.Deduplicated || ack.IdempotencyKey != "k-rec" {
		t.Fatalf("unexpected body-key ack: %+v", ack)
	}
	if ack := postEvent(t, h, TopicHealthCheckRecovered, "k-rec", false); !ack.Deduplicated {
		t.Fatalf("expected deduplicated body-key replay: %+v", ack)
	}
	if ack := postEvent(t, h, "node.updated", "k-unknown", true); !ack.Acked || ack.Deduplicated || ack.TotalUnique != 3 {
		t.Fatalf("unknown topic must be acked: %+v", ack)
	}
	if got := mod.RecognizedHealthEvents(); got != 2 {
		t.Fatalf("expected 2 recognized health events, got %d", got)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var health modulecontract.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil || health.AckedEvents != 3 || health.Status != "ok" {
		t.Fatalf("unexpected healthz: %+v err=%v", health, err)
	}
}

func TestStatusEventsConcurrentReplayCountsOnce(t *testing.T) {
	mod := New(Config{})
	h := mod.Handler()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/events", strings.NewReader(`{"topic":"health.check.down"}`))
			req.Header.Set(modulecontract.IdempotencyKeyHeader, "same-key")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent POST /v1/events expected 200, got %d", rec.Code)
			}
		}()
	}
	wg.Wait()
	if got := mod.RecognizedHealthEvents(); got != 1 {
		t.Fatalf("expected exactly 1 recognized event under concurrent replay, got %d", got)
	}
}

func TestStatusNegativeHandlerPathsAndFlagErrors(t *testing.T) {
	h := New(Config{}).Handler()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/manifest"},
		{http.MethodPost, "/healthz"},
		{http.MethodGet, "/v1/events"},
		{http.MethodGet, "/v1/snapshot"},
		{http.MethodPut, "/v1/snapshot"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s expected 405, got %d", tc.method, tc.path, rec.Code)
		}
		assertErrorEnvelope(t, rec)
	}

	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/events", "{invalid"},
		{"/v1/events", `{"topic":"","idempotency_key":""}`},
		{"/v1/events", `{"topic":"health.check.down","idempotency_key":""}`},
		{"/v1/events", `{"topic":"","idempotency_key":"k"}`},
		{"/v1/snapshot", "{invalid"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s (%s) expected 400, got %d", tc.path, tc.body, rec.Code)
		}
		assertErrorEnvelope(t, rec)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /manifest without configured token expected 200, got %d", rec.Code)
	}

	var out, errBuf bytes.Buffer
	if err := RunProcess(context.Background(), []string{"--unknown-flag"}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error for unknown flag")
	}
	if err := RunProcess(context.Background(), []string{}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error when neither --socket nor --listen is provided")
	}
}

func TestStatusRequiresModuleToken(t *testing.T) {
	h := New(Config{ModuleToken: testToken}).Handler()
	for _, path := range []string{"/manifest", "/healthz", "/v1/events", "/v1/snapshot"} {
		method := http.MethodGet
		if strings.HasPrefix(path, "/v1/") {
			method = http.MethodPost
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token expected 401, got %d", method, path, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/manifest", nil)
	req.Header.Set(modulecontract.ModuleTokenHeader, testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /manifest with token expected 200, got %d", rec.Code)
	}
}

func assertErrorEnvelope(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("error body is not JSON: %v", err)
	}
	if ok, _ := env["ok"].(bool); ok {
		t.Fatalf("expected ok=false, got %v", env)
	}
	if msg, _ := env["error"].(string); msg == "" {
		t.Fatalf("expected non-empty error, got %v", env)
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
