package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func postDeliver(t *testing.T, eng *Engine, req DeliverRequest) (*httptest.ResponseRecorder, DeliverResponse) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal DeliverRequest: %v", err)
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/deliver", bytes.NewReader(raw))
	httpReq.Header.Set(modulecontract.ModuleTokenHeader, "deliver-token")
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, httpReq)
	var resp DeliverResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal DeliverResponse: %v", err)
		}
	}
	return rec, resp
}

func TestClampDeliverTimeout(t *testing.T) {
	t.Parallel()
	if got := clampDeliverTimeout(0); got != 3*time.Second {
		t.Fatalf("clampDeliverTimeout(0) = %v, want 3s", got)
	}
	if got := clampDeliverTimeout(250); got != time.Second {
		t.Fatalf("clampDeliverTimeout(250) = %v, want 1s", got)
	}
	if got := clampDeliverTimeout(4500); got != 4500*time.Millisecond {
		t.Fatalf("clampDeliverTimeout(4500) = %v, want 4.5s", got)
	}
	if got := clampDeliverTimeout(30000); got != 10*time.Second {
		t.Fatalf("clampDeliverTimeout(30000) = %v, want 10s", got)
	}
}

func TestDeliverNtfyHeadersAuthRedirectAndErrorSanitization(t *testing.T) {
	t.Parallel()

	var gotAuth, gotPriority, gotTitle, gotTags, gotDedup, gotPath, gotBody string
	ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPriority = r.Header.Get("Priority")
		gotTitle = r.Header.Get("Title")
		gotTags = r.Header.Get("Tags")
		gotDedup = r.Header.Get("X-Synapse-Dedup-Key")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfySrv.Close()

	eng, err := New(Config{ModuleToken: "deliver-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	const bearerSecret = "tk_ntfy_ultra_secret_token_777"
	rec, resp := postDeliver(t, eng, DeliverRequest{
		Channel: ChannelNtfy,
		Message: DeliverMessage{
			Title:    "Edge Node Down",
			Body:     "Monitor mon-edge reported 3 consecutive failures.",
			Severity: SeverityCritical,
			DedupKey: "r1:health.check.down:mon-edge",
			Tags:     []string{"rotating_light", "prod"},
		},
		Ntfy: &NtfyTarget{
			URL:         ntfySrv.URL,
			Topic:       "synapse-ops",
			BearerToken: bearerSecret,
			TimeoutMS:   2000,
		},
	})
	if rec.Code != http.StatusOK || !resp.OK || !resp.Delivered || resp.StatusCode != http.StatusOK || resp.ErrorClass != ErrClassNone {
		t.Fatalf("unexpected ntfy response: code=%d resp=%+v body=%s", rec.Code, resp, rec.Body.String())
	}
	if gotAuth != "Bearer "+bearerSecret || gotPriority != "5" || gotTitle != "Edge Node Down" ||
		gotTags != "rotating_light,prod" || gotDedup != "r1:health.check.down:mon-edge" || gotPath != "/synapse-ops" ||
		!strings.Contains(gotBody, "mon-edge") {
		t.Fatalf("unexpected ntfy request captured: auth=%q prio=%q title=%q tags=%q path=%q body=%q",
			gotAuth, gotPriority, gotTitle, gotTags, gotPath, gotBody)
	}
	if strings.Contains(rec.Body.String(), bearerSecret) {
		t.Fatalf("response leaked ntfy bearer token: %s", rec.Body.String())
	}

	// Redirects must never be followed and upstream body/tokens must never be echoed.
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://169.254.169.254/latest/meta-data")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("upstream-secret-body-leak"))
	}))
	defer redirectSrv.Close()

	recRedir, respRedir := postDeliver(t, eng, DeliverRequest{
		Channel: ChannelNtfy,
		Message: DeliverMessage{Title: "Warn", Body: "Degraded", Severity: SeverityWarning},
		Ntfy:    &NtfyTarget{URL: redirectSrv.URL + "/ops", BearerToken: bearerSecret},
	})
	if respRedir.Delivered || respRedir.StatusCode != http.StatusFound || respRedir.ErrorClass != ErrClassHTTPError {
		t.Fatalf("redirect should fail as http_error: %+v", respRedir)
	}
	if strings.Contains(recRedir.Body.String(), bearerSecret) || strings.Contains(recRedir.Body.String(), "upstream-secret-body-leak") {
		t.Fatalf("redirect error leaked secret or body: %s", recRedir.Body.String())
	}

	// Info severity maps to priority "3".
	_, respInfo := postDeliver(t, eng, DeliverRequest{
		Channel: ChannelNtfy,
		Message: DeliverMessage{Title: "Info", Body: "Informational", Severity: SeverityInfo},
		Ntfy:    &NtfyTarget{URL: ntfySrv.URL + "/ops"},
	})
	if !respInfo.Delivered || gotPriority != "3" {
		t.Fatalf("expected info ntfy priority 3, got prio=%q resp=%+v", gotPriority, respInfo)
	}
}

func TestDeliverWebhookHMACSignatureTimeoutAndSecretSafety(t *testing.T) {
	t.Parallel()

	const signingSecret = "whsec_test_hmac_secret_987654"
	var gotSig string
	var gotPayload []byte

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Synapse-Signature-256")
		gotPayload, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer hookSrv.Close()

	fixedClock := time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)
	eng, err := New(Config{
		ModuleToken: "deliver-token",
		Clock:       func() time.Time { return fixedClock },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec, resp := postDeliver(t, eng, DeliverRequest{
		Channel: ChannelWebhook,
		Message: DeliverMessage{
			Title:    "Backup Failed",
			Body:     "Nightly snapshot verification failed.",
			Severity: SeverityWarning,
			DedupKey: "r-bkp:backup.run.failed:pbs-01",
			Tags:     []string{"backup"},
		},
		Webhook: &WebhookTarget{
			URL:           hookSrv.URL + "/hooks/synapse",
			SigningSecret: signingSecret,
			TimeoutMS:     2500,
		},
	})
	if rec.Code != http.StatusOK || !resp.Delivered || resp.StatusCode != http.StatusAccepted || resp.ErrorClass != ErrClassNone {
		t.Fatalf("unexpected webhook response: code=%d resp=%+v", rec.Code, resp)
	}
	mac := hmac.New(sha256.New, []byte(signingSecret))
	mac.Write(gotPayload)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("X-Synapse-Signature-256 = %q, want %q", gotSig, wantSig)
	}
	if strings.Contains(rec.Body.String(), signingSecret) {
		t.Fatalf("response leaked signing_secret: %s", rec.Body.String())
	}

	// Slow upstream triggers timeout classification without leaking signing_secret.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowSrv.Close()

	recSlow, respSlow := postDeliver(t, eng, DeliverRequest{
		Channel: ChannelWebhook,
		Message: DeliverMessage{Title: "Slow", Body: "Body", Severity: SeverityInfo},
		Webhook: &WebhookTarget{URL: slowSrv.URL, SigningSecret: signingSecret, TimeoutMS: 1000},
	})
	if respSlow.Delivered || respSlow.ErrorClass != ErrClassTimeout {
		t.Fatalf("expected timeout error_class, got %+v", respSlow)
	}
	if strings.Contains(recSlow.Body.String(), signingSecret) {
		t.Fatalf("timeout response leaked signing_secret: %s", recSlow.Body.String())
	}
}

func TestDeliverSSRFProbeGuardDNSAndTLSClassification(t *testing.T) {
	t.Parallel()

	untrustedTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(untrustedTLS.Close)

	guard := NewProbeGuard(func(_ context.Context, host string) ([]net.IP, error) {
		if host == "nxdomain.example.invalid" {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		return []net.IP{net.ParseIP("169.254.169.254")}, nil
	})
	eng, err := New(Config{
		ModuleToken: "deliver-token",
		Guard:       guard,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	cases := []struct {
		name       string
		url        string
		wantClass  string
		forbidLeak string
	}{
		{
			name:      "cloud metadata IPv4 literal blocked",
			url:       "http://169.254.169.254/latest/meta-data",
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "IPv4-mapped metadata IPv6 literal blocked",
			url:       "http://[::ffff:169.254.169.254]/hook",
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "unspecified 0.0.0.0 blocked",
			url:       "http://0.0.0.0:8080/hook",
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "zoned IPv6 link-local blocked",
			url:       "http://[fe80::1%25eth0]/hook",
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "DNS resolving to link-local metadata blocked",
			url:       "https://rebind.example.invalid/hook",
			wantClass: ErrClassBlockedAddress,
		},
		{
			name:      "DNS failure classified as dns",
			url:       "https://nxdomain.example.invalid/hook",
			wantClass: ErrClassDNS,
		},
		{
			name:       "URL with embedded userinfo rejected without echoing password",
			url:        "https://admin:url_embedded_secret_pw@hooks.example.invalid/v1",
			wantClass:  ErrClassInvalidTarget,
			forbidLeak: "url_embedded_secret_pw",
		},
		{
			name:      "non-http scheme rejected",
			url:       "file:///etc/passwd",
			wantClass: ErrClassInvalidTarget,
		},
		{
			name:      "untrusted TLS certificate classified as tls",
			url:       untrustedTLS.URL + "/hook",
			wantClass: ErrClassTLS,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, resp := postDeliver(t, eng, DeliverRequest{
				Channel: ChannelWebhook,
				Message: DeliverMessage{Title: "Alert", Body: "Test", Severity: SeverityWarning},
				Webhook: &WebhookTarget{URL: tc.url, SigningSecret: "secret-should-never-echo"},
			})
			if rec.Code != http.StatusOK || resp.Delivered || resp.ErrorClass != tc.wantClass {
				t.Fatalf("got code=%d resp=%+v, want error_class=%s", rec.Code, resp, tc.wantClass)
			}
			if strings.Contains(rec.Body.String(), "secret-should-never-echo") {
				t.Fatalf("response leaked signing secret: %s", rec.Body.String())
			}
			if tc.forbidLeak != "" && strings.Contains(rec.Body.String(), tc.forbidLeak) {
				t.Fatalf("response leaked URL credential %q: %s", tc.forbidLeak, rec.Body.String())
			}
		})
	}
}

func TestDeliverRejectsMalformedEnvelopes(t *testing.T) {
	t.Parallel()
	eng, err := New(Config{ModuleToken: "deliver-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	bad := []DeliverRequest{
		{Channel: "sms", Message: DeliverMessage{Title: "A", Body: "B", Severity: SeverityInfo}},
		{Channel: ChannelNtfy, Message: DeliverMessage{Title: "A", Body: "B", Severity: SeverityInfo}},
		{Channel: ChannelWebhook, Message: DeliverMessage{Title: "A", Body: "B", Severity: SeverityInfo}},
		{Channel: ChannelSMTP, Message: DeliverMessage{Title: "A", Body: "B", Severity: SeverityInfo}},
		{Channel: ChannelNtfy, Message: DeliverMessage{Title: "A", Body: "B", Severity: "fatal"}, Ntfy: &NtfyTarget{URL: "https://ntfy.example.invalid/ops"}},
		{Channel: ChannelNtfy, Message: DeliverMessage{Title: "A", Body: "", Severity: SeverityInfo}, Ntfy: &NtfyTarget{URL: "https://ntfy.example.invalid/ops"}},
	}
	for i, req := range bad {
		rec, _ := postDeliver(t, eng, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d: status=%d, want 400; body=%s", i, rec.Code, rec.Body.String())
		}
	}

	// Direct Deliver edge cases: unsupported channel, bad ntfy topic/header control chars, and empty DNS answer.
	if res := eng.Deliver(context.Background(), DeliverRequest{Channel: "unknown"}); res.ErrorClass != ErrClassInvalidTarget {
		t.Fatalf("unexpected direct Deliver unknown channel: %+v", res)
	}
	for _, ntfyReq := range []DeliverRequest{
		{Channel: ChannelNtfy, Message: DeliverMessage{Title: "Bad\r\nTitle", Body: "B", Severity: SeverityInfo}, Ntfy: &NtfyTarget{URL: "https://ntfy.example.invalid/ops"}},
		{Channel: ChannelNtfy, Message: DeliverMessage{Title: "Ok", Body: "B", Severity: SeverityInfo, Tags: []string{"bad,tag"}}, Ntfy: &NtfyTarget{URL: "https://ntfy.example.invalid/ops"}},
		{Channel: ChannelNtfy, Message: DeliverMessage{Title: "Ok", Body: "B", Severity: SeverityInfo}, Ntfy: &NtfyTarget{URL: "https://ntfy.example.invalid", Topic: "../bad"}},
	} {
		if _, resp := postDeliver(t, eng, ntfyReq); resp.ErrorClass != ErrClassInvalidTarget {
			t.Fatalf("expected invalid_target for %+v, got %+v", ntfyReq, resp)
		}
	}

	emptyDNSEng, _ := New(Config{
		ModuleToken: "deliver-token",
		Guard:       NewProbeGuard(func(context.Context, string) ([]net.IP, error) { return nil, nil }),
	})
	if _, resp := postDeliver(t, emptyDNSEng, DeliverRequest{
		Channel: ChannelNtfy,
		Message: DeliverMessage{Title: "Info", Body: "Body", Severity: SeverityInfo},
		Ntfy:    &NtfyTarget{URL: "https://empty-dns.example.invalid/ops"},
	}); resp.ErrorClass != ErrClassDNS {
		t.Fatalf("expected dns error_class for empty DNS slice, got %+v", resp)
	}
}
