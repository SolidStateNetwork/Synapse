package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 test code generator.
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
)

type inProcessPanicCaller struct {
	mu        sync.Mutex
	available bool
	token     string
	handler   http.Handler
}

func newInProcessPanicCaller(t *testing.T, nowFn func() time.Time) *inProcessPanicCaller {
	t.Helper()
	const tok = "inproc-panic-module-token"
	eng, err := panicmod.New(panicmod.Config{Version: panicmod.ModuleVersion, ModuleToken: tok, Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	return &inProcessPanicCaller{available: true, token: tok, handler: eng.Handler()}
}

func (c *inProcessPanicCaller) setAvailable(v bool) {
	c.mu.Lock()
	c.available = v
	c.mu.Unlock()
}

func (c *inProcessPanicCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := "stopped"
	if c.available {
		st = "healthy"
	}
	return store.ModuleStateRecord{Name: name, Status: st, CircuitState: "closed"}, nil
}

func (c *inProcessPanicCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, reqBody, dst any, _ time.Duration) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req := httptest.NewRequestWithContext(ctx, method, "http://panic.local"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Synapse-Module-Token", c.token)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		return fmt.Errorf("module HTTP %d", rec.Code)
	}
	return json.Unmarshal(rec.Body.Bytes(), dst)
}

type panicAPITestEnv struct {
	h      *apiTestHarness
	caller *inProcessPanicCaller
	svc    *panicsvc.Service
}

func newPanicAPITestEnv(t *testing.T, uiOverride http.Handler) *panicAPITestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	v, err := vault.NewFromDataDir(h.store.DataDir(), h.store)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(h.store, events.Config{Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	caller := newInProcessPanicCaller(t, func() time.Time { return h.now })
	svc, err := panicsvc.New(panicsvc.Config{
		Store: h.store, Audit: h.audit, Outbox: ob, ModuleCaller: caller,
		Secrets: v, Subkeys: v, DataDir: h.store.DataDir(),
		Clock: func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if uiOverride != nil {
		srv, sErr := NewServer(Dependencies{
			Store: h.store, Audit: h.audit, Auth: h.auth, NodeHub: h.nodeHub,
			Panic: svc, UI: uiOverride, DataDir: h.store.DataDir(),
		})
		if sErr != nil {
			t.Fatal(sErr)
		}
		h.server = srv
	} else {
		h.server.deps.Panic = svc
	}
	return &panicAPITestEnv{h: h, caller: caller, svc: svc}
}

func apiGenTOTP(t *testing.T, secretBase32 string, at time.Time) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretBase32)
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.UTC().Unix()/panicmod.TOTPStepSeconds))
	mac := hmac.New(sha1.New, raw) //nolint:gosec // RFC 6238 HMAC-SHA1.
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f) << 24) | (uint32(sum[off+1]) << 16) | (uint32(sum[off+2]) << 8) | uint32(sum[off+3])
	return fmt.Sprintf("%06d", code%1_000_000)
}

func TestPanicHandlersAuthRBACCSRFR3MCPAndMethods(t *testing.T) {
	env := newPanicAPITestEnv(t, nil)
	h := env.h
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}
	opHeaders := map[string]string{auth.CSRFHeaderName: opCSRF}

	allRoutes := []struct{ method, path string }{
		{http.MethodGet, "/api/v2/panic/status"},
		{http.MethodGet, "/api/v2/panic/actions"},
		{http.MethodGet, "/api/v2/panic/verifications"},
		{http.MethodGet, "/api/v2/panic/drills"},
		{http.MethodPost, "/api/v2/panic/totp/enroll"},
		{http.MethodPost, "/api/v2/panic/totp/activate"},
		{http.MethodPost, "/api/v2/panic/transition"},
		{http.MethodPost, "/api/v2/panic/bundle/export"},
		{http.MethodPost, "/api/v2/panic/drills"},
		{http.MethodGet, "/api/v2/panic/unknown"},
	}
	for _, tc := range allRoutes {
		// 1. Unauthenticated -> 401 mode=shadow + Cache-Control: no-store.
		rec := h.doJSON(t, tc.method, tc.path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) {
			t.Fatalf("unauth %s %s = %d %s, want 401 shadow", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("expected Cache-Control: no-store on %s %s, got %q", tc.method, tc.path, cc)
		}
		// 2. R3: syn_mcp_ Bearer token & X-Synapse-MCP-Key rejected with 401 even if session cookie is present.
		for _, hdr := range []map[string]string{
			{"Authorization": "Bearer syn_mcp_0123456789abcdef0123456789abcdef"},
			{"X-Synapse-MCP-Key": "syn_mcp_0123456789abcdef0123456789abcdef"},
		} {
			r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, hdr)
			if r.Code != http.StatusUnauthorized || !strings.Contains(r.Body.String(), `"mode":"shadow"`) {
				t.Fatalf("MCP token %s %s = %d %s, want 401", tc.method, tc.path, r.Code, r.Body.String())
			}
		}
	}

	// 3. Operator allowed on all GET routes (200, empty [] arrays, mode=shadow).
	for _, tc := range []struct{ path, want string }{
		{"/api/v2/panic/status", `"states":[]`},
		{"/api/v2/panic/actions", `"actions":[]`},
		{"/api/v2/panic/verifications", `"verifications":[]`},
		{"/api/v2/panic/drills", `"drills":[]`},
	} {
		rec := h.doJSON(t, http.MethodGet, tc.path, nil, opCookie, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"shadow"`) || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("operator GET %s = %d %s, want 200 with %s", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}

	// 4. Operator forbidden (403) + Admin CSRF/Origin checks on ALL POST routes.
	postRoutes := []string{
		"/api/v2/panic/totp/enroll",
		"/api/v2/panic/totp/activate",
		"/api/v2/panic/transition",
		"/api/v2/panic/bundle/export",
		"/api/v2/panic/drills",
	}
	for _, path := range postRoutes {
		if r := h.doJSON(t, http.MethodPost, path, map[string]any{}, opCookie, opHeaders); r.Code != http.StatusForbidden {
			t.Fatalf("operator POST %s = %d, want 403", path, r.Code)
		}
		if r := h.doJSON(t, http.MethodPost, path, map[string]any{}, adminCookie, nil); r.Code != http.StatusForbidden {
			t.Fatalf("admin missing CSRF POST %s = %d, want 403", path, r.Code)
		}
		if r := h.doJSON(t, http.MethodPost, path, map[string]any{}, adminCookie, map[string]string{
			auth.CSRFHeaderName: "invalid-csrf",
		}); r.Code != http.StatusForbidden {
			t.Fatalf("admin bad CSRF POST %s = %d, want 403", path, r.Code)
		}
		if r := h.doJSON(t, http.MethodPost, path, map[string]any{}, adminCookie, map[string]string{
			auth.CSRFHeaderName: adminCSRF,
			"Origin":            "https://evil.example.invalid",
		}); r.Code != http.StatusForbidden {
			t.Fatalf("cross-origin POST %s = %d, want 403", path, r.Code)
		}
	}

	// 5. Method not allowed (405) & unknown subpath (404) & trailing slash (404).
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/panic/status"},
		{http.MethodDelete, "/api/v2/panic/actions"},
		{http.MethodPost, "/api/v2/panic/verifications"},
		{http.MethodDelete, "/api/v2/panic/drills"},
		{http.MethodGet, "/api/v2/panic/totp/enroll"},
		{http.MethodGet, "/api/v2/panic/totp/activate"},
		{http.MethodGet, "/api/v2/panic/transition"},
		{http.MethodGet, "/api/v2/panic/bundle/export"},
	} {
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, adminHeaders); r.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 405", tc.method, tc.path, r.Code)
		}
	}
	for _, p := range []string{"/api/v2/panic/unknown", "/api/v2/panic/status/"} {
		if r := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil); r.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, r.Code)
		}
	}

	// 6. Nil Panic service returns 503 across routes.
	h.server.deps.Panic = nil
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/panic/status"},
		{http.MethodPost, "/api/v2/panic/transition"},
	} {
		if r := h.doJSON(t, tc.method, tc.path, map[string]any{}, adminCookie, adminHeaders); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil Panic %s %s = %d, want 503", tc.method, tc.path, r.Code)
		}
	}
}

func TestPanicHandlersValidationErrors422Replay409RateLimit429AndOfflineZ5(t *testing.T) {
	env := newPanicAPITestEnv(t, nil)
	h := env.h
	adminCookie, adminCSRF, _, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// 1. DisallowUnknownFields rejects spoofed actor/source and invalid query params (400).
	for _, body := range []map[string]any{
		{"target_level": "DEFCON_1", "reason": "x", "totp_code": "123456", "actor": "user:spoof"},
		{"target_level": "DEFCON_1", "reason": "x", "totp_code": "123456", "source": "ai"},
	} {
		if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/transition", body, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
			t.Fatalf("spoofed transition %v = %d %s, want 400", body, r.Code, r.Body.String())
		}
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/enroll", map[string]any{"actor": "x"}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("spoofed enroll = %d, want 400", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/bundle/export", map[string]any{"ttl_hours": 0}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("invalid ttl_hours=0 = %d, want 400", r.Code)
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/bundle/export", map[string]any{"ttl_hours": 9000}, adminCookie, adminHeaders); r.Code != http.StatusBadRequest {
		t.Fatalf("invalid ttl_hours=9000 = %d, want 400", r.Code)
	}
	for _, q := range []string{"?limit=0", "?limit=501", "?limit=abc", "?node_id=../bad"} {
		if r := h.doJSON(t, http.MethodGet, "/api/v2/panic/actions"+q, nil, adminCookie, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("bad query %s = %d, want 400", q, r.Code)
		}
	}

	// 2. Unconfigured transition & missing pending activation return 409.
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/transition", map[string]any{
		"node_id": "node-a", "target_level": "DEFCON_1", "reason": "r", "totp_code": "123456",
	}, adminCookie, adminHeaders); r.Code != http.StatusConflict {
		t.Fatalf("unconfigured transition = %d %s, want 409", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/activate", map[string]any{
		"node_id": "node-a", "code": "123456",
	}, adminCookie, adminHeaders); r.Code != http.StatusConflict {
		t.Fatalf("missing pending activate = %d %s, want 409", r.Code, r.Body.String())
	}

	// 3. Enroll -> invalid code returns HTTP 422 (NEVER 401!) -> 5 failures trigger 429.
	enrRec := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/enroll", map[string]any{"node_id": "node-a"}, adminCookie, adminHeaders)
	if enrRec.Code != http.StatusCreated || !strings.Contains(enrRec.Body.String(), "secret_base32") || !strings.Contains(enrRec.Body.String(), "otpauth_uri") {
		t.Fatalf("enroll = %d %s", enrRec.Code, enrRec.Body.String())
	}
	var enrResp struct {
		Enrollment panicsvc.TOTPEnrollment `json:"enrollment"`
	}
	_ = json.Unmarshal(enrRec.Body.Bytes(), &enrResp)
	badCode := "000000"
	if apiGenTOTP(t, enrResp.Enrollment.SecretBase32, h.now) == badCode {
		badCode = "999999"
	}
	for i := 0; i < panicsvc.MaxFailedTOTPAttempts; i++ {
		r := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/activate", map[string]any{
			"node_id": "node-a", "code": badCode,
		}, adminCookie, adminHeaders)
		if r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("attempt %d bad TOTP = %d %s, want 422", i+1, r.Code, r.Body.String())
		}
		if !strings.Contains(r.Body.String(), "invalid break-glass TOTP code") || strings.Contains(r.Body.String(), enrResp.Enrollment.SecretBase32) {
			t.Fatalf("unexpected 422 body: %s", r.Body.String())
		}
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/activate", map[string]any{
		"node_id": "node-a", "code": badCode,
	}, adminCookie, adminHeaders); r.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt = %d %s, want 429", r.Code, r.Body.String())
	}

	// 4. Advance past rate-limit window -> activate -> replay (409) -> GET never leaks secret.
	h.now = h.now.Add(panicsvc.TOTPRateLimitWindow + time.Minute)
	goodCode := apiGenTOTP(t, enrResp.Enrollment.SecretBase32, h.now)
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/activate", map[string]any{
		"node_id": "node-a", "code": goodCode,
	}, adminCookie, adminHeaders); r.Code != http.StatusOK {
		t.Fatalf("activate = %d %s, want 200", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/transition", map[string]any{
		"node_id": "node-a", "target_level": "DEFCON_1", "reason": "replay", "totp_code": goodCode,
	}, adminCookie, adminHeaders); r.Code != http.StatusConflict {
		t.Fatalf("replay transition = %d %s, want 409", r.Code, r.Body.String())
	}
	for _, p := range []string{"/api/v2/panic/status?node_id=node-a", "/api/v2/panic/actions?node_id=node-a", "/api/v2/panic/verifications?node_id=node-a", "/api/v2/panic/drills?node_id=node-a"} {
		r := h.doJSON(t, http.MethodGet, p, nil, adminCookie, nil)
		if r.Code != http.StatusOK || strings.Contains(r.Body.String(), enrResp.Enrollment.SecretBase32) || strings.Contains(r.Body.String(), goodCode) {
			t.Fatalf("GET %s leaked secret or failed: %d %s", p, r.Code, r.Body.String())
		}
	}

	// 5. Z5 offline mode: GET status returns 200 module_available:false while mutations return 503.
	env.caller.setAvailable(false)
	if r := h.doJSON(t, http.MethodGet, "/api/v2/panic/status", nil, adminCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"module_available":false`) {
		t.Fatalf("offline GET status = %d %s", r.Code, r.Body.String())
	}
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/v2/panic/transition", map[string]any{"node_id": "node-a", "target_level": "DEFCON_1", "reason": "x", "totp_code": "123456"}},
		{"/api/v2/panic/bundle/export", map[string]any{"node_id": "node-a"}},
		{"/api/v2/panic/drills", map[string]any{"node_id": "node-a"}},
	} {
		if r := h.doJSON(t, http.MethodPost, tc.path, tc.body, adminCookie, adminHeaders); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline POST %s = %d %s, want 503", tc.path, r.Code, r.Body.String())
		}
	}

	// 6. Full error mapping sentinel coverage.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{panicsvc.ErrInvalidInput, http.StatusBadRequest},
		{panicsvc.ErrPathViolation, http.StatusBadRequest},
		{panicsvc.ErrProtectedPortViolation, http.StatusBadRequest},
		{panicsvc.ErrTOTPRequired, http.StatusBadRequest},
		{opsguard.ErrSelfLockout, http.StatusBadRequest},
		{panicsvc.ErrAIActorForbidden, http.StatusForbidden},
		{panicsvc.ErrNotFound, http.StatusNotFound},
		{panicsvc.ErrConflict, http.StatusConflict},
		{panicsvc.ErrCapacity, http.StatusConflict},
		{panicsvc.ErrTOTPReplayedCode, http.StatusConflict},
		{panicsvc.ErrTOTPNotConfigured, http.StatusConflict},
		{panicsvc.ErrTOTPPendingNotFound, http.StatusConflict},
		{panicsvc.ErrBundleTooLarge, http.StatusRequestEntityTooLarge},
		{panicsvc.ErrTOTPInvalidCode, http.StatusUnprocessableEntity},
		{panicsvc.ErrTOTPRateLimited, http.StatusTooManyRequests},
		{panicsvc.ErrModuleUnavailable, http.StatusServiceUnavailable},
		{panicsvc.ErrSecretsUnavailable, http.StatusServiceUnavailable},
		{os.ErrPermission, http.StatusBadGateway},
	} {
		rec := httptest.NewRecorder()
		writePanicError(rec, tc.err)
		if rec.Code != tc.want {
			t.Fatalf("writePanicError(%v) = %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
}

func TestPanicHandlersOfflineUIFaultInjection(t *testing.T) {
	failingUI := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "ui down", http.StatusServiceUnavailable)
	})
	env := newPanicAPITestEnv(t, failingUI)
	h := env.h
	adminCookie, adminCSRF, _, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Prove UI is actually down (503).
	if uiRec := h.doJSON(t, http.MethodGet, "/", nil, adminCookie, nil); uiRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected failing UI 503, got %d", uiRec.Code)
	}

	// Complete enroll -> activate -> DEFCON_1 lockdown -> export -> drill -> DEFCON_5 release while UI is 503.
	enrRec := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/enroll", map[string]any{"node_id": "ui-down-node"}, adminCookie, adminHeaders)
	if enrRec.Code != http.StatusCreated {
		t.Fatalf("enroll with UI down = %d %s", enrRec.Code, enrRec.Body.String())
	}
	var enrResp struct {
		Enrollment panicsvc.TOTPEnrollment `json:"enrollment"`
	}
	_ = json.Unmarshal(enrRec.Body.Bytes(), &enrResp)
	sec := enrResp.Enrollment.SecretBase32

	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/totp/activate", map[string]any{
		"node_id": "ui-down-node", "code": apiGenTOTP(t, sec, h.now),
	}, adminCookie, adminHeaders); r.Code != http.StatusOK {
		t.Fatalf("activate with UI down = %d %s", r.Code, r.Body.String())
	}

	h.now = h.now.Add(30 * time.Second)
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/transition", map[string]any{
		"node_id": "ui-down-node", "target_level": "DEFCON_1", "reason": "ui outage test", "totp_code": apiGenTOTP(t, sec, h.now),
	}, adminCookie, adminHeaders); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"lockdown_active":true`) {
		t.Fatalf("lockdown with UI down = %d %s", r.Code, r.Body.String())
	}
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/bundle/export", map[string]any{"node_id": "ui-down-node", "ttl_hours": 12}, adminCookie, adminHeaders); r.Code != http.StatusCreated {
		t.Fatalf("bundle export with UI down = %d %s", r.Code, r.Body.String())
	}
	h.now = h.now.Add(30 * time.Second)
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/drills", map[string]any{"node_id": "ui-down-node"}, adminCookie, adminHeaders); r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), `"verified":true`) {
		t.Fatalf("drill with UI down = %d %s", r.Code, r.Body.String())
	}

	h.now = h.now.Add(30 * time.Second)
	if r := h.doJSON(t, http.MethodPost, "/api/v2/panic/transition", map[string]any{
		"node_id": "ui-down-node", "target_level": "DEFCON_5", "reason": "ui outage recovery", "totp_code": apiGenTOTP(t, sec, h.now),
	}, adminCookie, adminHeaders); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"lockdown_active":false`) {
		t.Fatalf("release with UI down = %d %s", r.Code, r.Body.String())
	}
}
