package frontdoor

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/ui"
)

func TestFrontDoorRoutingSessionBridgeHeadersAndAllowlist(t *testing.T) {
	h := newTestHarness(t, true)
	fixedNow := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)

	var nextHits atomic.Int32
	fakeNext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextHits.Add(1)
		w.Header().Set("Server", "NextFake/15")
		w.Header().Set("X-Next-Custom", "preserved")

		if c, err := r.Cookie(auth.SessionCookieName); err == nil && c != nil {
			t.Errorf("Front-Door leaked __Host-synapse_session cookie to Next.js!")
		}
		if r.Header.Get("X-Synapse-FD-Spoof") != "" {
			t.Errorf("Front-Door leaked spoofed X-Synapse-FD-Spoof header to Next.js!")
		}

		switch r.URL.Path {
		case "/api/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"healthy"}`))
		case "/", "/_next/static/chunk.js":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body>Next Control Center</body></html>`))
		default:
			user, role, vErr := VerifyRequestHeaders(h.signingKey, r.Header, r.Method, r.URL.Path, fixedNow)
			if vErr != nil {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"ok":false,"error":"bad fd sig"}`))
				return
			}
			otherCookie := ""
			if oc, cErr := r.Cookie("synapse_ui_theme"); cErr == nil {
				otherCookie = oc.Value
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"fd_user":      user,
				"fd_role":      role,
				"path":         r.URL.Path,
				"method":       r.Method,
				"other_cookie": otherCookie,
			})
		}
	}))
	t.Cleanup(fakeNext.Close)

	var gwHits atomic.Int32
	fakeGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gwHits.Add(1)
		w.Header().Set("Server", "GatewayEnroll/2.5.1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("GW:" + r.URL.Path))
	}))
	t.Cleanup(fakeGateway.Close)

	fd, err := New(Config{
		CoreHandler:      h.coreSrv.Handler(),
		Auth:             h.authSvc,
		DataDir:          h.dataDir,
		LegacyWebURL:     fakeNext.URL,
		GatewayEnrollURL: fakeGateway.URL,
		TLSEnabled:       true,
		Now:              func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("frontdoor.New: %v", err)
	}
	fdSrv := httptest.NewServer(fd)
	t.Cleanup(fdSrv.Close)

	noFollowClient := &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	reqRoot, _ := http.NewRequest(http.MethodGet, fdSrv.URL+"/", nil)
	reqRoot.Header.Set("Accept", "text/html,application/xhtml+xml")
	resRoot, err := noFollowClient.Do(reqRoot)
	if err != nil {
		t.Fatal(err)
	}
	_ = resRoot.Body.Close()
	if resRoot.StatusCode != http.StatusFound || resRoot.Header.Get("Location") != "/core/" {
		t.Fatalf("unauthenticated HTML GET / expected 302 -> /core/, got %d (%q)", resRoot.StatusCode, resRoot.Header.Get("Location"))
	}

	resBareCore, err := noFollowClient.Get(fdSrv.URL + "/core")
	if err != nil {
		t.Fatal(err)
	}
	_ = resBareCore.Body.Close()
	if resBareCore.StatusCode != http.StatusFound || resBareCore.Header.Get("Location") != "/core/" {
		t.Fatalf("GET /core expected 302 -> /core/, got %d", resBareCore.StatusCode)
	}

	resCoreUI, err := noFollowClient.Get(fdSrv.URL + "/core/")
	if err != nil {
		t.Fatal(err)
	}
	coreBody, _ := io.ReadAll(resCoreUI.Body)
	_ = resCoreUI.Body.Close()
	if resCoreUI.StatusCode != http.StatusOK || !strings.Contains(string(coreBody), "./assets/app.js") {
		t.Fatalf("GET /core/ expected 200 with ./assets/app.js, got %d", resCoreUI.StatusCode)
	}
	if resCoreUI.Header.Get("Content-Security-Policy") != ui.ContentSecurityPolicy {
		t.Fatalf("GET /core/ must carry Go CSP")
	}
	if resCoreUI.Header.Get("Strict-Transport-Security") != HSTSHeaderValue {
		t.Fatalf("TLSEnabled Front-Door must emit HSTS")
	}

	resAuthPre, err := noFollowClient.Get(fdSrv.URL + "/api/auth")
	if err != nil {
		t.Fatal(err)
	}
	var authPre map[string]any
	_ = json.NewDecoder(resAuthPre.Body).Decode(&authPre)
	_ = resAuthPre.Body.Close()
	if authPre["enabled"] != true || authPre["setup_required"] != true || authPre["authenticated"] != false {
		t.Fatalf("unexpected pre-setup GET /api/auth: %#v", authPre)
	}

	resAuthPost, err := noFollowClient.Post(fdSrv.URL+"/api/auth", "application/json", strings.NewReader(`{"action":"login"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resAuthPost.Body.Close()
	if resAuthPost.StatusCode != http.StatusConflict {
		t.Fatalf("POST /api/auth expected 409 Conflict, got %d", resAuthPost.StatusCode)
	}

	beforeHits := nextHits.Load()
	spoofReq, _ := http.NewRequest(http.MethodGet, fdSrv.URL+"/api/projects", nil)
	spoofReq.Header.Set(HeaderFDUser, "admin")
	spoofReq.Header.Set(HeaderFDRole, "admin")
	spoofReq.Header.Set(HeaderFDTs, "1796979600")
	spoofReq.Header.Set(HeaderFDSig, SignRequest(h.signingKey, "admin", "admin", "1796979600", "GET", "/api/projects"))
	resUnauth, err := noFollowClient.Do(spoofReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resUnauth.Body.Close()
	if resUnauth.StatusCode != http.StatusUnauthorized || nextHits.Load() != beforeHits {
		t.Fatalf("unauthenticated /api/projects must fail at Front-Door with 401 (got %d)", resUnauth.StatusCode)
	}

	resHealth, err := noFollowClient.Get(fdSrv.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = resHealth.Body.Close()
	if resHealth.StatusCode != http.StatusOK || resHealth.Header.Get("Server") != "" || resHealth.Header.Get("Content-Security-Policy") != "" {
		t.Fatalf("GET /api/health header check failed: code=%d csp=%q server=%q",
			resHealth.StatusCode, resHealth.Header.Get("Content-Security-Policy"), resHealth.Header.Get("Server"))
	}

	for _, gwPath := range []string{"/install.sh", "/dl/axon-linux-amd64", "/api/v1/bootstrap/csr"} {
		rGw, gErr := noFollowClient.Get(fdSrv.URL + gwPath)
		if gErr != nil {
			t.Fatal(gErr)
		}
		b, _ := io.ReadAll(rGw.Body)
		_ = rGw.Body.Close()
		if rGw.StatusCode != http.StatusOK || string(b) != "GW:"+gwPath || rGw.Header.Get("Server") != "" {
			t.Fatalf("gateway allowlist %s failed: code=%d body=%q", gwPath, rGw.StatusCode, string(b))
		}
	}
	gwBefore := gwHits.Load()
	rDisallowed, _ := noFollowClient.Get(fdSrv.URL + "/api/v1/tokens")
	_ = rDisallowed.Body.Close()
	if rDisallowed.StatusCode != http.StatusUnauthorized || gwHits.Load() != gwBefore {
		t.Fatalf("non-allowlisted /api/v1/tokens must not reach gateway :8081 (code=%d)", rDisallowed.StatusCode)
	}

	adminRes, opRes := h.bootstrapUsers(t)

	reqAuthedRoot, _ := http.NewRequest(http.MethodGet, fdSrv.URL+"/", nil)
	reqAuthedRoot.Header.Set("Accept", "text/html")
	reqAuthedRoot.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminRes.RawSessionToken})
	resAuthedRoot, err := noFollowClient.Do(reqAuthedRoot)
	if err != nil {
		t.Fatal(err)
	}
	rootHTML, _ := io.ReadAll(resAuthedRoot.Body)
	_ = resAuthedRoot.Body.Close()
	if resAuthedRoot.StatusCode != http.StatusOK || !strings.Contains(string(rootHTML), "Next Control Center") {
		t.Fatalf("authenticated GET / expected Next Control Center 200, got %d", resAuthedRoot.StatusCode)
	}
	if resAuthedRoot.Header.Get("Content-Security-Policy") != "" || resAuthedRoot.Header.Get("X-Next-Custom") != "preserved" {
		t.Fatalf("Next response headers must be preserved without Go CSP")
	}

	reqAuthStatus, _ := http.NewRequest(http.MethodGet, fdSrv.URL+"/api/auth", nil)
	reqAuthStatus.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: opRes.RawSessionToken})
	resAuthStatus, err := noFollowClient.Do(reqAuthStatus)
	if err != nil {
		t.Fatal(err)
	}
	var authAuthed map[string]any
	_ = json.NewDecoder(resAuthStatus.Body).Decode(&authAuthed)
	_ = resAuthStatus.Body.Close()
	if authAuthed["authenticated"] != true || authAuthed["role"] != "operator" || authAuthed["setup_required"] != false {
		t.Fatalf("unexpected authenticated GET /api/auth: %#v", authAuthed)
	}

	reqNoCSRF, _ := http.NewRequest(http.MethodPost, fdSrv.URL+"/api/projects", strings.NewReader(`{}`))
	reqNoCSRF.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminRes.RawSessionToken})
	resNoCSRF, _ := noFollowClient.Do(reqNoCSRF)
	_ = resNoCSRF.Body.Close()
	if resNoCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /api/projects without X-CSRF-Token expected 403, got %d", resNoCSRF.StatusCode)
	}

	reqBadOrigin, _ := http.NewRequest(http.MethodPost, fdSrv.URL+"/api/projects", strings.NewReader(`{}`))
	reqBadOrigin.Header.Set("Origin", "https://evil.example")
	reqBadOrigin.Header.Set(auth.CSRFHeaderName, adminRes.CSRFToken)
	reqBadOrigin.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminRes.RawSessionToken})
	resBadOrigin, _ := noFollowClient.Do(reqBadOrigin)
	_ = resBadOrigin.Body.Close()
	if resBadOrigin.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /api/projects with cross-origin Origin expected 403, got %d", resBadOrigin.StatusCode)
	}

	reqValidPost, _ := http.NewRequest(http.MethodPost, fdSrv.URL+"/api/projects", strings.NewReader(`{}`))
	reqValidPost.Header.Set(auth.CSRFHeaderName, adminRes.CSRFToken)
	reqValidPost.Header.Set("X-Synapse-FD-Spoof", "evil")
	reqValidPost.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminRes.RawSessionToken})
	reqValidPost.AddCookie(&http.Cookie{Name: "synapse_ui_theme", Value: "dark"})
	resValidPost, err := noFollowClient.Do(reqValidPost)
	if err != nil {
		t.Fatal(err)
	}
	var nextPayload map[string]any
	_ = json.NewDecoder(resValidPost.Body).Decode(&nextPayload)
	_ = resValidPost.Body.Close()
	if resValidPost.StatusCode != http.StatusOK || nextPayload["fd_user"] != "admin" || nextPayload["fd_role"] != "admin" || nextPayload["other_cookie"] != "dark" {
		t.Fatalf("valid POST /api/projects failed: code=%d payload=%#v", resValidPost.StatusCode, nextPayload)
	}
}

func TestWebSocketUpgradeAndUpstreamOutageDegradation(t *testing.T) {
	h := newTestHarness(t, true)
	adminRes, _ := h.bootstrapUsers(t)

	wsUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pty/stream" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "expected websocket upgrade", http.StatusBadRequest)
			return
		}
		if _, _, err := VerifyRequestHeaders(h.signingKey, r.Header, r.Method, r.URL.Path, time.Now().UTC()); err != nil {
			http.Error(w, "bad fd signature", http.StatusUnauthorized)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("ResponseWriter does not support Hijacker")
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		line, _ := rw.ReadString('\n')
		_, _ = rw.WriteString("ECHO:" + line)
		_ = rw.Flush()
	}))

	fd, err := New(Config{
		CoreHandler:  h.coreSrv.Handler(),
		Auth:         h.authSvc,
		DataDir:      h.dataDir,
		LegacyWebURL: wsUpstream.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	fdSrv := httptest.NewServer(fd)
	t.Cleanup(fdSrv.Close)

	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(fdSrv.URL, "http://"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rawReq := "GET /api/pty/stream HTTP/1.1\r\n" +
		"Host: 127.0.0.1\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"Cookie: " + auth.SessionCookieName + "=" + adminRes.RawSessionToken + "\r\n\r\n"
	if _, err := conn.Write([]byte(rawReq)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("ReadResponse upgrade: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", resp.StatusCode)
	}
	_, _ = conn.Write([]byte("ping-pty\n"))
	echoLine, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(echoLine) != "ECHO:ping-pty" {
		t.Fatalf("unexpected upgraded stream payload: %q (err=%v)", echoLine, err)
	}

	wsUpstream.Close()

	reqAPI, _ := http.NewRequest(http.MethodGet, fdSrv.URL+"/api/projects", nil)
	reqAPI.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminRes.RawSessionToken})
	resAPI, err := http.DefaultClient.Do(reqAPI)
	if err != nil {
		t.Fatal(err)
	}
	_ = resAPI.Body.Close()
	if resAPI.StatusCode != http.StatusBadGateway || !strings.Contains(resAPI.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("expected 502 JSON when upstream down, got %d", resAPI.StatusCode)
	}

	reqPage, _ := http.NewRequest(http.MethodGet, fdSrv.URL+"/", nil)
	reqPage.Header.Set("Accept", "text/html")
	reqPage.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminRes.RawSessionToken})
	resPage, err := http.DefaultClient.Do(reqPage)
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(resPage.Body)
	_ = resPage.Body.Close()
	if resPage.StatusCode != http.StatusBadGateway || !strings.Contains(string(htmlBytes), "/core/") {
		t.Fatalf("expected 502 HTML with /core/ link when upstream down, got %d", resPage.StatusCode)
	}

	resGoHealth, err := http.Get(fdSrv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resGoHealth.Body.Close()
	if resGoHealth.StatusCode != http.StatusOK {
		t.Fatalf("Go /healthz must stay 200 when Next is down, got %d", resGoHealth.StatusCode)
	}

	reqDelAuth, _ := http.NewRequest(http.MethodDelete, fdSrv.URL+"/api/auth", nil)
	resDelAuth, _ := http.DefaultClient.Do(reqDelAuth)
	_ = resDelAuth.Body.Close()
	if resDelAuth.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/auth expected 405, got %d", resDelAuth.StatusCode)
	}

	reqOptAPI, _ := http.NewRequest(http.MethodOptions, fdSrv.URL+"/api/projects", nil)
	resOptAPI, _ := http.DefaultClient.Do(reqOptAPI)
	_ = resOptAPI.Body.Close()
	if resOptAPI.StatusCode != http.StatusForbidden {
		t.Fatalf("OPTIONS /api/projects expected 403, got %d", resOptAPI.StatusCode)
	}

	resNoGw, _ := http.Get(fdSrv.URL + "/install.sh")
	_ = resNoGw.Body.Close()
	if resNoGw.StatusCode != http.StatusBadGateway {
		t.Fatalf("GET /install.sh without gatewayProxy expected 502, got %d", resNoGw.StatusCode)
	}

	panicFD, err := New(Config{
		CoreHandler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("simulated handler panic")
		}),
		Auth:    h.authSvc,
		DataDir: h.dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	recPanic := httptest.NewRecorder()
	panicFD.ServeHTTP(recPanic, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recPanic.Code != http.StatusInternalServerError {
		t.Fatalf("panic recovery expected 500, got %d", recPanic.Code)
	}
}

type deadlineSpyResponseWriter struct {
	hdr     http.Header
	code    int
	readDL  time.Time
	writeDL time.Time
}

func (w *deadlineSpyResponseWriter) Header() http.Header         { return w.hdr }
func (w *deadlineSpyResponseWriter) WriteHeader(code int)        { w.code = code }
func (w *deadlineSpyResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *deadlineSpyResponseWriter) SetReadDeadline(t time.Time) error {
	w.readDL = t
	return nil
}
func (w *deadlineSpyResponseWriter) SetWriteDeadline(t time.Time) error {
	w.writeDL = t
	return nil
}

func TestHeaderSanitizingResponseWriterUnwrapsDeadlines(t *testing.T) {
	t.Run("response controller unwraps spy writer", func(t *testing.T) {
		spy := &deadlineSpyResponseWriter{hdr: http.Header{}}
		wrapped := &headerSanitizingResponseWriter{ResponseWriter: spy}
		rc := http.NewResponseController(wrapped)
		targetDL := time.Now().Add(2 * time.Second).Truncate(time.Millisecond)
		if err := rc.SetReadDeadline(targetDL); err != nil {
			t.Fatalf("SetReadDeadline through wrapper failed: %v", err)
		}
		if err := rc.SetWriteDeadline(targetDL); err != nil {
			t.Fatalf("SetWriteDeadline through wrapper failed: %v", err)
		}
		if !spy.readDL.Equal(targetDL) || !spy.writeDL.Equal(targetDL) {
			t.Fatalf("deadlines not propagated: read=%v write=%v want=%v", spy.readDL, spy.writeDL, targetDL)
		}
	})

	t.Run("real server extends write timeout through frontdoor wrapper", func(t *testing.T) {
		h := newTestHarness(t, false)
		slowCore := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			rc := http.NewResponseController(w)
			dl := time.Now().Add(500 * time.Millisecond)
			if err := rc.SetReadDeadline(dl); err != nil {
				t.Errorf("SetReadDeadline failed: %v", err)
			}
			if err := rc.SetWriteDeadline(dl); err != nil {
				t.Errorf("SetWriteDeadline failed: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
			writeJSON(w, false, http.StatusOK, map[string]any{"ok": true})
		})
		fd, err := New(Config{
			CoreHandler: slowCore,
			Auth:        h.authSvc,
			DataDir:     h.dataDir,
		})
		if err != nil {
			t.Fatalf("frontdoor.New: %v", err)
		}
		srv := httptest.NewUnstartedServer(fd)
		srv.Config.ReadTimeout = 40 * time.Millisecond
		srv.Config.WriteTimeout = 40 * time.Millisecond
		srv.Start()
		t.Cleanup(srv.Close)

		res, err := http.Get(srv.URL + "/api/v2/healthz")
		if err != nil {
			t.Fatalf("GET through frontdoor dropped: %v", err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK after extending deadline, got %d", res.StatusCode)
		}
	})
}
