package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/frontdoor"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestSecurityHandlersValidationSpoof413AndErrors(t *testing.T) {
	env := newSecurityAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Spoofed actor/tenant_id/source, unknown fields, ID mismatch, approval conflict, control chars, null, trailing tokens -> 400.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v2/security/lapi", map[string]any{"id": "l1", "name": "L", "actor": "spoof"}},
		{http.MethodPost, "/api/v2/security/lapi", map[string]any{"id": "l1", "name": "L", "tenant_id": "t2"}},
		{http.MethodPost, "/api/v2/security/lapi", map[string]any{"id": "l1", "name": "L", "node_id": "bad\nnode"}},
		{http.MethodPatch, "/api/v2/security/lapi/l1", map[string]any{"actor": "spoof"}},
		{http.MethodPatch, "/api/v2/security/lapi/l1", map[string]any{"node_id": "bad\nnode"}},
		{http.MethodPost, "/api/v2/security/fim", map[string]any{"id": "f1", "actor": "spoof"}},
		{http.MethodPut, "/api/v2/security/fim/f1", map[string]any{"id": "other"}},
		{http.MethodPost, "/api/v2/security/fim/f1/evaluate", "null"},
		{http.MethodPost, "/api/v2/security/blocklist", map[string]any{"entry_id": "b1", "actor": "spoof"}},
		{http.MethodPost, "/api/v2/security/blocklist", map[string]any{"entry_id": "b1", "tenant_id": "t2"}},
		{http.MethodPut, "/api/v2/security/blocklist/b1", map[string]any{"entry_id": "other"}},
		{http.MethodPut, "/api/v2/security/blocklist/b1", map[string]any{"id": "other"}},
		{http.MethodDelete, "/api/v2/security/blocklist/b1?approval_id=apr-1", map[string]any{"approval_id": "apr-2"}},
		{http.MethodDelete, "/api/v2/security/blocklist/b1?approval_id=bad%0aapr", map[string]any{}},
		{http.MethodDelete, "/api/v2/security/blocklist/b1", map[string]any{"approval_id": "bad\napr"}},
		{http.MethodDelete, "/api/v2/security/blocklist/b1", map[string]any{"approval_id": strings.Repeat("a", 129)}},
		{http.MethodPost, "/api/v2/security/intrusion/evaluate", map[string]any{"actor": "spoof"}},
		{http.MethodPost, "/api/v2/security/intrusion/evaluate", map[string]any{"node_id": "bad\nnode"}},
		{http.MethodPost, "/api/v2/security/anomalies", map[string]any{"source": "spoof"}},
		{http.MethodPost, "/api/v2/security/anomalies", map[string]any{"topic": "core.node\nanomaly"}},
		{http.MethodPost, "/api/v2/security/scores/evaluate", map[string]any{"tenant_id": "t2"}},
		{http.MethodPost, "/api/v2/security/scores/evaluate", map[string]any{"project_id": "proj-1", "node_id": "bad\nnode"}},
		{http.MethodDelete, "/api/v2/security/lapi/l1", "null"},
		{http.MethodDelete, "/api/v2/security/lapi/l1", `{} {}`},
		{http.MethodPost, "/api/v2/security/lapi/l1/probe", "null"},
		{http.MethodPost, "/api/v2/security/findings/f1/resolve", "null"},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, tc.body, adminC, hdrs)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("%s %s %v = %d %s, want 400", tc.method, tc.path, tc.body, r.Code, r.Body.String())
		}
	}

	// Control chars and invalid query params -> 400.
	for _, q := range []string{
		"/api/v2/security/status?node_id=bad%0anode",
		"/api/v2/security/lapi?limit=0",
		"/api/v2/security/lapi?limit=501",
		"/api/v2/security/lapi?limit=abc",
		"/api/v2/security/fim?project_id=proj%0a1",
		"/api/v2/security/blocklist?status=applied%0a",
		"/api/v2/security/findings?category=intrusion%0a",
		"/api/v2/security/scores?limit=-1",
		"/api/v2/security/lapi/bad%0aid",
		"/api/v2/security/fim/bad%0aid",
		"/api/v2/security/blocklist/bad%0aid",
	} {
		if r := env.h.doJSON(t, http.MethodGet, q, nil, opC, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", q, r.Code, r.Body.String())
		}
	}

	// Anti-lockout guard returns 422 specific message via HTTP.
	rAnti := env.h.doJSON(t, http.MethodPost, "/api/v2/security/blocklist", map[string]any{
		"entry_id": "bl-loop", "project_id": "proj-1", "node_id": "node-1",
		"cidr_or_ip": "127.0.0.1", "protocol": "tcp", "port": 443, "approval_id": "apr-1",
	}, adminC, hdrs)
	if rAnti.Code != http.StatusUnprocessableEntity || !strings.Contains(rAnti.Body.String(), "security anti-lockout guard blocked target") {
		t.Fatalf("anti-lockout blocklist = %d %s, want 422 anti-lockout message", rAnti.Code, rAnti.Body.String())
	}

	// Oversized body (> 1 MiB) -> 413 Request Entity Too Large.
	bigBody := bytes.NewReader(append([]byte(`{"project_id":"`), append(bytes.Repeat([]byte("a"), maxJSONBytes+64), []byte(`"}`)...)...))
	req := httptest.NewRequest(http.MethodPost, "/api/v2/security/scores/evaluate", bigBody)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeaderName, adminCSRF)
	req.AddCookie(adminC)
	rec := httptest.NewRecorder()
	env.h.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d %s, want 413", rec.Code, rec.Body.String())
	}

	rawReq := httptest.NewRequest(http.MethodPost, "/api/v2/security/scores/evaluate", bytes.NewReader(bytes.Repeat([]byte("x"), maxJSONBytes+10)))
	var dummy struct{}
	if err := decodeSecurityJSON(rawReq, &dummy, false); !errors.Is(err, errSecurityBodyTooLarge) {
		t.Fatalf("decodeSecurityJSON oversize = %v, want errSecurityBodyTooLarge", err)
	}

	// Nil Security service -> 503 on exact and subpath routes.
	env.h.server.deps.Security = nil
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/security"},
		{http.MethodGet, "/api/v2/security/status"},
		{http.MethodGet, "/api/v2/security/lapi"},
		{http.MethodPost, "/api/v2/security/blocklist"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, hdrs); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil Security %s %s = %d, want 503", tc.method, tc.path, r.Code)
		}
	}

	// Exhaustive writeSecurityError mapping check + static zero-leak check.
	for _, tc := range []struct {
		err     error
		want    int
		wantSub string
	}{
		{errSecurityBodyTooLarge, http.StatusRequestEntityTooLarge, "request body too large"},
		{securitysvc.ErrInvalidInput, http.StatusBadRequest, "invalid security request input"},
		{securitysvc.ErrNotFound, http.StatusNotFound, "security resource not found"},
		{securitysvc.ErrApprovalRequired, http.StatusConflict, "approval required for TIER_3_SUPERVISED security operation"},
		{securitysvc.ErrConflict, http.StatusConflict, "security resource conflict"},
		{securitysvc.ErrCapacityExceeded, http.StatusConflict, "security resource limit reached"},
		{fmt.Errorf("%w: anti_lockout_protected_port", securitysvc.ErrValidationFailed), http.StatusUnprocessableEntity, "security anti-lockout guard blocked target"},
		{securitysvc.ErrValidationFailed, http.StatusUnprocessableEntity, "security validation failed"},
		{securitysvc.ErrModuleUnavailable, http.StatusServiceUnavailable, "security module unavailable"},
		{securitysvc.ErrApplierUnavailable, http.StatusServiceUnavailable, "security applier unavailable"},
		{securitysvc.ErrCheckpointUnavailable, http.StatusServiceUnavailable, "pre-flight checkpoint unavailable"},
		{securitysvc.ErrVaultUnavailable, http.StatusServiceUnavailable, "security vault credentials unavailable"},
		{securitysvc.ErrApplierFailed, http.StatusBadGateway, "security applier operation failed"},
		{errors.New("raw internal secret"), http.StatusInternalServerError, "internal server error"},
	} {
		w := newSilentRecorder()
		writeSecurityError(w, tc.err)
		if w.code != tc.want || !strings.Contains(w.body.String(), tc.wantSub) || strings.Contains(w.body.String(), "raw internal secret") {
			t.Fatalf("writeSecurityError(%v) = %d %s, want %d %q", tc.err, w.code, w.body.String(), tc.want, tc.wantSub)
		}
	}
}

type delayingSecurityCaller struct {
	inner securitysvc.ModuleCaller
	delay time.Duration
}

func (c delayingSecurityCaller) GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error) {
	return c.inner.GetModule(ctx, name)
}

func (c delayingSecurityCaller) CallJSONWithTimeout(ctx context.Context, module, method, path string, reqBody, dst any, timeout time.Duration) error {
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
	return c.inner.CallJSONWithTimeout(ctx, module, method, path, reqBody, dst, timeout)
}

func TestSecurityMutationsExtendServerDeadlines(t *testing.T) {
	const simulatedDelay = 120 * time.Millisecond
	const serverTimeout = 50 * time.Millisecond

	for _, mode := range []string{"standalone", "frontdoor"} {
		t.Run(mode, func(t *testing.T) {
			env := newSecurityAPITestEnv(t)
			ob, err := events.New(env.h.store, events.Config{Now: func() time.Time { return env.h.now }})
			if err != nil {
				t.Fatal(err)
			}
			svc, err := securitysvc.New(securitysvc.Config{
				Store:                 env.h.store,
				Audit:                 env.h.audit,
				Outbox:                ob,
				ModuleCaller:          delayingSecurityCaller{inner: env.caller, delay: simulatedDelay},
				Secrets:               env.vault,
				Checkpoints:           env.cp,
				Applier:               env.app,
				AllowLoopbackLAPIHTTP: true,
				Now:                   func() time.Time { return env.h.now },
			})
			if err != nil {
				t.Fatal(err)
			}
			env.h.server.deps.Security = svc
			env.h.server.securityMutationTimeoutOverride = 500 * time.Millisecond

			adminC, adminCSRF, _, _ := bootstrapAdminAndOperator(t, env.h)
			var handler http.Handler = env.h.server.Handler()
			if mode == "frontdoor" {
				fd, fdErr := frontdoor.New(frontdoor.Config{
					CoreHandler: handler,
					Auth:        env.h.auth,
					DataDir:     env.h.store.DataDir(),
				})
				if fdErr != nil {
					t.Fatal(fdErr)
				}
				handler = fd
			}

			srv := httptest.NewUnstartedServer(handler)
			srv.Config.ReadTimeout = serverTimeout
			srv.Config.WriteTimeout = serverTimeout
			srv.Start()
			t.Cleanup(srv.Close)

			client := &http.Client{Timeout: 5 * time.Second}
			postJSON := func(path string, payload any) (int, []byte) {
				t.Helper()
				raw, _ := json.Marshal(payload)
				req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(raw))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(auth.CSRFHeaderName, adminCSRF)
				req.AddCookie(adminC)
				resp, doErr := client.Do(req)
				if doErr != nil {
					t.Fatalf("POST %s failed: %v", path, doErr)
				}
				defer resp.Body.Close()
				body, readErr := io.ReadAll(resp.Body)
				if readErr != nil {
					t.Fatalf("POST %s read failed: %v", path, readErr)
				}
				return resp.StatusCode, body
			}

			code, body := postJSON("/api/v2/security/blocklist", map[string]any{
				"entry_id": "bl-slow", "project_id": "proj-1", "node_id": "local-node",
				"cidr_or_ip": "203.0.113.20", "protocol": "tcp", "port": 443, "approval_id": "apr-slow",
			})
			if code != http.StatusOK || !strings.Contains(string(body), `"mode":"shadow"`) {
				t.Fatalf("slow blocklist POST = %d %s, want 200 shadow", code, string(body))
			}

			code, body = postJSON("/api/v2/security/scores/evaluate", map[string]any{
				"project_id": "proj-1", "node_id": "local-node",
			})
			if code != http.StatusOK || !strings.Contains(string(body), `"mode":"shadow"`) {
				t.Fatalf("slow score evaluate = %d %s, want 200 shadow", code, string(body))
			}
		})
	}
}

func TestSecurityHandlersErrorAndNotFoundBranches(t *testing.T) {
	env := newSecurityAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Non-existent IDs return 404 on GET/PATCH/DELETE/probe/evaluate/resolve.
	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, "/api/v2/security/lapi/missing-1", nil, http.StatusNotFound},
		{http.MethodPatch, "/api/v2/security/lapi/missing-1", map[string]any{"name": "X"}, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/security/lapi/missing-1", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v2/security/lapi/missing-1/probe", map[string]any{}, http.StatusNotFound},
		{http.MethodGet, "/api/v2/security/fim/missing-1", nil, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/security/fim/missing-1", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v2/security/fim/missing-1/evaluate", map[string]any{"observed": []any{}}, http.StatusNotFound},
		{http.MethodGet, "/api/v2/security/blocklist/missing-1", nil, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/security/blocklist/missing-1", map[string]any{"approval_id": "apr-1"}, http.StatusNotFound},
		{http.MethodPost, "/api/v2/security/findings/missing-1/resolve", map[string]any{}, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/security/findings/missing-1", nil, http.StatusNotFound},
		{http.MethodDelete, "/api/v2/security/scores/missing-1", nil, http.StatusNotFound},
		// Control chars on path IDs -> 400.
		{http.MethodPatch, "/api/v2/security/lapi/bad%0aid", map[string]any{"name": "X"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/lapi/bad%0aid/probe", map[string]any{}, http.StatusBadRequest},
		{http.MethodDelete, "/api/v2/security/lapi/bad%0aid", nil, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/fim/bad%0aid/evaluate", map[string]any{"observed": []any{}}, http.StatusBadRequest},
		{http.MethodDelete, "/api/v2/security/blocklist/bad%0aid", map[string]any{}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/findings/bad%0aid/resolve", map[string]any{}, http.StatusBadRequest},
		// Invalid payloads reaching service error paths -> 400.
		{http.MethodPost, "/api/v2/security/lapi", map[string]any{"id": "bad id", "name": "L"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/fim", map[string]any{"id": "bad id", "project_id": "proj-1", "name": "F"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/anomalies", map[string]any{"topic": "bad.topic", "project_id": "proj-1"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/scores/evaluate", map[string]any{"project_id": "bad proj"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/security/intrusion/evaluate", map[string]any{"project_id": "bad proj"}, http.StatusBadRequest},
		// Module unavailable on evaluate endpoints -> 503.
		{http.MethodPost, "/api/v2/security/lapi", map[string]any{"id": "lapi-c", "name": "L", "base_url": "https://lapi.example.test", "auth_scheme": "none", "enabled": true}, http.StatusCreated},
	} {
		cookies := adminC
		reqHdrs := hdrs
		if tc.method == http.MethodGet {
			cookies = opC
			reqHdrs = nil
		}
		if r := env.h.doJSON(t, tc.method, tc.path, tc.body, cookies, reqHdrs); r.Code != tc.want {
			t.Fatalf("%s %s = %d %s, want %d", tc.method, tc.path, r.Code, r.Body.String(), tc.want)
		}
	}

	// ClearCredentials pointer branch on PATCH LAPI.
	if r := env.h.doJSON(t, http.MethodPatch, "/api/v2/security/lapi/lapi-c", map[string]any{"clear_credentials": true}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("patch lapi clear_credentials = %d %s", r.Code, r.Body.String())
	}

	// Module offline -> 503 on probe/fim eval/intrusion eval/score eval.
	env.caller.setAvailable(false)
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/api/v2/security/lapi/lapi-c/probe", map[string]any{}},
		{"/api/v2/security/fim/missing-1/evaluate", map[string]any{"observed": []any{}}},
		{"/api/v2/security/intrusion/evaluate", map[string]any{"project_id": "proj-1", "node_id": "node-1", "events": []any{}}},
		{"/api/v2/security/scores/evaluate", map[string]any{"project_id": "proj-1", "node_id": "node-1"}},
	} {
		if r := env.h.doJSON(t, http.MethodPost, tc.path, tc.body, adminC, hdrs); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline POST %s = %d %s, want 503", tc.path, r.Code, r.Body.String())
		}
	}

	// Direct decodeSecurityJSON nil-body and allowEmpty=false checks + limit control char.
	nilReq := httptest.NewRequest(http.MethodPost, "/api/v2/security/scores/evaluate", nil)
	var dst struct{}
	if err := decodeSecurityJSON(nilReq, &dst, false); !errors.Is(err, securitysvc.ErrInvalidInput) {
		t.Fatalf("decodeSecurityJSON nil allowEmpty=false = %v", err)
	}
	if err := decodeSecurityJSON(nilReq, &dst, true); err != nil {
		t.Fatalf("decodeSecurityJSON nil allowEmpty=true = %v", err)
	}
	if _, err := parseSecurityQueryLimit("1\n0"); !errors.Is(err, securitysvc.ErrInvalidInput) {
		t.Fatalf("parseSecurityQueryLimit control char = %v", err)
	}
}

func TestSecurityHandlersHardeningMCPQueryAndAuthAllow(t *testing.T) {
	env := newSecurityAPITestEnv(t)
	adminC, adminCSRF, opC, opCSRF := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// [LOW-02] MCP / Bearer headers are rejected with 401 with or without a valid admin cookie.
	for _, mh := range []map[string]string{
		{"X-Synapse-MCP-Key": "syn_mcp_fake_key"},
		{"Authorization": "Bearer syn_mcp_fake_tok"},
	} {
		for _, ck := range []*http.Cookie{nil, adminC} {
			if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security", nil, ck, mh); r.Code != http.StatusUnauthorized {
				t.Fatalf("MCP/Bearer %v ck=%v /security = %d, want 401", mh, ck != nil, r.Code)
			}
			if r := env.h.doJSON(t, http.MethodGet, "/api/v2/security/status", nil, ck, mh); r.Code != http.StatusUnauthorized {
				t.Fatalf("MCP/Bearer %v ck=%v /status = %d, want 401", mh, ck != nil, r.Code)
			}
		}
	}

	// [LOW-05] Unauthenticated 405 returns 401 without disclosing Allow header; authenticated operator gets 405 with Allow.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security", map[string]any{}, nil, nil); r.Code != http.StatusUnauthorized || r.Header().Get("Allow") != "" {
		t.Fatalf("unauth POST /security = %d Allow=%q, want 401 empty Allow", r.Code, r.Header().Get("Allow"))
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/findings", nil, opC, map[string]string{auth.CSRFHeaderName: opCSRF}); r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("op DELETE /findings = %d Allow=%q, want 405 GET", r.Code, r.Header().Get("Allow"))
	}

	// [MEDIUM-04] Strict query validation: duplicate keys, malformed escapes, blank approval_id, bad status node_id.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/security/status?node_id=bad/node"},
		{http.MethodGet, "/api/v2/security/status?node_id=a..b"},
		{http.MethodGet, "/api/v2/security/status?node_id=a&node_id=b"},
		{http.MethodGet, "/api/v2/security/lapi?limit=1&limit=2"},
		{http.MethodGet, "/api/v2/security/lapi?node_id=%ZZ"},
		{http.MethodDelete, "/api/v2/security/blocklist/b1?approval_id=a&approval_id=b"},
		{http.MethodDelete, "/api/v2/security/blocklist/b1?approval_id=bad%ZZ"},
		{http.MethodDelete, "/api/v2/security/blocklist/b1?approval_id=%20"},
		{http.MethodDelete, "/api/v2/security/blocklist/b1?approval_id=" + strings.Repeat("x", maxSecurityApprovalLen+1)},
	} {
		ck, reqH := adminC, hdrs
		if tc.method == http.MethodGet {
			ck, reqH = opC, nil
		}
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, ck, reqH); r.Code != http.StatusBadRequest {
			t.Fatalf("%s %s = %d %s, want 400", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// DELETE applied blocklist without approval_id -> 409.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/security/blocklist", map[string]any{
		"entry_id": "bl-noapr", "project_id": "proj-1", "node_id": "node-1",
		"cidr_or_ip": "203.0.113.25", "protocol": "tcp", "port": 443, "approval_id": "apr-1",
	}, adminC, hdrs); r.Code != http.StatusOK {
		t.Fatalf("seed bl-noapr = %d %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodDelete, "/api/v2/security/blocklist/bl-noapr", nil, adminC, hdrs); r.Code != http.StatusConflict {
		t.Fatalf("delete bl-noapr without approval = %d %s, want 409", r.Code, r.Body.String())
	}
}
