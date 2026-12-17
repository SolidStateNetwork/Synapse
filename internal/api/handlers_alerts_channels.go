package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
)

func (s *Server) serveAlertsChannelsList(w http.ResponseWriter, r *http.Request, svc *alertsvc.Service) {
	channels, err := svc.ListChannelStatuses(r.Context())
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	if channels == nil {
		channels = []alertsvc.ChannelStatus{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"channels": channels,
	})
}

func (s *Server) serveAlertsChannelByName(
	w http.ResponseWriter,
	r *http.Request,
	svc *alertsvc.Service,
	actor, channel string,
) {
	if r.Method == http.MethodDelete {
		if err := svc.DeleteChannelConfig(r.Context(), actor, channel); err != nil {
			writeAlertsError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"deleted": channel,
		})
		return
	}

	in, err := decodeAlertsChannelInput(r, channel)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	status, err := svc.SetChannelConfig(r.Context(), actor, channel, in)
	if err != nil {
		writeAlertsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"channel": status,
	})
}

func decodeAlertsChannelInput(r *http.Request, channel string) (alertsvc.ChannelConfigInput, error) {
	if r.Body == nil {
		return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
	}
	_, hasNtfy := probe[alertsvc.ChannelNtfy]
	_, hasWebhook := probe[alertsvc.ChannelWebhook]
	_, hasSMTP := probe[alertsvc.ChannelSMTP]
	if hasNtfy || hasWebhook || hasSMTP {
		var wrapped alertsvc.ChannelConfigInput
		if err := alertsvc.DecodeJSON(bytes.NewReader(trimmed), &wrapped); err != nil {
			return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
		}
		return wrapped, nil
	}

	switch channel {
	case alertsvc.ChannelNtfy:
		var cfg alertsvc.NtfyConfig
		if err := alertsvc.DecodeJSON(bytes.NewReader(trimmed), &cfg); err != nil {
			return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
		}
		return alertsvc.ChannelConfigInput{Ntfy: &cfg}, nil
	case alertsvc.ChannelWebhook:
		var cfg alertsvc.WebhookConfig
		if err := alertsvc.DecodeJSON(bytes.NewReader(trimmed), &cfg); err != nil {
			return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
		}
		return alertsvc.ChannelConfigInput{Webhook: &cfg}, nil
	case alertsvc.ChannelSMTP:
		var cfg alertsvc.SMTPConfig
		if err := alertsvc.DecodeJSON(bytes.NewReader(trimmed), &cfg); err != nil {
			return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
		}
		return alertsvc.ChannelConfigInput{SMTP: &cfg}, nil
	default:
		return alertsvc.ChannelConfigInput{}, alertsvc.ErrInvalidInput
	}
}
