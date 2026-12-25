package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type edgeRuntimeTestDeps struct {
	dataDir string
	store   *store.Store
	audit   *audit.Logger
	outbox  *events.Outbox
}

func newEdgeRuntimeTestDeps(t *testing.T) edgeRuntimeTestDeps {
	t.Helper()
	dir := t.TempDir()
	st, err := store.OpenDataDir(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return edgeRuntimeTestDeps{dataDir: dir, store: st, audit: aud, outbox: ob}
}

func TestModuleSubcommandDispatchesEdge(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf safeBuffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"module", "edge", "--listen", "127.0.0.1:0"}, &out, &errBuf) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), `"status":"listening"`) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), `"module":"edge"`) {
		cancel()
		t.Fatalf("module edge did not announce readiness: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("module edge subcommand returned %v", err)
	}
	var badOut, badErr bytes.Buffer
	if err := run(context.Background(), []string{"module", "edge", "--bogus-flag"}, &badOut, &badErr); err == nil {
		t.Fatal("expected flag error for invalid edge module flag")
	}
}

func TestEdgeEchoOnlyDefaultKeepsOffline(t *testing.T) {
	resetEdgeTestEnv(t)

	defDir := t.TempDir()
	lcDef := startLiveCore(t, []string{"--listen", "127.0.0.1:0", "--data-dir", defDir})
	defer lcDef.stop()

	setupTok, err := os.ReadFile(filepath.Join(defDir, auth.SetupTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	lcDef.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)), "username": "admin", "password": "StrongAdminPassword!2026",
	})
	if code, modBody := lcDef.call(http.MethodGet, "/api/v2/modules", nil); code != http.StatusOK ||
		strings.Contains(modBody, `"name":"edge"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules must stay echo-only: %d %s", code, modBody)
	}
	if code, stBody := lcDef.call(http.MethodGet, "/api/v2/edge/status", nil); code != http.StatusOK ||
		!strings.Contains(stBody, `"module_available":false`) || !strings.Contains(stBody, `"applier_available":false`) {
		t.Fatalf("default edge status = %d %s", code, stBody)
	}
	for _, path := range []string{"/api/v2/edge/adapters", "/api/v2/edge/routes", "/api/v2/edge/dns", "/api/v2/edge/certificates"} {
		if code, body := lcDef.call(http.MethodGet, path, nil); code != http.StatusOK || !strings.Contains(body, ":[]") {
			t.Fatalf("offline GET %s = %d %s, want 200 with []", path, code, body)
		}
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/edge/routes", map[string]any{
		"route_id": "rt-off", "project_id": "proj-1", "domain": "off.example.test",
		"upstream_service": "web", "upstream_port": 8080, "tls_mode": "internal_only",
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline POST route = %d %s, want 503", code, body)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/edge/dns", map[string]any{
		"record_id": "dns-off", "project_id": "proj-1", "zone": "example.test",
		"name": "off", "record_type": "A", "value": "192.0.2.10",
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline POST dns = %d %s, want 503", code, body)
	}
	if code, body := lcDef.call(http.MethodPost, "/api/v2/edge/certificates/evaluate", map[string]any{}); code != http.StatusServiceUnavailable {
		t.Fatalf("offline evaluate certs = %d %s, want 503", code, body)
	}
}

func TestEdgeCompiledBinaryEndToEndSmoke(t *testing.T) {
	resetEdgeTestEnv(t)

	const (
		traefikTok = "smoke-traefik-bearer-tok-1234"
		adguardPwd = "smoke-adguard-basic-pwd-5678"
		txtSecret  = "api_key=" + "smoke-inline-txt-val-99"
	)

	var (
		mu          sync.Mutex
		routeCalls  []string
		dnsCalls    []string
		sawAuthHdrs []string
	)
	fakeRT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/applier-available":
			_, _ = w.Write([]byte(`{"available":true}`))
		case "/routes/apply":
			var req struct {
				NodeID string                  `json:"node_id"`
				Route  edgesvc.NormalizedRoute `json:"route"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			routeCalls = append(routeCalls, req.NodeID+":"+req.Route.RouteID)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/dns/apply":
			var req struct {
				Record edgesvc.NormalizedDNSRecord `json:"record"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			dnsCalls = append(dnsCalls, req.Record.RecordID)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer fakeRT.Close()

	fakeTraefik := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawAuthHdrs = append(sawAuthHdrs, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/api/overview" || r.Header.Get("Authorization") != "Bearer "+traefikTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"routers":{"total":4},"services":{"total":3}}`))
	}))
	defer fakeTraefik.Close()

	fakeAdGuard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if r.URL.Path != "/control/status" || !ok || u != "adm" || p != adguardPwd {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"protection_enabled":true,"running":true}`))
	}))
	defer fakeAdGuard.Close()

	binName := "synapse"
	if runtime.GOOS == "windows" {
		binName = "synapse.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 go build failed: %v\n%s", err, string(out))
	}

	dataDir := t.TempDir()
	procCtx, procCancel := context.WithCancel(context.Background())
	defer procCancel()
	var binOut, binErr safeBuffer
	cmd := exec.CommandContext(procCtx, binPath, "--listen", "127.0.0.1:0", "--data-dir", dataDir, "--modules", "echo,health,alerts,edge")
	cmd.Env = append(os.Environ(),
		EdgeFakeRuntimeURLEnvVar+"="+fakeRT.URL,
		EdgeAllowLoopbackHTTPEnvVar+"=1",
	)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &binOut, &binErr, 2*time.Second
	if err := cmd.Start(); err != nil {
		t.Fatalf("start built synapse binary: %v", err)
	}
	cmdDone := false
	defer func() {
		if !cmdDone {
			procCancel()
			_ = cmd.Wait()
		}
	}()

	addrRx := regexp.MustCompile(`listening on http://(127\.0\.0\.1:\d+)`)
	var baseURL string
	for i := 0; i < 400; i++ {
		if m := addrRx.FindStringSubmatch(binErr.String()); len(m) == 2 {
			baseURL = "http://" + m[1]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if baseURL == "" {
		t.Fatalf("built synapse binary did not start in time; stderr=%s", binErr.String())
	}

	callAPI := setupBinaryAdminClient(t, dataDir, baseURL)
	var httpBodies []string
	callTracked := func(method, path string, payload any) (int, string) {
		c, b := callAPI(method, path, payload)
		httpBodies = append(httpBodies, b)
		return c, b
	}

	ready := false
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if code, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil); code == http.StatusOK &&
			strings.Contains(modBody, `"name":"edge"`) && strings.Contains(modBody, `"name":"alerts"`) &&
			strings.Contains(modBody, `"name":"health"`) && strings.Count(modBody, `"status":"healthy"`) == 4 {
			ready = true
			break
		}
	}
	if !ready {
		_, modBody := callAPI(http.MethodGet, "/api/v2/modules", nil)
		t.Fatalf("expected echo, health, alerts, and edge healthy, got %s", modBody)
	}

	// 1. Configure alerts rule watching edge.cert.renewed.
	if c, b := callTracked(http.MethodPost, "/api/v2/alerts/rules", map[string]any{
		"id": "edge-cert-rule", "name": "Edge Cert Renewed", "enabled": true,
		"event_types": []string{edgesvc.TopicEdgeCertRenewed},
	}); c != http.StatusCreated {
		t.Fatalf("create alert rule = %d %s", c, b)
	}

	// 2. Create & probe Traefik and AdGuard adapters; verify summary & zero secret/URL leaks.
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/adapters", map[string]any{
		"id": "tr-1", "name": "Traefik", "kind": "traefik", "base_url": fakeTraefik.URL,
		"auth_scheme": "bearer", "auth_token": traefikTok, "enabled": true,
	}); c != http.StatusCreated {
		t.Fatalf("create traefik adapter = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/adapters/tr-1/probe", map[string]any{}); c != http.StatusOK ||
		!strings.Contains(b, `"last_reachable":true`) || !strings.Contains(b, `"router_count":4`) || !strings.Contains(b, `"service_count":3`) {
		t.Fatalf("probe traefik = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/adapters", map[string]any{
		"id": "ag-1", "name": "AdGuard", "kind": "adguard", "base_url": fakeAdGuard.URL,
		"auth_scheme": "basic", "auth_user": "adm", "auth_password": adguardPwd, "enabled": true,
	}); c != http.StatusCreated {
		t.Fatalf("create adguard adapter = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/adapters/ag-1/probe", map[string]any{}); c != http.StatusOK ||
		!strings.Contains(b, `"last_reachable":true`) || !strings.Contains(b, `"protection_enabled":true`) || !strings.Contains(b, `"dns_running":true`) {
		t.Fatalf("probe adguard = %d %s", c, b)
	}

	// 3. TIER_3 auto_tls route: 409 without approval_id (0 applier calls) -> 200 applied with approval_id + checkpoint.
	routeBody := map[string]any{
		"route_id": "rt-edge-tls", "project_id": "proj-1", "node_id": "local-node",
		"domain": "edge.example.test", "path_prefix": "/", "upstream_service": "web",
		"upstream_port": 8080, "tls_mode": "auto_tls",
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/routes", routeBody); c != http.StatusConflict {
		t.Fatalf("auto_tls route without approval = %d %s, want 409", c, b)
	}
	mu.Lock()
	if len(routeCalls) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 route applier calls on 409, got %v", routeCalls)
	}
	mu.Unlock()

	routeBody["approval_id"] = "apr-edge-1"
	c, b := callTracked(http.MethodPost, "/api/v2/edge/routes", routeBody)
	var rtOut struct {
		Route struct {
			CurrentStatus string `json:"current_status"`
			CheckpointID  string `json:"checkpoint_id"`
		} `json:"route"`
	}
	if c != http.StatusOK || json.Unmarshal([]byte(b), &rtOut) != nil || rtOut.Route.CurrentStatus != "applied" || rtOut.Route.CheckpointID == "" {
		t.Fatalf("auto_tls route apply = %d %s", c, b)
	}
	mu.Lock()
	if len(routeCalls) != 1 || routeCalls[0] != "local-node:rt-edge-tls" {
		mu.Unlock()
		t.Fatalf("expected 1 route apply call, got %v", routeCalls)
	}
	mu.Unlock()

	// 4. DNS A record apply (200 applied) + inline-secret TXT rejection (422, zero echo).
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/dns", map[string]any{
		"record_id": "dns-a-1", "project_id": "proj-1", "zone": "example.test",
		"name": "edge", "record_type": "A", "value": "192.0.2.10", "ttl_seconds": 300,
	}); c != http.StatusOK || !strings.Contains(b, `"current_status":"applied"`) {
		t.Fatalf("dns A apply = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/dns", map[string]any{
		"record_id": "dns-txt-bad", "project_id": "proj-1", "zone": "example.test",
		"name": "edge", "record_type": "TXT", "value": txtSecret, "ttl_seconds": 300,
	}); c != http.StatusUnprocessableEntity || strings.Contains(b, "smoke-inline-txt-val-99") {
		t.Fatalf("inline secret TXT = %d %s, want 422 without echo", c, b)
	}

	// 5. Upsert & renew TLS certificate -> alerts incident opened on edge.cert.renewed.
	expSoon := time.Now().UTC().Add(10 * 24 * time.Hour).Format(time.RFC3339)
	expNext := time.Now().UTC().Add(90 * 24 * time.Hour).Format(time.RFC3339)
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/certificates", map[string]any{
		"id": "cert-edge-1", "project_id": "proj-1", "domain": "edge.example.test",
		"not_after": expSoon, "auto_renew": true,
	}); c != http.StatusOK {
		t.Fatalf("upsert cert = %d %s", c, b)
	}
	if c, b := callTracked(http.MethodPost, "/api/v2/edge/certificates/cert-edge-1/renew", map[string]any{
		"not_after": expNext,
	}); c != http.StatusOK || !strings.Contains(b, `"state":"healthy"`) {
		t.Fatalf("renew cert = %d %s", c, b)
	}
	incFound := false
	for incDeadline := time.Now().Add(6 * time.Second); time.Now().Before(incDeadline); time.Sleep(40 * time.Millisecond) {
		if c, b := callAPI(http.MethodGet, "/api/v2/alerts/incidents", nil); c == http.StatusOK && strings.Contains(b, edgesvc.TopicEdgeCertRenewed) {
			incFound = true
			break
		}
	}
	if !incFound {
		t.Fatalf("expected alerts incident for %s", edgesvc.TopicEdgeCertRenewed)
	}

	// 6. Clean SIGINT shutdown (< 5s), --verify-audit valid:true, zero leaks.
	cmdDone = true
	if runtime.GOOS == "windows" {
		procCancel()
		_ = cmd.Wait()
	} else {
		_ = cmd.Process.Signal(os.Interrupt)
		waitDone := make(chan error, 1)
		go func() { waitDone <- cmd.Wait() }()
		select {
		case err := <-waitDone:
			if err != nil {
				t.Fatalf("built binary clean shutdown failed: %v (stderr=%s)", err, binErr.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("built binary did not exit within 5s after SIGINT")
		}
	}
	verOut, err := exec.Command(binPath, "--verify-audit", "--data-dir", dataDir).CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), `"valid":true`) {
		t.Fatalf("--verify-audit failed: err=%v out=%s", err, string(verOut))
	}

	forbidden := []string{traefikTok, adguardPwd, fakeTraefik.URL, fakeAdGuard.URL, "smoke-inline-txt-val-99"}
	for _, hb := range httpBodies {
		for _, s := range forbidden {
			if strings.Contains(hb, s) {
				t.Fatalf("HTTP response leaked secret or adapter URL (%q)", s)
			}
		}
	}
	for _, s := range forbidden {
		if strings.Contains(string(verOut), s) {
			t.Fatalf("--verify-audit leaked secret or adapter URL (%q)", s)
		}
	}
	for _, fname := range []string{"synapse.db", "synapse.db-wal"} {
		raw, rerr := os.ReadFile(filepath.Join(dataDir, fname))
		if rerr != nil {
			continue
		}
		for _, s := range forbidden {
			if bytes.Contains(raw, []byte(s)) {
				t.Fatalf("%s leaked secret or adapter URL (%q)", fname, s)
			}
		}
	}
}
