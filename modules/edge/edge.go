// Package edge implements the stateless, shell-free, fail-isolated module.v1
// edge control planning, SSRF-guarded Class (c) adapter status inspection, and
// TLS certificate expiry evaluation engine (ADR-036).
//
// Production code imports only the Go standard library,
// internal/modulecontract, and internal/probeguard.
package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// ModuleName is the canonical module.v1 identifier for the edge engine.
	ModuleName = "edge"
	// ModuleVersion is the semantic version of the stateless edge engine.
	ModuleVersion = "0.1.0"
	// MaxRequestBytes caps JSON request bodies accepted by all edge endpoints (1 MiB).
	MaxRequestBytes = 1 << 20
	// MaxAdapterBodyBytes caps HTTP response bodies read from edge adapters (1 MiB).
	MaxAdapterBodyBytes = 1 << 20
	// MaxCertificates caps certificates evaluated in a single request.
	MaxCertificates = 500

	// AutonomyTier2WorkspaceJail applies to low-risk additive internal operations.
	AutonomyTier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	// AutonomyTier3Supervised applies to deletes, public/apex mutations, and modifications.
	AutonomyTier3Supervised = "TIER_3_SUPERVISED"

	maxFQDNLen  = 253
	maxLabelLen = 63
)

var slugIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// LookupFunc resolves a hostname to IP addresses for SSRF-guarded adapter inspection.
type LookupFunc = func(ctx context.Context, host string) ([]net.IP, error)

// Config configures a stateless edge Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Lookup      LookupFunc
	Clock       func() time.Time
}

// Engine serves the stateless module.v1 edge endpoints.
type Engine struct {
	version string
	token   string
	lookup  LookupFunc
	clock   func() time.Time
}

// DefaultRights returns the Section 8 rights declared by modules/edge: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless edge Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlOrInvalidUTF8(version) {
		return nil, errors.New("edge: invalid version string")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	lookup := cfg.Lookup
	if lookup == nil {
		lookup = probeguard.DefaultLookup
	}
	return &Engine{
		version: version,
		token:   strings.TrimSpace(cfg.ModuleToken),
		lookup:  lookup,
		clock:   clock,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/edge.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:    ModuleName,
				Title: "Edge & DNS",
				Route: "/modules/edge",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 edge endpoints.
// Every response (including 401, 404, 405, and 413) carries Cache-Control: no-store.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/plan-route", e.handlePlanRoute)
	mux.HandleFunc("/v1/plan-dns", e.handlePlanDNS)
	mux.HandleFunc("/v1/adapter-status", e.handleAdapterStatus)
	mux.HandleFunc("/v1/evaluate-certificates", e.handleEvaluateCertificates)
	mux.HandleFunc("/", handleNotFound)
	return withNoStore(modulecontract.RequireModuleToken(e.token, mux))
}

func withNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func handleNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not found")
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func (e *Engine) handleManifest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) (int, string, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, "request body too large", false
		}
		return http.StatusBadRequest, "invalid request payload", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if err != nil && errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, "request body too large", false
		}
		return http.StatusBadRequest, "invalid request payload", false
	}
	return 0, "", true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func isValidSlugID(s string) bool {
	if !slugIDPattern.MatchString(s) {
		return false
	}
	return !strings.Contains(s, "..")
}

func hasControlOrInvalidUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isValidDNSLabel(label string) bool {
	if len(label) == 0 || len(label) > maxLabelLen {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := range len(label) {
		c := label[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' {
			return false
		}
	}
	return true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isValidFQDN(s string) bool {
	if s == "" || len(s) > maxFQDNLen || hasControlOrInvalidUTF8(s) {
		return false
	}
	if strings.ContainsAny(s, "*:/%\\") || strings.Contains(s, "://") {
		return false
	}
	if strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	if net.ParseIP(s) != nil {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if !isValidDNSLabel(label) {
			return false
		}
	}
	return !isAllDigits(labels[len(labels)-1])
}

func canonicalSHA256(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sortUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
