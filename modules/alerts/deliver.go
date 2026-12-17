package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

// Fixed error_class values returned by POST /v1/deliver (never raw network errors or secrets).
const (
	ErrClassNone           = ""
	ErrClassInvalidTarget  = "invalid_target"
	ErrClassBlockedAddress = "blocked_address"
	ErrClassTimeout        = "timeout"
	ErrClassDNS            = "dns"
	ErrClassTLS            = "tls"
	ErrClassHTTPError      = "http_error"
	ErrClassSMTPError      = "smtp_error"
)

const (
	minDeliverTimeout     = 1000 * time.Millisecond
	maxDeliverTimeout     = 10000 * time.Millisecond
	defaultDeliverTimeout = 3000 * time.Millisecond
	discardRespLimit      = 4 << 10
)

var (
	errInvalidTarget = errors.New("alerts: invalid target")
	errTLSRequired   = errors.New("alerts: TLS required")
	ntfyTopicPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

// DeliverMessage is the normalized notification content dispatched across channels.
type DeliverMessage struct {
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Severity string   `json:"severity"`
	DedupKey string   `json:"dedup_key,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// NtfyTarget configures a single per-call ntfy HTTP push target.
type NtfyTarget struct {
	URL         string `json:"url"`
	Topic       string `json:"topic,omitempty"`
	BearerToken string `json:"bearer_token,omitempty"`
	TimeoutMS   int    `json:"timeout_ms,omitempty"`
}

// WebhookTarget configures a single per-call signed or unsigned JSON webhook target.
type WebhookTarget struct {
	URL           string `json:"url"`
	SigningSecret string `json:"signing_secret,omitempty"`
	TimeoutMS     int    `json:"timeout_ms,omitempty"`
}

// SMTPTarget configures a single per-call TLS 1.2+ SMTP target.
type SMTPTarget struct {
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

// DeliverRequest is the JSON body accepted by POST /v1/deliver.
type DeliverRequest struct {
	Channel string         `json:"channel"`
	Message DeliverMessage `json:"message"`
	Ntfy    *NtfyTarget    `json:"ntfy,omitempty"`
	Webhook *WebhookTarget `json:"webhook,omitempty"`
	SMTP    *SMTPTarget    `json:"smtp,omitempty"`
}

// DeliverResponse is returned by POST /v1/deliver.
type DeliverResponse struct {
	OK         bool   `json:"ok"`
	Delivered  bool   `json:"delivered"`
	Channel    string `json:"channel"`
	StatusCode int    `json:"status_code"`
	ErrorClass string `json:"error_class"`
}

type webhookPayload struct {
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Severity string   `json:"severity"`
	DedupKey string   `json:"dedup_key,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	SentAt   string   `json:"sent_at"`
}

func clampDeliverTimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return defaultDeliverTimeout
	case ms < int(minDeliverTimeout/time.Millisecond):
		return minDeliverTimeout
	case ms > int(maxDeliverTimeout/time.Millisecond):
		return maxDeliverTimeout
	default:
		return time.Duration(ms) * time.Millisecond
	}
}

func (e *Engine) handleDeliver(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req DeliverRequest
	if msg, ok := decodeStrictJSON(w, r, &req); !ok {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if errMsg := validateDeliverEnvelope(req); errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	writeJSON(w, http.StatusOK, e.Deliver(r.Context(), req))
}

func validateDeliverEnvelope(req DeliverRequest) string {
	if severityRank(req.Message.Severity) == 0 {
		return "invalid message severity"
	}
	if strings.TrimSpace(req.Message.Body) == "" {
		return "message body is required"
	}
	switch req.Channel {
	case ChannelNtfy:
		if req.Ntfy == nil {
			return "ntfy configuration is required"
		}
	case ChannelWebhook:
		if req.Webhook == nil {
			return "webhook configuration is required"
		}
	case ChannelSMTP:
		if req.SMTP == nil {
			return "smtp configuration is required"
		}
	default:
		return "unsupported delivery channel"
	}
	return ""
}

// Deliver dispatches req across the configured channel and returns a secret-free outcome.
func (e *Engine) Deliver(ctx context.Context, req DeliverRequest) DeliverResponse {
	switch req.Channel {
	case ChannelNtfy:
		return e.deliverNtfy(ctx, req.Message, *req.Ntfy)
	case ChannelWebhook:
		return e.deliverWebhook(ctx, req.Message, *req.Webhook)
	case ChannelSMTP:
		return e.deliverSMTP(ctx, req.Message, *req.SMTP)
	default:
		return DeliverResponse{OK: true, Channel: req.Channel, ErrorClass: ErrClassInvalidTarget}
	}
}

func (e *Engine) deliverNtfy(ctx context.Context, msg DeliverMessage, target NtfyTarget) DeliverResponse {
	if err := e.guard.ValidateURL(target.URL); err != nil {
		return failedDelivery(ChannelNtfy, 0, ErrClassInvalidTarget)
	}
	if hasControlChars(msg.Title) || hasControlChars(msg.DedupKey) || hasControlChars(target.BearerToken) || strings.ContainsAny(target.BearerToken, " \t") {
		return failedDelivery(ChannelNtfy, 0, ErrClassInvalidTarget)
	}
	for _, tag := range msg.Tags {
		if hasControlChars(tag) || strings.Contains(tag, ",") {
			return failedDelivery(ChannelNtfy, 0, ErrClassInvalidTarget)
		}
	}

	u, err := url.Parse(target.URL)
	if err != nil {
		return failedDelivery(ChannelNtfy, 0, ErrClassInvalidTarget)
	}
	if target.Topic != "" {
		if !ntfyTopicPattern.MatchString(target.Topic) {
			return failedDelivery(ChannelNtfy, 0, ErrClassInvalidTarget)
		}
		u.Path = path.Join("/", u.Path, target.Topic)
	}

	reqCtx, cancel := context.WithTimeout(ctx, clampDeliverTimeout(target.TimeoutMS))
	defer cancel()

	if err := e.guard.CheckHost(reqCtx, u.Hostname()); err != nil {
		return failedDelivery(ChannelNtfy, 0, classifyDeliverError(ChannelNtfy, err))
	}

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u.String(), strings.NewReader(msg.Body))
	if err != nil {
		return failedDelivery(ChannelNtfy, 0, ErrClassInvalidTarget)
	}
	httpReq.Header.Set("Content-Type", "text/plain; charset=utf-8")
	httpReq.Header.Set("User-Agent", "synapse-alerts/"+e.version)
	httpReq.Header.Set("Priority", ntfyPriorityForSeverity(msg.Severity))
	if msg.Title != "" {
		httpReq.Header.Set("Title", msg.Title)
	}
	if len(msg.Tags) > 0 {
		httpReq.Header.Set("Tags", strings.Join(msg.Tags, ","))
	}
	if msg.DedupKey != "" {
		httpReq.Header.Set("X-Synapse-Dedup-Key", msg.DedupKey)
	}
	if target.BearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+target.BearerToken)
	}

	return e.doGuardedHTTP(ChannelNtfy, httpReq)
}

func (e *Engine) deliverWebhook(ctx context.Context, msg DeliverMessage, target WebhookTarget) DeliverResponse {
	if err := e.guard.ValidateURL(target.URL); err != nil {
		return failedDelivery(ChannelWebhook, 0, ErrClassInvalidTarget)
	}
	u, err := url.Parse(target.URL)
	if err != nil {
		return failedDelivery(ChannelWebhook, 0, ErrClassInvalidTarget)
	}

	reqCtx, cancel := context.WithTimeout(ctx, clampDeliverTimeout(target.TimeoutMS))
	defer cancel()

	if err := e.guard.CheckHost(reqCtx, u.Hostname()); err != nil {
		return failedDelivery(ChannelWebhook, 0, classifyDeliverError(ChannelWebhook, err))
	}

	payload, err := json.Marshal(webhookPayload{
		Title:    msg.Title,
		Body:     msg.Body,
		Severity: msg.Severity,
		DedupKey: msg.DedupKey,
		Tags:     msg.Tags,
		SentAt:   e.clock().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return failedDelivery(ChannelWebhook, 0, ErrClassHTTPError)
	}

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return failedDelivery(ChannelWebhook, 0, ErrClassInvalidTarget)
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	httpReq.Header.Set("User-Agent", "synapse-alerts/"+e.version)
	if target.SigningSecret != "" {
		mac := hmac.New(sha256.New, []byte(target.SigningSecret))
		mac.Write(payload)
		httpReq.Header.Set("X-Synapse-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	return e.doGuardedHTTP(ChannelWebhook, httpReq)
}

func (e *Engine) doGuardedHTTP(channel string, req *http.Request) DeliverResponse {
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return failedDelivery(channel, 0, classifyDeliverError(channel, err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardRespLimit))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return failedDelivery(channel, resp.StatusCode, ErrClassHTTPError)
	}
	return DeliverResponse{
		OK:         true,
		Delivered:  true,
		Channel:    channel,
		StatusCode: resp.StatusCode,
		ErrorClass: ErrClassNone,
	}
}

func ntfyPriorityForSeverity(severity string) string {
	switch severity {
	case SeverityCritical:
		return "5"
	case SeverityWarning:
		return "4"
	default:
		return "3"
	}
}

func failedDelivery(channel string, status int, errClass string) DeliverResponse {
	return DeliverResponse{
		OK:         true,
		Delivered:  false,
		Channel:    channel,
		StatusCode: status,
		ErrorClass: errClass,
	}
}

func classifyDeliverError(channel string, err error) string {
	if err == nil {
		return ErrClassNone
	}
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var recErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var authErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidCertErr x509.CertificateInvalidError
	var sysRootsErr x509.SystemRootsError
	var netErr net.Error

	switch {
	case errors.Is(err, probeguard.ErrInvalidURL), errors.Is(err, errInvalidTarget):
		return ErrClassInvalidTarget
	case errors.Is(err, probeguard.ErrBlocked):
		return ErrClassBlockedAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrClassTimeout
	case errors.As(err, &dnsErr):
		return ErrClassDNS
	case errors.Is(err, errTLSRequired),
		errors.Is(err, http.ErrSchemeMismatch),
		errors.As(err, &certErr),
		errors.As(err, &recErr),
		errors.As(err, &alertErr),
		errors.As(err, &authErr),
		errors.As(err, &hostErr),
		errors.As(err, &invalidCertErr),
		errors.As(err, &sysRootsErr):
		return ErrClassTLS
	case channel == ChannelSMTP:
		return ErrClassSMTPError
	default:
		return ErrClassHTTPError
	}
}

func extractSMTPStatusCode(err error) int {
	var tpErr *textproto.Error
	if errors.As(err, &tpErr) && tpErr.Code >= 100 && tpErr.Code <= 599 {
		return tpErr.Code
	}
	return 0
}
