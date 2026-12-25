package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/frontdoor"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestEdgeHandlersValidationSpoof413AndErrors(t *testing.T) {
	env := newEdgeAPITestEnv(t)
	adminC, adminCSRF, opC, _ := bootstrapAdminAndOperator(t, env.h)
	hdrs := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// Seed one adapter, route, dns, cert for ID mismatch / control char / PATCH checks.
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/edge/adapters", map[string]any{
		"id": "ad-val", "name": "Val Adapter", "kind": "traefik",
		"base_url": "https://val.example.test", "auth_scheme": "none", "enabled": true,
	}, adminC, hdrs); r.Code != http.StatusCreated {
		t.Fatalf("seed adapter = %d %s", r.Code, r.Body.String())
	}

	// Spoofed identity/tenant/legacy_path/source, unknown fields, immutable PATCH id/kind, PUT ID mismatch, null, trailing tokens -> 400.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v2/edge/adapters", map[string]any{"id": "x1", "name": "X", "kind": "traefik", "base_url": "https://x.example.test", "actor": "spoof"}},
		{http.MethodPost, "/api/v2/edge/adapters", map[string]any{"id": "x1", "name": "X", "kind": "traefik", "base_url": "https://x.example.test", "tenant_id": "t2"}},
		{http.MethodPost, "/api/v2/edge/adapters", map[string]any{"id": "x1", "name": "X", "kind": "traefik", "node_id": "bad\nnode", "base_url": "https://x.example.test"}},
		{http.MethodPatch, "/api/v2/edge/adapters/ad-val", map[string]any{"id": "other"}},
		{http.MethodPatch, "/api/v2/edge/adapters/ad-val", map[string]any{"kind": "adguard"}},
		{http.MethodPatch, "/api/v2/edge/adapters/ad-val", map[string]any{"actor": "spoof"}},
		{http.MethodPatch, "/api/v2/edge/adapters/ad-val", map[string]any{"tenant_id": "t2"}},
		{http.MethodPatch, "/api/v2/edge/adapters/ad-val", map[string]any{"node_id": "bad\nnode"}},
		{http.MethodPost, "/api/v2/edge/routes", map[string]any{"route_id": "r1", "actor": "spoof"}},
		{http.MethodPost, "/api/v2/edge/routes", map[string]any{"route_id": "r1", "tenant_id": "t2"}},
		{http.MethodPut, "/api/v2/edge/routes/r1", map[string]any{"route_id": "other", "project_id": "proj-1", "domain": "a.example.test", "upstream_service": "web", "upstream_port": 8080}},
		{http.MethodPut, "/api/v2/edge/routes/r1", map[string]any{"id": "other", "project_id": "proj-1", "domain": "a.example.test", "upstream_service": "web", "upstream_port": 8080}},
		{http.MethodDelete, "/api/v2/edge/routes/r1", map[string]any{"approval_id": "bad\napr"}},
		{http.MethodDelete, "/api/v2/edge/routes/r1", map[string]any{"approval_id": strings.Repeat("a", 129)}},
		{http.MethodPost, "/api/v2/edge/dns", map[string]any{"record_id": "d1", "actor": "spoof"}},
		{http.MethodPut, "/api/v2/edge/dns/d1", map[string]any{"record_id": "other"}},
		{http.MethodPut, "/api/v2/edge/dns/d1", map[string]any{"id": "other"}},
		{http.MethodDelete, "/api/v2/edge/dns/d1", map[string]any{"approval_id": "bad\napr"}},
		{http.MethodDelete, "/api/v2/edge/dns/d1", map[string]any{"approval_id": strings.Repeat("a", 129)}},
		{http.MethodPost, "/api/v2/edge/certificates", map[string]any{"id": "c1", "source": "health_event"}},
		{http.MethodPost, "/api/v2/edge/certificates", map[string]any{"id": "c1", "actor": "spoof"}},
		{http.MethodPost, "/api/v2/edge/certificates", map[string]any{"id": "c1", "tenant_id": "t2"}},
		{http.MethodPut, "/api/v2/edge/certificates/c1", map[string]any{"id": "other"}},
		{http.MethodPut, "/api/v2/edge/certificates/c1", map[string]any{"source": "health_event"}},
		{http.MethodPost, "/api/v2/edge/import-legacy", map[string]any{"project_id": "proj-1", "legacy_path": "/etc/passwd"}},
		{http.MethodPost, "/api/v2/edge/adapters", map[string]any{"id": "x1", "name": "X", "kind": "traefik", "node_id": "../../bad", "base_url": "https://x.example.test"}},
		{http.MethodPatch, "/api/v2/edge/adapters/ad-val", map[string]any{"node_id": "../../bad"}},
		{http.MethodPost, "/api/v2/edge/certificates", map[string]any{"id": "evaluate", "domain": "a.example.test", "not_after": "2027-01-01T00:00:00Z"}},
		{http.MethodPost, "/api/v2/edge/certificates", map[string]any{"id": "c1", "project_id": strings.Repeat("p", 65), "domain": "a.example.test", "not_after": "2027-01-01T00:00:00Z"}},
		{http.MethodPost, "/api/v2/edge/certificates", map[string]any{"id": "c1", "monitor_id": strings.Repeat("m", 65), "domain": "a.example.test", "not_after": "2027-01-01T00:00:00Z"}},
		{http.MethodPost, "/api/v2/edge/import-legacy", map[string]any{"project_id": "proj-1", "actor": "spoof"}},
		{http.MethodDelete, "/api/v2/edge/adapters/ad-val", "null"},
		{http.MethodDelete, "/api/v2/edge/adapters/ad-val", `{} {}`},
		{http.MethodPost, "/api/v2/edge/certificates/evaluate", "null"},
		{http.MethodPost, "/api/v2/edge/certificates/c1/renew", "null"},
	} {
		r := env.h.doJSON(t, tc.method, tc.path, tc.body, adminC, hdrs)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("%s %s %v = %d %s, want 400", tc.method, tc.path, tc.body, r.Code, r.Body.String())
		}
	}

	// Control chars and invalid query params -> 400.
	for _, q := range []string{
		"/api/v2/edge/status?node_id=bad%0anode",
		"/api/v2/edge/adapters?kind=traefik%0a",
		"/api/v2/edge/adapters?limit=0",
		"/api/v2/edge/adapters?limit=501",
		"/api/v2/edge/adapters?limit=abc",
		"/api/v2/edge/routes?project_id=proj%0a1",
		"/api/v2/edge/routes?limit=-1",
		"/api/v2/edge/dns?zone=example%0a.test",
		"/api/v2/edge/dns?limit=999",
		"/api/v2/edge/certificates?state=healthy%0a",
		"/api/v2/edge/certificates?limit=0",
		"/api/v2/edge/adapters/ad%0aval",
	} {
		if r := env.h.doJSON(t, http.MethodGet, q, nil, opC, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", q, r.Code, r.Body.String())
		}
	}

	// Oversized body (> 1 MiB) -> 413 Request Entity Too Large.
	bigBody := bytes.NewReader(append([]byte(`{"project_id":"`), append(bytes.Repeat([]byte("a"), maxJSONBytes+64), []byte(`"}`)...)...))
	req := httptest.NewRequest(http.MethodPost, "/api/v2/edge/import-legacy", bigBody)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.CSRFHeaderName, adminCSRF)
	req.AddCookie(adminC)
	rec := httptest.NewRecorder()
	env.h.server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d %s, want 413", rec.Code, rec.Body.String())
	}

	// Direct decodeEdgeJSON oversized raw read without MaxBytesReader -> 413.
	rawReq := httptest.NewRequest(http.MethodPost, "/api/v2/edge/import-legacy", bytes.NewReader(bytes.Repeat([]byte("x"), maxJSONBytes+10)))
	var dummy struct{}
	if err := decodeEdgeJSON(rawReq, &dummy, false); !errors.Is(err, errEdgeBodyTooLarge) {
		t.Fatalf("decodeEdgeJSON oversize = %v, want errEdgeBodyTooLarge", err)
	}

	// Nil Edge service -> 503 on exact and subpath routes.
	env.h.server.deps.Edge = nil
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v2/edge"},
		{http.MethodGet, "/api/v2/edge/status"},
		{http.MethodGet, "/api/v2/edge/adapters"},
		{http.MethodPost, "/api/v2/edge/routes"},
	} {
		if r := env.h.doJSON(t, tc.method, tc.path, map[string]any{}, adminC, hdrs); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil Edge %s %s = %d, want 503", tc.method, tc.path, r.Code)
		}
	}

	// Exhaustive writeEdgeError mapping check + unknown raw error zero-leak check.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{errEdgeBodyTooLarge, http.StatusRequestEntityTooLarge},
		{edgesvc.ErrInvalidInput, http.StatusBadRequest},
		{edgesvc.ErrNotFound, http.StatusNotFound},
		{edgesvc.ErrApprovalRequired, http.StatusConflict},
		{edgesvc.ErrConflict, http.StatusConflict},
		{edgesvc.ErrCapacityExceeded, http.StatusConflict},
		{edgesvc.ErrValidationFailed, http.StatusUnprocessableEntity},
		{edgesvc.ErrModuleUnavailable, http.StatusServiceUnavailable},
		{edgesvc.ErrApplierUnavailable, http.StatusServiceUnavailable},
		{edgesvc.ErrCheckpointUnavailable, http.StatusServiceUnavailable},
		{edgesvc.ErrVaultUnavailable, http.StatusServiceUnavailable},
		{edgesvc.ErrApplierFailed, http.StatusBadGateway},
		{errors.New("raw internal secret"), http.StatusBadGateway},
	} {
		w := newSilentRecorder()
		writeEdgeError(w, tc.err)
		if w.code != tc.want || strings.Contains(w.body.String(), "raw internal secret") {
			t.Fatalf("writeEdgeError(%v) = %d %s, want %d", tc.err, w.code, w.body.String(), tc.want)
		}
	}
}

type delayingEdgeCaller struct {
	inner edgesvc.ModuleCaller
	delay time.Duration
}

func (c delayingEdgeCaller) GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error) {
	return c.inner.GetModule(ctx, name)
}

func (c delayingEdgeCaller) CallJSONWithTimeout(ctx context.Context, module, method, path string, reqBody, dst any, timeout time.Duration) error {
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
	return c.inner.CallJSONWithTimeout(ctx, module, method, path, reqBody, dst, timeout)
}

func TestEdgeMutationsExtendServerDeadlines(t *testing.T) {
	const simulatedDelay = 120 * time.Millisecond
	const serverTimeout = 50 * time.Millisecond

	for _, mode := range []string{"standalone", "frontdoor"} {
		t.Run(mode, func(t *testing.T) {
			env := newEdgeAPITestEnv(t)
			ob, err := events.New(env.h.store, events.Config{Now: func() time.Time { return env.h.now }})
			if err != nil {
				t.Fatal(err)
			}
			svc, err := edgesvc.New(edgesvc.Config{
				Store:                    env.h.store,
				Audit:                    env.h.audit,
				Outbox:                   ob,
				ModuleCaller:             delayingEdgeCaller{inner: env.caller, delay: simulatedDelay},
				Secrets:                  env.vault,
				Checkpoints:              env.cp,
				Applier:                  env.app,
				DataDir:                  env.h.store.DataDir(),
				AllowLoopbackAdapterHTTP: true,
				Now:                      func() time.Time { return env.h.now },
			})
			if err != nil {
				t.Fatal(err)
			}
			env.h.server.deps.Edge = svc
			env.h.server.edgeMutationTimeoutOverride = 500 * time.Millisecond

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

			code, body := postJSON("/api/v2/edge/routes", map[string]any{
				"route_id": "rt-slow", "project_id": "proj-1", "domain": "slow.example.test",
				"upstream_service": "web", "upstream_port": 8080, "tls_mode": "internal_only",
			})
			if code != http.StatusOK || !strings.Contains(string(body), `"mode":"shadow"`) {
				t.Fatalf("slow route POST = %d %s, want 200 shadow", code, string(body))
			}

			code, body = postJSON("/api/v2/edge/dns", map[string]any{
				"record_id": "dns-slow", "project_id": "proj-1", "zone": "example.test",
				"name": "slow", "record_type": "A", "value": "192.0.2.10",
			})
			if code != http.StatusOK || !strings.Contains(string(body), `"mode":"shadow"`) {
				t.Fatalf("slow dns POST = %d %s, want 200 shadow", code, string(body))
			}

			code, body = postJSON("/api/v2/edge/certificates/evaluate", map[string]any{})
			if code != http.StatusOK || !strings.Contains(string(body), `"mode":"shadow"`) {
				t.Fatalf("slow cert evaluate = %d %s, want 200 shadow", code, string(body))
			}

			traefikSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"routers":{"total":1},"services":{"total":1}}`))
			}))
			defer traefikSrv.Close()
			code, body = postJSON("/api/v2/edge/adapters", map[string]any{
				"id": "ad-slow", "name": "Slow Traefik", "kind": "traefik",
				"base_url": traefikSrv.URL, "auth_scheme": "none", "enabled": true,
			})
			if code != http.StatusCreated {
				t.Fatalf("create ad-slow = %d %s, want 201", code, string(body))
			}
			code, body = postJSON("/api/v2/edge/adapters/ad-slow/probe", map[string]any{})
			if code != http.StatusOK || !strings.Contains(string(body), `"mode":"shadow"`) || !strings.Contains(string(body), `"last_reachable":true`) {
				t.Fatalf("slow adapter probe = %d %s, want 200 shadow reachable", code, string(body))
			}
		})
	}
}
