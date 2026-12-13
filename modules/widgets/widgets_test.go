package widgets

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

const testToken = "tok-widgets-unix-secret"

func TestWidgetsPassesModuleV1ContractSuiteUnixAndHTTP(t *testing.T) {
	// 1. Run full module.v1 contract verification over a local 0600 Unix domain socket.
	shortDir, err := os.MkdirTemp("", "syn-wid-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(shortDir)
	sockPath := filepath.Join(shortDir, "widgets.sock")
	if len(sockPath) > 92 {
		t.Fatalf("socket path too long for AF_UNIX: %d", len(sockPath))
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
	if !rep.TokenEnforced || rep.Health.Status != "ok" {
		t.Fatalf("expected TokenEnforced=true and status ok, got %+v", rep)
	}
	if rep.Manifest.Rights == nil || len(rep.Manifest.Rights) != 0 {
		t.Fatalf("expected empty non-nil rights, got %#v", rep.Manifest.Rights)
	}

	// Verify the raw manifest serializes rights as [] (never null) and /v1/probe works over the socket.
	client, baseURL, err := modulecontract.NewHTTPClient(modulecontract.TransportUnix, sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	raw := doRaw(t, client, http.MethodGet, baseURL+"/manifest", "")
	if !strings.Contains(raw, `"rights":[]`) || strings.Contains(raw, `"rights":null`) {
		t.Fatalf("manifest rights must serialize as [], got %s", raw)
	}
	if !strings.Contains(raw, `"category":"operations"`) || !strings.Contains(raw, `"route":"/modules/widgets"`) {
		t.Fatalf("unexpected manifest ui_entries: %s", raw)
	}
	probeRaw := doRaw(t, client, http.MethodPost, baseURL+"/v1/probe", `{"targets":[]}`)
	if strings.TrimSpace(probeRaw) != `{"ok":true,"results":[]}` {
		t.Fatalf("unexpected empty probe response: %s", probeRaw)
	}
	if !strings.Contains(stdout.String(), `"module":"widgets"`) {
		t.Fatalf("missing ready line, got %q", stdout.String())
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

func TestDefaultRightsSerializeAsEmptyArray(t *testing.T) {
	raw, err := json.Marshal(New(Config{}).Manifest())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"rights":[]`) {
		t.Fatalf("expected rights [], got %s", raw)
	}
}

func TestWidgetsMethodTokenAndFlagErrors(t *testing.T) {
	h := New(Config{}).Handler()
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/manifest"},
		{http.MethodPost, "/healthz"},
		{http.MethodGet, "/v1/probe"},
		{http.MethodPut, "/v1/probe"},
		{http.MethodDelete, "/healthz"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s expected 405, got %d", tc.method, tc.path, rec.Code)
		}
		assertErrorEnvelope(t, rec)
	}

	guarded := New(Config{ModuleToken: "tok-widgets"}).Handler()
	for _, path := range []string{"/manifest", "/healthz", "/v1/probe"} {
		rec := httptest.NewRecorder()
		guarded.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without token expected 401, got %d", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/probe", strings.NewReader(`{"targets":[]}`))
	req.Header.Set(modulecontract.ModuleTokenHeader, "tok-widgets")
	guarded.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/probe with token expected 200, got %d", rec.Code)
	}

	var out, errBuf bytes.Buffer
	if err := RunProcess(context.Background(), []string{"--unknown-flag"}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error for unknown flag")
	}
	if err := RunProcess(context.Background(), []string{}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error when neither --socket nor --listen is provided")
	}
	if err := RunProcess(context.Background(), []string{"--listen", "192.0.2.10:0"}, "v2.5.1", &out, &errBuf); err == nil {
		t.Fatal("expected error for non-loopback --listen")
	}
}

func TestProbeRequestValidationRejectsMalformedBatches(t *testing.T) {
	h := New(Config{}).Handler()
	longID := strings.Repeat("a", MaxTargetIDLength+1)
	var many []string
	for i := 0; i <= MaxTargets; i++ {
		many = append(many, `{"id":"t`+itoa(i)+`","kind":"http","url":"http://127.0.0.1:1/"}`)
	}
	cases := map[string]string{
		"invalid json":         `{invalid`,
		"unknown top field":    `{"targets":[],"extra":1}`,
		"unknown target field": `{"targets":[{"id":"a","kind":"http","url":"http://127.0.0.1/","headers":{}}]}`,
		"trailing data":        `{"targets":[]} {"targets":[]}`,
		"batch of 51":          `{"targets":[` + strings.Join(many, ",") + `]}`,
		"empty id":             `{"targets":[{"id":"","kind":"http","url":"http://127.0.0.1/"}]}`,
		"too long id":          `{"targets":[{"id":"` + longID + `","kind":"http","url":"http://127.0.0.1/"}]}`,
		"duplicate id":         `{"targets":[{"id":"a","kind":"http","url":"http://127.0.0.1/"},{"id":"a","kind":"api","url":"http://127.0.0.1/"}]}`,
		"bad kind":             `{"targets":[{"id":"a","kind":"tcp","url":"http://127.0.0.1/"}]}`,
		"empty kind":           `{"targets":[{"id":"a","url":"http://127.0.0.1/"}]}`,
		"status too low":       `{"targets":[{"id":"a","kind":"http","url":"http://127.0.0.1/","expected_status":99}]}`,
		"status too high":      `{"targets":[{"id":"a","kind":"http","url":"http://127.0.0.1/","expected_status":600}]}`,
		"targets wrong type":   `{"targets":{}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/probe", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d (%s)", rec.Code, rec.Body.String())
			}
			assertErrorEnvelope(t, rec)
		})
	}
}

func TestProbeRequestBodyLimit(t *testing.T) {
	h := New(Config{}).Handler()
	body := `{"targets":[{"id":"` + strings.Repeat("a", maxRequestBody) + `"}]}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/probe", strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >1 MiB body, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "request body too large") {
		t.Fatalf("expected body-limit error, got %s", rec.Body.String())
	}
}

func TestProbeEmptyAndNullTargetsReturnEmptyResults(t *testing.T) {
	h := New(Config{}).Handler()
	for _, body := range []string{`{"targets":[]}`, `{"targets":null}`, `{}`} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/probe", strings.NewReader(body)))
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true,"results":[]}` {
			t.Fatalf("body %s: expected 200 with empty results, got %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

func assertErrorEnvelope(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("error body is not JSON: %v", err)
	}
	if ok, _ := env["ok"].(bool); ok || env["error"] == "" || env["error"] == nil {
		t.Fatalf("expected {ok:false,error:...}, got %s", rec.Body.String())
	}
}

func doRaw(t *testing.T, client *http.Client, method, fullURL, body string) string {
	t.Helper()
	req, err := http.NewRequest(method, fullURL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(modulecontract.ModuleTokenHeader, testToken)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, fullURL, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s expected 200, got %d", method, fullURL, resp.StatusCode)
	}
	return buf.String()
}

func itoa(i int) string {
	raw, _ := json.Marshal(i)
	return string(raw)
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
