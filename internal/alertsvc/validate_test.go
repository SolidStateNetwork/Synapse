package alertsvc

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDecodeJSONStrictness(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "valid rule input", body: `{"id":"rule-1","name":"Rule 1","enabled":true,"event_types":["health.check.down"]}`, wantErr: false},
		{name: "null literal rejected", body: `null`, wantErr: true},
		{name: "unknown field rejected", body: `{"id":"rule-1","name":"Rule 1","unknown":1}`, wantErr: true},
		{name: "trailing json rejected", body: `{"id":"rule-1","name":"Rule 1"}{"extra":true}`, wantErr: true},
		{name: "oversized body rejected", body: `{"id":"rule-1","name":"` + strings.Repeat("a", (1<<20)+10) + `"}`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var dst RuleInput
			err := DecodeJSON(strings.NewReader(tc.body), &dst)
			if tc.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("DecodeJSON error = %v, want ErrInvalidInput", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("DecodeJSON unexpected error: %v", err)
			}
		})
	}
}

func TestValidateRuleInputCases(t *testing.T) {
	t.Parallel()

	base := RuleInput{
		ID:         "valid-rule-01",
		Name:       "Valid Rule",
		Enabled:    true,
		EventTypes: []string{EventHealthCheckDown},
		Severities: []string{SeverityWarning, SeverityCritical},
		Channels:   []string{ChannelNtfy},
	}

	tests := []struct {
		name    string
		mutate  func(*RuleInput)
		wantErr bool
	}{
		{name: "baseline valid", mutate: func(*RuleInput) {}, wantErr: false},
		{name: "bare entity filter", mutate: func(r *RuleInput) { r.EntityFilter = "mon-edge-01" }, wantErr: false},
		{name: "monitor entity filter", mutate: func(r *RuleInput) { r.EntityFilter = "monitor:mon-edge-01" }, wantErr: false},
		{name: "node entity filter", mutate: func(r *RuleInput) { r.EntityFilter = "node:node-01" }, wantErr: false},
		{name: "tag entity filter", mutate: func(r *RuleInput) { r.EntityFilter = "tag:prod" }, wantErr: false},
		{name: "valid quiet hours overnight", mutate: func(r *RuleInput) {
			r.QuietHours = &QuietHours{Start: "22:30", End: "06:45", BypassSeverities: []string{SeverityCritical}}
		}, wantErr: false},
		{name: "valid escalation chain", mutate: func(r *RuleInput) {
			r.Escalation = []EscalationStep{
				{Step: 1, EscalateAfterS: 300, Channels: []string{ChannelWebhook}},
				{Step: 2, EscalateAfterS: 900, Channels: []string{ChannelSMTP}},
			}
		}, wantErr: false},
		{name: "too short id", mutate: func(r *RuleInput) { r.ID = "a" }, wantErr: true},
		{name: "uppercase id rejected", mutate: func(r *RuleInput) { r.ID = "Rule-01" }, wantErr: true},
		{name: "leading hyphen id rejected", mutate: func(r *RuleInput) { r.ID = "-rule-01" }, wantErr: true},
		{name: "empty name rejected", mutate: func(r *RuleInput) { r.Name = "   " }, wantErr: true},
		{name: "control char in name rejected", mutate: func(r *RuleInput) { r.Name = "Bad\nName" }, wantErr: true},
		{name: "overlong name rejected", mutate: func(r *RuleInput) { r.Name = strings.Repeat("x", 81) }, wantErr: true},
		{name: "empty event_types rejected", mutate: func(r *RuleInput) { r.EventTypes = nil }, wantErr: true},
		{name: "invalid event_type rejected", mutate: func(r *RuleInput) { r.EventTypes = []string{"INVALID"} }, wantErr: true},
		{name: "self alerts.* event_type rejected", mutate: func(r *RuleInput) { r.EventTypes = []string{TopicIncidentOpened} }, wantErr: true},
		{name: "invalid severity rejected", mutate: func(r *RuleInput) { r.Severities = []string{"fatal"} }, wantErr: true},
		{name: "unknown entity filter prefix rejected", mutate: func(r *RuleInput) { r.EntityFilter = "host:abc" }, wantErr: true},
		{name: "invalid entity filter slug rejected", mutate: func(r *RuleInput) { r.EntityFilter = "bad/slug" }, wantErr: true},
		{name: "invalid channel rejected", mutate: func(r *RuleInput) { r.Channels = []string{"telegram"} }, wantErr: true},
		{name: "quiet hours bad HH:MM rejected", mutate: func(r *RuleInput) {
			r.QuietHours = &QuietHours{Start: "25:00", End: "07:00"}
		}, wantErr: true},
		{name: "quiet hours identical start/end rejected", mutate: func(r *RuleInput) {
			r.QuietHours = &QuietHours{Start: "08:00", End: "08:00"}
		}, wantErr: true},
		{name: "quiet hours bad bypass severity rejected", mutate: func(r *RuleInput) {
			r.QuietHours = &QuietHours{Start: "22:00", End: "07:00", BypassSeverities: []string{"urgent"}}
		}, wantErr: true},
		{name: "escalation non-increasing step rejected", mutate: func(r *RuleInput) {
			r.Escalation = []EscalationStep{
				{Step: 2, EscalateAfterS: 300, Channels: []string{ChannelNtfy}},
				{Step: 1, EscalateAfterS: 600, Channels: []string{ChannelSMTP}},
			}
		}, wantErr: true},
		{name: "escalation empty channels rejected", mutate: func(r *RuleInput) {
			r.Escalation = []EscalationStep{{Step: 1, EscalateAfterS: 60}}
		}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := base
			tc.mutate(&in)
			_, err := normalizeRuleInput(in)
			if tc.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("normalizeRuleInput(%s) = %v, want ErrInvalidInput", tc.name, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("normalizeRuleInput(%s) unexpected error: %v", tc.name, err)
			}
		})
	}
}

func TestValidateSilenceAndChannelConfigCases(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	validSil := SilenceInput{
		ID:       "sil-01",
		Reason:   "Maintenance window",
		Matcher:  SilenceMatcher{RuleID: "valid-rule"},
		StartsAt: "2026-12-17T12:00:00Z",
		EndsAt:   "2026-12-17T13:00:00Z",
	}
	if _, err := normalizeSilenceInput("admin", now, validSil); err != nil {
		t.Fatalf("valid silence rejected: %v", err)
	}

	badSilCases := []SilenceInput{
		{ID: "BAD", Reason: "ok", Matcher: SilenceMatcher{RuleID: "valid-rule"}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
		{ID: "sil-01", Reason: "", Matcher: SilenceMatcher{RuleID: "valid-rule"}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
		{ID: "sil-01", Reason: "ok", Matcher: SilenceMatcher{}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
		{ID: "sil-01", Reason: "ok", Matcher: SilenceMatcher{RuleID: "valid-rule"}, StartsAt: "2026-12-17T13:00:00Z", EndsAt: "2026-12-17T12:00:00Z"},
		{ID: "sil-01", Reason: "ok", Matcher: SilenceMatcher{Severity: "bogus"}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
		{ID: "sil-01", Reason: "ok", Matcher: SilenceMatcher{EventType: "NOT_EVENT"}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
		{ID: "sil-01", Reason: "ok", Matcher: SilenceMatcher{EntityID: "bad:colon"}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
		{ID: "sil-01", Reason: "ok", Matcher: SilenceMatcher{Tags: []string{"bad,comma"}}, StartsAt: validSil.StartsAt, EndsAt: validSil.EndsAt},
	}
	for i, bad := range badSilCases {
		if _, err := normalizeSilenceInput("admin", now, bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("bad silence case %d = %v, want ErrInvalidInput", i, err)
		}
	}
	if _, err := normalizeSilenceInput("", now, validSil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor silence = %v, want ErrInvalidInput", err)
	}

	// Channel configuration validation (ntfy, webhook, smtp).
	if _, err := validateChannelConfigInput(ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "https://ntfy.example.invalid", Topic: "synapse-ops", BearerToken: "tk_valid_123", TimeoutMS: 3000},
	}); err != nil {
		t.Fatalf("valid ntfy rejected: %v", err)
	}
	if _, err := validateChannelConfigInput(ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "http://169.254.169.254/latest/meta-data"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("link-local metadata ntfy URL = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "https://ntfy.example.invalid", BearerToken: "bad space token"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ntfy token with space = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelWebhook, ChannelConfigInput{
		Webhook: &WebhookConfig{URL: "https://hooks.example.invalid/alerts", SigningSecret: "whsec_test_123", TimeoutMS: 2500},
	}); err != nil {
		t.Fatalf("valid webhook rejected: %v", err)
	}
	if _, err := validateChannelConfigInput(ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{
			Host: "smtp.example.invalid", Port: 587, Username: "alerts@example.invalid", Password: "smtp-password-secret",
			From: "alerts@example.invalid", To: []string{"ops@example.invalid"}, TimeoutMS: 4000,
		},
	}); err != nil {
		t.Fatalf("valid smtp rejected: %v", err)
	}
	if _, err := validateChannelConfigInput(ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{
			Host: "smtp.example.invalid", Port: 587, Username: "only-user-no-pass",
			From: "alerts@example.invalid", To: []string{"ops@example.invalid"},
		},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("smtp mismatched user/pass = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{
			Host: "smtp.example.invalid", Port: 587,
			From: "alerts@example.invalid\r\nBcc:evil@example.invalid", To: []string{"ops@example.invalid"},
		},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("smtp CRLF injection = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput("slack", ChannelConfigInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unsupported channel = %v, want ErrInvalidInput", err)
	}
	// Extra channel & clean-room edge cases (IPv6 literals, cross-populated fields, bad topics/ports).
	if _, err := validateChannelConfigInput(ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "https://ntfy.example.invalid"}, Webhook: &WebhookConfig{URL: "https://hooks.example.invalid"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("cross-populated ntfy+webhook = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "https://ntfy.example.invalid", Topic: "bad/topic"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad ntfy topic = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelWebhook, ChannelConfigInput{
		Webhook: &WebhookConfig{URL: "https://hooks.example.invalid/ bad"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("webhook URL with space = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{Host: "169.254.169.254", Port: 587, From: "a@example.invalid", To: []string{"b@example.invalid"}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blocked SMTP literal = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{Host: "smtp.example.invalid", Port: 0, From: "a@example.invalid", To: []string{"b@example.invalid"}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("zero SMTP port = %v, want ErrInvalidInput", err)
	}
	if _, err := validateChannelConfigInput(ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{Host: "smtp.example.invalid", Port: 587, From: "a@example.invalid", To: []string{"not-an-email"}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid SMTP recipient = %v, want ErrInvalidInput", err)
	}
	if isCleanRoomSafeText("Reachable at [2001:db8::1%eth0]:443") {
		t.Fatal("expected zoned IPv6 literal to fail clean-room check")
	}
	if isCleanRoomSafeText("Reachable at [2001:db8::1]:443") {
		t.Fatal("expected IPv6 literal to fail clean-room check")
	}
	if isCleanRoomSafeText("Host 192.0.2.10 unreachable") {
		t.Fatal("expected IPv4 literal to fail clean-room check")
	}
	if isCleanRoomSafeText("Control\x00char") {
		t.Fatal("expected control char to fail clean-room check")
	}
	if isCleanRoomSafeText("Authorization Bearer abcdef123") {
		t.Fatal("expected Bearer token marker to fail clean-room check")
	}
	if !isCleanRoomSafeText("Monitor mon-edge-01 recovered after 2 checks") {
		t.Fatal("expected clean summary text to pass clean-room check")
	}
	if _, err := normalizeRuleInput(RuleInput{
		ID: "esc-bad-delay", Name: "Bad Delay", EventTypes: []string{EventHealthCheckDown},
		Escalation: []EscalationStep{{Step: 1, EscalateAfterS: 0, Channels: []string{ChannelNtfy}}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("zero delay on step 1 = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeRuleInput(RuleInput{
		ID: "esc-bad-chan", Name: "Bad Chan", EventTypes: []string{EventHealthCheckDown},
		Escalation: []EscalationStep{{Step: 1, EscalateAfterS: 60, Channels: []string{"invalid"}}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid escalation channel = %v, want ErrInvalidInput", err)
	}
}
