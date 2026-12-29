package gatewayembed

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func TestControlPtyStream_AuthAndSplitPlane(t *testing.T) {
	t.Setenv(InternalTokenEnvVar, "")
	t.Setenv(MetricsTokenEnvVar, "")

	srv, err := Start(Config{
		DataDir:           t.TempDir(),
		ControlListenAddr: "127.0.0.1:0",
		EnrollListenAddr:  "127.0.0.1:0",
		TunnelListenAddr:  "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	controlH := buildControlMux(srv.Authority(), srv.Hub(), &srv.tokenMu, srv.InternalToken(), "v2.5.1", time.Now().UTC(), srv.TunnelPort)
	enrollH := buildEnrollmentMux(srv.Authority(), srv.Hub(), &srv.tokenMu, "", "v2.5.1", time.Now().UTC(), srv.TunnelPort)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, tc := range []struct {
			name  string
			token string
		}{
			{name: "missing", token: ""},
			{name: "wrong", token: strings.Repeat("x", 40)},
			{name: "foreign_prefix", token: "syn_mcp_" + strings.Repeat("a", 36)},
		} {
			t.Run(method+"_"+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(method, "/api/v1/pty/stream?node_id=node-1", nil)
				if tc.token != "" {
					req.Header.Set(internalTokenHeader, tc.token)
				}
				rec := httptest.NewRecorder()
				controlH.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("got %d (%s), want 401", rec.Code, rec.Body.String())
				}
				if !strings.Contains(rec.Body.String(), `"unauthorized"`) {
					t.Fatalf("expected static unauthorized JSON, got %s", rec.Body.String())
				}
			})
		}

		// R15 split-plane: enrollment mux must always return 404 even with valid internal token.
		enrReq := httptest.NewRequest(method, "/api/v1/pty/stream?node_id=node-1", nil)
		enrReq.Header.Set(internalTokenHeader, srv.InternalToken())
		enrRec := httptest.NewRecorder()
		enrollH.ServeHTTP(enrRec, enrReq)
		if enrRec.Code != http.StatusNotFound {
			t.Fatalf("enrollment mux %s /api/v1/pty/stream got %d, want 404", method, enrRec.Code)
		}
	}
}

func TestControlPtyStream_MethodsNilHubAndFlusher(t *testing.T) {
	hNil := newControlPtyStreamHandler(nil)

	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead} {
		t.Run("method_"+method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/api/v1/pty/stream?node_id=node-1", nil)
			rec := httptest.NewRecorder()
			hNil.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s got %d, want 405", method, rec.Code)
			}
			if allow := rec.Header().Get("Allow"); allow != "GET, POST" {
				t.Fatalf("Allow = %q, want GET, POST", allow)
			}
		})
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run("nil_hub_"+method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/api/v1/pty/stream?node_id=node-1", strings.NewReader(`{"type":"input"}`))
			rec := httptest.NewRecorder()
			hNil.ServeHTTP(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("nil hub %s got %d, want 503", method, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), `"node hub unavailable"`) {
				t.Fatalf("unexpected nil hub body: %s", rec.Body.String())
			}
		})
	}

	nodeHub := hub.NewHub(t.TempDir())
	defer func() { _ = nodeHub.Close() }()
	hLive := newControlPtyStreamHandler(nodeHub)

	spy := &deadlineSpyWriter{ResponseWriter: &nopResponseWriter{header: make(http.Header)}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/pty/stream?node_id=node-1", nil)
	hLive.ServeHTTP(spy, req)
	if !spy.called || !spy.deadline.IsZero() {
		t.Fatalf("expected GET /api/v1/pty/stream to clear write deadline, called=%v deadline=%v", spy.called, spy.deadline)
	}
}

func TestControlPtyStream_ValidationAndErrorSanitization(t *testing.T) {
	nodeHub := hub.NewHub(t.TempDir())
	defer func() { _ = nodeHub.Close() }()
	h := newControlPtyStreamHandler(nodeHub)

	badQueries := []struct {
		name  string
		query string
	}{
		{name: "missing_node_id", query: ""},
		{name: "empty_node_id", query: "node_id="},
		{name: "whitespace_node_id", query: "node_id=%20%20"},
		{name: "traversal_node_id", query: "node_id=a..b"},
		{name: "bad_chars_node_id", query: "node_id=node/1"},
		{name: "control_node_id", query: "node_id=node%0a1"},
		{name: "nul_node_id", query: "node_id=node%001"},
		{name: "malformed_escape", query: "node_id=n1&bad=%ZZ"},
		{name: "dup_node_id", query: "node_id=n1&node_id=n2"},
		{name: "dup_project_id", query: "node_id=n1&project_id=p1&project_id=p2"},
		{name: "dup_session_id", query: "node_id=n1&session_id=s1&session_id=s2"},
		{name: "ws_project_id", query: "node_id=n1&project_id=%20"},
		{name: "traversal_project_id", query: "node_id=n1&project_id=p..1"},
		{name: "control_project_id", query: "node_id=n1&project_id=p%0a1"},
		{name: "ws_session_id", query: "node_id=n1&session_id=%20"},
		{name: "too_long_session_id", query: "node_id=n1&session_id=" + strings.Repeat("a", 129)},
		{name: "traversal_session_id", query: "node_id=n1&session_id=s..1"},
		{name: "slash_session_id", query: "node_id=n1&session_id=a/b"},
		{name: "control_session_id", query: "node_id=n1&session_id=a%0db"},
	}

	for _, tc := range badQueries {
		t.Run("bad_query_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/pty/stream?"+tc.query, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("query %q got %d (%s), want 400", tc.query, rec.Code, rec.Body.String())
			}
		})
	}

	// Oversized POST body -> 413
	bigBody := `{"session_id":"s1","type":"input","data":"` + strings.Repeat("A", MaxRequestBodyBytes+128) + `"}`
	req413 := httptest.NewRequest(http.MethodPost, "/api/v1/pty/stream?node_id=n1&project_id=p1", strings.NewReader(bigBody))
	rec413 := httptest.NewRecorder()
	h.ServeHTTP(rec413, req413)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body got %d (%s), want 413", rec413.Code, rec413.Body.String())
	}

	// Invalid JSON / unknown field / trailing / control chars / bad frame.SessionID -> 400
	badBodies := []struct {
		name string
		body string
	}{
		{name: "empty", body: ""},
		{name: "malformed", body: "{"},
		{name: "unknown_field", body: `{"session_id":"s1","type":"input","extra":1}`},
		{name: "trailing", body: `{"session_id":"s1","type":"input"}{}`},
		{name: "control_session", body: `{"session_id":"s1\n","type":"input"}`},
		{name: "control_type", body: `{"session_id":"s1","type":"in\tput"}`},
		{name: "traversal_session", body: `{"session_id":"a..b","type":"input"}`},
		{name: "slash_session", body: `{"session_id":"a/b","type":"input"}`},
		{name: "ws_session", body: `{"session_id":"   ","type":"input"}`},
		{name: "long_type", body: `{"session_id":"s1","type":"` + strings.Repeat("t", 33) + `"}`},
		{name: "mismatch_session", body: `{"session_id":"other","type":"input"}`},
	}
	for _, tc := range badBodies {
		t.Run("bad_body_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/pty/stream?node_id=n1&session_id=s1", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body %s got %d (%s), want 400", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Offline node on GET and POST -> static sanitized 502 JSON before SSE headers.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run("offline_"+method, func(t *testing.T) {
			var body *strings.Reader
			if method == http.MethodPost {
				body = strings.NewReader(`{"session_id":"s1","type":"input","data":[108,115,10]}`)
			} else {
				body = strings.NewReader("")
			}
			// Also confirm benign projectId param from XTermTerminal.tsx is ignored.
			req := httptest.NewRequest(method, "/api/v1/pty/stream?node_id=offline-secret-node&projectId=proj1&project_id=proj1", body)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("offline %s got %d (%s), want 502", method, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("offline %s Content-Type = %q, want application/json", method, ct)
			}
			if strings.Contains(rec.Body.String(), "offline-secret-node") || strings.Contains(rec.Body.String(), "Core Gateway") {
				t.Fatalf("offline %s leaked internal detail: %s", method, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"pty stream unavailable"`) {
				t.Fatalf("offline %s body = %s", method, rec.Body.String())
			}
		})
	}
}

func TestControlPtyStream_LiveMTLSAndInputWrite(t *testing.T) {
	t.Setenv(InternalTokenEnvVar, "")
	t.Setenv(MetricsTokenEnvVar, "")

	srv, err := Start(Config{
		DataDir:           t.TempDir(),
		ControlListenAddr: "127.0.0.1:0",
		EnrollListenAddr:  "127.0.0.1:0",
		TunnelListenAddr:  "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	client := &http.Client{Timeout: 5 * time.Second}
	tokReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/tokens", strings.NewReader(`{"project_id":"proj1","tier":"TIER_2_WORKSPACE_JAIL","ttl_minutes":5}`))
	tokReq.Header.Set(internalTokenHeader, srv.InternalToken())
	tokResp, err := client.Do(tokReq)
	if err != nil || tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("issue token failed: err=%v resp=%v", err, tokResp)
	}
	var issued struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&issued)
	_ = tokResp.Body.Close()

	csrPEM, priv := generateTestCSR(t, "embed-pty-01")
	csrPayload, _ := json.Marshal(tunnelv1.CSRBootstrapRequest{
		JoinToken: issued.Token,
		NodeID:    "embed-pty-01",
		CSRPerm:   csrPEM,
	})
	csrResp, err := client.Post(srv.LocalEnrollHTTPURL()+"/api/v1/bootstrap/csr", "application/json", bytes.NewReader(csrPayload))
	if err != nil || csrResp.StatusCode != http.StatusOK {
		t.Fatalf("CSR bootstrap failed: err=%v resp=%v", err, csrResp)
	}
	var boot tunnelv1.CSRBootstrapResponse
	_ = json.NewDecoder(csrResp.Body).Decode(&boot)
	_ = csrResp.Body.Close()

	tlsCfg := makeNodeClientTLSConfig(t, boot.CACertPEM, boot.CertPEM, priv)
	tlsConn, err := tls.Dial("tcp", srv.TunnelAddr(), tlsCfg)
	if err != nil {
		t.Fatalf("mTLS dial failed: %v", err)
	}
	defer func() { _ = tlsConn.Close() }()

	ymSess, err := yamux.Server(tlsConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatalf("yamux server failed: %v", err)
	}
	defer func() { _ = ymSess.Close() }()

	var mu sync.Mutex
	var gotInputHeaders []tunnelv1.StreamHeader
	var gotInputFrames []tunnelv1.PtyLiveFrame
	var gotLiveHeader tunnelv1.StreamHeader
	liveClosed := make(chan struct{}, 2)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			stream, aErr := ymSess.AcceptStream()
			if aErr != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = stream.Close() }()
				var hdr tunnelv1.StreamHeader
				if rErr := tunnelv1.ReadFrame(stream, &hdr); rErr != nil {
					return
				}
				if strings.HasPrefix(hdr.SessionID, "input:") {
					var f tunnelv1.PtyLiveFrame
					if rErr := tunnelv1.ReadFrame(stream, &f); rErr != nil {
						return
					}
					mu.Lock()
					gotInputHeaders = append(gotInputHeaders, hdr)
					gotInputFrames = append(gotInputFrames, f)
					mu.Unlock()
					return
				}
				if strings.HasPrefix(hdr.SessionID, "live:") {
					mu.Lock()
					gotLiveHeader = hdr
					mu.Unlock()
					_ = tunnelv1.WriteFrame(stream, tunnelv1.PtyLiveFrame{
						SessionID: strings.TrimPrefix(hdr.SessionID, "live:"),
						Type:      "data",
						Data:      []byte("hello-pty-1\n"),
					})
					_ = tunnelv1.WriteFrame(stream, tunnelv1.PtyLiveFrame{
						SessionID: strings.TrimPrefix(hdr.SessionID, "live:"),
						Type:      "data",
						Data:      []byte("hello-pty-2\n"),
					})
					buf := make([]byte, 1)
					_, _ = stream.Read(buf)
					liveClosed <- struct{}{}
				}
			}()
		}
	}()

	// Wait until hub registers the node.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.Hub().ListNodes()) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(srv.Hub().ListNodes()) != 1 {
		t.Fatal("node did not register with embedded hub")
	}

	// 1. POST input frame (JSON byte-array format matching XTermTerminal.tsx).
	postReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/pty/stream?node_id=embed-pty-01&project_id=proj1&session_id=term:1", strings.NewReader(`{"session_id":"term:1","type":"input","data":[108,115,10]}`))
	postReq.Header.Set(internalTokenHeader, srv.InternalToken())
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatalf("POST pty input failed: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST pty input status = %d, want 200", postResp.StatusCode)
	}

	// 2. POST resize frame.
	resizeReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/pty/stream?node_id=embed-pty-01&project_id=proj1&session_id=term:1", strings.NewReader(`{"session_id":"term:1","type":"resize","cols":120,"rows":36}`))
	resizeReq.Header.Set(internalTokenHeader, srv.InternalToken())
	resizeReq.Header.Set("Content-Type", "application/json")
	resizeResp, err := client.Do(resizeReq)
	if err != nil {
		t.Fatalf("POST pty resize failed: %v", err)
	}
	_ = resizeResp.Body.Close()
	if resizeResp.StatusCode != http.StatusOK {
		t.Fatalf("POST pty resize status = %d, want 200", resizeResp.StatusCode)
	}

	// 2b. POST with omitted query session_id adopts trimmed body session_id; Bearer internal token works.
	adoptReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/pty/stream?node_id=embed-pty-01&project_id=proj1", strings.NewReader(`{"session_id":" adopt:1 ","type":"input","data":[120]}`))
	adoptReq.Header.Set("Authorization", "Bearer "+srv.InternalToken())
	adoptReq.Header.Set("Content-Type", "application/json")
	adoptResp, err := client.Do(adoptReq)
	if err != nil {
		t.Fatalf("POST adopt pty failed: %v", err)
	}
	_ = adoptResp.Body.Close()
	if adoptResp.StatusCode != http.StatusOK {
		t.Fatalf("POST adopt pty status = %d, want 200", adoptResp.StatusCode)
	}
	badBearerReq, _ := http.NewRequest(http.MethodPost, srv.ControlHTTPURL()+"/api/v1/pty/stream?node_id=embed-pty-01&project_id=proj1", strings.NewReader(`{"type":"input"}`))
	badBearerReq.Header.Set("Authorization", "Bearer syn_mcp_"+strings.Repeat("z", 32))
	badBearerResp, err := client.Do(badBearerReq)
	if err != nil {
		t.Fatalf("POST bad bearer failed: %v", err)
	}
	_ = badBearerResp.Body.Close()
	if badBearerResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST bad bearer status = %d, want 401", badBearerResp.StatusCode)
	}

	// 3. GET live SSE stream with omitted session_id (defaults to default-proj1).
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.ControlHTTPURL()+"/api/v1/pty/stream?node_id=embed-pty-01&project_id=proj1", nil)
	sseReq.Header.Set(internalTokenHeader, srv.InternalToken())
	sseResp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		sseCancel()
		t.Fatalf("GET pty stream failed: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK {
		sseCancel()
		t.Fatalf("GET pty stream status = %d, want 200", sseResp.StatusCode)
	}
	if ct := sseResp.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := sseResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if xa := sseResp.Header.Get("X-Accel-Buffering"); xa != "no" {
		t.Fatalf("X-Accel-Buffering = %q", xa)
	}

	scanner := bufio.NewScanner(sseResp.Body)
	var lines []string
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			lines = append(lines, line)
		}
		if len(lines) >= 3 {
			break
		}
	}
	sseCancel()
	_ = sseResp.Body.Close()

	if len(lines) < 3 || lines[0] != ": connected" {
		t.Fatalf("unexpected SSE lines: %#v", lines)
	}
	if !strings.Contains(lines[1], `"data":"hello-pty-1\n"`) || !strings.Contains(lines[2], `"data":"hello-pty-2\n"`) {
		t.Fatalf("unexpected SSE payloads: %#v", lines)
	}

	select {
	case <-liveClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected Yamux live stream to close after client context cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	if gotLiveHeader.SessionID != "live:default-proj1" || gotLiveHeader.ProjectID != "proj1" {
		t.Fatalf("unexpected live header: %+v", gotLiveHeader)
	}
	if len(gotInputHeaders) != 3 || gotInputHeaders[0].SessionID != "input:term:1" || gotInputHeaders[2].SessionID != "input:adopt:1" {
		t.Fatalf("unexpected input headers: %+v", gotInputHeaders)
	}
	if string(gotInputFrames[0].Data) != "ls\n" || gotInputFrames[1].Type != "resize" || gotInputFrames[1].Cols != 120 || gotInputFrames[2].SessionID != "adopt:1" {
		t.Fatalf("unexpected input frames: %+v", gotInputFrames)
	}
	_ = ymSess.Close()
	wg.Wait()
}
