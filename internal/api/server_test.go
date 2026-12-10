package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

type apiTestHarness struct {
	server  *Server
	store   *store.Store
	audit   *audit.Logger
	auth    *auth.Service
	nodeHub *hub.Hub
	now     time.Time
}

func newAPITestHarness(t *testing.T) *apiTestHarness {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv(vault.MasterKeyEnvVar, "")

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	h := &apiTestHarness{
		store:   st,
		audit:   aud,
		nodeHub: hub.NewHub(filepath.Join(dataDir, "projects")),
		now:     time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC),
	}
	authSvc, err := auth.NewService(ctx, st, v, aud, auth.Config{
		DataDir: dataDir,
		Argon2: auth.Argon2Params{
			Memory:      8 * 1024,
			Iterations:  1,
			Parallelism: 1,
			SaltLength:  16,
			KeyLength:   32,
		},
		RateLimitMaxFailures: 3,
		RateLimitWindow:      time.Minute,
		Now:                  func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.auth = authSvc

	srv, err := NewServer(Dependencies{
		Store:   st,
		Audit:   aud,
		Auth:    authSvc,
		NodeHub: h.nodeHub,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server = srv
	return h
}

func (h *apiTestHarness) doJSON(t *testing.T, method, path string, body any, cookie *http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		switch raw := body.(type) {
		case string:
			buf.WriteString(raw)
		default:
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:8090"+path, &buf)
	req.RemoteAddr = "127.0.0.1:50123"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(rec, req)
	if cors := rec.Header().Get("Access-Control-Allow-Origin"); cors != "" {
		t.Fatalf("forbidden wildcard/CORS header %q emitted on %s %s", cors, method, path)
	}
	return rec
}

func extractSessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	t.Fatalf("missing %s Set-Cookie header in response", auth.SessionCookieName)
	return nil
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON response (%d): %s (%v)", rec.Code, rec.Body.String(), err)
	}
	return out
}

func TestPositiveAndNegativeMatrixAcrossAllEndpoints(t *testing.T) {
	if _, err := NewServer(Dependencies{}); err == nil {
		t.Fatal("expected error for empty Dependencies")
	}
	h := newAPITestHarness(t)
	ctx := context.Background()

	// 0. Global security headers, OPTIONS rejection, and unauthenticated catch-all 401/404
	optRec := h.doJSON(t, http.MethodOptions, "/api/v2/auth/login", nil, nil, map[string]string{"Origin": "https://evil.example"})
	if optRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on OPTIONS preflight, got %d", optRec.Code)
	}
	if h.doJSON(t, http.MethodGet, "/api/v2/unknown", nil, nil, nil).Code != http.StatusUnauthorized {
		t.Fatal("expected 401 on unauthenticated unknown /api/* route")
	}
	if h.doJSON(t, http.MethodGet, "/unknown-root", nil, nil, nil).Code != http.StatusNotFound {
		t.Fatal("expected 404 on unknown non-API route")
	}

	// 1. /healthz: negative (POST -> 405) & positive (GET -> 200 setup_required=true)
	if h.doJSON(t, http.MethodPost, "/healthz", nil, nil, nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on POST /healthz")
	}
	hz1 := h.doJSON(t, http.MethodGet, "/healthz", nil, nil, nil)
	if hz1.Code != http.StatusOK || decodeMap(t, hz1)["setup_required"] != true {
		t.Fatalf("expected /healthz 200 setup_required=true, got %d %s", hz1.Code, hz1.Body.String())
	}

	// 2. Unauthenticated negative checks BEFORE setup across protected endpoints
	for _, ep := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v2/auth/me"},
		{http.MethodPost, "/api/v2/auth/logout"},
		{http.MethodPost, "/api/v2/auth/totp"},
		{http.MethodPost, "/api/v2/auth/totp/enroll"},
		{http.MethodPost, "/api/v2/auth/totp/verify"},
		{http.MethodPost, "/api/v2/auth/totp/disable"},
		{http.MethodPost, "/api/v2/auth/users"},
		{http.MethodGet, "/api/v2/audit"},
		{http.MethodGet, "/api/v2/nodes"},
	} {
		rec := h.doJSON(t, ep.method, ep.path, map[string]any{}, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth: expected 401, got %d", ep.method, ep.path, rec.Code)
		}
	}

	// Login before setup -> 403
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{"username": "admin", "password": "StrongAdminPassword!2026"}, nil, nil).Code != http.StatusForbidden {
		t.Fatal("expected 403 on login before initial setup")
	}

	// 3. /api/v2/auth/setup: negative (GET -> 405, cross-origin -> 403, bad JSON -> 400, no token -> 401, wrong token -> 403, weak pw -> 400)
	if h.doJSON(t, http.MethodGet, "/api/v2/auth/setup", nil, nil, nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on GET /api/v2/auth/setup")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{}, nil, map[string]string{"Origin": "https://attacker.example"}).Code != http.StatusForbidden {
		t.Fatal("expected 403 on cross-origin setup")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", "{bad-json", nil, nil).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on malformed JSON setup")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{"password": "StrongAdminPassword!2026"}, nil, nil).Code != http.StatusUnauthorized {
		t.Fatal("expected 401 on setup without setup_token")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{"setup_token": "wrong", "password": "StrongAdminPassword!2026"}, nil, nil).Code != http.StatusForbidden {
		t.Fatal("expected 403 on setup with wrong setup_token")
	}

	setupTok, _, err := h.auth.EnsureSetupToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{"setup_token": setupTok, "password": "short"}, nil, nil).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on setup with weak password")
	}

	// Positive setup + Replay negative check (-> 403!)
	setupRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": setupTok,
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	}, nil, map[string]string{"Origin": "http://127.0.0.1:8090"})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid setup, got %d: %s", setupRec.Code, setupRec.Body.String())
	}
	adminCookie := extractSessionCookie(t, setupRec)
	if !adminCookie.HttpOnly || !adminCookie.Secure || adminCookie.SameSite != http.SameSiteLaxMode || adminCookie.Path != "/" {
		t.Fatalf("invalid __Host- cookie flags: %+v", adminCookie)
	}
	adminCSRF := decodeMap(t, setupRec)["csrf_token"].(string)

	replayRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": setupTok,
		"password":    "AttackerOverwrite!2026",
	}, nil, nil)
	if replayRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on setup token replay, got %d", replayRec.Code)
	}

	// 4. /api/v2/auth/me: negative (POST -> 405 without CSRF 403, with CSRF 405) & positive (GET -> 200)
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/me", nil, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on POST /api/v2/auth/me")
	}
	meRec := h.doJSON(t, http.MethodGet, "/api/v2/auth/me", nil, adminCookie, nil)
	if meRec.Code != http.StatusOK || decodeMap(t, meRec)["csrf_token"] != adminCSRF {
		t.Fatalf("unexpected /api/v2/auth/me: %d %s", meRec.Code, meRec.Body.String())
	}
	// Authenticated unknown /api/* path returns 404
	if h.doJSON(t, http.MethodGet, "/api/v2/does-not-exist", nil, adminCookie, nil).Code != http.StatusNotFound {
		t.Fatal("expected 404 on authenticated unknown /api/v2/* path")
	}

	// 5. /api/v2/auth/users: negative (missing CSRF -> 403, bad body/role -> 400, duplicate -> 409) & positive (201 operator)
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{"username": "operator1", "password": "ReadOnlyOperator!2026", "role": "operator"}, adminCookie, nil).Code != http.StatusForbidden {
		t.Fatal("expected 403 on POST /api/v2/auth/users without CSRF")
	}
	if h.doJSON(t, http.MethodGet, "/api/v2/auth/users", nil, adminCookie, nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on GET /api/v2/auth/users")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/users", "{bad", adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on malformed JSON /api/v2/auth/users")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{"username": "operator1", "password": "ReadOnlyOperator!2026", "role": "superroot"}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on invalid role")
	}
	createOpRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{
		"username": "operator1",
		"password": "ReadOnlyOperator!2026",
		"role":     "operator",
	}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if createOpRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating operator, got %d: %s", createOpRec.Code, createOpRec.Body.String())
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{
		"username": "operator1",
		"password": "ReadOnlyOperator!2026",
		"role":     "operator",
	}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusConflict {
		t.Fatal("expected 409 on duplicate username")
	}

	// 6. /api/v2/auth/login: negative (GET -> 405, cross-origin -> 403, bad JSON -> 400, wrong pw -> 401) & positive (operator login -> 200)
	if h.doJSON(t, http.MethodGet, "/api/v2/auth/login", nil, nil, nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on GET /api/v2/auth/login")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{}, nil, map[string]string{"Origin": "https://evil.example"}).Code != http.StatusForbidden {
		t.Fatal("expected 403 on cross-origin login")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/login", "{bad", nil, nil).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on bad JSON login")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{"username": "operator1", "password": "WrongPassword!2026"}, nil, nil).Code != http.StatusUnauthorized {
		t.Fatal("expected 401 on wrong login password")
	}
	opLoginRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "operator1",
		"password": "ReadOnlyOperator!2026",
	}, nil, nil)
	if opLoginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on operator login, got %d", opLoginRec.Code)
	}
	opCookie := extractSessionCookie(t, opLoginRec)
	opCSRF := decodeMap(t, opLoginRec)["csrf_token"].(string)

	// RBAC check: operator gets 403 on /api/v2/audit and /api/v2/auth/users, but 200 on /api/v2/nodes!
	if h.doJSON(t, http.MethodGet, "/api/v2/audit", nil, opCookie, nil).Code != http.StatusForbidden {
		t.Fatal("expected 403 for operator on GET /api/v2/audit")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{"username": "op2", "password": "ReadOnlyOperator!2026", "role": "operator"}, opCookie, map[string]string{auth.CSRFHeaderName: opCSRF}).Code != http.StatusForbidden {
		t.Fatal("expected 403 for operator on POST /api/v2/auth/users")
	}

	// 7. /api/v2/nodes: seed both hub vault project and SQLite store, verify positive GET (200) & negative POST (405)
	h.nodeHub.EnsureNodeAssignedToProject("proj-1", "gateway-node-1", tunnelv1.Tier2WorkspaceJail)
	_ = h.store.UpsertNode(ctx, store.NodeRecord{NodeID: "store-node-2", Tier: "TIER_1_UNLEASHED", Online: true})
	if h.doJSON(t, http.MethodPost, "/api/v2/nodes", map[string]any{}, opCookie, map[string]string{auth.CSRFHeaderName: opCSRF}).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on POST /api/v2/nodes")
	}
	nodesRec := h.doJSON(t, http.MethodGet, "/api/v2/nodes", nil, opCookie, nil)
	if nodesRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/v2/nodes for operator, got %d", nodesRec.Code)
	}
	nodesList := decodeMap(t, nodesRec)["nodes"].([]any)
	if len(nodesList) != 2 {
		t.Fatalf("expected 2 merged nodes from gateway hub + SQLite store, got %d", len(nodesList))
	}

	// 8. /api/v2/audit: negative (POST -> 405) & positive (admin GET -> 200, integrity.valid=true)
	if h.doJSON(t, http.MethodPost, "/api/v2/audit", map[string]any{}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on POST /api/v2/audit")
	}
	auditRec := h.doJSON(t, http.MethodGet, "/api/v2/audit?limit=10", nil, adminCookie, nil)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on admin GET /api/v2/audit, got %d", auditRec.Code)
	}
	integrity := decodeMap(t, auditRec)["integrity"].(map[string]any)
	if integrity["valid"] != true {
		t.Fatalf("expected valid audit chain on /api/v2/audit, got %+v", integrity)
	}

	// 9. /api/v2/auth/totp/*: negative (missing CSRF -> 403, bad action -> 400, wrong code -> 401) & positive (enroll -> verify -> login -> disable)
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/enroll", nil, adminCookie, nil).Code != http.StatusForbidden {
		t.Fatal("expected 403 on TOTP enroll without CSRF")
	}
	if h.doJSON(t, http.MethodGet, "/api/v2/auth/totp", nil, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on GET /api/v2/auth/totp")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp", map[string]any{"action": "unknown"}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on unknown TOTP action")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/verify", map[string]any{"code": "123456"}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on TOTP verify before enroll")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/disable", map[string]any{"password": "StrongAdminPassword!2026"}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on TOTP disable before activation")
	}

	enrollRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/enroll", nil, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if enrollRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on TOTP enroll, got %d: %s", enrollRec.Code, enrollRec.Body.String())
	}
	totpSecret := decodeMap(t, enrollRec)["secret"].(string)

	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/verify", map[string]any{"code": "000000"}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusUnauthorized {
		t.Fatal("expected 401 on wrong TOTP verification code")
	}
	totpCode, _, _ := auth.ComputeTOTPCode(totpSecret, h.now)
	verRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/verify", map[string]any{"code": totpCode}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if verRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid TOTP verify, got %d: %s", verRec.Code, verRec.Body.String())
	}
	recCodes := decodeMap(t, verRec)["recovery_codes"].([]any)
	if len(recCodes) != auth.RecoveryCodeCount {
		t.Fatalf("expected %d recovery codes, got %d", auth.RecoveryCodeCount, len(recCodes))
	}

	// Disable TOTP with wrong password -> 401, then valid recovery code -> 200
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/disable", map[string]any{
		"password":      "WrongPassword!2026",
		"recovery_code": recCodes[0].(string),
	}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusUnauthorized {
		t.Fatal("expected 401 on TOTP disable with wrong password")
	}
	disRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/totp/disable", map[string]any{
		"password":      "StrongAdminPassword!2026",
		"recovery_code": recCodes[0].(string),
	}, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if disRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on TOTP disable, got %d: %s", disRec.Code, disRec.Body.String())
	}

	// 10. /api/v2/auth/logout: negative (missing CSRF -> 403, cross-origin -> 403, GET -> 405) & positive (200 + session revoked)
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/logout", nil, adminCookie, nil).Code != http.StatusForbidden {
		t.Fatal("expected 403 on logout without X-CSRF-Token")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/logout", nil, adminCookie, map[string]string{
		auth.CSRFHeaderName: adminCSRF,
		"Origin":            "https://evil.example",
	}).Code != http.StatusForbidden {
		t.Fatal("expected 403 on cross-origin logout")
	}
	if h.doJSON(t, http.MethodGet, "/api/v2/auth/logout", nil, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF}).Code != http.StatusMethodNotAllowed {
		t.Fatal("expected 405 on GET /api/v2/auth/logout")
	}
	logoutRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/logout", nil, adminCookie, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid CSRF-protected logout, got %d", logoutRec.Code)
	}
	if h.doJSON(t, http.MethodGet, "/api/v2/auth/me", nil, adminCookie, nil).Code != http.StatusUnauthorized {
		t.Fatal("expected 401 on /api/v2/auth/me after logout")
	}

	// 11. Login rate limit -> 429 Too Many Requests with Retry-After
	for i := 0; i < 3; i++ {
		_ = h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
			"username": "nonexistent",
			"password": "WrongPasswordAttempt!2026",
		}, nil, nil)
	}
	rlRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "admin",
		"password": "StrongAdminPassword!2026",
	}, nil, nil)
	if rlRec.Code != http.StatusTooManyRequests || strings.TrimSpace(rlRec.Header().Get("Retry-After")) == "" {
		t.Fatalf("expected 429 with Retry-After header, got %d (Retry-After=%q)", rlRec.Code, rlRec.Header().Get("Retry-After"))
	}

	// 12. Malformed Origin, malformed TOTP JSON, action-based TOTP enroll, panic recovery, and closed-DB error branches
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp", "{bad-json", opCookie, map[string]string{auth.CSRFHeaderName: opCSRF}).Code != http.StatusBadRequest {
		t.Fatal("expected 400 on malformed JSON /api/v2/auth/totp")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/totp", map[string]any{"action": "enroll"}, opCookie, map[string]string{auth.CSRFHeaderName: opCSRF}).Code != http.StatusOK {
		t.Fatal("expected 200 on action=enroll via /api/v2/auth/totp")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/logout", nil, opCookie, map[string]string{
		auth.CSRFHeaderName: opCSRF,
		"Origin":            "://malformed-origin",
	}).Code != http.StatusForbidden {
		t.Fatal("expected 403 on malformed Origin header")
	}

	// Exercise clientIPFromRequest without port and panic recovery middleware
	rawReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/healthz", nil)
	rawReq.RemoteAddr = "127.0.0.1"
	if ip := clientIPFromRequest(rawReq); ip != "127.0.0.1" {
		t.Fatalf("expected raw IP fallback, got %q", ip)
	}
	panicHandler := h.server.withSecurityMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("simulated handler fault")
	}))
	panicRec := httptest.NewRecorder()
	panicHandler.ServeHTTP(panicRec, rawReq)
	if panicRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 from panic middleware, got %d", panicRec.Code)
	}

	// Closed DB error branches on /healthz, /api/v2/auth/setup, and /api/v2/auth/login
	_ = h.store.Close()
	if h.doJSON(t, http.MethodGet, "/healthz", nil, nil, nil).Code != http.StatusServiceUnavailable {
		t.Fatal("expected 503 on /healthz when DB is closed")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{"setup_token": "x", "password": "StrongAdminPassword!2026"}, nil, nil).Code != http.StatusInternalServerError {
		t.Fatal("expected 500 on setup when DB is closed")
	}
	if h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{"username": "admin", "password": "StrongAdminPassword!2026"}, nil, nil).Code != http.StatusInternalServerError {
		t.Fatal("expected 500 on login when DB is closed")
	}
}
