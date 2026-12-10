package api

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/ui"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
)

const apiTestChildEnv = "SYNAPSE_API_TEST_ECHO_CHILD"

func TestHelperAPIEchoChild(t *testing.T) {
	if os.Getenv(apiTestChildEnv) != "1" {
		return
	}
	var modArgs []string
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			modArgs = os.Args[i+1:]
			break
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := echo.RunProcess(ctx, modArgs, "v2.5.1", io.Discard, io.Discard); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func newP2bAPITestHarness(t *testing.T) (*apiTestHarness, *modules.Supervisor, *jobs.Queue) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	v, err := vault.New("api-p2b-test-master-key-minimum-32-chars!!", st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	authSvc, err := auth.NewService(ctx, st, v, aud, auth.Config{
		DataDir: dataDir,
		Argon2:  auth.Argon2Params{Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32},
	})
	if err != nil {
		t.Fatal(err)
	}

	sup, err := modules.NewSupervisor(modules.Config{
		DataDir:        dataDir,
		RequestTimeout: time.Second,
		StartupTimeout: 3 * time.Second,
	}, st, v, aud)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	exe, _ := os.Executable()
	if err := sup.Register(ctx, modules.ModuleSpec{
		Name:          echo.ModuleName,
		Command:       exe,
		Args:          []string{"-test.run=^TestHelperAPIEchoChild$", "--"},
		ExtraEnv:      []string{apiTestChildEnv + "=1"},
		AllowedRights: echo.DefaultRights(),
		AutoStart:     true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := sup.StartAll(ctx); err != nil {
		t.Fatalf("StartAll echo: %v", err)
	}

	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatal(err)
	}
	jq, err := jobs.New(st, jobs.Config{})
	if err != nil {
		t.Fatal(err)
	}

	nh := hub.NewHub(dataDir)
	srv, err := NewServer(Dependencies{
		Store:   st,
		Audit:   aud,
		Auth:    authSvc,
		NodeHub: nh,
		Modules: sup,
		Events:  ob,
		Jobs:    jq,
		Version: "v2.5.1",
	})
	if err != nil {
		t.Fatal(err)
	}

	return &apiTestHarness{
		store:   st,
		audit:   aud,
		auth:    authSvc,
		nodeHub: nh,
		server:  srv,
	}, sup, jq
}

func TestP2bModulesJobsAuthStatusAndEmbeddedUIGates(t *testing.T) {
	h, _, jq := newP2bAPITestHarness(t)
	ctx := context.Background()

	// 1. Embedded UI root & assets served with strict Content-Security-Policy (zero unsafe-inline, zero CDNs).
	rootRec := h.doJSON(t, http.MethodGet, "/", nil, nil, nil)
	if rootRec.Code != http.StatusOK {
		t.Fatalf("GET / expected 200, got %d", rootRec.Code)
	}
	if csp := rootRec.Header().Get("Content-Security-Policy"); csp != ui.ContentSecurityPolicy || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("strict CSP missing or weakened on GET /: %q", csp)
	}
	if !strings.Contains(rootRec.Body.String(), "/assets/app.js") {
		t.Fatalf("expected embedded Vite SPA bundle in index.html, got: %s", rootRec.Body.String())
	}
	jsRec := h.doJSON(t, http.MethodGet, "/assets/app.js", nil, nil, nil)
	if jsRec.Code != http.StatusOK || !strings.Contains(jsRec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("GET /assets/app.js expected 200 JS, got %d (%s)", jsRec.Code, jsRec.Header().Get("Content-Type"))
	}

	// 2. /api/v2/auth/status before setup -> setup_required=true, authenticated=false; POST -> 405.
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/status", map[string]any{}, nil, nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on POST /api/v2/auth/status")
	}
	stBefore := h.doJSON(t, http.MethodGet, "/api/v2/auth/status", nil, nil, nil)
	if stBefore.Code != http.StatusOK || decodeMap(t, stBefore)["setup_required"] != true || decodeMap(t, stBefore)["authenticated"] != false {
		t.Fatalf("unexpected pre-setup /api/v2/auth/status: %s", stBefore.Body.String())
	}

	// 3. Unauthenticated negative tests on /api/v2/modules and /api/v2/jobs -> 401.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v2/modules"},
		{http.MethodPost, "/api/v2/modules"},
		{http.MethodPost, "/api/v2/modules/echo/restart"},
		{http.MethodGet, "/api/v2/modules/invalid"},
		{http.MethodGet, "/api/v2/jobs"},
		{http.MethodPost, "/api/v2/jobs"},
	} {
		if code := h.doJSON(t, tc.method, tc.path, map[string]any{}, nil, nil).Code; code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s expected 401, got %d", tc.method, tc.path, code)
		}
	}

	// Bootstrap admin + operator accounts via /api/v2/auth/setup.
	setupTok, _, err := h.auth.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setupRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token":       setupTok,
		"admin_username":    "admin",
		"admin_password":    "StrongAdminPass!2026",
		"operator_username": "operator",
		"operator_password": "StrongOperatorPass!2026",
	}, nil, nil)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d %s", setupRec.Code, setupRec.Body.String())
	}
	adminCookie := extractSessionCookie(t, setupRec)
	adminCSRF := decodeMap(t, setupRec)["csrf_token"].(string)

	// Authenticated /api/v2/auth/status returns user + csrf_token.
	stAfter := h.doJSON(t, http.MethodGet, "/api/v2/auth/status", nil, adminCookie, nil)
	if stAfter.Code != http.StatusOK || decodeMap(t, stAfter)["authenticated"] != true || decodeMap(t, stAfter)["setup_required"] != false {
		t.Fatalf("unexpected authenticated /api/v2/auth/status: %s", stAfter.Body.String())
	}

	// Sign in as operator as well.
	opLogin := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "operator",
		"password": "StrongOperatorPass!2026",
	}, nil, nil)
	if opLogin.Code != http.StatusOK {
		t.Fatalf("operator login failed: %d", opLogin.Code)
	}
	opCookie := extractSessionCookie(t, opLogin)
	opCSRF := decodeMap(t, opLogin)["csrf_token"].(string)

	// 4. /api/v2/modules RBAC + CSRF matrix:
	// - GET allowed for both admin and operator (shows echo healthy!)
	for _, ck := range []*http.Cookie{adminCookie, opCookie} {
		listRec := h.doJSON(t, http.MethodGet, "/api/v2/modules", nil, ck, nil)
		if listRec.Code != http.StatusOK {
			t.Fatalf("GET /api/v2/modules expected 200, got %d", listRec.Code)
		}
		mods := decodeMap(t, listRec)["modules"].([]any)
		if len(mods) != 1 || mods[0].(map[string]any)["name"] != "echo" || mods[0].(map[string]any)["status"] != "healthy" {
			t.Fatalf("expected echo healthy in /api/v2/modules, got %+v", mods)
		}
	}

	// - Operator denied on POST /api/v2/modules and POST /api/v2/modules/echo/restart -> 403!
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "echo", "action": "restart"}, opCookie, map[string]string{auth.CSRFHeaderName: opCSRF}).Code; code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/modules expected 403, got %d", code)
	}
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules/echo/stop", nil, opCookie, map[string]string{auth.CSRFHeaderName: opCSRF}).Code; code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v2/modules/echo/stop expected 403, got %d", code)
	}

	// - Admin without X-CSRF-Token or with bad CSRF -> 403!
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "echo", "action": "stop"}, adminCookie, nil).Code; code != http.StatusForbidden {
		t.Fatalf("admin POST /api/v2/modules without CSRF expected 403, got %d", code)
	}
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules/echo/restart", nil, adminCookie, map[string]string{auth.CSRFHeaderName: "wrong"}).Code; code != http.StatusForbidden {
		t.Fatalf("admin POST /api/v2/modules/echo/restart with bad CSRF expected 403, got %d", code)
	}

	// - Admin validation errors (400 bad JSON / empty name / bad action, 404 unknown module, 405 wrong method).
	csrfHdr := map[string]string{auth.CSRFHeaderName: adminCSRF}
	if code := h.doJSON(t, http.MethodPut, "/api/v2/modules", map[string]any{}, adminCookie, csrfHdr).Code; code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT /api/v2/modules expected 405, got %d", code)
	}
	if code := h.doJSON(t, http.MethodGet, "/api/v2/modules/echo/restart", nil, adminCookie, nil).Code; code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v2/modules/echo/restart expected 405, got %d", code)
	}
	if code := h.doJSON(t, http.MethodGet, "/api/v2/modules/badpath", nil, adminCookie, nil).Code; code != http.StatusNotFound {
		t.Fatalf("GET /api/v2/modules/badpath expected 404, got %d", code)
	}
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "", "action": "start"}, adminCookie, csrfHdr).Code; code != http.StatusBadRequest {
		t.Fatalf("empty module name expected 400, got %d", code)
	}
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "echo", "action": "destroy"}, adminCookie, csrfHdr).Code; code != http.StatusBadRequest {
		t.Fatalf("unsupported action expected 400, got %d", code)
	}
	if code := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "missing", "action": "start"}, adminCookie, csrfHdr).Code; code != http.StatusNotFound {
		t.Fatalf("unknown module expected 404, got %d", code)
	}

	// - Admin positive lifecycle: stop -> start -> subpath restart!
	stopRec := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "echo", "action": "stop"}, adminCookie, csrfHdr)
	if stopRec.Code != http.StatusOK || decodeMap(t, stopRec)["module"].(map[string]any)["status"] != "stopped" {
		t.Fatalf("admin stop echo failed: %d %s", stopRec.Code, stopRec.Body.String())
	}
	startRec := h.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "echo", "action": "start"}, adminCookie, csrfHdr)
	if startRec.Code != http.StatusOK || decodeMap(t, startRec)["module"].(map[string]any)["status"] != "healthy" {
		t.Fatalf("admin start echo failed: %d %s", startRec.Code, startRec.Body.String())
	}
	restartRec := h.doJSON(t, http.MethodPost, "/api/v2/modules/echo/restart", nil, adminCookie, csrfHdr)
	if restartRec.Code != http.StatusOK || decodeMap(t, restartRec)["module"].(map[string]any)["status"] != "healthy" {
		t.Fatalf("admin subpath restart echo failed: %d %s", restartRec.Code, restartRec.Body.String())
	}

	// 5. /api/v2/jobs RBAC + CSRF + read-only matrix:
	if _, _, err := jq.Enqueue(ctx, jobs.EnqueueInput{Queue: "ops", Kind: "audit.compact"}); err != nil {
		t.Fatal(err)
	}
	// - Operator denied -> 403!
	if code := h.doJSON(t, http.MethodGet, "/api/v2/jobs", nil, opCookie, nil).Code; code != http.StatusForbidden {
		t.Fatalf("operator GET /api/v2/jobs expected 403, got %d", code)
	}
	// - Admin POST without CSRF -> 403; Admin POST with CSRF -> 405 (strictly read-only)!
	if code := h.doJSON(t, http.MethodPost, "/api/v2/jobs", map[string]any{}, adminCookie, nil).Code; code != http.StatusForbidden {
		t.Fatalf("admin POST /api/v2/jobs without CSRF expected 403, got %d", code)
	}
	if code := h.doJSON(t, http.MethodPost, "/api/v2/jobs", map[string]any{}, adminCookie, csrfHdr).Code; code != http.StatusMethodNotAllowed {
		t.Fatalf("admin POST /api/v2/jobs with CSRF expected 405 (read-only), got %d", code)
	}
	// - Admin GET positive with query params!
	jobsRec := h.doJSON(t, http.MethodGet, "/api/v2/jobs?queue=ops&status=queued&limit=10", nil, adminCookie, nil)
	if jobsRec.Code != http.StatusOK {
		t.Fatalf("admin GET /api/v2/jobs expected 200, got %d", jobsRec.Code)
	}
	jobsList := decodeMap(t, jobsRec)["jobs"].([]any)
	if len(jobsList) != 1 {
		t.Fatalf("expected 1 job in /api/v2/jobs response, got %d", len(jobsList))
	}

	// 6. Also verify nil-Modules / nil-Jobs fallback paths on P2a-minimal harness.
	minH := newAPITestHarness(t)
	tok2, _, _ := minH.auth.EnsureSetupToken(ctx)
	s2 := minH.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": tok2, "username": "admin", "password": "StrongAdminPass!2026",
	}, nil, nil)
	ck2 := extractSessionCookie(t, s2)
	csrf2 := map[string]string{auth.CSRFHeaderName: decodeMap(t, s2)["csrf_token"].(string)}
	if minH.doJSON(t, http.MethodGet, "/api/v2/modules", nil, ck2, nil).Code != http.StatusOK {
		t.Fatal("expected 200 fallback on GET /api/v2/modules when Supervisor is nil")
	}
	if minH.doJSON(t, http.MethodPost, "/api/v2/modules", map[string]any{"name": "echo", "action": "start"}, ck2, csrf2).Code != http.StatusServiceUnavailable {
		t.Fatal("expected 503 on POST /api/v2/modules when Supervisor is nil")
	}
	if minH.doJSON(t, http.MethodGet, "/api/v2/jobs", nil, ck2, nil).Code != http.StatusOK {
		t.Fatal("expected 200 empty fallback on GET /api/v2/jobs when Queue is nil")
	}
}
