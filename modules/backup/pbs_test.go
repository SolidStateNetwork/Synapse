package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type staticGuard struct {
	validateErr error
	checkErr    error
	dialErr     error
}

func (g staticGuard) ValidateURL(rawURL string) error {
	if g.validateErr != nil {
		return g.validateErr
	}
	return NewProbeGuard(nil).ValidateURL(rawURL)
}

func (g staticGuard) CheckHost(ctx context.Context, host string) error {
	if g.checkErr != nil {
		return g.checkErr
	}
	return NewProbeGuard(nil).CheckHost(ctx, host)
}

func (g staticGuard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if g.dialErr != nil {
		return nil, g.dialErr
	}
	return NewProbeGuard(nil).DialContext(ctx, network, addr)
}

func TestPBSStatusScenariosAndZeroLeaks(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	const secretID = "backup@pbs!synapse"
	const secretVal = "pbs-super-secret-token-xyz-99"

	t.Run("healthy datastore", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "PBSAPIToken="+secretID+":"+secretVal {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/api2/json/admin/datastore/main-ds/snapshots":
				ts := fixedNow.Add(-2 * time.Hour).Unix()
				fmt.Fprintf(w, `{"data":[{"backup-time":%d,"verification":{"state":"ok"}}]}`, ts)
			case "/api2/json/nodes/localhost/tasks":
				if r.URL.Query().Get("typefilter") != "verify" {
					t.Errorf("expected typefilter=verify, got %q", r.URL.Query().Get("typefilter"))
				}
				_, _ = w.Write([]byte(`{"data":[{"status":"OK"},{"status":"RUNNING"}]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		eng, _ := New(Config{Clock: func() time.Time { return fixedNow }, HTTPClient: srv.Client()})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if !resp.OK || !resp.Healthy || resp.SnapshotCount != 1 || resp.Stale || resp.UnverifiedCount != 0 || resp.FailedVerifyCount != 0 || resp.ErrorClass != PBSErrNone {
			t.Fatalf("unexpected healthy response: %+v", resp)
		}
		assertNoPBSLeak(t, resp, srv.URL, secretID, secretVal)
	})

	t.Run("stale unverified and failed verify task", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api2/json/admin/datastore/prod-ds/snapshots":
				ts := fixedNow.Add(-48 * time.Hour).Unix()
				fmt.Fprintf(w, `{"data":[{"backup-time":%d},{"backup-time":%d,"verification":{"state":"failed"}}]}`, ts, ts-60)
			case "/api2/json/nodes/pbs1/tasks":
				_, _ = w.Write([]byte(`{"data":[{"status":"OK"},{"status":"WARNINGS: 1"}]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		eng, _ := New(Config{Clock: func() time.Time { return fixedNow }, HTTPClient: srv.Client()})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "prod-ds",
			Node:       "pbs1",
			AuthID:     secretID,
			AuthSecret: secretVal,
			StaleHours: 24,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if resp.Healthy || !resp.Stale || resp.SnapshotCount != 2 || resp.UnverifiedCount != 2 || resp.FailedVerifyCount != 1 {
			t.Fatalf("unexpected unhealthy response: %+v", resp)
		}
		assertNoPBSLeak(t, resp, srv.URL, secretID, secretVal)
	})

	t.Run("empty datastore marked stale and unhealthy", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"data":[]}`))
		}))
		defer srv.Close()

		eng, _ := New(Config{Clock: func() time.Time { return fixedNow }, HTTPClient: srv.Client()})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "empty-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if resp.Healthy || !resp.Stale || resp.SnapshotCount != 0 || resp.LatestBackupAt != "" {
			t.Fatalf("unexpected empty datastore response: %+v", resp)
		}
	})

	t.Run("auth error 401 never echoes body or token", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, "bad token %s at %s", secretVal, r.Host)
		}))
		defer srv.Close()

		eng, _ := New(Config{HTTPClient: srv.Client()})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if resp.Healthy || resp.ErrorClass != PBSErrAuthError {
			t.Fatalf("got ErrorClass=%q, want auth_error", resp.ErrorClass)
		}
		assertNoPBSLeak(t, resp, srv.URL, secretID, secretVal)
	})

	t.Run("ssrf link-local metadata blocked", func(t *testing.T) {
		t.Parallel()
		eng, _ := New(Config{})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    "http://169.254.169.254:8007",
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if resp.Healthy || resp.ErrorClass != PBSErrBlockedAddress {
			t.Fatalf("got ErrorClass=%q, want blocked_address", resp.ErrorClass)
		}
		assertNoPBSLeak(t, resp, "169.254.169.254", secretID, secretVal)
	})

	t.Run("redirect blocked", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:9/evil", http.StatusFound)
		}))
		defer srv.Close()

		eng, _ := New(Config{HTTPClient: srv.Client()})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if resp.Healthy || resp.ErrorClass != PBSErrInvalidTarget {
			t.Fatalf("got ErrorClass=%q, want invalid_target", resp.ErrorClass)
		}
		assertNoPBSLeak(t, resp, srv.URL, secretID, secretVal)
	})

	t.Run("response over 2 MiB capped", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("A"), MaxPBSResponseBytes+128))
		}))
		defer srv.Close()

		eng, _ := New(Config{HTTPClient: srv.Client()})
		resp, err := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if err != nil {
			t.Fatalf("CheckPBSStatus: %v", err)
		}
		if resp.Healthy || resp.ErrorClass != PBSErrBadResponse {
			t.Fatalf("got ErrorClass=%q, want bad_response", resp.ErrorClass)
		}
	})

	t.Run("500 upstream error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		eng, _ := New(Config{HTTPClient: srv.Client()})
		resp, _ := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if resp.ErrorClass != PBSErrUpstreamError {
			t.Fatalf("got %q, want upstream_error", resp.ErrorClass)
		}
	})

	t.Run("dns and timeout error classes", func(t *testing.T) {
		t.Parallel()
		dnsEng, _ := New(Config{Guard: staticGuard{checkErr: &net.DNSError{Err: "no such host", Name: "pbs.invalid"}}})
		resp, _ := dnsEng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    "https://pbs.invalid:8007",
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if resp.ErrorClass != PBSErrDNS {
			t.Fatalf("got %q, want dns", resp.ErrorClass)
		}

		toEng, _ := New(Config{Guard: staticGuard{checkErr: context.DeadlineExceeded}})
		resp, _ = toEng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    "https://pbs.invalid:8007",
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
			TimeoutMS:  500,
		})
		if resp.ErrorClass != PBSErrTimeout {
			t.Fatalf("got %q, want timeout", resp.ErrorClass)
		}
	})

	t.Run("tls verification failure classified as tls", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"data":[]}`))
		}))
		defer srv.Close()

		// Use default untrusted HTTP client so the self-signed cert triggers TLS error.
		eng, _ := New(Config{})
		resp, _ := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if resp.ErrorClass != PBSErrTLS {
			t.Fatalf("got %q, want tls", resp.ErrorClass)
		}
	})

	t.Run("invalid target fields sanitized", func(t *testing.T) {
		t.Parallel()
		eng, _ := New(Config{})
		badReqs := []PBSStatusRequest{
			{BaseURL: "https://example.invalid:8007", Datastore: "../etc", AuthID: secretID, AuthSecret: secretVal},
			{BaseURL: "https://example.invalid:8007", Datastore: "main-ds", Node: "bad/node", AuthID: secretID, AuthSecret: secretVal},
			{BaseURL: "https://example.invalid:8007", Datastore: "main-ds", AuthID: "bad:id", AuthSecret: secretVal},
			{BaseURL: "https://example.invalid:8007", Datastore: "main-ds", AuthID: secretID, AuthSecret: ""},
			{BaseURL: "https://example.invalid:8007?x=1", Datastore: "main-ds", AuthID: secretID, AuthSecret: secretVal},
			{BaseURL: "ftp://example.invalid:8007", Datastore: "main-ds", AuthID: secretID, AuthSecret: secretVal},
		}
		for _, req := range badReqs {
			resp, err := eng.CheckPBSStatus(context.Background(), req)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if resp.Healthy || resp.ErrorClass != PBSErrInvalidTarget {
				t.Fatalf("req=%+v got %+v, want invalid_target", req, resp)
			}
			if strings.Contains(resp.Datastore, "..") {
				t.Fatalf("invalid datastore echoed: %q", resp.Datastore)
			}
		}
	})

	t.Run("bad json and envelope validation via HTTP", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"data":[{"backup-time":0}]}`))
		}))
		defer srv.Close()

		eng, _ := New(Config{HTTPClient: srv.Client()})
		resp, _ := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL:    srv.URL,
			Datastore:  "main-ds",
			AuthID:     secretID,
			AuthSecret: secretVal,
		})
		if resp.ErrorClass != PBSErrBadResponse {
			t.Fatalf("got %q, want bad_response", resp.ErrorClass)
		}

		badBody, _ := json.Marshal(PBSStatusRequest{StaleHours: -1})
		rec := httptest.NewRecorder()
		eng.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/pbs-status", bytes.NewReader(badBody)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("timeout clamping and non-2xx bad response and bad task json", func(t *testing.T) {
		t.Parallel()
		if got := clampPBSTimeout(5000); got != 5*time.Second {
			t.Fatalf("clampPBSTimeout(5000) = %v, want 5s", got)
		}
		if got := clampPBSTimeout(99999); got != MaxPBSTimeoutMS*time.Millisecond {
			t.Fatalf("clampPBSTimeout(99999) = %v, want %dms", got, MaxPBSTimeoutMS)
		}
		notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer notFoundSrv.Close()
		eng, _ := New(Config{HTTPClient: notFoundSrv.Client()})
		resp, _ := eng.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL: notFoundSrv.URL, Datastore: "ds", AuthID: secretID, AuthSecret: secretVal, TimeoutMS: 5000,
		})
		if resp.ErrorClass != PBSErrBadResponse {
			t.Fatalf("404 got %q, want bad_response", resp.ErrorClass)
		}

		badTaskSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "snapshots") {
				fmt.Fprintf(w, `{"data":[{"backup-time":%d,"verification":{"state":"ok"}}]}`, fixedNow.Unix())
				return
			}
			_, _ = w.Write([]byte(`{"data":null}`))
		}))
		defer badTaskSrv.Close()
		eng2, _ := New(Config{HTTPClient: badTaskSrv.Client(), Clock: func() time.Time { return fixedNow }})
		resp, _ = eng2.CheckPBSStatus(context.Background(), PBSStatusRequest{
			BaseURL: badTaskSrv.URL, Datastore: "ds", AuthID: secretID, AuthSecret: secretVal,
		})
		if resp.ErrorClass != PBSErrBadResponse {
			t.Fatalf("bad task json got %q, want bad_response", resp.ErrorClass)
		}
	})
}

func TestClassifyPBSErrorHelper(t *testing.T) {
	t.Parallel()
	if got := classifyPBSError(nil); got != PBSErrNone {
		t.Fatalf("got %q, want empty", got)
	}
	if got := classifyPBSError(errors.New("connection reset")); got != PBSErrUpstreamError {
		t.Fatalf("got %q, want upstream_error", got)
	}
}

func assertNoPBSLeak(t *testing.T, resp PBSStatusResponse, rawURL, authID, authSecret string) {
	t.Helper()
	b, _ := json.Marshal(resp)
	s := string(b)
	for _, needle := range []string{rawURL, authID, authSecret, "169.254.169.254"} {
		if needle != "" && strings.Contains(s, needle) {
			t.Fatalf("PBS response leaked %q: %s", needle, s)
		}
	}
}
