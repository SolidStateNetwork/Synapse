package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestResolveInternalTokenFileGenerationAndValidation(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("SYNAPSE_INTERNAL_TOKEN", "")

	tok1, err := resolveInternalToken(tmpDir)
	if err != nil {
		t.Fatalf("resolveInternalToken auto-generate failed: %v", err)
	}
	if len(tok1) < MinInternalTokenLength {
		t.Fatalf("expected generated token >= %d chars, got %d", MinInternalTokenLength, len(tok1))
	}

	tokenPath := filepath.Join(tmpDir, InternalTokenFilename)
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("expected token file at %s: %v", tokenPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on %s, got %o", tokenPath, info.Mode().Perm())
	}

	// Second call reloads the persisted token deterministically
	tok2, err := resolveInternalToken(tmpDir)
	if err != nil || tok2 != tok1 {
		t.Fatalf("expected idempotent token reload (%q), got %q (%v)", tok1, tok2, err)
	}

	// Weak env override (< 32 chars) must fail closed across resolveInternalToken and initGatewayRuntime
	t.Setenv("SYNAPSE_INTERNAL_TOKEN", "too-short-secret")
	if _, err := resolveInternalToken(tmpDir); err == nil {
		t.Fatalf("expected error for short SYNAPSE_INTERNAL_TOKEN")
	}
	if _, _, _, _, _, _, err := initGatewayRuntime(false); err == nil {
		t.Fatalf("expected initGatewayRuntime to fail when SYNAPSE_INTERNAL_TOKEN is invalid")
	}

	// Empty dataDir without env override must fail closed
	t.Setenv("SYNAPSE_INTERNAL_TOKEN", "")
	if _, err := resolveInternalToken(""); err == nil {
		t.Fatalf("expected error when dataDir is empty")
	}

	// Weak persisted file (< 32 chars) must also fail closed
	t.Setenv("SYNAPSE_INTERNAL_TOKEN", "")
	badDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badDir, InternalTokenFilename), []byte("short\n"), 0o600)
	if _, err := resolveInternalToken(badDir); err == nil {
		t.Fatalf("expected error for short persisted internal token file")
	}

	// Valid env override (>= 32 chars) takes precedence over file
	validEnv := "env-override-internal-token-32chars-minimum-ok"
	t.Setenv("SYNAPSE_INTERNAL_TOKEN", validEnv)
	tokEnv, err := resolveInternalToken(tmpDir)
	if err != nil || tokEnv != validEnv {
		t.Fatalf("expected env override %q, got %q (%v)", validEnv, tokEnv, err)
	}
}

func TestConstantTimeTokenEqual(t *testing.T) {
	secret := "synapse-internal-secret-token-value-0123456789"
	if !constantTimeTokenEqual(secret, secret) {
		t.Fatalf("expected identical tokens to match")
	}
	for _, bad := range []string{"", "wrong", secret + "x", secret[:len(secret)-1], strings.ToUpper(secret)} {
		if constantTimeTokenEqual(secret, bad) {
			t.Fatalf("expected mismatch for candidate %q", bad)
		}
	}
	if constantTimeTokenEqual("", "") {
		t.Fatalf("expected empty expected token to return false")
	}
}

func TestControlMuxRejectsUnauthenticatedAndWildcardCORSRemoved(t *testing.T) {
	controlHandler, enrollHandler, internalToken, _, _ := setupDualTestGateway(t)

	// Default bind addresses must isolate control on 127.0.0.1:8082 and public enrollment on :8081
	t.Setenv("SYNAPSE_GATEWAY_HTTP_ADDR", "")
	t.Setenv("SYNAPSE_ENROLL_HTTP_ADDR", "")
	rt, err := initGatewayRuntimeConfig(false)
	if err != nil {
		t.Fatalf("initGatewayRuntimeConfig: %v", err)
	}
	if rt.controlAddr != "127.0.0.1:8082" {
		t.Fatalf("expected default control bind 127.0.0.1:8082, got %q", rt.controlAddr)
	}
	if rt.enrollAddr != ":8081" {
		t.Fatalf("expected default enrollment bind :8081, got %q", rt.enrollAddr)
	}
	ctrlSrv, enrollSrv := buildGatewayHTTPServers(rt, time.Now())
	if ctrlSrv == nil || enrollSrv == nil || ctrlSrv.Addr != "127.0.0.1:8082" || enrollSrv.Addr != ":8081" {
		t.Fatalf("unexpected gateway HTTP servers: ctrl=%v enroll=%v", ctrlSrv, enrollSrv)
	}

	protectedRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/tokens", ""},
		{http.MethodPost, "/api/v1/tokens", `{"tier":"TIER_2_WORKSPACE_JAIL"}`},
		{http.MethodPost, "/api/v1/rpc/pty", `{"node_id":"n1","command":"id"}`},
		{http.MethodPost, "/api/v1/rpc/fs", `{"node_id":"n1","operation":"LIST_DIR","path":"."}`},
		{http.MethodGet, "/api/v1/pty/stream?node_id=n1&project_id=p1", ""},
		{http.MethodPost, "/api/v1/pty/stream?node_id=n1&project_id=p1", `{"type":"input"}`},
		{http.MethodGet, "/api/v1/nodes", ""},
		{http.MethodPost, "/api/v1/nodes/health-targets", `{"node_id":"n1","targets":[]}`},
		{http.MethodGet, "/api/v1/nodes/revoke", ""},
		{http.MethodPost, "/api/v1/nodes/revoke", `{"node_id":"n1"}`},
		{http.MethodGet, "/api/v1/crl", ""},
		{http.MethodGet, "/api/v1/debug", ""},
		{http.MethodPost, "/api/v1/debug", `{"action":"ping_nodes"}`},
		{http.MethodGet, "/preview/proj-1/node-1/3000/", ""},
	}

	for _, tc := range protectedRoutes {
		// 1. Without auth header -> 401 on Control Mux, zero wildcard CORS
		reqNoAuth := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		recNoAuth := httptest.NewRecorder()
		controlHandler.ServeHTTP(recNoAuth, reqNoAuth)
		if recNoAuth.Code != http.StatusUnauthorized {
			t.Fatalf("control mux %s %s without auth: expected 401, got %d", tc.method, tc.path, recNoAuth.Code)
		}
		if cors := recNoAuth.Header().Get("Access-Control-Allow-Origin"); cors != "" {
			t.Fatalf("expected Access-Control-Allow-Origin removed, got %q on %s", cors, tc.path)
		}

		// 2. With wrong Bearer token -> 401 on Control Mux
		reqWrong := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		reqWrong.Header.Set("Authorization", "Bearer wrong-token-value-that-is-at-least-32-chars")
		recWrong := httptest.NewRecorder()
		controlHandler.ServeHTTP(recWrong, reqWrong)
		if recWrong.Code != http.StatusUnauthorized {
			t.Fatalf("control mux %s %s wrong token: expected 401, got %d", tc.method, tc.path, recWrong.Code)
		}

		// 3. On Public Enrollment Mux (:8081) -> 404 even WITH valid internal token!
		reqPub := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		reqPub.Header.Set("Authorization", "Bearer "+internalToken)
		recPub := httptest.NewRecorder()
		enrollHandler.ServeHTTP(recPub, reqPub)
		if recPub.Code != http.StatusNotFound {
			t.Fatalf("enrollment mux (:8081) %s %s must not be exposed (expected 404, got %d)", tc.method, tc.path, recPub.Code)
		}
		if cors := recPub.Header().Get("Access-Control-Allow-Origin"); cors != "" {
			t.Fatalf("expected no wildcard CORS on enrollment mux, got %q", cors)
		}
	}

	// 4. Allowed path on Control Mux with X-Synapse-Internal-Token & Bearer header
	reqValidHdr := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
	reqValidHdr.Header.Set("X-Synapse-Internal-Token", internalToken)
	recValidHdr := httptest.NewRecorder()
	controlHandler.ServeHTTP(recValidHdr, reqValidHdr)
	if recValidHdr.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/v1/nodes with X-Synapse-Internal-Token, got %d", recValidHdr.Code)
	}

	// 5. Public Enrollment Mux (:8081) still serves /healthz and /install.sh without internal token
	for _, pubPath := range []string{"/healthz", "/install.sh"} {
		rec := httptest.NewRecorder()
		enrollHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, pubPath, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on public enrollment path %s, got %d", pubPath, rec.Code)
		}
	}

	// 6. R24: /metrics is disabled (404) by default when SYNAPSE_METRICS_TOKEN is unset
	t.Setenv("SYNAPSE_METRICS_TOKEN", "")
	for _, h := range []http.Handler{enrollHandler, controlHandler} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 on /metrics when SYNAPSE_METRICS_TOKEN is unset, got %d", rec.Code)
		}
	}
}
