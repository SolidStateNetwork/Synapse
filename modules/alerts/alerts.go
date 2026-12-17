// Package alerts implements the stateless module.v1 alert evaluation,
// clean-room morning briefing, and SSRF-guarded outbound delivery engine (ADR-028).
package alerts

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// ModuleName is the canonical module.v1 identifier for the alerts module.
	ModuleName = "alerts"
	// ModuleVersion is the semantic version of the stateless alerts module engine.
	ModuleVersion = "0.1.0"

	maxRequestBody = 1 << 20
)

// Guard validates target URLs and establishes SSRF-guarded outbound connections.
type Guard interface {
	ValidateURL(rawURL string) error
	CheckHost(ctx context.Context, host string) error
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// SMTPDeliverInput contains validated, CRLF-free parameters for one outbound SMTP message.
type SMTPDeliverInput struct {
	Host        string
	Port        int
	ImplicitTLS bool
	Username    string
	Password    string
	From        string
	To          []string
	Subject     string
	Body        string
	SentAt      time.Time
	Timeout     time.Duration
}

// SMTPSender dispatches a single validated SMTP message (injectable for offline tests).
type SMTPSender interface {
	Send(ctx context.Context, msg SMTPDeliverInput) error
}

// Config configures a stateless alerts Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Clock       func() time.Time
	HTTPClient  *http.Client
	SMTPSender  SMTPSender
	Guard       Guard
}

// Engine serves the stateless module.v1 alerts endpoints.
type Engine struct {
	version    string
	token      string
	clock      func() time.Time
	httpClient *http.Client
	smtpSender SMTPSender
	guard      Guard
}

type probeGuardAdapter struct {
	lookup func(context.Context, string) ([]net.IP, error)
	dialer *net.Dialer
}

// NewProbeGuard returns the default Guard backed by internal/probeguard.
func NewProbeGuard(lookup func(context.Context, string) ([]net.IP, error)) Guard {
	if lookup == nil {
		lookup = probeguard.DefaultLookup
	}
	return &probeGuardAdapter{
		lookup: lookup,
		dialer: probeguard.NewDialer(),
	}
}

func (g *probeGuardAdapter) ValidateURL(rawURL string) error {
	return probeguard.ValidateTargetURL(rawURL)
}

func (g *probeGuardAdapter) CheckHost(ctx context.Context, host string) error {
	if literal, err := probeguard.CheckLiteral(host); literal {
		return err
	}
	ips, err := g.lookup(ctx, host)
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	for _, ip := range ips {
		if probeguard.IsBlockedIP(ip) {
			return probeguard.ErrBlocked
		}
	}
	return nil
}

func (g *probeGuardAdapter) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return probeguard.DialContext(ctx, network, addr, g.lookup, g.dialer)
}

func noRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

func newGuardedHTTPClient(base *http.Client, guard Guard) *http.Client {
	if base != nil {
		cloned := *base
		cloned.CheckRedirect = noRedirect
		cloned.Jar = nil
		return &cloned
	}
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            guard.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
		DisableCompression:     true,
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: noRedirect,
	}
}

// DefaultRights returns the Section 8 rights declared by modules/alerts: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless alerts Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlChars(version) {
		return nil, errors.New("alerts: invalid version string")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	guard := cfg.Guard
	if guard == nil {
		guard = NewProbeGuard(nil)
	}
	smtpSender := cfg.SMTPSender
	if smtpSender == nil {
		smtpSender = defaultSMTPSender(guard)
	}
	return &Engine{
		version:    version,
		token:      strings.TrimSpace(cfg.ModuleToken),
		clock:      clock,
		httpClient: newGuardedHTTPClient(cfg.HTTPClient, guard),
		smtpSender: smtpSender,
		guard:      guard,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/alerts.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       ModuleName,
				Title:    "Alerts",
				Route:    "/modules/alerts",
				Category: "operations",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 alerts endpoints.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/evaluate", e.handleEvaluate)
	mux.HandleFunc("/v1/briefing", e.handleBriefing)
	mux.HandleFunc("/v1/deliver", e.handleDeliver)
	return modulecontract.RequireModuleToken(e.token, mux)
}

func (e *Engine) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) (string, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return "request body too large", false
		}
		return "invalid request payload", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "invalid request payload", false
	}
	return "", true
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
