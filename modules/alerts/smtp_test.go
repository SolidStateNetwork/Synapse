package alerts

import (
	"context"
	"net/http"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
)

type mockSMTPSender struct {
	calls atomic.Int32
	last  SMTPDeliverInput
	err   error
}

func (m *mockSMTPSender) Send(_ context.Context, msg SMTPDeliverInput) error {
	m.calls.Add(1)
	m.last = msg
	return m.err
}

func TestDeliverSMTPHeaderInjectionRejectionAndMockPaths(t *testing.T) {
	t.Parallel()

	t.Run("CRLF header injection and blocked host rejected before SMTPSender", func(t *testing.T) {
		t.Parallel()
		mock := &mockSMTPSender{}
		eng, err := New(Config{
			ModuleToken: "deliver-token",
			SMTPSender:  mock,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		cases := []struct {
			name      string
			title     string
			target    SMTPTarget
			wantClass string
		}{
			{
				name:  "CRLF in from header",
				title: "Alert",
				target: SMTPTarget{
					Host: "127.0.0.1",
					Port: 587,
					From: "alerts@example.invalid\r\nBcc: attacker@evil.invalid",
					To:   []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "LF in recipient address",
				title: "Alert",
				target: SMTPTarget{
					Host: "127.0.0.1",
					Port: 587,
					From: "alerts@example.invalid",
					To:   []string{"ops@example.invalid\nCc: leak@evil.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "CRLF in explicit smtp subject",
				title: "Alert",
				target: SMTPTarget{
					Host:    "127.0.0.1",
					Port:    587,
					From:    "alerts@example.invalid",
					To:      []string{"ops@example.invalid"},
					Subject: "Alert\r\nX-Injected: 1",
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "CRLF in fallback message title subject",
				title: "Alert\r\nBcc: leak@evil.invalid",
				target: SMTPTarget{
					Host: "127.0.0.1",
					Port: 587,
					From: "alerts@example.invalid",
					To:   []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "CRLF in username",
				title: "Alert",
				target: SMTPTarget{
					Host:     "127.0.0.1",
					Port:     587,
					Username: "user\r\nQUIT",
					Password: "secret",
					From:     "alerts@example.invalid",
					To:       []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "password without username rejected",
				title: "Alert",
				target: SMTPTarget{
					Host:     "127.0.0.1",
					Port:     587,
					Password: "secret-only-password",
					From:     "alerts@example.invalid",
					To:       []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "blocked link-local metadata SMTP host",
				title: "Alert",
				target: SMTPTarget{
					Host: "169.254.169.254",
					Port: 587,
					From: "alerts@example.invalid",
					To:   []string{"ops@example.invalid"},
				},
				wantClass: ErrClassBlockedAddress,
			},
			{
				name:  "invalid port zero",
				title: "Alert",
				target: SMTPTarget{
					Host: "127.0.0.1",
					Port: 0,
					From: "alerts@example.invalid",
					To:   []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "host with unexpected colon",
				title: "Alert",
				target: SMTPTarget{
					Host: "mail.example.invalid:587",
					Port: 587,
					From: "alerts@example.invalid",
					To:   []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "empty recipients list",
				title: "Alert",
				target: SMTPTarget{
					Host: "127.0.0.1",
					Port: 587,
					From: "alerts@example.invalid",
				},
				wantClass: ErrClassInvalidTarget,
			},
			{
				name:  "malformed from address",
				title: "Alert",
				target: SMTPTarget{
					Host: "127.0.0.1",
					Port: 587,
					From: "not-an-email",
					To:   []string{"ops@example.invalid"},
				},
				wantClass: ErrClassInvalidTarget,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec, resp := postDeliver(t, eng, DeliverRequest{
					Channel: ChannelSMTP,
					Message: DeliverMessage{Title: tc.title, Body: "Alert details", Severity: SeverityWarning},
					SMTP:    &tc.target,
				})
				if rec.Code != http.StatusOK || resp.Delivered || resp.ErrorClass != tc.wantClass {
					t.Fatalf("got code=%d resp=%+v, want %s", rec.Code, resp, tc.wantClass)
				}
			})
		}
		if gotCalls := mock.calls.Load(); gotCalls != 0 {
			t.Fatalf("SMTPSender should not be called on invalid/blocked targets, got %d calls", gotCalls)
		}
	})

	t.Run("mock SMTP success incl bracketed IPv6 and failure never leak credentials", func(t *testing.T) {
		t.Parallel()
		const smtpPass = "smtp_vault_password_never_leak_999"

		okMock := &mockSMTPSender{}
		okEng, _ := New(Config{ModuleToken: "deliver-token", SMTPSender: okMock})
		recOK, respOK := postDeliver(t, okEng, DeliverRequest{
			Channel: ChannelSMTP,
			Message: DeliverMessage{Title: "Disk Full", Body: "Root FS at 95%", Severity: SeverityCritical},
			SMTP: &SMTPTarget{
				Host:     "[::1]",
				Port:     587,
				Username: "alerts-bot",
				Password: smtpPass,
				From:     "Synapse Alerts <alerts@example.invalid>",
				To:       []string{"ops@example.invalid"},
			},
		})
		if recOK.Code != http.StatusOK || !respOK.Delivered || respOK.ErrorClass != ErrClassNone {
			t.Fatalf("expected mock SMTP delivery success, got %+v", respOK)
		}
		if okMock.last.Host != "::1" || okMock.last.From != "alerts@example.invalid" || okMock.last.Subject != "Disk Full" {
			t.Fatalf("unexpected normalized SMTPDeliverInput: %+v", okMock.last)
		}
		if strings.Contains(recOK.Body.String(), smtpPass) {
			t.Fatalf("success response leaked SMTP password: %s", recOK.Body.String())
		}

		failMock := &mockSMTPSender{
			err: &textproto.Error{Code: 535, Msg: "auth failed for password " + smtpPass},
		}
		failEng, _ := New(Config{ModuleToken: "deliver-token", SMTPSender: failMock})
		recFail, respFail := postDeliver(t, failEng, DeliverRequest{
			Channel: ChannelSMTP,
			Message: DeliverMessage{Title: "Disk Full", Body: "Root FS at 95%", Severity: SeverityCritical},
			SMTP: &SMTPTarget{
				Host:     "mail.example.invalid",
				Port:     587,
				Username: "alerts-bot",
				Password: smtpPass,
				From:     "alerts@example.invalid",
				To:       []string{"ops@example.invalid"},
			},
		})
		if respFail.Delivered || respFail.StatusCode != 535 || respFail.ErrorClass != ErrClassSMTPError {
			t.Fatalf("expected 535 smtp_error, got %+v", respFail)
		}
		if strings.Contains(recFail.Body.String(), smtpPass) {
			t.Fatalf("failure response leaked SMTP password: %s", recFail.Body.String())
		}
	})
}
