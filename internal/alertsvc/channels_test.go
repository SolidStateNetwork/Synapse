package alertsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestChannelSecretsVaultIsolationStatusRedactionAndAuditSafety(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	const (
		secretNtfyURL     = "https://ntfy-private-relay.example.invalid/push"
		secretNtfyToken   = "tk_ntfy_super_secret_991122"
		secretWebhookURL  = "https://hooks-private.example.invalid/ingest/abc"
		secretWebhookHMAC = "whsec_hmac_signing_key_887766"
		secretSMTPPass    = "smtp_ultra_secret_password_554433"
	)

	// Unconfigured initial status.
	st0, err := h.svc.GetChannelStatus(ctx, ChannelNtfy)
	if err != nil || st0.Configured || st0.Channel != ChannelNtfy || st0.UpdatedAt != "" {
		t.Fatalf("initial GetChannelStatus = %+v (%v)", st0, err)
	}

	// Configure all 3 channels via Vault.
	ntfyStatus, err := h.svc.SetChannelConfig(ctx, "admin", ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{
			URL:         secretNtfyURL,
			Topic:       "synapse-prod",
			BearerToken: secretNtfyToken,
			TimeoutMS:   3000,
		},
	})
	if err != nil || !ntfyStatus.Configured || ntfyStatus.UpdatedAt == "" {
		t.Fatalf("SetChannelConfig ntfy = %+v (%v)", ntfyStatus, err)
	}

	if _, err := h.svc.SetChannelConfig(ctx, "admin", ChannelWebhook, ChannelConfigInput{
		Webhook: &WebhookConfig{
			URL:           secretWebhookURL,
			SigningSecret: secretWebhookHMAC,
			TimeoutMS:     3000,
		},
	}); err != nil {
		t.Fatalf("SetChannelConfig webhook: %v", err)
	}

	if _, err := h.svc.SetChannelConfig(ctx, "admin", ChannelSMTP, ChannelConfigInput{
		SMTP: &SMTPConfig{
			Host:        "smtp.example.invalid",
			Port:        465,
			ImplicitTLS: true,
			Username:    "alerts@example.invalid",
			Password:    secretSMTPPass,
			From:        "alerts@example.invalid",
			To:          []string{"ops@example.invalid"},
			Subject:     "[Synapse Alert]",
		},
	}); err != nil {
		t.Fatalf("SetChannelConfig smtp: %v", err)
	}

	statuses, err := h.svc.ListChannelStatuses(ctx)
	if err != nil || len(statuses) != 3 {
		t.Fatalf("ListChannelStatuses = %+v (%v)", statuses, err)
	}
	rawStatuses, err := json.Marshal(statuses)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{secretNtfyURL, secretNtfyToken, secretWebhookURL, secretWebhookHMAC, secretSMTPPass} {
		if strings.Contains(string(rawStatuses), secret) {
			t.Fatalf("ChannelStatus JSON leaked secret %q: %s", secret, string(rawStatuses))
		}
	}

	// Verify Vault scope ("alerts") and HKDF purpose ("module:alerts:channels") isolation:
	// 1. Raw SQLite vault_entries row holds ciphertext under scope="alerts", purpose="module:alerts:channels" without plaintext.
	keys, err := h.vault.ListKeys(ctx, ScopeAlerts)
	if err != nil || len(keys) != 3 {
		t.Fatalf("Vault ListKeys(%q) = %+v (%v)", ScopeAlerts, keys, err)
	}
	for _, ch := range []string{ChannelNtfy, ChannelWebhook, ChannelSMTP} {
		rec, err := h.store.GetVaultEntry(ctx, ScopeAlerts, ch)
		if err != nil {
			t.Fatalf("GetVaultEntry(%s): %v", ch, err)
		}
		if rec.Purpose != PurposeAlertChannels {
			t.Fatalf("vault purpose = %q, want %q", rec.Purpose, PurposeAlertChannels)
		}
		for _, secret := range []string{secretNtfyURL, secretNtfyToken, secretWebhookURL, secretWebhookHMAC, secretSMTPPass} {
			if bytes.Contains(rec.Ciphertext, []byte(secret)) {
				t.Fatalf("plaintext secret %q found in vault_entries.ciphertext for %s", secret, ch)
			}
		}
		// Wrong Vault purpose (e.g. project-secrets) MUST fail decryption closed!
		if _, err := h.vault.Get(ctx, vault.PurposeProjectSecrets, ScopeAlerts, ch); !errors.Is(err, vault.ErrDecryptFailed) {
			t.Fatalf("cross-purpose decrypt for %s = %v, want ErrDecryptFailed", ch, err)
		}
	}

	// 2. Audit entries record only safe channel names and zero secrets.
	entries, err := h.audit.List(ctx, 50)
	if err != nil || len(entries) < 3 {
		t.Fatalf("audit.List = %d (%v)", len(entries), err)
	}
	rawAudit, _ := json.Marshal(entries)
	for _, secret := range []string{secretNtfyURL, secretNtfyToken, secretWebhookURL, secretWebhookHMAC, secretSMTPPass} {
		if strings.Contains(string(rawAudit), secret) {
			t.Fatalf("audit log leaked secret %q", secret)
		}
	}

	// Delete channel config and verify cleanup.
	if err := h.svc.DeleteChannelConfig(ctx, "admin", ChannelWebhook); err != nil {
		t.Fatalf("DeleteChannelConfig: %v", err)
	}
	if err := h.svc.DeleteChannelConfig(ctx, "admin", ChannelWebhook); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteChannelConfig = %v, want ErrNotFound", err)
	}
	afterDel, err := h.svc.GetChannelStatus(ctx, ChannelWebhook)
	if err != nil || afterDel.Configured {
		t.Fatalf("GetChannelStatus after delete = %+v (%v)", afterDel, err)
	}

	// Nil SecretStore fails mutations closed with ErrSecretsUnavailable while status reads return Configured=false.
	noSecretsSvc, err := New(Config{Store: h.store, Audit: h.audit, Outbox: h.outbox})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := noSecretsSvc.GetChannelStatus(ctx, ChannelNtfy); err != nil || st.Configured {
		t.Fatalf("nil-secrets GetChannelStatus = %+v (%v)", st, err)
	}
	if _, err := noSecretsSvc.SetChannelConfig(ctx, "admin", ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: secretNtfyURL},
	}); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil-secrets SetChannelConfig = %v, want ErrSecretsUnavailable", err)
	}
	if err := noSecretsSvc.DeleteChannelConfig(ctx, "admin", ChannelNtfy); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("nil-secrets DeleteChannelConfig = %v, want ErrSecretsUnavailable", err)
	}

	// Additional validation, corrupt envelope, timeout helper, and deliver failure error-class sanitization coverage.
	if _, err := h.svc.GetChannelStatus(ctx, "invalid"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid channel GetChannelStatus = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.SetChannelConfig(ctx, "", ChannelNtfy, ChannelConfigInput{Ntfy: &NtfyConfig{URL: secretNtfyURL}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor SetChannelConfig = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.SetChannelConfig(ctx, "admin", "invalid", ChannelConfigInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid channel SetChannelConfig = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteChannelConfig(ctx, "", ChannelNtfy); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor DeleteChannelConfig = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteChannelConfig(ctx, "admin", "invalid"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid channel DeleteChannelConfig = %v, want ErrInvalidInput", err)
	}
	corruptChSvc, _ := New(Config{Store: h.store, Audit: h.audit, Outbox: h.outbox, Secrets: corruptSecretStore{}})
	if _, err := corruptChSvc.ListChannelStatuses(ctx); err == nil {
		t.Fatal("expected error from ListChannelStatuses on corrupt SecretStore")
	}

	if d := channelTimeoutDuration(&storedChannelEnvelope{}); d != 3000 {
		t.Fatalf("default channelTimeoutDuration = %d, want 3000", d)
	}
	if d := channelTimeoutDuration(&storedChannelEnvelope{Webhook: &WebhookConfig{TimeoutMS: 4200}}); d != 4200 {
		t.Fatalf("webhook channelTimeoutDuration = %d, want 4200", d)
	}
	if d := channelTimeoutDuration(&storedChannelEnvelope{SMTP: &SMTPConfig{TimeoutMS: 5500}}); d != 5500 {
		t.Fatalf("smtp channelTimeoutDuration = %d, want 5500", d)
	}
	if got := sanitizeDeliveryErrorClass("unexpected-raw-error"); got != "http_error" {
		t.Fatalf("sanitizeDeliveryErrorClass unknown = %q, want http_error", got)
	}
	if got := sanitizeDeliveryErrorClass("smtp_error"); got != "smtp_error" {
		t.Fatalf("sanitizeDeliveryErrorClass smtp_error = %q", got)
	}
}
