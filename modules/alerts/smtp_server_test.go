package alerts

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

type fakeSMTPConfig struct {
	implicitTLS       bool
	advertiseStartTLS bool
	rejectAuth        bool
	rejectMail        bool
	rejectRcpt        bool
	rejectData        bool
}

type fakeSMTPServer struct {
	host     string
	port     int
	roots    *x509.CertPool
	ln       net.Listener
	wg       sync.WaitGroup
	mu       sync.Mutex
	received string
}

func startFakeSMTPServer(t *testing.T, cfg fakeSMTPConfig) *fakeSMTPServer {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	tlsCert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	serverTLS := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{tlsCert}}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ln := rawLn
	if cfg.implicitTLS {
		ln = tls.NewListener(rawLn, serverTLS)
	}
	host, portStr, _ := net.SplitHostPort(rawLn.Addr().String())
	port, _ := strconv.Atoi(portStr)

	srv := &fakeSMTPServer{host: host, port: port, roots: pool, ln: ln}
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			srv.wg.Add(1)
			go func(c net.Conn) {
				defer srv.wg.Done()
				defer c.Close()
				srv.handleConn(c, cfg, serverTLS)
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		srv.wg.Wait()
	})
	return srv
}

func (s *fakeSMTPServer) handleConn(conn net.Conn, cfg fakeSMTPConfig, serverTLS *tls.Config) {
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(conn)
	writeLine := func(line string) {
		_, _ = fmt.Fprintf(conn, "%s\r\n", line)
	}
	writeLine("220 127.0.0.1 ESMTP ready")
	inTLS := cfg.implicitTLS

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO "), strings.HasPrefix(upper, "HELO "):
			if !inTLS && cfg.advertiseStartTLS {
				writeLine("250-127.0.0.1")
				writeLine("250 STARTTLS")
			} else {
				writeLine("250-127.0.0.1")
				writeLine("250 AUTH PLAIN")
			}
		case upper == "STARTTLS":
			writeLine("220 Ready to start TLS")
			tlsConn := tls.Server(conn, serverTLS)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			r = bufio.NewReader(conn)
			inTLS = true
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			if cfg.rejectAuth {
				writeLine("535 5.7.8 Authentication credentials invalid")
			} else {
				writeLine("235 2.7.0 Authentication successful")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"):
			if cfg.rejectMail {
				writeLine("550 5.1.7 Sender rejected")
			} else {
				writeLine("250 2.1.0 Ok")
			}
		case strings.HasPrefix(upper, "RCPT TO:"):
			if cfg.rejectRcpt {
				writeLine("550 5.1.1 Recipient rejected")
			} else {
				writeLine("250 2.1.5 Ok")
			}
		case upper == "DATA":
			if cfg.rejectData {
				writeLine("554 5.5.1 Data rejected")
				continue
			}
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			var data strings.Builder
			for {
				dl, derr := r.ReadString('\n')
				if derr != nil {
					return
				}
				if dl == ".\r\n" || dl == ".\n" {
					break
				}
				data.WriteString(dl)
			}
			s.mu.Lock()
			s.received = data.String()
			s.mu.Unlock()
			writeLine("250 2.0.0 Queued")
		case upper == "QUIT":
			writeLine("221 2.0.0 Bye")
			return
		default:
			writeLine("500 Unrecognized")
		}
	}
}

func TestStdlibSMTPSenderStartTLSImplicitTLSAndFailClosedSecurity(t *testing.T) {
	t.Parallel()

	t.Run("STARTTLS with AUTH PLAIN delivers message over TLS 1.2+", func(t *testing.T) {
		t.Parallel()
		srv := startFakeSMTPServer(t, fakeSMTPConfig{advertiseStartTLS: true})
		sender := NewStdlibSMTPSender(nil, srv.roots)
		eng, err := New(Config{ModuleToken: "deliver-token", SMTPSender: sender})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		rec, resp := postDeliver(t, eng, DeliverRequest{
			Channel: ChannelSMTP,
			Message: DeliverMessage{Title: "TLS Cert Expiring", Body: "Line 1\r\nLine 2\n", Severity: SeverityWarning},
			SMTP: &SMTPTarget{
				Host:     srv.host,
				Port:     srv.port,
				Username: "mailer",
				Password: "secret-password-starttls",
				From:     "alerts@example.invalid",
				To:       []string{"ops@example.invalid"},
			},
		})
		if rec.Code != http.StatusOK || !resp.Delivered || resp.ErrorClass != ErrClassNone {
			t.Fatalf("STARTTLS delivery failed: code=%d resp=%+v", rec.Code, resp)
		}
		srv.mu.Lock()
		gotMail := srv.received
		srv.mu.Unlock()
		if !strings.Contains(gotMail, "Subject: TLS Cert Expiring") || !strings.Contains(gotMail, "Line 2") {
			t.Fatalf("unexpected received MIME payload: %q", gotMail)
		}
	})

	t.Run("implicit TLS and envelope stage rejections", func(t *testing.T) {
		t.Parallel()
		srv := startFakeSMTPServer(t, fakeSMTPConfig{implicitTLS: true})
		sender := NewStdlibSMTPSender(NewProbeGuard(nil), srv.roots)

		// Direct Send with zero SentAt and Timeout <= 0 exercises defaults cleanly.
		if err := sender.Send(context.Background(), SMTPDeliverInput{
			Host:        srv.host,
			Port:        srv.port,
			ImplicitTLS: true,
			From:        "alerts@example.invalid",
			To:          []string{"ops@example.invalid"},
			Subject:     "Implicit TLS Alert",
			Body:        "Body OK",
		}); err != nil {
			t.Fatalf("implicit TLS Send failed: %v", err)
		}

		for _, cfg := range []fakeSMTPConfig{
			{implicitTLS: true, rejectMail: true},
			{implicitTLS: true, rejectRcpt: true},
			{implicitTLS: true, rejectData: true},
		} {
			failSrv := startFakeSMTPServer(t, cfg)
			failSender := NewStdlibSMTPSender(nil, failSrv.roots)
			failEng, _ := New(Config{ModuleToken: "deliver-token", SMTPSender: failSender})
			_, resp := postDeliver(t, failEng, DeliverRequest{
				Channel: ChannelSMTP,
				Message: DeliverMessage{Title: "Stage Reject", Body: "Body", Severity: SeverityWarning},
				SMTP: &SMTPTarget{
					Host:        failSrv.host,
					Port:        failSrv.port,
					ImplicitTLS: true,
					From:        "alerts@example.invalid",
					To:          []string{"ops@example.invalid"},
				},
			})
			if resp.Delivered || resp.ErrorClass != ErrClassSMTPError {
				t.Fatalf("expected smtp_error for %+v, got %+v", cfg, resp)
			}
		}
	})

	t.Run("missing STARTTLS, untrusted CA, 535 auth, and direct Send validation", func(t *testing.T) {
		t.Parallel()
		noTLSSrv := startFakeSMTPServer(t, fakeSMTPConfig{advertiseStartTLS: false})
		noTLSEng, _ := New(Config{ModuleToken: "deliver-token", SMTPSender: NewStdlibSMTPSender(nil, noTLSSrv.roots)})
		recNoTLS, respNoTLS := postDeliver(t, noTLSEng, DeliverRequest{
			Channel: ChannelSMTP,
			Message: DeliverMessage{Title: "No Downgrade", Body: "Body", Severity: SeverityCritical},
			SMTP: &SMTPTarget{
				Host:     noTLSSrv.host,
				Port:     noTLSSrv.port,
				Username: "mailer",
				Password: "never-send-cleartext-pw",
				From:     "alerts@example.invalid",
				To:       []string{"ops@example.invalid"},
			},
		})
		if respNoTLS.Delivered || respNoTLS.ErrorClass != ErrClassTLS || strings.Contains(recNoTLS.Body.String(), "never-send-cleartext-pw") {
			t.Fatalf("expected sanitized tls error_class when STARTTLS missing, got %+v", respNoTLS)
		}

		srv := startFakeSMTPServer(t, fakeSMTPConfig{advertiseStartTLS: true, rejectAuth: true})
		untrustedEng, _ := New(Config{ModuleToken: "deliver-token"})
		_, respTLS := postDeliver(t, untrustedEng, DeliverRequest{
			Channel: ChannelSMTP,
			Message: DeliverMessage{Title: "Untrusted", Body: "Body", Severity: SeverityWarning},
			SMTP:    &SMTPTarget{Host: srv.host, Port: srv.port, From: "alerts@example.invalid", To: []string{"ops@example.invalid"}},
		})
		if respTLS.Delivered || respTLS.ErrorClass != ErrClassTLS {
			t.Fatalf("expected tls error_class for untrusted CA, got %+v", respTLS)
		}

		authSender := NewStdlibSMTPSender(NewProbeGuard(nil), srv.roots)
		authEng, _ := New(Config{ModuleToken: "deliver-token", SMTPSender: authSender})
		recAuth, respAuth := postDeliver(t, authEng, DeliverRequest{
			Channel: ChannelSMTP,
			Message: DeliverMessage{Title: "Auth Fail", Body: "Body", Severity: SeverityWarning},
			SMTP: &SMTPTarget{
				Host:     srv.host,
				Port:     srv.port,
				Username: "mailer",
				Password: "bad-smtp-password-xyz",
				From:     "alerts@example.invalid",
				To:       []string{"ops@example.invalid"},
			},
		})
		if respAuth.Delivered || respAuth.ErrorClass != ErrClassSMTPError || strings.Contains(recAuth.Body.String(), "bad-smtp-password-xyz") {
			t.Fatalf("expected sanitized smtp_error on 535 auth failure, got %+v", respAuth)
		}

		if err := authSender.Send(context.Background(), SMTPDeliverInput{Host: "169.254.169.254", Port: 587, From: "a@b.invalid", To: []string{"c@d.invalid"}, Subject: "S"}); !errors.Is(err, probeguard.ErrBlocked) {
			t.Fatalf("expected ErrBlocked, got %v", err)
		}
		if err := authSender.Send(context.Background(), SMTPDeliverInput{Host: "", Port: 587}); !errors.Is(err, errInvalidTarget) {
			t.Fatalf("expected errInvalidTarget for empty host, got %v", err)
		}
		if err := authSender.Send(context.Background(), SMTPDeliverInput{Host: srv.host, Port: 587, From: "bad", To: []string{"c@d.invalid"}, Subject: "S"}); !errors.Is(err, errInvalidTarget) {
			t.Fatalf("expected errInvalidTarget for bad from, got %v", err)
		}
		if err := authSender.Send(context.Background(), SMTPDeliverInput{Host: srv.host, Port: 587, From: "a@b.invalid", To: []string{"bad"}, Subject: "S"}); !errors.Is(err, errInvalidTarget) {
			t.Fatalf("expected errInvalidTarget for bad recipient, got %v", err)
		}
		if err := authSender.Send(context.Background(), SMTPDeliverInput{Host: srv.host, Port: 587, From: "a@b.invalid", To: []string{"c@d.invalid"}, Subject: "Injected\r\nHeader: 1"}); !errors.Is(err, errInvalidTarget) {
			t.Fatalf("expected errInvalidTarget for CRLF subject, got %v", err)
		}
	})
}
