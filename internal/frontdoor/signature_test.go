package frontdoor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/ui"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const testInternalToken = "syn_internal_test_token_frontdoor_2026_abcdef0123456789"

type testHarness struct {
	dataDir    string
	authSvc    *auth.Service
	coreSrv    *api.Server
	signingKey []byte
}

func newTestHarness(t *testing.T, writeInternalToken bool) *testHarness {
	t.Helper()
	t.Setenv("SYNAPSE_MASTER_KEY", "frontdoor-test-master-key-2026-aes-256-gcm-ok")
	dataDir := t.TempDir()
	ctx := context.Background()

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatalf("OpenDataDir: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("audit.New: %v", err)
	}
	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatalf("vault.NewFromDataDir: %v", err)
	}
	authSvc, err := auth.NewService(ctx, st, v, aud, auth.Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("auth.NewService: %v", err)
	}
	coreSrv, err := api.NewServer(api.Dependencies{
		Store:   st,
		Audit:   aud,
		Auth:    authSvc,
		NodeHub: hub.NewHub(filepath.Join(dataDir, "projects")),
	})
	if err != nil {
		t.Fatalf("api.NewServer: %v", err)
	}

	var key []byte
	if writeInternalToken {
		tokPath := filepath.Join(dataDir, InternalTokenFilename)
		if err := os.WriteFile(tokPath, []byte(testInternalToken+"\n"), 0o600); err != nil {
			t.Fatalf("write internal token: %v", err)
		}
		key, err = LoadInternalTokenKey(dataDir)
		if err != nil {
			t.Fatalf("LoadInternalTokenKey: %v", err)
		}
	}
	return &testHarness{
		dataDir:    dataDir,
		authSvc:    authSvc,
		coreSrv:    coreSrv,
		signingKey: key,
	}
}

func (h *testHarness) bootstrapUsers(t *testing.T) (adminRes *auth.AuthResult, opRes *auth.AuthResult) {
	t.Helper()
	ctx := context.Background()
	tok, needed, err := h.authSvc.EnsureSetupToken(ctx)
	if err != nil || !needed {
		t.Fatalf("EnsureSetupToken: needed=%v err=%v", needed, err)
	}
	adminRes, err = h.authSvc.SetupInitialAdmin(ctx, auth.SetupRequest{
		SetupToken:       tok,
		AdminUsername:    "admin",
		AdminPassword:    "StrongAdminPass!2026",
		OperatorUsername: "operator",
		OperatorPassword: "StrongOperatorPass!2026",
		IPAddress:        "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("SetupInitialAdmin: %v", err)
	}
	opRes, err = h.authSvc.Login(ctx, auth.LoginRequest{
		Username:  "operator",
		Password:  "StrongOperatorPass!2026",
		IPAddress: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("Login operator: %v", err)
	}
	return adminRes, opRes
}

func TestSignatureDerivationWindowAndTampering(t *testing.T) {
	h := newTestHarness(t, false)
	if _, err := LoadInternalTokenKey(""); err == nil {
		t.Fatal("expected error for empty dataDir")
	}
	if _, err := LoadInternalTokenKey(h.dataDir); !errors.Is(err, ErrInternalTokenMissing) {
		t.Fatalf("expected ErrInternalTokenMissing, got %v", err)
	}
	shortPath := filepath.Join(h.dataDir, InternalTokenFilename)
	if err := os.WriteFile(shortPath, []byte("too-short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInternalTokenKey(h.dataDir); !errors.Is(err, ErrInternalTokenInvalid) {
		t.Fatalf("expected ErrInternalTokenInvalid, got %v", err)
	}

	key, err := DeriveSigningKey(testInternalToken)
	if err != nil {
		t.Fatalf("DeriveSigningKey: %v", err)
	}
	fixedNow := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ts := "1796979600"
	sig := SignRequest(key, "admin", "admin", ts, "POST", "/api/projects")

	hdr := http.Header{}
	hdr.Set(HeaderFDUser, "admin")
	hdr.Set(HeaderFDRole, "admin")
	hdr.Set(HeaderFDTs, ts)
	hdr.Set(HeaderFDSig, sig)

	user, role, err := VerifyRequestHeaders(key, hdr, "POST", "/api/projects", fixedNow)
	if err != nil || user != "admin" || role != "admin" {
		t.Fatalf("VerifyRequestHeaders valid case failed: user=%q role=%q err=%v", user, role, err)
	}

	cases := []struct {
		name   string
		mutate func(http.Header)
		method string
		path   string
		at     time.Time
		badKey []byte
	}{
		{"wrong path", func(_ http.Header) {}, "POST", "/api/tokens", fixedNow, key},
		{"wrong method", func(_ http.Header) {}, "GET", "/api/projects", fixedNow, key},
		{"expired +61s", func(_ http.Header) {}, "POST", "/api/projects", fixedNow.Add(61 * time.Second), key},
		{"future -61s", func(_ http.Header) {}, "POST", "/api/projects", fixedNow.Add(-61 * time.Second), key},
		{"tampered role", func(hd http.Header) { hd.Set(HeaderFDRole, "operator") }, "POST", "/api/projects", fixedNow, key},
		{"invalid role", func(hd http.Header) { hd.Set(HeaderFDRole, "superadmin") }, "POST", "/api/projects", fixedNow, key},
		{"pipe in user", func(hd http.Header) { hd.Set(HeaderFDUser, "ad|min") }, "POST", "/api/projects", fixedNow, key},
		{"non-numeric ts", func(hd http.Header) { hd.Set(HeaderFDTs, "abc") }, "POST", "/api/projects", fixedNow, key},
		{"non-hex sig", func(hd http.Header) { hd.Set(HeaderFDSig, "zzzz") }, "POST", "/api/projects", fixedNow, key},
		{"short key", func(_ http.Header) {}, "POST", "/api/projects", fixedNow, []byte("short")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := hdr.Clone()
			tc.mutate(cp)
			if _, _, vErr := VerifyRequestHeaders(tc.badKey, cp, tc.method, tc.path, tc.at); !errors.Is(vErr, ErrInvalidSignature) {
				t.Fatalf("case %q expected ErrInvalidSignature, got %v", tc.name, vErr)
			}
		})
	}
}

func TestStandaloneModeAndValidationErrors(t *testing.T) {
	h := newTestHarness(t, false)
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error when CoreHandler/Auth missing")
	}
	if _, err := New(Config{
		CoreHandler:  h.coreSrv.Handler(),
		Auth:         h.authSvc,
		DataDir:      h.dataDir,
		LegacyWebURL: "http://127.0.0.1:3000",
	}); !errors.Is(err, ErrInternalTokenMissing) {
		t.Fatalf("expected startup refusal when .synapse-internal.token missing, got %v", err)
	}
	if _, err := New(Config{
		CoreHandler:  h.coreSrv.Handler(),
		Auth:         h.authSvc,
		DataDir:      h.dataDir,
		LegacyWebURL: "ftp://bad-scheme",
	}); err == nil {
		t.Fatal("expected error for invalid upstream URL")
	}

	standalone, err := New(Config{
		CoreHandler: h.coreSrv.Handler(),
		Auth:        h.authSvc,
		DataDir:     h.dataDir,
	})
	if err != nil {
		t.Fatalf("standalone New: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	standalone.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
		t.Fatalf("standalone GET / expected 200 embedded SPA, got %d", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") != ui.ContentSecurityPolicy {
		t.Fatalf("standalone GET / missing strict Go CSP: %q", rec.Header().Get("Content-Security-Policy"))
	}
}
