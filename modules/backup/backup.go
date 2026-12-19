// Package backup implements the stateless module.v1 backup orchestration,
// read-only PBS status/verify adapter, AES-256-GCM archive sealing, and
// in-memory restore-drill verification engine (ADR-031).
//
// Per ADR-018 and N1, Proxmox Backup Server (PBS) remains permanently as the
// Class (c) deduplicating storage engine for VM and container backups.
package backup

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// ModuleName is the canonical module.v1 identifier for the backup engine.
	ModuleName = "backup"
	// ModuleVersion is the semantic version of the stateless backup engine.
	ModuleVersion = "0.1.0"

	// MaxControlRequestBytes caps JSON request bodies on /v1/schedule-due and /v1/pbs-status.
	MaxControlRequestBytes = 1 << 20
	// MaxArchiveRequestBytes caps JSON request bodies on /v1/archive-seal and /v1/archive-verify.
	MaxArchiveRequestBytes = 8 << 20
	// DefaultMaxArchiveBytes is the default total plaintext size limit for sealed archives.
	DefaultMaxArchiveBytes = 8 << 20
	// MaxDecompressedArchiveBytes caps uncompressed bytes read during in-memory restore drills.
	MaxDecompressedArchiveBytes = 16 << 20
	// MaxArchiveEntries caps entry counts in archive seal and verify operations.
	MaxArchiveEntries = 512

	// MaxPBSResponseBytes caps upstream PBS HTTP response bodies at 2 MiB.
	MaxPBSResponseBytes = 2 << 20
	// MinPBSTimeoutMS is the lower clamp for PBS HTTP request timeouts.
	MinPBSTimeoutMS = 1000
	// MaxPBSTimeoutMS is the upper clamp for PBS HTTP request timeouts.
	MaxPBSTimeoutMS = 30000
	// DefaultPBSTimeoutMS applies when a PBS status request omits timeout_ms.
	DefaultPBSTimeoutMS = 10000
	// DefaultPBSStaleHours applies when a PBS status request omits stale_hours.
	DefaultPBSStaleHours = 26
	// MaxPBSStaleHours bounds the stale_hours parameter to 10 years.
	MaxPBSStaleHours = 87600
)

var slugIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Guard validates PBS base URLs and establishes SSRF-guarded outbound connections.
type Guard interface {
	ValidateURL(rawURL string) error
	CheckHost(ctx context.Context, host string) error
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Config configures a stateless backup Engine instance.
type Config struct {
	Version         string
	ModuleToken     string
	Clock           func() time.Time
	HTTPClient      *http.Client
	Guard           Guard
	MaxArchiveBytes int64
}

// Engine serves the stateless module.v1 backup orchestration endpoints.
type Engine struct {
	version         string
	token           string
	clock           func() time.Time
	httpClient      *http.Client
	guard           Guard
	maxArchiveBytes int64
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
		ResponseHeaderTimeout:  35 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: noRedirect,
	}
}

// DefaultRights returns the Section 8 rights declared by modules/backup: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless backup Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlChars(version) {
		return nil, errors.New("backup: invalid version string")
	}
	if cfg.MaxArchiveBytes < 0 || cfg.MaxArchiveBytes > MaxDecompressedArchiveBytes {
		return nil, errors.New("backup: MaxArchiveBytes out of range")
	}
	maxArchive := cfg.MaxArchiveBytes
	if maxArchive == 0 {
		maxArchive = DefaultMaxArchiveBytes
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	guard := cfg.Guard
	if guard == nil {
		guard = NewProbeGuard(nil)
	}
	return &Engine{
		version:         version,
		token:           strings.TrimSpace(cfg.ModuleToken),
		clock:           clock,
		httpClient:      newGuardedHTTPClient(cfg.HTTPClient, guard),
		guard:           guard,
		maxArchiveBytes: maxArchive,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/backup.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       ModuleName,
				Title:    "Backups",
				Route:    "/modules/backup",
				Category: "operations",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 backup endpoints.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/schedule-due", e.handleScheduleDue)
	mux.HandleFunc("/v1/pbs-status", e.handlePBSStatus)
	mux.HandleFunc("/v1/archive-seal", e.handleArchiveSeal)
	mux.HandleFunc("/v1/archive-verify", e.handleArchiveVerify)
	return modulecontract.RequireModuleToken(e.token, mux)
}

func (e *Engine) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) (string, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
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

func isValidSlugID(s string) bool {
	if !slugIDPattern.MatchString(s) {
		return false
	}
	return !strings.Contains(s, "..")
}

func parseStrictUTCRFC3339(raw string) (time.Time, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || hasControlChars(raw) || !strings.HasSuffix(raw, "Z") {
		return time.Time{}, errors.New("invalid UTC RFC3339 timestamp")
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, errors.New("invalid UTC RFC3339 timestamp")
	}
	return parsed.UTC(), nil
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

func writeError(w http.ResponseWriter, status int, errClass, msg string) {
	resp := map[string]any{
		"ok":    false,
		"error": msg,
	}
	if errClass != "" {
		resp["error_class"] = errClass
	}
	writeJSON(w, status, resp)
}
