package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestParseEnabledModules(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{"none", nil},
		{"echo", []string{"echo"}},
		{" Echo , WIDGETS,status ,, none", []string{"echo", "widgets", "status"}},
	} {
		got := parseEnabledModules(tc.raw)
		if len(got) != len(tc.want) {
			t.Fatalf("parseEnabledModules(%q) = %v, want %v", tc.raw, got, tc.want)
		}
		for _, w := range tc.want {
			if !got[w] {
				t.Fatalf("parseEnabledModules(%q) missing %q", tc.raw, w)
			}
		}
	}
}

func TestModuleSubcommandDispatchesWidgetsAndStatus(t *testing.T) {
	for _, name := range []string{"widgets", "status"} {
		ctx, cancel := context.WithCancel(context.Background())
		var out, errBuf safeBuffer
		done := make(chan error, 1)
		go func() {
			done <- run(ctx, []string{"module", name, "--listen", "127.0.0.1:0"}, &out, &errBuf)
		}()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(out.String(), `"module":"`+name+`"`) {
			cancel()
			t.Fatalf("module %s did not announce readiness: %q", name, out.String())
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("module %s subcommand returned %v", name, err)
		}
	}
	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"module", "widgets", "--bogus"}, &out, &errBuf); err == nil {
		t.Fatal("expected flag error for widgets subcommand")
	}
}

type liveCore struct {
	t       *testing.T
	baseURL string
	cookie  *http.Cookie
	csrf    string
	cancel  context.CancelFunc
	done    chan error
}

func startLiveCore(t *testing.T, args []string) *liveCore {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var stdout, stderr safeBuffer
	lc := &liveCore{t: t, cancel: cancel, done: make(chan error, 1)}
	go func() { lc.done <- run(ctx, args, &stdout, &stderr) }()
	addrRx := regexp.MustCompile(`listening on http://(127\.0\.0\.1:\d+)`)
	for i := 0; i < 600; i++ {
		if m := addrRx.FindStringSubmatch(stderr.String()); len(m) == 2 {
			lc.baseURL = "http://" + m[1]
			return lc
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	<-lc.done
	t.Fatalf("core did not start; stderr=%s", stderr.String())
	return nil
}

func (lc *liveCore) stop() {
	lc.cancel()
	if err := <-lc.done; err != nil {
		lc.t.Fatalf("core shutdown error: %v", err)
	}
}

func (lc *liveCore) authenticate(path string, payload map[string]string) {
	lc.t.Helper()
	raw, _ := json.Marshal(payload)
	resp, err := http.Post(lc.baseURL+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		lc.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			lc.cookie = c
		}
	}
	if resp.StatusCode != http.StatusOK || lc.cookie == nil || body.CSRFToken == "" {
		lc.t.Fatalf("auth via %s failed: %d", path, resp.StatusCode)
	}
	lc.csrf = body.CSRFToken
}

func (lc *liveCore) call(method, path string, payload any) (int, string) {
	lc.t.Helper()
	var reader io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, lc.baseURL+path, reader)
	req.AddCookie(lc.cookie)
	if method != http.MethodGet {
		req.Header.Set(auth.CSRFHeaderName, lc.csrf)
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		lc.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

// TestShadowModulesAreOptInAndServeLiveAPIs boots the real binary wiring twice on one data dir: first with
// --modules echo,widgets,status (live probes + sanitized snapshot), then with the default (echo only), where
// reads keep working and probe/refresh/snapshot answer 503.
func TestShadowModulesAreOptInAndServeLiveAPIs(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "")
	t.Setenv(ListenAddrEnvVar, "")
	t.Setenv(EnabledModulesEnvVar, "")
	dataDir := t.TempDir()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	lc := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,widgets,status"})
	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	lc.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)), "username": "admin", "password": "StrongAdminPassword!2026",
	})

	code, body := lc.call(http.MethodGet, "/api/v2/modules", nil)
	for _, name := range []string{"echo", "widgets", "status"} {
		if code != http.StatusOK || !strings.Contains(body, `"name":"`+name+`"`) {
			t.Fatalf("expected module %s registered: %d %s", name, code, body)
		}
	}
	if strings.Count(body, `"status":"healthy"`) != 3 {
		t.Fatalf("expected 3 healthy modules: %s", body)
	}

	tile := map[string]any{"id": "local-target", "title": "Local Target", "url": target.URL + "/",
		"status_check": map[string]any{"kind": "http", "timeout_ms": 1000}}
	if code, body := lc.call(http.MethodPost, "/api/v2/widgets", tile); code != http.StatusCreated {
		t.Fatalf("create widget: %d %s", code, body)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/widgets/refresh", nil); code != http.StatusOK || !strings.Contains(body, `"state":"online"`) {
		t.Fatalf("live refresh expected online: %d %s", code, body)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/status/pages", map[string]any{"slug": "main", "title": "Main"}); code != http.StatusCreated {
		t.Fatalf("create page: %d %s", code, body)
	}
	if code, body := lc.call(http.MethodPost, "/api/v2/status/pages/main/components",
		map[string]any{"name": "Local Target", "source_kind": "widget", "source_ref": "local-target"}); code != http.StatusCreated {
		t.Fatalf("create component: %d %s", code, body)
	}
	code, body = lc.call(http.MethodGet, "/api/v2/status/pages/main/snapshot", nil)
	if code != http.StatusOK || !strings.Contains(body, `"overall":"operational"`) || !strings.Contains(body, `"mode":"shadow"`) ||
		strings.Contains(body, "127.0.0.1") || strings.Contains(body, "local-target") {
		t.Fatalf("live snapshot unexpected or leaking: %d %s", code, body)
	}
	lc.stop()

	// Default start: only echo is registered; reads work, module-backed actions answer 503.
	lc2 := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", dataDir})
	defer lc2.stop()
	lc2.authenticate("/api/v2/auth/login", map[string]string{"username": "admin", "password": "StrongAdminPassword!2026"})
	code, body = lc2.call(http.MethodGet, "/api/v2/modules", nil)
	if code != http.StatusOK || strings.Contains(body, `"name":"widgets"`) || strings.Contains(body, `"name":"status"`) || !strings.Contains(body, `"name":"echo"`) {
		t.Fatalf("default start must only register echo: %d %s", code, body)
	}
	if code, body := lc2.call(http.MethodGet, "/api/v2/widgets", nil); code != http.StatusOK || !strings.Contains(body, "module_unavailable") {
		t.Fatalf("widgets list without module expected 200 + module_unavailable: %d %s", code, body)
	}
	if code, body := lc2.call(http.MethodGet, "/api/v2/status/pages/main", nil); code != http.StatusOK || !strings.Contains(body, `"module_available":false`) {
		t.Fatalf("status page read without module expected 200: %d %s", code, body)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/widgets/refresh"},
		{http.MethodGet, "/api/v2/status/pages/main/snapshot"},
	} {
		if code, body := lc2.call(tc.method, tc.path, nil); code != http.StatusServiceUnavailable || !strings.Contains(body, "module not running") {
			t.Fatalf("%s %s without module expected 503: %d %s", tc.method, tc.path, code, body)
		}
	}
}
