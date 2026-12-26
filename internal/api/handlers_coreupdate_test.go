package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"golang.org/x/crypto/blake2b"
)

type testMinisignSigner struct {
	keyID  uint64
	priv   ed25519.PrivateKey
	pubTxt string
	ring   minisign.KeyRing
}

func newTestMinisignSigner(t *testing.T) testMinisignSigner {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		t.Fatal(err)
	}
	keyID := binary.LittleEndian.Uint64(idBytes[:])
	wirePub := make([]byte, 2+8+ed25519.PublicKeySize)
	copy(wirePub[0:2], minisign.AlgEd)
	binary.LittleEndian.PutUint64(wirePub[2:10], keyID)
	copy(wirePub[10:], pub)
	pubLine := base64.StdEncoding.EncodeToString(wirePub)
	pk, err := minisign.ParsePublicKey(pubLine)
	if err != nil {
		t.Fatal(err)
	}
	return testMinisignSigner{
		keyID:  keyID,
		priv:   priv,
		pubTxt: pubLine,
		ring:   minisign.KeyRing{pk},
	}
}

func (s testMinisignSigner) signED(payload []byte, trustedComment string) []byte {
	sum := blake2b.Sum512(payload)
	primarySig := ed25519.Sign(s.priv, sum[:])
	wireSig := make([]byte, 2+8+ed25519.SignatureSize)
	copy(wireSig[0:2], minisign.AlgED)
	binary.LittleEndian.PutUint64(wireSig[2:10], s.keyID)
	copy(wireSig[10:], primarySig)

	globalIn := append(append([]byte(nil), primarySig...), []byte(trustedComment)...)
	globalSig := ed25519.Sign(s.priv, globalIn)
	var b strings.Builder
	b.WriteString("untrusted comment: test signature\n")
	b.WriteString(base64.StdEncoding.EncodeToString(wireSig) + "\n")
	b.WriteString("trusted comment: " + trustedComment + "\n")
	b.WriteString(base64.StdEncoding.EncodeToString(globalSig) + "\n")
	return []byte(b.String())
}

type fakeReleaseServer struct {
	mu         sync.Mutex
	srv        *httptest.Server
	signer     testMinisignSigner
	version    string
	minVersion string
	channel    string
	artifact   []byte
	tamperSig  bool
	tamperSum  bool
	redirect   bool
}

func newFakeReleaseServer(t *testing.T, signer testMinisignSigner, version string, artifact []byte) *fakeReleaseServer {
	t.Helper()
	fs := &fakeReleaseServer{
		signer:   signer,
		version:  version,
		channel:  coreupdate.ChannelStable,
		artifact: artifact,
	}
	fs.srv = httptest.NewServer(http.HandlerFunc(fs.serveHTTP))
	t.Cleanup(fs.srv.Close)
	return fs
}

func (f *fakeReleaseServer) manifestURL() string {
	return f.srv.URL + "/manifest.json"
}

func (f *fakeReleaseServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.redirect {
		http.Redirect(w, r, f.srv.URL+"/manifest-target.json", http.StatusFound)
		return
	}
	artName := fmt.Sprintf("synapse-%s-%s", runtime.GOOS, runtime.GOARCH)
	sum := sha256.Sum256(f.artifact)
	sumHex := hex.EncodeToString(sum[:])

	switch r.URL.Path {
	case "/manifest.json":
		m := coreupdate.ChannelManifest{
			SchemaVersion: coreupdate.SchemaVersion,
			Channel:       f.channel,
			GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
			Releases: []coreupdate.ChannelRelease{{
				Version:     f.version,
				MinVersion:  f.minVersion,
				PublishedAt: time.Now().UTC().Format(time.RFC3339),
				SumsURL:     f.srv.URL + "/SHA256SUMS.txt",
				SumsSigURL:  f.srv.URL + "/SHA256SUMS.txt.minisig",
				Artifacts: []coreupdate.ChannelArtifact{{
					OS:        runtime.GOOS,
					Arch:      runtime.GOARCH,
					Name:      artName,
					URL:       f.srv.URL + "/" + artName,
					SHA256:    sumHex,
					SizeBytes: int64(len(f.artifact)),
				}},
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	case "/SHA256SUMS.txt":
		body := sumHex + "  " + artName + "\n"
		if f.tamperSum {
			body = strings.Repeat("0", 64) + "  " + artName + "\n"
		}
		_, _ = w.Write([]byte(body))
	case "/SHA256SUMS.txt.minisig":
		sums := []byte(sumHex + "  " + artName + "\n")
		tc := fmt.Sprintf("channel:%s\tversion:%s\tfile:SHA256SUMS.txt", f.channel, f.version)
		sig := f.signer.signED(sums, tc)
		if f.tamperSig {
			sig = []byte(strings.Replace(string(sig), "\ntrusted comment: ", "\ntrusted comment: X", 1))
		}
		_, _ = w.Write(sig)
	case "/" + artName:
		_, _ = w.Write(f.artifact)
	default:
		http.NotFound(w, r)
	}
}

type coreUpdateTestEnv struct {
	h        *apiTestHarness
	dataDir  string
	signer   testMinisignSigner
	mgr      *coreupdate.Manager
	adminC   *http.Cookie
	adminCSR string
	opC      *http.Cookie
	opCSR    string
}

func newCoreUpdateTestEnv(t *testing.T, keysConfigured, allowLoopback, withMgr bool, validator coreupdate.BinaryValidator) *coreUpdateTestEnv {
	t.Helper()
	h := newAPITestHarness(t)
	dataDir := t.TempDir()
	signer := newTestMinisignSigner(t)
	var ring minisign.KeyRing
	if keysConfigured {
		ring = signer.ring
	}
	if validator == nil {
		validator = coreupdate.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil })
	}
	var mgr *coreupdate.Manager
	if withMgr {
		var err error
		mgr, err = coreupdate.NewManager(coreupdate.Config{
			DataDir:           dataDir,
			Channel:           coreupdate.ChannelStable,
			KeyRing:           ring,
			AllowLoopbackHTTP: allowLoopback,
			PollInterval:      10 * time.Millisecond,
			Validator:         validator,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	srv, err := NewServer(Dependencies{
		Store:      h.store,
		Audit:      h.audit,
		Auth:       h.auth,
		NodeHub:    h.nodeHub,
		CoreUpdate: mgr,
		Config: ServerConfig{
			DataDir:                     dataDir,
			CoreUpdateKeysConfigured:    keysConfigured,
			CoreUpdateAllowLoopbackHTTP: allowLoopback,
			CoreUpdateChannel:           coreupdate.ChannelStable,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server = srv

	adminC, adminCSR, opC, opCSR := seedArchiveUsers(t, h)
	return &coreUpdateTestEnv{
		h:        h,
		dataDir:  dataDir,
		signer:   signer,
		mgr:      mgr,
		adminC:   adminC,
		adminCSR: adminCSR,
		opC:      opC,
		opCSR:    opCSR,
	}
}

func seedArchiveUsers(t *testing.T, h *apiTestHarness) (adminC *http.Cookie, adminCSRF string, opC *http.Cookie, opCSRF string) {
	t.Helper()
	ctx := context.Background()
	tok, needed, err := h.auth.EnsureSetupToken(ctx)
	if err != nil || !needed {
		t.Fatalf("EnsureSetupToken: needed=%v err=%v", needed, err)
	}
	rec := h.doJSON(t, http.MethodPost, "/api/v2/auth/setup", map[string]any{
		"setup_token": tok,
		"username":    "admin",
		"password":    "AdminPass!2026Long",
	}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d %s", rec.Code, rec.Body.String())
	}
	var setupResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setupResp)
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			adminC = c
		}
	}
	adminCSRF = setupResp.CSRFToken
	opRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/users", map[string]any{
		"username": "ops", "password": "OperatorPass!2026", "role": auth.RoleOperator,
	}, adminC, map[string]string{auth.CSRFHeaderName: adminCSRF})
	if opRec.Code != http.StatusCreated && opRec.Code != http.StatusOK {
		t.Fatalf("create operator failed: %d %s", opRec.Code, opRec.Body.String())
	}
	loginRec := h.doJSON(t, http.MethodPost, "/api/v2/auth/login", map[string]any{
		"username": "ops", "password": "OperatorPass!2026",
	}, nil, nil)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("operator login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginResp)
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			opC = c
		}
	}
	return adminC, adminCSRF, opC, loginResp.CSRFToken
}

func TestCoreUpdateAPIRBACAndInputValidation(t *testing.T) {
	env := newCoreUpdateTestEnv(t, true, true, true, nil)

	// Unauthenticated -> 401
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update", nil, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET expected 401, got %d", r.Code)
	}
	// Bearer/MCP header -> 401 even with valid session cookie
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update", nil, env.adminC, map[string]string{"Authorization": "Bearer fake-token"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("bearer header expected 401, got %d", r.Code)
	}
	// Operator GET -> 200 with uninitialized state
	stRec := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/status", nil, env.opC, nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("operator GET status expected 200, got %d: %s", stRec.Code, stRec.Body.String())
	}
	if !strings.Contains(stRec.Body.String(), `"state_initialized":false`) || stRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected status response: headers=%v body=%s", stRec.Header(), stRec.Body.String())
	}
	// Operator POST -> 403
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", map[string]any{}, env.opC, map[string]string{auth.CSRFHeaderName: env.opCSR}); r.Code != http.StatusForbidden {
		t.Fatalf("operator POST expected 403, got %d", r.Code)
	}
	// Admin missing CSRF -> 403
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", map[string]any{}, env.adminC, nil); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF expected 403, got %d", r.Code)
	}
	// Admin cross-origin -> 403
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", map[string]any{}, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR, "Origin": "https://evil.example"}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin expected 403, got %d", r.Code)
	}
	// Method not allowed -> 405 + Allow
	mRec := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update", nil, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR})
	if mRec.Code != http.StatusMethodNotAllowed || mRec.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("expected 405 Allow=GET, got %d Allow=%q", mRec.Code, mRec.Header().Get("Allow"))
	}
	// ForceQuery / unknown query / control char -> 400
	for _, p := range []string{
		"/api/v2/core-update?",
		"/api/v2/core-update?bogus=1",
		"/api/v2/core-update?limit=0",
		"/api/v2/core-update?limit=201",
		"/api/v2/core-update/events?action=invalid",
		"/api/v2/core-update/events?outcome=invalid",
		"/api/v2/core-update/events?limit=1&limit=2",
	} {
		if r := env.h.doJSON(t, http.MethodGet, p, nil, env.opC, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("GET %s expected 400, got %d: %s", p, r.Code, r.Body.String())
		}
	}
	// Unknown JSON field -> 400
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", `{"unexpected":true}`, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR}); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown field expected 400, got %d: %s", r.Code, r.Body.String())
	}
	// Body > 1 MiB -> 413
	big := `{"reason":"` + strings.Repeat("a", maxJSONBytes+16) + `"}`
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/rollback", big, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR}); r.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d", r.Code)
	}
	// Query param on POST -> 400
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply?foo=bar", `{}`, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR}); r.Code != http.StatusBadRequest {
		t.Fatalf("POST with query expected 400, got %d", r.Code)
	}
	// URL-like rollback reason -> 422
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/rollback", map[string]any{"reason": "bad https://secret.example/token"}, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("URL-like rollback reason expected 422, got %d: %s", r.Code, r.Body.String())
	}
	// Unknown subpath -> 404
	if r := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/nonexistent", nil, env.opC, nil); r.Code != http.StatusNotFound {
		t.Fatalf("unknown subpath expected 404, got %d", r.Code)
	}
}

func TestCoreUpdateAPIUnavailableAndKeysNotConfigured(t *testing.T) {
	// Manager nil -> 503
	envNil := newCoreUpdateTestEnv(t, false, false, false, nil)
	if r := envNil.h.doJSON(t, http.MethodGet, "/api/v2/core-update", nil, envNil.opC, nil); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil manager expected 503, got %d: %s", r.Code, r.Body.String())
	}

	// Keys unconfigured -> 422 (never 401!) and persisted rejected event + audit entry
	env := newCoreUpdateTestEnv(t, false, true, true, nil)
	if _, err := env.mgr.Bootstrap(context.Background(), coreupdate.SlotA, []byte("bin-v1"), "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	secretURL := "https://updates.example/secret-token-xyz/manifest.json"
	rec := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/check", map[string]any{
		"manifest_url": secretURL,
		"channel":      "stable",
	}, env.adminC, map[string]string{auth.CSRFHeaderName: env.adminCSR})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 keys_not_configured, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret-token-xyz") || strings.Contains(rec.Body.String(), "https://") {
		t.Fatalf("URL leaked in error body: %s", rec.Body.String())
	}
	evs, err := env.h.store.ListCoreUpdateEvents(context.Background(), "check", "rejected", 10)
	if err != nil || len(evs) != 1 || evs[0].ReasonClass != "keys_not_configured" {
		t.Fatalf("expected persisted rejected keys_not_configured event, got evs=%+v err=%v", evs, err)
	}
}

func TestCoreUpdateAPIFullLifecycleAndWatchdogRollback(t *testing.T) {
	env := newCoreUpdateTestEnv(t, true, true, true, nil)
	ctx := context.Background()
	if _, err := env.mgr.Bootstrap(ctx, coreupdate.SlotA, []byte("synapse-v251"), "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	rel := newFakeReleaseServer(t, env.signer, "v2.5.2", []byte("synapse-v252"))
	admH := map[string]string{auth.CSRFHeaderName: env.adminCSR}

	// No staged / no rollback slot -> 409
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", `{}`, env.adminC, admH); r.Code != http.StatusConflict {
		t.Fatalf("apply with no staged expected 409, got %d", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/rollback", `{}`, env.adminC, admH); r.Code != http.StatusConflict {
		t.Fatalf("rollback with no previous expected 409, got %d", r.Code)
	}

	// Insecure / redirect / tampered sig -> 422 (never 401), zero URL leak
	rel.redirect = true
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/check", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("redirect expected 422, got %d: %s", r.Code, r.Body.String())
	}
	rel.redirect = false
	rel.tamperSig = true
	tRec := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/stage", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH)
	if tRec.Code != http.StatusUnprocessableEntity || strings.Contains(tRec.Body.String(), rel.srv.URL) {
		t.Fatalf("tampered sig expected sanitized 422, got %d: %s", tRec.Code, tRec.Body.String())
	}
	rel.tamperSig = false

	// Check -> Stage -> Apply -> Manual Confirm
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/check", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("check expected 200, got %d: %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/stage", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("stage expected 200, got %d: %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", `{}`, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("apply expected 200, got %d: %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", `{}`, env.adminC, admH); r.Code != http.StatusConflict {
		t.Fatalf("apply while pending confirmation expected 409, got %d", r.Code)
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", `{}`, env.adminC, admH); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"manual"`) {
		t.Fatalf("manual confirm expected 200, got %d: %s", r.Code, r.Body.String())
	}

	// Stage v2.5.3 -> Apply -> Watchdog fails -> Auto-rollback (422)
	rel.mu.Lock()
	rel.version = "v2.5.3"
	rel.artifact = []byte("synapse-v253")
	rel.mu.Unlock()
	badHealth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unhealthy", http.StatusServiceUnavailable)
	}))
	defer badHealth.Close()

	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/stage", map[string]any{"manifest_url": rel.manifestURL(), "channel": "stable"}, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("stage v2.5.3 expected 200, got %d: %s", r.Code, r.Body.String())
	}
	if r := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/apply", `{}`, env.adminC, admH); r.Code != http.StatusOK {
		t.Fatalf("apply v2.5.3 expected 200, got %d: %s", r.Code, r.Body.String())
	}
	wbRec := env.h.doJSON(t, http.MethodPost, "/api/v2/core-update/confirm", map[string]any{"healthz_url": badHealth.URL + "/healthz", "timeout_ms": 150}, env.adminC, admH)
	if wbRec.Code != http.StatusUnprocessableEntity || !strings.Contains(wbRec.Body.String(), `"rolled_back":true`) {
		t.Fatalf("expected 422 rolled_back=true, got %d: %s", wbRec.Code, wbRec.Body.String())
	}
	if strings.Contains(wbRec.Body.String(), badHealth.URL) {
		t.Fatalf("healthz URL leaked: %s", wbRec.Body.String())
	}

	// Verify events + audit chain integrity and zero leaked URLs
	evRec := env.h.doJSON(t, http.MethodGet, "/api/v2/core-update/events?limit=50", nil, env.opC, nil)
	if evRec.Code != http.StatusOK {
		t.Fatalf("GET events expected 200, got %d", evRec.Code)
	}
	if strings.Contains(evRec.Body.String(), "http://") || strings.Contains(evRec.Body.String(), "https://") {
		t.Fatalf("URL leaked in events response: %s", evRec.Body.String())
	}
	var evResp struct {
		Events []store.CoreUpdateEvent `json:"events"`
	}
	_ = json.Unmarshal(evRec.Body.Bytes(), &evResp)
	foundAutoRB := false
	for _, ev := range evResp.Events {
		if ev.Action == "auto_rollback" && ev.Outcome == "rolled_back" {
			foundAutoRB = true
		}
	}
	if !foundAutoRB {
		t.Fatalf("expected auto_rollback event, got %+v", evResp.Events)
	}
	rep, err := env.h.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: rep=%+v err=%v", rep, err)
	}
}
