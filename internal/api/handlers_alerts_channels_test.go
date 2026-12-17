package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

func TestAlertsChannelsZeroSecretLeaksAndErrorMappings(t *testing.T) {
	env := newAlertsAPITestEnv(t)
	h := env.h
	adminCookie, adminCSRF, opCookie, _ := bootstrapAdminAndOperator(t, h)
	adminHeaders := map[string]string{auth.CSRFHeaderName: adminCSRF}

	// 1. Initial GET /api/v2/alerts/channels returns deterministic unconfigured ChannelStatus array.
	rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/channels", nil, opCookie, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"channel":"ntfy"`) ||
		!strings.Contains(rec.Body.String(), `"channel":"webhook"`) || !strings.Contains(rec.Body.String(), `"channel":"smtp"`) {
		t.Fatalf("initial GET /channels = %d %s", rec.Code, rec.Body.String())
	}

	const (
		ntfyURL       = "https://ntfy-relay.example.invalid"
		ntfyToken     = "tk_super_secret_ntfy_bearer_9911"
		webhookURL    = "https://webhook-sink.example.invalid/events"
		webhookSecret = "whsec_super_secret_hmac_key_8822"
		smtpHost      = "mail-relay.example.invalid"
		smtpUser      = "alerts-bot@example.invalid"
		smtpPass      = "smtp_super_secret_password_7733"
	)
	sensitiveLiterals := []string{ntfyURL, ntfyToken, webhookURL, webhookSecret, smtpHost, smtpUser, smtpPass}

	assertZeroSecretLeaks := func(label, payload string) {
		t.Helper()
		for _, secret := range sensitiveLiterals {
			if strings.Contains(payload, secret) {
				t.Fatalf("SECURITY VIOLATION: sensitive channel value %q leaked in %s: %s", secret, label, payload)
			}
		}
	}

	// 2. PUT ntfy (flat JSON), webhook (wrapped ChannelConfigInput JSON), and smtp (flat JSON).
	rec = h.doJSON(t, http.MethodPut, "/api/v2/alerts/channels/ntfy", map[string]any{
		"url":          ntfyURL,
		"topic":        "synapse-ops",
		"bearer_token": ntfyToken,
		"timeout_ms":   2500,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Fatalf("PUT /channels/ntfy = %d %s", rec.Code, rec.Body.String())
	}
	assertZeroSecretLeaks("PUT /channels/ntfy response", rec.Body.String())

	rec = h.doJSON(t, http.MethodPut, "/api/v2/alerts/channels/webhook", map[string]any{
		"webhook": map[string]any{
			"url":            webhookURL,
			"signing_secret": webhookSecret,
			"timeout_ms":     3000,
		},
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Fatalf("PUT /channels/webhook = %d %s", rec.Code, rec.Body.String())
	}
	assertZeroSecretLeaks("PUT /channels/webhook response", rec.Body.String())

	rec = h.doJSON(t, http.MethodPut, "/api/v2/alerts/channels/smtp", map[string]any{
		"host":         smtpHost,
		"port":         587,
		"implicit_tls": false,
		"username":     smtpUser,
		"password":     smtpPass,
		"from":         "synapse@example.invalid",
		"to":           []string{"ops@example.invalid"},
		"timeout_ms":   4000,
	}, adminCookie, adminHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Fatalf("PUT /channels/smtp = %d %s", rec.Code, rec.Body.String())
	}
	assertZeroSecretLeaks("PUT /channels/smtp response", rec.Body.String())

	// 3. GET /channels (both admin & operator) and GET /api/v2/audit NEVER expose secrets or URLs.
	for _, actorCookie := range []*http.Cookie{adminCookie, opCookie} {
		listRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts/channels", nil, actorCookie, nil)
		if listRec.Code != http.StatusOK || strings.Count(listRec.Body.String(), `"configured":true`) != 3 {
			t.Fatalf("GET /channels = %d %s", listRec.Code, listRec.Body.String())
		}
		assertZeroSecretLeaks("GET /channels response", listRec.Body.String())
	}

	audRec := h.doJSON(t, http.MethodGet, "/api/v2/audit?limit=50", nil, adminCookie, nil)
	if audRec.Code != http.StatusOK || !strings.Contains(audRec.Body.String(), `"alerts.channel.configured"`) {
		t.Fatalf("GET /api/v2/audit = %d %s", audRec.Code, audRec.Body.String())
	}
	assertZeroSecretLeaks("GET /api/v2/audit response", audRec.Body.String())

	// 4. Invalid channel names, cross-channel payload mismatches, link-local SSRF targets, and bad JSON return 400 without echoing secrets.
	badInputs := []struct {
		path string
		body any
	}{
		{"/api/v2/alerts/channels/telegram", map[string]any{"url": webhookURL}},
		{"/api/v2/alerts/channels/ntfy", map[string]any{"webhook": map[string]any{"url": webhookURL}}},
		{"/api/v2/alerts/channels/webhook", map[string]any{"url": "http://169.254.169.254/latest/meta-data", "signing_secret": webhookSecret}},
		{"/api/v2/alerts/channels/webhook", `{"url":"https://hooks.example.invalid","unknown_field":1}`},
		{"/api/v2/alerts/channels/webhook", `{malformed`},
		{"/api/v2/alerts/channels/webhook", `null`},
	}
	for _, tc := range badInputs {
		badRec := h.doJSON(t, http.MethodPut, tc.path, tc.body, adminCookie, adminHeaders)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s (%v) = %d %s, want 400", tc.path, tc.body, badRec.Code, badRec.Body.String())
		}
		assertZeroSecretLeaks("400 error response on "+tc.path, badRec.Body.String())
	}

	// 5. DELETE /channels/<name>: 200 -> 404 on second delete, 400 on unknown channel.
	delRec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/channels/webhook", nil, adminCookie, adminHeaders)
	if delRec.Code != http.StatusOK || !strings.Contains(delRec.Body.String(), `"deleted":"webhook"`) {
		t.Fatalf("DELETE /channels/webhook = %d %s", delRec.Code, delRec.Body.String())
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/channels/webhook", nil, adminCookie, adminHeaders); rec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE /channels/webhook = %d, want 404", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/channels/telegram", nil, adminCookie, adminHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE /channels/telegram = %d, want 400", rec.Code)
	}

	// 6. Nil SecretStore maps ErrSecretsUnavailable -> 503; closed DB maps internal errors -> 500 without leaking raw SQL.
	noSecSvc, err := alertsvc.New(alertsvc.Config{
		Store:  h.store,
		Audit:  h.audit,
		Outbox: env.outbox,
		Clock:  func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.server.deps.Alerts = noSecSvc
	if rec := h.doJSON(t, http.MethodPut, "/api/v2/alerts/channels/ntfy", map[string]any{"url": ntfyURL}, adminCookie, adminHeaders); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT /channels/ntfy without SecretStore = %d, want 503", rec.Code)
	}
	if rec := h.doJSON(t, http.MethodDelete, "/api/v2/alerts/channels/ntfy", nil, adminCookie, adminHeaders); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("DELETE /channels/ntfy without SecretStore = %d, want 503", rec.Code)
	}

	// Closed store produces sanitized 500 without SQL driver internals.
	sess, err := h.auth.AuthenticateSession(context.Background(), adminCookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	_ = sess
	// Exercise ErrInvalidResult -> 502 mapping via corrupt module JSON, then closed store -> sanitized 500 without SQL driver internals.
	h.server.deps.Alerts = env.svc
	env.caller.mu.Lock()
	env.caller.handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false}`))
	})
	env.caller.mu.Unlock()
	if rec := h.doJSON(t, http.MethodPost, "/api/v2/alerts/briefings", map[string]any{"window_hours": 24}, adminCookie, adminHeaders); rec.Code != http.StatusBadGateway {
		t.Fatalf("corrupt module briefing response = %d %s, want 502", rec.Code, rec.Body.String())
	}

	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v2/alerts/rules", "/api/v2/alerts/silences", "/api/v2/alerts/channels", "/api/v2/alerts/incidents", "/api/v2/alerts/deliveries", "/api/v2/alerts/briefings"} {
		dbRec := httptest.NewRecorder()
		dbReq := httptest.NewRequest(http.MethodGet, p, nil)
		h.server.serveAlertsSubpath(dbRec, dbReq, sess, strings.Split(strings.TrimPrefix(p, "/api/v2/alerts/"), "/"))
		if dbRec.Code != http.StatusInternalServerError || strings.Contains(dbRec.Body.String(), "SQL") || strings.Contains(dbRec.Body.String(), "sql:") {
			t.Fatalf("closed store GET %s = %d %s, want sanitized 500", p, dbRec.Code, dbRec.Body.String())
		}
	}
}
