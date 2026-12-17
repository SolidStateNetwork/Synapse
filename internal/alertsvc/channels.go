package alertsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// NtfyConfig holds write-only target and token parameters encrypted in Vault for ntfy push dispatch.
type NtfyConfig struct {
	URL         string `json:"url"`
	Topic       string `json:"topic,omitempty"`
	BearerToken string `json:"bearer_token,omitempty"`
	TimeoutMS   int    `json:"timeout_ms,omitempty"`
}

// WebhookConfig holds write-only URL and HMAC secret parameters encrypted in Vault for webhook dispatch.
type WebhookConfig struct {
	URL           string `json:"url"`
	SigningSecret string `json:"signing_secret,omitempty"`
	TimeoutMS     int    `json:"timeout_ms,omitempty"`
}

// SMTPConfig holds write-only relay and credential parameters encrypted in Vault for TLS 1.2+ SMTP dispatch.
type SMTPConfig struct {
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	ImplicitTLS bool     `json:"implicit_tls,omitempty"`
	Username    string   `json:"username,omitempty"`
	Password    string   `json:"password,omitempty"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Subject     string   `json:"subject,omitempty"`
	TimeoutMS   int      `json:"timeout_ms,omitempty"`
}

// ChannelConfigInput wraps the channel-specific configuration passed to SetChannelConfig.
type ChannelConfigInput struct {
	Ntfy    *NtfyConfig    `json:"ntfy,omitempty"`
	Webhook *WebhookConfig `json:"webhook,omitempty"`
	SMTP    *SMTPConfig    `json:"smtp,omitempty"`
}

// ChannelStatus is the secret-free read representation of an alert delivery channel.
type ChannelStatus struct {
	Channel    string `json:"channel"`
	Configured bool   `json:"configured"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

type storedChannelEnvelope struct {
	Channel   string         `json:"channel"`
	UpdatedAt string         `json:"updated_at"`
	Ntfy      *NtfyConfig    `json:"ntfy,omitempty"`
	Webhook   *WebhookConfig `json:"webhook,omitempty"`
	SMTP      *SMTPConfig    `json:"smtp,omitempty"`
}

var canonicalChannels = []string{ChannelNtfy, ChannelWebhook, ChannelSMTP}

// SetChannelConfig validates and encrypts channel credentials under Vault scope "alerts"
// and purpose "module:alerts:channels", returning only a secret-free ChannelStatus.
func (s *Service) SetChannelConfig(ctx context.Context, actor, channel string, in ChannelConfigInput) (ChannelStatus, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return ChannelStatus{}, err
	}
	normalized, err := validateChannelConfigInput(channel, in)
	if err != nil {
		return ChannelStatus{}, err
	}
	if s.secrets == nil {
		return ChannelStatus{}, ErrSecretsUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	updatedAt := stamp(s.clock())
	env := storedChannelEnvelope{
		Channel:   channel,
		UpdatedAt: updatedAt,
		Ntfy:      normalized.Ntfy,
		Webhook:   normalized.Webhook,
		SMTP:      normalized.SMTP,
	}
	raw, _ := json.Marshal(env)
	if err := s.secrets.Set(ctx, PurposeAlertChannels, ScopeAlerts, channel, raw); err != nil {
		return ChannelStatus{}, err
	}
	if err := s.auditAction(
		ctx,
		cleanActor,
		"alerts.channel.configured",
		channel,
		"Alert delivery channel configured",
		map[string]any{"channel": channel},
	); err != nil {
		return ChannelStatus{}, err
	}
	return ChannelStatus{
		Channel:    channel,
		Configured: true,
		UpdatedAt:  updatedAt,
	}, nil
}

// GetChannelStatus verifies channel configuration presence without returning plaintext secrets or URLs.
func (s *Service) GetChannelStatus(ctx context.Context, channel string) (ChannelStatus, error) {
	if !isValidChannel(channel) {
		return ChannelStatus{}, ErrInvalidInput
	}
	if s.secrets == nil {
		return ChannelStatus{Channel: channel, Configured: false}, nil
	}
	env, configured, err := s.loadChannelEnvelope(ctx, channel)
	if err != nil {
		return ChannelStatus{}, err
	}
	if !configured {
		return ChannelStatus{Channel: channel, Configured: false}, nil
	}
	return ChannelStatus{
		Channel:    channel,
		Configured: true,
		UpdatedAt:  env.UpdatedAt,
	}, nil
}

// ListChannelStatuses returns secret-free status entries for ntfy, webhook, and smtp in deterministic order.
func (s *Service) ListChannelStatuses(ctx context.Context) ([]ChannelStatus, error) {
	out := make([]ChannelStatus, 0, len(canonicalChannels))
	for _, ch := range canonicalChannels {
		st, err := s.GetChannelStatus(ctx, ch)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// DeleteChannelConfig deletes encrypted channel credentials from Vault and records an audit entry.
func (s *Service) DeleteChannelConfig(ctx context.Context, actor, channel string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if !isValidChannel(channel) {
		return ErrInvalidInput
	}
	if s.secrets == nil {
		return ErrSecretsUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.secrets.Delete(ctx, ScopeAlerts, channel); err != nil {
		return err
	}
	return s.auditAction(
		ctx,
		cleanActor,
		"alerts.channel.deleted",
		channel,
		"Alert delivery channel deleted",
		map[string]any{"channel": channel},
	)
}

func (s *Service) loadChannelEnvelope(ctx context.Context, channel string) (*storedChannelEnvelope, bool, error) {
	if s.secrets == nil {
		return nil, false, nil
	}
	raw, err := s.secrets.Get(ctx, PurposeAlertChannels, ScopeAlerts, channel)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var env storedChannelEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, false, err
	}
	return &env, true, nil
}

func channelTimeoutDuration(env *storedChannelEnvelope) int {
	switch {
	case env.Ntfy != nil && env.Ntfy.TimeoutMS > 0:
		return env.Ntfy.TimeoutMS
	case env.Webhook != nil && env.Webhook.TimeoutMS > 0:
		return env.Webhook.TimeoutMS
	case env.SMTP != nil && env.SMTP.TimeoutMS > 0:
		return env.SMTP.TimeoutMS
	default:
		return 3000
	}
}

func sanitizeDeliveryErrorClass(raw string) string {
	switch raw {
	case "", "invalid_target", "blocked_address", "timeout", "dns", "tls", "http_error", "smtp_error", "not_configured", "module_unavailable", "secret_error":
		return raw
	default:
		return "http_error"
	}
}

func (s *Service) dispatchQueuedDeliveries(
	ctx context.Context,
	queued []Delivery,
	msg wireDeliverMessage,
	nowStr string,
) ([]Delivery, error) {
	results := make([]Delivery, 0, len(queued))
	for _, del := range queued {
		env, configured, err := s.loadChannelEnvelope(ctx, del.Channel)
		if err != nil {
			del.Status = "failed"
			del.ErrorClass = "secret_error"
			if updErr := s.store.CompleteAlertDelivery(ctx, del.ID, del.Status, 0, del.ErrorClass, nowStr); updErr != nil {
				return nil, updErr
			}
			results = append(results, del)
			continue
		}
		if !configured {
			results = append(results, del)
			continue
		}
		status, code, errClass := s.callDeliverEndpoint(ctx, del.Channel, env, msg)
		del.Status = status
		del.StatusCode = code
		del.ErrorClass = errClass
		del.AttemptedAt = nowStr
		if err := s.store.CompleteAlertDelivery(ctx, del.ID, del.Status, del.StatusCode, del.ErrorClass, nowStr); err != nil {
			return nil, err
		}
		results = append(results, del)
	}
	return results, nil
}

func (s *Service) callDeliverEndpoint(
	ctx context.Context,
	channel string,
	env *storedChannelEnvelope,
	msg wireDeliverMessage,
) (status string, statusCode int, errorClass string) {
	budget := time.Duration(channelTimeoutDuration(env))*time.Millisecond + DeliverTimeoutPad
	req := wireDeliverRequest{
		Channel: channel,
		Message: msg,
		Ntfy:    env.Ntfy,
		Webhook: env.Webhook,
		SMTP:    env.SMTP,
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	var resp wireDeliverResponse
	err := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/deliver", req, &resp, budget)
	cancel()
	if err != nil || !resp.OK {
		return "failed", 0, "module_unavailable"
	}
	if resp.Delivered {
		return "delivered", resp.StatusCode, ""
	}
	return "failed", resp.StatusCode, sanitizeDeliveryErrorClass(resp.ErrorClass)
}
