package alerts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const maxSMTPRecipients = 50

// StdlibSMTPSender dispatches outbound email via net/smtp with mandatory TLS 1.2+ and SSRF dial guards.
type StdlibSMTPSender struct {
	guard   Guard
	rootCAs *x509.CertPool
}

// NewStdlibSMTPSender returns an SMTPSender backed by Go's standard library net/smtp and crypto/tls.
func NewStdlibSMTPSender(guard Guard, rootCAs *x509.CertPool) *StdlibSMTPSender {
	if guard == nil {
		guard = NewProbeGuard(nil)
	}
	var clonedRoots *x509.CertPool
	if rootCAs != nil {
		clonedRoots = rootCAs.Clone()
	}
	return &StdlibSMTPSender{
		guard:   guard,
		rootCAs: clonedRoots,
	}
}

func defaultSMTPSender(guard Guard) SMTPSender {
	return NewStdlibSMTPSender(guard, nil)
}

func (e *Engine) deliverSMTP(ctx context.Context, msg DeliverMessage, target SMTPTarget) DeliverResponse {
	timeout := clampDeliverTimeout(target.TimeoutMS)
	input, errClass := buildValidatedSMTPInput(msg, target, e.clock().UTC(), timeout)
	if errClass != ErrClassNone {
		return failedDelivery(ChannelSMTP, 0, errClass)
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := e.smtpSender.Send(reqCtx, input); err != nil {
		return failedDelivery(ChannelSMTP, extractSMTPStatusCode(err), classifyDeliverError(ChannelSMTP, err))
	}
	return DeliverResponse{
		OK:         true,
		Delivered:  true,
		Channel:    ChannelSMTP,
		StatusCode: 250,
		ErrorClass: ErrClassNone,
	}
}

func buildValidatedSMTPInput(msg DeliverMessage, target SMTPTarget, sentAt time.Time, timeout time.Duration) (SMTPDeliverInput, string) {
	host, errClass := validateSMTPHost(target.Host)
	if errClass != ErrClassNone {
		return SMTPDeliverInput{}, errClass
	}
	if target.Port < 1 || target.Port > 65535 {
		return SMTPDeliverInput{}, ErrClassInvalidTarget
	}
	if (target.Username == "") != (target.Password == "") || hasControlChars(target.Username) {
		return SMTPDeliverInput{}, ErrClassInvalidTarget
	}

	fromAddr, ok := parseSafeEmailAddress(target.From)
	if !ok {
		return SMTPDeliverInput{}, ErrClassInvalidTarget
	}
	if len(target.To) == 0 || len(target.To) > maxSMTPRecipients {
		return SMTPDeliverInput{}, ErrClassInvalidTarget
	}
	toAddrs := make([]string, 0, len(target.To))
	for _, rawTo := range target.To {
		rcpt, valid := parseSafeEmailAddress(rawTo)
		if !valid {
			return SMTPDeliverInput{}, ErrClassInvalidTarget
		}
		toAddrs = append(toAddrs, rcpt)
	}

	subject := target.Subject
	if subject == "" {
		subject = msg.Title
	}
	if strings.TrimSpace(subject) == "" || hasControlChars(subject) {
		return SMTPDeliverInput{}, ErrClassInvalidTarget
	}

	return SMTPDeliverInput{
		Host:        host,
		Port:        target.Port,
		ImplicitTLS: target.ImplicitTLS,
		Username:    target.Username,
		Password:    target.Password,
		From:        fromAddr,
		To:          toAddrs,
		Subject:     subject,
		Body:        msg.Body,
		SentAt:      sentAt,
		Timeout:     timeout,
	}, ErrClassNone
}

func validateSMTPHost(rawHost string) (string, string) {
	host := strings.TrimSpace(rawHost)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || len(host) > 253 || hasControlChars(host) || strings.ContainsAny(host, "/@?# \\") {
		return "", ErrClassInvalidTarget
	}
	if literal, err := probeguard.CheckLiteral(host); literal {
		if errors.Is(err, probeguard.ErrBlocked) {
			return "", ErrClassBlockedAddress
		}
		return host, ErrClassNone
	}
	if strings.Contains(host, ":") {
		return "", ErrClassInvalidTarget
	}
	return host, ErrClassNone
}

func parseSafeEmailAddress(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" || hasControlChars(raw) {
		return "", false
	}
	parsed, err := mail.ParseAddress(raw)
	if err != nil || parsed == nil {
		return "", false
	}
	if hasControlChars(parsed.Name) || hasControlChars(parsed.Address) {
		return "", false
	}
	if parsed.Address == "" || strings.ContainsAny(parsed.Address, " \t\r\n<>") || strings.Count(parsed.Address, "@") != 1 {
		return "", false
	}
	return parsed.Address, true
}

// Send transmits msg over an SSRF-guarded TCP connection using TLS 1.2+ (implicit TLS or mandatory STARTTLS).
func (s *StdlibSMTPSender) Send(ctx context.Context, msg SMTPDeliverInput) error {
	if err := validateDirectSMTPInput(msg); err != nil {
		return err
	}
	timeout := msg.Timeout
	if timeout <= 0 {
		timeout = defaultDeliverTimeout
	}
	addr := net.JoinHostPort(msg.Host, strconv.Itoa(msg.Port))
	rawConn, err := s.guard.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	_ = rawConn.SetDeadline(time.Now().Add(timeout))

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: msg.Host,
		RootCAs:    s.rootCAs,
	}

	var client *smtp.Client
	if msg.ImplicitTLS {
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return err
		}
		client, err = smtp.NewClient(tlsConn, msg.Host)
		if err != nil {
			_ = tlsConn.Close()
			return err
		}
	} else {
		client, err = smtp.NewClient(rawConn, msg.Host)
		if err != nil {
			_ = rawConn.Close()
			return err
		}
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			_ = client.Close()
			return errTLSRequired
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			_ = client.Close()
			return err
		}
	}
	defer func() { _ = client.Close() }()

	if msg.Username != "" {
		auth := smtp.PlainAuth("", msg.Username, msg.Password, msg.Host)
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(msg.From); err != nil {
		return err
	}
	for _, rcpt := range msg.To {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	payload := formatRFC5322Message(msg)
	if _, err := wc.Write([]byte(payload)); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}

func validateDirectSMTPInput(msg SMTPDeliverInput) error {
	if _, cls := validateSMTPHost(msg.Host); cls != ErrClassNone {
		if cls == ErrClassBlockedAddress {
			return probeguard.ErrBlocked
		}
		return errInvalidTarget
	}
	if msg.Port < 1 || msg.Port > 65535 || hasControlChars(msg.Subject) || strings.TrimSpace(msg.Subject) == "" || hasControlChars(msg.Username) {
		return errInvalidTarget
	}
	if _, ok := parseSafeEmailAddress(msg.From); !ok || len(msg.To) == 0 || len(msg.To) > maxSMTPRecipients {
		return errInvalidTarget
	}
	for _, rcpt := range msg.To {
		if _, ok := parseSafeEmailAddress(rcpt); !ok {
			return errInvalidTarget
		}
	}
	return nil
}

func formatRFC5322Message(msg SMTPDeliverInput) string {
	sentAt := msg.SentAt
	if sentAt.IsZero() {
		sentAt = time.Now().UTC()
	}
	normBody := strings.ReplaceAll(msg.Body, "\r\n", "\n")
	normBody = strings.ReplaceAll(normBody, "\r", "\n")
	normBody = strings.ReplaceAll(normBody, "\n", "\r\n")

	var b strings.Builder
	fmt.Fprintf(&b, "From: <%s>\r\n", msg.From)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(msg.To, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", msg.Subject)
	fmt.Fprintf(&b, "Date: %s\r\n", sentAt.UTC().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(normBody)
	if !strings.HasSuffix(normBody, "\r\n") {
		b.WriteString("\r\n")
	}
	return b.String()
}
